// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/battleye"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/exporter"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/steam"
	"github.com/bzed/dayz-server-operator/internal/units"
	"github.com/bzed/dayz-server-operator/internal/updates"
)

// updateInfo is what the exporter reports about updates, from the engine's state.
func updateInfo(cfg *config.Config) func() exporter.Updates {
	return func() exporter.Updates {
		st, err := updates.LoadState(updates.StatePath(cfg))
		if err != nil {
			return exporter.Updates{}
		}
		up := exporter.Updates{PendingByInstance: st.Pending()}
		if !st.LastCheck.IsZero() {
			up.LastCheck = st.LastCheck.Unix()
		}
		return up
	}
}

func steamStatusPath(cfg *config.Config) string {
	return filepath.Join(cfg.Paths.Secrets, "steam-status.json")
}

func userDirs() (quadletDir, unitDir string) {
	c, err := os.UserConfigDir()
	if err != nil {
		c = "/root/.config"
	}
	return filepath.Join(c, "containers", "systemd"), filepath.Join(c, "systemd", "user")
}

// newNotifier builds the Discord notifier of the config; nil if no webhook is configured.
func newNotifier(cfg *config.Config) func(context.Context, notify.Event) error {
	if len(cfg.Notify.Discord) == 0 {
		return nil
	}
	ts, err := notify.NewTemplateSet()
	if err != nil {
		return nil
	}
	n := &notify.DiscordNotifier{Templates: ts, Default: cfg.Notify.Discord[0].Name, HTTPClient: &http.Client{Timeout: 10 * time.Second}}
	for _, w := range cfg.Notify.Discord {
		n.Webhooks = append(n.Webhooks, notify.Webhook{Name: w.Name, URL: w.URL})
		if w.Name == "default" {
			n.Default = "default"
		}
	}
	return n.Notify
}

// rconDialer connects to the RCon of a server. It returns a session and not a single connection: a
// countdown lasts minutes, and a hiccup of RCon (or the server) in between must not end it. The session
// outlives the context, which only bounds the wait for the first connection: an unreachable server fails
// fast, so that a restart goes ahead without announcing. commandTimeout is that of one try of a command,
// 0 means the default of the session.
func rconDialer(addr, password string, commandTimeout time.Duration, logf func(string, ...any)) func(context.Context) (instance.Commander, error) {
	return func(ctx context.Context) (instance.Commander, error) {
		s := &battleye.Session{
			Addr: addr, Password: password,
			Options:    []battleye.Option{battleye.WithLoginTimeout(5 * time.Second)},
			MinBackoff: time.Second, MaxBackoff: 10 * time.Second, CommandTimeout: commandTimeout,
			Log: logf,
		}
		first, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if err := s.WaitConnected(first); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("RCon is not reachable: %w", err)
		}
		return s, nil
	}
}

// deployFunc is what a restart or a start does while the server is down. If mod
// updates wait: the pre_update hooks and a snapshot. If the mod list is not the
// one that the server ran: a snapshot, but no hook. When the first of them fails,
// the server starts again as it was, see holdBack; a snapshot that failed for a
// changed list alone keeps no server down, and note says so. Then, always, the
// unit is rewritten with the current generations and configuration. Then the
// post_update hooks. A newer server build is not deployed: the instance is
// pinned to its build until `dzo instance upgrade`.
func deployFunc(cmd *cobra.Command, cfg *config.Config, configPath, name string, lc instance.Lifecycle, note func(string)) downFunc {
	return func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) (mods []string, err error) {
		allowed := done(pointUnits) // the hook and the snapshot are done, the update may run
		defer func() {
			if err != nil && !allowed {
				err = holdBack(ctx, cmd, cfg, configPath, name, "", lc, err)
			}
		}()
		d, err := newDowntime(cmd, cfg, configPath, name, lc, r, done, finish)
		if err != nil {
			return nil, err
		}
		mods = d.waiting()
		for {
			if len(mods) > 0 {
				if err := d.preUpdate(ctx, map[string]any{"pending": mods}); err != nil {
					return nil, err
				}
				if err := d.note(mods); err != nil {
					return nil, err
				}
				if err := d.point(pointSnapshot, func() error {
					return d.snapshot(ctx, unchanged(d.done), backup.ModUpdate)
				}); err != nil {
					return nil, err
				}
			} else if err := d.listSnapshot(ctx, r, note); err != nil {
				return nil, err
			}
			now, err := d.lookAgain()
			if err != nil {
				return nil, err
			}
			if len(now) != len(mods) { // each round notes what it has seen, so none gets lost
				mods = now
				continue
			}
			allowed = true
			err = d.point(pointUnits, func() error { return d.syncUnits(ctx, mods) })
			if errors.Is(err, errMoreMods) {
				allowed = false // not for the new ones
				continue
			}
			if errors.Is(err, errSiteChanged) {
				if rerr := d.reload(); rerr != nil {
					d.sayNotUsed(rerr) // the job goes on with the site that it read
				}
				allowed = false
				continue
			}
			if err != nil {
				return nil, err
			}
			break
		}
		if len(mods) > 0 {
			err = d.postUpdate(ctx, map[string]any{"applied": mods})
		}
		return mods, err
	}
}

func unitOptions(cfg *config.Config, configPath, quadletDir, unitDir string) units.Options {
	q, u := userDirs()
	if quadletDir != "" {
		q = quadletDir
	}
	if unitDir != "" {
		u = unitDir
	}
	return units.Options{Cfg: cfg, DzoBin: cfg.Binary, ConfigPath: configPath, QuadletDir: q, UnitDir: u}
}

// mergeSets is the union of two mod sets.
func mergeSets(a, b modSet) modSet {
	out := modSet{workshop: map[uint32][]uint64{}, signed: map[string]bool{}}
	for _, s := range []modSet{a, b} {
		for l := range s.signed {
			out.signed[l] = out.signed[l] || s.signed[l]
		}
		for app, ids := range s.workshop {
			for _, id := range ids {
				if !slices.Contains(out.workshop[app], id) {
					out.workshop[app] = append(out.workshop[app], id)
				}
			}
		}
		for _, l := range s.local {
			if !slices.Contains(out.local, l) {
				out.local = append(out.local, l)
			}
		}
	}
	return out
}

func newUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "update", Short: "The update engine: refresh mods, apply updates by policy, clean up old generations"}
	cmd.AddCommand(newUpdateCheckCmd(), newUpdateStatusCmd(), newUpdateGCCmd())
	return cmd
}

func newUpdateCheckCmd() *cobra.Command {
	var f installFlags
	var apply bool
	cmd := &cobra.Command{
		Use:   "check [--apply]",
		Short: "Refresh the mods and find pending updates; with --apply, start the update restarts that are allowed now",
		Long: "Run hourly by dzo-update-check.timer. For every instance whose check_interval is due it brings the cache up to " +
			"date (workshop mods and local servermods). On every run it looks at what each server lags behind: with policy auto it " +
			"starts a restart job (countdown, stop, snapshot, deploy, start) and does not wait for it, if the rules allow one " +
			"now. No job starts in quiet_hours, for a server in maintenance, or after a cancelled countdown or a failed update " +
			"restart until another restart of the server is done (the next scheduled one, or dzo restart; dzo start of a " +
			"server that runs does nothing). notify tells the admins once; manual only records. A new server build is only reported. While Steam wants " +
			"a login nothing is downloaded and nothing is restarted for an update.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(f.config)
			if err != nil {
				return err
			}
			store := jobs.Store{Dir: cfg.Paths.DB}
			e := &updates.Engine{
				Cfg: cfg, Load: func() (*site.Tree, error) { return site.LoadTree(cfg.Paths.Site) },
				Notify: newNotifier(cfg),
				Log:    func(f string, a ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...) },
				SteamAuthRequired: func() bool {
					st, err := steam.LoadStatus(steamStatusPath(cfg))
					return err == nil && st.AuthRequired
				},
				MarkAuthRequired: func() {
					// Usually recorded already, with the reason; this covers a failure steamcmd did not explain.
					var started time.Time
					if f.login != nil {
						started = f.login.Started
					}
					err := editSteamStatus(cfg, func(s *steam.Status) { s.RequireLogin(steam.FailureUnknown, started, time.Now()) })
					if err != nil {
						_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: the expired Steam login is not recorded: %v\n", err)
					}
				},
				NextScheduledRestart: func(ctx context.Context, inst *resolve.Instance) (instance.Schedule, error) {
					return lifecycleOf(cmd).NextRestart(ctx, inst.Name)
				},
				History: func(name string) ([]jobs.Entry, error) { return store.History(name, 0) },
				Marked: func(name string) bool {
					_, err := os.Stat(store.MarkPath(name))
					return !errors.Is(err, fs.ErrNotExist) // in doubt the server is left alone
				},
			}
			e.Refresh = func(ctx context.Context, names []string) error {
				tree, err := site.LoadTree(cfg.Paths.Site)
				if err != nil {
					return err
				}
				var set modSet
				for _, n := range names {
					s, err := collectMods(cfg, tree, n, nil)
					if err != nil {
						return err
					}
					set = mergeSets(set, s)
				}
				f.login = nil
				installErr := installMods(cmd, &f, cfg, tree, set, false)
				if f.login != nil || len(set.workshop) == 0 {
					return installErr
				}
				// steamcmd did not run: nothing was to download, or something failed before. Test the login
				// anyway: an expired one shall show before an update needs it.
				in, err := f.installer(cmd, cfg)
				if err != nil {
					return err
				}
				err = in.CheckLogin(ctx)
				if errors.Is(err, product.ErrSteamBusy) {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the Steam login is not tested now: another steamcmd job runs, which tests it\n")
					err = nil
				}
				switch {
				case installErr == nil:
					return err
				case err == nil:
					return installErr
				}
				return fmt.Errorf("%w; %w", installErr, err)
			}
			e.Launch = func(ctx context.Context, inst *resolve.Instance, mods []string, t jobs.Timeline) error {
				t.Text = jobs.OneLine(t.Text, jobs.MaxText)
				_, err := launchJob(ctx, cfg, launcherOf(cmd, cfg, f.config), jobs.Request{
					Instance: inst.Name, Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: mods, Source: "cli",
					Timeline: t,
				})
				return err
			}
			rep, err := e.Check(cmd.Context(), apply)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if rep.Paused {
				_, _ = fmt.Fprintln(out, "paused: Steam wants a login (dzo steam login); nothing was downloaded or restarted")
			}
			failed := 0
			for _, o := range rep.Outcomes {
				line := fmt.Sprintf("%s: %s", o.Instance, o.Action)
				if len(o.Pending) > 0 {
					line += " [" + strings.Join(o.Pending, ", ") + "]"
				}
				if o.Reason != "" {
					line += " (" + o.Reason + ")"
				}
				if o.Err != nil {
					line += ": " + o.Err.Error()
					failed++
				}
				_, _ = fmt.Fprintln(out, line)
			}
			if failed > 0 {
				return fmt.Errorf("%d instance(s) failed", failed)
			}
			return nil
		},
	}
	f.add(cmd)
	cmd.Flags().BoolVar(&apply, "apply", false, "also start the update restarts that are allowed now")
	return cmd
}

func newUpdateStatusCmd() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show pending updates and what the engine decided last",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			st, err := updates.LoadState(updates.StatePath(cfg))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if s, err := steam.LoadStatus(steamStatusPath(cfg)); err == nil && s.AuthRequired {
				_, _ = fmt.Fprintln(out, "steam: login required (dzo steam login); updates are paused")
			}
			if st.LastCheck.IsZero() {
				_, _ = fmt.Fprintln(out, "no update check has run yet")
				return nil
			}
			_, _ = fmt.Fprintf(out, "last check: %s\n", st.LastCheck.Format(time.RFC3339))
			names := make([]string, 0, len(st.Instances))
			for n := range st.Instances {
				names = append(names, n)
			}
			slices.Sort(names)
			for _, n := range names {
				i := st.Instances[n]
				line := fmt.Sprintf("%s: ", n)
				if len(i.Pending) == 0 {
					line += "up to date"
				} else {
					line += "pending " + strings.Join(i.Pending, ", ") + " since " + i.PendingSince.Format(time.RFC3339)
				}
				if i.Decision != "" {
					line += " (" + i.Decision + ")"
				}
				if i.LastError != "" {
					line += " last error: " + i.LastError
				}
				_, _ = fmt.Fprintln(out, line)
			}
			return nil
		},
	}
	configFlag(cmd, &configPath)
	return cmd
}

func newUpdateGCCmd() *cobra.Command {
	var configPath string
	var minAge time.Duration
	cmd := &cobra.Command{
		Use:   "gc",
		Short: "Remove generations of the server build and mods that no instance uses and that are older than --min-age",
		Long: "The current generation, the one in the unit of an instance and the one its server runs always stay. While an " +
			"instance does not resolve or its record is not readable, it is not known what it uses, and nothing is removed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			e := &updates.Engine{Cfg: cfg, Load: func() (*site.Tree, error) { return site.LoadTree(cfg.Paths.Site) }}
			removed, err := e.GC(minAge)
			for _, r := range removed {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", r)
			}
			return err
		},
	}
	configFlag(cmd, &configPath)
	cmd.Flags().DurationVar(&minAge, "min-age", 14*24*time.Hour, "only remove generations older than this")
	return cmd
}

func newRestartCmd() *cobra.Command {
	var configPath string
	var countdown countdownFlags
	var cancel, scheduled bool
	cmd := &cobra.Command{
		Use:   "restart <instance> [--minutes N --lock N --kick N --text T] [--now] [--cancel]",
		Short: "Restart an instance gracefully: announce, lock, kick, stop, deploy pending updates, start",
		Long: "Counts down in game (every ten minutes, then five, then every minute, then in the last seconds before the kick), locks the server --lock minutes before the restart, kicks the " +
			"players --kick minutes before it, stops it at the restart time, takes the snapshot the backup policy asks for if updates are pending, rewrites the unit " +
			"with the current generations and starts it again. The defaults come from the instance's restarts.announce. " +
			"The restart is a job of its own (a systemd unit): the command prints its log, and Ctrl-C ends only the printing. " +
			"There is one job per server at a time. A restart ends the maintenance that dzo stop began. " +
			"--now skips the countdown. --cancel ends a countdown that is running, however it was started, and unlocks the server.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			l := launcherOf(cmd, cfg, configPath)
			if cancel {
				ctx, stop := interruptible(cmd)
				defer stop()
				return silent(cmd, cancelCountdown(ctx, cmd, l, name))
			}
			if scheduled {
				return scheduledRestart(cmd, cfg, l, name, &countdown)
			}
			inst, err := siteInstance(cfg, name)
			if err != nil {
				return err
			}
			r := byHand(name, jobs.KindRestart)
			r.Timeline = countdown.timeline(cmd, inst.Restarts.Announce, inst.Restarts.Announce.Text)
			return launchAndFollow(cmd, cfg, configPath, r)
		},
	}
	configFlag(cmd, &configPath)
	systemdRunFlag(cmd)
	countdown.add(cmd, "restart", "restarts.announce.text")
	cmd.Flags().BoolVar(&countdown.now, "now", false, "no countdown: lock, kick and restart at once")
	cmd.Flags().BoolVar(&cancel, "cancel", false, "cancel a restart (or stop) that is counting down, and unlock the server")
	cmd.Flags().BoolVar(&scheduled, "scheduled", false, "the restart timer gives this: skip a server in maintenance or with a job, and do not follow")
	_ = cmd.Flags().MarkHidden("scheduled") // it fails only for an unknown flag
	return cmd
}

// scheduledRestart launches the restart of the timer, and does not follow it. Nobody reads what it prints: a
// restart that does not take place has to be in the history and in an alert. While there is a job, that does it.
func scheduledRestart(cmd *cobra.Command, cfg *config.Config, l jobs.Launcher, name string, countdown *countdownFlags) error {
	r := byHand(name, jobs.KindRestart)
	r.Reason, r.Actor = jobs.ReasonScheduled, ""
	switch _, marked, err := l.Store.Mark(name); {
	case err != nil:
		return notBegun(cmd, cfg, r, nil, "the maintenance mark cannot be read, the server was not restarted: ", err)
	case marked:
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s is in maintenance, skipped\n", name)
		return nil
	}
	inst, err := siteInstance(cfg, name)
	switch {
	case err == nil:
		r.Timeline = countdown.timeline(cmd, inst.Restarts.Announce, inst.Restarts.Announce.Text)
	case !cmd.Flags().Changed("minutes"):
		// If the site loads again when the job looks at it, that would be a restart without a countdown.
		return notBegun(cmd, cfg, r, nil, "", err)
	default:
		// The timer gives the numbers. The job checks the site before it tells the players anything, and fails.
		say(cmd.ErrOrStderr(), name, "warning: the configuration does not load, the job looks at it again: %v", err)
		r.Timeline, r.Check = countdown.timeline(cmd, site.Announce{}, ""), true
	}
	_, err = launchJob(cmd.Context(), cfg, l, r)
	var busy *jobs.BusyError
	switch {
	case errors.As(err, &busy): // which installs the waiting updates too, or keeps the server down
		say(cmd.ErrOrStderr(), name, "the scheduled restart is skipped: %v", busy)
		return nil
	case err != nil && cmd.Context().Err() == nil:
		return notBegun(cmd, cfg, r, inst, "", err)
	}
	return err
}

// notBegun does for a job that never was what a job does when it fails: the entry in the history and the alert. It
// returns err, with what before its text. inst is nil if it is not known.
func notBegun(cmd *cobra.Command, cfg *config.Config, r jobs.Request, inst *resolve.Instance, what string, err error) error {
	logf := func(f string, a ...any) { say(cmd.ErrOrStderr(), r.Instance, f, a...) }
	text := recordError(cfg, r.Instance, "the journal of dzo-restart-"+r.Instance, logf)(err).Error()
	if safefs.HostText(err, "") != "" {
		text = jobs.LaunchText(err)
	}
	text = what + text
	if herr := (jobs.Store{Dir: cfg.Paths.DB}).Append(r.Instance, jobs.Entry{
		Time: time.Now(), Kind: r.Kind, Reason: r.Reason, Actor: r.Actor, Source: r.Source, Result: jobs.PhaseFailed, Error: text,
	}); herr != nil {
		logf("the history was not written: %v", herr)
	}
	if send := newNotifier(cfg); send != nil {
		ev := notify.Event{Kind: notify.KindJobFailed, Instance: r.Instance, Data: map[string]any{"Job": string(r.Kind) + " of " + r.Instance, "Error": text}}
		if inst != nil {
			ev.Targets = inst.Notify.Discord
		}
		if nerr := send(cmd.Context(), ev); nerr != nil {
			logf("notification failed: %v", nerr)
		}
	}
	return fmt.Errorf("%s%w", what, err)
}

func newUnitsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "units", Short: "The systemd units dzo generates and keeps in sync"}
	var configPath, quadletDir, unitDir, result string
	var dry bool
	var deploy []string
	sync := &cobra.Command{
		Use:   "sync",
		Short: "Write the quadlets and timers of every instance and the host, remove the ones that no longer apply",
		Long: "Writes dzo-<name>.container for every instance that is installed completely, the restart and backup " +
			"timers of its schedules, for every instance the drop-in that blocks the start in maintenance, the watchdog, " +
			"the update check, the daily snapshot prune, the status snapshot and the exporter " +
			"service, tells systemd, reloads dzo serve if it runs, and removes generated units that no longer apply (only files with dzo's header). " +
			"It never starts or stops a game server. An instance with updates pending keeps the unit it runs " +
			"until it is restarted (dzo restart); --deploy <name> (or *) writes the new generations now.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			run := func() error {
				return syncUnits(cmd, configPath, quadletDir, unitDir, deploy, dry, result != "")
			}
			if result != "" {
				return withResult(cmd, configPath, result, run)
			}
			return run()
		},
	}
	configFlag(sync, &configPath)
	sync.Flags().StringVar(&result, "result", "", "the apply of dzo serve gives this: write the result and the output to this file")
	_ = sync.Flags().MarkHidden("result") // it fails only for an unknown flag
	sync.Flags().BoolVar(&dry, "dry-run", false, "only say what would change")
	sync.Flags().StringSliceVar(&deploy, "deploy", nil, "instances (or *) whose pending updates are deployed now")
	sync.Flags().StringVar(&quadletDir, "quadlet-dir", "", "quadlet directory (default ~/.config/containers/systemd)")
	sync.Flags().StringVar(&unitDir, "unit-dir", "", "systemd user unit directory (default ~/.config/systemd/user)")
	cmd.AddCommand(sync)
	return cmd
}
