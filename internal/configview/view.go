// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	// titleKeep is how long a title from Steam is kept: the same item does not change in
	// a day, and a page does not ask for it again.
	titleKeep = 24 * time.Hour
	// titleRetry is how long a failure of Steam is remembered, so that a page does not
	// wait three seconds for it at every look.
	titleRetry = 5 * time.Minute
	// titleWait bounds the answer of Steam: a page does not wait longer.
	titleWait = 3 * time.Second
	// titleMax bounds the items of the store.
	titleMax = 512
	// nameLimit is how many characters of a name a page shows.
	nameLimit = 80
	// behindLimit is how many commits of others a page lists.
	behindLimit = 50
	// steamBatch is how many ids one call of Steam takes.
	steamBatch = 100
)

// Viewer shows the configuration of the site as the pages need it: the mods and the
// settings of one server, those of the site defaults, and what an edit would do.
type Viewer struct {
	Mirror  *Mirror
	Servers *site.Repo
	Units   func() (units.Options, error)
	Details func(context.Context, []uint64) (map[uint64]product.FileDetails, error)
	Next    func(name string) time.Time
	Scrub   func(string) string
	// Zone names the time zone of the host as a person reads it. Nil asks the host.
	Zone func() string

	mu    sync.Mutex
	cache *details
}

// Instance is the settings page of one server. An error is a *configedit.MissingError for
// a server that the site does not have, or a configuration that cannot be read at all.
func (v *Viewer) Instance(ctx context.Context, name string) (view api.ConfigView, err error) {
	defer func() { err = v.hide(err) }()
	cfg, err := v.config()
	if err != nil {
		return api.ConfigView{}, err
	}
	o, err := v.open(ctx)
	if err != nil {
		return api.ConfigView{}, err
	}
	defer o.release()
	view = o.view
	view.Zone = v.zone()
	view.Mods, view.Settings = []api.ConfigEntry{}, []api.ConfigSetting{}
	if o.read == nil {
		return view, nil // there is no file to show, and Why says why
	}
	if !v.known(o, name) {
		return api.ConfigView{}, &configedit.MissingError{Name: name}
	}
	file, err := o.file(instancePath(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return api.ConfigView{}, &configedit.MissingError{Name: name}
	case err != nil:
		// A file that this page may not read: the list of the tree is all there is, and the
		// reason names what stands in the way of an edit here.
		file = nil
		why := unreadable(instancePath(name), err)
		view.ModsWhy = v.scrub(why + ", so this change has to be made in git")
		view.Why = append(view.Why, v.scrub(why))
	}

	var entries []configedit.Entry
	var modsWhy string
	if file == nil {
		entries = treeEntries(o.tree, name)
	} else {
		entries, modsWhy = modsOf(file)
		view.ModsWhy = v.scrub(modsWhy)
	}
	defs, err := v.siteValues(o)
	if err != nil {
		view.Why = append(view.Why, v.scrub(err.Error()))
	}
	var own map[string]configedit.Value
	if file != nil {
		if own, err = configedit.Settings(file, true); err != nil {
			view.Why = append(view.Why, v.scrub(err.Error()))
			own = nil
		}
	}
	view.Settings = settingsOf(own, defs, true)

	// The names of the mods: the note of the line, else the title from Steam, else the key.
	titles := v.titles(ctx, entries)
	for _, e := range entries {
		view.Mods = append(view.Mods, api.ConfigEntry{
			Mod: e.Ref.Key(), ID: e.Ref.ID, Server: e.Ref.Server, DebugClient: e.Ref.DebugClient,
			On: e.On, N: e.N, Name: v.nameOf(e, titles),
		})
	}
	if o.tree == nil {
		if o.loadErr != nil {
			view.Why = append(view.Why, v.notLoaded(o), "until this is corrected, dzo cannot compare the list with what the server runs")
		}
		return view, nil
	}
	v.addRunning(ctx, cfg, o, name, entries, view.Mods)
	view.Locals = o.locals(entries)
	view.Ways = waysOf(v.announce(o, name))
	return view, nil
}

// Defaults is the settings page of the site defaults.
func (v *Viewer) Defaults(ctx context.Context) (view api.ConfigView, err error) {
	defer func() { err = v.hide(err) }()
	o, err := v.open(ctx)
	if err != nil {
		return api.ConfigView{}, err
	}
	defer o.release()
	view = o.view
	view.Zone = v.zone()
	view.Mods, view.Settings = []api.ConfigEntry{}, []api.ConfigSetting{}
	if o.tree != nil {
		view.Servers = o.tree.InstanceNames()
	}
	if o.read == nil {
		return view, nil
	}
	file, err := o.file(sitePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		file = nil // a site without defaults: every server says its own
	case err != nil:
		// A file that this page may not read: it shows what dzo uses instead.
		file = nil
		view.Why = append(view.Why, v.scrub(unreadable(sitePath, err)))
	}
	var own map[string]configedit.Value
	if file != nil {
		if own, err = configedit.Settings(file, false); err != nil {
			view.Why = append(view.Why, v.scrub(err.Error()))
			own = nil
		}
	}
	view.Settings = settingsOf(own, nil, false)
	if o.loadErr != nil {
		view.Why = append(view.Why, v.notLoaded(o))
	}
	if o.tree != nil {
		def := o.tree.Site.Defaults
		view.Ways = waysOf(def.Restarts.Announce, def.Updates.RestartAnnounce)
	}
	return view, nil
}

// Workshop is one workshop item as a page shows it before it is added.
func (v *Viewer) Workshop(ctx context.Context, id uint64) (api.WorkshopItem, error) {
	got, err := v.steam().all(ctx, []uint64{id})
	if err != nil {
		return api.WorkshopItem{}, fmt.Errorf("configview: %w", err)
	}
	fd := got[id]
	item := api.WorkshopItem{ID: id, Listed: fd.Result == 1}
	if !item.Listed {
		return item, nil // it can still be added, with a warning
	}
	item.Title = v.scrub(oneLine(fd.Title))
	item.Size = fd.FileSize
	item.Updated = time.Unix(fd.TimeUpdated, 0).UTC()
	return item, nil
}

// zone names the time zone of the host, as the page of a server and that of the site
// defaults show it.
func (v *Viewer) zone() string {
	if v.Zone != nil {
		return v.Zone()
	}
	return zoneName(time.Local, time.Now())
}

// zoneName is a location as a person reads it: "Europe/Berlin (CET)" for a zone with a
// name, and "CET" for one that has only its abbreviation.
func zoneName(loc *time.Location, at time.Time) string {
	name, _ := at.In(loc).Zone()
	if real := loc.String(); strings.Contains(real, "/") {
		return real + " (" + name + ")" // a zone with a name from the zone database
	}
	return name
}

// sitePath is the file of the site defaults below the site.
const sitePath = "site.yaml"

// instancePath is the file of one server below the site.
func instancePath(name string) string { return filepath.Join("instances", name, "instance.yaml") }

// opened is the site as one page shows it.
type opened struct {
	read    func(path string) ([]byte, error) // the file of the site as the page shows it
	commit  string
	served  string     // the commit of the servers' checkout
	tree    *site.Tree // nil when the site does not load
	loadErr error
	fresh   bool // the files come from the newest commit of the branch
	view    api.ConfigView
	release func()
}

// file is the content of one file of the site as the page shows it.
func (o *opened) file(path string) ([]byte, error) { return o.read(path) }

// known says whether the page may read the file of this name: it is one of the servers of
// the tree, or, for a tree that does not load, a name that is a server below instances/.
func (v *Viewer) known(o *opened, name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") {
		return false
	}
	if o.tree == nil {
		return true // the site does not load: the file of a name that is a server is all there is
	}
	return slices.Contains(o.tree.InstanceNames(), name)
}

// open reads why the page can be edited or not, and puts the page on the files that it
// shows: the newest commit, or the checkout of the servers.
func (v *Viewer) open(ctx context.Context) (*opened, error) {
	cfg, err := v.config()
	if err != nil {
		return nil, err
	}
	o := &opened{view: api.ConfigView{}, release: func() {}}
	// The checkout of the servers, read from the disk and read-only: it is the site that the
	// servers run, also in a directory that is no clone of the branch.
	checkout := func() (*opened, error) {
		if _, err := os.Stat(v.Servers.Dir); err != nil {
			return o, nil // there is no file to show
		}
		o.read = func(path string) ([]byte, error) { return site.ReadFile(v.Servers.Dir, path) }
		o.commit = v.headOf(ctx)
		o.served = o.commit
		o.view.Commit = o.commit
		o.tree, o.loadErr = site.LoadTree(v.Servers.Dir)
		return o, nil
	}
	switch {
	case cfg.Site.Remote == "":
		o.view.Blocked = api.BlockedRemote
		o.view.Why = []string{"site.remote is not set in config.yaml: set it to the URL of the site repository"}
		return checkout()
	case !v.Servers.Cloned():
		o.view.Blocked = api.BlockedRemote
		o.view.Why = []string{savejob.MissingText()}
		return o, nil
	case !cfg.Site.AutoPush:
		o.view.Blocked = api.BlockedAutoPush
		o.view.Why = []string{"site.auto_push is false in config.yaml: set site.auto_push: true to edit the site here"}
		return checkout()
	}

	commit, dir, release, err := v.Mirror.Newest(ctx)
	if err != nil {
		o.view.Blocked = api.BlockedUnreachable
		o.view.Why = []string{v.scrub(err.Error()), "the servers' checkout is shown instead: `dzo site pull` fetches the branch by hand"}
		return checkout()
	}
	o.release, o.fresh, o.commit = release, true, commit
	o.read = func(path string) ([]byte, error) { return v.Mirror.Repo.File(ctx, commit, path) }
	o.view.Commit = commit
	if dir != "" {
		o.tree, o.loadErr = site.LoadTree(dir)
	}
	head := v.headOf(ctx)
	o.served = head
	dirty, err := v.Servers.Dirty(ctx)
	if err != nil {
		return nil, err
	}
	if head != commit {
		if err := v.look(ctx, o, head, commit); err != nil {
			return nil, err
		}
	}
	if len(dirty) > 0 {
		// What the job says first: a change in the checkout is what a save may not touch.
		o.view.Blocked = api.BlockedDirty
		o.view.Why = []string{v.scrub(savejob.DirtyText(dirty))}
	}
	o.view.Editable = o.view.Blocked == ""
	return o, nil
}

// look says where the checkout of the servers stands against the newest commit of the
// branch: behind it, with commits of its own on top of it, or parted from it.
func (v *Viewer) look(ctx context.Context, o *opened, head, commit string) error {
	in, err := v.Mirror.Repo.Contains(ctx, head, commit)
	if err != nil {
		return err
	}
	if in {
		// The commits that come to the servers with the next save.
		commits, err := v.Mirror.Repo.Log(ctx, head, commit, behindLimit)
		if err != nil {
			return err
		}
		o.view.Behind = v.commitsOf(commits)
		return nil
	}
	// The newest commit is in the history of the checkout, or the two have parted. A commit
	// that the checkout never fetched is in none of its histories, and a save fetches first.
	newest, err := v.Servers.Contains(ctx, commit, head)
	if err != nil {
		return err
	}
	if !newest {
		o.view.Blocked = api.BlockedSplit
		o.view.Why = []string{savejob.SplitText()}
		return nil
	}
	ahead, err := v.Servers.Ahead(ctx, commit)
	if err != nil {
		return err
	}
	o.view.Blocked = api.BlockedAhead
	o.view.Why = []string{v.scrub(savejob.AheadText(ahead))}
	return nil
}

// headOf is the commit of the servers' checkout, "" for one that has none: no git there, or
// nothing committed yet.
func (v *Viewer) headOf(ctx context.Context) string {
	if !v.Servers.Cloned() {
		return ""
	}
	head, err := v.Servers.HeadCommit(ctx)
	if err != nil {
		return ""
	}
	return head
}

// commitsOf is commits with the texts that a page shows, and the secrets removed.
func (v *Viewer) commitsOf(commits []site.Commit) []site.Commit {
	if len(commits) == 0 {
		return nil
	}
	out := make([]site.Commit, 0, len(commits))
	for _, c := range commits {
		c.Author, c.Subject = v.scrub(c.Author), v.scrub(c.Subject)
		out = append(out, c)
	}
	return out
}

// config is the configuration of the host, which says where the site is.
func (v *Viewer) config() (*config.Config, error) {
	if v.Units == nil {
		return nil, errors.New("configview: the viewer has no units")
	}
	o, err := v.Units()
	if err != nil {
		return nil, err
	}
	if o.Cfg == nil {
		return nil, errors.New("configview: the units have no configuration")
	}
	return o.Cfg, nil
}

// unreadable is why the file of a page cannot be read here, in the words that a person
// needs: a link of the site, or a file that no page reads.
func unreadable(path string, err error) string {
	if errors.Is(err, site.ErrLink) {
		return path + " is a symbolic link"
	}
	return path + " cannot be read here: " + err.Error()
}

// treeEntries is the mod list of a server as the tree has it: every entry is on.
func treeEntries(tree *site.Tree, name string) []configedit.Entry {
	if tree == nil {
		return nil
	}
	inst, ok := tree.Instances[name]
	if !ok {
		return nil
	}
	return entriesOfRefs(inst.Mods)
}

// entriesOfRefs is a mod list as the editor sees one: each entry is on, and the entries of
// one key are numbered in their order.
func entriesOfRefs(refs []site.ModRef) []configedit.Entry {
	seen := map[string]int{}
	out := make([]configedit.Entry, 0, len(refs))
	for _, ref := range refs {
		key := ref.Key()
		out = append(out, configedit.Entry{Ref: ref, On: true, N: seen[key]})
		seen[key]++
	}
	return out
}

// siteValues is what site.yaml of the shown commit says about the settings.
func (v *Viewer) siteValues(o *opened) (map[string]configedit.Value, error) {
	file, err := o.file(sitePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	vals, err := configedit.Values(file, false)
	if err != nil {
		return nil, err
	}
	return vals, nil
}

// modsOf is the mods list of a file as a page shows it: from the editor, or, for a file
// whose list the editor will not touch, from the YAML itself. The second value says why the
// list cannot be edited here.
func modsOf(file []byte) ([]configedit.Entry, string) {
	entries, err := configedit.Entries(file)
	if err == nil {
		return entries, ""
	}
	why := err.Error()
	var inst site.Instance
	if uerr := yaml.Unmarshal(file, &inst); uerr != nil {
		return nil, why
	}
	return entriesOfRefs(inst.Mods), why
}

// settingsOf is the settings of a page. own are the values of the file that the page edits,
// defs the ones of the site defaults, which count here only with site true.
func settingsOf(own, defs map[string]configedit.Value, site bool) []api.ConfigSetting {
	fields := configedit.Fields()
	out := make([]api.ConfigSetting, 0, len(fields))
	for _, f := range fields {
		s := api.ConfigSetting{Field: f, Default: json.RawMessage("null")}
		if val, ok := own[f.Path]; ok {
			s.Own, s.Off = val.Own, val.Off
		}
		if site {
			if raw := defs[f.Path].Own; saysSomething(f, raw) {
				s.Default, s.DefaultFrom = raw, "site"
				out = append(out, s)
				continue
			}
		}
		if raw, ok := dzoDefault(f.Path); ok {
			s.Default, s.DefaultFrom = raw, "dzo"
		}
		out = append(out, s)
	}
	return out
}

// dzoDefaults are the values that dzo uses for a setting that the site says nothing about,
// as the code that reads the setting falls back to them. A setting that is not here counts
// with nothing: no schedule, no window, no quiet hours, no text, and restart_minute, whose
// unset state is not the minute 0.
var dzoDefaults = map[string]string{
	"updates.policy":                       `"auto"`,
	"updates.check_interval":               `"1h"`,
	"updates.apply_with_scheduled_restart": `false`,
	"restarts.announce.minutes":            `0`,
	"restarts.announce.lock":               `0`,
	"restarts.announce.kick":               `0`,
	"updates.restart_announce.minutes":     `0`,
	"updates.restart_announce.lock":        `0`,
	"updates.restart_announce.kick":        `0`,
}

// dzoDefault is the value that dzo uses for a setting that the site does not set.
func dzoDefault(path string) (json.RawMessage, bool) {
	raw, ok := dzoDefaults[path]
	return json.RawMessage(raw), ok
}

// saysSomething says whether the value of a setting in site.yaml counts: site reads false,
// 0, "" and 0s as "not set" and fills them from the defaults, so a default that holds one of
// them is no default at all. restart_minute is the exception: 0 is the full hour.
func saysSomething(f configedit.Field, raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	switch f.Kind {
	case configedit.KindBool:
		return string(raw) != "false"
	case configedit.KindMinutes:
		return string(raw) != "0"
	case configedit.KindDuration:
		return string(raw) != `"0s"`
	case configedit.KindText, configedit.KindPolicy:
		return string(raw) != `""`
	case configedit.KindTimes, configedit.KindRanges:
		return string(raw) != "[]" && string(raw) != "null"
	}
	return true
}

// announce is the two countdowns of a server: of a restart and of an update restart.
func (v *Viewer) announce(o *opened, name string) (site.Announce, site.Announce) {
	if o.tree == nil {
		return site.Announce{}, site.Announce{}
	}
	if cfg, err := v.config(); err == nil {
		if inst, err := resolve.Resolve(cfg, o.tree, name); err == nil {
			return inst.Restarts.Announce, inst.Updates.RestartAnnounce
		}
	}
	inst := o.tree.Instances[name]
	return inst.Restarts.Announce, inst.Updates.RestartAnnounce
}

// waysOf is the ways that two countdowns reach the players, in the order of site.AnnounceWays.
func waysOf(pair ...site.Announce) []string {
	used := map[string]bool{}
	for _, a := range pair {
		for _, w := range a.EffectiveWays() {
			used[w.Way] = true
		}
	}
	var out []string
	for _, way := range site.AnnounceWays {
		if used[way] {
			out = append(out, way)
		}
	}
	return out
}

// locals is the local mods of the repository that no entry of the page lists, sorted.
func (o *opened) locals(entries []configedit.Entry) []string {
	if o.tree == nil {
		return nil
	}
	listed := map[string]bool{}
	for _, e := range entries {
		listed[e.Ref.Key()] = true
	}
	found := map[string]bool{}
	for name := range o.tree.Site.LocalMods {
		found[name] = true
	}
	dirs, _ := os.ReadDir(filepath.Join(o.tree.Dir, "localmods"))
	for _, d := range dirs {
		if d.IsDir() {
			found[d.Name()] = true
		}
	}
	var out []string
	for name := range found {
		if !listed[name] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// addRunning says for each entry what the server runs against what the list says.
func (v *Viewer) addRunning(ctx context.Context, cfg *config.Config, o *opened, name string, entries []configedit.Entry, mods []api.ConfigEntry) {
	inst, err := resolve.Resolve(cfg, o.tree, name)
	if err != nil {
		return
	}
	ran, ok := units.Running(inst)
	if !ok {
		return // a server that never started has no list to compare with
	}
	on := map[string]bool{} // the keys that the server runs
	for modName := range ran.Mods {
		on[strings.TrimPrefix(modName, "@")] = true
	}
	// What the servers' checkout lists: the page may show the newest commit instead.
	served := entries
	if o.fresh {
		file, err := site.ReadFile(v.Servers.Dir, instancePath(name))
		if err != nil {
			return
		}
		if served, err = configedit.Entries(file); err != nil {
			return
		}
	}
	for i, e := range entries {
		key := e.Ref.Key()
		runs := on[key]
		switch {
		case e.On && !runs && anyOn(served, key):
			mods[i].Running = api.RunningStarts
		case runs && !anyOn(entries, key) && !anyOn(served, key):
			mods[i].Running = api.RunningStops
		}
	}
}

// anyOn says whether the list has an entry of this key that is on.
func anyOn(entries []configedit.Entry, key string) bool {
	for _, e := range entries {
		if e.On && e.Ref.Key() == key {
			return true
		}
	}
	return false
}

// title is what Steam says about the items that the page needs a name for: asked once for
// all of them, and never for an entry that has a note.
func (v *Viewer) titles(ctx context.Context, entries []configedit.Entry) map[uint64]product.FileDetails {
	var ids []uint64
	seen := map[uint64]bool{}
	for _, e := range entries {
		if e.Note != "" || e.Ref.ID == 0 || seen[e.Ref.ID] {
			continue // an entry with a note needs no title, and a local mod has none
		}
		seen[e.Ref.ID] = true
		ids = append(ids, e.Ref.ID)
	}
	got, _ := v.steam().all(ctx, ids) // without an answer of Steam the key is the name
	return got
}

// nameOf is the name of an entry: its note, else the title from Steam, else the key.
func (v *Viewer) nameOf(e configedit.Entry, titles map[uint64]product.FileDetails) string {
	name := e.Note
	if name == "" {
		if fd, ok := titles[e.Ref.ID]; ok && fd.Result == 1 {
			name = fd.Title
		}
	}
	if name == "" {
		name = e.Ref.Key()
	}
	return v.scrub(oneLine(name))
}

// hidden is an error with the secrets of the site removed from its text. The error itself
// stays in the chain, so that a caller can still tell what happened.
type hidden struct {
	err  error
	text string
}

func (h *hidden) Error() string { return h.text }
func (h *hidden) Unwrap() error { return h.err }

// hide removes the secrets of the site from an error that a page shows. An error that names
// a line of a file or a value -- of a parser, of the editor -- says nothing that a page may
// not say otherwise.
func (v *Viewer) hide(err error) error {
	if err == nil {
		return nil
	}
	var field *configedit.FieldError
	if errors.As(err, &field) {
		hidden := *field
		hidden.Text = v.scrub(hidden.Text)
		return &hidden
	}
	var unsafe *configedit.UnsafeError
	if errors.As(err, &unsafe) {
		hidden := *unsafe
		hidden.Why = v.scrub(hidden.Why)
		return &hidden
	}
	var conflict *ConflictError
	if errors.As(err, &conflict) {
		return &ConflictError{Conflicts: v.conflicts(conflict.Conflicts)}
	}
	text := v.scrub(err.Error())
	if text == err.Error() {
		return err
	}
	return &hidden{err: err, text: text}
}

// conflicts are conflicts with the texts that a page shows, and the secrets removed.
func (v *Viewer) conflicts(conflicts []savejob.Conflict) []savejob.Conflict {
	out := make([]savejob.Conflict, 0, len(conflicts))
	for _, c := range conflicts {
		c.Theirs, c.Yours = v.lines(c.Theirs), v.lines(c.Yours)
		c.By.Author, c.By.Subject = v.scrub(c.By.Author), v.scrub(c.By.Subject)
		out = append(out, c)
	}
	return out
}

// notLoaded says why the site does not load.
func (v *Viewer) notLoaded(o *opened) string {
	return v.scrub("the site does not load: " + o.loadErr.Error())
}

// scrub is a text of a page: no secret of the site reaches it, and a file has its name in the repository
// instead of the one below the cache.
func (v *Viewer) scrub(s string) string {
	if v.Mirror != nil {
		s = v.Mirror.inRepository(s)
	}
	if v.Scrub == nil {
		return s
	}
	return v.Scrub(s)
}

// steam is the store of what Steam says about the workshop items of the site.
func (v *Viewer) steam() *details {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cache == nil {
		v.cache = &details{
			have: map[uint64]product.FileDetails{}, at: map[uint64]time.Time{},
			now: time.Now, ask: v.Details,
		}
	}
	return v.cache
}

// details is what Steam said about the items of the site. A title is kept for a day, a
// failure for five minutes, and callers at the same time ask once.
type details struct {
	mu     sync.Mutex
	have   map[uint64]product.FileDetails
	at     map[uint64]time.Time
	failed time.Time
	now    func() time.Time
	ask    func(context.Context, []uint64) (map[uint64]product.FileDetails, error)
}

// all is what Steam says about these items: from the store, or asked for all of them in one
// call. An item that Steam does not name is remembered as not listed, and a failure for five
// minutes -- unless the caller went away: that says nothing about Steam.
func (d *details) all(caller context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	out := map[uint64]product.FileDetails{}
	var missing []uint64
	for _, id := range ids {
		if fd, ok := d.have[id]; ok && now.Sub(d.at[id]) < titleKeep {
			out[id] = fd
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		return out, nil
	}
	if !d.failed.IsZero() && now.Sub(d.failed) < titleRetry {
		return out, errors.New("no title: Steam did not answer a moment ago")
	}
	if d.ask == nil {
		return out, errors.New("no titles: Steam cannot be asked here")
	}
	ctx, cancel := context.WithTimeout(caller, titleWait)
	defer cancel()
	for start := 0; start < len(missing); start += steamBatch {
		got, err := d.ask(ctx, missing[start:min(start+steamBatch, len(missing))])
		if err != nil {
			if caller.Err() == nil {
				d.failed = now
			}
			return out, err
		}
		d.failed = time.Time{}
		for _, id := range missing[start:min(start+steamBatch, len(missing))] {
			fd := got[id] // an item that Steam does not name is not listed
			d.have[id], d.at[id] = fd, now
			out[id] = fd
		}
	}
	d.prune(now)
	return out, nil
}

// prune forgets the items that are older than a day, when the store grew large.
func (d *details) prune(now time.Time) {
	if len(d.have) <= titleMax {
		return
	}
	for id, at := range d.at {
		if now.Sub(at) >= titleKeep {
			delete(d.have, id)
			delete(d.at, id)
		}
	}
}

// oneLine is a name as a page shows it: one line of printable characters, at most 80.
func oneLine(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if !unicode.IsPrint(r) {
			continue
		}
		if n == nameLimit {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
