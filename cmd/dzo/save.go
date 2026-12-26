// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/control"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/setup"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// saveCloneDir is the clone that the web interface edits. The save makes its commit there, and nothing
// else reads a configuration from it: every job begins by setting it to the tip of the branch.
func saveCloneDir(cfg *config.Config) string { return filepath.Join(cfg.Paths.Cache, "web", "save") }

func newSiteSaveCmd() *cobra.Command {
	var configPath, id string
	c := &cobra.Command{
		Use:   "save --id <id>",
		Short: "Run one save of the web interface: download what its edits need, check, push and apply it",
		Long: "The command of dzo-apply@save.service. It takes the request below paths.db, downloads the mods that " +
			"the edits add or switch on and the ones that the edited site lists and this host lacks, runs their " +
			"post_download hooks, checks the whole site, commits the edited files, pushes them and applies them on " +
			"the servers. It needs site.remote and site.auto_push: true in config.yaml. A save that the web " +
			"interface cancels ends without an error.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := interruptible(cmd)
			defer stop()
			cmd.SetContext(ctx)
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			if err := saveAllowed(cfg); err != nil {
				return err
			}
			// Everything that the save prints goes through the scrubber: the site and Steam are outside.
			log := &jobLog{out: cmd.OutOrStdout(), scrub: scrubberOfAll(cfg)}
			cmd.SetOut(log)
			cmd.SetErr(log)
			return saveRunner(cmd, cfg, configPath).Run(ctx, id)
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVar(&id, "id", "", "the save to run, as the web interface wrote it below paths.db")
	_ = c.Flags().MarkHidden("id") // it fails only for an unknown flag
	_ = c.MarkFlagRequired("id")
	c.Hidden = true
	return c
}

// saveAllowed refuses a save on a host where the web interface may not change the site.
func saveAllowed(cfg *config.Config) error {
	switch {
	case cfg.Site.Remote == "":
		return errors.New("the web interface cannot save: set site.remote in config.yaml")
	case !cfg.Site.AutoPush:
		return errors.New("the web interface cannot save: set site.auto_push: true in config.yaml")
	}
	return nil
}

// saveRunner is one save: the record below paths.db, the clone that the edits are made in, the checkout
// that the servers read, and the steps that touch Steam, the site and the servers.
func saveRunner(cmd *cobra.Command, cfg *config.Config, configPath string) savejob.Runner {
	branch := cfg.Site.Branch
	if branch == "" {
		branch = "main"
	}
	repo := func(dir string) *site.Repo {
		// Batch: a clone that dzo owns answers for itself, and a question would wait for a person who is
		// not there.
		return &site.Repo{
			Dir: dir, RemoteURL: cfg.Site.Remote, Branch: branch, DeployKeyPath: cfg.Site.DeployKeyPath, Batch: true,
		}
	}
	return savejob.Runner{
		Store:   savejob.Store{Dir: cfg.Paths.DB},
		Clone:   repo(saveCloneDir(cfg)),
		Servers: repo(cfg.Paths.Site),
		Lock:    func(ctx context.Context) (func(), error) { return site.Lock(ctx, cfg.Paths.DB) },
		Now:     time.Now,
		Steps: savejob.Steps{
			Download: downloader(cmd, cfg),
			Check: func(ctx context.Context, dir string, changed []string) error {
				return checkSite(ctx, cmd, cfg, configPath, dir, changed)
			},
			Load:  func(_ context.Context, dir string) error { return loadSiteAt(cfg, dir) },
			Apply: applier(cmd, configPath),
			Scrub: scrubberOfAll(cfg),
		},
	}
}

// atSite is cfg as a command that works on the site in dir sees it. It is a copy: the save never sets
// paths.site to the clone for anything else.
func atSite(cfg *config.Config, dir string) *config.Config {
	c := *cfg
	c.Paths.Site = dir
	return &c
}

// loadSiteAt loads the site in dir and resolves every server of it, the ports included.
func loadSiteAt(cfg *config.Config, dir string) error {
	tree, err := site.LoadTree(dir)
	if err != nil {
		return err
	}
	_, err = resolve.ResolveAll(atSite(cfg, dir), tree)
	return err
}

// checkSite is the check of a save: the whole site in dir loads, every server resolves, no port is used
// twice, a dry run of the unit sync passes, and every changed server passes the dry run of its render.
// It is the check that a restart from the web interface does, before anything goes to the branch.
func checkSite(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, dir string, changed []string) error {
	c := atSite(cfg, dir)
	tree, err := site.LoadTree(dir)
	if err != nil {
		return err
	}
	if _, err := resolve.ResolveAll(c, tree); err != nil {
		return err
	}
	// As jobs.Launcher gives it to the sync, so that the dry run sees the units dzo writes.
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	o := unitOptions(c, abs, "", "")
	res, err := units.Sync(ctx, o, tree, instance.Lifecycle{UserMode: true}, true)
	if err != nil {
		return err
	}
	if err := unitsKept(o, tree, res); err != nil {
		return err
	}
	for _, name := range changed {
		inst, err := resolve.Resolve(c, tree, name)
		if err != nil {
			return err
		}
		if err := renderInstance(cmd, c, inst, true, false); err != nil {
			return fmt.Errorf("server %s would not start after the save: %w", name, err)
		}
	}
	return nil
}

// unitsKept refuses a dry run of the unit sync that would take the unit of a server away, or that of dzo
// serve: systemd could not start that server again after a crash or a reboot.
func unitsKept(o units.Options, tree *site.Tree, res units.Result) error {
	removed := map[string]bool{}
	for _, path := range res.Removed {
		removed[path] = true
	}
	for _, name := range tree.InstanceNames() {
		container := filepath.Join(o.QuadletDir, "dzo-"+name+".container")
		service := filepath.Join(o.UnitDir, "dzo-"+name+".service")
		if removed[container] && removed[service] {
			return fmt.Errorf("the save would take the unit of the server %s away, and systemd could not start it again", name)
		}
	}
	if removed[filepath.Join(o.UnitDir, "dzo-serve.service")] {
		return errors.New("the save would take the unit of dzo serve away: no server would load dzo-admin any more. " +
			"Set serve.enabled: true in config.yaml, or keep dzo-admin on one server")
	}
	return nil
}

// downloader is the step that downloads: the newest version of every mod that the edits add or switch
// on, and of every mod that a server of the edited site lists and this host does not have. It says how
// far it is to say, which writes the record of the save.
func downloader(cmd *cobra.Command, cfg *config.Config) func(context.Context, string, []string, func(savejob.Download)) ([]string, error) {
	return func(ctx context.Context, dir string, refresh []string, say func(savejob.Download)) ([]string, error) {
		// A site that does not load is the business of the check: it says which commit broke it. Here
		// there is nothing to download then.
		tree, err := site.LoadTree(dir)
		if err != nil {
			return nil, nil //nolint:nilerr // the check reports it, with the commit that broke the site
		}
		insts, err := resolve.ResolveAll(atSite(cfg, dir), tree)
		if err != nil {
			return nil, nil //nolint:nilerr // as above
		}
		// What the edited site lists, and whether the host has a generation of it.
		listed, current := map[string]bool{}, map[string]bool{}
		var need []string
		for _, inst := range insts {
			for _, m := range inst.Mods {
				key := modKey(m)
				if listed[key] {
					continue
				}
				listed[key], current[key] = true, m.Generation != ""
				if m.Generation == "" {
					need = append(need, key)
				}
			}
		}
		for _, key := range refresh {
			if listed[key] && !slices.Contains(need, key) {
				need = append(need, key)
			}
			// A mod that no server lists any more is no error: the list changed while the page was open.
		}
		if len(need) == 0 {
			return nil, nil // no Steam, no steamcmd, no test of the login
		}
		set, err := collectMods(cfg, tree, "", need)
		if err != nil {
			return nil, err
		}
		titles := saveTitles(ctx, dir, tree, need)
		// The steamcmd that a command of the host uses, so that a save downloads as `dzo mod add` does.
		f := installFlags{steamcmd: defaultSteamcmd(exec.LookPath, setup.SteamcmdWrapper)}
		in, err := f.installer(cmd, cfg)
		if err != nil {
			return nil, err
		}
		total, done := len(need), 0
		item, waiting := "", false
		in.Waiting = func() {
			waiting = true
			say(savejob.Download{Mod: item, Title: titles[item], Done: done, Total: total, Waiting: true})
		}
		in.Item = func(id uint64) {
			waiting, item = false, strconv.FormatUint(id, 10)
			say(savejob.Download{Mod: item, Title: titles[item], Done: done, Total: total, Waiting: waiting})
			done++
		}
		workshop, werr := installWorkshop(ctx, in, set, false)
		if ctx.Err() != nil { // a cancelled save never goes on with an old version
			return nil, ctx.Err()
		}
		local, lerr := installLocal(ctx, in, tree, set, false)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		done += len(local)
		// As `dzo mod add` does: a new generation of a mod is what its hook may have to act on.
		for _, o := range slices.Concat(workshop, local) {
			if o.Changed {
				postDownloadHooks(cmd, atSite(cfg, dir), tree, o.Key, o.Generation)
			}
		}
		fails := map[string]error{}
		for _, o := range slices.Concat(workshop, local) {
			if o.Err != nil {
				fails[o.Key] = o.Err
			}
		}
		// A run that failed says nothing about which mod it was about: every mod of the set that it did
		// not report is what it is about.
		if werr != nil {
			for _, app := range slices.Sorted(maps.Keys(set.workshop)) {
				for _, id := range set.workshop[app] {
					if key := strconv.FormatUint(id, 10); fails[key] == nil {
						fails[key] = werr
					}
				}
			}
		}
		if lerr != nil {
			for _, name := range set.local {
				if fails[name] == nil {
					fails[name] = lerr
				}
			}
		}
		return saveKeeps(fails, current, titles)
	}
}

// modKey is how a mod list names a mod: its workshop id, or the name of a local mod.
func modKey(m resolve.Mod) string {
	if m.Local != "" {
		return m.Local
	}
	return strconv.FormatUint(m.ID, 10)
}

// saveKeeps says what a save does with the mods that it could not download: one whose version is
// installed goes on with it, with a warning, and one without a version fails the save.
func saveKeeps(fails map[string]error, current map[string]bool, titles map[string]string) ([]string, error) {
	var warnings, missing []string
	for _, key := range slices.Sorted(maps.Keys(fails)) {
		name := key
		if title := titles[key]; title != "" {
			name = title
		}
		if current[key] {
			warnings = append(warnings, fmt.Sprintf("%s: %v; the installed version is used", name, fails[key]))
			continue
		}
		missing = append(missing, fmt.Sprintf("%s: %v", name, fails[key]))
	}
	if len(missing) > 0 {
		return warnings, fmt.Errorf("the save cannot download %s", strings.Join(missing, "; "))
	}
	return warnings, nil
}

// saveTitles is the title of every mod to look at: the comment of its entry in the instance files of the
// site in dir, else what Steam says, else empty.
func saveTitles(ctx context.Context, dir string, tree *site.Tree, keys []string) map[string]string {
	out := map[string]string{}
	for _, name := range tree.InstanceNames() {
		file, err := os.ReadFile(filepath.Join(dir, "instances", name, "instance.yaml")) //nolint:gosec // the clone of the save
		if err != nil {
			continue
		}
		es, err := configedit.Entries(file)
		if err != nil {
			continue // the check of the save says what is wrong with the file
		}
		for _, e := range es {
			if key := e.Ref.Key(); e.Note != "" && out[key] == "" {
				out[key] = e.Note
			}
		}
	}
	for _, key := range keys {
		id, err := strconv.ParseUint(key, 10, 64)
		if err != nil || out[key] != "" {
			continue // a local mod has no title from Steam
		}
		out[key] = modTitle(ctx, site.ModRef{ID: id})
	}
	return out
}

// applier is the step that puts the site onto the servers: the code of `dzo units sync --result`, so that
// the last result shows where the apply of dzo serve shows it, with the person who saved.
func applier(cmd *cobra.Command, configPath string) func(context.Context) error {
	return func(context.Context) error {
		// The configuration is loaded anew: a save takes minutes, and the host may have changed.
		cfg, err := config.Load(configPath)
		if err != nil {
			return err
		}
		file := control.ApplyPath(cfg.Paths.DB)
		if err := control.BeginApply(file, time.Now(), saveActor(cfg)); err != nil {
			return err
		}
		return withResult(cmd, configPath, file, func() error {
			return syncUnits(cmd, configPath, "", "", nil, false, true)
		})
	}
}

// saveActor is the person who asked for the save, as the record of it says.
func saveActor(cfg *config.Config) string {
	rec, found, err := savejob.Store{Dir: cfg.Paths.DB}.Load()
	if err != nil || !found {
		return ""
	}
	return rec.Actor
}
