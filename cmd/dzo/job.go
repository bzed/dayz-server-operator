// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/runfiles"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	// exitUnfinished is the exit code of a job that a signal ended while the server is down. It is not 1,
	// which systemd takes for the end of the job (RestartPreventExitStatus): if it was not systemd that
	// stopped the unit, the job is started again and goes on.
	exitUnfinished = 75
	// stopMargin is how much longer than systemd a job waits for a server that is stopping: the
	// ExecStopPost commands come after the stop.
	stopMargin = 2 * time.Minute
	// rconTry bounds one try of an RCon command in a countdown. The countdown gives a command ten
	// seconds, so a lost packet is sent again in that time.
	rconTry = 4 * time.Second
	// switchTimeout bounds the switch to another unit, which a shutdown does not cut off. The unit of the
	// job has 90 seconds to end.
	switchTimeout = time.Minute
)

// newInstanceJobCmd is what the unit dzo-job@<name>.service runs, see jobs.Launcher.
func newInstanceJobCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:    "job <name> <id>",
		Short:  "Run a requested restart, stop or start to its end, or go on with it (the job unit runs this)",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = runJob(ctx, cmd, cfg, configPath, args[0], args[1])
			var code *exitCodeErr
			cmd.SilenceErrors = errors.As(err, &code) // the log says it already
			return err
		},
	}
	configFlag(c, &configPath)
	return c
}

// runJob runs a job and turns its result into the exit code: 0 for done and cancelled, 1 for failed.
func runJob(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, name, id string) error {
	log := &jobLog{out: cmd.OutOrStdout(), scrub: scrubber(cfg, name)}
	defer log.Close()
	if err := log.open(jobs.Store{Dir: cfg.Paths.DB}, name, id); err != nil {
		_, _ = fmt.Fprintf(log, "there is no log file: %v\n", err)
	}
	jobCmd := &cobra.Command{}
	jobCmd.SetContext(ctx)
	jobCmd.SetOut(log)
	jobCmd.SetErr(log)
	rec, err := jobRunner(jobCmd, cfg, configPath, name).Run(ctx, name, id)
	switch {
	case err != nil && ctx.Err() != nil && rec.ID != "":
		_, _ = fmt.Fprintf(log, "ended by a signal in the phase %s, the job is not finished\n", rec.Phase)
		return &exitCodeErr{code: exitUnfinished}
	case err != nil:
		return err
	case rec.Phase == jobs.PhaseDone, rec.Phase == jobs.PhaseCancelled:
		return nil
	}
	return &exitCodeErr{code: 1}
}

// jobRunner is the runner of the jobs of a server, with what it needs from the configuration as it is now.
func jobRunner(cmd *cobra.Command, cfg *config.Config, configPath, name string) jobs.Runner {
	logf := func(f string, a ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...) }
	r := jobs.Runner{
		Store: jobs.Store{Dir: cfg.Paths.DB}, Server: instance.Lifecycle{UserMode: true},
		Steps: jobSteps(cmd, cfg, configPath, name), Log: logf,
	}
	var err error
	if r.BootID, err = jobs.BootID(); err != nil {
		logf("%v", err)
	}
	inst, err := siteInstance(cfg, name)
	if err != nil {
		logf("the configuration of %s does not load, its players cannot be told anything: %v", name, err)
		r.CheckRestart = true
	} else {
		r.StopWait = inst.StopLimit() + stopMargin
	}
	if send := newNotifier(cfg); send != nil {
		r.Event = func(ctx context.Context, ev notify.Event) {
			if inst != nil {
				ev.Targets = inst.Notify.Discord
			}
			if err := send(ctx, ev); err != nil {
				logf("notification failed: %v", err)
			}
		}
	}
	return r
}

// jobSteps are the parts of a job that need the site. What the countdown needs is resolved now and kept,
// so that a site that breaks later does not end it. Check and Down read the site when they run.
func jobSteps(cmd *cobra.Command, cfg *config.Config, configPath, name string) jobs.Steps {
	lc := instance.Lifecycle{UserMode: true}
	scrub := scrubber(cfg, name)
	deploy, upgrade := deployFunc(cmd, cfg, configPath, name, lc), upgradeFunc(cmd, cfg, configPath, name, lc)
	s := jobs.Steps{
		Check: func(ctx context.Context) error { return scrubError(scrub, checkRender(ctx, cmd, cfg, name)) },
		Down: func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
			step := deploy
			if r.Build != "" {
				step = upgrade
			}
			installed, err := step(ctx, r, done, finish)
			return installed, scrubError(scrub, err)
		},
	}
	inst, err := siteInstance(cfg, name)
	var password string
	if err == nil {
		password, err = runfiles.RConPassword(cfg.Paths.Secrets, name)
	}
	if err != nil {
		s.Dial = func(context.Context) (instance.Commander, error) { return nil, err }
		return s
	}
	s.Dial = rconDialer(inst.RConAddr(), password, rconTry, func(f string, a ...any) {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...)
	})
	s.Notify = lazyNotifier(cfg, name)
	s.Rules = func(r jobs.Record) []instance.AnnounceRule {
		a := inst.Restarts.Announce
		if r.Reason == jobs.ReasonUpdate {
			a = inst.Updates.RestartAnnounce
		}
		return resolve.AnnouncementOf(a, "").Rules
	}
	return s
}

// siteInstance resolves a server from the site as it is now.
func siteInstance(cfg *config.Config, name string) (*resolve.Instance, error) {
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return nil, err
	}
	return resolve.Resolve(cfg, tree, name)
}

// checkRender is a dry run of the render that the start would do.
func checkRender(ctx context.Context, cmd *cobra.Command, cfg *config.Config, name string) error {
	inst, err := siteInstance(cfg, name)
	if err != nil {
		return err
	}
	if err := installedCompletely(inst); err != nil {
		return err
	}
	c := &cobra.Command{} // the render runs with the context of its command
	c.SetContext(ctx)
	c.SetOut(cmd.OutOrStdout())
	c.SetErr(cmd.ErrOrStderr())
	return renderInstance(c, cfg, inst, true, false)
}

func installedCompletely(inst *resolve.Instance) error {
	if len(inst.Missing) > 0 {
		return fmt.Errorf("instance %s is not installed completely: %s", inst.Name, strings.Join(inst.Missing, "; "))
	}
	return nil
}

// The points of the work on a server that is down, in their order. A finished one is not done again
// after a crash; one that a crash cut off is, so each can be repeated.
const (
	pointPreUpdate   = "pre_update"
	pointSnapshot    = "snapshot"
	pointDestructive = "destructive"
	pointWipe        = "wipe"
	pointUnits       = "units"
	pointPostUpdate  = "post_update"
	// pointMods with the names of the mods is a note, made right before the units are switched. Afterwards
	// the unit has the new generations, and without a running record nothing else tells which are new.
	pointMods = "mods:"
)

// downFunc is jobs.Steps.Down.
type downFunc = func(ctx context.Context, r jobs.Record, done func(point string) bool, finish func(point string) error) (installed []string, err error)

// atOnce makes a downFunc the work between the stop and the start of an instance.Restarter, which has no
// record: every point is done.
func atOnce(down downFunc, r jobs.Request) func(context.Context) error {
	return func(ctx context.Context) error {
		_, err := down(ctx, jobs.Record{Request: r}, func(string) bool { return false }, func(string) error { return nil })
		return err
	}
}

// downtime is the work on one server while it is down.
type downtime struct {
	cmd    *cobra.Command
	cfg    *config.Config
	opts   units.Options
	lc     instance.Lifecycle
	tree   *site.Tree
	inst   *resolve.Instance
	rec    jobs.Record
	done   func(string) bool
	finish func(string) error
}

// newDowntime loads the site. An instance with something missing is refused: a sync removes its unit, and
// then not even the old state can start.
func newDowntime(cmd *cobra.Command, cfg *config.Config, configPath, name string, lc instance.Lifecycle, r jobs.Record, done func(string) bool, finish func(string) error) (*downtime, error) {
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return nil, fmt.Errorf("nothing was changed: %w", err)
	}
	inst, err := resolve.Resolve(cfg, tree, name)
	if err == nil {
		err = installedCompletely(inst)
	}
	if err != nil {
		return nil, fmt.Errorf("nothing was changed: %w", err)
	}
	o := unitOptions(cfg, configPath, "", "")
	o.Deploy = []string{name}
	return &downtime{cmd: cmd, cfg: cfg, opts: o, lc: lc, tree: tree, inst: inst, rec: r, done: done, finish: finish}, nil
}

// point does the work of a point, unless it is finished.
func (d *downtime) point(name string, work func() error) error {
	if d.done(name) {
		return nil
	}
	if err := work(); err != nil {
		return err
	}
	return d.finish(name)
}

// waiting lists the mods that this job brings, sorted: what waits now, unless the units are switched
// already, and what a process of this job before this one has noted.
func (d *downtime) waiting() []string {
	var mods []string
	if !d.done(pointUnits) {
		mods = units.Waiting(d.inst)
	}
	for _, p := range d.rec.Points {
		if names, ok := strings.CutPrefix(p, pointMods); ok {
			mods = append(mods, strings.Split(names, ",")...)
		}
	}
	slices.Sort(mods)
	return slices.Compact(mods)
}

func (d *downtime) preUpdate(ctx context.Context, extra map[string]any) error {
	return d.point(pointPreUpdate, func() error {
		if err := instanceHooks(ctx, d.cmd.OutOrStdout(), d.cfg, d.inst, hookPreUpdate, nil, extra); err != nil {
			return fmt.Errorf("%w, nothing was changed", err)
		}
		return nil
	})
}

func (d *downtime) postUpdate(ctx context.Context, extra map[string]any) error {
	return d.point(pointPostUpdate, func() error {
		if err := instanceHooks(ctx, d.cmd.OutOrStdout(), d.cfg, d.inst, hookPostUpdate, nil, extra); err != nil {
			return err
		}
		return ctx.Err() // a hook that a shutdown killed is only printed, and has not run
	})
}

// snapshot takes one snapshot, for the first of the reasons that the backup policy asks for. Without
// btrfs there is none, and the job goes on.
func (d *downtime) snapshot(ctx context.Context, reasons ...backup.Reason) error {
	if err := backup.Check(d.cfg, d.inst); err != nil {
		_, _ = fmt.Fprintf(d.cmd.ErrOrStderr(), "warning: no snapshot before the update: %v\n", err)
		return nil
	}
	for _, reason := range reasons {
		res, took, err := backup.Before(ctx, backup.For(d.cfg, d.inst), d.inst.Backup, reason)
		if err != nil {
			return fmt.Errorf("the %s snapshot failed, nothing was changed: %w", reason, err)
		}
		printWarnings(d.cmd.ErrOrStderr(), res.Warnings)
		if took {
			_, _ = fmt.Fprintf(d.cmd.OutOrStdout(), "snapshot %s\n", res.Snapshot.ID)
			return nil
		}
	}
	return nil
}

// switchUnits rewrites the unit of the server with the current generations, which brings the mods.
func (d *downtime) switchUnits(ctx context.Context, mods []string) error {
	if len(mods) > 0 {
		if err := d.finish(pointMods + strings.Join(mods, ",")); err != nil {
			return err
		}
	}
	return d.syncUnits(ctx)
}

// syncUnits writes the units, and returns no error only if systemd knows them. It takes a moment and goes
// on when ctx ends: half a switch would start the server with another build than its pin says.
func (d *downtime) syncUnits(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), switchTimeout)
	defer cancel()
	res, err := units.Sync(ctx, d.opts, d.tree, d.lc, false)
	printWarnings(d.cmd.ErrOrStderr(), res.Warnings)
	if err != nil {
		return err
	}
	// Sync does not reload when it finds nothing to write, but the units may be those of a sync that was
	// cut off before its reload; and a reload that failed is only a warning there.
	return d.lc.DaemonReload(ctx)
}

// jobLog is where everything goes that a job prints: to the journal, and to the log file of the server.
// A write never fails, so that a full disk does not end a job.
type jobLog struct {
	mu    sync.Mutex
	out   io.Writer
	file  *os.File // nil without a file
	scrub func(string) string
}

// open opens the log file. A new job begins a new one, a job that goes on appends. Without such a job the
// file stays as it is.
func (l *jobLog) open(s jobs.Store, name, id string) error {
	path := s.LogPath(name)
	if path == "" {
		return nil // the runner refuses the name
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if rec, found, _ := s.Load(name); !found || rec.ID != id && rec.LaunchID != id {
		if _, err := s.PeekRequest(id); err != nil {
			return nil // the runner says so
		}
		flags |= os.O_TRUNC
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, flags, 0o600) //nolint:gosec // paths.db and a checked name
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.file = f
	return nil
}

func (l *jobLog) Write(b []byte) (int, error) {
	text := l.scrub(string(b))
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = io.WriteString(l.out, text) // see jobLog
	if l.file != nil {
		_, _ = l.file.WriteString(text)
	}
	return len(b), nil
}

// Close closes the file. A step that was left behind may still write.
func (l *jobLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close() // every line was written already
		l.file = nil
	}
}

// urlUser is the user part of a URL, which may have a password or a token in it.
var urlUser = regexp.MustCompile(`(\w+://)[^/\s@"']+@`)

// scrubber hides the secrets that an error or a hook may print: the password of the RCon, the URLs of the
// webhooks, and the user in any URL (a git remote).
func scrubber(cfg *config.Config, name string) func(string) string {
	var hide []string
	if checkedName := filepath.Base(name); checkedName == name {
		if b, err := os.ReadFile(filepath.Join(cfg.Paths.Secrets, "rcon", name)); err == nil { //nolint:gosec // dzo's own secrets directory
			hide = append(hide, strings.TrimSpace(string(b)))
		}
	}
	for _, w := range cfg.Notify.Discord {
		hide = append(hide, w.URL)
	}
	var pairs []string
	for _, s := range hide {
		if s != "" {
			pairs = append(pairs, s, "***")
		}
	}
	known := strings.NewReplacer(pairs...)
	return func(s string) string { return urlUser.ReplaceAllString(known.Replace(s), "$1***@") }
}

// scrubError is err without secrets: the record and the history of a job show it. An error without any
// stays as it is.
func scrubError(scrub func(string) string, err error) error {
	if err == nil {
		return nil
	}
	if text := scrub(err.Error()); text != err.Error() {
		return errors.New(text)
	}
	return err
}
