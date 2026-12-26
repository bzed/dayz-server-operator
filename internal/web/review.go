// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// maxReviewBody bounds the form of a review or of a save: the JSON of its body and of its offers, not
	// the files that its lines are of.
	maxReviewBody = 1 << 20
	// maxOffers bounds the servers that a review offers to change too.
	maxOffers = 200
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
	Goto      *gotoRow
	Retry     bool
	Back      bool // the dialog offers nothing but going back to the page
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
	Body     api.SaveBody
	Offers   []api.AlsoIn
	Ticked   []int
	Message  string
	Proposed string
	From     string // the server of the page, for the page that it loads again after a save
}

// readReview reads the form of a review or of a save: the rows of a settings page, or the hidden body of a
// review that is sent again. Nothing of it is trusted, also nothing that was hidden: every field is
// bounded, and the API checks every edit again.
func readReview(r *http.Request, view api.ConfigView, instance string) (reviewForm, error) {
	var f reviewForm
	if r.PostFormValue("body") == "" {
		body, err := editsOf(r.PostForm, view, instance)
		f.Body, f.From = body, instance
		return f, err
	}
	raw := r.PostFormValue("body")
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
	f.Message, f.Proposed = r.PostFormValue("message"), r.PostFormValue("proposed")
	f.From = r.PostFormValue("from")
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
	v := reviewView{Backend: backend, Instance: instance, Body: body,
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

// scopedText is a text of the API about one server, or about the whole site.
func scopedText(s api.Scoped) string {
	if s.Instance == "" {
		return "All servers: " + s.Text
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
func changedBy(c site.Commit, now time.Time) string {
	text := cmp.Or(person(c.Author), "Somebody") + " changed this list"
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
	view, err := c.InstanceConfig(r.Context(), inst)
	if err != nil {
		s.reviewStop(w, b.Name, inst, reviewView{}, unread("the settings", err))
		return
	}
	f, err := readReview(r, view, inst)
	if err != nil {
		s.reviewStop(w, b.Name, inst, reviewView{Body: jsonOf(f.Body), From: inst}, err.Error())
		return
	}
	body := f.saved()
	p, err := c.Preview(r.Context(), body)
	if err != nil {
		s.reviewRefused(w, r, c, b, inst, view, f, err)
		return
	}
	s.render(w, "review", reviewOf(b.Name, inst, jsonOf(f.Body), f, p, s.now()))
}

// configSave is POST /b/{backend}/config/save: it starts the save of a reviewed body. The page loads
// itself again after it, which says what came of it.
func (s *Server) configSave(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client) {
	if !holds(r, api.PermConfigEdit) {
		http.Error(w, "your role cannot change the configuration", http.StatusForbidden)
		return
	}
	f, err := readReview(r, api.ConfigView{}, "")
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
	_ = id
	s.saved(w, backTo(b.Name, f.From, body.Edits))
}

// saved answers a save that began: the page that the form came from loads itself again, and says how far
// the save is.
func (s *Server) saved(w http.ResponseWriter, page string) {
	w.Header().Set("HX-Redirect", page)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// backTo is the page that a save was begun from: the settings of the server of the page, else those of the
// server of its first edit, else the dashboard. It is built here, never taken as a path from the form.
func backTo(backend, from string, edits []configedit.Edit) string {
	if name := plainName(from); name != "" {
		return "/b/" + backend + "/i/" + name + "/settings"
	}
	if name := instanceOfEdits(edits); name != "" {
		return "/b/" + backend + "/i/" + name + "/settings"
	}
	return "/b/" + backend + "/"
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
	v.Backend, v.Instance, v.Title, v.Err, v.Back = backend, instance, "The change cannot be saved", text, true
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
		v.Err, v.Back = "This dzo serve does not offer the settings.", true
	case errors.As(err, &edit):
		v.Err = edit.Text
		switch {
		case len(edit.Conflicts) > 0:
			for _, c := range edit.Conflicts {
				v.Conflicts = append(v.Conflicts, conflictRow{By: changedBy(c.By, now), Theirs: linesOf(c.Theirs), Yours: linesOf(c.Yours)})
			}
		case edit.Save != nil:
			rec := edit.Save
			me(infoOf(r), &rec.Actor)
			v.Saved = &saveRow{Name: cmp.Or(person(rec.Actor), "Somebody"), Since: clock(rec.Began.In(now.Location()), now)}
		case edit.Blocked != "":
			v.Blocked = &whyBox{Title: blockedTitle(edit.Blocked), Text: reasons(edit.Why)}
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
	mux.HandleFunc("POST /b/{backend}/config/save", s.onReview(s.configSave))
}
