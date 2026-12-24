// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

const (
	// launchLimit bounds one launch, also after its request was answered. A stop can wait 45 seconds for the
	// job that runs.
	launchLimit = 2 * time.Minute
	// stateLimit is how much of the time for the answer goes to the question what a server does.
	stateLimit = 10 * time.Second
	// atOnce is how many servers one request works on beside each other.
	atOnce = 16
	// endLimit is how long a request waits for its outcome when dzo serve ends. serve.Run waits 5 seconds for
	// the requests.
	endLimit = 4 * time.Second

	maxErrorText = 1000 // bytes
)

// ErrNotInMaintenance is the error of Control.SetStartAfterReboot for a server without a maintenance mark.
var ErrNotInMaintenance = errors.New("the server is not in maintenance")

// Control is what the routes that restart, stop and start servers need from dzo serve (internal/control).
type Control interface {
	// Launch starts a job, see jobs.Launcher.Launch.
	Launch(ctx context.Context, r jobs.Request) (id string, err error)
	// Cancel ends the countdown of the job with this id, see jobs.Launcher.Cancel.
	Cancel(ctx context.Context, name, id, by string) (jobs.Record, error)
	// SetStartAfterReboot changes the maintenance mark; ErrNotInMaintenance without one.
	SetStartAfterReboot(ctx context.Context, name string, v bool) error
	// NotLaunched notes in the history that a launch failed, and why.
	NotLaunched(r jobs.Request, why string) error
	// History returns the last restarts, newest first.
	History(name string, limit int) ([]jobs.Entry, error)
	// State returns what is known also beside an error.
	State(ctx context.Context, name string) (jobs.State, error)
	// ConfigState compares the configuration with what is applied.
	ConfigState(ctx context.Context) (ConfigState, error)
	// Apply begins to apply the configuration. ErrApplying while that is done already, and a *ConfigError for a
	// configuration that does not load.
	Apply(ctx context.Context, actor string) error
}

// CountdownBody is the body of the restart and stop routes. What is left out comes from the settings of the
// server.
type CountdownBody struct {
	Minutes *int    `json:"minutes,omitempty"`
	Lock    *int    `json:"lock,omitempty"`
	Kick    *int    `json:"kick,omitempty"`
	Text    *string `json:"text,omitempty"`
	// Now means no countdown.
	Now bool `json:"now,omitempty"`
	// StartAfterReboot is for a stop only: whether the server starts again after a reboot of the host. The
	// default is true.
	StartAfterReboot *bool `json:"start_after_reboot,omitempty"`
}

// JobResult says what came of a restart, stop, start or cancel of one server.
type JobResult struct {
	Instance string `json:"instance"`
	JobID    string `json:"job_id,omitempty"`
	Error    string `json:"error,omitempty"`
	// Pending means that the outcome is still open: dzo serve goes on with it.
	Pending bool `json:"pending,omitempty"`
}

// CancelBody is the body of the cancel route.
type CancelBody struct {
	ID string `json:"id"`
}

// MaintenanceBody is the body of the maintenance route.
type MaintenanceBody struct {
	StartAfterReboot *bool `json:"start_after_reboot"`
}

// Timeline is the countdown that the body asks for. Numbers that are left out come from def, and are lowered
// to fit the given ones. Beside an error it is what was asked for.
func (b CountdownBody) Timeline(def jobs.Timeline) (jobs.Timeline, error) {
	t := def
	given := func(to *int, from *int) bool {
		if from != nil {
			*to = *from
		}
		return from != nil
	}
	given(&t.Minutes, b.Minutes)
	lock, kick := given(&t.Lock, b.Lock), given(&t.Kick, b.Kick)
	if b.Text != nil {
		t.Text = *b.Text
	}
	if b.Now {
		for _, n := range []*int{b.Minutes, b.Lock, b.Kick} {
			if n != nil && *n != 0 {
				return t, errors.New("now is a restart or stop without a countdown: leave out minutes, lock and kick")
			}
		}
		t = jobs.Timeline{Text: t.Text}
	}
	t = t.Fitted(lock, kick)
	return t, t.Validate()
}

// background are the launches that go on beside their requests.
type background struct {
	parent context.Context
	ctx    context.Context
	stop   context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func newBackground(parent context.Context) *background {
	ctx, stop := context.WithCancel(parent)
	return &background{parent: parent, ctx: ctx, stop: stop}
}

// ending reports whether the launches are being ended. It is true before the context of a request that has the
// same parent ends.
func (b *background) ending() bool { return b.parent.Err() != nil || b.ctx.Err() != nil }

// run runs f beside the caller, unless close was called.
func (b *background) run(f func(ctx context.Context)) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.ending() {
		return false
	}
	b.wg.Go(func() { f(b.ctx) })
	return true
}

func (b *background) close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.stop()
	b.wg.Wait()
}

// Close ends the launches that still go on after their requests, and waits for them. A stop that no job has
// taken yet is taken back.
func (s *Server) Close() { s.beside.close() }

// EndWith makes the launches end with ctx too, which is the one that ends the requests. So a request that ends
// knows whether its client left or dzo serve ends. Call it before the first request.
func (s *Server) EndWith(ctx context.Context) { s.beside = newBackground(ctx) }

// refusal is an error of a request that Control did not see.
type refusal struct {
	code int
	text string
}

func (r *refusal) Error() string { return r.text }

func refuse(code int, format string, a ...any) error {
	return &refusal{code: code, text: fmt.Sprintf(format, a...)}
}

// deed is what is done to one server, and how the audit log tells it.
type deed struct {
	entry admin.AuditEntry
	do    func(ctx context.Context) (id string, err error)
	// launch is the request of a deed that starts a job, nil for another one.
	launch *jobs.Request
}

// outcome is what came of a deed. While open, that is not known yet.
type outcome struct {
	id   string
	err  error
	open bool
}

// NoControl is the error of the routes that need Control when there is none. It tells this 503 from that of a dzo serve
// that ends.
const NoControl = "restarts are not available: this dzo serve does not control the servers"

// controlled is a route that needs Control. answer is when the client gets its answer at the latest.
func (s *Server) controlled(h func(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time)) handler {
	return func(w http.ResponseWriter, r *http.Request, c *call) {
		if s.Control == nil {
			fail(w, http.StatusServiceUnavailable, NoControl)
			return
		}
		wait := s.controlWait
		if wait <= 0 {
			wait = maxWait
		}
		answer := time.NewTimer(wait)
		defer answer.Stop()
		h(w, r, c, s.Control, answer.C)
	}
}

func (s *Server) controlEntry(c *call, name, action string) admin.AuditEntry {
	return admin.AuditEntry{Actor: c.actor, Source: c.src, Client: c.client, Instance: name, Action: "server." + action}
}

// limited applies the rate limits of all actions; name is the server, or what stands for all of them.
func (s *Server) limited(c *call, name string) error {
	if !s.actions.Allow(c.who.Key()) || !s.targets.Allow(name+"/server") {
		return refuse(http.StatusTooManyRequests, "rate limit reached, try again in a minute")
	}
	return nil
}

// carryOut does the deeds beside each other and audits each when it has ended. It returns when all have, or
// when answer comes or the client goes. The rest goes on then: a stop must not be withdrawn half way because
// a proxy or a browser did not wait. If dzo serve ends, it takes them back, and there is a short wait for what
// came of that.
func (s *Server) carryOut(ctx context.Context, answer <-chan time.Time, deeds []deed) []outcome {
	out := make([]outcome, len(deeds))
	type result struct {
		i int
		outcome
	}
	results := make(chan result, len(deeds))
	var (
		mu       sync.Mutex
		answered bool // guarded by mu: nobody reads results any more
	)
	began := s.beside.run(func(ctx context.Context) {
		spread(len(deeds), func(i int) {
			ctx, cancel := context.WithTimeout(ctx, launchLimit)
			defer cancel()
			id, err := deeds[i].do(ctx)
			var unknown *jobs.UnknownError
			if errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && !errors.As(err, &unknown) && s.beside.ending() {
				err = refuse(http.StatusServiceUnavailable, "dzo serve is shutting down, the request was taken back")
			}
			s.logDeed(deeds[i].entry, id, err)
			mu.Lock()
			late := answered
			if !late {
				results <- result{i, outcome{id: id, err: err}}
			}
			mu.Unlock()
			if late && err != nil {
				s.failedLate(deeds[i], err)
			}
		})
	})
	if !began {
		for i := range out {
			out[i].err = refuse(http.StatusServiceUnavailable, "dzo serve is shutting down")
			s.logDeed(deeds[i].entry, "", out[i].err)
		}
		return out
	}
	for i := range out {
		out[i].open = true
	}
	left := len(deeds)
	wait := func(until <-chan time.Time, gone, ending <-chan struct{}) {
		for left > 0 {
			select {
			case r := <-results:
				out[r.i] = r.outcome
				left--
			case <-until:
				return
			case <-gone:
				return
			case <-ending:
				return
			}
		}
	}
	wait(answer, ctx.Done(), s.beside.ctx.Done())
	ending := s.beside.ending()
	if left > 0 && ending {
		limit := s.endWait
		if limit <= 0 {
			limit = endLimit
		}
		t := time.NewTimer(limit)
		defer t.Stop()
		wait(t.C, nil, nil)
	}
	mu.Lock()
	answered = true
	mu.Unlock()
	for drained := false; !drained; { // what came in between
		select {
		case r := <-results:
			out[r.i] = r.outcome
		default:
			drained = true
		}
	}
	for i := range out {
		if !out[i].open {
			continue
		}
		e, next := deeds[i].entry, "goes on with it"
		if ending {
			next = "ends"
			out[i].open = false
			out[i].err = refuse(http.StatusServiceUnavailable, "dzo serve is shutting down, it is not known whether the request was taken back in time")
		}
		s.logf("%s by %s: there is no result yet, dzo serve %s", what(e), e.Actor, next)
	}
	return out
}

// what names a deed in the log.
func what(e admin.AuditEntry) string {
	if e.Instance == "" {
		return e.Action
	}
	return e.Action + " of " + e.Instance
}

// failedLate tells that a deed failed after its request was answered. The audit log has it, but that is for
// admins, so a launch also goes to the history of the server.
func (s *Server) failedLate(d deed, err error) {
	_, text := controlError(err, RoleAdmin)
	s.logf("%s by %s failed after the answer: %s", what(d.entry), d.entry.Actor, text)
	if d.launch == nil {
		return
	}
	if err := s.Control.NotLaunched(*d.launch, text); err != nil {
		s.logf("the history of %s was not written: %v", d.entry.Instance, err)
	}
}

// spread runs do for 0 to n-1 beside each other and waits for the end of all.
func spread(n int, do func(i int)) {
	slots := make(chan struct{}, atOnce)
	var wg sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			do(i)
		})
	}
	wg.Wait()
}

func (s *Server) logDeed(e admin.AuditEntry, id string, err error) {
	switch {
	case err != nil:
		_, e.Result = controlError(err, RoleAdmin) // the log is for admins
	case id != "":
		e.Result = "job " + id
	}
	if err != nil && safefs.HostText(err, "") != "" { // the answer and the audit log do not have the path
		s.logf("%s by %s failed: %v", what(e), e.Actor, err)
	}
	e.OK = err == nil
	_ = s.Audit.Log(e) // it happened, or not, either way
}

// deny audits and answers a request that was refused before anything was done.
func (s *Server) deny(w http.ResponseWriter, r *http.Request, e admin.AuditEntry, role Role, err error) {
	s.logDeed(e, "", err)
	code, text := s.answerError(r, err, role)
	fail(w, code, "%s", text)
}

// answerError is controlError with the names of people, for a client. The logs keep the Steam IDs.
func (s *Server) answerError(r *http.Request, err error, role Role) (code int, text string) {
	code, text = controlError(err, role)
	return code, s.namesIn(r.Context()).text(text)
}

// controlError is the status and the text that answer an error. Below operator the text does not say who did
// something, nor what can name paths of the host.
func controlError(err error, role Role) (code int, text string) {
	var (
		refused *refusal
		unknown *jobs.UnknownError
		invalid *jobs.InvalidError
		busy    *jobs.BusyError
		broken  *ConfigError
	)
	switch {
	case errors.As(err, &refused):
		return refused.code, refused.text
	case errors.As(err, &unknown): // before the job that it may name: "busy" would say that nothing happens
		if role.Rank() < RoleOperator.Rank() {
			return http.StatusServiceUnavailable, unknown.Outcome()
		}
		return http.StatusServiceUnavailable, plain(errors.New(jobs.LaunchText(unknown)))
	case errors.As(err, &invalid):
		return http.StatusBadRequest, plain(invalid)
	case errors.As(err, &broken):
		if role.Rank() < RoleOperator.Rank() {
			return http.StatusConflict, configError
		}
		return http.StatusConflict, plain(broken)
	case errors.Is(err, ErrApplying):
		return http.StatusConflict, ErrApplying.Error()
	case errors.Is(err, jobs.ErrNoJob):
		return http.StatusNotFound, "no job is running"
	case errors.Is(err, jobs.ErrStaleJob):
		return http.StatusConflict, "this countdown is over"
	case errors.Is(err, jobs.ErrTooLate):
		return http.StatusConflict, "too late to cancel"
	case errors.Is(err, ErrNotInMaintenance):
		return http.StatusConflict, ErrNotInMaintenance.Error()
	case errors.As(err, &busy):
		r := busy.Record
		return http.StatusConflict, plain(&jobs.BusyError{Record: *restartAs(jobs.State{Job: &r}, role).Job})
	}
	code = http.StatusBadGateway
	switch {
	case errors.Is(err, context.Canceled):
		code = http.StatusServiceUnavailable
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	}
	if role.Rank() < RoleOperator.Rank() {
		return code, "it failed"
	}
	return code, plain(errors.New(jobs.LaunchText(err)))
}

// plain is the text of an error on one line, without the name of the package.
func plain(err error) string {
	return jobs.OneLine(strings.TrimPrefix(err.Error(), "jobs: "), maxErrorText)
}

// answerJob answers what came of the deed of one server.
func (s *Server) answerJob(w http.ResponseWriter, r *http.Request, c *call, o outcome) {
	if o.err != nil {
		code, text := s.answerError(r, o.err, c.role())
		fail(w, code, "%s", text)
		return
	}
	writeJSON(w, http.StatusAccepted, JobResult{Instance: c.hub.Name, JobID: o.id, Pending: o.open})
}

// answerAll answers what came of the deeds of several servers. Only an admin on every instance gets it.
func (s *Server) answerAll(w http.ResponseWriter, r *http.Request, deeds []deed, out []outcome) {
	res := make([]JobResult, len(deeds))
	for i, o := range out {
		res[i] = JobResult{Instance: deeds[i].entry.Instance, JobID: o.id, Pending: o.open}
		if o.err != nil {
			_, res[i].Error = s.answerError(r, o.err, RoleAdmin)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func launchDeed(ctl Control, e admin.AuditEntry, r jobs.Request) deed {
	return deed{entry: e, launch: &r, do: func(ctx context.Context) (string, error) { return ctl.Launch(ctx, r) }}
}

func failedDeed(e admin.AuditEntry, err error) deed {
	return deed{entry: e, do: func(context.Context) (string, error) { return "", err }}
}

func byPerson(c *call, name string, kind jobs.Kind) jobs.Request {
	return jobs.Request{Instance: name, Kind: kind, Reason: jobs.ReasonManual, Actor: c.actor, Source: c.src}
}

// needsDefaults reports whether the settings of the server decide about the countdown.
func (b CountdownBody) needsDefaults() bool {
	return !b.Now && (b.Minutes == nil || b.Lock == nil || b.Kick == nil)
}

// countdownRequest makes the request of a restart or a stop. Without the settings of the server it refuses to
// guess: no countdown would mean at once.
func countdownRequest(ctx context.Context, ctl Control, c *call, name string, kind jobs.Kind, b CountdownBody) (jobs.Request, error) {
	r := byPerson(c, name, kind)
	stop := kind == jobs.KindStop
	if stop {
		r.StartAfterReboot = b.StartAfterReboot == nil || *b.StartAfterReboot
	} else {
		r.Check = true
	}
	var def jobs.Timeline
	if b.needsDefaults() || !stop && b.Text == nil {
		ctx, cancel := context.WithTimeout(ctx, stateLimit)
		defer cancel()
		st, err := ctl.State(ctx, name)
		def = st.Announce
		if b.needsDefaults() && (st.AnnounceUnknown || err != nil && def == (jobs.Timeline{})) {
			return r, refuse(http.StatusServiceUnavailable, "the configured countdown of %s is not known: give minutes, lock and kick, or now", name)
		}
	}
	if stop {
		def.Text = "" // it speaks of a restart
	}
	var err error
	if r.Timeline, err = b.Timeline(def); err != nil {
		return r, &jobs.InvalidError{Err: err}
	}
	return r, nil
}

// asked is what the audit log says about the countdown r of the body b, and err is why there is none. Without
// the numbers of the settings it has only those of the body: zeros would look like a restart at once.
func asked(r jobs.Request, b CountdownBody, err error) string {
	var parts []string
	var refused *refusal
	if errors.As(err, &refused) {
		if b.Minutes != nil {
			parts = append(parts, fmt.Sprintf("%d minutes", *b.Minutes))
		}
		if b.Lock != nil {
			parts = append(parts, fmt.Sprintf("lock %d", *b.Lock))
		}
		if b.Kick != nil {
			parts = append(parts, fmt.Sprintf("kick %d", *b.Kick))
		}
		if b.Text != nil {
			r.Text = *b.Text
		}
	} else {
		parts = append(parts, fmt.Sprintf("%d minutes, lock %d, kick %d", r.Minutes, r.Lock, r.Kick))
	}
	if r.Kind == jobs.KindStop && !r.StartAfterReboot {
		parts = append(parts, afterReboot(false))
	}
	text := strings.Join(parts, ", ")
	if r.Text != "" {
		text += ": " + jobs.OneLine(r.Text, jobs.MaxText)
	}
	return strings.TrimPrefix(text, ": ")
}

func afterReboot(start bool) string {
	if start {
		return "starts again after a reboot"
	}
	return "stays down after a reboot"
}

// countDown restarts or stops one server.
func (s *Server) countDown(kind jobs.Kind) handler {
	return s.controlled(func(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
		var b CountdownBody
		if r.ContentLength != 0 && !decode(w, r, &b) {
			return
		}
		e := s.controlEntry(c, c.hub.Name, string(kind))
		if err := s.limited(c, c.hub.Name); err != nil {
			s.deny(w, r, e, c.role(), err)
			return
		}
		if kind != jobs.KindStop && b.StartAfterReboot != nil {
			s.deny(w, r, e, c.role(), refuse(http.StatusBadRequest, "start_after_reboot is for a stop"))
			return
		}
		req, err := countdownRequest(r.Context(), ctl, c, c.hub.Name, kind, b)
		e.Detail = asked(req, b, err)
		if err != nil {
			s.deny(w, r, e, c.role(), err)
			return
		}
		s.answerJob(w, r, c, s.carryOut(r.Context(), answer, []deed{launchDeed(ctl, e, req)})[0])
	})
}

// startConflict is why a server is not started: it runs. If systemd does not say so, the job finds out.
func startConflict(name string, st jobs.State) error {
	switch st.Server {
	case "active", "activating", "reloading":
	default:
		return nil
	}
	if st.Job != nil && !st.Job.Final() {
		return &jobs.BusyError{Record: *st.Job}
	}
	return refuse(http.StatusConflict, "%s is running already", name)
}

// noBody refuses the body of a start, which has no options: one that names servers must not start all of them.
func noBody(w http.ResponseWriter, r *http.Request) bool {
	return r.ContentLength == 0 || decode(w, r, &struct{}{})
}

func (s *Server) startServer(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	if !noBody(w, r) {
		return
	}
	e := s.controlEntry(c, c.hub.Name, "start")
	err := s.limited(c, c.hub.Name)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), stateLimit)
		defer cancel()
		st, _ := ctl.State(ctx, c.hub.Name) // what it does not know, the job looks up again
		err = startConflict(c.hub.Name, st)
	}
	if err != nil {
		s.deny(w, r, e, c.role(), err)
		return
	}
	req := byPerson(c, c.hub.Name, jobs.KindStart)
	s.answerJob(w, r, c, s.carryOut(r.Context(), answer, []deed{launchDeed(ctl, e, req)})[0])
}

// cancelJob ends a countdown. The id is that of the countdown the person saw, so that an old page does not
// cancel a later one.
func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	var b CancelBody
	if !decode(w, r, &b) {
		return
	}
	e := s.controlEntry(c, c.hub.Name, "cancel")
	id := strings.TrimSpace(b.ID)
	e.Target = jobs.OneLine(id, 64)
	err := s.limited(c, c.hub.Name)
	if err == nil && id == "" {
		err = refuse(http.StatusBadRequest, "missing id: the job that is to be cancelled")
	}
	if err != nil {
		s.deny(w, r, e, c.role(), err)
		return
	}
	s.answerJob(w, r, c, s.carryOut(r.Context(), answer, []deed{{entry: e, do: func(ctx context.Context) (string, error) {
		rec, err := ctl.Cancel(ctx, c.hub.Name, id, c.actor)
		return rec.ID, err
	}}})[0])
}

// setMaintenance changes whether a server in maintenance starts again after a reboot of the host, and answers
// the new state.
func (s *Server) setMaintenance(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	var b MaintenanceBody
	if !decode(w, r, &b) {
		return
	}
	e := s.controlEntry(c, c.hub.Name, "maintenance")
	err := s.limited(c, c.hub.Name)
	if err == nil && b.StartAfterReboot == nil {
		err = refuse(http.StatusBadRequest, "missing start_after_reboot")
	}
	if err != nil {
		s.deny(w, r, e, c.role(), err)
		return
	}
	e.Detail = afterReboot(*b.StartAfterReboot)
	o := s.carryOut(r.Context(), answer, []deed{{entry: e, do: func(ctx context.Context) (string, error) {
		return "", ctl.SetStartAfterReboot(ctx, c.hub.Name, *b.StartAfterReboot)
	}}})[0]
	if o.open {
		o.err = refuse(http.StatusGatewayTimeout, "it takes long, look at the state of the server later")
	}
	if o.err != nil {
		code, text := s.answerError(r, o.err, c.role())
		fail(w, code, "%s", text)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), stateLimit)
	defer cancel()
	st, _ := ctl.State(ctx, c.hub.Name) // the change is made, and the state says what is not known
	writeJSON(w, http.StatusOK, s.namesIn(r.Context()).state(restartAs(st, c.role())))
}

// restarts is the history of a server, newest first.
func (s *Server) restarts(w http.ResponseWriter, r *http.Request, c *call, ctl Control, _ <-chan time.Time) {
	h, err := ctl.History(c.hub.Name, queryInt(r, "limit", 50, 200))
	if err != nil {
		fail(w, http.StatusInternalServerError, "the history of the restarts could not be read")
		return
	}
	out, named := make([]jobs.Entry, len(h)), s.namesIn(r.Context())
	for i := range h {
		out[i] = *named.state(restartAs(jobs.State{Last: &h[i]}, c.role())).Last
	}
	writeJSON(w, http.StatusOK, out)
}

// stopAll stops every server of the installation, all at the same time. One that is down gets a stop too,
// which puts it into maintenance. If it is in maintenance already, it keeps its mark.
func (s *Server) stopAll(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	var b CountdownBody
	if r.ContentLength != 0 && !decode(w, r, &b) {
		return
	}
	const action = "stop_all"
	if err := s.limited(c, "*"); err != nil {
		s.deny(w, r, s.controlEntry(c, "", action), RoleAdmin, err)
		return
	}
	names := s.Hubs.Names()
	reqs, errs := make([]jobs.Request, len(names)), make([]error, len(names))
	ctx, cancel := context.WithTimeout(r.Context(), stateLimit) // for all of them
	defer cancel()
	spread(len(names), func(i int) {
		reqs[i], errs[i] = countdownRequest(ctx, ctl, c, names[i], jobs.KindStop, b)
		reqs[i].KeepMark = true
	})
	deeds := make([]deed, len(names))
	for i, name := range names {
		e := s.controlEntry(c, name, action)
		e.Detail = asked(reqs[i], b, errs[i])
		var invalid *jobs.InvalidError
		switch {
		case errors.As(errs[i], &invalid): // they go down together or not at all
			e.Instance = ""
			s.deny(w, r, e, RoleAdmin, refuse(http.StatusBadRequest, "%s: %s", name, plain(invalid)))
			return
		case errs[i] != nil:
			deeds[i] = failedDeed(e, errs[i])
		default:
			deeds[i] = launchDeed(ctl, e, reqs[i])
		}
	}
	s.answerAll(w, r, deeds, s.carryOut(r.Context(), answer, deeds))
}

// startAll starts every server that does not run. The jobs wait for each other.
func (s *Server) startAll(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	if !noBody(w, r) {
		return
	}
	const action = "start_all"
	if err := s.limited(c, "*"); err != nil {
		s.deny(w, r, s.controlEntry(c, "", action), RoleAdmin, err)
		return
	}
	names := s.Hubs.Names()
	runs := make([]bool, len(names))
	ctx, cancel := context.WithTimeout(r.Context(), stateLimit)
	defer cancel()
	spread(len(names), func(i int) {
		st, _ := ctl.State(ctx, names[i]) // as in startServer
		runs[i] = startConflict(names[i], st) != nil
	})
	var deeds []deed
	for i, name := range names {
		if runs[i] {
			continue
		}
		req := byPerson(c, name, jobs.KindStart)
		req.Stagger = true
		deeds = append(deeds, launchDeed(ctl, s.controlEntry(c, name, action), req))
	}
	if len(deeds) == 0 {
		e := s.controlEntry(c, "", action)
		e.OK, e.Result = true, "every server runs already"
		_ = s.Audit.Log(e) // nothing was done
	}
	s.answerAll(w, r, deeds, s.carryOut(r.Context(), answer, deeds))
}
