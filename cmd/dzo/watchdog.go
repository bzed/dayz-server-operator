// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// watchdogLimit bounds the work on one server, so that one that hangs does not keep the others waiting.
const watchdogLimit = 45 * time.Second

// newWatchdogCmd is what dzo-watchdog.timer runs every minute.
func newWatchdogCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "watchdog",
		Short: "Finish or undo what a dead restart job left behind (dzo-watchdog.timer runs this every minute)",
		Long: "Looks for restart, stop and start jobs that have not ended and have no service any more, for example after a " +
			"reboot of the host. In the countdown the server is unlocked and keeps running. After that the job is started again, " +
			"once; if it dies again, the server is started without it. An alert goes out in each case. The command also starts the " +
			"servers in maintenance after a reboot of the host (not those with --no-start-after-reboot), and ends the maintenance " +
			"of a server that runs. A server whose job runs is left alone. If another dzo watchdog runs, this one does nothing. A " +
			"server that fails does not stop the others; the command fails with the number of the instances that failed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			return runWatchdog(cmd, cfg, configPath)
		},
	}
	configFlag(c, &configPath)
	return c
}

func runWatchdog(cmd *cobra.Command, cfg *config.Config, configPath string) error {
	l := launcherOf(cmd, cfg, configPath)
	unlock, ok, err := l.Store.LockWatchdog()
	if err != nil {
		return err
	}
	if !ok {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "another dzo watchdog is running")
		return nil
	}
	defer unlock()

	names, namesErr := l.Store.Names()
	tree, treeErr := site.LoadTree(cfg.Paths.Site)
	if treeErr == nil {
		names = append(names, tree.InstanceNames()...)
		slices.Sort(names)
		names = slices.Compact(names)
	} else {
		printWarnings(cmd.ErrOrStderr(), []string{"the site does not load, only the servers that had a job are looked at: " + treeErr.Error()})
	}
	resolved := func(name string) (*resolve.Instance, error) {
		if treeErr != nil {
			return nil, treeErr
		}
		return resolve.Resolve(cfg, tree, name)
	}
	boot, err := jobs.BootID()
	if err != nil {
		printWarnings(cmd.ErrOrStderr(), []string{err.Error()})
	}
	w := jobs.Watchdog{Store: l.Store, Server: l.LC, Launcher: l, BootID: boot, Now: l.Now}
	failed := 0
	for _, name := range names {
		logf := func(format string, a ...any) {
			say(cmd.ErrOrStderr(), name, "%s", scrubber(cfg, name)(fmt.Sprintf(format, a...)))
		}
		shown := recordError(cfg, name, "the log of dzo-watchdog", logf)
		w.Log = logf
		w.Unlock = func(ctx context.Context, name string) error {
			inst, err := resolved(name)
			if err != nil {
				return shown(err)
			}
			dial, err := jobDialer(cfg, inst, logf)
			if err != nil {
				return shown(err)
			}
			return shown(jobs.Unlock(ctx, dial))
		}
		w.PutBack = func(ctx context.Context, r jobs.Record) error {
			if r.PrevBuild != "" { // as after an upgrade that failed
				if err := unpin(cfg, name, r.PrevBuild); err != nil {
					logf("%v", err)
				}
			}
			return shown(putBack(ctx, cmd, cfg, configPath, name, r.PrevBuild, l.LC))
		}
		w.Alert = func(ctx context.Context, name, what string) {
			send := newNotifier(cfg)
			if send == nil {
				return
			}
			ev := notify.Event{Kind: notify.KindJobFailed, Instance: name, Data: map[string]any{"Job": "of " + name, "Error": scrubber(cfg, name)(what)}}
			if inst, err := resolved(name); err == nil {
				ev.Targets = inst.Notify.Discord
			}
			if err := send(ctx, ev); err != nil {
				logf("notification failed: %v", err)
			}
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), watchdogLimit)
		err := w.Check(ctx, name)
		cancel()
		if err != nil {
			logf("%v", err)
			failed++
		}
	}
	if namesErr != nil {
		return namesErr
	}
	if failed > 0 {
		return fmt.Errorf("the watchdog failed for %d instance(s)", failed)
	}
	return nil
}
