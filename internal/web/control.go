// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/savejob"
)

const (
	namesShown = 10 // how many players a confirmation names
	filesShown = 8  // how many changed files the notice lists at once
	// failureShown is how long a failed apply stays in the notice when nothing is left to apply.
	failureShown = time.Hour
)

// controls is what the person may do about the restarts of a server, by what it does now.
type controls struct {
	Backend, Instance    string
	Cancel               string // the job whose countdown can be cancelled
	CancelWhat           string // "restart"
	Restart, Stop, Start bool
	// Maintenance shows whether the server starts again after a reboot of the host, which is Reboot.
	Maintenance, Reboot bool
}

// Base is the path of the routes of the server.
func (c controls) Base() string { return "/b/" + c.Backend + "/i/" + c.Instance }

func controlsOf(backend, instance string, st jobs.State) *controls {
	c := &controls{Backend: backend, Instance: instance}
	switch j := st.Job; {
	case j != nil && !j.Final():
		if j.CountingDown() {
			c.Cancel, c.CancelWhat = j.ID, string(j.Kind)
		}
		c.Stop = j.CountingDown() || j.Kind != jobs.KindStop // it takes over
	case st.Maintenance != nil:
		c.Start, c.Maintenance, c.Reboot = true, true, st.Maintenance.StartAfterReboot
	case st.Server == "failed" || st.Server == "inactive":
		c.Start = true
	case st.Server == "deactivating":
	case st.Server == "activating" || st.Server == "queued":
		c.Stop = true
	default:
		c.Restart, c.Stop = true, true
	}
	return c
}

// lineFor is restartOf with what the person of a request can do.
func (s *Server) lineFor(r *http.Request, backend string, st admin.Status) restartView {
	v := restartOf(st, s.now())
	if st.Restart != nil && canOn(r, st.Instance).Control {
		v.Controls = controlsOf(backend, st.Instance, *st.Restart)
	}
	return v
}

// ---- the forms ----

// countdownForm is the form of a restart, of a stop and of a stop of all servers.
type countdownForm struct {
	Err      string // why there is no form
	Title    string
	Action   string // the path that it is sent to
	Part     string // the path of the button without a countdown, which names the players online
	Kind     string // "Restart", "Stop" or "Stop all": the names of the buttons
	Confirm  string // the question of the button without a countdown
	Note     string
	Unknown  bool // there are no numbers to begin with
	Timeline jobs.Timeline
	Stop     bool
	Dialog   bool
}

// maxCountdown is the longest countdown that jobs.Timeline.Validate takes, in minutes.
const maxCountdown = 1440

func (f *countdownForm) prefill(t jobs.Timeline, unknown bool, whose string) {
	f.Timeline, f.Unknown = t, unknown
	if f.Stop {
		f.Timeline.Text = "" // it speaks of a restart
	}
	if unknown {
		f.Note = "The countdown in the settings of " + whose + " is not known, because its configuration cannot be read. Fill in the numbers."
	}
}

// restartForm is the form of a restart or a stop, in the dialog of the page.
func (s *Server) restartForm(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	kind := jobs.Kind(r.URL.Query().Get("kind"))
	if kind != jobs.KindRestart && kind != jobs.KindStop {
		http.NotFound(w, r)
		return
	}
	verb, part := upperFirst(string(kind)), r.URL.Query().Get("part")
	f := countdownForm{Title: verb + " " + inst, Kind: verb, Stop: kind == jobs.KindStop, Dialog: true}
	st, err := c.Status(r.Context(), inst)
	switch {
	case err != nil:
		f.Err = unread("the server", err)
	case !canOn(r, inst).Control:
		http.Error(w, "your role cannot do this", http.StatusForbidden)
		return
	case st.Restart == nil:
		f.Err = "This dzo serve is too old for it."
	}
	if f.Err != "" && part != "" { // the open form keeps what it has
		http.Error(w, f.Err, http.StatusBadGateway)
		return
	}
	if f.Err != "" {
		s.render(w, "countdownform", f)
		return
	}
	f.Action = "/b/" + b.Name + "/i/" + inst + "/" + string(kind)
	f.Part = "/b/" + b.Name + "/i/" + inst + "/restart/form?kind=" + string(kind) + "&part=now"
	f.Confirm = fmt.Sprintf("%s %s now? %s", verb, inst, online(r, c, []admin.Status{st}))
	if part == "now" {
		s.render(w, "nowbutton", f)
		return
	}
	f.prefill(st.Restart.Announce, st.Restart.AnnounceUnknown, inst)
	if j := st.Restart.Job; f.Stop && j != nil && !j.Final() {
		what := string(j.Kind)
		if at := restartOf(st, s.now()).At; !at.IsZero() {
			what += " at " + clock(at, s.now())
		}
		f.Note = strings.TrimSpace("Its " + what + " is replaced. " + f.Note)
	}
	s.render(w, "countdownform", f)
}

// online says who is on the servers. It names at most namesShown of them.
func online(r *http.Request, c *apiclient.Client, servers []admin.Status) string {
	var names, unknown []string
	for _, st := range servers {
		players, err := []admin.Player(nil), error(nil)
		if st.Connected {
			players, err = c.Players(r.Context(), st.Instance)
		}
		if !st.Connected || err != nil {
			unknown = append(unknown, st.Instance)
			continue
		}
		for _, p := range players {
			names = append(names, jobs.OneLine(p.Name, 64))
		}
	}
	var out []string
	if n := len(names); n > 0 {
		text := fmt.Sprintf("%d players are online: ", n)
		if n == 1 {
			text = "1 player is online: "
		}
		text += strings.Join(names[:min(n, namesShown)], ", ")
		if n > namesShown {
			text += fmt.Sprintf(" and %d more", n-namesShown)
		}
		out = append(out, text+".")
	} else if len(unknown) < len(servers) {
		out = append(out, "Nobody is online.")
	}
	switch {
	case len(unknown) == 0:
	case len(servers) == 1:
		out = append(out, "It is not known who is online.")
	default:
		out = append(out, "It is not known who is online on "+strings.Join(unknown, ", ")+".")
	}
	return strings.Join(out, " ")
}

// formError is what is wrong with a form, for the person who filled it in.
type formError string

func (e formError) Error() string { return string(e) }

// countdownBody reads a countdownForm. The API checks the numbers, but it takes no countdown at all for one of zero
// minutes: that has a button of its own, which asks first.
func countdownBody(r *http.Request, stop bool) (api.CountdownBody, error) {
	text := r.PostFormValue("text")
	b := api.CountdownBody{Text: &text, Now: r.PostFormValue("now") != ""}
	if stop {
		again := r.PostFormValue("reboot") != ""
		b.StartAfterReboot = &again
	}
	if b.Now {
		return b, nil
	}
	fields := []struct {
		name, label string
		to          **int
	}{{"minutes", "Countdown", &b.Minutes}, {"lock", "Lock", &b.Lock}, {"kick", "Kick", &b.Kick}}
	for _, f := range fields {
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(f.name)))
		if err != nil {
			return b, formError("Countdown, Lock and Kick must be whole numbers of minutes.")
		}
		*f.to = &n
	}
	longer, most := "", 0 // the field before
	for _, f := range fields {
		n := **f.to
		if n < 0 || n > maxCountdown {
			return b, formError(fmt.Sprintf("%s must be from 0 to %d minutes, it is %d.", f.label, maxCountdown, n))
		}
		if longer != "" && n > most {
			return b, formError(fmt.Sprintf("%s cannot be more than %s (%d), it is %d.", f.label, longer, most, n))
		}
		longer, most = f.label, n
	}
	if *b.Minutes == 0 {
		verb := "Restart"
		if stop {
			verb = "Stop"
		}
		return b, formError("0 minutes is no countdown. For that, use " + verb + " now, which asks first.")
	}
	return b, nil
}

// how says when the server goes down.
func how(b api.CountdownBody) string {
	if b.Now {
		return "now"
	}
	return "in " + minutes(*b.Minutes)
}

// ---- the actions ----

// cause is what an error of a call says. A body that is not from the API, such as the page of a proxy, is not shown.
func cause(err error) string {
	var answer *apiclient.Error
	switch {
	case !errors.As(err, &answer):
		return err.Error()
	case answer.Foreign:
		return strings.TrimSpace(fmt.Sprintf("%d %s", answer.Status, http.StatusText(answer.Status)))
	}
	return strings.TrimSuffix(strings.TrimSpace(answer.Message), ".")
}

// unread says why something cannot be shown.
func unread(what string, err error) string {
	return "The state of " + what + " cannot be read: " + cause(err) + "."
}

// failed is the flash of an action that did not go as wanted: it was refused, or it is not known what came of it.
func failed(instance string, err error) flash {
	var (
		answer *apiclient.Error
		form   formError
	)
	switch {
	case errors.As(err, &form):
		return flash{Text: string(form)}
	case !errors.As(err, &answer) || answer.Foreign && (answer.Status < 400 || answer.Status >= 500):
		return flash{Open: true, Text: "There was no answer, so the outcome is open: look at the state before you try again. (" + cause(err) + ")"}
	case answer.Foreign:
		return flash{Text: "It was refused: " + cause(err) + "."}
	}
	text := cause(err)
	if instance == "" || !strings.HasPrefix(text, instance+" ") {
		text = upperFirst(text)
	}
	return flash{Text: text + "."}
}

// refused answers an action that failed. The flash goes where the form wants it, and the form stays. The page then looks
// at the servers again, see restart.js: once, or as after an action if there may have been one.
func (s *Server) refused(w http.ResponseWriter, instance string, err error) {
	f := failed(instance, err)
	w.Header().Set("HX-Trigger", "dzo:refused")
	if f.Open {
		w.Header().Set("HX-Trigger", "dzo:acted")
	}
	s.render(w, "flash", f)
}

// taken answers an action that dzo serve has taken, also when it goes on with it. The flash goes to that of the page, and
// the form closes.
func (s *Server) taken(w http.ResponseWriter, f flash) {
	w.Header().Set("HX-Retarget", "#flash")
	w.Header().Set("HX-Trigger", "dzo:acted, dzo:close")
	s.render(w, "flash", f)
}

// onBackend is an action on a backend: the CSRF check and the form come first.
func (s *Server) onBackend(do func(w http.ResponseWriter, r *http.Request, b *Backend, c *apiclient.Client)) http.HandlerFunc {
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
		if err := r.ParseForm(); err != nil {
			s.refused(w, "", formError("The form cannot be read."))
			return
		}
		do(w, r, b, s.client(b, r))
	}
}

// onServer is an action on a server that launches or ends a job. do returns what happens now.
func (s *Server) onServer(do func(r *http.Request, c *apiclient.Client, inst string) (api.JobResult, string, error)) http.HandlerFunc {
	return s.onBackend(func(w http.ResponseWriter, r *http.Request, _ *Backend, c *apiclient.Client) {
		inst := r.PathValue("instance")
		res, text, err := do(r, c, inst)
		switch {
		case err != nil:
			s.refused(w, inst, err)
		case res.Pending:
			s.taken(w, flash{Open: true, Text: "It takes long, and the outcome is open: dzo goes on with it. Look at the state of " + inst + " before you try again."})
		default:
			s.taken(w, flash{OK: true, Text: text})
		}
	})
}

func doRestart(r *http.Request, c *apiclient.Client, inst string) (res api.JobResult, text string, err error) {
	b, err := countdownBody(r, false)
	if err == nil {
		res, err = c.Restart(r.Context(), inst, b)
	}
	if err != nil {
		return res, "", err
	}
	return res, inst + " restarts " + how(b) + ".", nil
}

func doStop(r *http.Request, c *apiclient.Client, inst string) (res api.JobResult, text string, err error) {
	b, err := countdownBody(r, true)
	if err == nil {
		res, err = c.Stop(r.Context(), inst, b)
	}
	if err != nil {
		return res, "", err
	}
	return res, inst + " stops " + how(b) + ".", nil
}

func doStart(r *http.Request, c *apiclient.Client, inst string) (api.JobResult, string, error) {
	res, err := c.Start(r.Context(), inst)
	return res, inst + " starts.", err
}

// doCancel cancels the countdown that the page showed, and no later one.
func doCancel(r *http.Request, c *apiclient.Client, inst string) (api.JobResult, string, error) {
	res, err := c.CancelJob(r.Context(), inst, r.PostFormValue("id"))
	return res, "The countdown of " + inst + " is being cancelled.", err
}

func doMaintenance(r *http.Request, c *apiclient.Client, inst string) (api.JobResult, string, error) {
	again := r.PostFormValue("reboot") != ""
	_, err := c.SetStartAfterReboot(r.Context(), inst, again)
	var answer *apiclient.Error
	if errors.As(err, &answer) && !answer.Foreign && answer.Status == http.StatusGatewayTimeout {
		return api.JobResult{Pending: true}, "", nil // this route has no other word for it
	}
	if again {
		return api.JobResult{}, inst + " starts again after a host reboot.", err
	}
	return api.JobResult{}, inst + " stays down after a host reboot.", err
}

// ---- all servers ----

// stopRow is a server in the list of the page that stops all of them.
type stopRow struct {
	Instance string
	Line     restartView
	Now      string // "runs, 2 players", "" for a server that does not run
	Then     string // what the stop does to it
}

type stopAllView struct {
	Backend string
	Servers []stopRow
	Form    countdownForm
	Err     string
}

func stopRowOf(st admin.Status, now time.Time) stopRow {
	row := stopRow{Instance: st.Instance, Line: restartOf(st, now), Then: "it stops"}
	if st.Restart == nil {
		return row
	}
	if st.Restart.Server == "active" || st.Restart.Server == "reloading" {
		row.Now = "runs"
		switch {
		case st.Connected && st.Players == 1:
			row.Now += ", 1 player"
		case st.Connected:
			row.Now += fmt.Sprintf(", %d players", st.Players)
		}
	}
	switch j := st.Restart.Job; {
	case j != nil && !j.Final() && j.Kind == jobs.KindStop && !j.CountingDown():
		row.Then = "it is stopping already"
	case j != nil && !j.Final():
		row.Then = "its " + string(j.Kind) + " is replaced"
	case st.Restart.Maintenance != nil:
		row.Then = "it stays in maintenance"
	case st.Restart.Server == "failed" || st.Restart.Server == "inactive":
		row.Then = "it is down and gets the mark too: it stays off, in maintenance"
	}
	return row
}

// stopAllPage lists the servers and has one countdown for all of them.
func (s *Server) stopAllPage(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	if !holds(r, api.PermServerControlAll) {
		s.renderCode(w, http.StatusForbidden, "loginmessage", loginView{Title: "No access", Message: "Stopping all servers needs the admin role on every instance.", CSRF: csrfFor(sessionFrom(r.Context()).secret), LoggedIn: true, Version: s.opts.Version})
		return
	}
	c, part := s.client(b, r), r.URL.Query().Get("part")
	servers, err := c.Instances(r.Context())
	if err != nil && part != "" { // the page keeps what it shows
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	v := stopAllView{Backend: b.Name}
	if err != nil {
		v.Err = unread("the servers", err)
	}
	for _, st := range servers {
		callMe(infoOf(r), st.Restart)
		v.Servers = append(v.Servers, stopRowOf(st, s.now()))
	}
	if part == "servers" {
		s.render(w, "stopservers", v)
		return
	}
	base := "/b/" + b.Name + "/stop-all"
	v.Form = countdownForm{Kind: "Stop all", Stop: true, Action: base, Part: base + "?part=now"}
	v.Form.Confirm = fmt.Sprintf("Stop all %d servers now? %s", len(servers), online(r, c, servers))
	if part == "now" {
		s.render(w, "nowbutton", v.Form)
		return
	}
	cfg, err := c.ConfigState(r.Context())
	v.Form.prefill(cfg.Announce, err != nil, "the site")
	s.render(w, "stopall", s.page(r, "Stop all servers", b.Name, "", "dashboard", v))
}

// resultRow is what came of the stop for one server of several.
type resultRow struct {
	Instance, Text string
	Bad, Open      bool
}

// stopResults is what came of a stop of all servers. How is when they go down.
type stopResults struct {
	How       string
	Rows      []resultRow
	Bad, Open int // so many of them
}

// Title claims no more than what is known.
func (v stopResults) Title() string {
	n := len(v.Rows)
	switch {
	case v.Bad > 0 && v.Open > 0:
		return fmt.Sprintf("There was an error for %d of %d servers, and the outcome is open for %d", v.Bad, n, v.Open)
	case v.Bad > 0:
		return fmt.Sprintf("There was an error for %d of %d servers", v.Bad, n)
	case v.Open > 0:
		return fmt.Sprintf("The outcome is open for %d of %d servers", v.Open, n)
	}
	return "All servers stop " + v.How
}

// Others says what the servers do that are not in the title.
func (v stopResults) Others() string {
	switch n := len(v.Rows) - v.Bad - v.Open; {
	case n == 0 || n == len(v.Rows):
		return ""
	case n == 1:
		return "The other one stops " + v.How + "."
	}
	return "The others stop " + v.How + "."
}

func resultsOf(res []api.JobResult, how string) stopResults {
	v := stopResults{How: how, Rows: make([]resultRow, len(res))}
	for i, x := range res {
		row := resultRow{Instance: x.Instance, Text: "the stop is sent"}
		switch {
		case x.Error != "":
			row.Text, row.Bad = x.Error, true
			v.Bad++
		case x.Pending:
			row.Text, row.Open = "the outcome is open", true
			v.Open++
		}
		v.Rows[i] = row
	}
	return v
}

func (s *Server) stopAll(w http.ResponseWriter, r *http.Request, _ *Backend, c *apiclient.Client) {
	body, err := countdownBody(r, true)
	var res []api.JobResult
	if err == nil {
		res, err = c.StopAll(r.Context(), body)
	}
	if err != nil {
		s.refused(w, "", err)
		return
	}
	w.Header().Set("HX-Retarget", "#stopall")
	w.Header().Set("HX-Trigger", "dzo:acted")
	s.render(w, "stopresults", resultsOf(res, how(body)))
}

func (s *Server) startAll(w http.ResponseWriter, r *http.Request, _ *Backend, c *apiclient.Client) {
	res, err := c.StartAll(r.Context())
	if err != nil {
		s.refused(w, "", err)
		return
	}
	if len(res) == 0 {
		s.taken(w, flash{OK: true, Text: "Every server runs already."})
		return
	}
	starts, open, bad := 0, []string(nil), []string(nil)
	for _, x := range res {
		switch {
		case x.Error != "":
			bad = append(bad, x.Instance+": "+strings.TrimSuffix(x.Error, ".")+".")
		case x.Pending:
			open = append(open, x.Instance)
		default:
			starts++
		}
	}
	var parts []string
	switch {
	case starts == 1:
		parts = append(parts, "1 server starts.")
	case starts > 1:
		parts = append(parts, fmt.Sprintf("%d servers start, one after another.", starts))
	}
	if len(open) > 0 {
		parts = append(parts, "The outcome is open for "+strings.Join(open, ", ")+": dzo goes on with it.")
	}
	s.taken(w, flash{OK: len(open)+len(bad) == 0, Open: len(bad) == 0, Text: strings.Join(append(parts, bad...), " ")})
}

// ---- the configuration ----

// configView is the notice about a changed configuration.
type configView struct {
	Backend     string
	Files, Rest []string // Rest are those that are not listed at once
	More        bool     // there are others that the person may not see
	Error       string
	Applying    bool
	Failed      *api.ApplyResult // the last apply, if it failed
	When        string           // of that
	CanApply    bool
	// Save is the save of the settings, while it runs or while the servers lack it.
	Save     string
	SaveHref string
}

// Show reports whether there is anything to tell.
func (v configView) Show() bool {
	return v.Changed() || v.Error != "" || v.Applying || v.Failed != nil || v.Save != ""
}

// Changed reports whether something waits to be applied.
func (v configView) Changed() bool { return len(v.Files) > 0 || v.More }

// configNotice is the part of the dashboard about the configuration.
func (s *Server) configNotice(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	st, err := s.client(b, r).ConfigState(r.Context())
	var answer *apiclient.Error
	if errors.As(err, &answer) && (answer.Status == http.StatusNotFound || answer.Message == api.NoControl) {
		err = nil // this dzo serve does not know
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	n := min(len(st.Changed), filesShown)
	v := configView{Backend: b.Name, Files: st.Changed[:n], Rest: st.Changed[n:], More: st.More, Error: st.Error, Applying: st.Applying, CanApply: holds(r, api.PermConfigApply)}
	if l := st.Last; l != nil && !l.OK && !st.Applying && (v.Changed() || v.Error != "" || s.now().Sub(l.Time) < failureShown) {
		me(infoOf(r), &l.Actor)
		l.Actor = person(l.Actor)
		v.Failed, v.When = l, clock(l.Time, s.now())
	}
	s.saveNotice(r, s.backend(b.Name), &v)
	s.render(w, "config", v)
}

// saveNotice is the line about the save of the settings, for a person who may change them: while it runs,
// or while the servers do not have it yet.
func (s *Server) saveNotice(r *http.Request, b *Backend, v *configView) {
	if b == nil || !holds(r, api.PermConfigEdit) {
		return
	}
	rec, err := s.client(b, r).SaveState(r.Context())
	if err != nil || rec.ID == "" {
		return
	}
	name := instanceOfEdits(rec.Edits)
	switch {
	case !rec.Final():
		v.Save = "A save of the settings is running" + sinceBy(r, rec.Record, s.now()) + "."
	case rec.Phase == savejob.PhaseFailed && rec.Pushed && name != "":
		// The push went through, and the servers may not have it: that is only news while they lack it.
		view, err := s.client(b, r).InstanceConfig(r.Context(), name)
		if err != nil || len(view.Behind) == 0 {
			return
		}
		v.Save = "A save is in the repository, but the servers do not have it yet."
	default:
		return // a save that is done, or one that ended without a push, has no line here
	}
	v.SaveHref = pageBase(b.Name, name) + "/settings"
}

// sinceBy is who began something, and since when, for a sentence.
func sinceBy(r *http.Request, rec savejob.Record, now time.Time) string {
	actor := rec.Actor
	me(infoOf(r), &actor)
	name := cmp.Or(person(actor), "somebody")
	if rec.Began.IsZero() {
		return ", begun by " + name
	}
	return ", begun by " + name + " at " + clock(rec.Began.In(now.Location()), now)
}

func (s *Server) apply(w http.ResponseWriter, r *http.Request, _ *Backend, c *apiclient.Client) {
	if err := c.ApplyConfig(r.Context()); err != nil {
		s.refused(w, "", err)
		return
	}
	s.taken(w, flash{OK: true, Text: "The configuration is being applied."})
}

// controlRoutes registers the routes that restart, stop and start servers and apply the configuration.
func (s *Server) controlRoutes(mux *http.ServeMux) {
	const backend = "/b/{backend}"
	mux.HandleFunc("GET "+instRoute+"/restart/form", s.restartForm)
	mux.HandleFunc("POST "+instRoute+"/restart", s.onServer(doRestart))
	mux.HandleFunc("POST "+instRoute+"/stop", s.onServer(doStop))
	mux.HandleFunc("POST "+instRoute+"/start", s.onServer(doStart))
	mux.HandleFunc("POST "+instRoute+"/job/cancel", s.onServer(doCancel))
	mux.HandleFunc("POST "+instRoute+"/maintenance", s.onServer(doMaintenance))
	mux.HandleFunc("GET "+backend+"/stop-all", s.stopAllPage)
	mux.HandleFunc("POST "+backend+"/stop-all", s.onBackend(s.stopAll))
	mux.HandleFunc("POST "+backend+"/start-all", s.onBackend(s.startAll))
	mux.HandleFunc("GET "+backend+"/config", s.configNotice)
	mux.HandleFunc("POST "+backend+"/apply", s.onBackend(s.apply))
}
