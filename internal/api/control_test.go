// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const (
	alphaPath = "/api/v1/instances/alpha"
	jobID     = "0123456789abcdef"
)

// fakeControl launches nothing. A server without a state of its own runs, with the countdown 30/5/2.
type fakeControl struct {
	mu       sync.Mutex
	states   map[string]jobs.State
	stateErr error
	// launch answers a launch, nil means that it works.
	launch   func(ctx context.Context, r jobs.Request) error
	requests []jobs.Request
	cancel   func(ctx context.Context) error
	cancels  []string
	markErr  error
	marks    []string
	history  []jobs.Entry
	histErr  error
	limit    int
	failed   []string

	config    ConfigState
	configErr error
	limited   bool // ConfigState had a deadline
	applyErr  error
	applied   []string
}

func (f *fakeControl) ConfigState(ctx context.Context) (ConfigState, error) {
	_, f.limited = ctx.Deadline()
	return f.config, f.configErr
}

func (f *fakeControl) Apply(_ context.Context, actor string) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, actor)
	return nil
}

func (f *fakeControl) NotLaunched(r jobs.Request, why string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, fmt.Sprintf("%s %s by %s: %s", r.Kind, r.Instance, r.Actor, why))
	return nil
}

// notLaunched returns what went to the history.
func (f *fakeControl) notLaunched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.failed)
}

func (f *fakeControl) Launch(ctx context.Context, r jobs.Request) (string, error) {
	f.mu.Lock()
	f.requests = append(f.requests, r)
	launch := f.launch
	f.mu.Unlock()
	if launch != nil {
		if err := launch(ctx, r); err != nil {
			return "", err
		}
	}
	return "job-of-" + r.Instance, nil
}

func (f *fakeControl) Cancel(ctx context.Context, name, id, by string) (jobs.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, name+" "+id+" "+by)
	if f.cancel != nil {
		if err := f.cancel(ctx); err != nil {
			return jobs.Record{}, err
		}
	}
	return jobs.Record{Request: jobs.Request{ID: id, Instance: name}}, nil
}

func (f *fakeControl) SetStartAfterReboot(_ context.Context, name string, v bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markErr != nil {
		return f.markErr
	}
	f.marks = append(f.marks, fmt.Sprintf("%s %t", name, v))
	f.states[name] = jobs.State{Server: "inactive", Maintenance: &jobs.Mark{By: "mara", StartAfterReboot: v}}
	return nil
}

func (f *fakeControl) History(_ string, limit int) ([]jobs.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limit = limit
	return f.history, f.histErr
}

func (f *fakeControl) State(_ context.Context, name string) (jobs.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.states[name]; ok {
		return s, f.stateErr
	}
	return jobs.State{Server: "active", Announce: jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2, Text: "Restart"}}, f.stateErr
}

// launched returns the requests so far, by server, and forgets them.
func (f *fakeControl) launched() []jobs.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.requests
	f.requests = nil
	slices.SortFunc(out, func(a, b jobs.Request) int { return strings.Compare(a.Instance, b.Instance) })
	return out
}

func newControlEnv(t *testing.T) (*env, *fakeControl) {
	t.Helper()
	e := newEnv(t)
	f := &fakeControl{states: map[string]jobs.State{}}
	e.srv.Control = f
	return e, f
}

func jobResult(t *testing.T, b []byte) JobResult {
	t.Helper()
	var r JobResult
	require.NoError(t, json.Unmarshal(b, &r), string(b))
	return r
}

func jobResults(t *testing.T, b []byte) []JobResult {
	t.Helper()
	var r []JobResult
	require.NoError(t, json.Unmarshal(b, &r), string(b))
	return r
}

func errorText(t *testing.T, b []byte) string {
	t.Helper()
	var r struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(b, &r), string(b))
	return r.Error
}

func (e *env) audited(instance string) []admin.AuditEntry {
	e.t.Helper()
	entries, err := e.srv.Audit.Tail(instance, 0)
	require.NoError(e.t, err)
	return entries
}

type controlRoute struct{ method, path, body string }

func serverRoutes(name string) []controlRoute {
	base := "/api/v1/instances/" + name
	return []controlRoute{
		{"POST", base + "/restart", "{}"},
		{"POST", base + "/stop", "{}"},
		{"POST", base + "/start", ""},
		{"POST", base + "/job/cancel", `{"id":"` + jobID + `"}`},
		{"PUT", base + "/maintenance", `{"start_after_reboot":true}`},
	}
}

var allRoutes = []controlRoute{{"POST", "/api/v1/instances/stop", "{}"}, {"POST", "/api/v1/instances/start", ""}}

func TestServerControlRoles(t *testing.T) {
	e, f := newControlEnv(t)
	down := jobs.State{Server: "inactive"}
	f.states["alpha"], f.states["beta"] = down, down
	for _, role := range []Role{RoleDetector, RoleViewer, RoleModerator, RoleAnnouncer} {
		tok := e.token(role, nil, false)
		for _, r := range append(serverRoutes("alpha"), allRoutes...) {
			code, b := e.do(r.method, r.path, tok, r.body)
			assert.Equal(t, 403, code, "%s %s: %s", role, r.path, b)
		}
	}
	code, _ := e.do("GET", alphaPath+"/restarts", e.token(RoleDetector, nil, false), "")
	assert.Equal(t, 403, code)
	for _, r := range serverRoutes("alpha") {
		code, _ := e.do(r.method, r.path, "", r.body)
		assert.Equal(t, 401, code, r.path)
	}
	assert.Empty(t, f.launched())

	tok := e.token(RoleOperator, []string{"alpha"}, false)
	for _, r := range serverRoutes("alpha") {
		want := 202
		if r.method == "PUT" {
			want = 200
		}
		code, b := e.do(r.method, r.path, tok, r.body)
		assert.Equal(t, want, code, "%s: %s", r.path, b)
	}
	require.Len(t, f.launched(), 3)
	for _, r := range serverRoutes("beta") {
		code, _ := e.do(r.method, r.path, tok, r.body)
		assert.Equal(t, 404, code, r.path)
	}
	for _, r := range allRoutes {
		for name, tok := range map[string]string{
			"operator": e.token(RoleOperator, nil, false), "admin of one server": e.token(RoleAdmin, []string{"alpha"}, false),
			"admin of every present server": e.token(RoleAdmin, []string{"alpha", "beta"}, false),
		} {
			code, _ := e.do(r.method, r.path, tok, r.body)
			assert.Equal(t, 403, code, "%s %s", name, r.path)
		}
	}
	assert.Empty(t, f.launched())
	for _, r := range allRoutes {
		code, b := e.do(r.method, r.path, e.token(RoleAdmin, nil, false), r.body)
		assert.Equal(t, 200, code, "%s: %s", r.path, b)
	}
}

func TestServerControlOfPeople(t *testing.T) {
	w := newWebEnv(t)
	f := &fakeControl{states: map[string]jobs.State{}}
	w.srv.Control = f
	tok := w.webToken(RoleAdmin)
	operator := w.login(steamA, g("alpha", RoleOperator), g("beta", RoleViewer))
	code, _ := w.as("POST", alphaPath+"/restart", tok, operator, "{}", "X-Dzo-Source", "web")
	require.Equal(t, 202, code)
	r := f.launched()
	require.Len(t, r, 1)
	assert.Equal(t, "web:"+steamA, r[0].Actor, "as in the audit log")
	assert.Equal(t, "web", r[0].Source)
	assert.Equal(t, "web:"+steamA, w.audited("alpha")[0].Actor)
	code, _ = w.as("POST", "/api/v1/instances/beta/stop", tok, operator, "{}")
	assert.Equal(t, 403, code)
	code, _ = w.as("POST", "/api/v1/instances/stop", tok, operator, "{}")
	assert.Equal(t, 403, code)

	one := w.login(steamB, g("alpha", RoleAdmin), g("beta", RoleAdmin))
	code, _ = w.as("POST", "/api/v1/instances/stop", tok, one, "{}")
	assert.Equal(t, 403, code, "admin on every present server is not admin on *")
	assert.Empty(t, f.launched())
	every := w.login(steamC, g("*", RoleAdmin))
	code, _ = w.as("POST", "/api/v1/instances/stop", w.webToken(RoleOperator), every, "{}")
	assert.Equal(t, 403, code, "the token caps the person")
	code, _ = w.as("POST", "/api/v1/instances/stop", tok, every, "{}")
	assert.Equal(t, 200, code)

	for session, want := range map[string][]string{one: {}, every: {PermServerControlAll, PermConfigApply}} {
		code, b := w.as("GET", "/api/v1", tok, session, "")
		require.Equal(t, 200, code)
		var info Info
		require.NoError(t, json.Unmarshal(b, &info))
		assert.Subset(t, info.User.Installation, want)
		if len(want) == 0 {
			assert.Empty(t, info.User.Installation)
		}
		assert.NotContains(t, info.User.Installation, PermServerControl, "it is one of a server")
	}
}

func TestRestartBody(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	umlauts := strings.Repeat("ü", 200) // 400 bytes
	for body, want := range map[string]jobs.Timeline{
		``:                                   {Minutes: 30, Lock: 5, Kick: 2, Text: "Restart"},
		`{}`:                                 {Minutes: 30, Lock: 5, Kick: 2, Text: "Restart"},
		`{"minutes":3}`:                      {Minutes: 3, Lock: 3, Kick: 2, Text: "Restart"},
		`{"minutes":1}`:                      {Minutes: 1, Lock: 1, Kick: 1, Text: "Restart"},
		`{"minutes":0}`:                      {Text: "Restart"},
		`{"lock":1}`:                         {Minutes: 30, Lock: 1, Kick: 1, Text: "Restart"},
		`{"kick":9}`:                         {Minutes: 30, Lock: 9, Kick: 9, Text: "Restart"},
		`{"minutes":1440,"lock":0,"kick":0}`: {Minutes: 1440, Text: "Restart"},
		`{"now":true}`:                       {Text: "Restart"},
		`{"now":true,"text":"Sorry"}`:        {Text: "Sorry"},
		`{"now":true,"minutes":0}`:           {Text: "Restart"},
		`{"text":"${HOME} <b>\"%n"}`:         {Minutes: 30, Lock: 5, Kick: 2, Text: `${HOME} <b>"%n`},
		`{"text":""}`:                        {Minutes: 30, Lock: 5, Kick: 2},
		`{"text":"` + umlauts + `"}`:         {Minutes: 30, Lock: 5, Kick: 2, Text: umlauts},
	} {
		code, b := e.do("POST", alphaPath+"/restart", tok, body)
		require.Equal(t, 202, code, "%s: %s", body, b)
		assert.Equal(t, JobResult{Instance: "alpha", JobID: "job-of-alpha"}, jobResult(t, b))
		r := f.launched()
		require.Len(t, r, 1)
		assert.Equal(t, jobs.Request{
			Instance: "alpha", Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "t-operator", Source: "api", Check: true, Timeline: want,
		}, r[0], body)
	}
	for body, why := range map[string]string{
		`{"minutes":5,"lock":7}`:                         "minutes >= lock >= kick",
		`{"lock":2,"kick":3}`:                            "minutes >= lock >= kick",
		`{"lock":31}`:                                    "minutes >= lock >= kick",
		`{"minutes":1441}`:                               "1440",
		`{"minutes":-1}`:                                 "minutes >= lock >= kick",
		`{"kick":-1}`:                                    "minutes >= lock >= kick",
		`{"now":true,"minutes":5}`:                       "now",
		`{"text":"` + strings.Repeat("a", 401):           "bad request body",
		`{"text":"` + strings.Repeat("a", 401) + `"}`:    "at most 400",
		`{"text":"` + umlauts + `ü"}`:                    "at most 400",
		`{"text":"a\nb"}`:                                "control character",
		`{"text":"a\u0000b"}`:                            "control character",
		`{"minuten":5}`:                                  "unknown field",
		`{"minutes":"5"}`:                                "bad request body",
		`{"minutes":2.5}`:                                "bad request body",
		`{"start_after_reboot":true}`:                    "start_after_reboot",
		`[]`:                                             "bad request body",
		`{"text":"` + strings.Repeat("a", 70<<10) + `"}`: "too large",
	} {
		code, b := e.do("POST", alphaPath+"/restart", tok, body)
		assert.Equal(t, 400, code, "%.60s: %s", body, b)
		assert.Contains(t, errorText(t, b), why, "%.60s", body)
	}
	assert.Empty(t, f.launched())
}

// Without the configured countdown nobody knows what was asked for. It must not become a restart at once.
func TestRestartWithoutKnownDefaults(t *testing.T) {
	e, f := newControlEnv(t)
	f.states["alpha"], f.stateErr = jobs.State{Server: "active"}, errors.New("instance.yaml is broken")
	tok := e.token(RoleOperator, nil, false)
	for _, kind := range []string{"restart", "stop"} {
		for _, body := range []string{`{}`, `{"minutes":5}`, `{"text":"x"}`} {
			code, b := e.do("POST", alphaPath+"/"+kind, tok, body)
			assert.Equal(t, 503, code, "%s %s", kind, body)
			assert.Contains(t, errorText(t, b), "countdown")
		}
		assert.Empty(t, f.launched())
		for _, body := range []string{`{"now":true}`, `{"minutes":5,"lock":3,"kick":1}`} {
			code, b := e.do("POST", alphaPath+"/"+kind, tok, body)
			assert.Equal(t, 202, code, "%s %s: %s", kind, body, b)
		}
		assert.Len(t, f.launched(), 2)
	}
	// Something else cannot be read, the countdown is known.
	f.states["alpha"] = jobs.State{Announce: jobs.Timeline{Minutes: 7}}
	code, _ := e.do("POST", alphaPath+"/stop", tok, "{}")
	assert.Equal(t, 202, code)
	assert.Equal(t, 7, f.launched()[0].Minutes)
	// It may be unknown without an error too.
	f.states["alpha"], f.stateErr = jobs.State{AnnounceUnknown: true}, nil
	code, _ = e.do("POST", alphaPath+"/restart", tok, "{}")
	assert.Equal(t, 503, code)
	assert.Empty(t, f.launched())
	// It is known, and is none.
	f.states["alpha"] = jobs.State{}
	code, _ = e.do("POST", alphaPath+"/restart", tok, "{}")
	assert.Equal(t, 202, code)
}

func TestStopBody(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	for body, want := range map[string]jobs.Request{
		`{}`:                                     {StartAfterReboot: true, Timeline: jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2}},
		`{"minutes":3,"text":"Bye"}`:             {StartAfterReboot: true, Timeline: jobs.Timeline{Minutes: 3, Lock: 3, Kick: 2, Text: "Bye"}},
		`{"now":true,"start_after_reboot":true}`: {StartAfterReboot: true},
		`{"now":true,"start_after_reboot":false}`:    {},
		`{"start_after_reboot":null,"minutes":null}`: {StartAfterReboot: true, Timeline: jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2}},
	} {
		code, b := e.do("POST", alphaPath+"/stop", tok, body)
		require.Equal(t, 202, code, "%s: %s", body, b)
		want.Instance, want.Kind, want.Reason, want.Actor, want.Source = "alpha", jobs.KindStop, jobs.ReasonManual, "t-operator", "api"
		r := f.launched()
		require.Len(t, r, 1)
		assert.Equal(t, want, r[0], "%s: no check, and not the text of a restart", body)
	}
	code, _ := e.do("POST", alphaPath+"/stop", tok, `{"minutes":5,"lock":7}`)
	assert.Equal(t, 400, code)
}

func TestStart(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	// The job itself looks again. It waits for the end of a stop, and leaves a server alone that runs.
	for _, state := range []string{"inactive", "failed", "deactivating", instance.StateQueued, ""} {
		f.states["alpha"] = jobs.State{Server: state}
		code, b := e.do("POST", alphaPath+"/start", tok, "")
		require.Equal(t, 202, code, "%s: %s", state, b)
		r := f.launched()
		require.Len(t, r, 1)
		assert.Equal(t, jobs.Request{Instance: "alpha", Kind: jobs.KindStart, Reason: jobs.ReasonManual, Actor: "t-operator", Source: "api"}, r[0])
	}
}

func TestStartOfARunningServerIsAConflict(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	for _, state := range []string{"active", "activating", "reloading"} {
		f.states["alpha"] = jobs.State{Server: state}
		code, b := e.do("POST", alphaPath+"/start", tok, "")
		assert.Equal(t, 409, code, state)
		assert.Equal(t, "alpha is running already", errorText(t, b))
	}
	f.states["alpha"] = jobs.State{Server: "active", Job: &busyWith().Record}
	code, b := e.do("POST", alphaPath+"/start", tok, "")
	assert.Equal(t, 409, code)
	assert.Contains(t, errorText(t, b), "announcing")
	assert.Empty(t, f.launched())
}

func busyWith() *jobs.BusyError {
	return &jobs.BusyError{Record: jobs.Record{
		Request: jobs.Request{ID: jobID, Instance: "alpha", Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "mara"},
		Phase:   jobs.PhaseAnnouncing,
	}}
}

func TestBusyIsAConflict(t *testing.T) {
	e, f := newControlEnv(t)
	f.launch = func(context.Context, jobs.Request) error {
		return fmt.Errorf("%w (%w)", busyWith(), errors.New("systemd-run: unit exists"))
	}
	tok := e.token(RoleOperator, nil, false)
	code, b := e.do("POST", alphaPath+"/restart", tok, "{}")
	assert.Equal(t, 409, code)
	assert.Equal(t, "a restart of alpha is running (announcing, manual by mara)", errorText(t, b))
	for role, sees := range map[Role]bool{RoleViewer: false, RoleModerator: false, RoleOperator: true, RoleAdmin: true} {
		code, text := controlError(busyWith(), role)
		assert.Equal(t, 409, code)
		assert.Contains(t, text, "announcing, manual by ")
		assert.Equal(t, sees, strings.Contains(text, "mara"), "%s: %s", role, text)
	}
	_, text := controlError(errors.New("/srv/dayz by mara"), RoleViewer)
	assert.NotContains(t, text, "/srv/dayz")
}

// An answer calls people as the state does. The audit log keeps the Steam ID.
func TestBusyCallsPeopleByName(t *testing.T) {
	w := newWebEnv(t)
	busy := busyWith()
	busy.Record.Actor = "my web:" + steamB
	f := &fakeControl{states: map[string]jobs.State{"alpha": {Server: "active", Job: &busy.Record}}, launch: func(context.Context, jobs.Request) error { return busy }}
	f.cancel = func(context.Context) error { return busy }
	w.srv.Control = f
	tok, session := w.webToken(RoleAdmin), w.login(steamA, g("*", RoleAdmin))
	w.login(steamB, g("*", RoleAdmin))
	const want = "a restart of alpha is running (announcing, manual by P2)"
	for path, body := range map[string]string{"/restart": `{"now":true}`, "/stop": `{"now":true}`, "/start": "", "/job/cancel": `{"id":"x"}`} {
		code, b := w.as("POST", alphaPath+path, tok, session, body)
		assert.Equal(t, 409, code, path)
		assert.Equal(t, want, errorText(t, b), path)
	}
	code, b := w.as("POST", "/api/v1/instances/stop", tok, session, `{"now":true}`)
	require.Equal(t, 200, code)
	assert.Equal(t, want, jobResults(t, b)[0].Error)
	entries, err := w.srv.Audit.Tail("alpha", 10)
	require.NoError(t, err)
	require.Len(t, entries, 5)
	for _, e := range entries {
		assert.Contains(t, e.Result, "my web:"+steamB, e.Action)
	}
}

// A stop that was handed to the running job, and could not be taken back for sure, may still happen. "Busy" alone
// would say that nothing does.
func TestAnUnknownOutcomeIsNotOnlyBusy(t *testing.T) {
	e, f := newControlEnv(t)
	unknown := &jobs.UnknownError{Kind: jobs.KindStop, Err: fmt.Errorf("the stop was not taken over: %w", busyWith()), Why: errors.New("jobs: another process holds the lock")}
	f.launch = func(context.Context, jobs.Request) error { return unknown }
	code, b := e.do("POST", alphaPath+"/stop", e.token(RoleOperator, nil, false), "{}")
	assert.Equal(t, 503, code)
	const says = "it is not known whether the stop was taken back in time"
	assert.Contains(t, errorText(t, b), says)
	assert.Contains(t, errorText(t, b), "announcing, manual by mara")
	assert.Contains(t, e.audited("alpha")[0].Result, says)
	_, text := controlError(unknown, RoleViewer)
	assert.Equal(t, says, text)

	// Late, it goes to the history.
	e.srv.controlWait = time.Millisecond
	release := make(chan struct{})
	f.launch = func(context.Context, jobs.Request) error { <-release; return unknown }
	code, _ = e.do("POST", alphaPath+"/stop", e.token(RoleOperator, nil, false), "{}")
	assert.Equal(t, 202, code)
	close(release)
	require.Eventually(t, func() bool { return len(f.notLaunched()) == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.Contains(t, f.notLaunched()[0], says)
}

func TestLaunchErrors(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	for want, err := range map[int]error{
		400: fmt.Errorf("x: %w", &jobs.InvalidError{Err: errors.New("jobs: bad text")}),
		502: errors.New("jobs: systemd-run:\nno bus"),
		504: fmt.Errorf("jobs: systemd-run: %w", context.DeadlineExceeded),
	} {
		f.launch = func(context.Context, jobs.Request) error { return err }
		code, b := e.do("POST", alphaPath+"/stop", tok, "{}")
		assert.Equal(t, want, code, string(b))
		assert.NotContains(t, errorText(t, b), "\n")
	}
}

// Who reads the answer cannot do anything with a path of the host. The log has it.
func TestALaunchThatTheHostPrevents(t *testing.T) {
	e, f := newControlEnv(t)
	var logged []string
	e.srv.Logf = func(format string, a ...any) { logged = append(logged, fmt.Sprintf(format, a...)) }
	full := fmt.Errorf("safefs: write jobs/requests/1.json: %w", &fs.PathError{Op: "write", Path: "/srv/db/.tmp-1", Err: syscall.ENOSPC})
	const (
		host    = "the host has an error: no space left on device"
		unknown = "it is not known whether the stop was taken back in time"
	)
	for want, err := range map[string]error{
		host:                  full,
		host + "; " + unknown: &jobs.UnknownError{Kind: jobs.KindStop, Err: full, Why: errors.New("jobs: locked")},
	} {
		logged = nil
		f.launch = func(context.Context, jobs.Request) error { return err }
		_, b := e.do("POST", alphaPath+"/stop", e.token(RoleOperator, nil, false), "{}")
		assert.Equal(t, want, errorText(t, b))
		assert.Equal(t, want, e.audited("alpha")[0].Result)
		assert.Contains(t, strings.Join(logged, "\n"), "/srv/db/.tmp-1")
	}
}

func TestCancelRoute(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	cancel := func(body string) (int, []byte) { return e.do("POST", alphaPath+"/job/cancel", tok, body) }
	code, b := cancel(`{"id":"` + jobID + `"}`)
	assert.Equal(t, 202, code)
	assert.Equal(t, JobResult{Instance: "alpha", JobID: jobID}, jobResult(t, b))
	assert.Equal(t, []string{"alpha " + jobID + " t-operator"}, f.cancels)

	for _, c := range []struct {
		err  error
		code int
		text string
	}{
		{fmt.Errorf("%w: a stop is taking over", jobs.ErrStaleJob), 409, "this countdown is over"},
		{jobs.ErrTooLate, 409, "too late to cancel"},
		{jobs.ErrNoJob, 404, "no job is running"},
		{&jobs.BusyError{Record: jobs.Record{Request: jobs.Request{Instance: "alpha"}}}, 409, "a job of alpha is just beginning or ending"},
	} {
		f.cancel = func(context.Context) error { return c.err }
		code, b := cancel(`{"id":"` + jobID + `"}`)
		assert.Equal(t, c.code, code, c.text)
		assert.Equal(t, c.text, errorText(t, b))
	}
	f.cancels = nil
	for _, body := range []string{``, `{}`, `{"id":""}`, `{"id":" "}`, `{"id":5}`, `{"id":"x","force":true}`} {
		code, _ := cancel(body)
		assert.Equal(t, 400, code, body)
	}
	assert.Empty(t, f.cancels, "without an id it would cancel whatever runs")
}

func TestMaintenanceRoute(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	put := func(body string) (int, []byte) { return e.do("PUT", alphaPath+"/maintenance", tok, body) }
	for _, v := range []bool{false, true} {
		code, b := put(fmt.Sprintf(`{"start_after_reboot":%t}`, v))
		require.Equal(t, 200, code, string(b))
		var s jobs.State
		require.NoError(t, json.Unmarshal(b, &s))
		require.NotNil(t, s.Maintenance)
		assert.Equal(t, v, s.Maintenance.StartAfterReboot)
	}
	assert.Equal(t, []string{"alpha false", "alpha true"}, f.marks)
	for _, body := range []string{``, `{}`, `{"start_after_reboot":null}`, `{"start_after_reboot":"yes"}`, `{"by":"x","start_after_reboot":true}`} {
		code, _ := put(body)
		assert.Equal(t, 400, code, body)
	}
	f.markErr = ErrNotInMaintenance
	code, b := put(`{"start_after_reboot":true}`)
	assert.Equal(t, 409, code)
	assert.Contains(t, errorText(t, b), "not in maintenance")
	assert.Len(t, f.marks, 2)
}

func TestRestartsRoute(t *testing.T) {
	e, f := newControlEnv(t)
	code, b := e.do("GET", alphaPath+"/restarts", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, code)
	assert.JSONEq(t, "[]", string(b))
	f.history = []jobs.Entry{
		{ID: "2", Kind: jobs.KindRestart, Actor: "mara", Result: jobs.PhaseFailed, Error: "/srv/dayz is full"},
		{ID: "1", Kind: jobs.KindStop, Actor: "mara", EndedBy: "nils", Result: jobs.PhaseCancelled},
		{ID: "0", Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled, EndedBy: jobs.EndedByShutdown, Result: jobs.PhaseCancelled},
	}
	for _, role := range []Role{RoleViewer, RoleAnnouncer, RoleModerator, RoleOperator, RoleAdmin} {
		code, b := e.do("GET", alphaPath+"/restarts?limit=2", e.token(role, nil, false), "")
		require.Equal(t, 200, code)
		var got []jobs.Entry
		require.NoError(t, json.Unmarshal(b, &got))
		require.Len(t, got, 3)
		assert.Equal(t, 2, f.limit)
		assert.Equal(t, jobs.EndedByShutdown, got[2].EndedBy)
		if role.Rank() >= RoleOperator.Rank() {
			assert.Equal(t, f.history, got)
			continue
		}
		assert.Equal(t, "an admin", got[0].Actor)
		assert.Equal(t, "an admin", got[1].EndedBy)
		for _, secret := range []string{"mara", "nils", "/srv/dayz"} {
			assert.NotContains(t, string(b), secret, string(role))
		}
	}
	assert.Equal(t, "mara", f.history[0].Actor, "the entries of the store stay")
	_, _ = e.do("GET", alphaPath+"/restarts?limit=9999", e.token(RoleViewer, nil, false), "")
	assert.Equal(t, 200, f.limit)
	f.histErr = errors.New("/var/lib/dzo/db/x: permission denied")
	code, b = e.do("GET", alphaPath+"/restarts", e.token(RoleViewer, nil, false), "")
	assert.Equal(t, 500, code)
	assert.NotContains(t, string(b), "/var/lib")
}

func TestStopAllReportsEveryServer(t *testing.T) {
	e, f := newControlEnv(t)
	e.hubs.Add(admin.NewHub("gamma"))
	f.states["beta"] = jobs.State{Server: "inactive", Announce: jobs.Timeline{Minutes: 10, Lock: 1}}
	arrived := make(chan struct{}, 3)
	all := make(chan struct{})
	go func() {
		for range 3 {
			<-arrived
		}
		close(all)
	}()
	f.launch = func(ctx context.Context, r jobs.Request) error {
		arrived <- struct{}{}
		select {
		case <-all: // no launch waits for another
		case <-ctx.Done():
			return ctx.Err()
		}
		if r.Instance == "alpha" {
			return busyWith()
		}
		return nil
	}
	tok := e.token(RoleAdmin, nil, false)
	code, b := e.do("POST", "/api/v1/instances/stop", tok, `{"text":"Bye","start_after_reboot":false}`)
	require.Equal(t, 200, code, string(b))
	assert.Equal(t, []JobResult{
		{Instance: "alpha", Error: "a restart of alpha is running (announcing, manual by mara)"},
		{Instance: "beta", JobID: "job-of-beta"}, {Instance: "gamma", JobID: "job-of-gamma"},
	}, jobResults(t, b))
	got := f.launched()
	require.Len(t, got, 3, "also the one that is down, for the mark")
	for i, want := range []jobs.Timeline{{Minutes: 30, Lock: 5, Kick: 2, Text: "Bye"}, {Minutes: 10, Lock: 1, Text: "Bye"}, {Minutes: 30, Lock: 5, Kick: 2, Text: "Bye"}} {
		assert.Equal(t, jobs.KindStop, got[i].Kind)
		assert.Equal(t, want, got[i].Timeline)
		assert.False(t, got[i].StartAfterReboot)
		assert.True(t, got[i].KeepMark, "somebody may have stopped one before, for good")
		assert.False(t, got[i].Stagger, "they go down together")
	}
}

// Numbers that one server cannot take stop none: they are to go down together.
func TestStopAllRefusesABadCountdown(t *testing.T) {
	e, f := newControlEnv(t)
	f.states["beta"] = jobs.State{Server: "active", Announce: jobs.Timeline{Minutes: 10}}
	tok := e.token(RoleAdmin, nil, false)
	for _, body := range []string{`{"minutes":1441}`, `{"lock":20}`, `{"text":"a\nb"}`} {
		code, b := e.do("POST", "/api/v1/instances/stop", tok, body)
		assert.Equal(t, 400, code, "%s: %s", body, b)
	}
	assert.Empty(t, f.launched())

	// A server whose countdown is not known does not hold up the others.
	f.states["beta"], f.stateErr = jobs.State{}, errors.New("broken")
	code, b := e.do("POST", "/api/v1/instances/stop", tok, "{}")
	require.Equal(t, 200, code)
	r := jobResults(t, b)
	require.Len(t, r, 2)
	assert.Equal(t, "job-of-alpha", r[0].JobID)
	assert.Contains(t, r[1].Error, "countdown")
	assert.Len(t, f.launched(), 1)
}

func TestStartAllIsStaggered(t *testing.T) {
	e, f := newControlEnv(t)
	for _, n := range []string{"gamma", "delta"} {
		e.hubs.Add(admin.NewHub(n))
	}
	f.states["beta"], f.states["gamma"], f.states["delta"] = jobs.State{Server: "inactive"}, jobs.State{Server: "failed"}, jobs.State{Server: "activating"}
	tok := e.token(RoleAdmin, nil, false)
	code, b := e.do("POST", "/api/v1/instances/start", tok, "")
	require.Equal(t, 200, code)
	assert.Equal(t, []JobResult{{Instance: "beta", JobID: "job-of-beta"}, {Instance: "gamma", JobID: "job-of-gamma"}}, jobResults(t, b))
	for _, r := range f.launched() {
		assert.True(t, r.Stagger)
		assert.Equal(t, jobs.KindStart, r.Kind)
	}
	f.states = map[string]jobs.State{} // all of them run
	code, b = e.do("POST", "/api/v1/instances/start", tok, "")
	require.Equal(t, 200, code)
	assert.JSONEq(t, "[]", string(b))
	assert.Empty(t, f.launched())
}

func TestLaunchesOfAllServersAreBounded(t *testing.T) {
	e, f := newControlEnv(t)
	for i := range 3 * atOnce {
		e.hubs.Add(admin.NewHub(fmt.Sprintf("s%02d", i)))
	}
	var mu sync.Mutex
	now, most := 0, 0
	full := make(chan struct{}) // as many as may run do
	f.launch = func(ctx context.Context, _ jobs.Request) error {
		mu.Lock()
		now++
		if most = max(most, now); now == atOnce && !isClosed(full) {
			close(full)
		}
		mu.Unlock()
		defer func() { mu.Lock(); now--; mu.Unlock() }()
		select {
		case <-full:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	code, b := e.do("POST", "/api/v1/instances/stop", e.token(RoleAdmin, nil, false), "{}")
	require.Equal(t, 200, code)
	assert.Len(t, jobResults(t, b), 3*atOnce+2)
	assert.Equal(t, atOnce, most)
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestEveryActionIsAudited(t *testing.T) {
	e, f := newControlEnv(t)
	f.states["beta"] = jobs.State{Server: "inactive"}
	tok := e.token(RoleAdmin, nil, true)
	do := func(method, path, body string) {
		t.Helper()
		_, _ = e.do(method, path, tok, body, "X-Dzo-Actor", "mara", "X-Dzo-Source", "bot")
	}
	check := func(instance, action, detail, result string, ok bool) {
		t.Helper()
		got := e.audited(instance)
		require.NotEmpty(t, got)
		a := got[0]
		assert.Equal(t, []any{instance, "server." + action, "t-admin:mara", "bot", ok}, []any{a.Instance, a.Action, a.Actor, a.Source, a.OK})
		assert.Contains(t, a.Detail, detail, action)
		assert.Contains(t, a.Result, result, action)
	}
	do("POST", alphaPath+"/restart", `{"minutes":3,"text":"Hi"}`)
	check("alpha", "restart", "3 minutes, lock 3, kick 2: Hi", "job-of-alpha", true)
	do("POST", alphaPath+"/stop", `{"now":true,"start_after_reboot":false}`)
	check("alpha", "stop", "0 minutes, lock 0, kick 0, stays down after a reboot", "job-of-alpha", true)
	do("POST", alphaPath+"/job/cancel", `{"id":"`+jobID+`"}`)
	check("alpha", "cancel", "", jobID, true)
	do("POST", "/api/v1/instances/beta/start", "")
	check("beta", "start", "", "job-of-beta", true)
	do("POST", "/api/v1/instances/start", "")
	check("beta", "start_all", "", "job-of-beta", true)
	do("PUT", "/api/v1/instances/beta/maintenance", `{"start_after_reboot":false}`)
	check("beta", "maintenance", "stays down after a reboot", "", true)
	do("POST", "/api/v1/instances/stop", `{"minutes":4}`)
	check("alpha", "stop_all", "4 minutes, lock 4, kick 2", "job-of-alpha", true)
	check("beta", "stop_all", "4 minutes", "job-of-beta", true)
	require.Len(t, e.audited(""), 8, "one entry for each server and action")

	// Refusals.
	do("POST", alphaPath+"/restart", `{"minutes":5,"lock":7,"text":"a\nb"}`)
	check("alpha", "restart", "5 minutes, lock 7, kick 2: a b", "minutes >= lock", false)
	do("POST", alphaPath+"/start", "")
	check("alpha", "start", "", "running already", false)
	// Of a countdown that is not known only what was given.
	f.states["alpha"] = jobs.State{Server: "active", AnnounceUnknown: true}
	for body, want := range map[string]string{
		`{}`: "", `{"minutes":5,"kick":0}`: "5 minutes, kick 0", `{"lock":2,"text":"a\u00fcb"}`: "lock 2: aüb",
	} {
		do("POST", alphaPath+"/restart", body)
		check("alpha", "restart", "", "is not known", false)
		assert.Equal(t, want, e.audited("alpha")[0].Detail)
	}
	do("POST", alphaPath+"/stop", `{"start_after_reboot":false}`)
	assert.Equal(t, "stays down after a reboot", e.audited("alpha")[0].Detail)
	do("POST", "/api/v1/instances/stop", `{"minutes":5}`)
	assert.Equal(t, "5 minutes", e.audited("alpha")[0].Detail)
	delete(f.states, "alpha")
	unknown := len(e.audited("")) - 10 // the entries of this part
	do("POST", alphaPath+"/job/cancel", `{}`)
	check("alpha", "cancel", "", "id", false)
	do("PUT", alphaPath+"/maintenance", `{}`)
	check("alpha", "maintenance", "", "start_after_reboot", false)
	f.launch = func(context.Context, jobs.Request) error { return busyWith() }
	f.cancel = func(context.Context) error { return jobs.ErrTooLate }
	f.markErr = ErrNotInMaintenance
	do("POST", alphaPath+"/stop", `{}`)
	check("alpha", "stop", "30 minutes", "announcing", false)
	do("POST", alphaPath+"/job/cancel", `{"id":"`+jobID+`"}`)
	check("alpha", "cancel", "", "too late", false)
	do("PUT", alphaPath+"/maintenance", `{"start_after_reboot":true}`)
	check("alpha", "maintenance", "starts again after a reboot", "not in maintenance", false)
	do("POST", "/api/v1/instances/stop", `{}`)
	check("alpha", "stop_all", "", "announcing", false)
	do("POST", "/api/v1/instances/stop", `{"minutes":-4}`)
	entries := e.audited("")
	assert.Equal(t, "server.stop_all", entries[0].Action)
	assert.Empty(t, entries[0].Instance, "no server was asked")
	assert.False(t, entries[0].OK)
	require.Len(t, entries, 18+unknown)
}

func TestControlIsRateLimited(t *testing.T) {
	e, f := newControlEnv(t)
	tok := e.token(RoleOperator, nil, false)
	codes := map[int]int{}
	for range perTargetPerMin + 1 {
		code, _ := e.do("POST", alphaPath+"/restart", tok, "{}")
		codes[code]++
	}
	assert.Equal(t, map[int]int{202: perTargetPerMin, 429: 1}, codes)
	assert.Len(t, f.launched(), perTargetPerMin)
	assert.Contains(t, e.audited("alpha")[0].Result, "rate limit")
}

func TestWithoutControl(t *testing.T) {
	e := newEnv(t)
	tok := e.token(RoleAdmin, nil, false)
	for _, r := range append(append(serverRoutes("alpha"), allRoutes...), controlRoute{"GET", alphaPath + "/restarts", ""},
		controlRoute{"GET", statePath, ""}, controlRoute{"POST", applyPath, ""}) {
		code, b := e.do(r.method, r.path, tok, r.body)
		assert.Equal(t, 503, code, r.path)
		assert.NotEmpty(t, errorText(t, b))
	}
}

// An operator of one server learns nothing about the others.
func TestAnOperatorDoesNotLearnOfOtherServers(t *testing.T) {
	e, _ := newControlEnv(t)
	tok := e.token(RoleOperator, []string{"alpha"}, false)
	for _, r := range append(append(serverRoutes("alpha"), allRoutes...), controlRoute{"GET", alphaPath + "/restarts", ""}) {
		_, b := e.do(r.method, r.path, tok, r.body)
		assert.NotContains(t, string(b), "beta", r.path)
	}
	_, known := e.do("POST", "/api/v1/instances/beta/stop", tok, "{}")
	_, unknown := e.do("POST", "/api/v1/instances/gone/stop", tok, "{}")
	assert.Equal(t, strings.ReplaceAll(string(known), "beta", "gone"), string(unknown), "a server without a grant looks like none")
}

// A stop can wait long for the job that runs. The client gets an honest answer in time, and the stop goes on.
func TestALongLaunchGoesOnBesideItsRequest(t *testing.T) {
	e, f := newControlEnv(t)
	e.srv.controlWait = 20 * time.Millisecond
	release := make(chan error)
	f.launch = func(ctx context.Context, r jobs.Request) error {
		if r.Instance == "beta" {
			return nil
		}
		select {
		case err := <-release:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var logs lines
	e.srv.Logf = func(f string, a ...any) { logs.add(fmt.Sprintf(f, a...)) }
	tok := e.token(RoleAdmin, nil, false)
	code, b := e.do("POST", alphaPath+"/stop", tok, "{}")
	assert.Equal(t, 202, code)
	assert.Equal(t, JobResult{Instance: "alpha", Pending: true}, jobResult(t, b))
	assert.Contains(t, logs.text(), "server.stop of alpha by t-admin", "a crash of dzo serve must not leave nothing")
	assert.Empty(t, e.audited("alpha"), "the result is not known yet")
	send(t, release, nil)
	require.Eventually(t, func() bool { return len(e.audited("alpha")) == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.True(t, e.audited("alpha")[0].OK)
	assert.Empty(t, f.notLaunched())

	e.srv.controlWait = time.Second
	code, b = e.do("POST", "/api/v1/instances/stop", tok, "{}")
	assert.Equal(t, 200, code)
	assert.Equal(t, []JobResult{{Instance: "alpha", Pending: true}, {Instance: "beta", JobID: "job-of-beta"}}, jobResults(t, b))
	send(t, release, busyWith())
	require.Eventually(t, func() bool { return len(e.audited("alpha")) == 2 }, 10*time.Second, 5*time.Millisecond)
	assert.Contains(t, e.audited("alpha")[0].Result, "announcing")
	// The client does not know it, and the audit log is for admins.
	require.Eventually(t, func() bool { return len(f.notLaunched()) == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, "stop alpha by t-admin: a restart of alpha is running (announcing, manual by mara)", f.notLaunched()[0])
	assert.Contains(t, logs.text(), "announcing")
}

// An error that the client got is not in the history: nothing happened to the server.
func TestAnAnsweredErrorIsNotInTheHistory(t *testing.T) {
	e, f := newControlEnv(t)
	f.launch = func(context.Context, jobs.Request) error { return busyWith() }
	code, _ := e.do("POST", alphaPath+"/stop", e.token(RoleOperator, nil, false), "{}")
	assert.Equal(t, 409, code)
	assert.Empty(t, f.notLaunched())
}

// lines collects log lines.
type lines struct {
	mu sync.Mutex
	l  []string
}

func (l *lines) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.l = append(l.l, s)
}

func (l *lines) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.l, "\n")
}

func send(t *testing.T, to chan<- error, err error) {
	t.Helper()
	select {
	case to <- err:
	case <-time.After(10 * time.Second):
		require.FailNow(t, "nothing waits for it")
	}
}

func TestAClientThatGoesDoesNotWithdrawAStop(t *testing.T) {
	e, f := newControlEnv(t)
	begun, release := make(chan struct{}), make(chan struct{})
	f.launch = func(ctx context.Context, _ jobs.Request) error {
		close(begun)
		select {
		case <-release:
			return ctx.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, "POST", e.ts.URL+alphaPath+"/stop", strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+e.token(RoleOperator, nil, false))
	done := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		done <- err
	}()
	<-begun
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	e.ts.Close() // waits until the handler has ended, so that it has seen the end of the client
	close(release)
	require.Eventually(t, func() bool { return len(e.audited("alpha")) == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.True(t, e.audited("alpha")[0].OK, e.audited("alpha")[0].Result)
}

// The end of dzo serve ends the launches, so that each takes its request back or says that it came too late.
func TestCloseEndsTheLaunches(t *testing.T) {
	e, f := newControlEnv(t)
	e.srv.controlWait = time.Millisecond
	f.launch = func(ctx context.Context, _ jobs.Request) error {
		<-ctx.Done()
		return ctx.Err()
	}
	tok := e.token(RoleOperator, nil, false)
	code, _ := e.do("POST", alphaPath+"/stop", tok, "{}")
	require.Equal(t, 202, code)
	e.srv.Close()
	got := e.audited("alpha")
	require.Len(t, got, 1, "Close waits for them")
	assert.False(t, got[0].OK)
	f.launched()
	code, _ = e.do("POST", alphaPath+"/stop", tok, "{}")
	assert.Equal(t, 503, code)
	assert.Empty(t, f.launched())
	e.srv.Close() // again is no error
}

// At the end of dzo serve an open request gets the result, and not "it goes on".
func TestTheEndOfServeIsNotPending(t *testing.T) {
	for name, c := range map[string]struct {
		launch func(ctx context.Context, answered <-chan struct{}) error
		code   int
		text   string
	}{
		"taken back": {func(ctx context.Context, _ <-chan struct{}) error {
			<-ctx.Done()
			return fmt.Errorf("jobs: %w", ctx.Err())
		}, 503, "dzo serve is shutting down, the request was taken back"},
		"too late to take it back": {func(ctx context.Context, _ <-chan struct{}) error {
			<-ctx.Done()
			return nil
		}, 202, ""},
		"not known": {func(ctx context.Context, answered <-chan struct{}) error {
			<-answered
			return ctx.Err()
		}, 503, "it is not known"},
		"the lock was held": {func(ctx context.Context, _ <-chan struct{}) error {
			<-ctx.Done()
			return &jobs.UnknownError{Kind: jobs.KindStop, Err: ctx.Err(), Why: errors.New("no lock")}
		}, 503, "it is not known"},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newControlEnv(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			e.srv.EndWith(ctx)
			if name == "not known" {
				e.srv.endWait = 20 * time.Millisecond
			}
			begun, answered := make(chan struct{}), make(chan struct{})
			f.launch = func(ctx context.Context, _ jobs.Request) error {
				close(begun)
				return c.launch(ctx, answered)
			}
			tok := e.token(RoleOperator, nil, false)
			go func() {
				<-begun
				stop()
			}()
			code, b := e.do("POST", alphaPath+"/stop", tok, "{}")
			close(answered)
			assert.Equal(t, c.code, code, string(b))
			assert.NotContains(t, string(b), "pending")
			if c.text != "" {
				assert.Contains(t, errorText(t, b), c.text)
			}
			e.srv.Close()
			assert.Len(t, e.audited("alpha"), 1)
		})
	}
}

// Whoever names servers in the body means these, and not all of them.
func TestStartRefusesABody(t *testing.T) {
	e, f := newControlEnv(t)
	f.states["alpha"], f.states["beta"] = jobs.State{Server: "inactive"}, jobs.State{Server: "inactive"}
	tok := e.token(RoleAdmin, nil, false)
	for path, ok := range map[string]int{"/api/v1/instances/start": 200, alphaPath + "/start": 202} {
		for _, body := range []string{`{"instances":["beta"]}`, `["beta"]`, `"beta"`, `x`} {
			code, b := e.do("POST", path, tok, body)
			assert.Equal(t, 400, code, "%s %s: %s", path, body, b)
		}
		assert.Empty(t, f.launched())
		for _, body := range []string{``, `{}`} {
			code, b := e.do("POST", path, tok, body)
			assert.Equal(t, ok, code, "%s %s: %s", path, body, b)
		}
		assert.NotEmpty(t, f.launched())
	}
}
