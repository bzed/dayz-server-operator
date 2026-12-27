// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// maxReviewBody bounds the form of a review or of a save: the JSON of its body and of its offers, not
	// the files that its lines are of.
	maxReviewBody = 1 << 20
	// maxOffers bounds the servers that a review offers to change too.
	maxOffers = 200
	// saveShown is how long the state of a save that is done or cancelled stays on the page. A failed one
	// stays a day, and one that the servers do not have yet stays while they lack it.
	saveShown = 10 * time.Minute
	failShown = 24 * time.Hour
	// maxShown is how many commits a box lists before it counts the others.
	maxShown = 10
	// statusStopAsking is the answer that stops the asking of a page: the save has ended.
	statusStopAsking = 286
	// pathLimit bounds a request that waits for dzo serve, as a cancel does.
	pathLimit = 15 * time.Second
	// maxBodyLen bounds the hidden body of a review: the changes of the files, not the files.
	maxBodyLen = 256 << 10
	// maxMessageLen is how long the message of a save may be: a commit message, not a text.
	maxMessageLen = 2000
	// siteDefaultsFile is the file of the site defaults, whose edits belong to no server.
	siteDefaultsFile = "site.yaml"
)

// reviewView is the inside of the dialog of a review: what a save would do, and what came of a save that
// did not go through. Every text in it comes from the API, from git or from Steam, and is printed as text.
type reviewView struct {
	Backend, Instance string
	Title             string
	Body              string // the JSON of the body of the page, which a second round sends again
	From              string // the server of the page, for the page that a save loads again
	Offers            []offerRow
	Message           string
	Proposed          string
	Warnings, Effects []string
	Files             []fileRow
	Along             []alongRow

	// What stands in place of the Save button: the reason, and what the person can do about it. The
	// changes stay on the page in every case.
	Err       string
	Field     string // the setting that a fault of the form is at, "" when it is none
	Goto      *gotoRow
	Retry     bool
	Conflicts []conflictRow
	Saved     *saveRow
	Blocked   *whyBox
}

// offerRow is one server that the same change can be made on, with a box.
type offerRow struct {
	Index    int
	Instance string
	JSON     string // the offer as the API gave it, for the next round
	Ticked   bool
}

// fileRow is the changed lines of one file of the site.
type fileRow struct {
	Path  string
	Title string // what the page calls the file
	Lines []lineRow
}

// lineRow is one line of a review: a sign that is text, and the line.
type lineRow struct {
	Sign string
	Text string
	Add  bool
}

// alongRow is a commit of somebody else that comes to the servers with this save.
type alongRow struct {
	Author, Subject, When string
	Files                 []string
}

// gotoRow is the mod whose row the problem is at: its key, and the name that the page shows of it.
type gotoRow struct {
	Key, Name string
}

// conflictRow is one change that somebody else made in the meantime, with the lines of both sides.
type conflictRow struct {
	By     string // who changed it, when, and what the commit says
	Theirs []lineRow
	Yours  []lineRow
}

// saveRow is a save that is in the way of another one.
type saveRow struct {
	Name, Since string
}

// reviewForm is what a review or a save carries: the body of the page, the offers with the ones that are
// ticked, and the message.
type reviewForm struct {
	Body    api.SaveBody
	HasBody bool // the form carried the body of a review, which a save needs
	// SiteDefaults says that the form named the page of the site defaults: a page named and
	// left empty. A form that names no page is a dialog.
	SiteDefaults bool
	Offers       []api.AlsoIn
	Ticked       []int
	Message      string
	Proposed     string
	From         string // the server of the page, for the page that it loads again after a save
}

// readReview reads the form of a review: the rows of a settings page, or the hidden body of a review that is
// sent again. Nothing of it is trusted, also nothing that was hidden: every field is bounded, and the API
// checks every edit again.
func readReview(r *http.Request, view api.ConfigView, instance string) (reviewForm, error) {
	f, err := readRounds(r)
	if err != nil || f.HasBody {
		return f, err
	}
	body, err := editsOf(r.PostForm, view, instance)
	f.Body, f.From = body, instance
	return f, err
}

// readSave reads the form of a save: the body that a review answered with. A save reads no rows of a page:
// without that body it has nothing to save, and it says so.
func readSave(r *http.Request) (reviewForm, error) {
	f, err := readRounds(r)
	switch {
	case err != nil:
		return f, err
	case !f.HasBody:
		return f, formError("A save needs the changes of a review.")
	}
	return f, nil
}

// readRounds reads the fields that a review and a save share: the hidden body, the offers with the servers
// that are ticked, and the message.
func readRounds(r *http.Request) (reviewForm, error) {
	var f reviewForm
	// The page comes first: every answer says where the person goes back to, also one that is a refusal.
	f.From = r.PostFormValue("from")
	f.SiteDefaults = r.PostForm.Has("from") && strings.TrimSpace(f.From) == ""
	raw := r.PostFormValue("body")
	if raw == "" {
		return f, nil
	}
	f.HasBody = true
	if len(raw) > maxBodyLen {
		return f, formError("The changes of this review are too large.")
	}
	if err := strictJSON(raw, &f.Body); err != nil {
		return f, formError("The changes of this review cannot be read.")
	}
	offers := r.PostForm["offer"]
	if len(offers) > maxOffers || len(r.PostForm["also"]) > maxOffers {
		return f, formError(fmt.Sprintf("A review takes at most %d servers.", maxOffers))
	}
	for _, o := range offers {
		var also api.AlsoIn
		if len(o) > maxBodyLen || strictJSON(o, &also) != nil {
			return f, formError("A server of this review cannot be read.")
		}
		f.Offers = append(f.Offers, also)
	}
	for _, a := range r.PostForm["also"] {
		i, err := strconv.Atoi(a)
		if err != nil || i < 0 || i >= len(f.Offers) {
			return f, formError("A ticked server is no offer of this review.")
		}
		f.Ticked = append(f.Ticked, i)
	}
	// A form sends CRLF, and a proposal of the API has LF: the line endings are no message of the person.
	f.Message = strings.ReplaceAll(r.PostFormValue("message"), "\r\n", "\n")
	f.Proposed = strings.ReplaceAll(r.PostFormValue("proposed"), "\r\n", "\n")
	if len(f.Message) > maxMessageLen || len(f.Proposed) > maxMessageLen {
		return f, formError(fmt.Sprintf("The message of a save is at most %d bytes.", maxMessageLen))
	}
	return f, nil
}

// strictJSON reads JSON that holds no field that the reader does not know.
func strictJSON(raw string, v any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the JSON holds more than one value")
	}
	return nil
}

// saved is the body that the form asks a review or a save for: the edits of the servers that are ticked
// come after the others, and the message is the one that the person wrote.
func (f reviewForm) saved() api.SaveBody {
	body := f.Body
	body.Edits = append([]configedit.Edit(nil), f.Body.Edits...)
	for _, i := range f.Ticked {
		body.Edits = append(body.Edits, f.Offers[i].Edit)
	}
	if f.wroteMessage() {
		body.Message = f.Message
	}
	return body
}

// wroteMessage reports whether the person changed the message that the API proposed.
func (f reviewForm) wroteMessage() bool { return f.Message != "" && f.Message != f.Proposed }

// offersOf is the offers of a form as the dialog shows them.
func (f reviewForm) offersOf(also []api.AlsoIn) []offerRow {
	offers := f.Offers
	if len(offers) == 0 {
		offers = also // the first answer: the offers are the ones of the API
	}
	out := make([]offerRow, len(offers))
	for i, o := range offers {
		out[i] = offerRow{Index: i, Instance: o.Instance, JSON: jsonOf(o)}
		for _, t := range f.Ticked {
			if t == i {
				out[i].Ticked = true
			}
		}
	}
	return out
}

// jsonOf is a value as a hidden field of the page carries it.
func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "" // a value of the page, never one that the page made from outside
	}
	return string(b)
}

// linesOf is the changed lines of a file as the review shows them.
func linesOf(ls []configedit.DiffLine) []lineRow {
	out := make([]lineRow, len(ls))
	for i, l := range ls {
		add := l.Op == "+"
		sign := "-"
		if add {
			sign = "+"
		}
		out[i] = lineRow{Sign: sign, Text: l.Text, Add: add}
	}
	return out
}

// changedText is how a review counts its changes in its title.
func changedText(n int) string {
	switch n {
	case 0:
		return "Review the change"
	case 1:
		return "Review 1 change"
	}
	return fmt.Sprintf("Review %d changes", n)
}

// reviewOf is the dialog for a body that the API answered with a preview.
func reviewOf(backend, instance, body string, f reviewForm, p api.Preview, now time.Time) reviewView {
	v := reviewView{Backend: backend, Instance: instance, Body: body, From: cmp.Or(plainName(f.From), instance),
		Title: changedText(len(f.Body.Edits) + len(f.Ticked)), Message: p.Message, Proposed: p.Message}
	if f.wroteMessage() {
		v.Message, v.Proposed = f.Message, f.Proposed
	}
	v.Offers = f.offersOf(p.AlsoIn)
	for _, w := range p.Warnings {
		v.Warnings = append(v.Warnings, scopedText(w))
	}
	for _, e := range p.Effects {
		v.Effects = append(v.Effects, scopedText(e))
	}
	for _, f := range p.Files {
		v.Files = append(v.Files, fileRow{Path: f.Path, Title: fileTitle(f), Lines: linesOf(f.Lines)})
	}
	for _, c := range p.Along {
		v.Along = append(v.Along, alongOf(c, now))
	}
	return v
}

// alongOf is a commit of somebody else as the dialog shows it.
func alongOf(c site.Commit, now time.Time) alongRow {
	return alongRow{Author: cmp.Or(person(c.Author), "Somebody"), Subject: c.Subject, When: dayClock(c.Time, now), Files: c.Files}
}

// scopedText is a text of the API about one server, or about the whole site. A text about no server in
// particular names none: it is about everything that the save touches.
func scopedText(s api.Scoped) string {
	if s.Instance == "" {
		return s.Text
	}
	return s.Instance + ": " + s.Text
}

// fileTitle is what the review calls a file of the site.
func fileTitle(f api.FileDiff) string {
	if f.Path == siteDefaultsFile {
		return "site defaults (site.yaml)"
	}
	return f.Path
}

// dayClock is a time of a commit: the day and the time, with the year when it is not this one.
func dayClock(at, now time.Time) string {
	local := at.In(now.Location())
	day := local.Format("2 January")
	if local.Year() != now.Year() {
		day = local.Format("2 January 2006")
	}
	return day + ", " + local.Format("15:04")
}

// changedBy is who changed the same lines in the meantime, when, and what the commit says.
func changedBy(c site.Commit, now time.Time, what string) string {
	text := cmp.Or(person(c.Author), "Somebody") + " changed this " + what
	if !c.Time.IsZero() {
		text += " on " + dayClock(c.Time, now)
	}
	if c.Subject != "" {
		text += ": " + c.Subject
	}
	return text
}

// ---- the dialog ----

// reviewPost is POST /b/{backend}/i/{instance}/settings/review: the dialog with what a save would do. It
// answers the inside of the dialog of the page, which settings.js opens.
func (s *Server) reviewPost(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client) {
	inst := r.PathValue("instance")
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot change the configuration", http.StatusForbidden)
		return
	}
	view, err := configOf(r, c, inst)
	if err != nil {
		s.reviewStop(w, b.Name, inst, reviewView{}, unread("the settings", err))
		return
	}
	f, err := readReview(r, view, inst)
	if err != nil {
		s.reviewStop(w, b.Name, inst, reviewView{Body: jsonOf(f.Body), From: inst, Field: fieldOfFault(err)}, err.Error())
		return
	}
	body := f.saved()
	if !f.HasBody && len(body.Edits) == 0 {
		// A page whose form says what the repository says: a save would write nothing, and
		// there is nothing to ask the API about.
		s.render(w, "review", reviewNothingToSave(b.Name, inst, f))
		return
	}
	p, err := c.Preview(r.Context(), body)
	if err != nil {
		s.reviewRefused(w, r, c, b, inst, view, f, err)
		return
	}
	s.render(w, "review", reviewOf(b.Name, inst, jsonOf(f.Body), f, p, s.now()))
}

// reviewNothingToSave is the dialog of a form that would change nothing.
func reviewNothingToSave(backend, instance string, f reviewForm) reviewView {
	return reviewView{Backend: backend, Instance: instance, Title: "There is nothing to save",
		Err:  "There is nothing to save: the page says the same as the repository.",
		Body: jsonOf(f.Body), From: cmp.Or(plainName(f.From), instance)}
}

// configOf is the page that a review is about: those of the site defaults without a server,
// and the settings of a server with one.
func configOf(r *http.Request, c *apiclient.Client, instance string) (api.ConfigView, error) {
	if instance == "" {
		return c.DefaultsConfig(r.Context())
	}
	return c.InstanceConfig(r.Context(), instance)
}

// configSave is POST /b/{backend}/config/save: it starts the save of a reviewed body. The page loads
// itself again after it, which says what came of it.
func (s *Server) configSave(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client) {
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot change the configuration", http.StatusForbidden)
		return
	}
	f, err := readSave(r)
	if err != nil {
		s.reviewStop(w, b.Name, f.From, reviewView{Body: jsonOf(f.Body), From: f.From}, err.Error())
		return
	}
	body := f.saved()
	if f.Message != "" {
		body.Message = f.Message
	}
	id, err := c.Save(r.Context(), body)
	if err != nil {
		s.reviewRefused(w, r, c, b, instanceOfEdits(body.Edits), api.ConfigView{}, f, err)
		return
	}
	s.saved(w, backTo(b.Name, f, body.Edits), id)
}

// saved answers a save that began: the page that the form came from loads itself again, and says how far
// the save is. The id goes with it, because the record of a save appears a moment after the request, and a
// page that does not know its id could not tell whether that save is the one it waits for.
func (s *Server) saved(w http.ResponseWriter, page, id string) {
	w.Header().Set("HX-Redirect", page+"?saved="+url.QueryEscape(id))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// backTo is the page that a save was begun from: the settings of the server of the page, else those of the
// server of its first edit, else the dashboard. It is built here, never taken as a path from the form.
func backTo(backend string, f reviewForm, edits []configedit.Edit) string {
	if name := plainName(f.From); name != "" {
		return "/b/" + backend + "/i/" + name + "/settings"
	}
	if f.SiteDefaults {
		return "/b/" + backend + "/settings" // the site defaults have a page of their own
	}
	if name := instanceOfEdits(edits); name != "" {
		return "/b/" + backend + "/i/" + name + "/settings"
	}
	if len(edits) > 0 {
		return "/b/" + backend + "/settings"
	}
	return "/b/" + backend + "/"
}

// fieldOfFault is the setting that a fault of the form is at, "" when it is at no setting.
func fieldOfFault(err error) string {
	var fault *formFieldError
	if errors.As(err, &fault) {
		return fault.Path
	}
	return ""
}

// isSettingPath says whether a path of an error is a setting of the page.
func isSettingPath(path string) bool {
	for _, f := range configedit.Fields() {
		if f.Path == path {
			return true
		}
	}
	return false
}

// settingLabel is what the page calls a setting, for the way from the dialog to its field.
func settingLabel(path string) string {
	if text, ok := settingTexts[path]; ok {
		return text.Label
	}
	return path
}

// plainName is a server name as a form may carry it: no path of its own.
func plainName(s string) string {
	if s == "" || len(s) > 64 || s == "." || s == ".." {
		return ""
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok {
			return ""
		}
	}
	return s
}

// instanceOfEdits is the server of the first edit, "" without one.
func instanceOfEdits(edits []configedit.Edit) string {
	for _, e := range edits {
		if e.Instance != "" {
			return e.Instance
		}
	}
	return ""
}

// reviewStop is the dialog for a request that cannot be answered with a preview, with no Save button: the
// changes on the page stay what they are.
func (s *Server) reviewStop(w http.ResponseWriter, backend, instance string, v reviewView, text string) {
	v.Backend, v.Instance, v.Title, v.Err = backend, instance, "The change cannot be saved", text
	s.render(w, "review", v)
}

// reviewRefused is the dialog for a body that the API refused. It says why, and what the person can do
// about it without losing the changes: the row of the mod, the current state of the list, or another try.
func (s *Server) reviewRefused(w http.ResponseWriter, r *http.Request, c *apiclient.Client, b *Backend, instance string, view api.ConfigView, f reviewForm, err error) {
	v := reviewView{Backend: b.Name, Instance: instance, Title: "The change cannot be saved",
		Body: jsonOf(f.Body), From: cmp.Or(plainName(f.From), instance), Message: f.Message, Proposed: f.Proposed}
	v.Offers = f.offersOf(nil)
	now := s.now()
	var (
		answer *apiclient.Error
		edit   *api.EditError
	)
	switch {
	case notOffered(err):
		v.Err = "This dzo serve does not offer the settings."
	case errors.As(err, &edit):
		v.Err = edit.Text
		switch {
		case len(edit.Conflicts) > 0:
			for _, c := range edit.Conflicts {
				v.Conflicts = append(v.Conflicts, conflictRow{By: changedBy(c.By, now, fileWord(c.Edit)),
					Theirs: linesOf(c.Theirs), Yours: linesOf(c.Yours)})
			}
		case edit.Save != nil:
			rec := edit.Save
			me(infoOf(r), &rec.Actor)
			v.Saved = &saveRow{Name: cmp.Or(person(rec.Actor), "Somebody"), Since: clock(rec.Began.In(now.Location()), now)}
		case edit.Blocked != "":
			v.Blocked = &whyBox{Title: blockedTitle(edit.Blocked), Text: reasons(edit.Why)}
		case edit.Index != nil && edit.Field != "" && isSettingPath(edit.Field):
			v.Field = edit.Field
		case edit.Index != nil && edit.Field != "":
			v.Goto = s.gotoOf(r, c, f.saved().Edits, *edit.Index, view)
		}
		v.Retry = edit.Status == http.StatusServiceUnavailable
	case errors.As(err, &answer):
		v.Err, v.Retry = cause(err), answer.Status >= http.StatusServiceUnavailable
	default:
		v.Err = cause(err)
	}
	s.render(w, "review", v)
}

// gotoOf is the row of the mod whose edit the API refused: the name that the page shows of it.
func (s *Server) gotoOf(r *http.Request, c *apiclient.Client, edits []configedit.Edit, index int, view api.ConfigView) *gotoRow {
	if index < 0 || index >= len(edits) || edits[index].Mod == "" {
		return nil
	}
	key := edits[index].Mod
	if len(view.Mods) == 0 { // a save: the names of that list are one call away
		if v, err := c.InstanceConfig(r.Context(), edits[index].Instance); err == nil {
			view = v
		}
	}
	return &gotoRow{Key: key, Name: nameOfMod(view, key)}
}

// nameOfMod is the name that the page shows of a mod, and its key without one.
func nameOfMod(view api.ConfigView, key string) string {
	for _, m := range view.Mods {
		if m.Mod == key && m.Name != "" {
			return m.Name
		}
	}
	return key
}

// pageBase is the route of the settings of a server, and of the site defaults for "".
func pageBase(backend, instance string) string {
	if instance == "" {
		return "/b/" + backend
	}
	return "/b/" + backend + "/i/" + instance
}

// ReviewURL is the route that the form of the dialog posts to for the page that it is about.
func (v reviewView) ReviewURL() string { return pageBase(v.Backend, v.Instance) + "/settings/review" }

// SaveURL is the route that starts the save.
func (v reviewView) SaveURL() string { return "/b/" + v.Backend + "/config/save" }

// SettingsURL is the page that the dialog belongs to: the one that shows the list as it is now.
func (v reviewView) SettingsURL() string { return pageBase(v.Backend, v.Instance) + "/settings" }

// FieldLabel is what the page calls the setting that a fault of the form is at.
func (v reviewView) FieldLabel() string { return settingLabel(v.Field) }

// CanSave reports whether the dialog offers the Save button: it does not while the API refuses the change.
func (v reviewView) CanSave() bool {
	return v.Err == "" && v.Blocked == nil && v.Saved == nil && len(v.Conflicts) == 0
}

// onReview is a route of the review: the CSRF check and the bounded form come first, then the request.
func (s *Server) onReview(do func(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.csrfOK(r) {
			http.Error(w, "bad CSRF token", http.StatusForbidden)
			return
		}
		b := s.backend(r.PathValue("backend"))
		if b == nil {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxReviewBody)
		if err := r.ParseForm(); err != nil {
			s.reviewStop(w, b.Name, r.PathValue("instance"), reviewView{}, "The form cannot be read.")
			return
		}
		do(w, r, b, s.client(b, r))
	}
}

// reviewRoutes registers the routes of the review and of the save.
func (s *Server) reviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+instRoute+"/settings/review", s.onReview(s.reviewPost))
	mux.HandleFunc("POST /b/{backend}/settings/review", s.onReview(s.reviewPost))
	mux.HandleFunc("POST /b/{backend}/config/save", s.onReview(s.configSave))
	mux.HandleFunc("POST /b/{backend}/config/save/cancel", s.onReview(s.cancelSavePost))
	mux.HandleFunc("GET /b/{backend}/config/save", s.saveStatePart)
}

// ---- the state of a save ----

// saveState is what the settings page says about a save: how far it is, who began it, what came of it.
type saveState struct {
	Backend, Instance string
	ID                string
	Bad               bool   // it failed
	Cancelled         bool   // somebody stopped it, for the icon of the box
	Text              string // the phase in words, or what came of it
	Who               string // "Bernd, since 18:02"
	Try               string // "somebody else pushed in the meantime, second try"
	Err               string // why it failed
	Warnings          []string
	Along             []alongRow
	Cancel            bool
	Poll              bool // the page asks for it again
	Note              bool // the page says that it loads itself again for the rest
}

// behindBox is the box about changes that are in git and not on the servers yet.
type behindBox struct {
	Backend, Instance, Text string
	Rows                    []behindRow
	More                    int
	Fetch                   string // the JSON of a save without edits
}

// behindRow is one commit that the servers do not have yet.
type behindRow struct {
	Author, Subject, When string
}

// afterSave is what the page offers after a save that ended: the restart that the new list needs, the way
// back to the changes of a save that did not go through, and the other servers of the save.
type afterSave struct {
	Text     string // "The new list counts from the next start, at 18:00."
	Controls *controls
	Again    string
	Others   []otherServer
}

// otherServer is a server of the same save that is not the one of the page.
type otherServer struct {
	Name, URL string
}

// cancelable reports whether a save can still be cancelled: until it pushes, and no further.
func cancelable(rec api.SaveState) bool {
	if !rec.Running || rec.Final() {
		return false
	}
	switch rec.Phase {
	case savejob.PhaseFetching, savejob.PhaseDownloading, savejob.PhaseChecking:
		return true
	}
	return false
}

// phaseText is how far a save is, in words.
func phaseText(rec savejob.Record) string {
	switch rec.Phase {
	case savejob.PhaseFetching:
		return "Fetching the repository"
	case savejob.PhaseDownloading:
		if text := downloadText(rec.Download); text != "" {
			return text
		}
		return "Downloading the mods"
	case savejob.PhaseChecking:
		return "Checking the configuration of all servers"
	case savejob.PhasePushing:
		return "Saving to the repository"
	case savejob.PhaseApplying:
		return "Bringing it to the servers"
	}
	return "The save is running"
}

// downloadText is the progress of one download of Steam in words.
func downloadText(d *savejob.Download) string {
	if d == nil {
		return ""
	}
	at, total := d.Done+1, d.Total
	if at > total {
		at = total
	}
	text := fmt.Sprintf("%d of %d", at, total)
	if total == 0 {
		text = ""
	}
	if name := cmp.Or(d.Title, d.Mod); name != "" {
		if text != "" {
			text += ": " + name
		} else {
			text = name
		}
	}
	switch {
	case d.Waiting && text != "":
		return "Waiting for another Steam download, then " + text
	case d.Waiting:
		return "Waiting for another Steam download"
	case text == "":
		return ""
	}
	return "Downloading " + text
}

// shortCommit is a commit as the page names it.
func shortCommit(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	return id
}

// ordinal is how many tries a save had, in words.
func ordinal(n int) string {
	switch n {
	case 2:
		return "second"
	case 3:
		return "third"
	}
	return fmt.Sprintf("%d.", n)
}

// whoText is who began a save, and since when.
func whoText(r *http.Request, rec savejob.Record, now time.Time) string {
	actor := rec.Actor
	me(infoOf(r), &actor)
	name := cmp.Or(person(actor), "Somebody")
	if rec.Began.IsZero() {
		return name
	}
	return name + ", since " + clock(rec.Began.In(now.Location()), now)
}

// alongRows are the commits that came with a save, as the page shows them.
func alongRows(cs []site.Commit, now time.Time) []alongRow {
	out := make([]alongRow, len(cs))
	for i, c := range cs {
		out[i] = alongOf(c, now)
	}
	return out
}

// stateOf is what the page says about a save, and nil when it says nothing about it.
func (s *Server) stateOf(r *http.Request, b *Backend, inst string, rec api.SaveState, lacking bool) *saveState {
	now := s.now()
	if rec.ID == "" {
		return nil // there is no save to say anything about
	}
	st := &saveState{Backend: b.Name, Instance: inst, ID: rec.ID, Warnings: rec.Warnings, Along: alongRows(rec.Along, now)}
	if rec.Round > 1 {
		st.Try = "somebody else pushed in the meantime, " + ordinal(rec.Round) + " try"
	}
	if !rec.Final() {
		st.Text, st.Poll, st.Cancel = phaseText(rec.Record), true, cancelable(rec)
		st.Who = whoText(r, rec.Record, now)
		if !rec.Running {
			// Nobody can tell whether it runs: it must not be declared over.
			st.Text, st.Who, st.Cancel = "The service of this save ended without a result. dzo is looking at what came of it.", "", false
		}
		return st
	}
	switch {
	case rec.Phase == savejob.PhaseDone:
		if now.Sub(rec.Ended) > saveShown {
			return nil
		}
		// A save of no changes commits nothing: it brings the commit of the branch to the servers.
		st.Text = "The servers have the newest commit of the repository"
		if rec.Commit != "" {
			st.Text = "Saved as " + shortCommit(rec.Commit) + ", and the servers have it"
		}
	case rec.Phase == savejob.PhaseCancelled:
		if now.Sub(rec.Ended) > saveShown {
			return nil
		}
		st.Text = "The save was cancelled. Nothing was changed."
		st.Cancelled = true
	case rec.Pushed:
		st.Bad = true
		st.Text = "Saved as " + shortCommit(rec.Commit) + " in the repository, but the servers do not have it yet"
		if !lacking {
			// The checkout took it, then or later: what failed was the step after that.
			if now.Sub(rec.Ended) > failShown {
				return nil
			}
			st.Text = "Saved as " + shortCommit(rec.Commit) + ", but it could not be applied on the servers"
		}
	default:
		if now.Sub(rec.Ended) > failShown {
			return nil
		}
		st.Bad = true
		st.Text = "The save failed. Nothing was changed."
	}
	st.Err = rec.Error
	return st
}

// afterOf is what the page offers after a save that ended: the restart that a new list needs, the way back
// to the changes that did not go through, and the other servers of the save.
func (s *Server) afterOf(r *http.Request, b *Backend, inst string, st admin.Status, rec api.SaveState, view api.ConfigView, canEdit bool) *afterSave {
	after := &afterSave{}
	if rec.Phase == savejob.PhaseDone && modsBehind(view) && changesList(rec.Edits) {
		after.Text = "The new list counts from the next start"
		// A restart that counts down takes the list before the timer does, and a stop names no start.
		if st.Restart != nil {
			if at := st.Restart.NextStart(); !at.IsZero() {
				after.Text += ", at " + clock(at, s.now())
			}
		}
		after.Text += "."
		if st.Restart != nil && canOn(r, inst).Control {
			after.Controls = controlsOf(b.Name, inst, *st.Restart)
		}
	}
	// The changes of a save come back on a page that can change the list, and on no other.
	if canEdit && rec.Final() && !rec.Pushed && (rec.Phase == savejob.PhaseFailed || rec.Phase == savejob.PhaseCancelled) {
		// The page of the first edit, also when that edit is about the site defaults.
		first := inst
		if len(rec.Edits) > 0 {
			first = rec.Edits[0].Instance
		}
		after.Again = pageBase(b.Name, first) + "/settings?again=" + url.QueryEscape(rec.ID)
	}
	after.Others = otherPages(b.Name, rec.Edits, inst)
	return after
}

// otherInstances are the servers of a save that are not this one, in their order of appearance.
func otherInstances(edits []configedit.Edit, instance string) []string {
	var out []string
	for _, e := range edits {
		if e.Instance == instance || e.Instance == "" || slices.Contains(out, e.Instance) {
			continue
		}
		out = append(out, e.Instance)
	}
	return out
}

// siteDefaultsName is how the page calls the site defaults among the pages of a save.
const siteDefaultsName = "Site defaults"

// otherPages are the pages of a save that this one is not: a server, or the site defaults.
func otherPages(backend string, edits []configedit.Edit, instance string) []otherServer {
	var out []otherServer
	for _, e := range edits {
		if e.Instance == instance {
			continue
		}
		name := cmp.Or(e.Instance, siteDefaultsName)
		if slices.ContainsFunc(out, func(o otherServer) bool { return o.Name == name }) {
			continue
		}
		out = append(out, otherServer{Name: name, URL: pageBase(backend, e.Instance) + "/settings"})
	}
	return out
}

// changesList reports whether a save changes a mod list: a change of the times counts as the
// file says, not from the next start.
func changesList(edits []configedit.Edit) bool {
	for _, e := range edits {
		if !isSettingEdit(e) {
			return true
		}
	}
	return false
}

// modsBehind reports whether the list of a page has mods that the running server does not have yet.
func modsBehind(view api.ConfigView) bool {
	for _, m := range view.Mods {
		if m.Running != "" {
			return true
		}
	}
	return false
}

// behindRows reports whether the servers lack changes that are in git.
func behindRows(view api.ConfigView) bool { return len(view.Behind) > 0 }

// behindOf is the box about changes that are in git and not on the servers yet.
func behindOf(backend, instance string, view api.ConfigView, now time.Time) *behindBox {
	if !behindRows(view) {
		return nil
	}
	n := len(view.Behind)
	text := fmt.Sprintf("%d changes in the repository are not on the servers yet", n)
	if n == 1 {
		text = "1 change in the repository is not on the servers yet"
	}
	box := &behindBox{Backend: backend, Instance: instance, Text: text, Fetch: jsonOf(api.SaveBody{Base: view.Commit})}
	shown := min(n, maxShown)
	for _, c := range view.Behind[:shown] {
		box.Rows = append(box.Rows, behindRow{Author: cmp.Or(person(c.Author), "Somebody"), Subject: c.Subject,
			When: dayClock(c.Time, now)})
	}
	if n > shown {
		box.More = n - shown
	}
	return box
}

// saveStatePart is GET /b/{backend}/config/save: the state of the save, as the settings page asks for it
// while a save runs. A save that ended answers 286, which stops the asking of the page.
func (s *Server) saveStatePart(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot see the save", http.StatusForbidden)
		return
	}
	rec, err := s.client(b, r).SaveState(r.Context())
	switch {
	case notOffered(err):
		http.NotFound(w, r)
		return
	case err != nil:
		s.saveStateCode(w, http.StatusOK, saveState{Backend: b.Name, Bad: true, Text: unread("the save", err)})
		return
	}
	// The page asked because it waits for a save: a save that the servers do not have yet is one of the
	// answers of that wait.
	st := s.stateOf(r, b, "", rec, true)
	if st == nil {
		st = &saveState{Backend: b.Name, Text: "There is no save.", Note: true}
	}
	if !st.Poll {
		st.Note = true
		s.saveStateCode(w, statusStopAsking, *st)
		return
	}
	s.saveStateCode(w, http.StatusOK, *st)
}

// saveStateCode renders the inside of the box of the state with a status.
func (s *Server) saveStateCode(w http.ResponseWriter, code int, st saveState) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if code != http.StatusOK {
		w.WriteHeader(code)
	}
	if err := s.tmpl.ExecuteTemplate(w, "savestatebody", st); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

// cancelSavePost is POST /b/{backend}/config/save/cancel: it asks the save of the id to end, and answers
// how far it is now.
func (s *Server) cancelSavePost(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client) {
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot cancel a save", http.StatusForbidden)
		return
	}
	// The answer of a cancel can take ten seconds to come: the state of the save says what it is, also when
	// the request is gone by then.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), pathLimit)
	defer cancel()
	_, cerr := c.CancelSave(ctx, r.PostFormValue("id"))
	rec, err := c.SaveState(r.Context())
	if err != nil {
		s.saveStateCode(w, http.StatusOK, saveState{Backend: b.Name, Bad: true, Text: unread("the save", err)})
		return
	}
	if rec.ID == "" {
		s.saveStateCode(w, http.StatusOK, saveState{Backend: b.Name, Text: "There is no save."})
		return
	}
	st := s.stateOf(r, b, "", rec, true)
	if st == nil {
		s.saveStateCode(w, http.StatusOK, saveState{Backend: b.Name, Text: "The save has ended."})
		return
	}
	if cerr != nil && st.Poll {
		st.Err = cmp.Or(cause(cerr), "the cancel did not arrive")
	}
	s.saveStateCode(w, http.StatusOK, *st)
}
