// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// BlockedError is why a page cannot be saved here, with the reasons that the page shows.
type BlockedError struct {
	Blocked string
	Why     []string
}

func (e *BlockedError) Error() string {
	if len(e.Why) == 0 {
		return "the site cannot be saved from here: " + e.Blocked
	}
	return "the site cannot be saved from here: " + strings.Join(e.Why, "; ")
}

// ConflictError is the edits of a save that somebody else changed in the meantime: the person
// makes them again on top of the newest commit.
type ConflictError struct{ Conflicts []savejob.Conflict }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%d of the changes of this save cannot be made: somebody edited them in the meantime, "+
		"load the current state and make them again", len(e.Conflicts))
}

// Preview says what a save would do, before anything is written. It applies the edits in
// memory and resolves the site as it would be; it downloads nothing and runs no hook, and
// the whole check of a save is not its business.
func (v *Viewer) Preview(ctx context.Context, b api.SaveBody) (api.Preview, error) {
	if err := configedit.Validate(b.Edits); err != nil {
		return api.Preview{}, err
	}
	cfg, err := v.config()
	if err != nil {
		return api.Preview{}, err
	}
	o, err := v.open(ctx)
	if err != nil {
		return api.Preview{}, err
	}
	defer o.release()
	if o.view.Blocked != "" {
		return api.Preview{}, &BlockedError{Blocked: o.view.Blocked, Why: o.view.Why}
	}
	newest := o.commit
	read := func(commit string) func(string) ([]byte, error) {
		return func(path string) ([]byte, error) { return o.files.File(ctx, commit, path) }
	}

	out := api.Preview{}
	if len(b.Edits) > 0 {
		if b.Base == "" {
			return api.Preview{}, errors.New("the save does not say which commit the page was made from")
		}
		in, err := o.files.Contains(ctx, b.Base, newest)
		if err != nil {
			return api.Preview{}, err
		}
		if !in {
			return api.Preview{}, savejob.ErrRewritten
		}
		changed, err := configedit.Conflicts(read(b.Base), read(newest), b.Edits)
		if err != nil {
			return api.Preview{}, err
		}
		if len(changed) > 0 {
			conflicts, err := savejob.Explain(
				func(commit, path string) ([]byte, error) { return o.files.File(ctx, commit, path) },
				b.Base, newest, v.along(ctx, o), b.Edits, changed)
			if err != nil {
				return api.Preview{}, err
			}
			return api.Preview{}, &ConflictError{Conflicts: conflicts}
		}
	}

	// The files as the save would write them.
	edited, err := configedit.ApplyAll(read(newest), b.Edits)
	if err != nil {
		return api.Preview{}, err
	}
	for _, path := range slices.Sorted(maps.Keys(edited)) {
		old, err := fileOrEmpty(read(newest), path)
		if err != nil {
			return api.Preview{}, err
		}
		out.Files = append(out.Files, api.FileDiff{
			Path: path, Instance: instanceOfPath(path), Lines: v.lines(configedit.Lines(old, edited[path])),
		})
	}
	out.Along = v.along(ctx, o)
	out.Message = v.scrub(b.Message)
	if out.Message == "" {
		out.Message = v.scrub(configedit.Message(b.Edits, func(instance, mod string) string {
			return v.modName(ctx, o, instance, mod)
		}))
	}

	if o.tree == nil {
		// Nothing that the change would do can be told without the site, and the save fails
		// unless this change repairs it.
		out.Warnings = []api.Scoped{{Text: v.scrub("the site does not load, and the save fails unless this change repairs it: " +
			o.loadErr.Error())}}
		return out, nil
	}
	after, err := o.tree.With(edited)
	if err != nil {
		out.Warnings = []api.Scoped{{Instance: scopeOf(err), Text: v.scrub("the save would fail: " + err.Error())}}
		return out, nil
	}
	if err := v.winnable(cfg, after, b.Edits); err != nil {
		return api.Preview{}, err
	}
	if _, err := resolve.ResolveAll(cfg, after); err != nil {
		out.Warnings = []api.Scoped{{Instance: scopeOf(err), Text: v.scrub("the save would fail: " + err.Error())}}
		return out, nil
	}
	out.Effects = v.effects(b.Edits)
	if text := v.downloads(ctx, cfg, after, b.Edits); text != "" {
		out.Effects = append(out.Effects, api.Scoped{Text: v.scrub(text)})
		sortEffects(out.Effects)
	}
	out.Warnings = append(out.Warnings, v.warnings(ctx, cfg, o, after, b.Edits)...)
	out.AlsoIn = v.alsoIn(ctx, o, b.Edits)
	return out, nil
}

// along are the commits that come to the servers with this save.
func (v *Viewer) along(ctx context.Context, o *opened) []site.Commit {
	if o.served == "" || o.served == o.commit {
		return nil
	}
	commits, err := o.files.Log(ctx, o.served, o.commit, behindLimit)
	if err != nil {
		return nil
	}
	return v.commitsOf(commits)
}

// lines is the changed lines of one file with the secrets of the site removed.
func (v *Viewer) lines(lines []configedit.DiffLine) []configedit.DiffLine {
	out := make([]configedit.DiffLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, configedit.DiffLine{Op: l.Op, Text: v.scrub(l.Text)})
	}
	return out
}

// instanceOfPath is the server whose file a path is, "" for site.yaml.
func instanceOfPath(path string) string {
	if name, ok := instanceFile(path); ok {
		return name
	}
	return ""
}

// instanceFile is the name of the server whose file path is, false for any other path.
func instanceFile(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "instances/")
	if !ok {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, "/instance.yaml")
	if !ok || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return name, true
}

// scopeOf is the server of a *site.ScopeError, "" for the site of all servers.
func scopeOf(err error) string {
	var scope *site.ScopeError
	if errors.As(err, &scope) {
		return scope.Instance
	}
	return ""
}

// modName is how a text of a review names a mod: the note of its line, else its key.
func (v *Viewer) modName(ctx context.Context, o *opened, instance, mod string) string {
	if instance != "" && o.tree != nil {
		file, err := o.file(ctx, instancePath(instance))
		if err == nil {
			if entries, err := configedit.Entries(file); err == nil {
				for _, e := range entries {
					if e.Ref.Key() == mod && e.Note != "" {
						return v.scrub(oneLine(e.Note))
					}
				}
			}
		}
	}
	return v.scrub(oneLine(mod))
}

// winnable refuses a value that site would read as "not set" while the value that counts for
// the server is not that: the person would save a change that does nothing.
func (v *Viewer) winnable(cfg *config.Config, after *site.Tree, edits []configedit.Edit) error {
	for i, e := range edits {
		if e.Instance == "" || !isSetting(e) || e.Action != configedit.Set {
			continue
		}
		f, ok := fieldOf(e.Setting)
		if !ok || !isZeroValue(f, e.Value) {
			continue
		}
		inst, err := resolve.Resolve(cfg, after, e.Instance)
		if err != nil {
			continue
		}
		now, ok := resolvedValue(inst, e.Setting)
		if !ok || sameValue(now, e.Value) {
			continue
		}
		return &configedit.FieldError{Index: i, Field: e.Setting, Text: fmt.Sprintf(
			"a server cannot set %s against the site default %s", wordOf(f.Kind, e.Value), wordOf(f.Kind, jsonOf(now)))}
	}
	return nil
}

// effects is what the edits do and when, in the order of the servers, the whole site first.
func (v *Viewer) effects(edits []configedit.Edit) []api.Scoped {
	var out []api.Scoped
	seen := map[api.Scoped]bool{}
	add := func(instance, text string) {
		s := api.Scoped{Instance: instance, Text: v.scrub(text)}
		if seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, name := range changedLists(edits) {
		text := "at the next start"
		if next := v.next(name); !next.IsZero() {
			text += ", scheduled " + when(next)
		}
		add(name, text)
	}
	for _, e := range edits {
		if !isSetting(e) {
			continue
		}
		switch path := settingPath(e); {
		case path == "restarts.schedule":
			add(e.Instance, "the new restart times apply at once")
		case strings.HasPrefix(path, "updates.restart_announce."):
			add(e.Instance, "at the next countdown, one that runs keeps its times")
		case strings.HasPrefix(path, "updates."):
			add(e.Instance, "at the next update check")
		}
	}
	sortEffects(out)
	return out
}

// sortEffects puts the effects of the whole site first and the servers after them in their
// order; the order within one of them stays what it is.
func sortEffects(effects []api.Scoped) {
	slices.SortStableFunc(effects, func(a, b api.Scoped) int {
		switch {
		case a.Instance == b.Instance:
			return 0
		case a.Instance == "":
			return -1
		case b.Instance == "":
			return 1
		}
		return strings.Compare(a.Instance, b.Instance)
	})
}

// warnings are what the person has to know before saving.
func (v *Viewer) warnings(ctx context.Context, cfg *config.Config, o *opened, after *site.Tree, edits []configedit.Edit) []api.Scoped {
	var out []api.Scoped
	add := func(instance, text string) {
		out = append(out, api.Scoped{Instance: instance, Text: v.scrub(text)})
	}
	// Items of a mod that a server runs and that is off after the save are gone.
	for _, name := range changedLists(edits) {
		inst, err := resolve.Resolve(cfg, after, name)
		if err != nil {
			continue
		}
		ran, ok := units.Running(inst)
		if !ok {
			continue // a server that never started loses nothing
		}
		gone := make([]string, 0, len(ran.Mods))
		for mod := range ran.Mods {
			key := strings.TrimPrefix(mod, "@")
			if key == resolve.AdminName || onAfter(after, name, key) {
				continue
			}
			gone = append(gone, v.modName(ctx, o, name, key))
		}
		if len(gone) == 0 {
			continue
		}
		slices.Sort(gone)
		text := "the items of " + inList(gone) + " disappear from the world at the next start"
		if inst.Backup.Before != nil && slices.Contains(inst.Backup.Before, "mod_update") {
			text += "; dzo takes a snapshot before that"
		}
		add(name, text)
	}
	// Without dzo-admin the map and the player actions of a server stop working.
	for _, name := range changedLists(edits) {
		if hasAdmin(o.tree, name) && !hasAdmin(after, name) {
			add(name, "without dzo-admin the map and the player actions of this server stop working")
		}
	}
	// The last dzo-admin needs serve.enabled, or a sync stops dzo serve.
	if adminBefore(o.tree) && !anyAdmin(after) && !serveEnabled(cfg) {
		add("", "the save will fail: no server would use dzo-admin any more, and dzo serve would lose its unit; "+
			"set serve.enabled: true in config.yaml")
	}
	// An item that Steam does not list can still be added, but the host may not download it.
	for _, e := range edits {
		if e.Action != configedit.ModAdd && e.Action != configedit.ModOn {
			continue
		}
		id, err := strconv.ParseUint(e.Mod, 10, 64)
		if err != nil || id == 0 {
			continue
		}
		if installed(cfg, after, e.Instance, id) {
			continue
		}
		if v.lists(ctx, id) {
			continue
		}
		add(e.Instance, fmt.Sprintf("Steam does not list %d: the save fails if this host cannot download it", id))
	}
	// A server whose own 0 or false does not count against a new default says nothing.
	for _, e := range edits {
		if e.Instance != "" || !isSetting(e) || e.Action != configedit.Set {
			continue
		}
		f, ok := fieldOf(e.Setting)
		if !ok {
			continue
		}
		for _, name := range after.InstanceNames() {
			file, err := o.file(ctx, instancePath(name))
			if err != nil {
				continue
			}
			vals, err := configedit.Values(file, true)
			if err != nil {
				continue
			}
			own := vals[e.Setting].Own
			if len(own) == 0 || saysSomething(f, own) {
				continue
			}
			add(name, fmt.Sprintf("its own %s does not count against the new default %s",
				wordOf(f.Kind, own), wordOf(f.Kind, e.Value)))
		}
	}
	return out
}

// alsoIn is the same change on the other servers that list the mod, ready to add to the save.
func (v *Viewer) alsoIn(ctx context.Context, o *opened, edits []configedit.Edit) []api.AlsoIn {
	var out []api.AlsoIn
	names := o.tree.InstanceNames()
	for _, e := range edits {
		if e.Action != configedit.ModOff && e.Action != configedit.ModOn {
			continue
		}
		for _, other := range names {
			if other == e.Instance || changes(other, e.Mod, edits) {
				continue
			}
			file, err := o.file(ctx, instancePath(other))
			if err != nil {
				continue
			}
			entries, err := configedit.Entries(file)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.Ref.Key() != e.Mod {
					continue
				}
				// Switching off: the other server has it on. Switching on: it has it off,
				// and not on as well.
				if e.Action == configedit.ModOff && !entry.On {
					continue
				}
				if e.Action == configedit.ModOn && (!entry.On && !onIn(entries, e.Mod)) {
					continue
				}
				out = append(out, api.AlsoIn{
					Instance: other,
					Title:    v.modName(ctx, o, other, e.Mod),
					Edit:     configedit.Edit{Instance: other, Action: e.Action, Mod: e.Mod, N: entry.N},
				})
				break
			}
		}
	}
	return out
}

// changes says whether the request changes this mod on that server already.
func changes(instance, mod string, edits []configedit.Edit) bool {
	for _, e := range edits {
		if e.Instance == instance && e.Mod == mod && !isSetting(e) {
			return true
		}
	}
	return false
}

// onIn says whether a list has this mod on.
func onIn(entries []configedit.Entry, mod string) bool {
	for _, e := range entries {
		if e.On && e.Ref.Key() == mod {
			return true
		}
	}
	return false
}

// changedLists are the servers whose mod list the edits change.
func changedLists(edits []configedit.Edit) []string {
	var out []string
	for _, e := range edits {
		if e.Instance == "" || isSetting(e) || slices.Contains(out, e.Instance) {
			continue
		}
		out = append(out, e.Instance)
	}
	slices.Sort(out)
	return out
}

// isSetting says whether an edit changes a setting instead of a mod list.
func isSetting(e configedit.Edit) bool {
	switch e.Action {
	case configedit.Set, configedit.Reset, configedit.QuietOff, configedit.QuietOn:
		return true
	}
	return false
}

// settingPath is the setting that an edit changes; quiet_off and quiet_on change the quiet
// hours.
func settingPath(e configedit.Edit) string {
	if e.Setting == "" && (e.Action == configedit.QuietOff || e.Action == configedit.QuietOn) {
		return "updates.quiet_hours"
	}
	return e.Setting
}

// fieldOf is the setting with this path of the page.
func fieldOf(path string) (configedit.Field, bool) {
	for _, f := range configedit.Fields() {
		if f.Path == path {
			return f, true
		}
	}
	return configedit.Field{}, false
}

// isZeroValue says whether a value counts as "not set": site fills such a value from the
// defaults, so a server that sets it changes nothing.
func isZeroValue(f configedit.Field, raw json.RawMessage) bool {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	switch f.Kind {
	case configedit.KindBool:
		b, _ := v.(bool)
		return !b
	case configedit.KindMinutes:
		n, _ := v.(float64)
		return n == 0
	case configedit.KindDuration:
		s, _ := v.(string)
		d, err := time.ParseDuration(s)
		return err == nil && d == 0
	case configedit.KindText, configedit.KindPolicy:
		s, _ := v.(string)
		return s == ""
	}
	return false
}

// wordOf is a value as a page says it: a duration as 1h30m, a number as it is, a text in
// quotes.
func wordOf(kind configedit.Kind, raw json.RawMessage) string {
	switch kind {
	case configedit.KindDuration, configedit.KindText, configedit.KindPolicy:
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if kind == configedit.KindDuration {
				return s
			}
			return strconv.Quote(s)
		}
	}
	return strings.TrimSpace(string(raw))
}

// jsonOf is a value of a resolved instance as the JSON of its setting.
func jsonOf(v any) json.RawMessage {
	if d, ok := v.(time.Duration); ok {
		v = durationText(d)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return raw
}

// durationText writes a duration the way the files write it.
func durationText(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	return d.String()
}

// sameValue says whether a value of a resolved instance is the one of the edit.
func sameValue(have any, raw json.RawMessage) bool {
	return strings.TrimSpace(string(jsonOf(have))) == strings.TrimSpace(string(raw))
}

// resolvedValue is the value that a resolved server has for a setting.
func resolvedValue(inst *resolve.Instance, path string) (any, bool) {
	get, ok := resolvedFields[path]
	if !ok {
		return nil, false
	}
	return get(inst), true
}

// resolvedFields is where the value of a resolved server is for each setting that a server
// cannot set against a site default. A list and restart_minute are not in it: their zero
// value counts as a value.
var resolvedFields = map[string]func(*resolve.Instance) any{
	"restarts.announce.minutes":            func(i *resolve.Instance) any { return i.Restarts.Announce.Minutes },
	"restarts.announce.lock":               func(i *resolve.Instance) any { return i.Restarts.Announce.Lock },
	"restarts.announce.kick":               func(i *resolve.Instance) any { return i.Restarts.Announce.Kick },
	"restarts.announce.text":               func(i *resolve.Instance) any { return i.Restarts.Announce.Text },
	"updates.policy":                       func(i *resolve.Instance) any { return string(i.Updates.Policy) },
	"updates.check_interval":               func(i *resolve.Instance) any { return i.Updates.CheckInterval.Std() },
	"updates.min_restart_interval":         func(i *resolve.Instance) any { return i.Updates.MinRestartInterval.Std() },
	"updates.batch_delay":                  func(i *resolve.Instance) any { return i.Updates.BatchDelay.Std() },
	"updates.max_delay":                    func(i *resolve.Instance) any { return i.Updates.MaxDelay.Std() },
	"updates.apply_with_scheduled_restart": func(i *resolve.Instance) any { return i.Updates.ApplyWithScheduledRestart },
	"updates.restart_announce.minutes":     func(i *resolve.Instance) any { return i.Updates.RestartAnnounce.Minutes },
	"updates.restart_announce.lock":        func(i *resolve.Instance) any { return i.Updates.RestartAnnounce.Lock },
	"updates.restart_announce.kick":        func(i *resolve.Instance) any { return i.Updates.RestartAnnounce.Kick },
	"updates.restart_announce.text":        func(i *resolve.Instance) any { return i.Updates.RestartAnnounce.Text },
}

// onAfter says whether a server lists a mod that is on after the save.
func onAfter(tree *site.Tree, name, mod string) bool {
	for _, ref := range tree.Instances[name].Mods {
		if ref.Key() == mod {
			return true
		}
	}
	return false
}

// hasAdmin says whether a server runs dzo-admin.
func hasAdmin(tree *site.Tree, name string) bool {
	if tree == nil {
		return false
	}
	for _, ref := range tree.Instances[name].Mods {
		if ref.Local == resolve.AdminName {
			return true
		}
	}
	return false
}

// adminBefore says whether any server ran dzo-admin before the save.
func adminBefore(tree *site.Tree) bool {
	if tree == nil {
		return false
	}
	for _, name := range tree.InstanceNames() {
		if hasAdmin(tree, name) {
			return true
		}
	}
	return false
}

// anyAdmin says whether any server runs dzo-admin after the save.
func anyAdmin(tree *site.Tree) bool { return adminBefore(tree) }

// serveEnabled says whether config.yaml makes dzo serve run in any case.
func serveEnabled(cfg *config.Config) bool { return cfg.Serve.Enabled != nil && *cfg.Serve.Enabled }

// installed says whether this host has a version of a workshop mod that a server lists.
func installed(cfg *config.Config, tree *site.Tree, instance string, id uint64) bool {
	cur, err := product.ModStore(cfg.Paths.Cache, workshopApp(cfg, tree, instance), id).Current()
	return err == nil && cur != ""
}

// workshopApp is the workshop app that the mods of a server come from.
func workshopApp(cfg *config.Config, tree *site.Tree, instance string) uint32 {
	if inst, ok := tree.Instances[instance]; ok {
		if p, ok := cfg.Products[inst.Product]; ok {
			return p.WorkshopAppID
		}
	}
	for _, inst := range tree.Instances {
		if p, ok := cfg.Products[inst.Product]; ok {
			return p.WorkshopAppID
		}
	}
	return 0
}

// lists says whether Steam shows an item.
func (v *Viewer) lists(ctx context.Context, id uint64) bool {
	got, err := v.steam().all(ctx, []uint64{id})
	if err != nil {
		return true // a failure of Steam says nothing about the item
	}
	fd, ok := got[id]
	return !ok || fd.Result == 1
}

// next is when the server restarts next, if that is known.
func (v *Viewer) next(name string) time.Time {
	if v.Next == nil {
		return time.Time{}
	}
	return v.Next(name)
}

// when is a time as a page says it: the hour of today, and with another day the day too.
func when(t time.Time) string {
	t = t.Local()
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Mon 02 Jan 15:04")
}

// inList names at most five of these and counts the rest.
func inList(items []string) string {
	const most = 5
	if len(items) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(items[:most], ", "), len(items)-most)
	}
	return strings.Join(items, ", ")
}

// downloads are the mods that a save has to fetch before it can go on, as a page says it.
func (v *Viewer) downloads(ctx context.Context, cfg *config.Config, after *site.Tree, edits []configedit.Edit) string {
	refresh := map[string]bool{}
	for _, e := range edits {
		if e.Action == configedit.ModAdd || e.Action == configedit.ModOn {
			refresh[e.Mod] = true
		}
	}
	missing := map[string]bool{}
	owner := map[string]string{} // the server that lists a mod
	var ids []uint64
	for _, name := range after.InstanceNames() {
		inst, err := resolve.Resolve(cfg, after, name)
		if err != nil {
			continue
		}
		for _, m := range inst.Mods {
			key := m.Local
			if key == "" {
				key = strconv.FormatUint(m.ID, 10)
			}
			owner[key] = name
			if m.Generation == "" {
				missing[key] = true
				if m.ID != 0 {
					ids = append(ids, m.ID)
				}
				continue
			}
			if !refresh[key] || m.ID == 0 {
				continue
			}
			ids = append(ids, m.ID) // looked at below: it may be older than Steam has it
		}
	}
	if len(missing) == 0 && len(ids) == 0 {
		return ""
	}
	got, _ := v.steam().all(ctx, dedupe(ids))
	var total int64
	known := true
	for _, id := range dedupe(ids) {
		key := strconv.FormatUint(id, 10)
		fd, listed := got[id]
		if missing[key] {
			if listed && fd.FileSize > 0 {
				total += fd.FileSize
				continue
			}
			known = false
			continue
		}
		if !listed || fd.Result != 1 {
			continue
		}
		if stale(cfg, after, owner[key], id, fd.TimeUpdated) {
			missing[key] = true
			if fd.FileSize > 0 {
				total += fd.FileSize
				continue
			}
			known = false
		}
	}
	for key := range missing {
		if _, err := strconv.ParseUint(key, 10, 64); err != nil {
			known = false // a local mod has no size from Steam
		}
	}
	if len(missing) == 0 {
		return ""
	}
	if !known || total == 0 {
		return fmt.Sprintf("downloads %d mods first", len(missing))
	}
	return fmt.Sprintf("downloads %s first (%d mods)", sizeText(total), len(missing))
}

// stale says whether the version that the host has of a mod is older than the one Steam lists.
func stale(cfg *config.Config, tree *site.Tree, instance string, id uint64, updated int64) bool {
	cur, err := product.ModStore(cfg.Paths.Cache, workshopApp(cfg, tree, instance), id).Current()
	if err != nil || cur == "" {
		return true
	}
	return product.BaseGeneration(cur) != product.ModGenerationID(updated, 0)
}

// dedupe keeps the first of each id.
func dedupe(ids []uint64) []uint64 {
	var out []uint64
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// sizeText is a size of a download as a page says it.
func sizeText(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.0f KB", float64(n)/1e3)
}

// fileOrEmpty is a file of a commit, empty for one that the commit does not have.
func fileOrEmpty(read func(string) ([]byte, error), path string) ([]byte, error) {
	b, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}
