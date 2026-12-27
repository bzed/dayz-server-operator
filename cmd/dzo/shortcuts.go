// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/web"
)

// newStartCmd starts servers, each as a job.
func newStartCmd() *cobra.Command {
	var configPath string
	var all bool
	c := &cobra.Command{
		Use:   "start [<name> | --all]",
		Short: "Start an instance, or every instance one after another (--all)",
		Long: "Installs the mod updates that wait, starts the server and waits until it answers. This ends the " +
			"maintenance that dzo stop began. The start is a job of its own (a systemd unit): the command prints its log, " +
			"and Ctrl-C ends only the printing. --all starts every instance of the site, one after another: staggered " +
			"starts are gentler on the disk and the I/O. An instance that fails to start does not stop the others; the " +
			"command fails with the number of the instances that failed.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return fmt.Errorf("give an instance name or --all")
			}
			cfg, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			request := func(name string) (jobs.Request, error) {
				r := byHand(name, jobs.KindStart)
				r.Stagger = all
				_, err := resolve.Resolve(cfg, tree, name) // else the start fails, and everybody gets an alert
				return r, err
			}
			if all {
				return launchEvery(cmd, cfg, configPath, tree.InstanceNames(), false, request)
			}
			r, err := request(args[0])
			if err != nil {
				return err
			}
			return launchAndFollow(cmd, cfg, configPath, r)
		},
	}
	lifecycleFlags(c, &instance.Lifecycle{})
	systemdRunFlag(c)
	configFlag(c, &configPath)
	c.Flags().BoolVar(&all, "all", false, "every instance")
	return c
}

// lifecycleOf builds the systemctl runner from the --command and --user flags.
func lifecycleOf(cmd *cobra.Command) instance.Lifecycle {
	lc := instance.Lifecycle{UserMode: true}
	if u, err := cmd.Flags().GetBool("user"); err == nil {
		lc.UserMode = u
	}
	if s, err := cmd.Flags().GetString("command"); err == nil {
		lc.Command = s
	}
	return lc
}

// stopPlainly stops a server without a job and without its countdown, when there can be no job. cfg is nil if it
// does not load. stayDown is the choice of --no-start-after-reboot, which only a job can save.
func stopPlainly(ctx context.Context, cmd *cobra.Command, cfg *config.Config, name string, minutes int, stayDown bool, why error) error {
	warn := func(format string, a ...any) {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: "+format+"\n", a...)
	}
	countdown := "a countdown"
	if minutes > 0 {
		countdown = fmt.Sprintf("the countdown of %d minutes", minutes)
	}
	warn("%s stops at once, without %s: %v", name, countdown, why)
	const comesBack = "a restart that is under way or scheduled can start it again"
	if cfg == nil {
		warn("%s is not marked as in maintenance by this stop. Unless it was in maintenance before, %s", name, comesBack)
	} else {
		m, found, err := jobs.Store{Dir: cfg.Paths.DB}.Mark(name)
		void := false
		if found {
			state, serr := lifecycleOf(cmd).State(ctx, name)
			void = serr == nil && !instance.Down(state) && state != instance.StateQueued
		}
		switch {
		case void: // the server came up after it, and dzo watchdog may be about to remove it
			warn("the maintenance mark of %s is older than its last start and does not count: %s", name, comesBack)
		case err != nil:
			warn("the maintenance mark of %s cannot be read, and this stop did not change it: %v", name, err)
		case found:
			warn("%s stays in maintenance as it was: %s", name, describeMark(m))
		default:
			warn("%s is not marked as in maintenance, so %s", name, comesBack)
		}
		stayDown = stayDown && (err != nil || !found || void || m.StartAfterReboot)
	}
	if stayDown {
		warn("--no-start-after-reboot was not saved: %s can start again after a reboot of the host", name)
	}
	return lifecycleOf(cmd).Stop(ctx, name)
}

// describeMark says since when a server is in maintenance, who began it, and what a reboot does.
func describeMark(m jobs.Mark) string {
	text := "it starts again after a reboot of the host"
	if !m.StartAfterReboot {
		text = "it stays stopped after a reboot of the host"
	}
	if m.By != "" {
		text = "by " + m.By + ", " + text
	}
	if !m.Since.IsZero() {
		text = "since " + m.Since.Local().Format("2006-01-02 15:04") + " " + text
	}
	return text
}

// known refuses a name that is no server: a job would mark it as in maintenance. A server that is not in
// the site any more is one while it runs. If the site does not load, or systemd gives no answer, any name is
// good.
func known(cmd *cobra.Command, cfg *config.Config, name string) error {
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return nil
	}
	_, err = tree.Instance(name)
	if err == nil {
		return nil
	}
	if running, serr := lifecycleOf(cmd).IsRunning(cmd.Context(), name); serr != nil || running {
		return nil
	}
	return err
}

// newStopCmd stops servers, each as a job, and keeps them stopped.
func newStopCmd() *cobra.Command {
	var configPath string
	var countdown countdownFlags
	var graceful, cancel, all, stayDown bool
	c := &cobra.Command{
		Use:   "stop [<name> | --all] [--graceful | --minutes N --lock N --kick N --text T] [--no-start-after-reboot] [--cancel]",
		Short: "Stop an instance (or every instance) and keep it stopped; with a countdown option, announce, lock and kick the players first",
		Long: "Without options the server is stopped at once. --graceful, or any of --minutes, " +
			"--lock, --kick and --text, counts down in game like dzo restart: announcements, the lock against new " +
			"logins --lock minutes before the stop, the kick --kick minutes before it, then the stop. The values " +
			"that are not given come from the instance's restarts.announce. A stopped server is in maintenance: scheduled " +
			"restarts and the update check skip it until dzo start, dzo restart or dzo instance upgrade. After a reboot of the host it starts " +
			"again, unless --no-start-after-reboot is given. The stop is a job of its own (a systemd unit): the command " +
			"prints its log, and Ctrl-C ends only the printing. A stop replaces a restart that is counting down. If the job " +
			"cannot be launched, the server is stopped at once, without a countdown and without maintenance. --cancel " +
			"ends a countdown and unlocks the server. --all takes every instance of the site: the stops run at the same " +
			"time, so every server stops together, and each one counts down with its own restarts.announce values " +
			"(the flags override them for every instance). A server that is in maintenance already keeps the time, the person and " +
			"the message of its maintenance, and also that it stays stopped after a reboot. An instance that fails does not stop the others; the " +
			"command fails with the number of the instances that failed.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return fmt.Errorf("give an instance name or --all")
			}
			counting := graceful || countdown.given(cmd)
			cfg, err := config.Load(configPath)
			switch {
			case err != nil && !all && !counting && !cancel:
				return stopPlainly(cmd.Context(), cmd, nil, args[0], 0, stayDown, err) // a stop is always possible
			case err != nil:
				return err
			case !all && cancel:
				ctx, stop := interruptible(cmd)
				defer stop()
				return silent(cmd, cancelCountdown(ctx, cmd, launcherOf(cmd, cfg, configPath), args[0]))
			}
			if !all && !counting {
				if err := known(cmd, cfg, args[0]); err != nil {
					return err
				}
				r := byHand(args[0], jobs.KindStop)
				r.StartAfterReboot = !stayDown
				return launchAndFollow(cmd, cfg, configPath, r)
			}
			tree, err := site.LoadTree(cfg.Paths.Site)
			if err != nil {
				return err
			}
			if cancel {
				return cancelEvery(cmd, launcherOf(cmd, cfg, configPath), tree.InstanceNames())
			}
			request := func(name string) (jobs.Request, error) {
				r := byHand(name, jobs.KindStop)
				r.StartAfterReboot, r.KeepMark = !stayDown, all
				if !counting {
					return r, nil
				}
				inst, err := resolve.Resolve(cfg, tree, name)
				if err == nil {
					r.Timeline = countdown.timeline(cmd, inst.Restarts.Announce, "")
				}
				return r, err
			}
			if all {
				return launchEvery(cmd, cfg, configPath, tree.InstanceNames(), true, request)
			}
			r, err := request(args[0])
			if err != nil {
				return err
			}
			return launchAndFollow(cmd, cfg, configPath, r)
		},
	}
	lifecycleFlags(c, &instance.Lifecycle{})
	systemdRunFlag(c)
	configFlag(c, &configPath)
	c.Flags().BoolVar(&all, "all", false, "every instance")
	c.Flags().BoolVar(&graceful, "graceful", false, "count down with restarts.announce before stopping")
	countdown.add(c, "stop", "Server shutdown")
	c.Flags().BoolVar(&stayDown, "no-start-after-reboot", false, "keep the server stopped after a reboot of the host too")
	c.Flags().BoolVar(&cancel, "cancel", false, "cancel a stop (or restart) that is counting down, and unlock the server")
	return c
}

// newLogsCmd shows the server console of an instance from the user's journal.
func newLogsCmd() *cobra.Command {
	var follow bool
	var lines int
	var journalctl string
	c := &cobra.Command{
		Use:   "logs <name>",
		Short: "Show the server console of an instance (the unit's journal); rotate, archive and crash-summary handle the profile logs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a := []string{"--user", "-u", "dzo-" + args[0] + ".service", "-n", strconv.Itoa(lines), "--no-pager"}
			if follow {
				a = append(a, "-f")
			}
			j := exec.CommandContext(cmd.Context(), journalctl, a...) //nolint:gosec // our own unit name, the binary is a flag for tests
			j.Stdout, j.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return j.Run()
		},
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep following the console")
	c.Flags().IntVarP(&lines, "lines", "n", 100, "how many lines to show first")
	c.Flags().StringVar(&journalctl, "journalctl", "journalctl", "journalctl binary to run")
	c.AddCommand(newLogsRotateCmd(), newLogsArchiveCmd(), newLogsCrashSummaryCmd())
	return c
}

func newSiteCmd() *cobra.Command {
	c := &cobra.Command{Use: "site", Short: "The site repository: pull, validate, status, commit"}
	c.AddCommand(newSitePullCmd(), newSiteValidateCmd(), newSiteStatusCmd(), newSiteCommitCmd(), newSiteSaveCmd())
	return c
}

func newSitePullCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "pull",
		Short: "Clone the site repository, or fast-forward it to the remote branch",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			branch := cfg.Site.Branch
			if branch == "" {
				branch = "main"
			}
			unlock, err := site.Lock(cmd.Context(), cfg.Paths.DB)
			if err != nil {
				return err
			}
			defer unlock()
			r := &site.Repo{Dir: cfg.Paths.Site, RemoteURL: cfg.Site.Remote, Branch: branch, DeployKeyPath: cfg.Site.DeployKeyPath, AutoPush: cfg.Site.AutoPush}
			if r.Cloned() {
				err = r.Pull(cmd.Context())
			} else {
				err = r.Clone(cmd.Context())
			}
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "site %s is up to date (%s)\n", cfg.Paths.Site, branch)
			return nil
		},
	}
	configFlag(c, &configPath)
	return c
}

func newSiteValidateCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "validate",
		Short: "Load the site repository and resolve every instance; warn about update time ranges that dzo cannot read",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			failed := 0
			// The stylesheet the web interface serves, so an override changes which icons are known.
			css, err := web.VendorFile(cfg.Web.Assets, "fork-awesome/css/fork-awesome.css")
			if err != nil {
				return fmt.Errorf("read the Fork Awesome stylesheet: %w", err)
			}
			icons := admin.IconNames(css)
			// A range that the update check cannot read makes it report the instance as failed and
			// start no update restart for it, so it is named here.
			for _, name := range tree.InstanceNames() {
				for _, w := range rangeWarnings(name+": ", tree.Instances[name].Updates) {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), w)
				}
			}
			for _, w := range rangeWarnings("site.yaml: defaults.", tree.Site.Defaults.Updates) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			for _, name := range tree.InstanceNames() {
				inst, err := resolve.Resolve(cfg, tree, name)
				if err != nil {
					failed++
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%-20s FAILED: %v\n", name, err)
					continue
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%-20s ok\n", name)
				for _, w := range debugClientWarnings(name, tree.Instances[name].Mods) {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), w)
				}
				for _, ic := range admin.UnknownIcons(inst.AdminMap.Watch, icons) {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: admin_map icon %q is not in the Fork Awesome font dzo serves; the map shows a dot instead\n", name, ic)
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d instance(s) do not resolve", failed)
			}
			return nil
		},
	}
	configFlag(c, &configPath)
	return c
}

// rangeWarnings are the warnings for the time ranges of quiet_hours and window that the update
// check cannot read. where is what stands in front of "updates.<key>": the instance with ": ", or
// "site.yaml: defaults.".
func rangeWarnings(where string, u site.UpdatesConfig) []string {
	var out []string
	for _, key := range []struct {
		name   string
		ranges []string
	}{{"quiet_hours", u.QuietHours}, {"window", u.Window}} {
		for _, r := range key.ranges {
			if _, _, err := product.ParseRange(r); err != nil {
				out = append(out, fmt.Sprintf("warning: %supdates.%s: %v", where, key.name, err))
			}
		}
	}
	return out
}

func siteRepo(configPath string) (*site.Repo, *config.Config, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, nil, err
	}
	branch := cfg.Site.Branch
	if branch == "" {
		branch = "main"
	}
	r := &site.Repo{Dir: cfg.Paths.Site, RemoteURL: cfg.Site.Remote, Branch: branch, DeployKeyPath: cfg.Site.DeployKeyPath, AutoPush: cfg.Site.AutoPush}
	if !r.Cloned() {
		return nil, nil, fmt.Errorf("the site checkout %s does not exist yet: dzo site pull", cfg.Paths.Site)
	}
	return r, cfg, nil
}

func newSiteStatusCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "status",
		Short: "Uncommitted changes in the site checkout (dzo mod add and friends edit it) and its place on the branch",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, _, err := siteRepo(configPath)
			if err != nil {
				return err
			}
			out, err := r.Status(cmd.Context())
			if err != nil {
				return err
			}
			_, _ = fmt.Fprint(cmd.OutOrStdout(), out)
			return nil
		},
	}
	configFlag(c, &configPath)
	return c
}

func newSiteCommitCmd() *cobra.Command {
	var configPath, message string
	var push bool
	c := &cobra.Command{
		Use:   "commit -m <message> [--push]",
		Short: "Commit the changes in the site checkout, and push them with --push (or site.auto_push)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, cfg, err := siteRepo(configPath)
			if err != nil {
				return err
			}
			if push {
				r.AutoPush = true
			}
			unlock, err := site.Lock(cmd.Context(), cfg.Paths.DB)
			if err != nil {
				return err
			}
			defer unlock()
			out := cmd.OutOrStdout()
			done, err := r.Commit(cmd.Context(), message, "")
			if err != nil {
				return err
			}
			if done {
				if err := r.Push(cmd.Context()); err != nil {
					return err
				}
				_, _ = fmt.Fprintln(out, "committed")
				return nil
			}
			if !r.AutoPush {
				_, _ = fmt.Fprintln(out, "nothing to commit")
				return nil
			}
			// A commit that an earlier run made, or one whose push failed, goes out now.
			ahead, err := r.Unpushed(cmd.Context())
			if err != nil {
				return err
			}
			if ahead == 0 {
				_, _ = fmt.Fprintln(out, "nothing to commit")
				return nil
			}
			if err := r.Push(cmd.Context()); err != nil {
				return err
			}
			commits := "commits"
			if ahead == 1 {
				commits = "commit"
			}
			_, _ = fmt.Fprintf(out, "pushed %d %s\n", ahead, commits)
			return nil
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVarP(&message, "message", "m", "", "commit message")
	c.Flags().BoolVar(&push, "push", false, "push the branch to the remote, also the commits that the checkout has already")
	_ = c.MarkFlagRequired("message")
	return c
}
