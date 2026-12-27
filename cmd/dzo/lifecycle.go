// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/mission"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/quadlet"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// confirm asks for an explicit "yes" on stdin before something destructive; yes (a --yes flag)
// answers for scripts.
func confirm(cmd *cobra.Command, yes bool, what string) error {
	if yes {
		return nil
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\nType 'yes' to continue: ", what)
	line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("aborted")
	}
	return nil
}

// removeStorage deletes the persistence of an instance: everything below its storage/<map> directory.
func removeStorage(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return 0, err
		}
	}
	return len(entries), nil
}

// syncUnits is `dzo units sync` and `dzo instance apply`. A step that systemd refuses is an error, after all others
// were tried. That of dzo serve is one only with needServe: by hand it is a warning, because the units are right.
func syncUnits(cmd *cobra.Command, configPath, quadletDir, unitDir string, deploy []string, dry, needServe bool) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return err
	}
	o := unitOptions(cfg, configPath, quadletDir, unitDir)
	o.Deploy = deploy
	lc := instance.Lifecycle{UserMode: true}
	reload := func(context.Context) error { return nil }
	if !dry {
		reload = serveReload(cmd.Context(), lc)
	}
	res, err := units.Sync(cmd.Context(), o, tree, lc, dry)
	out := cmd.OutOrStdout()
	verb := "wrote"
	if dry {
		verb = "would write"
	}
	for _, w := range res.Written {
		_, _ = fmt.Fprintf(out, "%s %s\n", verb, w)
	}
	for _, r := range res.Removed {
		_, _ = fmt.Fprintf(out, "removed %s\n", r)
	}
	printWarnings(cmd.ErrOrStderr(), res.Warnings)
	if err != nil {
		return err
	}
	if len(res.Written) == 0 && len(res.Removed) == 0 {
		_, _ = fmt.Fprintln(out, "units are up to date")
	}
	failed := res.Failed
	// Also without a changed file: the site may have changed.
	if err := reload(cmd.Context()); err != nil && needServe {
		failed = append(failed, err)
	} else if err != nil {
		printWarnings(cmd.ErrOrStderr(), []string{err.Error()})
	}
	return errors.Join(failed...)
}

// serveReloadLimit bounds each look at dzo serve, and its reload.
const serveReloadLimit = 30 * time.Second

// serveReload looks whether dzo serve runs, before the units are written, and returns what tells that one to read
// the site again after that. One that the sync starts reads the new site by itself.
func serveReload(ctx context.Context, lc instance.Lifecycle) (reload func(context.Context) error) {
	const unit = "dzo-serve.service"
	runs := func(ctx context.Context) (bool, error) {
		state, err := lc.UnitState(ctx, unit)
		return err == nil && (state == "active" || state == "reloading"), err
	}
	ctx, cancel := context.WithTimeout(ctx, serveReloadLimit)
	defer cancel()
	before, err := runs(ctx)
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, serveReloadLimit)
		defer cancel()
		if err == nil && before {
			before, err = runs(ctx)
		}
		if err == nil && before {
			err = lc.Reload(ctx, unit)
		}
		if err != nil {
			return fmt.Errorf("reloading %s: %w", unit, err)
		}
		return nil
	}
}

func newInstanceCreateCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an instance from the site repository: its subvolume, the pristine mission, the first live mission",
		Long: "The first render of an instance. It fails if the instance exists already (dzo instance render updates " +
			"one that does). Nothing is started: `dzo instance apply <name>` writes the units, `dzo start <name>` starts it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			if _, err := os.Lstat(inst.Paths.Root); err == nil {
				return fmt.Errorf("instance %s exists (%s); dzo instance render updates it", inst.Name, inst.Paths.Root)
			}
			if len(inst.Missing) > 0 {
				return fmt.Errorf("instance %s is not installed completely: %s", inst.Name, strings.Join(inst.Missing, "; "))
			}
			if err := renderInstance(cmd, cfg, inst, false, false); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "created %s; next: dzo instance apply %s && dzo start %s\n", inst.Name, inst.Name, inst.Name)
			return nil
		},
	}
	configFlag(c, &configPath)
	return c
}

func newInstanceApplyCmd() *cobra.Command {
	var configPath string
	var dry bool
	c := &cobra.Command{
		Use:   "apply <name>",
		Short: "Write the units and timers of an instance (and of the host) with the current generations",
		Long: "dzo units sync with the instance's pending mod generations deployed. A running server keeps what it " +
			"runs until it is restarted. A dzo serve that runs is reloaded. The server build is not changed (dzo instance upgrade does that).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			inst, err := tree.Instance(args[0])
			if err != nil {
				return err
			}
			for _, w := range debugClientWarnings(args[0], inst.Mods) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			return syncUnits(cmd, configPath, "", "", []string{args[0]}, dry, false)
		},
	}
	configFlag(c, &configPath)
	c.Flags().BoolVar(&dry, "dry-run", false, "only say what would change")
	return c
}

func newInstanceUpgradeCmd() *cobra.Command {
	var configPath, build string
	var dry, wipe, yes bool
	var countdown countdownFlags
	c := &cobra.Command{
		Use:   "upgrade <name> --build <buildid> [--wipe] [--dry-run]",
		Short: "Switch an instance to another installed server build: announce, stop, snapshot, wipe, switch, render, start",
		Long: "An instance runs the server build it was deployed with; a newer build (dzo product update) waits until you " +
			"upgrade each instance explicitly. --dry-run shows the render plan for the new build. --wipe also deletes the world (the persistence) after a destructive snapshot. " +
			"The upgrade is a restart job like that of dzo restart: Ctrl-C ends only the printing of its log, and dzo restart <name> --cancel ends the countdown. " +
			"It installs the mod updates that wait, starts a server that is down too, and ends the maintenance that dzo stop began.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			if len(inst.Missing) > 0 {
				return fmt.Errorf("instance %s is not installed completely: %s", inst.Name, strings.Join(inst.Missing, "; "))
			}
			store := product.ProductStore(cfg.Paths.Cache, inst.Product.Name)
			gens, _ := store.Generations()
			if !slices.Contains(gens, build) {
				return fmt.Errorf("build %q of %s is not installed (installed: %s); dzo product update downloads one", build, inst.Product.Name, strings.Join(gens, ", "))
			}
			if build == inst.Product.Build {
				return fmt.Errorf("instance %s runs build %s already", inst.Name, build)
			}
			out := cmd.OutOrStdout()
			newDir := filepath.Join(store.Root, build)
			_, _ = fmt.Fprintf(out, "upgrade %s: build %s -> %s%s\n", inst.Name, inst.Product.Build, build, map[bool]string{true: ", with a wipe", false: ""}[wipe])
			if dry {
				cp := *inst
				cp.Product.Build, cp.Product.Dir = build, newDir
				return renderInstance(cmd, cfg, &cp, true, false)
			}
			if wipe {
				if err := confirm(cmd, yes, "This deletes the world (persistence) of "+inst.Name+" after a snapshot."); err != nil {
					return err
				}
			}
			r := byHand(inst.Name, jobs.KindRestart)
			r.Reason, r.Build, r.PrevBuild, r.Wipe = jobs.ReasonUpgrade, build, inst.Product.Build, wipe
			r.Timeline = countdown.timeline(cmd, inst.Restarts.Announce, inst.Restarts.Announce.Text)
			return launchAndFollow(cmd, cfg, configPath, r)
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVar(&build, "build", "", "the installed build to switch to (required)")
	c.Flags().BoolVar(&dry, "dry-run", false, "show the render plan for the new build, change nothing")
	c.Flags().BoolVar(&wipe, "wipe", false, "also delete the world (persistence) after a destructive snapshot")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation (with --wipe)")
	c.Flags().BoolVar(&countdown.now, "now", false, "no countdown: lock, kick and switch at once")
	countdown.add(c, "restart", "restarts.announce.text")
	systemdRunFlag(c)
	_ = c.MarkFlagRequired("build")
	return c
}

// upgradeFunc is what an upgrade does while the server is down: pre_update hooks, the snapshots, the
// wipe, the pin to the new build and the unit that runs it, post_update hooks. The build, the one before
// and the wipe are in the record of the job. A failure puts the pin and the unit back, and the server
// starts again as it was, see holdBack. Mod updates that wait come with it, as with every restart.
func upgradeFunc(cmd *cobra.Command, cfg *config.Config, configPath, name string, lc instance.Lifecycle) downFunc {
	return func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) (mods []string, err error) {
		switched := done(pointUnits)
		defer func() {
			if err == nil || switched {
				return
			}
			if r.PrevBuild != "" { // also the pin that a process before this one has set
				err = errors.Join(err, unpin(cfg, name, r.PrevBuild))
			}
			err = holdBack(ctx, cmd, cfg, configPath, name, r.PrevBuild, lc, err)
		}()
		if r.PrevBuild == "" {
			return nil, fmt.Errorf("the request does not name the build to go back to, %s", unchanged(done))
		}
		d, err := newDowntime(cmd, cfg, configPath, name, lc, r, done, finish)
		if err != nil {
			return nil, err
		}
		out := cmd.OutOrStdout()
		if !switched { // Resolve falls back to the newest build if the pinned one is gone
			gens, err := product.ProductStore(cfg.Paths.Cache, d.inst.Product.Name).Generations()
			if err != nil {
				return nil, err
			}
			if !slices.Contains(gens, r.Build) {
				return nil, fmt.Errorf("build %q of %s is not installed, %s", r.Build, d.inst.Product.Name, unchanged(done))
			}
		}
		if r.Wipe && !done(pointDestructive) {
			if err := backup.Check(cfg, d.inst); err != nil {
				return nil, fmt.Errorf("no wipe without a snapshot, %s: %w", unchanged(done), err)
			}
		}
		if err := d.preUpdate(ctx, map[string]any{"build": r.Build}); err != nil {
			return nil, err
		}
		if !done(pointSnapshot) {
			mods = d.waiting()
			reasons := []backup.Reason{backup.Update}
			// A list that the server did not run is a change of the world too: DayZ deletes the items of a
			// mod that is gone from it at the next start.
			if added, removed := units.ListChanged(d.inst); len(mods) > 0 || len(added) > 0 || len(removed) > 0 {
				reasons = append(reasons, backup.ModUpdate)
			}
			if err := d.note(mods); err != nil {
				return nil, err
			}
			if err := d.point(pointSnapshot, func() error { return d.snapshot(ctx, unchanged(d.done), reasons...) }); err != nil {
				return nil, err
			}
		}
		if r.Wipe {
			if err := d.point(pointDestructive, func() error {
				res, err := backup.For(cfg, d.inst).Create(ctx, backup.Destructive)
				if err != nil {
					return fmt.Errorf("the destructive snapshot failed, nothing was wiped: %w", err)
				}
				_, _ = fmt.Fprintf(out, "snapshot %s (destructive)\n", res.Snapshot.ID)
				printWarnings(cmd.ErrOrStderr(), res.Warnings)
				return nil
			}); err != nil {
				return nil, err
			}
			if err := d.point(pointWipe, func() error {
				n, err := removeStorage(d.inst.Paths.Storage)
				if err != nil {
					return fmt.Errorf("wiping %s: %w", d.inst.Paths.Storage, err)
				}
				_, _ = fmt.Fprintf(out, "wiped %s (%d entries)\n", d.inst.Paths.Storage, n)
				return nil
			}); err != nil {
				return nil, err
			}
		}
		for {
			if mods, err = d.lookAgain(); err != nil {
				return nil, err
			}
			// The first mods came after the snapshot, which was not for them. An update snapshot or the one
			// before a wipe covers them, both are of the same world.
			if len(mods) > 0 && len(d.noted) == 0 && !r.Wipe && !slices.Contains(d.inst.Backup.Before, string(backup.Update)) {
				if err := d.snapshot(ctx, unchanged(d.done), backup.ModUpdate); err != nil {
					return nil, err
				}
				if mods, err = d.lookAgain(); err != nil {
					return nil, err
				}
			}
			if err := d.note(mods); err != nil {
				return nil, err
			}
			err := d.point(pointUnits, func() error {
				if err := resolve.PinBuild(d.inst.Paths.Runtime, r.Build); err != nil {
					return err
				}
				if err := d.syncUnits(ctx, mods); err != nil {
					return err
				}
				switched = true
				_, _ = fmt.Fprintf(out, "%s now runs build %s\n", name, r.Build)
				return nil
			})
			if errors.Is(err, errMoreMods) {
				continue
			}
			if errors.Is(err, errSiteChanged) {
				if rerr := d.reload(); rerr != nil {
					d.sayNotUsed(rerr) // the job goes on with the site that it read
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			break
		}
		return mods, d.postUpdate(ctx, map[string]any{"build": r.Build})
	}
}

// unpin pins an instance to the build before an upgrade again, whatever the pin is now: a kill may have
// left anything.
func unpin(cfg *config.Config, name, build string) error {
	runtime := filepath.Join(cfg.Paths.Instances, name, "runtime")
	b, err := os.ReadFile(resolve.BuildPinFile(runtime))
	if err == nil && strings.TrimSpace(string(b)) == build {
		return nil
	}
	if _, err := os.Stat(runtime); errors.Is(err, fs.ErrNotExist) {
		return nil // there is no instance to pin
	}
	if err := resolve.PinBuild(runtime, build); err != nil {
		return fmt.Errorf("pinning %s to build %s again: %w", name, build, err)
	}
	return nil
}

func newInstanceModsCmd() *cobra.Command {
	c := &cobra.Command{Use: "mods", Short: "The mod list of an instance and its order"}
	var configPath string
	list := &cobra.Command{
		Use:   "list <name>",
		Short: "List the mods in load (and merge precedence) order",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			for i, m := range inst.Mods {
				kind := "-mod"
				if m.Server {
					kind = "-servermod"
				}
				gen := m.Generation
				if gen == "" {
					gen = "not installed"
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%2d  %-12s %-11s %s\n", i+1, m.Name, kind, gen)
			}
			return nil
		},
	}
	var before, after string
	move := &cobra.Command{
		Use:   "move <name> <id | local name> (--before <other> | --after <other>)",
		Short: "Move a mod in the list of instance.yaml; the order is the load order",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (before == "") == (after == "") {
				return errors.New("give --before or --after, one of them")
			}
			cfg, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			if _, err := tree.Instance(args[0]); err != nil {
				return err
			}
			other, isAfter := before, false
			if after != "" {
				other, isAfter = after, true
			}
			path := filepath.Join(tree.Dir, "instances", args[0], "instance.yaml")
			return editModList(cmd.Context(), cfg, path, func(file []byte) (configedit.Edit, error) {
				return moveEdit(path, file, args[1], other, isAfter)
			}, func() error { return site.MoveMod(path, args[1], other, isAfter) })
		},
	}
	move.Flags().StringVar(&before, "before", "", "put the mod right before this one")
	move.Flags().StringVar(&after, "after", "", "put the mod right after this one")
	configFlag(list, &configPath)
	configFlag(move, &configPath)
	c.AddCommand(list, move)
	return c
}

func newModRemoveCmd() *cobra.Command {
	var configPath, instName string
	c := &cobra.Command{
		Use:   "remove <workshop id | local name> --instance <name>",
		Short: "Remove a mod from an instance's mod list in the site repo",
		Long: "Edits instance.yaml (its comments are kept, the change is left uncommitted). The mod stays in the cache " +
			"until nothing uses it (dzo update gc); the server drops it at the next dzo restart or dzo start.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			if _, err := tree.Instance(instName); err != nil {
				return err
			}
			path := filepath.Join(tree.Dir, "instances", instName, "instance.yaml")
			return editModList(cmd.Context(), cfg, path, func(file []byte) (configedit.Edit, error) {
				return removeEdit(path, file, args[0])
			}, func() error { return site.RemoveMod(path, args[0]) })
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVar(&instName, "instance", "", "instance to remove the mod from (required)")
	_ = c.MarkFlagRequired("instance")
	return c
}

// --- mission ---------------------------------------------------------------------------------

func newMissionUpdateCmd() *cobra.Command {
	var configPath string
	var dry bool
	c := &cobra.Command{
		Use:   "update <name>",
		Short: "Fetch a new pristine mission from its git or install source and show what changed",
		Long: "The source is a git repository or the installed server build (mission_source.install). The command prints a change report: " +
			"the old and new version and the files that differ. Only servermpmissions/ changes: the live mission follows on the next render. With --dry-run the pristine mission " +
			"of the instance is left alone and the plan is computed against the freshly fetched one.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			src := inst.Mission.Source
			cp := *inst
			dest := inst.Paths.Pristine
			if dry {
				tmp, err := os.MkdirTemp("", "dzo-pristine-")
				if err != nil {
					return err
				}
				defer os.RemoveAll(tmp) //nolint:errcheck // scratch
				dest = filepath.Join(tmp, "pristine")
				cp.Paths.Pristine = dest
			}
			up, err := mission.UpdatePristine(cmd.Context(), src, inst.Product.Dir, inst.Product.Build, dest, inst.Paths.Pristine)
			if err != nil {
				return err
			}
			printUpdate(cmd, up)
			return renderInstance(cmd, cfg, &cp, true, false)
		},
	}
	configFlag(c, &configPath)
	c.Flags().BoolVar(&dry, "dry-run", false, "fetch to a scratch directory and only show the plan")
	return c
}

func newMissionInitCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:   "init <name>",
		Short: "Create the live mission from the pristine one (once; an existing live mission is never touched)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			if _, err := os.Stat(inst.Paths.Live); err == nil {
				return fmt.Errorf("the live mission %s exists; dzo instance render updates it, dzo mission reinit recreates it", inst.Paths.Live)
			}
			return renderInstance(cmd, cfg, inst, false, false)
		},
	}
	configFlag(c, &configPath)
	return c
}

func newMissionRollbackCmd() *cobra.Command {
	var configPath string
	var list bool
	c := &cobra.Command{
		Use:   "rollback <name> [<time>]",
		Short: "Restore the managed mission files that an earlier render overwrote (from filehistory/)",
		Long: "<time> is the start of a filehistory set name (see --list); without it the newest set is used. A rollback holds " +
			"until the next render: make lasting changes in the pristine mission or an overlay.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if list {
				sets, err := mission.HistorySets(inst.Paths.FileHistory)
				for _, s := range sets {
					_, _ = fmt.Fprintln(out, s)
				}
				return err
			}
			ts := ""
			if len(args) == 2 {
				ts = args[1]
			}
			m, err := mission.LoadManifest(inst.Paths.Manifest)
			if err != nil {
				return err
			}
			set, restored, err := mission.Rollback(inst.Paths.FileHistory, inst.Paths.Live, m, ts)
			if err != nil {
				return err
			}
			if err := m.Save(inst.Paths.Manifest); err != nil {
				return err
			}
			for _, r := range restored {
				_, _ = fmt.Fprintf(out, "restored %s\n", r)
			}
			_, _ = fmt.Fprintf(out, "rolled back to %s (%d files); the next render replaces them again\n", set, len(restored))
			return nil
		},
	}
	configFlag(c, &configPath)
	c.Flags().BoolVar(&list, "list", false, "list the filehistory sets and stop")
	return c
}

func newMissionReinitCmd() *cobra.Command {
	var configPath string
	var yes bool
	c := &cobra.Command{
		Use:   "reinit <name>",
		Short: "Recreate the live mission from the pristine one (destructive: asks, and snapshots first)",
		Long: "The only mission command that deletes the live mission. The server must be stopped. A destructive snapshot is " +
			"taken first and the command refuses to go on without one. The world (persistence) is not part of the mission " +
			"and stays.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			l := launcherOf(cmd, cfg, configPath)
			if err := refuseWhileBusy(cmd.Context(), l, inst.Name); err != nil {
				return err
			}
			active, err := l.LC.IsRunning(cmd.Context(), inst.Name)
			if err != nil {
				return err
			}
			if active {
				return fmt.Errorf("instance %s is running: stop it first", inst.Name)
			}
			if _, err := os.Stat(inst.Paths.Live); err != nil {
				return fmt.Errorf("there is no live mission to recreate (dzo mission init creates one)")
			}
			if err := backup.Check(cfg, inst); err != nil {
				return fmt.Errorf("no reinit without a snapshot: %w", err)
			}
			if err := confirm(cmd, yes, "This deletes the live mission of "+inst.Name+" ("+inst.Paths.Live+") and recreates it from the pristine mission."); err != nil {
				return err
			}
			if err := refuseWhileBusy(cmd.Context(), l, inst.Name); err != nil { // the answer took its time
				return err
			}
			res, err := backup.For(cfg, inst).Create(cmd.Context(), backup.Destructive)
			if err != nil {
				return fmt.Errorf("the snapshot failed, nothing was deleted: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "snapshot %s (destructive)\n", res.Snapshot.ID)
			if err := os.RemoveAll(inst.Paths.Live); err != nil {
				return err
			}
			if err := os.Remove(inst.Paths.Manifest); err != nil && !os.IsNotExist(err) {
				return err
			}
			return renderInstance(cmd, cfg, inst, false, false)
		},
	}
	configFlag(c, &configPath)
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return c
}

// --- wipe, shell, exec -----------------------------------------------------------------------

func newWipeCmd() *cobra.Command {
	var configPath string
	var yes, restart, noSnapshot bool
	c := &cobra.Command{
		Use:   "wipe <name>",
		Short: "Delete the world (the persistence) of an instance: asks, snapshots first",
		Long: "Removes everything below the instance's storage/<map> directory. The server must be stopped, or pass --restart " +
			"to stop it for the wipe and start it again. A destructive snapshot is taken first (--no-snapshot skips it, " +
			"which is the only way to wipe an instance that is not on btrfs).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			l := launcherOf(cmd, cfg, configPath)
			if err := refuseWhileBusy(cmd.Context(), l, inst.Name); err != nil {
				return err
			}
			active, err := l.LC.IsRunning(cmd.Context(), inst.Name)
			if err != nil {
				return err
			}
			if active && !restart {
				return fmt.Errorf("instance %s is running: stop it first, or use --restart", inst.Name)
			}
			if !noSnapshot {
				if err := backup.Check(cfg, inst); err != nil {
					return fmt.Errorf("no wipe without a snapshot (--no-snapshot skips it): %w", err)
				}
			}
			if err := confirm(cmd, yes, "This deletes the world (persistence) of "+inst.Name+" in "+inst.Paths.Storage+"."); err != nil {
				return err
			}
			if err := refuseWhileBusy(cmd.Context(), l, inst.Name); err != nil { // the answer took its time
				return err
			}
			if active {
				if err := l.LC.Stop(cmd.Context(), inst.Name); err != nil {
					return err
				}
			}
			out := cmd.OutOrStdout()
			if !noSnapshot {
				res, err := backup.For(cfg, inst).Create(cmd.Context(), backup.Destructive)
				if err != nil {
					return fmt.Errorf("the snapshot failed, nothing was deleted: %w", err)
				}
				_, _ = fmt.Fprintf(out, "snapshot %s (destructive)\n", res.Snapshot.ID)
			}
			n, err := removeStorage(inst.Paths.Storage)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "wiped %s (%d entries)\n", inst.Paths.Storage, n)
			if active {
				if err := endMaintenance(cmd, l, inst.Name); err != nil {
					return err
				}
				return l.LC.Start(cmd.Context(), inst.Name)
			}
			return nil
		},
	}
	configFlag(c, &configPath)
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	c.Flags().BoolVar(&restart, "restart", false, "stop a running instance for the wipe and start it again")
	c.Flags().BoolVar(&noSnapshot, "no-snapshot", false, "wipe without a snapshot first")
	return c
}

// podmanVolume renders a quadlet volume as the argument of podman run -v.
func podmanVolume(v quadlet.Volume) string {
	s := v.Source + ":" + v.Destination
	switch {
	case v.Overlay:
		s += ":O"
	case v.ReadOnly:
		s += ":ro"
	}
	return s
}

func newShellCmd() *cobra.Command {
	var configPath, podman, network string
	c := &cobra.Command{
		Use:   "shell <name> [-- command...]",
		Short: "A debug container with the mounts of the instance and a shell, without starting the server",
		Long: "Runs the instance's image with the same mounts (build, mods, mission, profiles, storage) and /bin/bash, or the " +
			"command you give. The network is off unless you pass --network host: the server is not started, and a debug " +
			"container must not take its ports.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, inst, err := loadInstance(configPath, args[0])
			if err != nil {
				return err
			}
			if len(inst.Missing) > 0 {
				return fmt.Errorf("instance %s is not installed completely: %s", inst.Name, strings.Join(inst.Missing, "; "))
			}
			q := inst.Quadlet
			a := []string{"run", "--rm", "-i", "--network", network, "--workdir", q.WorkingDir}
			if isTerminal(os.Stdin) {
				a[2] = "-it"
			}
			for _, v := range q.Volumes {
				a = append(a, "-v", podmanVolume(v))
			}
			envs := make([]string, 0, len(q.Environment))
			for k, v := range q.Environment {
				envs = append(envs, k+"="+v)
			}
			sort.Strings(envs)
			for _, e := range envs {
				a = append(a, "-e", e)
			}
			a = append(a, q.Image)
			if len(args) > 1 {
				a = append(a, args[1:]...)
			} else {
				a = append(a, "/bin/bash")
			}
			return runInteractive(cmd, podman, a)
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVar(&podman, "podman", "podman", "podman binary to run")
	c.Flags().StringVar(&network, "network", "none", "podman network of the debug container (host to reach the server's ports)")
	c.Flags().SetInterspersed(false) // flags of the command to run are not ours
	return c
}

func newExecCmd() *cobra.Command {
	var podman string
	c := &cobra.Command{
		Use:   "exec <name> <command...>",
		Short: "Run a command in the running container of an instance",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a := []string{"exec"}
			if isTerminal(os.Stdin) {
				a = append(a, "-it")
			}
			a = append(a, "dzo-"+args[0])
			a = append(a, args[1:]...)
			return runInteractive(cmd, podman, a)
		},
	}
	c.Flags().StringVar(&podman, "podman", "podman", "podman binary to run")
	c.Flags().SetInterspersed(false) // flags of the command to run are not ours
	return c
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) } //nolint:gosec // a file descriptor fits an int

// runInteractive runs a program with the terminal of dzo attached and passes its exit status on.
func runInteractive(cmd *cobra.Command, bin string, args []string) error {
	p := exec.CommandContext(cmd.Context(), bin, args...) //nolint:gosec // podman and arguments built from the instance's own configuration
	p.Stdin, p.Stdout, p.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	return p.Run()
}
