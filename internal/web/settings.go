// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// maxModRows bounds the rows of the mods form of one page. A server that has more is no list that a page
	// shows usefully, and every edit of it is checked again on the host.
	maxModRows = 1000
	// maxAddLen bounds the JSON that the page writes for a mod that somebody adds.
	maxAddLen = 1 << 10
	// maxListLen bounds the JSON that the page writes for its mods list, which a review plans against.
	maxListLen = 1 << 20
	// workshopFile is where the ID of a mod leads.
	workshopFile = "https://steamcommunity.com/sharedfiles/filedetails/?id="
)

// rowPattern is a row of a mod that the list has: its place in the list of the page, and whether it is on.
var rowPattern = regexp.MustCompile(`^(\d+):([01])$`)

// settingsView is the Settings tab of a server: the mods of its list.
type settingsView struct {
	Backend, Instance string
	Commit            string
	Why               *whyBox // why the list cannot be changed here, or what could not be read
	ModsWhy           string  // why this list cannot be changed in its file
	OnlyAdmin         bool    // the person may not change anything: one line instead of the box
	Ctl               bool    // the person may change the list, and the list can be changed
	Count             string
	Rows              []modRow
	// Base is the route of the page: the settings of a server, or those of the site defaults.
	Base string
	// Defaults makes the page the one of the site defaults: no mods, no instance bar.
	Defaults bool
	// SetCtl is true when the person may change the times, and Bar when anything of the page
	// can be changed.
	SetCtl bool
	Bar    bool
	Part   settingsPart
	Locals []string // the mods of the repository that the server does not list
	Err    string   // the page could not be made: what the page says instead

	List   string     // the list that the page shows, as JSON: a review plans the rows against it
	Save   *saveState // the save of the installation, while it runs or just after it
	After  *afterSave // what the page offers after a save that ended
	Behind *behindBox // changes in the repository that the servers do not have yet
	Noted  []string   // changes of a save that the page does not take over, in sentences
}

// whyBox is the box above the list: why it cannot be changed, or what could not be read.
type whyBox struct {
	Title string
	Text  []template.HTML
}

// modRow is one row of the mods list of a page.
type modRow struct {
	Key, Name, ID, Link string
	Words               string // "server only", "debug client", or nothing
	Running             string // "from the next start", "still loaded until the next start"
	Field               string // the value of the form field of the row: "12:1", or the JSON of one that is added
	Was                 string // what the page shows as the old state: "12:1", "" for a row that it adds
	Place               int    // its place in the load order, 0 for a mod that is off
	On                  bool   // the mod is in the list, not switched off
	Ctl                 bool   // the row has its controls: the person may change the list
	ShowName            bool   // the name differs from the ID, so that it is printed once
	First, Last         bool   // the row at the top or the bottom of the list: it cannot move that way
}

// blockedTitles is what the page calls each reason that the API gives for a site that cannot be changed here.
var blockedTitles = map[string]string{
	api.BlockedAutoPush:    "Editing is switched off",
	api.BlockedRemote:      "This installation has no site repository to save to",
	api.BlockedDirty:       "The site on the host has changes that are not in git",
	api.BlockedAhead:       "The site on the host has commits that are not pushed",
	api.BlockedSplit:       "The site on the host and the repository went separate ways",
	api.BlockedUnreachable: "The repository does not answer",
}

const (
	// unknownBlocked is the title of a reason that this dzo web does not know: a newer dzo serve has it.
	unknownBlocked = "The settings cannot be changed here at the moment"
	// notAllRead is the title of the box while the list can be changed in part.
	notAllRead = "Not everything could be read"
)

// fill says what the page shows, from what the API answered about the server.
func (v *settingsView) fill(r *http.Request, view api.ConfigView) {
	// filled below: the part needs the route of the page, which names the backend
	v.Commit, v.ModsWhy, v.Locals = view.Commit, view.ModsWhy, view.Locals
	edit := holds(r, api.PermConfigEdit)
	v.Ctl = edit && view.Editable && view.ModsWhy == ""
	switch {
	case !edit:
		v.OnlyAdmin = true
	case !view.Editable:
		v.Why = &whyBox{Title: blockedTitle(view.Blocked), Text: reasons(view.Why)}
	case len(view.Why) > 0:
		v.Why = &whyBox{Title: notAllRead, Text: reasons(view.Why)}
	}
	v.Base = pageBase(v.Backend, v.Instance)
	v.SetCtl = edit && view.Editable
	v.Bar = v.Ctl || v.SetCtl
	v.Part = timesOf(view, v.SetCtl)
	if v.SetCtl && !v.Defaults {
		v.Part.DefaultsURL = pageBase(v.Backend, "") + "/settings"
	}
	v.List = jsonOf(view.Mods)
	src := make([]rowSource, len(view.Mods))
	for i, m := range view.Mods {
		src[i] = rowSource{From: i, On: m.On, Was: m.On, Entry: m}
	}
	v.rowsOf(src)
}

// rowSource is one row of the list of a page: the entry that the list had (From, -1 for one that a save
// adds) with the state that it has now, and the state that the page shows as the old one.
type rowSource struct {
	From  int
	On    bool
	Was   bool
	Entry api.ConfigEntry
	Add   *added // a mod that a save adds, instead of an entry of the list
}

// rowsOf fills the rows of the page from their sources.
func (v *settingsView) rowsOf(src []rowSource) {
	v.Rows = make([]modRow, 0, len(src))
	place := 0
	for i, s := range src {
		entry := s.Entry
		row := modRow{On: s.On, Ctl: v.Ctl}
		if s.Add != nil {
			entry = entryOfAdd(*s.Add)
			row.Field = jsonOf(*s.Add) // a row that the page adds carries the edit that writes it
		} else {
			row.Field = fmt.Sprintf("%d:%d", s.From, onBit(s.On))
			row.Was = fmt.Sprintf("%d:%d", s.From, onBit(s.Was))
		}
		row.Key, row.Name, row.Words, row.Running = entry.Mod, entry.Name, wordsOf(entry), runningOf(entry)
		if entry.ID != 0 { // a mod of the repository has no ID and no link
			row.ID, row.Link = strconv.FormatUint(entry.ID, 10), workshopFile+strconv.FormatUint(entry.ID, 10)
		}
		row.ShowName, row.First, row.Last = row.Name != "" && row.Name != row.ID, i == 0, i == len(src)-1
		if s.On {
			place++
			row.Place = place
		}
		v.Rows = append(v.Rows, row)
	}
	v.Count = countText(v.Rows)
}

// entryOfAdd is the row of a mod that a save adds: a workshop item by its ID, or a mod of the repository.
func entryOfAdd(a added) api.ConfigEntry {
	entry := api.ConfigEntry{Mod: a.Mod, Name: a.Title, Server: a.Server, On: true}
	if entry.Name == "" {
		entry.Name = a.Mod
	}
	if !a.Local {
		if id, err := strconv.ParseUint(a.Mod, 10, 64); err == nil {
			entry.ID = id
		}
	}
	return entry
}

// addedOfEdit is the row of a mod that a save adds, as the form of the page sends it.
func addedOfEdit(e configedit.Edit, on bool) added {
	return added{Mod: e.Mod, Local: e.Local, Server: e.Server, Title: e.Title, On: &on}
}

// entriesIn is the list of a page as the edits of it name their entries.
func entriesIn(view api.ConfigView) []configedit.Entry { return entriesInView(view.Mods) }

// entriesInView is a list as the edits of it name their entries.
func entriesInView(mods []api.ConfigEntry) []configedit.Entry {
	out := make([]configedit.Entry, len(mods))
	for i, m := range mods {
		ref := site.ModRef{ID: m.ID}
		if m.ID == 0 {
			ref = site.ModRef{Local: m.Mod, Server: m.Server, DebugClient: m.DebugClient}
		}
		out[i] = configedit.Entry{Ref: ref, On: m.On, N: m.N}
	}
	return out
}

// fillAgain fills the page from the edits of a save that ended without a push: the rows that it wanted,
// and what of them the list does not take over any more.
func (v *settingsView) fillAgain(view api.ConfigView, rec savejob.Record, instance string) {
	want, left := configedit.Replay(instance, entriesIn(view), rec.Edits)
	// The times of the save come back as the values that it wanted.
	again := view
	again.Settings = settingsAgain(view.Settings, rec.Edits, instance)
	v.Part = timesOf(again, v.SetCtl)
	src := make([]rowSource, len(want))
	for i, w := range want {
		switch {
		case w.From >= 0:
			src[i] = rowSource{From: w.From, On: w.On, Was: view.Mods[w.From].On, Entry: view.Mods[w.From]}
		case w.Add != nil:
			add := addedOfEdit(*w.Add, w.On)
			src[i] = rowSource{From: -1, On: w.On, Add: &add}
		}
	}
	v.rowsOf(src)
	var mine []configedit.Edit
	for _, e := range left {
		if e.Instance == instance && !isSettingEdit(e) {
			mine = append(mine, e)
		}
	}
	if names := namesOfEdits(view, mine); len(names) > 0 {
		v.Noted = append(v.Noted, "Not taken over, because the list changed: "+strings.Join(names, ", ")+".")
	}
	if names := otherInstances(rec.Edits, instance); len(names) > 0 {
		v.Noted = append(v.Noted, "The same change for "+strings.Join(names, ", ")+" can be ticked in the review again.")
	}
}

// settingsAgain is the settings of a page with the edits of a save that ended without a push:
// the value that the save wanted, not the one that the file holds.
func settingsAgain(settings []api.ConfigSetting, edits []configedit.Edit, instance string) []api.ConfigSetting {
	out := slices.Clone(settings)
	at := make(map[string]int, len(out))
	for i, s := range out {
		at[s.Field.Path] = i
	}
	for _, e := range edits {
		if e.Instance != instance || !isSettingEdit(e) {
			continue
		}
		path := cmp.Or(e.Setting, quietHoursPath)
		i, ok := at[path]
		if !ok {
			continue
		}
		switch e.Action {
		case configedit.Set:
			out[i].Own = e.Value
		case configedit.Reset:
			out[i].Own = nil
		case configedit.QuietOff:
			out[i].Off, out[i].Own = out[i].Own, nil
		case configedit.QuietOn:
			out[i].Own, out[i].Off = out[i].Off, nil
		}
	}
	return out
}

// namesOfEdits is the name of every mod that these edits are about, once.
func namesOfEdits(view api.ConfigView, edits []configedit.Edit) []string {
	var out []string
	for _, e := range edits {
		if e.Mod == "" {
			continue
		}
		if name := nameOfMod(view, e.Mod); !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// settingsPage is the Settings tab of a server. The list is for the rank of an operator up; a control of the
// list needs config.edit.
func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	if roleOn(infoOf(r), inst).Rank() < api.RoleOperator.Rank() {
		http.Error(w, "your role cannot see the settings of a server", http.StatusForbidden)
		return
	}
	st, serr := c.Status(r.Context(), inst)
	view, err := c.InstanceConfig(r.Context(), inst)
	code, v := http.StatusOK, settingsView{Backend: b.Name, Instance: inst}
	switch {
	case notOffered(err):
		code, v.Err = http.StatusNotFound, "This dzo serve does not offer the settings."
	case err != nil:
		code, v.Err = http.StatusBadGateway, unread("the settings", err)
	default:
		v.fill(r, view)
		s.fillSave(r, c, &v, view, st, inst)
	}
	pg := s.page(r, "Settings", b.Name, inst, "settings", v)
	s.setFacts(&pg, r, st, serr)
	s.renderCode(w, code, "settings", pg)
}

// defaultsPage is the page of the site defaults: the settings that every server has unless it
// says something else. Only a person who may change the site sees it.
func (s *Server) defaultsPage(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot change the settings of the site", http.StatusForbidden)
		return
	}
	c := s.client(b, r)
	view, err := c.DefaultsConfig(r.Context())
	code, v := http.StatusOK, settingsView{Backend: b.Name, Defaults: true}
	switch {
	case notOffered(err):
		code, v.Err = http.StatusNotFound, "This dzo serve does not offer the settings."
	case err != nil:
		code, v.Err = http.StatusBadGateway, unread("the settings", err)
	default:
		v.fill(r, view)
		s.fillSave(r, c, &v, view, admin.Status{}, "")
	}
	s.renderCode(w, code, "settings", s.page(r, "Site defaults", b.Name, "", "settings", v))
}

// fillSave adds what the page says about saves: the one that runs or just ended, the changes that the
// servers do not have yet, and the edits of a save that ended without a push, for a page that names it.
func (s *Server) fillSave(r *http.Request, c *apiclient.Client, v *settingsView, view api.ConfigView, st admin.Status, inst string) {
	if !holds(r, api.PermConfigEdit) {
		return // no state of a save for a person who cannot change the site
	}
	rec, err := c.SaveState(r.Context())
	switch {
	case notOffered(err):
		return
	case err != nil:
		v.Save = &saveState{Backend: v.Backend, Instance: inst, Bad: true, Text: unread("the save", err)}
		return
	}
	asking := false
	if rec.ID == "" && r.URL.Query().Get("saved") != "" {
		// The request of a save comes before its record: the page asks again until that is there.
		v.Save, asking = &saveState{Backend: v.Backend, Instance: inst, Text: "The save is starting", Poll: true}, true
	}
	if rec.ID != "" {
		// A list that nobody can change here is the one of the repository: the changes of a save are no
		// rows of it.
		if id := r.URL.Query().Get("again"); v.Ctl && id != "" && id == rec.ID && rec.Final() && !rec.Pushed {
			v.fillAgain(view, rec.Record, inst)
		}
		v.Save = s.stateOf(r, s.backend(v.Backend), inst, rec, len(view.Behind) > 0)
		asking = v.Save != nil && v.Save.Poll
		if v.Save != nil && !v.Save.Poll {
			v.After = s.afterOf(r, s.backend(v.Backend), inst, st, rec, view, v.Ctl)
		}
	}
	// A save of the changes that the servers lack is no offer while one runs, nor on a page that is blocked.
	if !asking && view.Editable && view.Blocked == "" {
		v.Behind = behindOf(v.Backend, inst, view, s.now())
	}
}

// notOffered reports whether the API says that dzo serve does not offer the settings: it has no such route, as
// an older one, or it has no editor.
func notOffered(err error) bool {
	var answer *apiclient.Error
	var edit *api.EditError
	switch {
	case err == nil:
		return false
	case errors.As(err, &edit):
		return edit.Status == http.StatusNotFound || edit.Text == api.NoEditor
	case errors.As(err, &answer):
		return answer.Status == http.StatusNotFound
	}
	return false
}

// modPart is the part of the add dialog that the server answers for one workshop item.
type modPart struct {
	ID      uint64
	Title   string
	Size    string // "1.2 GB", "" when Steam does not say
	Updated string // "3 December 2026", "" without a time
	Listed  bool   // Steam shows the item: its title is there and needs no field
}

func partOf(item api.WorkshopItem) modPart {
	p := modPart{ID: item.ID, Title: item.Title, Listed: item.Listed}
	if item.Size > 0 {
		p.Size = downloadSize(item.Size)
	}
	if !item.Updated.IsZero() {
		p.Updated = item.Updated.Format("2 January 2006")
	}
	return p
}

// downloadSize is the size of a mod as the dialog says it.
func downloadSize(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.0f KB", float64(n)/1e3)
}

// modLookup answers the part of the add dialog: what Steam says about one item.
func (s *Server) modLookup(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot add a mod", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		http.Error(w, "no workshop ID: "+r.PathValue("id"), http.StatusBadRequest)
		return
	}
	item, err := s.client(b, r).WorkshopItem(r.Context(), id)
	if err != nil {
		http.Error(w, "The item cannot be read: "+cause(err)+".", http.StatusBadGateway)
		return
	}
	s.render(w, "modpart", partOf(item))
}

// editsOf reads the rows of the mods form of a page, in their order, and makes the edits that bring the list of v
// there. A row is "12:1" for an entry of the list, or the JSON of a mod that the page added. Nothing of the form
// is trusted: a row that it cannot read, that the list does not have, or that it names twice is an error, and so
// is an added mod that configedit would not write, or one that the list has already.
func editsOf(form url.Values, v api.ConfigView, instance string) (api.SaveBody, error) {
	rows := form["mod"]
	if len(rows) > maxModRows {
		return api.SaveBody{}, fmt.Errorf("the list has %d rows, at most %d are taken", len(rows), maxModRows)
	}
	was, mods, err := listOf(form, v)
	if err != nil {
		return api.SaveBody{}, err
	}
	listing := make([]string, len(mods))
	for i, m := range mods {
		listing[i] = m.Mod
	}
	seen := make([]bool, len(was))
	want := make([]configedit.Wanted, 0, len(rows))
	var keys []string
	for _, row := range rows {
		if m := rowPattern.FindStringSubmatch(row); m != nil {
			from, err := strconv.Atoi(m[1])
			if err != nil || from >= len(was) {
				return api.SaveBody{}, fmt.Errorf("the row %s is not in the list", m[1])
			}
			if seen[from] {
				return api.SaveBody{}, errors.New("the list names one row twice")
			}
			seen[from] = true
			want = append(want, configedit.Wanted{From: from, On: m[2] == "1"})
			continue
		}
		add, err := addedOf(row, instance, listing, keys)
		if err != nil {
			return api.SaveBody{}, err
		}
		keys = append(keys, add.Mod)
		want = append(want, configedit.Wanted{From: -1, On: add.On, Add: &add.Edit})
	}
	edits := configedit.Plan(instance, was, want)
	for _, key := range keys {
		// configedit leaves an add out that it cannot write, without a word. The page says so instead.
		if !addsMod(edits, key) {
			return api.SaveBody{}, fmt.Errorf("the mod %s cannot be added to the list", key)
		}
	}
	times, err := settingEdits(form, v, instance)
	if err != nil {
		return api.SaveBody{}, err
	}
	return api.SaveBody{Base: form.Get("commit"), Edits: append(edits, times...)}, nil
}

// listOf is the list that the rows of a form belong to: the one that the page rendered, so that a page that
// is older than the repository keeps the reading of the person, and the API says what came of it since. Both
// what the edits name and what the page shows of it come from that one list.
func listOf(form url.Values, v api.ConfigView) ([]configedit.Entry, []api.ConfigEntry, error) {
	raw := form.Get("mods")
	switch {
	case raw == "":
		return entriesIn(v), v.Mods, nil
	case len(raw) > maxListLen:
		return nil, nil, formError("The list of this page is too large.")
	}
	var mods []api.ConfigEntry
	if err := strictJSON(raw, &mods); err != nil {
		return nil, nil, formError("The list of this page cannot be read.")
	}
	if len(mods) > maxModRows {
		return nil, nil, formError(fmt.Sprintf("The list takes at most %d mods.", maxModRows))
	}
	return entriesInView(mods), mods, nil
}

// newMod is a mod that the page added: the edit that writes it, and whether it is on.
type newMod struct {
	configedit.Edit
	On bool
}

// added is a row of a mod that the page added, as the form says it.
type added struct {
	Mod    string `json:"mod"`
	Local  bool   `json:"local,omitempty"`
	Server bool   `json:"server,omitempty"`
	Title  string `json:"title,omitempty"`
	On     *bool  `json:"on,omitempty"` // absent while the mod is on
}

// addedOf reads a row of a mod that the page added. The mods that the server lists and those that the form added
// before it are both refused, because the same mod twice in a list is no list.
func addedOf(row, instance string, listing, more []string) (newMod, error) {
	unreadable := errors.New("a row of the list cannot be read")
	if len(row) > maxAddLen || !strings.HasPrefix(row, "{") {
		return newMod{}, unreadable
	}
	var a added
	if err := json.Unmarshal([]byte(row), &a); err != nil {
		return newMod{}, unreadable
	}
	if a.Mod == "" {
		return newMod{}, errors.New("a mod that is added needs an ID, or its name in the repository")
	}
	if slices.Contains(listing, a.Mod) {
		return newMod{}, fmt.Errorf("the mod %s is in the list already", a.Mod)
	}
	if slices.Contains(more, a.Mod) {
		return newMod{}, fmt.Errorf("the mod %s is added twice", a.Mod)
	}
	return newMod{Edit: configedit.Edit{Instance: instance, Action: configedit.ModAdd, Mod: a.Mod,
		Local: a.Local, Server: a.Server, Title: a.Title}, On: a.On == nil || *a.On}, nil
}

// addsMod reports whether edits add the mod with this key.
func addsMod(edits []configedit.Edit, key string) bool {
	for _, e := range edits {
		if e.Action == configedit.ModAdd && e.Mod == key {
			return true
		}
	}
	return false
}

// reasons is what the API says about a list that cannot be changed, as the page prints it.
func reasons(why []string) []template.HTML {
	out := make([]template.HTML, len(why))
	for i, s := range why {
		out[i] = codeInText(s)
	}
	return out
}

// codeInText is a text of the API as the page shows it: what stands in backquotes is a name of a file, a command
// or a value. Everything is escaped, also what stands in the backquotes: the text can quote a title from Steam.
func codeInText(s string) template.HTML {
	var b strings.Builder
	for i, part := range strings.Split(s, "`") {
		if i%2 == 1 {
			b.WriteString("<code>" + html.EscapeString(part) + "</code>")
			continue
		}
		b.WriteString(html.EscapeString(part))
	}
	return template.HTML(b.String()) //nolint:gosec // every part is escaped above
}

// blockedTitle is what the page calls a reason that the API gives.
func blockedTitle(blocked string) string {
	if title, ok := blockedTitles[blocked]; ok {
		return title
	}
	return unknownBlocked
}

// countText is how many mods of a list are on and off.
func countText(rows []modRow) string {
	on := 0
	for _, r := range rows {
		if r.On {
			on++
		}
	}
	switch off := len(rows) - on; {
	case len(rows) == 0:
		return "No mods yet."
	case off == 0:
		return fmt.Sprintf("%d on", on)
	default:
		return fmt.Sprintf("%d on, %d off", on, off)
	}
}

// wordsOf is what a row says about the entry beside its name.
func wordsOf(m api.ConfigEntry) string {
	switch {
	case m.Server:
		return "server only"
	case m.DebugClient:
		return "debug client"
	}
	return ""
}

// runningOf is what the server itself runs, against what the list says.
func runningOf(m api.ConfigEntry) string {
	switch m.Running {
	case api.RunningStarts:
		return "from the next start"
	case api.RunningStops:
		return "still loaded until the next start"
	}
	return ""
}

// onBit is the digit that the form field of a row has for on and off.
func onBit(on bool) int {
	if on {
		return 1
	}
	return 0
}

// ---- the times of a server ----

// settingText is what the page says about one setting: its label, one sentence for the owner
// of a server, and how a person writes its value.
type settingText struct {
	Label string
	Text  string
	Hint  string // the example of the form, "" when there is nothing to show
}

// quietHoursPath is the setting that the page offers in three ways.
const quietHoursPath = "updates.quiet_hours"

// settingTexts is the text of every setting that the page shows, by the path of its field.
// A test holds that it holds every field of configedit.Fields and no other.
var settingTexts = map[string]settingText{
	"restarts.schedule": {
		Label: "Restarts at",
		Text:  "The times of the planned restarts. The server restarts at once and installs waiting updates.",
		Hint:  "18:00, or Mon,Thu 16:00 for a day of the week",
	},
	"restarts.announce.minutes": {
		Label: "Countdown",
		Text:  "Minutes between the announcement and the restart.",
	},
	"restarts.announce.lock": {
		Label: "Lock",
		Text:  "From this many minutes before the restart, nobody can join.",
	},
	"restarts.announce.kick": {
		Label: "Kick",
		Text:  "At this many minutes before the restart, the players have to leave.",
	},
	"restarts.announce.text": {
		Label: "Message",
		Text:  "The line that the players read during the countdown.",
		Hint:  "Server restart",
	},
	"updates.policy": {
		Label: "When an update comes",
		Text:  "What dzo does when a mod has a new version.",
	},
	quietHoursPath: {
		Label: "Update restarts at night",
		Text:  "An update that comes in this time installs at the next restart. Scheduled restarts are not held back.",
		Hint:  "18:00-24:00",
	},
	"updates.min_restart_interval": {
		Label: "Wait at least",
		Text:  "No automatic update restart less than this after the last restart, whatever started it.",
		Hint:  "1h30m",
	},
	"updates.window": {
		Label: "Only between",
		Text:  "An automatic update restart happens only in these ranges. Nothing here means any time.",
		Hint:  "06:00-10:00",
	},
	"updates.check_interval": {
		Label: "Look for updates",
		Text:  "How often dzo asks Steam and the local sources for new versions.",
		Hint:  "1h",
	},
	"updates.batch_delay": {
		Label: "Gather updates",
		Text:  "Wait this long after the first waiting update, so that they go in one restart.",
		Hint:  "20m",
	},
	"updates.max_delay": {
		Label: "Wait at most",
		Text:  "After this long the other limits do not hold an update back. Quiet hours still count.",
		Hint:  "12h",
	},
	"updates.restart_minute": {
		Label: "At minute",
		Text:  "The minute of the hour at which an update restart happens. 0 is the full hour.",
	},
	"updates.apply_with_scheduled_restart": {
		Label: "Use the planned restart",
		Text:  "An update waits for the next planned restart instead of a restart of its own.",
	},
	"updates.restart_announce.minutes": {
		Label: "Countdown",
		Text:  "Minutes between the announcement and the restart of an update.",
	},
	"updates.restart_announce.lock": {
		Label: "Lock",
		Text:  "From this many minutes before the restart, nobody can join.",
	},
	"updates.restart_announce.kick": {
		Label: "Kick",
		Text:  "At this many minutes before the restart, the players have to leave.",
	},
	"updates.restart_announce.text": {
		Label: "Message",
		Text:  "The line that the players read during the countdown of an update.",
		Hint:  "Mod update, restart",
	},
}

// setBlock is one setting as the page shows it: its label and sentence, the value in the
// field, and where the value comes from.
type setBlock struct {
	Path, Label, Text, Hint string
	Field                   string // the kind of the field of the form: list, number, bool, text, policy
	Ctl                     bool   // the person may change it
	Own                     bool   // the file says something of its own
	Use                     string // what the form sends: own, default or off
	ID                      string // the id of the one field, "" for a list
	Line                    string // the value of the one field
	Lines                   []setLine
	Val                     string // the value that counts, and where it comes from
	Default                 string // the value of the default, for the way back to it
	Max                     int    // the largest number of a number field
	Placeholder             string
	Problem                 string // why the value of the file is no value of its kind
	Describe                string // the ids that describe the field: its problem and its error
	Off                     *setOff
}

// setLine is one field of a list: an entry, the name of its field, and the name of the
// button that removes it.
type setLine struct {
	Value, Label, Name string
}

// setOff is the three choices of quiet hours: the ranges of the file, the ranges of a
// switched-off line, and the ranges of the site defaults.
type setOff struct {
	Off        []string
	Default    []string
	HasDefault bool
}

// setCount is the countdown of a restart: its minutes, its lock and its kick in one line.
type setCount struct {
	Text string
	Ways string
	Nums []setBlock
}

// setRow is one thing of a group: one setting, or the three numbers of a countdown.
type setRow struct {
	Block *setBlock
	Count *setCount
}

// setGroup is one group of the part, with its heading.
type setGroup struct {
	Title string
	Rows  []setRow
}

// settingsPart is the part "Restarts and updates" of a settings page.
type settingsPart struct {
	Zone        string
	Groups      []setGroup
	Acts        []setRow // behind the summary "More settings"
	Open        bool     // a setting behind it has a value of its own, or a problem
	DefaultsURL string   // the page of the site defaults, "" on that page and without the right
}

// waysText says how a countdown reaches the players.
func waysText(ways []string) string {
	if len(ways) == 0 {
		return ""
	}
	return "Players see the countdown in: " + strings.Join(ways, ", ") + "."
}

// timesOf is the part "Restarts and updates" of a page. ctl says whether the person may
// change the times.
func timesOf(view api.ConfigView, ctl bool) settingsPart {
	byPath := make(map[string]api.ConfigSetting, len(view.Settings))
	for _, s := range view.Settings {
		byPath[s.Field.Path] = s
	}
	block := func(path string) *setBlock {
		s, ok := byPath[path]
		if !ok {
			return nil // a dzo serve that does not know this setting: the page says nothing of it
		}
		b := blockOf(s, ctl)
		return &b
	}
	count := func(text string, paths ...string) *setRow {
		var nums []setBlock
		for _, path := range paths {
			if b := block(path); b != nil {
				b.Label, b.Hint = "Countdown", ""
				nums = append(nums, *b)
			}
		}
		if len(nums) == 0 {
			return nil
		}
		nums[1].Label, nums[2].Label = "Lock", "Kick"
		return &setRow{Count: &setCount{Text: text, Ways: waysText(view.Ways), Nums: nums}}
	}
	one := func(path string) *setRow {
		if b := block(path); b != nil {
			return &setRow{Block: b}
		}
		return nil
	}
	rows := func(items ...*setRow) []setRow {
		var out []setRow
		for _, r := range items {
			if r != nil {
				out = append(out, *r)
			}
		}
		return out
	}

	p := settingsPart{Zone: view.Zone}
	p.Groups = []setGroup{
		{Title: "Scheduled restarts", Rows: rows(
			one("restarts.schedule"),
			count("Every planned restart counts down to it, with the numbers of the countdown below.", "restarts.announce.minutes", "restarts.announce.lock", "restarts.announce.kick"),
		)},
		{Title: "Restarts for mod updates", Rows: rows(
			one("updates.policy"),
			one(quietHoursPath),
			one("updates.min_restart_interval"),
			count("Every restart for an update counts down to it, with these numbers.", "updates.restart_announce.minutes", "updates.restart_announce.lock", "updates.restart_announce.kick"),
		)},
	}
	p.Acts = rows(
		one("updates.window"),
		one("updates.check_interval"),
		one("updates.batch_delay"),
		one("updates.max_delay"),
		one("updates.restart_minute"),
		one("updates.apply_with_scheduled_restart"),
		one("restarts.announce.text"),
		one("updates.restart_announce.text"),
	)
	for _, r := range p.Acts {
		if r.Block.Own || r.Block.Problem != "" {
			p.Open = true
		}
	}
	return p
}

// blockOf is one setting as the page shows it: the value of the file, or the one that
// counts, and where that value comes from.
func blockOf(s api.ConfigSetting, ctl bool) setBlock {
	text := settingTexts[s.Field.Path]
	b := setBlock{Path: s.Field.Path, Label: text.Label, Text: text.Text, Hint: text.Hint,
		Field: fieldWord(s.Field.Kind), Ctl: ctl, Use: "default", Own: len(s.Own) > 0}
	switch s.Field.Kind {
	case configedit.KindMinutes:
		b.Max = maxCountdown
	case configedit.KindMinute:
		b.Max = 59
	}
	b.Placeholder = placeholderOf(s.Field, text.Hint)
	b.ID, b.Describe = "s-"+s.Field.Path, "e-"+s.Field.Path
	// The value of the default, which the field of a setting without an own value holds and
	// which the button "Use the default" names.
	def, _ := configedit.Texts(s.Field, s.Default)
	if len(def) > 0 {
		b.Default = strings.Join(def, ", ")
	}
	if b.Own {
		b.Use = "own"
		lines, problem := configedit.Texts(s.Field, s.Own)
		b.Problem, b.Val = problem, valueWords(lines, "own value")
		b.Lines, b.Line = linesOfField(s.Field, lines, text.Label)
	} else {
		b.Val = valueWords(def, sourceOf(s.DefaultFrom))
		b.Lines, b.Line = linesOfField(s.Field, def, text.Label)
	}
	if b.Problem != "" {
		b.Describe = "p-" + s.Field.Path + " e-" + s.Field.Path
	}
	if s.Field.Path == quietHoursPath {
		b.Off = offOf(s, def)
		b.Use = quietUseOf(s)
	}
	return b
}

// fieldWord is the control that a kind takes: a list of times, a number, a checkbox, a text,
// or a policy of three choices.
func fieldWord(k configedit.Kind) string {
	switch k {
	case configedit.KindTimes, configedit.KindRanges:
		return "list"
	case configedit.KindDuration:
		return "duration"
	case configedit.KindText:
		return "text"
	case configedit.KindMinutes, configedit.KindMinute:
		return "number"
	case configedit.KindBool:
		return "bool"
	case configedit.KindPolicy:
		return "policy"
	}
	return ""
}

// placeholderOf is the example that the field of a setting shows: a time of the kind of a
// list, so that a person sees how one is written, else the example of the setting.
func placeholderOf(f configedit.Field, hint string) string {
	switch f.Kind {
	case configedit.KindTimes:
		return "18:00"
	case configedit.KindRanges:
		return "18:00-24:00"
	}
	return hint
}

// sourceOf is where the value that counts comes from, after the value itself.
func sourceOf(from string) string {
	switch from {
	case "site":
		return "from the site defaults"
	case "dzo":
		return "the default of dzo"
	}
	return "own value"
}

// valueWords is a value with where it comes from: "1h, the default of dzo", or "not set".
func valueWords(lines []string, source string) string {
	if len(lines) == 0 {
		return "not set"
	}
	return strings.Join(lines, ", ") + ", " + source
}

// linesOfField is the value of a setting in the fields of the form: one field for a list
// entry, and one for the other kinds.
func linesOfField(f configedit.Field, lines []string, label string) ([]setLine, string) {
	if f.Kind != configedit.KindTimes && f.Kind != configedit.KindRanges {
		if len(lines) == 0 {
			return nil, ""
		}
		return nil, lines[0]
	}
	out := make([]setLine, len(lines))
	for i, v := range lines {
		name := "Remove " + v
		if v == "" {
			name = "Remove the empty entry"
		}
		out[i] = setLine{Value: v, Label: fmt.Sprintf("%s, entry %d", label, i+1), Name: name}
	}
	return out, ""
}

// quietUseOf is the choice of quiet hours that the file shows: its own ranges, none, or the
// ranges of the site defaults.
func quietUseOf(s api.ConfigSetting) string {
	if len(s.Own) > 0 {
		if lines, _ := configedit.Texts(s.Field, s.Own); len(lines) > 0 {
			return "own"
		}
		return "off" // an empty list of its own: no quiet hours
	}
	if lines, _ := configedit.Texts(s.Field, s.Default); len(lines) > 0 {
		return "default"
	}
	return "off"
}

// offOf is what the three choices of quiet hours need: the ranges of a switched-off line,
// and those of the site defaults.
func offOf(s api.ConfigSetting, def []string) *setOff {
	off, _ := configedit.Texts(s.Field, s.Off)
	out := &setOff{Off: off, Default: def, HasDefault: len(def) > 0}
	return out
}

// ---- the settings of the form ----

// isSettingEdit says whether an edit changes a setting instead of a mod list.
func isSettingEdit(e configedit.Edit) bool {
	switch e.Action {
	case configedit.Set, configedit.Reset, configedit.QuietOff, configedit.QuietOn:
		return true
	}
	return false
}

// fileWord is what a change of this kind is in, for a sentence: a list or a file.
func fileWord(e configedit.Edit) string {
	if isSettingEdit(e) {
		return "file"
	}
	return "list"
}

// formFieldError is a fault of the form at one setting: the page shows it at that field, and
// the review names it.
type formFieldError struct {
	Path string
	Text string
}

func (e *formFieldError) Error() string { return e.Text }

// settingError is a fault of the form at the field of a setting.
func settingError(path, text string) error { return &formFieldError{Path: path, Text: text} }

// settingEdits reads the settings of the form of a page, in the order of the fields: a
// setting that the page did not touch gives no edit. A field that the page did not render is
// no field of a page, and a value that its kind does not take is a fault at its field.
func settingEdits(form url.Values, v api.ConfigView, instance string) ([]configedit.Edit, error) {
	fields := make(map[string]configedit.Field, len(configedit.Fields()))
	for _, f := range configedit.Fields() {
		fields[f.Path] = f
	}
	for name := range form {
		path, ok := strings.CutPrefix(name, "use.")
		if !ok {
			path, ok = strings.CutPrefix(name, "set.")
		}
		if !ok {
			continue
		}
		if _, known := fields[path]; !known {
			return nil, settingError(path, fmt.Sprintf("the page has no setting %s", path))
		}
	}
	was := make(map[string]api.ConfigSetting, len(v.Settings))
	for _, s := range v.Settings {
		was[s.Field.Path] = s
	}
	var out []configedit.Edit
	for _, f := range configedit.Fields() {
		s, ok := was[f.Path]
		if !ok {
			continue // this page does not show it: there is nothing to compare against
		}
		e, err := editOfSetting(form, f, s, instance)
		if err != nil {
			return nil, err
		}
		if e != nil {
			out = append(out, *e)
		}
	}
	return out, nil
}

// editOfSetting is the edit that the form of a page asks for at one setting, nil when it
// asks for none.
func editOfSetting(form url.Values, f configedit.Field, s api.ConfigSetting, instance string) (*configedit.Edit, error) {
	use := form.Get("use." + f.Path)
	switch use {
	case "":
		return nil, nil // the page does not carry this setting
	case "default":
		if len(s.Own) == 0 {
			return nil, nil
		}
		return &configedit.Edit{Instance: instance, Action: configedit.Reset, Setting: f.Path}, nil
	case "own", "off":
	default:
		return nil, settingError(f.Path, fmt.Sprintf("%q is no way for this setting", use))
	}
	texts := form["set."+f.Path]
	value, err := configedit.FromTexts(f, texts)
	if err != nil {
		// A value that the file holds and that its kind does not take goes away as it came in.
		if lines, problem := configedit.Texts(f, s.Own); problem != "" && slices.Equal(lines, texts) {
			return nil, nil
		}
		return nil, settingError(f.Path, err.Error())
	}
	empty, err := isEmptyValue(f, value)
	if err != nil {
		return nil, settingError(f.Path, err.Error())
	}
	if f.Path == quietHoursPath && (use == "off" || empty) {
		// "No quiet hours" and a list that a person emptied are the same thing.
		return quietOffOf(f, s, instance), nil
	}
	if use == "off" {
		return nil, settingError(f.Path, "a setting that is no list cannot be off")
	}
	if f.Path == quietHoursPath && len(s.Own) == 0 && configedit.SameValue(f, value, s.Off) {
		// The ranges of the switched-off line come back in, as they were.
		return &configedit.Edit{Instance: instance, Action: configedit.QuietOn, Setting: f.Path}, nil
	}
	if configedit.SameValue(f, value, s.Own) {
		return nil, nil // the value of the file, in another form
	}
	return &configedit.Edit{Instance: instance, Action: configedit.Set, Setting: f.Path, Value: value}, nil
}

// quietOffOf is the edit of "no quiet hours": the line goes off, or a server says that it has
// none against the defaults of the site.
func quietOffOf(f configedit.Field, s api.ConfigSetting, instance string) *configedit.Edit {
	if len(s.Own) > 0 {
		if lines, _ := configedit.Texts(f, s.Own); len(lines) > 0 {
			return &configedit.Edit{Instance: instance, Action: configedit.QuietOff, Setting: f.Path}
		}
		return nil // the file says no quiet hours already
	}
	if instance == "" {
		return nil // the page of the site defaults has nothing above it
	}
	if lines, _ := configedit.Texts(f, s.Default); len(lines) > 0 {
		// Without a list of its own, the defaults of the site would count.
		return &configedit.Edit{Instance: instance, Action: configedit.Set, Setting: f.Path, Value: json.RawMessage("[]")}
	}
	return nil
}

// isEmptyValue says whether a value of a list has no entry.
func isEmptyValue(f configedit.Field, value json.RawMessage) (bool, error) {
	if f.Kind != configedit.KindTimes && f.Kind != configedit.KindRanges {
		return false, nil
	}
	var ls []string
	if err := json.Unmarshal(value, &ls); err != nil {
		return false, errors.New("a list of times cannot be read")
	}
	return len(ls) == 0, nil
}
