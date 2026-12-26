// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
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
	Locals            []string // the mods of the repository that the server does not list
	Err               string   // the page could not be made: what the page says instead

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
		if e.Instance == instance {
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
	return api.SaveBody{Base: form.Get("commit"), Edits: edits}, nil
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
