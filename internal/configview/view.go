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

	mu    sync.Mutex
	cache *details
}

// Instance is the settings page of one server. An error is a *configedit.MissingError for
// a server that the site does not have, or a configuration that cannot be read at all.
func (v *Viewer) Instance(ctx context.Context, name string) (api.ConfigView, error) {
	cfg, err := v.config()
	if err != nil {
		return api.ConfigView{}, err
	}
	o, err := v.open(ctx)
	if err != nil {
		return api.ConfigView{}, err
	}
	defer o.release()
	view := o.view
	view.Mods, view.Settings = []api.ConfigEntry{}, []api.ConfigSetting{}
	if o.files == nil {
		return view, nil // there is no file to show, and Why says why
	}
	if !v.known(o, name) {
		return api.ConfigView{}, &configedit.MissingError{Name: name}
	}
	file, err := o.file(ctx, instancePath(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return api.ConfigView{}, &configedit.MissingError{Name: name}
	case err != nil:
		return api.ConfigView{}, err
	}

	entries, modsWhy := modsOf(file)
	view.ModsWhy = v.scrub(modsWhy)
	defs, err := v.siteValues(ctx, o)
	if err != nil {
		view.Why = append(view.Why, v.scrub(err.Error()))
	}
	own, err := configedit.Values(file, true)
	if err != nil {
		view.Why = append(view.Why, v.scrub(err.Error()))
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
			view.Why = append(view.Why, v.scrub(o.loadErr.Error()), "what the server runs cannot be looked up for that")
		}
		return view, nil
	}
	v.addRunning(ctx, cfg, o, name, entries, view.Mods)
	view.Locals = o.locals(entries)
	view.Ways = waysOf(v.announce(o, name))
	return view, nil
}

// Defaults is the settings page of the site defaults.
func (v *Viewer) Defaults(ctx context.Context) (api.ConfigView, error) {
	o, err := v.open(ctx)
	if err != nil {
		return api.ConfigView{}, err
	}
	defer o.release()
	view := o.view
	view.Mods, view.Settings = []api.ConfigEntry{}, []api.ConfigSetting{}
	if o.tree != nil {
		view.Servers = o.tree.InstanceNames()
	}
	if o.files == nil {
		return view, nil
	}
	file, err := o.file(ctx, sitePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		file = nil // a site without defaults: every server says its own
	case err != nil:
		return api.ConfigView{}, err
	}
	own, err := configedit.Values(file, false)
	if err != nil {
		view.Why = append(view.Why, v.scrub(err.Error()))
	}
	view.Settings = settingsOf(own, nil, false)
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

// sitePath is the file of the site defaults below the site.
const sitePath = "site.yaml"

// instancePath is the file of one server below the site.
func instancePath(name string) string { return filepath.Join("instances", name, "instance.yaml") }

// opened is the site as one page shows it.
type opened struct {
	files   *site.Repo // the clone that holds commit
	commit  string
	served  string     // the commit of the servers' checkout
	tree    *site.Tree // nil when the site does not load
	loadErr error
	fresh   bool // the files come from the newest commit of the branch
	view    api.ConfigView
	release func()
}

// file is the content of one file of the site as the page shows it.
func (o *opened) file(ctx context.Context, path string) ([]byte, error) {
	return o.files.File(ctx, o.commit, path)
}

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
	// The checkout of the servers, read-only: the newest commit is not to be had.
	checkout := func() (*opened, error) {
		if !v.Servers.Cloned() {
			return o, nil // there is no file to show
		}
		head, err := v.Servers.HeadCommit(ctx)
		if err != nil {
			return o, nil // nothing committed yet: no file to show
		}
		o.files, o.commit, o.served = v.Servers, head, head
		o.view.Commit = head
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
	o.release, o.files, o.commit, o.fresh = release, v.Mirror.Repo, commit, true
	o.view.Commit = commit
	if dir != "" {
		o.tree, o.loadErr = site.LoadTree(dir)
	}
	head, err := v.Servers.HeadCommit(ctx)
	if err != nil {
		return nil, err
	}
	o.served = head
	dirty, err := v.Servers.Dirty(ctx)
	if err != nil {
		return nil, err
	}
	// aheadOfBranch says whether the checkout is at or behind the newest commit of the
	// branch, so that its commits are what the next save brings.
	aheadOfBranch := head == commit
	if head != commit {
		// The checkout has the newest commit in its history, or commits of its own on top
		// of the branch, or the two have parted.
		headHere, err := v.Mirror.Repo.Contains(ctx, head, commit)
		if err != nil {
			return nil, err
		}
		aheadOfBranch = headHere
	}
	switch {
	case len(dirty) > 0:
		o.view.Blocked = api.BlockedDirty
		o.view.Why = []string{v.scrub(savejob.DirtyText(dirty))}
	case head != commit && !aheadOfBranch:
		upstream, err := v.Servers.Upstream(ctx)
		if err != nil {
			return nil, err
		}
		onBranch := false
		if upstream != "" {
			if onBranch, err = v.Mirror.Repo.Contains(ctx, upstream, commit); err != nil {
				return nil, err
			}
		}
		switch {
		case !onBranch:
			o.view.Blocked = api.BlockedSplit
			o.view.Why = []string{savejob.SplitText()}
		case upstream != head:
			ahead, err := v.Servers.Ahead(ctx, upstream)
			if err != nil {
				return nil, err
			}
			o.view.Blocked = api.BlockedAhead
			o.view.Why = []string{v.scrub(savejob.AheadText(ahead))}
		}
	}
	o.view.Editable = o.view.Blocked == ""
	if aheadOfBranch && head != commit {
		// The commits that come to the servers with the next save.
		behind, err := v.Mirror.Repo.Log(ctx, head, commit, behindLimit)
		if err != nil {
			return nil, err
		}
		o.view.Behind = v.commitsOf(behind)
	}
	return o, nil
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

// siteValues is what site.yaml of the shown commit says about the settings.
func (v *Viewer) siteValues(ctx context.Context, o *opened) (map[string]configedit.Value, error) {
	file, err := o.file(ctx, sitePath)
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
	var out []configedit.Entry
	seen := map[string]int{}
	for _, ref := range inst.Mods {
		key := ref.Key()
		out = append(out, configedit.Entry{Ref: ref, On: true, N: seen[key]})
		seen[key]++
	}
	return out, why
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
		file, err := v.Servers.File(ctx, o.served, instancePath(name))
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

// scrub is a text of a page: no secret of the site reaches it.
func (v *Viewer) scrub(s string) string {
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
// call. An item that Steam does not name is remembered as not listed.
func (d *details) all(ctx context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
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
	ctx, cancel := context.WithTimeout(ctx, titleWait)
	defer cancel()
	for start := 0; start < len(missing); start += steamBatch {
		got, err := d.ask(ctx, missing[start:min(start+steamBatch, len(missing))])
		if err != nil {
			d.failed = now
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
