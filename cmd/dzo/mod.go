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
	"sort"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/servermods"
	"github.com/bzed/dayz-server-operator/internal/setup"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/steam"
)

// steamDetails looks up workshop file details; tests replace it.
var steamDetails = (&product.FileDetailsClient{}).GetFileDetails

// installFlags are the flags every command that runs steamcmd shares.
type installFlags struct {
	config, steamcmd string
	ignoreCompat     bool
	// loginTested is set once steamcmd used the cached Steam session.
	loginTested bool
}

func (f *installFlags) add(cmd *cobra.Command) {
	configFlag(cmd, &f.config)
	cmd.Flags().StringVar(&f.steamcmd, "steamcmd", defaultSteamcmd(exec.LookPath, setup.SteamcmdWrapper),
		"steamcmd program to run (default: steamcmd when the host has it, else "+setup.SteamcmdWrapper+", which runs the dzo-steamcmd image)")
	cmd.Flags().BoolVar(&f.ignoreCompat, "ignore-compat", false, "use a shipped servermod even if its PBOs differ from the tested set in compat.yaml")
}

// installer returns the Installer of the config. It records the outcome of every Steam login, whichever command
// runs steamcmd, so the monitoring knows it at once.
func (f *installFlags) installer(cmd *cobra.Command, cfg *config.Config) (*product.Installer, error) {
	if cfg.Steam.Account == "" {
		return nil, errors.New("steam.account is not set in config.yaml")
	}
	return &product.Installer{
		CacheRoot: cfg.Paths.Cache, Command: f.steamcmd, Account: cfg.Steam.Account, Details: steamDetails,
		OnLogin: func(r steam.Result) {
			f.loginTested = true
			err := editSteamStatus(cfg, func(s *steam.Status) { s.Record(cfg.Steam.Account, r, time.Now()) })
			if err != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: the result of the Steam login is not recorded: %v\n", err)
			}
		},
	}, nil
}

// editSteamStatus changes the recorded state of the Steam login.
func editSteamStatus(cfg *config.Config, edit func(*steam.Status)) error {
	path := steamStatusPath(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	st, err := steam.LoadStatus(path)
	if err != nil {
		return err
	}
	edit(&st)
	return st.Save(path)
}

// modSet is the mods to act on: workshop ids per workshop app, and local mods.
type modSet struct {
	workshop map[uint32][]uint64
	local    []string
	// signed names the local mods that are debug client mods: imported with their keys, signatures checked.
	signed map[string]bool
}

// debugClientWarnings says, per debug client mod an instance loads, what the admin signed up for.
func debugClientWarnings(name string, mods []site.ModRef) []string {
	var out []string
	for _, m := range mods {
		if m.DebugClient {
			out = append(out, fmt.Sprintf("warning: %s loads the local client mod %s (debug_client): players cannot download it, every player needs the same signed build installed by hand; for debugging only", name, m.Local))
		}
	}
	return out
}

// collectMods gathers the distinct mods of one instance (or of every
// instance when name is ""), optionally narrowed to refs ("<id>" or a local
// mod name); a ref no instance uses is an error.
func collectMods(cfg *config.Config, t *site.Tree, name string, refs []string) (modSet, error) {
	names := t.InstanceNames()
	if name != "" {
		if _, err := t.Instance(name); err != nil {
			return modSet{}, err
		}
		names = []string{name}
	}
	want := map[string]bool{}
	for _, r := range refs {
		want[r] = false
	}
	seen := map[string]bool{}
	set := modSet{workshop: map[uint32][]uint64{}, signed: map[string]bool{}}
	for _, n := range names {
		inst := t.Instances[n]
		app := cfg.Products[inst.Product].WorkshopAppID
		for _, m := range inst.Mods {
			key := m.Key()
			if _, filtered := want[key]; len(refs) > 0 && !filtered {
				continue
			}
			want[key] = true
			if id := fmt.Sprintf("%d/%s", app, key); !seen[id] {
				seen[id] = true
				if m.Local != "" {
					set.local = append(set.local, m.Local)
					if m.DebugClient {
						set.signed[m.Local] = true
					}
				} else {
					set.workshop[app] = append(set.workshop[app], m.ID)
				}
			}
		}
	}
	for r, used := range want {
		if !used {
			return modSet{}, fmt.Errorf("mod %s is not used by any instance", r)
		}
	}
	sort.Strings(set.local)
	return set, nil
}

// installOutcome is what became of one mod of a set.
type installOutcome struct {
	Key string // a workshop id or a local mod name, as the mod list writes it
	product.InstallResult
}

// installWorkshop installs the workshop mods of set: one run of steamcmd for the mods of one workshop
// app. One outcome per mod, in the order of the ids of the app; a mod that fails does not stop the
// others, but a failure of the run itself ends it.
func installWorkshop(ctx context.Context, in *product.Installer, set modSet, force bool) ([]installOutcome, error) {
	var out []installOutcome
	for _, app := range slices.Sorted(maps.Keys(set.workshop)) {
		ids := set.workshop[app]
		results, err := in.InstallMods(ctx, app, ids, force)
		if err != nil {
			return out, err
		}
		for i, r := range results {
			out = append(out, installOutcome{Key: strconv.FormatUint(ids[i], 10), InstallResult: r})
		}
	}
	return out, nil
}

// installLocal imports the local mods of set from the site tree t. One outcome per mod, sorted by
// name.
func installLocal(ctx context.Context, in *product.Installer, t *site.Tree, set modSet, ignoreCompat bool) ([]installOutcome, error) {
	var out []installOutcome
	for _, name := range set.local {
		src, err := resolve.LocalSource(t, name)
		if err != nil {
			return out, err
		}
		src.Signed = set.signed[name]
		if !ignoreCompat {
			src.Check = servermods.CheckShipped
		}
		r, err := in.ImportLocal(ctx, name, src)
		r.Err = err
		out = append(out, installOutcome{Key: name, InstallResult: r})
	}
	return out, nil
}

// installMods runs the installer over set and prints one line per mod.
func installMods(cmd *cobra.Command, f *installFlags, cfg *config.Config, t *site.Tree, set modSet, force bool) error {
	in, err := f.installer(cmd, cfg)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	failed := 0
	report := func(o installOutcome) {
		switch {
		case o.Err != nil:
			failed++
			_, _ = fmt.Fprintf(out, "%-14s FAILED: %v\n", o.Key, o.Err)
		case o.Changed:
			_, _ = fmt.Fprintf(out, "%-14s installed %s\n", o.Key, o.Generation)
			postDownloadHooks(cmd, cfg, t, o.Key, o.Generation)
		default:
			_, _ = fmt.Fprintf(out, "%-14s up to date (%s)\n", o.Key, o.Generation)
		}
	}
	workshop, err := installWorkshop(cmd.Context(), in, set, force)
	for _, o := range workshop {
		report(o)
	}
	if err != nil {
		return err
	}
	local, err := installLocal(cmd.Context(), in, t, set, f.ignoreCompat)
	for _, o := range local {
		report(o)
	}
	if err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d mod(s) failed", failed)
	}
	return nil
}

// steamTitleAsk bounds the wait for the title of a mod: the title is only the comment of the new
// entry, so dzo does not hold up the command for it.
const steamTitleAsk = 5 * time.Second

// modTitle is the title of a workshop mod from Steam, for the comment of its new entry: "" when
// Steam does not answer or knows no title, and for a local mod, which has none.
func modTitle(ctx context.Context, ref site.ModRef) string {
	if ref.Local != "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, steamTitleAsk)
	defer cancel()
	details, err := steamDetails(ctx, []uint64{ref.ID})
	if err != nil {
		return ""
	}
	return details[ref.ID].Title
}

// addModToList puts ref into the mods list of the instance file at path, in the editor's way, which
// keeps the owner's layout and comments. The editor has no field for a debug client mod.
func addModToList(ctx context.Context, cfg *config.Config, path string, ref site.ModRef, title string) error {
	if ref.DebugClient {
		unlock, err := site.Lock(ctx, cfg.Paths.DB)
		if err != nil {
			return err
		}
		defer unlock()
		return site.AddMod(path, ref)
	}
	return editModList(ctx, cfg, path, func(file []byte) (configedit.Edit, error) {
		return addEdit(path, file, ref, title)
	}, func() error { return site.AddMod(path, ref) })
}

// editModList changes the mods list of the instance file at path with the editor, and holds the
// lock of the site checkout for the read and the write. change is the edit, as the file makes it.
// old makes the change the way dzo made it before, for a file or a change that the editor refuses.
func editModList(ctx context.Context, cfg *config.Config, path string,
	change func(file []byte) (configedit.Edit, error), old func() error) error {
	unlock, err := site.Lock(ctx, cfg.Paths.DB)
	if err != nil {
		return err
	}
	defer unlock()
	// The editor writes the file itself and never what a link points at.
	li, err := os.Lstat(path)
	if err != nil || li.Mode()&os.ModeSymlink != 0 {
		return old()
	}
	file, err := os.ReadFile(path) //nolint:gosec // path is inside the operator's site checkout
	if err != nil {
		return fmt.Errorf("site: read %s: %w", path, err)
	}
	edit, err := change(file)
	var unsafe *configedit.UnsafeError
	if errors.As(err, &unsafe) {
		return old()
	}
	if err != nil {
		return err
	}
	next, err := configedit.EditMods(file, []configedit.Edit{edit})
	if errors.As(err, &unsafe) {
		return old()
	}
	var gone *configedit.GoneError
	if errors.As(err, &gone) {
		return fmt.Errorf("site: %s does not list mod %s", path, gone.Mod)
	}
	if err != nil {
		return err
	}
	return writeModFile(path, next, li.Mode().Perm())
}

// writeModFile writes file over path through a temporary file in its directory, so that path has
// either the old or the new content.
func writeModFile(path string, file []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".instance-*.tmp")
	if err != nil {
		return fmt.Errorf("site: %w", err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err := tmp.Write(file); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("site: write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("site: write %s: %w", path, err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return fmt.Errorf("site: write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("site: write %s: %w", path, err)
	}
	return nil
}

// addEdit is `dzo mod add` as an edit: an entry behind the last one that is on, with the title of
// the mod as its comment.
func addEdit(path string, file []byte, ref site.ModRef, title string) (configedit.Edit, error) {
	es, err := configedit.Entries(file)
	if err != nil {
		return configedit.Edit{}, err
	}
	// A mod that the list has on already would load twice; the message is the one of site.AddMod.
	for _, e := range es {
		if e.On && e.Ref.Key() == ref.Key() {
			return configedit.Edit{}, fmt.Errorf("site: %s already lists mod %s", path, ref.Key())
		}
	}
	return configedit.Edit{
		Action: configedit.ModAdd, Mod: ref.Key(), Local: ref.Local != "", Server: ref.Server, Title: title,
	}, nil
}

// removeEdit is `dzo mod remove` as an edit: the entry of mod that is on. A mod that only
// switched-off entries hold is not in the list, and the message is the one of site.RemoveMod.
func removeEdit(path string, file []byte, mod string) (configedit.Edit, error) {
	es, err := configedit.Entries(file)
	if err != nil {
		return configedit.Edit{}, err
	}
	_, n, err := entryOf(path, es, mod)
	if err != nil {
		return configedit.Edit{}, err
	}
	return configedit.Edit{Action: configedit.ModRemove, Mod: mod, N: n}, nil
}

// moveEdit is `dzo instance mods move` as an edit: the entry of mod that is on to the place right
// before or behind the entry of other that is on. The place counts every entry of the list.
func moveEdit(path string, file []byte, mod, other string, after bool) (configedit.Edit, error) {
	if mod == other {
		return configedit.Edit{}, fmt.Errorf("site: cannot move mod %s relative to itself", mod)
	}
	es, err := configedit.Entries(file)
	if err != nil {
		return configedit.Edit{}, err
	}
	from, n, err := entryOf(path, es, mod)
	if err != nil {
		return configedit.Edit{}, err
	}
	to, _, err := entryOf(path, es, other)
	if err != nil {
		return configedit.Edit{}, err
	}
	// Without the moved entry, everything behind it is one place lower.
	place := to
	if to > from {
		place--
	}
	if after {
		place++
	}
	return configedit.Edit{Action: configedit.ModMove, Mod: mod, N: n, To: place}, nil
}

// entryOf is the place of the entry of mod that is on among all entries of the list, and which of
// the entries of mod it is. Switched-off entries are no entry of the list for the command line.
func entryOf(path string, es []configedit.Entry, mod string) (at, n int, err error) {
	for i, e := range es {
		if e.Ref.Key() == mod && e.On {
			return i, e.N, nil
		}
	}
	return 0, 0, fmt.Errorf("site: %s does not list mod %s", path, mod)
}

func newModListCmd() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "list [instance]",
		Short: "List the mods of an instance (or of every instance) and their installed generation",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, tree, err := loadSite(configPath)
			if err != nil {
				return err
			}
			names := tree.InstanceNames()
			if len(args) == 1 {
				if _, err := tree.Instance(args[0]); err != nil {
					return err
				}
				names = args
			}
			for _, n := range names {
				inst, err := resolve.Resolve(cfg, tree, n)
				if err != nil {
					return err
				}
				for _, m := range inst.Mods {
					gen := m.Generation
					if gen == "" {
						gen = "not installed"
					}
					side := "client"
					switch {
					case m.Server:
						side = "server"
					case m.DebugClient:
						side = "client (debug, local)"
					}
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\n", n, m.Name, side, gen)
				}
			}
			return nil
		},
	}
	configFlag(cmd, &configPath)
	return cmd
}

func newModAddCmd() *cobra.Command {
	var f installFlags
	var instName string
	var server, client, force bool
	cmd := &cobra.Command{
		Use:   "add <workshop id | local name> --instance <name>",
		Short: "Install a mod and add it to an instance's mod list in the site repo",
		Long: "A workshop id is a client mod unless --server says it loads with -servermod; a local name is always a " +
			"servermod. For debugging, a local mod that clients load too can be added with --client --force: " +
			"clients cannot download it, every player has to install the same signed build by hand (a keys/<authority>.bikey " +
			"and a .bisign for every PBO are required), and the key is installed on the server. Never use that on a public server.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, tree, err := loadSite(f.config)
			if err != nil {
				return err
			}
			if _, err := tree.Instance(instName); err != nil {
				return err
			}
			ref := site.ModRef{Server: server}
			if id, err := strconv.ParseUint(args[0], 10, 64); err == nil {
				ref.ID = id
			} else {
				ref.Local = args[0]
				ref.Server = !client // a local mod is a servermod, unless it is a debug client mod
			}
			if client {
				switch {
				case ref.Local == "":
					return errors.New("--client is for local mods; a workshop mod is a client mod already")
				case server:
					return errors.New("--client and --server exclude each other")
				case !force:
					return fmt.Errorf("--client loads the local mod %s on every player's game: clients cannot download it, each player must install "+
						"the same signed build by hand, and its key goes into the server's keys. That is for debugging only, never for a public "+
						"server. Add --force to confirm", ref.Local)
				}
				ref.DebugClient = true
			} else if force {
				return errors.New("--force only confirms --client")
			}
			if err := ref.Validate(); err != nil {
				return err
			}
			// Install first, so a failed download never leaves the config pointing at a missing mod.
			app := cfg.Products[tree.Instances[instName].Product].WorkshopAppID
			set := modSet{workshop: map[uint32][]uint64{}, signed: map[string]bool{}}
			if ref.Local != "" {
				set.local = []string{ref.Local}
				set.signed[ref.Local] = ref.DebugClient
			} else {
				set.workshop[app] = []uint64{ref.ID}
			}
			if err := installMods(cmd, &f, cfg, tree, set, false); err != nil {
				return err
			}
			// The title is only a comment, and the lock covers the file alone: not the download.
			title := modTitle(cmd.Context(), ref)
			path := filepath.Join(tree.Dir, "instances", instName, "instance.yaml")
			if err := addModToList(cmd.Context(), cfg, path, ref, title); err != nil {
				return err
			}
			for _, w := range debugClientWarnings(instName, []site.ModRef{ref}) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), w)
			}
			return nil
		},
	}
	f.add(cmd)
	cmd.Flags().StringVar(&instName, "instance", "", "instance to add the mod to (required)")
	cmd.Flags().BoolVar(&server, "server", false, "load it with -servermod (always on for local mods)")
	cmd.Flags().BoolVar(&client, "client", false, "debugging only: load a local mod on the clients too (needs --force)")
	cmd.Flags().BoolVar(&force, "force", false, "confirm --client: players must install the signed build by hand")
	_ = cmd.MarkFlagRequired("instance")
	return cmd
}

func newModUpdateCmd() *cobra.Command {
	var f installFlags
	cmd := &cobra.Command{
		Use:     "update [instance]",
		Aliases: []string{"download", "install"},
		Short:   "Download the mods listed in instance.yaml (missing ones, and new versions of installed ones); running servers are not touched",
		Long: "Downloads every mod in the mod lists of the instance (or of all instances) that is not installed yet, " +
			"and new versions of the installed ones. Also available as `dzo mod download` and `dzo mod install`. " +
			"To put a new mod into an instance's list, use `dzo mod add`.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, tree, err := loadSite(f.config)
			if err != nil {
				return err
			}
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			set, err := collectMods(cfg, tree, name, nil)
			if err != nil {
				return err
			}
			return installMods(cmd, &f, cfg, tree, set, false)
		},
	}
	f.add(cmd)
	return cmd
}

func newModRefreshCmd() *cobra.Command {
	var f installFlags
	var instName string
	var all, force bool
	cmd := &cobra.Command{
		Use:   "refresh <workshop id | local name>... | --all [--instance <name>] --force",
		Short: "Wipe steamcmd's state for mods and download them again as new generations",
		Long: "For a broken or incomplete download, or a bad steamcmd cache. Downloads again even when " +
			"Steam's time_updated is unchanged and stores the result as a new generation; the old one stays " +
			"until nothing uses it. Servers switch at the next dzo restart or dzo start.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !force {
				return errors.New("refresh downloads again regardless of Steam's version: pass --force")
			}
			if all == (len(args) > 0) {
				return errors.New("give mod ids/names, or --all")
			}
			cfg, tree, err := loadSite(f.config)
			if err != nil {
				return err
			}
			set, err := collectMods(cfg, tree, instName, args)
			if err != nil {
				return err
			}
			return installMods(cmd, &f, cfg, tree, set, true)
		},
	}
	f.add(cmd)
	cmd.Flags().StringVar(&instName, "instance", "", "only mods of this instance")
	cmd.Flags().BoolVar(&all, "all", false, "refresh every mod (of --instance, or of all instances)")
	cmd.Flags().BoolVar(&force, "force", false, "confirm the forced download")
	return cmd
}

func newProductInstallCmd() *cobra.Command {
	return newProductCmdFor("install", "First download of a product's server build", false)
}

func newProductUpdateCmd() *cobra.Command {
	return newProductCmdFor("update", "Download a new server build (manual only, never automatic)", true)
}

func newProductCmdFor(verb, short string, update bool) *cobra.Command {
	var f installFlags
	var force bool
	cmd := &cobra.Command{
		Use:   verb + " <product>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(f.config)
			if err != nil {
				return err
			}
			p, ok := cfg.Products[args[0]]
			if !ok {
				return fmt.Errorf("unknown product %q", args[0])
			}
			in, err := f.installer(cmd, cfg)
			if err != nil {
				return err
			}
			cur, err := product.ProductStore(cfg.Paths.Cache, args[0]).Current()
			if err != nil {
				return err
			}
			switch {
			case !update && cur != "":
				return fmt.Errorf("product %s is installed (build %s): use `dzo product update`", args[0], cur)
			case update && cur == "":
				return fmt.Errorf("product %s is not installed: use `dzo product install`", args[0])
			}
			r, err := in.InstallProduct(cmd.Context(), args[0], p, force)
			if err != nil {
				return err
			}
			msg := "installed"
			if !r.Changed {
				msg = "already stored"
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: build %s %s (now current)\n", args[0], r.Generation, msg)
			return nil
		},
	}
	f.add(cmd)
	if update {
		cmd.Flags().BoolVar(&force, "force", false, "store the current build again as <build>-r<n> after re-validating it")
	}
	return cmd
}
