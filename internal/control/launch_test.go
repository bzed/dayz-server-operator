// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// asked makes systemctl answer for each unit that it is asked about: what unit wrote, or that it is not there.
func asked(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.write("systemctl", `#!/bin/sh
for u do
	case $u in
	dzo-*) cat `+e.dir+`/unit/$u 2>/dev/null || printf 'Id=%s\nLoadState=not-found\nActiveState=inactive\n' "$u"; echo ;;
	esac
done
`)
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemctl"), 0o755))
	return e
}

func (e *env) unit(name, state, id string) {
	e.write("unit/"+name, "Id="+name+"\nLoadState=loaded\nActiveState="+state+"\nExecStart={ argv[]=/usr/bin/dzo instance job x "+id+" ; }\n")
}

func TestLaunchPassesTheRequestToTheLauncher(t *testing.T) {
	e := asked(t)
	e.write("systemd-run", `#!/bin/sh
echo "$@" > `+e.dir+`/args
while [ "$1" != job ]; do shift; done
echo "{\"id\":\"$3\",\"phase\":\"done\"}" > `+e.store.Dir+`/jobs/$2.json
`)
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemd-run"), 0o755))
	e.c.launcher.SystemdRun = filepath.Join(e.dir, "systemd-run")
	r := jobs.Request{Instance: "x", Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "mara", Timeline: jobs.Timeline{Text: "${HOME}"}}
	id, err := e.c.Launch(t.Context(), r)
	require.NoError(t, err)
	got, err := e.store.PeekRequest(id)
	require.NoError(t, err)
	assert.Equal(t, "mara", got.Actor)
	args, err := os.ReadFile(filepath.Join(e.dir, "args"))
	require.NoError(t, err)
	assert.Contains(t, string(args), "instance job x "+id)
	assert.NotContains(t, string(args), "HOME")

	r.Instance = "nope"
	_, err = e.c.Launch(t.Context(), r)
	require.ErrorContains(t, err, "nope", "a stop would mark it as in maintenance")
}

func TestCancelNeedsTheIDOfTheRunningJob(t *testing.T) {
	e := asked(t)
	rec := e.countdown("x")
	_, err := e.c.Cancel(t.Context(), "x", rec.ID, "mara")
	require.ErrorIs(t, err, jobs.ErrNoJob)
	e.save(rec)
	e.unit("dzo-job@x.service", "active", rec.LaunchID)
	_, err = e.c.Cancel(t.Context(), "x", "ffffffffffffffff", "mara")
	require.ErrorIs(t, err, jobs.ErrStaleJob)
	_, err = e.c.Cancel(t.Context(), "x", "", "mara")
	require.ErrorIs(t, err, jobs.ErrStaleJob, "no id is not any job")
	got, err := e.c.Cancel(t.Context(), "x", rec.ID, "mara")
	require.NoError(t, err)
	assert.Equal(t, rec.ID, got.ID)
	ctl, ok := e.store.PeekControl("x", rec.ID)
	require.True(t, ok)
	assert.Equal(t, "mara", ctl.By)
}

func TestSetStartAfterReboot(t *testing.T) {
	e := asked(t)
	ctx := t.Context()
	require.ErrorIs(t, e.c.SetStartAfterReboot(ctx, "x", true), api.ErrNotInMaintenance)
	require.ErrorContains(t, e.c.SetStartAfterReboot(ctx, "nope", true), "nope")
	mark := jobs.Mark{Since: e.now().UTC(), By: "mara", Message: "Bye", BootID: "the-boot", StartAfterReboot: true}
	require.NoError(t, e.store.SetMark("x", mark))
	require.NoError(t, e.c.SetStartAfterReboot(ctx, "x", false))
	got, _, err := e.store.Mark("x")
	require.NoError(t, err)
	mark.StartAfterReboot = false
	assert.Equal(t, mark, got, "the rest stays")

	// The mark of a server that runs is void.
	for _, state := range []string{"active", "activating", "reloading"} {
		e.unit("dzo-x.service", state, "")
		require.ErrorIs(t, e.c.SetStartAfterReboot(ctx, "x", true), api.ErrNotInMaintenance, state)
	}
	e.unit("dzo-x.service", "inactive", "")

	// A start removes the mark. Written back beside it, it would keep the server down.
	rec := e.countdown("x")
	rec.Kind, rec.Phase = jobs.KindStart, jobs.PhaseDeploying
	e.save(rec)
	e.unit("dzo-job@x.service", "active", rec.LaunchID)
	var busy *jobs.BusyError
	require.ErrorAs(t, e.c.SetStartAfterReboot(ctx, "x", true), &busy)
	rec.Kind, rec.Phase = jobs.KindStop, jobs.PhaseDone
	e.save(rec) // its unit goes in a moment
	require.NoError(t, e.c.SetStartAfterReboot(ctx, "x", true))

	unlock, err := e.store.Lock("x")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- e.c.SetStartAfterReboot(ctx, "x", false) }()
	select {
	case <-done:
		require.FailNow(t, "it does not wait for the lock")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	require.NoError(t, <-done)

	e.write("systemctl", "#!/bin/sh\nexit 1\n")
	require.Error(t, e.c.SetStartAfterReboot(ctx, "x", true), "it is not known whether a job runs")
}

func TestHistoryIsNewestFirst(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"1", "2", "3"} {
		require.NoError(t, e.store.Append("x", jobs.Entry{ID: id}))
	}
	h, err := e.c.History("x", 2)
	require.NoError(t, err)
	require.Len(t, h, 2)
	assert.Equal(t, "3", h[0].ID)
}

// A restart takes its countdown from State. It must be the one of the answer that has no error.
func TestTheCountdownBelongsToTheError(t *testing.T) {
	e := newEnv(t)
	e.server("x", 2302)
	b, err := os.ReadFile(filepath.Join(e.dir, "site/instances/x/instance.yaml"))
	require.NoError(t, err)
	e.write("site/instances/x/instance.yaml", string(b)+"overlays: [late]\n")
	e.reload()
	st, err := e.c.State(t.Context(), "x")
	require.Error(t, err)
	assert.True(t, st.AnnounceUnknown)
	assert.Zero(t, st.Announce)
	stop := e.watch()
	e.until("x", func(s jobs.State) bool { return s.AnnounceUnknown }, "the status says so")

	require.NoError(t, os.MkdirAll(filepath.Join(e.dir, "site/overlays/late"), 0o750))
	st, err = e.c.State(t.Context(), "x")
	require.NoError(t, err)
	assert.False(t, st.AnnounceUnknown)
	assert.Equal(t, 30, st.Announce.Minutes)
	e.forward(2 * askEvery) // Watch asks again
	e.until("x", func(s jobs.State) bool { return !s.AnnounceUnknown && s.Announce.Minutes == 30 }, "and the status too")
	stop()

	// Once known it stays so, until the site is loaded again.
	require.NoError(t, os.Remove(filepath.Join(e.dir, "site/overlays/late")))
	e.mod("g3")
	st, err = e.c.State(t.Context(), "x")
	require.Error(t, err)
	assert.False(t, st.AnnounceUnknown)
	assert.Equal(t, 30, st.Announce.Minutes)
}

func TestAFailedLaunchIsInTheHistory(t *testing.T) {
	e := newEnv(t)
	r := jobs.Request{Instance: "x", Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "mara", Source: "web"}
	require.NoError(t, e.c.NotLaunched(r, "systemd did not answer"))
	st, err := e.c.State(t.Context(), "x")
	require.NoError(t, err)
	require.NotNil(t, st.Last)
	st.Last.Time = time.Time{}
	assert.Equal(t, jobs.Entry{
		Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "mara", Source: "web", Result: jobs.PhaseFailed, Error: "systemd did not answer",
	}, *st.Last)
	r.Instance = "nope"
	require.Error(t, e.c.NotLaunched(r, "x"))
}
