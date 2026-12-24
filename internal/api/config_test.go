// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const (
	statePath = "/api/v1/config/state"
	applyPath = "/api/v1/config/apply"
)

func configResult(t *testing.T, b []byte) ConfigState {
	t.Helper()
	var s ConfigState
	require.NoError(t, json.Unmarshal(b, &s), string(b))
	return s
}

// changedConfig has changes and errors of alpha, of beta and of the whole site.
func changedConfig() ConfigState {
	return ConfigState{
		Changed: []string{"dzo-restart-alpha.timer", "instances/beta/instance.yaml", "overlays/for-beta/x.xml"},
		Error:   "alpha: /srv/dayz is bad\nbeta: broken\nport of alpha and beta",
		Last:    &ApplyResult{Time: time.Unix(1e9, 0).UTC(), Output: "removed /srv/dzo-beta.container", Actor: "mara"},
		Files: []Scoped{
			{"alpha", "dzo-restart-alpha.timer"}, {"beta", "instances/beta/instance.yaml"}, {"", "overlays/for-beta/x.xml"},
		},
		Errors:   []Scoped{{"alpha", "alpha: /srv/dayz is bad"}, {"beta", "beta: broken"}, {"", "port of alpha and beta"}},
		Announce: jobs.Timeline{Minutes: 5, Text: "Bye"},
	}
}

func TestConfigRoutes(t *testing.T) {
	e, f := newControlEnv(t)
	f.config = changedConfig()
	get := func(role Role, instances ...string) (ConfigState, string) {
		t.Helper()
		code, b := e.do("GET", statePath, e.token(role, instances, false), "")
		require.Equal(t, 200, code, string(b))
		return configResult(t, b), string(b)
	}
	for _, role := range []Role{RoleOperator, RoleAdmin} {
		s, _ := get(role)
		want := changedConfig()
		want.Files, want.Errors = nil, nil
		assert.Equal(t, want, s, "%s of all servers", role)
	}

	assert.True(t, f.limited, "a look at a slow disk ends")

	s, body := get(RoleViewer)
	assert.Equal(t, f.config.Changed, s.Changed)
	assert.False(t, s.More)
	assert.Equal(t, configError, s.Error)
	assert.Equal(t, ApplyResult{Time: f.config.Last.Time, Actor: "an admin"}, *s.Last)
	assert.Equal(t, jobs.Timeline{Minutes: 5}, s.Announce)
	assert.NotContains(t, body, "/srv")

	s, body = get(RoleViewer, "alpha")
	assert.Equal(t, []string{"dzo-restart-alpha.timer"}, s.Changed)
	assert.True(t, s.More)
	assert.Equal(t, configError, s.Error)
	assert.Empty(t, s.Last.Output)
	for _, secret := range []string{"beta", "mara", "/srv", "Bye"} {
		assert.NotContains(t, body, secret)
	}
	for _, role := range []Role{RoleOperator, RoleAdmin} {
		s, body = get(role, "alpha")
		assert.Equal(t, "alpha: /srv/dayz is bad\n"+configError, s.Error)
		assert.NotContains(t, body, "beta")
		assert.NotContains(t, body, "mara")
	}
	// Every present server by name is not all of them.
	s, _ = get(RoleOperator, "alpha", "beta")
	assert.Equal(t, []string{"dzo-restart-alpha.timer", "instances/beta/instance.yaml"}, s.Changed)
	assert.True(t, s.More)
	assert.Equal(t, "alpha: /srv/dayz is bad\nbeta: broken\n"+configError, s.Error)

	// Only the errors of others, and only their files.
	f.config.Files, f.config.Errors = f.config.Files[1:], f.config.Errors[1:]
	f.config.Changed = f.config.Changed[1:]
	s, body = get(RoleOperator, "alpha")
	assert.Equal(t, configError, s.Error)
	assert.Contains(t, body, `"changed":[]`)
	assert.True(t, s.More)
	assert.Equal(t, "mara", f.config.Last.Actor, "the state of Control stays")

	f.config = ConfigState{}
	s, body = get(RoleViewer, "alpha")
	assert.Contains(t, body, `"changed":[]`)
	assert.False(t, s.More)
	assert.Empty(t, s.Error)
	assert.Nil(t, s.Last)

	for i := range maxChanged + 1 {
		f.config.Changed = append(f.config.Changed, fmt.Sprint(i))
	}
	s, _ = get(RoleAdmin)
	assert.Len(t, s.Changed, maxChanged)
	assert.True(t, s.More)

	code, _ := e.do("GET", statePath, e.token(RoleDetector, nil, false), "")
	assert.Equal(t, 403, code)
	code, _ = e.do("GET", statePath, "", "")
	assert.Equal(t, 401, code)
	f.configErr = context.Canceled
	code, _ = e.do("GET", statePath, e.token(RoleViewer, nil, false), "")
	assert.Equal(t, 503, code)
}

// A person may have another role on each server.
func TestConfigStateOfAPerson(t *testing.T) {
	w := newWebEnv(t)
	f := &fakeControl{states: map[string]jobs.State{}, config: changedConfig()}
	w.srv.Control = f
	tok := w.webToken(RoleAdmin)
	person := w.login(steamA, g("alpha", RoleViewer), g("beta", RoleOperator))
	code, b := w.as("GET", statePath, tok, person, "")
	require.Equal(t, 200, code)
	s := configResult(t, b)
	assert.Equal(t, []string{"dzo-restart-alpha.timer", "instances/beta/instance.yaml"}, s.Changed)
	assert.Equal(t, "beta: broken\n"+configError, s.Error)
	code, _ = w.as("POST", applyPath, tok, w.login(steamB, g("alpha", RoleAdmin), g("beta", RoleAdmin)), "")
	assert.Equal(t, 403, code)
	assert.Empty(t, f.applied)
	code, _ = w.as("POST", applyPath, tok, w.login(steamC, g("*", RoleAdmin)), "", "X-Dzo-Source", "web")
	assert.Equal(t, 202, code)
	assert.Equal(t, []string{"web:" + steamC}, f.applied)
}

// The person who applied last has a name, for operators of all servers. The others learn no more than before.
func TestConfigStateNamesWhoApplied(t *testing.T) {
	w := newWebEnv(t)
	f := &fakeControl{states: map[string]jobs.State{}, config: changedConfig()}
	f.config.Last.Actor = "web:" + steamA
	w.srv.Control = f
	tok := w.webToken(RoleAdmin)
	w.login(steamA, g("alpha", RoleViewer))
	for want, person := range map[string]string{
		"P1": w.login(steamB, g("*", RoleOperator)), "an admin": w.login(steamC, g("*", RoleViewer), g("alpha", RoleAdmin)),
	} {
		code, b := w.as("GET", statePath, tok, person, "")
		require.Equal(t, 200, code)
		assert.Equal(t, want, configResult(t, b).Last.Actor)
		assert.NotContains(t, string(b), steamA)
		assert.Equal(t, want == "P1", strings.Contains(string(b), "P1"))
	}
	assert.Equal(t, "web:"+steamA, f.config.Last.Actor, "the state of Control stays")
}

func TestApplyRoute(t *testing.T) {
	e, f := newControlEnv(t)
	for name, tok := range map[string]string{
		"viewer": e.token(RoleViewer, nil, false), "operator": e.token(RoleOperator, nil, false),
		"admin of every present server": e.token(RoleAdmin, []string{"alpha", "beta"}, false),
	} {
		code, _ := e.do("POST", applyPath, tok, "")
		assert.Equal(t, 403, code, name)
	}
	assert.Empty(t, f.applied)
	tok := e.token(RoleAdmin, nil, false)
	last := func() (string, string, bool) {
		a := e.audited("")[0]
		assert.Equal(t, "t-admin", a.Actor)
		assert.Empty(t, a.Instance)
		return a.Action, a.Result, a.OK
	}
	code, b := e.do("POST", applyPath, tok, "")
	assert.Equal(t, 202, code)
	assert.JSONEq(t, `{"applying":true}`, string(b))
	assert.Equal(t, []string{"t-admin"}, f.applied)
	action, _, ok := last()
	assert.Equal(t, "config.apply", action)
	assert.True(t, ok)

	code, _ = e.do("POST", applyPath, tok, `{"instance":"alpha"}`)
	assert.Equal(t, 400, code, "it applies everything")
	for _, c := range []struct {
		err  error
		code int
		text string
	}{
		{ErrApplying, 409, "is being applied already"},
		{&ConfigError{Text: "alpha: bad\nbeta: bad"}, 409, "alpha: bad beta: bad"},
		{errors.New("systemd-run: no bus"), 502, "no bus"},
	} {
		f.applyErr = c.err
		code, b := e.do("POST", applyPath, tok, "")
		assert.Equal(t, c.code, code)
		assert.Contains(t, errorText(t, b), c.text)
		_, result, ok := last()
		assert.False(t, ok)
		assert.Contains(t, result, c.text)
	}
	_, text := controlError(&ConfigError{Text: "beta"}, RoleViewer)
	assert.Equal(t, configError, text)

	codes := map[int]bool{}
	for range perTargetPerMin {
		code, _ := e.do("POST", applyPath, tok, "")
		codes[code] = true
	}
	assert.True(t, codes[429])
	assert.True(t, strings.HasPrefix(e.audited("")[0].Result, "rate limit"))
}
