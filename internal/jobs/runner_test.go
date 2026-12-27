// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
)

var errBoom = errors.New("boom")

func TestRestartRunsThroughAllPhases(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true })
	r := b.run(id)

	assert.Equal(t, []jobs.Phase{
		jobs.PhaseChecking, jobs.PhaseAnnouncing, jobs.PhaseLocked, jobs.PhaseKicked, jobs.PhaseStopping,
		jobs.PhaseDeploying, jobs.PhaseStarting, jobs.PhaseDone,
	}, b.phases)
	assert.Equal(t, []string{"check", "stop", "down", "start"}, b.did())
	assert.Contains(t, b.said(), "#lock")
	assert.Contains(t, b.said(), "#kick -1")
	assert.NotContains(t, b.said(), "#unlock")
	assert.Equal(t, r.DownAt.Add(-2*time.Minute), r.LockAt)
	assert.Equal(t, r.DownAt.Add(-time.Minute), r.KickAt)
	assert.Equal(t, "boot", r.BootID)
	assert.False(t, r.Began.IsZero())
	assert.Empty(t, r.Error+r.Note+r.EndedBy)
	assert.False(t, b.marked())
	_, err := b.store.PeekRequest(id)
	require.Error(t, err, "the request is taken")

	h := b.history()
	require.Len(t, h, 1)
	assert.GreaterOrEqual(t, h[0].Seconds, 4*60)
	h[0].Seconds, h[0].Time = 0, time.Time{}
	assert.Equal(t, jobs.Entry{ID: id, Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna", Source: "cli", Result: jobs.PhaseDone}, h[0])
}

func TestRestartOfAServerThatIsDown(t *testing.T) {
	for _, check := range []bool{false, true} {
		b := newBench(t)
		b.setState("failed")
		b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = check }))
		want := []jobs.Phase{jobs.PhaseStopping, jobs.PhaseDeploying, jobs.PhaseStarting, jobs.PhaseDone}
		if check {
			want = append([]jobs.Phase{jobs.PhaseChecking}, want...)
		}
		assert.Equal(t, want, b.phases)
		assert.Empty(t, b.said())
		assert.Empty(t, b.sent(notify.KindRestartStarted), "there was no countdown")
	}
}

func TestRestartWithoutRCon(t *testing.T) {
	b := newBench(t)
	b.dial = func(context.Context) (instance.Commander, error) { return nil, errBoom }
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, "RCon was not reachable, no announcement", r.Note)
	// Not equal to at: the fake clock moves on when a step that does nothing gets its turn late.
	assert.Less(t, b.entered[jobs.PhaseStopping].Sub(at), 4*time.Minute, "without the countdown")
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
}

func TestStopWritesTheMarkAfterTheStop(t *testing.T) {
	b := newBench(t)
	b.onStop = func(context.Context) error {
		assert.False(t, b.marked())
		return nil
	}
	r := b.run(b.ask(jobs.KindStop, func(r *jobs.Request) { r.Text = "disk" }))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, []string{"stop"}, b.did())
	assert.Contains(t, b.said(), "shutdown", "the players hear that the server does not come back")
	assert.NotContains(t, b.said(), "restart")
	m, found, err := b.store.Mark("x")
	require.NoError(t, err)
	require.True(t, found)
	assert.False(t, m.Since.IsZero())
	m.Since = time.Time{}
	assert.Equal(t, jobs.Mark{By: "anna", Message: "disk", BootID: "boot", StartAfterReboot: true}, m)
	assert.Len(t, b.history(), 1)
}

// A stop of all servers also stops those that somebody has stopped before, for a reason of their own.
func TestAStopThatKeepsTheMark(t *testing.T) {
	old := jobs.Mark{Since: at.Add(-48 * time.Hour), By: "bob", Message: "disk", BootID: "last boot", StartAfterReboot: true}
	for _, tc := range []struct {
		name            string
		state           string
		old, keep, stop bool // start_after_reboot of the mark, KeepMark, start_after_reboot of the stop
		start           bool // start_after_reboot after it
		fresh           bool // a mark of its own
	}{
		{name: "both start", state: "inactive", old: true, keep: true, stop: true, start: true},
		{name: "the mark stays down", state: "inactive", keep: true, stop: true},
		{name: "the stop stays down", state: "failed", old: true, keep: true},
		{name: "neither starts", state: "inactive", keep: true},
		{name: "a start of systemd waits", state: instance.StateQueued, keep: true, stop: true},
		{name: "a stop of this server", state: "inactive", stop: true, start: true, fresh: true},
		{name: "a stop of this server, to stay down", state: "inactive", old: true, fresh: true},
		// The mark is void then, only the watchdog did not come to it yet.
		{name: "the server runs", state: "active", keep: true, stop: true, start: true, fresh: true},
		{name: "the server starts", state: "activating", keep: true, stop: true, start: true, fresh: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBench(t)
			b.setState(tc.state)
			m := old
			m.StartAfterReboot = tc.old
			require.NoError(t, b.store.SetMark("x", m))
			r := b.run(b.ask(jobs.KindStop, func(r *jobs.Request) {
				r.KeepMark, r.StartAfterReboot, r.Timeline = tc.keep, tc.stop, jobs.Timeline{Text: "all"}
			}))
			assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
			got, found, err := b.store.Mark("x")
			require.NoError(t, err)
			require.True(t, found)
			want := m
			if tc.fresh {
				want.Since, want.By, want.Message = got.Since, "anna", "all"
				assert.True(t, got.Since.After(m.Since))
			}
			// The boot is this one: a reboot before the stop must not start the server after it.
			want.BootID, want.StartAfterReboot = "boot", tc.start
			assert.Equal(t, want, got)
		})
	}
	t.Run("no mark", func(t *testing.T) {
		b := newBench(t)
		b.run(b.ask(jobs.KindStop, func(r *jobs.Request) { r.KeepMark = true }))
		m, _, err := b.store.Mark("x")
		require.NoError(t, err)
		assert.Equal(t, "anna", m.By)
		assert.True(t, m.StartAfterReboot)
	})
	t.Run("a mark that cannot be read", func(t *testing.T) {
		b := newBench(t)
		b.setState("inactive")
		require.NoError(t, b.store.SetMark("x", jobs.Mark{}))
		require.NoError(t, os.WriteFile(b.store.MarkPath("x"), []byte("{"), 0o600))
		b.run(b.ask(jobs.KindStop, func(r *jobs.Request) { r.KeepMark = true }))
		m, _, err := b.store.Mark("x")
		require.NoError(t, err)
		assert.Equal(t, "anna", m.By)
		assert.False(t, m.StartAfterReboot, "it may have been one that stays down")
	})
	t.Run("a mark that cannot be changed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes everywhere")
		}
		b := newBench(t)
		b.setState("inactive")
		require.NoError(t, b.store.SetMark("x", old))
		dir := filepath.Dir(b.store.MarkPath("x"))
		require.NoError(t, os.Chmod(dir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // so that it can be removed
		r := b.run(b.ask(jobs.KindStop, func(r *jobs.Request) { r.KeepMark, r.StartAfterReboot = true, false }))
		assert.Contains(t, r.Note, "is in maintenance, but its mark was not changed")
		assert.Len(t, b.sent(notify.KindJobFailed), 1)
	})
	t.Run("a crash after the mark", func(t *testing.T) {
		b := newBench(t)
		b.setState("inactive")
		m := old
		m.StartAfterReboot = false
		require.NoError(t, b.store.SetMark("x", m))
		b.run(b.has(jobs.KindStop, jobs.PhaseStopping, func(r *jobs.Record) { r.KeepMark = true }))
		got, _, err := b.store.Mark("x")
		require.NoError(t, err)
		assert.Equal(t, "bob", got.By)
		assert.False(t, got.StartAfterReboot)
	})
	t.Run("beside a stop that counts down", func(t *testing.T) {
		b := newBench(t)
		id := b.ask(jobs.KindStop, func(r *jobs.Request) { r.StartAfterReboot = false })
		b.at[jobs.PhaseAnnouncing] = func() {
			stop := jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindStop, Reason: jobs.ReasonManual, StartAfterReboot: true, KeepMark: true}
			require.NoError(t, b.store.PutControl("x", jobs.Control{JobID: id, Stop: &stop}))
		}
		b.run(id)
		m, _, err := b.store.Mark("x")
		require.NoError(t, err)
		assert.False(t, m.StartAfterReboot, "the first one was to stay down")
	})
}

func TestStopThatCannotWriteTheMarkSaysSo(t *testing.T) {
	b := newBench(t)
	require.NoError(t, os.MkdirAll(b.store.Dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(b.store.Dir, "maintenance"), nil, 0o600))
	r := b.run(b.ask(jobs.KindStop, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Contains(t, r.Note, "not marked")
	alerts := b.sent(notify.KindJobFailed)
	require.Len(t, alerts, 1, "the next scheduled restart starts it")
	assert.Equal(t, "stop of x", alerts[0].Data["Job"])
	assert.Contains(t, alerts[0].Data["Error"], "the server is not marked as in maintenance: ")
	assert.Equal(t, jobs.PhaseDone, b.history()[0].Result)

	// A process that died after its last write leaves it to the next one.
	require.NoError(t, os.RemoveAll(filepath.Join(b.store.Dir, "restarts")))
	b.events = nil
	b.run(r.ID)
	assert.Len(t, b.sent(notify.KindJobFailed), 1)
	b.run(r.ID)
	assert.Len(t, b.sent(notify.KindJobFailed), 1, "once")
}

// The log has the path. The record and the alert do not: people without access to the host read them.
func TestTheMarkIsNotWrittenBecauseOfTheHost(t *testing.T) {
	b := newBench(t)
	dir := filepath.Join(b.store.Dir, "maintenance")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.Chmod(dir, 0o500))                          //nolint:gosec // a directory
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })                    //nolint:gosec // as above
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil { //nolint:gosec // below t.TempDir
		_ = f.Close()
		t.Skip("root may write everywhere")
	}
	r := b.run(b.ask(jobs.KindStop, nil))
	const want = "the server is not marked as in maintenance: the host has an error: permission denied"
	assert.Equal(t, want, r.Note)
	alerts := b.sent(notify.KindJobFailed)
	require.Len(t, alerts, 1)
	assert.Equal(t, want, alerts[0].Data["Error"])
	assert.Contains(t, strings.Join(b.logged, "\n"), "maintenance/.tmp-")
}

func TestStartInstallsUpdatesAndClearsTheMark(t *testing.T) { // F16
	b := newBench(t)
	b.setState("inactive")
	require.NoError(t, b.store.SetMark("x", jobs.Mark{By: "bob"}))
	b.onStart = func(context.Context) error {
		assert.False(t, b.marked(), "systemd does not start a server with a mark")
		return nil
	}
	b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
		return []string{"VPP"}, nil
	}
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, []string{"VPP"}, r.Installed)
	assert.Equal(t, []string{"VPP"}, b.history()[0].Mods)
	assert.Equal(t, []string{"down", "start"}, b.did())
	assert.Empty(t, b.said())
}

func TestStartOfARunningServer(t *testing.T) {
	for _, state := range []string{"active", "reloading"} {
		b := newBench(t)
		b.setState(state)
		require.NoError(t, b.store.Append("x", jobs.Entry{ID: "old", Kind: jobs.KindRestart, Result: jobs.PhaseCancelled}))
		require.NoError(t, b.store.SetMark("x", jobs.Mark{}))
		r := b.run(b.ask(jobs.KindStart, func(r *jobs.Request) { r.Check = true }))
		assert.Equal(t, jobs.PhaseDone, r.Phase)
		assert.Equal(t, "was already running", r.Note)
		assert.Empty(t, b.did())
		assert.Empty(t, b.said())
		assert.False(t, b.marked(), "a mark on a running server is void")
		b.run(r.ID)
		assert.Len(t, b.history(), 1, "nothing was restarted: no entry, also not from a second process")
		held, _ := jobs.Held(b.history())
		assert.True(t, held)
	}
}

// systemd skips the start of a server that has a mark, and reports success.
func TestStartThatSystemdSkippedFails(t *testing.T) {
	b := newBench(t)
	b.setState("inactive")
	b.runner.Server = skippingServer{fakeServer{b}}
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "inactive after the start")
}

type skippingServer struct{ fakeServer }

func (skippingServer) Start(context.Context, string) error { return nil }

// systemd counts the starts that somebody asked for like those after a crash (restart_limit).
func TestAJobResetsTheStartCounter(t *testing.T) {
	b := newBench(t)
	b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
	assert.Equal(t, []int{2}, b.acked, "once, right before the start")

	b = newBench(t)
	b.run(b.ask(jobs.KindStop, nil))
	assert.Empty(t, b.acked)

	b = newBench(t)
	b.run(b.ask(jobs.KindStart, nil))
	assert.Empty(t, b.acked, "it runs already")

	b = newBench(t) // the process died in the start: whether the reset came before that is not known
	b.setState("inactive")
	id := b.has(jobs.KindStart, jobs.PhaseStarting, nil)
	b.run(id)
	assert.Equal(t, []int{0}, b.acked)

	t.Run("without success", func(t *testing.T) {
		for _, hangs := range []bool{false, true} {
			b := newBench(t)
			b.runner.StateTimeout = time.Millisecond
			b.onAck = func(ctx context.Context) error {
				if hangs {
					<-ctx.Done()
					return ctx.Err()
				}
				return errBoom
			}
			r := b.run(b.ask(jobs.KindRestart, nil))
			assert.Equal(t, jobs.PhaseDone, r.Phase)
			assert.Empty(t, r.Error+r.Note)
			assert.Contains(t, strings.Join(b.logged, "\n"), "the start counter was not reset")
		}
	})
}

func TestStartThatFails(t *testing.T) {
	b := newBench(t)
	b.onStart = func(context.Context) error { return errBoom }
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "boom")
	assert.Len(t, b.sent(notify.KindJobFailed), 1)
}

func TestResumeFromEveryPhase(t *testing.T) {
	const down = "inactive"
	countdown := []string{"stop", "down", "start"}
	for _, tc := range []struct {
		phase      jobs.Phase
		state      string
		calls      []string
		lock, kick bool
	}{
		{phase: jobs.PhaseChecking, state: "active", calls: []string{"check", "stop", "down", "start"}, lock: true, kick: true},
		{phase: jobs.PhaseAnnouncing, state: "active", calls: countdown, lock: true, kick: true},
		{phase: jobs.PhaseLocked, state: "active", calls: countdown, kick: true},
		{phase: jobs.PhaseKicked, state: "active", calls: countdown},
		{phase: jobs.PhaseLocked, state: down, calls: countdown},
		{phase: jobs.PhaseStopping, state: "active", calls: countdown},
		{phase: jobs.PhaseStopping, state: down, calls: countdown},
		{phase: jobs.PhaseDeploying, state: down, calls: []string{"down", "start"}},
		{phase: jobs.PhaseStarting, state: down, calls: []string{"start"}},
		{phase: jobs.PhaseStarting, state: "activating", calls: []string{"start"}},
	} {
		t.Run(string(tc.phase)+" "+tc.state, func(t *testing.T) {
			b := newBench(t)
			b.setState(tc.state)
			id := jobs.NewID()
			rec := jobs.Record{
				Request: jobs.Request{
					ID: id, Instance: "x", Kind: jobs.KindRestart, Reason: jobs.ReasonManual,
					Timeline: jobs.Timeline{Minutes: 30, Lock: 2, Kick: 1},
				},
				Began: at.Add(-27 * time.Minute), Phase: tc.phase,
			}
			if tc.phase != jobs.PhaseChecking {
				rec.DownAt = at.Add(3 * time.Minute)
				rec.LockAt, rec.KickAt = at.Add(time.Minute), at.Add(2*time.Minute)
			}
			require.NoError(t, b.store.Save(rec))
			r := b.run(id)

			assert.Equal(t, jobs.PhaseDone, r.Phase)
			assert.Equal(t, tc.calls, b.did())
			assert.Equal(t, tc.lock, strings.Contains(b.said(), "#lock"), b.said())
			assert.Equal(t, tc.kick, strings.Contains(b.said(), "#kick -1"), b.said())
			if tc.phase != jobs.PhaseChecking {
				assert.Equal(t, rec.DownAt, r.DownAt, "the announced time stays")
				assert.Empty(t, b.sent(notify.KindRestartStarted), "sent already")
				if tc.state == "active" && tc.phase != jobs.PhaseStopping {
					assert.Equal(t, rec.DownAt, b.entered[jobs.PhaseStopping])
				}
			}
			assert.Len(t, b.history(), 1)
		})
	}
}

// A countdown that the players know of goes on to the announced time, also without RCon.
func TestResumeWithoutRConKeepsTheTime(t *testing.T) {
	b := newBench(t)
	b.dial = func(context.Context) (instance.Commander, error) { return nil, errBoom }
	id := jobs.NewID()
	require.NoError(t, b.store.Save(jobs.Record{
		Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindRestart, Timeline: jobs.Timeline{Minutes: 30}},
		Phase:   jobs.PhaseAnnouncing, DownAt: at.Add(3 * time.Minute),
	}))
	b.run(id)
	assert.Equal(t, at.Add(3*time.Minute), b.entered[jobs.PhaseStopping])
}

func TestResumeSkipsFinishedPoints(t *testing.T) {
	b := newBench(t)
	b.setState("inactive")
	id := jobs.NewID()
	require.NoError(t, b.store.Save(jobs.Record{
		Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindRestart},
		Phase:   jobs.PhaseDeploying, Points: []string{"pre_update", "snapshot"},
	}))
	b.onDown = func(_ context.Context, _ jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
		assert.True(t, done("pre_update"))
		assert.True(t, done("snapshot"))
		assert.False(t, done("units"))
		require.NoError(t, finish("units"))
		assert.True(t, done("units"))
		saved, _, _ := b.store.Load("x")
		assert.Equal(t, []string{"pre_update", "snapshot", "units"}, saved.Points, "saved at once")
		return nil, nil
	}
	b.run(id)
	assert.Equal(t, []string{"down", "start"}, b.did())
}

func TestResumeOfAnEndedJobAddsWhatIsMissing(t *testing.T) {
	b := newBench(t)
	id := jobs.NewID()
	require.NoError(t, b.store.Save(jobs.Record{
		Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseFailed, Error: "e",
	}))
	for range 2 {
		b.run(id)
		assert.Empty(t, b.did())
		assert.Len(t, b.history(), 1)
		assert.Len(t, b.sent(notify.KindJobFailed), 1)
	}
}

// The process died between saving the record and removing the request.
func TestResumeWithTheRequestStillThere(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	req, err := b.store.PeekRequest(id)
	require.NoError(t, err)
	require.NoError(t, b.store.Save(jobs.Record{Request: req, Phase: jobs.PhaseStarting}))
	b.run(id)
	assert.Equal(t, []string{"start"}, b.did())
	_, err = b.store.PeekRequest(id)
	require.Error(t, err)
}

func TestResumeWithoutRecordAndRequestTouchesNothing(t *testing.T) {
	other := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseStopping}
	broken := other
	broken.Phase = "resting"
	for name, tc := range map[string]struct {
		rec *jobs.Record
		id  string
	}{
		"nothing":       {nil, jobs.NewID()},
		"other job":     {&other, jobs.NewID()},
		"no id":         {&other, ""},
		"unknown phase": {&broken, broken.ID},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if tc.rec != nil {
				require.NoError(t, b.store.Save(*tc.rec))
			}
			_, err := b.runner.Run(t.Context(), "x", tc.id)
			require.Error(t, err)
			assert.Empty(t, b.did())
			assert.Empty(t, b.said())
			assert.Empty(t, b.history())
			if tc.rec != nil {
				got, _, err := b.store.Load("x")
				require.NoError(t, err)
				assert.Equal(t, *tc.rec, got)
			}
		})
	}
}

func TestResumeOfABadRequestTouchesNothing(t *testing.T) {
	for _, change := range []func(*jobs.Request){
		func(r *jobs.Request) { r.Instance = "y" },
		func(r *jobs.Request) { r.Kind = "wipe" },
		func(r *jobs.Request) { r.Kick = 9 },
	} {
		b := newBench(t)
		_, err := b.runner.Run(t.Context(), "x", b.ask(jobs.KindRestart, change))
		require.Error(t, err)
		assert.Empty(t, b.did())
		assert.Empty(t, b.said())
	}
}

func TestFailedDownStartsUnchanged(t *testing.T) {
	b := newBench(t)
	b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
		return nil, errBoom
	}
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Equal(t, "boom", r.Error)
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
	assert.Len(t, b.sent(notify.KindJobFailed), 1)
	assert.Equal(t, "boom", b.history()[0].Error)
}

// What the Down step says about its work is the note of the record and of the history entry. The entry has
// only that text, not the other notes of the record.
func TestTheNoteOfDownReachesTheRecordAndTheHistory(t *testing.T) {
	const note = "no snapshot before the changed mod list: no space left"
	t.Run("after a Down that went well", func(t *testing.T) {
		b := newBench(t)
		b.setState("inactive")
		b.runner.Steps.Note = func() string { return note }
		r := b.run(b.ask(jobs.KindStart, nil))
		assert.Equal(t, jobs.PhaseDone, r.Phase)
		assert.Equal(t, note, r.Note)
		h := b.history()
		require.Len(t, h, 1)
		assert.Equal(t, note, h[0].Note)
	})
	t.Run("after a Down that failed", func(t *testing.T) {
		b := newBench(t)
		b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
			return nil, errBoom
		}
		b.runner.Steps.Note = func() string { return note }
		r := b.run(b.ask(jobs.KindRestart, nil))
		assert.Equal(t, jobs.PhaseFailed, r.Phase)
		assert.Equal(t, note, r.Note)
		assert.Equal(t, note, b.history()[0].Note, "beside the error")
	})
	t.Run("beside another note of the record", func(t *testing.T) {
		b := newBench(t)
		b.dial = func(context.Context) (instance.Commander, error) { return nil, errBoom }
		b.runner.Steps.Note = func() string { return note }
		r := b.run(b.ask(jobs.KindRestart, nil))
		assert.Contains(t, r.Note, "RCon was not reachable")
		assert.Contains(t, r.Note, note)
		assert.Equal(t, note, b.history()[0].Note, "the entry has only the note of the step")
	})
	t.Run("one line, and bounded", func(t *testing.T) {
		b := newBench(t)
		b.setState("inactive")
		b.runner.Steps.Note = func() string { return "a\n" + strings.Repeat("x", 5000) }
		r := b.run(b.ask(jobs.KindStart, nil))
		assert.NotContains(t, r.Note, "\n")
		assert.LessOrEqual(t, len(r.Note), 4096) // as an error of an entry, see Store.Append
	})
}

func TestFailedCheckChangesNothing(t *testing.T) {
	b := newBench(t)
	b.onCheck = func(context.Context) error { return errBoom }
	r := b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true }))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "boom")
	assert.Equal(t, []string{"check"}, b.did())
	assert.Empty(t, b.said())
	assert.Empty(t, b.sent(notify.KindRestartStarted))
}

// A caller that knows of a broken site has it checked before the players of a restart are kicked. A stop
// needs no site, and a server that is down gets its start in any case.
func TestCheckRestartChecksOnlyARestart(t *testing.T) {
	for kind, checked := range map[jobs.Kind]bool{jobs.KindRestart: true, jobs.KindStop: false, jobs.KindStart: false} {
		t.Run(string(kind), func(t *testing.T) {
			b := newBench(t)
			b.runner.CheckRestart = true
			b.onCheck = func(context.Context) error { return errBoom }
			if kind == jobs.KindStart {
				b.setState("inactive")
			}
			r := b.run(b.ask(kind, nil))
			if checked {
				assert.Equal(t, jobs.PhaseFailed, r.Phase)
				assert.Equal(t, []string{"check"}, b.did())
				assert.Empty(t, b.said())
				return
			}
			assert.Equal(t, jobs.PhaseDone, r.Phase)
			assert.NotContains(t, b.did(), "check")
			assert.Contains(t, b.did(), string(kind))
		})
	}
}

func TestCheckTimeDoesNotShortenTheCountdown(t *testing.T) {
	b := newBench(t)
	var checked time.Time
	b.onCheck = func(ctx context.Context) error {
		err := b.clk.wait(ctx, 4*time.Minute)
		checked = b.clk.Now()
		return err
	}
	r := b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check, r.Minutes = true, 10 }))
	require.GreaterOrEqual(t, checked.Sub(at), 4*time.Minute)
	assert.GreaterOrEqual(t, b.entered[jobs.PhaseAnnouncing], checked)
	assert.Equal(t, b.entered[jobs.PhaseAnnouncing].Add(10*time.Minute), r.DownAt)
	assert.Contains(t, b.said(), "say -1 Server restart in 9 minutes")
}

// A server whose state is not known may run: nothing is installed below it.
func TestUnknownStateIsNotDown(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStart} {
		b := newBench(t)
		b.stateErr = errBoom
		r := b.run(b.ask(kind, nil))
		assert.Equal(t, jobs.PhaseFailed, r.Phase)
		assert.Contains(t, r.Error, "nothing was installed")
		assert.NotContains(t, b.did(), "down")
		assert.Contains(t, b.did(), "start", "and it is not left down")
		assert.Equal(t, kind == jobs.KindRestart, strings.Contains(b.said(), "#lock"), "announced as for a running server")
	}
}

func TestAStopThatFails(t *testing.T) {
	b := newBench(t)
	b.onStop = func(context.Context) error { return errBoom }
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "boom")
	assert.Equal(t, []string{"stop", "start"}, b.did(), "nothing is installed below a running server")
	assert.True(t, strings.HasSuffix(b.said(), "#unlock"), "it runs on, so the players can come back: %s", b.said())

	b = newBench(t)
	b.onStop = func(context.Context) error { return errBoom }
	r = b.run(b.ask(jobs.KindStop, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Equal(t, []string{"stop"}, b.did())
	assert.True(t, strings.HasSuffix(b.said(), "#unlock"))
	assert.False(t, b.marked())

	// systemctl failed, but the server is down: that is what was wanted.
	b = newBench(t)
	b.onStop = func(context.Context) error { b.setState("failed"); return errBoom }
	r = b.run(b.ask(jobs.KindStop, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.True(t, b.marked())
}

var allPhases = []jobs.Phase{
	jobs.PhaseChecking, jobs.PhaseAnnouncing, jobs.PhaseLocked, jobs.PhaseKicked, jobs.PhaseStopping,
	jobs.PhaseDeploying, jobs.PhaseStarting,
}

func TestCancelInEachPhase(t *testing.T) {
	for _, phase := range allPhases {
		t.Run(string(phase), func(t *testing.T) {
			b := newBench(t)
			id := b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true })
			b.at[phase] = func() { b.cancel(id) }
			r := b.run(id)
			assert.NoFileExists(t, filepath.Join(b.store.Dir, "jobs", "x.control"))
			require.Len(t, b.history(), 1)
			if !(jobs.Record{Phase: phase}).CountingDown() {
				assert.Equal(t, jobs.PhaseDone, r.Phase)
				assert.Empty(t, r.EndedBy)
				assert.Equal(t, []string{"check", "stop", "down", "start"}, b.did())
				assert.Contains(t, strings.Join(b.logged, "\n"), "too late to cancel")
				return
			}
			assert.Equal(t, jobs.PhaseCancelled, r.Phase)
			assert.Equal(t, "bob", r.EndedBy)
			assert.Equal(t, "bob", b.history()[0].EndedBy)
			assert.Equal(t, []string{"check"}, b.did())
			assert.Equal(t, phase != jobs.PhaseChecking, strings.HasSuffix(b.said(), "The restart was cancelled|#unlock"), b.said())
			assert.Empty(t, b.sent(notify.KindJobFailed))
		})
	}
}

func TestCancelWrittenWhileTheJobWasDead(t *testing.T) {
	b := newBench(t)
	id := jobs.NewID()
	require.NoError(t, b.store.Save(jobs.Record{
		Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindRestart, Timeline: jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3}},
		Phase:   jobs.PhaseLocked, DownAt: at.Add(-time.Minute), // everything is overdue
	}))
	b.cancel(id)
	r := b.run(id)
	assert.Equal(t, jobs.PhaseCancelled, r.Phase)
	assert.Equal(t, "say -1 The restart was cancelled|#unlock", b.said())
	assert.Empty(t, b.did())
}

// The launcher answers before the job has begun, so a cancel can be there first.
func TestCancelBeforeTheJobBegan(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	b.cancel(id)
	assert.Equal(t, jobs.PhaseCancelled, b.run(id).Phase)

	b.cancel(id) // an old one
	assert.Equal(t, jobs.PhaseDone, b.run(b.ask(jobs.KindRestart, nil)).Phase)
}

func TestCancelThatCannotUnlockSaysSo(t *testing.T) {
	b := newBench(t)
	b.cmdErr["#unlock"] = errBoom
	id := b.ask(jobs.KindRestart, nil)
	b.at[jobs.PhaseLocked] = func() { b.cancel(id) }
	r := b.run(id)
	assert.Equal(t, jobs.PhaseCancelled, r.Phase)
	assert.Equal(t, "bob", r.EndedBy)
	assert.Contains(t, r.Error, "may still be locked")
	assert.Contains(t, b.history()[0].Error, "may still be locked")
	alerts := b.sent(notify.KindJobFailed)
	require.Len(t, alerts, 1, "nobody can log in")
	assert.Equal(t, map[string]any{"Job": "restart of x", "Error": r.Error}, alerts[0].Data)

	b = newBench(t)
	id = b.ask(jobs.KindRestart, nil)
	b.at[jobs.PhaseLocked] = func() { b.cancel(id) }
	b.run(id)
	assert.Empty(t, b.sent(notify.KindJobFailed))
}

func TestStopTakesOverInEachPhase(t *testing.T) {
	for _, phase := range allPhases {
		t.Run(string(phase), func(t *testing.T) {
			b := newBench(t)
			id := b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true })
			var stop jobs.Request
			var before, asked time.Time // the control was written in between
			downEnded := false
			b.at[phase] = func() { before = b.clk.Now(); stop = b.takeOver(id); asked = b.clk.Now() }
			b.onDown = func(ctx context.Context, _ jobs.Record, _ func(string) bool, _ func(string) error) ([]string, error) {
				err := b.clk.wait(ctx, 5*time.Second)
				downEnded = err == nil
				return nil, err
			}
			r := b.run(id)

			assert.Equal(t, jobs.PhaseDone, r.Phase)
			assert.Equal(t, stop, r.Request)
			assert.Equal(t, id, r.LaunchID)
			assert.True(t, b.marked())
			assert.NoFileExists(t, filepath.Join(b.store.Dir, "jobs", "x.control"))
			h := b.history()
			require.Len(t, h, 2)
			assert.Equal(t, stop.ID, h[0].ID)
			assert.Equal(t, jobs.PhaseDone, h[0].Result)
			assert.Equal(t, id, h[1].ID)
			assert.Equal(t, jobs.PhaseCancelled, h[1].Result)
			assert.Equal(t, "bob", h[1].EndedBy)

			calls := strings.Join(b.did(), " ")
			switch phase {
			case jobs.PhaseStopping:
				assert.Equal(t, "check stop", calls)
			case jobs.PhaseDeploying:
				assert.Equal(t, "check stop down stop", calls)
				assert.True(t, downEnded, "a half finished installation is worse than a late stop")
			case jobs.PhaseStarting:
				assert.Equal(t, "check stop down start stop", calls)
				assert.LessOrEqual(t, b.entered[jobs.PhaseStopping].Sub(asked), 3*time.Second, "the boot is not waited for")
			default:
				assert.Equal(t, "check stop", calls)
				assert.WithinRange(t, r.DownAt, before.Add(2*time.Minute), asked.Add(2*time.Minute+3*time.Second))
				assert.Equal(t, r.DownAt, b.entered[jobs.PhaseStopping])
				assert.Contains(t, b.said(), "say -1 disk in 1 minute")
				assert.NotContains(t, b.said(), "#unlock")
			}
		})
	}
}

// A start that does not react to its context, as a hanging systemctl, must not hold up the stop.
func TestStopDuringAStartThatHangs(t *testing.T) {
	b := newBench(t)
	b.setState("inactive")
	release := make(chan struct{})
	b.onStart = func(context.Context) error { <-release; return errBoom }
	id := b.ask(jobs.KindStart, nil)
	b.at[jobs.PhaseStarting] = func() { b.takeOver(id) }
	r := b.run(id)
	close(release)
	assert.Equal(t, jobs.KindStop, r.Kind)
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.True(t, b.marked())
}

// systemd starts the job again with the id it was launched with, not with the one of the stop.
func TestStopSurvivesACrashAfterTheTakeover(t *testing.T) {
	for _, phase := range allPhases[1:] {
		b := newBench(t)
		launched := jobs.NewID()
		if phase == jobs.PhaseDeploying || phase == jobs.PhaseStarting {
			b.setState("inactive")
		}
		require.NoError(t, b.store.Save(jobs.Record{
			Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindStop}, LaunchID: launched,
			Phase: phase, DownAt: at,
		}))
		r := b.run(launched)
		assert.Equal(t, jobs.PhaseDone, r.Phase, phase)
		assert.Equal(t, []string{"stop"}, b.did(), phase)
		assert.True(t, b.marked(), phase)
	}
}

func TestStopControlStaysUntilTheRecordHasIt(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	control := filepath.Join(b.store.Dir, "jobs", "x.control")
	b.onStop = func(ctx context.Context) error {
		stop := b.takeOver(id)
		for ctx.Err() == nil {
			_, serr := os.Stat(control) // before the record is read
			if r, _, _ := b.store.Load("x"); r.ID == stop.ID {
				break
			}
			if !assert.NoError(t, serr, "a crash here would lose the stop") { //nolint:testifylint // not the goroutine of the test
				break
			}
		}
		return ctx.Err()
	}
	b.run(id)
	assert.Equal(t, []string{"stop"}, b.did())
	assert.NoFileExists(t, control)
}

// The control of a takeover stays on disk, so a cancel of the stop has to get past it.
func TestCancelOfAStopThatTookOver(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	var stop jobs.Request
	b.at[jobs.PhaseAnnouncing] = func() {
		stop = b.takeOver(id)
		stop.Lock, stop.Kick = 1, 1
		require.NoError(t, b.store.PutControl("x", jobs.Control{JobID: id, By: "bob", Stop: &stop}))
	}
	b.at[jobs.PhaseKicked] = func() { b.cancel(stop.ID) }
	r := b.run(id)
	assert.Equal(t, stop.ID, r.ID)
	assert.Equal(t, jobs.PhaseCancelled, r.Phase)
	assert.Empty(t, b.did())
}

func TestStopControlThatIsNoStopIsIgnored(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	b.at[jobs.PhaseAnnouncing] = func() {
		require.NoError(t, b.store.PutControl("x", jobs.Control{JobID: id, Stop: &jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}}))
	}
	b.at[jobs.PhaseLocked] = func() {
		require.NoError(t, b.store.PutControl("x", jobs.Control{JobID: id, Stop: &jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindStop, Timeline: jobs.Timeline{Minutes: -1}}}))
	}
	r := b.run(id)
	assert.Equal(t, id, r.ID)
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
}

func TestShutdownInTheCountdownUnlocks(t *testing.T) {
	for _, phase := range allPhases[:4] {
		b := newBench(t)
		ctx, cancel := context.WithCancel(t.Context())
		b.at[phase] = cancel
		r, err := b.runner.Run(ctx, "x", b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true }))
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseCancelled, r.Phase, phase)
		assert.Equal(t, jobs.EndedByShutdown, r.EndedBy, phase)
		assert.Equal(t, phase != jobs.PhaseChecking, strings.HasSuffix(b.said(), "#unlock"), "%s: %s", phase, b.said())
		assert.Equal(t, []string{"check"}, b.did(), phase)
		held, _ := jobs.Held(b.history())
		assert.False(t, held)
	}
}

// The server goes down with the host, and after the boot nobody is locked out.
func TestShutdownWhoseUnlockFails(t *testing.T) {
	for name, tc := range map[string]struct {
		state  string
		err    error
		alerts int
	}{
		"the server goes down too": {state: "deactivating"},
		"the server is down":       {state: "inactive"},
		"systemd does not say":     {state: "active", err: errBoom},
		"only the job was stopped": {state: "active", alerts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.cmdErr["#unlock"] = errBoom
			ctx, cancel := context.WithCancel(t.Context())
			b.at[jobs.PhaseLocked] = func() {
				b.setState(tc.state)
				b.stateErr = tc.err
				cancel()
			}
			r, err := b.runner.Run(ctx, "x", b.ask(jobs.KindRestart, nil))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseCancelled, r.Phase)
			assert.Equal(t, jobs.EndedByShutdown, r.EndedBy)
			assert.Contains(t, b.history()[0].Error, "may still be locked")
			assert.Len(t, b.sent(notify.KindJobFailed), tc.alerts)
		})
	}
}

func TestShutdownWhileDownLeavesTheRecord(t *testing.T) {
	for _, phase := range allPhases[4:] {
		b := newBench(t)
		ctx, cancel := context.WithCancel(t.Context())
		b.at[phase] = cancel
		_, err := b.runner.Run(ctx, "x", b.ask(jobs.KindRestart, nil))
		require.ErrorIs(t, err, context.Canceled, phase)
		r, found, err := b.store.Load("x")
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, phase, r.Phase)
		assert.Empty(t, r.Error+r.EndedBy, phase)
		assert.Empty(t, b.history(), phase)
		assert.Empty(t, b.sent(notify.KindJobFailed), phase)
	}
}

func TestStaggeredStartsRunOneAfterAnother(t *testing.T) {
	s := newStore(t)
	var mu sync.Mutex
	starting, most := 0, 0
	release := make(chan struct{})
	benches := map[string]*bench{}
	ids := map[string]string{}
	results := map[string]jobs.Record{}
	var wg sync.WaitGroup
	launch := func(name string) {
		b := newBenchIn(t, s, name)
		b.setState("inactive")
		b.onStart = func(context.Context) error {
			mu.Lock()
			starting++
			most = max(most, starting)
			mu.Unlock()
			<-release
			mu.Lock()
			starting--
			mu.Unlock()
			return nil
		}
		id := b.ask(jobs.KindStart, func(r *jobs.Request) { r.Stagger = true })
		benches[name], ids[name] = b, id
		wg.Go(func() {
			r, _ := b.runner.Run(t.Context(), name, id) // an error leaves the phase empty
			mu.Lock()
			defer mu.Unlock()
			results[name] = r
		})
	}
	is := func(name string, want func(jobs.Record) bool) {
		require.Eventually(t, func() bool {
			r, found, err := s.Load(name)
			return err == nil && found && want(r)
		}, 10*time.Second, time.Millisecond, name)
	}
	queued := func(r jobs.Record) bool { return r.Queued && r.Phase == jobs.PhaseDeploying }
	launch("a")
	is("a", func(r jobs.Record) bool { return r.Phase == jobs.PhaseStarting })
	launch("b")
	launch("c")
	is("b", queued)
	is("c", queued)
	benches["c"].takeOver(ids["c"])
	is("c", func(r jobs.Record) bool { return r.Kind == jobs.KindStop && r.Phase == jobs.PhaseDone })
	is("b", queued)
	close(release)
	wg.Wait()

	assert.Equal(t, 1, most)
	assert.Equal(t, []string{"down", "start"}, benches["a"].did())
	assert.Equal(t, []string{"down", "start"}, benches["b"].did())
	assert.Equal(t, []string{"stop"}, benches["c"].did(), "it never had its turn")
	for _, name := range []string{"a", "b"} {
		assert.Equal(t, jobs.PhaseDone, results[name].Phase)
		assert.False(t, results[name].Queued)
	}
	assert.True(t, benches["c"].marked())
}

// staggered runs a staggered start beside the test; the channel gives its record.
func staggered(t *testing.T, b *bench) (id string, ended <-chan jobs.Record) {
	t.Helper()
	id = b.ask(jobs.KindStart, func(r *jobs.Request) { r.Stagger = true })
	c := make(chan jobs.Record, 1)
	go func() {
		r, _ := b.runner.Run(t.Context(), b.name, id) // an error leaves the phase empty
		c <- r
	}()
	return id, c
}

func endOf(t *testing.T, c <-chan jobs.Record) jobs.Record {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(10 * time.Second):
		require.Fail(t, "the job does not end")
		return jobs.Record{}
	}
}

func (b *bench) reaches(want func(jobs.Record) bool) {
	b.t.Helper()
	require.Eventually(b.t, func() bool {
		r, found, err := b.store.Load(b.name)
		return err == nil && found && want(r)
	}, 10*time.Second, time.Millisecond)
}

func TestAStartThatWaitsForItsServerDoesNotHoldUpTheOthers(t *testing.T) {
	s := newStore(t)
	a, b := newBenchIn(t, s, "a"), newBenchIn(t, s, "b")
	a.setState("deactivating")
	a.runner.StopWait = 1000 * time.Hour
	b.setState("inactive")
	_, aEnds := staggered(t, a)
	a.reaches(func(r jobs.Record) bool { return r.Phase == jobs.PhaseDeploying })
	_, bEnds := staggered(t, b)
	assert.Equal(t, jobs.PhaseDone, endOf(t, bEnds).Phase)
	assert.Empty(t, a.did())
	a.setState("inactive")
	assert.Equal(t, jobs.PhaseDone, endOf(t, aEnds).Phase)
	assert.Equal(t, []string{"down", "start"}, a.did())
}

func TestAStopThatTakesOverGivesTheTurnBack(t *testing.T) {
	s := newStore(t)
	a, b := newBenchIn(t, s, "a"), newBenchIn(t, s, "b")
	a.setState("inactive")
	b.setState("inactive")
	release := make(chan struct{})
	a.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
		<-release
		return nil, nil
	}
	id, aEnds := staggered(t, a)
	require.Eventually(t, func() bool { return len(a.did()) == 1 }, 10*time.Second, time.Millisecond)
	a.takeOver(id)
	_, bEnds := staggered(t, b)
	assert.Equal(t, jobs.PhaseDone, endOf(t, bEnds).Phase, "while the installation of a still runs")
	close(release)
	assert.Equal(t, jobs.KindStop, endOf(t, aEnds).Kind)
}

func TestTheStateIsReadAgainAfterTheTurn(t *testing.T) {
	s := newStore(t)
	a, b := newBenchIn(t, s, "a"), newBenchIn(t, s, "b")
	a.setState("inactive")
	b.setState("inactive")
	release := make(chan struct{})
	a.onStart = func(context.Context) error { <-release; return nil }
	_, aEnds := staggered(t, a)
	a.reaches(func(r jobs.Record) bool { return r.Phase == jobs.PhaseStarting })
	_, bEnds := staggered(t, b)
	b.reaches(func(r jobs.Record) bool { return r.Queued })
	b.setState("active") // somebody started it
	close(release)
	assert.Equal(t, jobs.PhaseDone, endOf(t, aEnds).Phase)
	r := endOf(t, bEnds)
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, "was already running", r.Note)
	assert.Empty(t, b.did(), "nothing is installed below a running server")
}

// A job whose process and unit are gone leaves an unfinished record, and maybe a locked server.
func TestAJobAfterADeadOne(t *testing.T) {
	dead := func(b *bench, phase jobs.Phase) string {
		r := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled}, Phase: phase, Points: []string{"snapshot"}}
		require.NoError(t, b.store.Save(r))
		return r.ID
	}
	b := newBench(t)
	id := dead(b, jobs.PhaseLocked)
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, "was already running", r.Note)
	assert.Equal(t, "#unlock", b.said())
	h := b.history()
	require.Len(t, h, 1)
	assert.Equal(t, id, h[0].ID)
	assert.Equal(t, jobs.PhaseInterrupted, h[0].Result)
	assert.Contains(t, h[0].Error, "in the phase locked")
	alerts := b.sent(notify.KindJobFailed)
	require.Len(t, alerts, 1, "as the watchdog does")
	assert.Equal(t, "restart of x", alerts[0].Data["Job"])
	assert.Contains(t, alerts[0].Data["Error"], "in the phase locked")

	b = newBench(t)
	dead(b, jobs.PhaseLocked)
	b.cmdErr["#unlock"] = errBoom
	b.run(b.ask(jobs.KindStart, nil))
	alerts = b.sent(notify.KindJobFailed)
	require.Len(t, alerts, 1)
	assert.Contains(t, alerts[0].Data["Error"], "may still be locked")

	b = newBench(t)
	dead(b, jobs.PhaseKicked)
	b.runner.Steps.Check = func(context.Context) error { return errBoom }
	r = b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true }))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Equal(t, "#unlock", b.said())

	b = newBench(t)
	b.setState("inactive")
	dead(b, jobs.PhaseDeploying)
	r = b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Empty(t, r.Points, "every point is done again")
	assert.Equal(t, []string{"down", "start"}, b.did())
	assert.Empty(t, b.said())
	assert.Len(t, b.history(), 2)

	b = newBench(t)
	dead(b, jobs.PhaseDone)
	b.run(b.ask(jobs.KindStart, nil))
	assert.Empty(t, b.said(), "that one ended well")
	assert.Empty(t, b.sent(notify.KindJobFailed))
	assert.Empty(t, b.history())
}

func TestTheAlertOfADeadJobIsSentAlone(t *testing.T) {
	b := newBench(t)
	require.NoError(t, b.store.Save(jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseLocked}))
	var now, most, sent atomic.Int32
	b.runner.Event = func(ctx context.Context, ev notify.Event) {
		most.Store(max(most.Load(), now.Add(1)))
		defer now.Add(-1)
		sent.Add(1)
		for ev.Kind == notify.KindJobFailed && ctx.Err() == nil { // the countdown began long ago
			if r, _, _ := b.store.Load("x"); r.Phase == jobs.PhaseKicked || r.Phase == jobs.PhaseStopping || r.Final() {
				return
			}
		}
	}
	assert.Equal(t, jobs.PhaseDone, b.run(b.ask(jobs.KindRestart, nil)).Phase)
	assert.EqualValues(t, 2, sent.Load())
	assert.EqualValues(t, 1, most.Load())
}

// The process of the new job died after it closed the old one in the history, before it saved its own record.
func TestADeadJobIsTidiedUpAfterACrash(t *testing.T) {
	b := newBench(t)
	old := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseLocked}
	require.NoError(t, b.store.Save(old))
	require.NoError(t, b.store.Append("x", jobs.Entry{ID: old.ID, Kind: old.Kind, Result: jobs.PhaseInterrupted}))
	b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, "#unlock", b.said())
	assert.Len(t, b.sent(notify.KindJobFailed), 1)
	assert.Len(t, b.history(), 1)
}

// A launcher that gives up takes its stop back under the lock of the record. The job must not follow a
// stop that it saw before.
func TestAStopThatWasWithdrawnIsNotFollowed(t *testing.T) {
	for _, phase := range allPhases {
		t.Run(string(phase), func(t *testing.T) {
			b := newBench(t)
			id := b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Check = true })
			locked := make(chan func(), 1)
			b.at[phase] = func() {
				unlock, _ := b.store.Lock("x") // a nil one ends the test
				b.takeOver(id)
				locked <- unlock
			}
			ended := make(chan jobs.Record, 1)
			go func() {
				r, _ := b.runner.Run(t.Context(), "x", id) // an error leaves the phase empty
				ended <- r
			}()
			unlock := <-locked
			require.Never(t, func() bool {
				r, _, _ := b.store.Load("x")
				return r.Kind == jobs.KindStop
			}, 30*time.Millisecond, time.Millisecond)
			_, ok := b.store.TakeControl("x", id)
			assert.True(t, ok)
			unlock()
			r := endOf(t, ended)
			assert.Equal(t, jobs.KindRestart, r.Kind)
			assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
			assert.Equal(t, []string{"check", "stop", "down", "start"}, b.did())
		})
	}
}

func TestAStateThatHangsIsUnknown(t *testing.T) {
	b := newBench(t)
	b.runner.StateTimeout = 10 * time.Millisecond
	b.runner.Server = hangingServer{fakeServer{b}}
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "the state of the server is unknown")
}

type hangingServer struct{ fakeServer }

func (hangingServer) State(ctx context.Context, _ string) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestUnwritableStoreStillRestarts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	b := newBench(t)
	b.at[jobs.PhaseAnnouncing] = func() { readOnly(t, b.store) }
	r, err := b.runner.Run(t.Context(), "x", b.ask(jobs.KindRestart, nil))
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
	assert.Contains(t, strings.Join(b.logged, "\n"), "the record was not saved")
}

// Without a record nobody could end the job, and nobody would unlock the server after a crash.
func TestAJobWithoutARecordDoesNotBegin(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStop, jobs.KindStart} {
		for _, dead := range []bool{false, true} {
			b := newBench(t)
			if kind == jobs.KindStart {
				b.setState("inactive")
			}
			block := filepath.Join(b.store.Dir, "jobs", "x.json", "file") // a file cannot replace a directory
			require.NoError(t, os.MkdirAll(filepath.Dir(block), 0o750))
			require.NoError(t, os.WriteFile(block, nil, 0o600))
			if dead { // the process died before it took its request back
				_, err := b.runner.Run(t.Context(), "x", b.ask(kind, nil))
				require.Error(t, err)
			}
			id := b.ask(kind, nil)
			r, err := b.runner.Run(t.Context(), "x", id)
			require.ErrorContains(t, err, "did not begin, nothing was done")
			assert.Empty(t, r.ID, "it is no job that is unfinished")
			assert.Empty(t, b.did())
			assert.Empty(t, b.said())
			assert.Empty(t, b.events)
			assert.Empty(t, b.history())
			assert.False(t, b.marked())
			assert.Contains(t, strings.Join(b.logged, "\n"), "the record was not saved")
			_, err = b.store.PeekRequest(id)
			require.ErrorIs(t, err, os.ErrNotExist)
			_, err = b.runner.Run(t.Context(), "x", id)
			require.ErrorContains(t, err, "nothing was done", "nor does systemd begin it again")
		}
	}
}

// The stop was launched when the timer or the update check had looked for a mark already.
func TestARestartThatNobodyAskedForLeavesTheMaintenance(t *testing.T) {
	for _, reason := range []jobs.Reason{jobs.ReasonScheduled, jobs.ReasonUpdate} {
		b := newBench(t)
		b.setState("inactive")
		require.NoError(t, b.store.SetMark("x", jobs.Mark{By: "bob"}))
		r := b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason, r.Check = reason, true }))
		assert.Equal(t, jobs.PhaseCancelled, r.Phase)
		assert.Equal(t, "the server is in maintenance, skipped", r.Note)
		assert.Empty(t, b.did())
		assert.Empty(t, b.said())
		assert.True(t, b.marked())
		assert.Empty(t, b.history(), "it would hold the updates")
		assert.Empty(t, b.events)
		b.run(r.ID) // the process died before it ended
		assert.Empty(t, b.history())
		assert.True(t, b.marked())

		b = newBench(t)
		b.setState("inactive")
		require.NoError(t, b.store.SetMark("x", jobs.Mark{}))
		require.NoError(t, os.WriteFile(b.store.MarkPath("x"), []byte("{"), 0o600))
		r = b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = reason }))
		assert.Equal(t, jobs.PhaseFailed, r.Phase)
		assert.Contains(t, r.Error, "the maintenance mark cannot be read, nothing was done")
		assert.Empty(t, b.did())
		assert.FileExists(t, b.store.MarkPath("x"))
		assert.Len(t, b.history(), 1)
		assert.Len(t, b.sent(notify.KindJobFailed), 1)

		b = newBench(t)
		assert.Equal(t, jobs.PhaseDone, b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = reason })).Phase)
	}
	for _, reason := range []jobs.Reason{jobs.ReasonManual, jobs.ReasonUpgrade} {
		b := newBench(t)
		b.setState("inactive")
		require.NoError(t, b.store.SetMark("x", jobs.Mark{By: "bob"}))
		assert.Equal(t, jobs.PhaseDone, b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = reason })).Phase)
		assert.Equal(t, []string{"stop", "down", "start"}, b.did())
		assert.False(t, b.marked())
	}
	// The one of a dead job is tidied up all the same.
	b := newBench(t)
	require.NoError(t, b.store.SetMark("x", jobs.Mark{By: "bob"}))
	b.has(jobs.KindRestart, jobs.PhaseLocked, nil)
	b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = jobs.ReasonScheduled }))
	assert.Equal(t, "#unlock", b.said())
	assert.Len(t, b.history(), 1)
}

// systemd ends the start of the server a moment before it ends the job.
func TestAStartThatAShutdownEndsIsUnfinished(t *testing.T) {
	for name, startErr := range map[string]error{"the start fails": errBoom, "the server is down again": nil} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.setState("inactive")
			ctx, cancel := context.WithCancel(t.Context())
			b.onStart = func(context.Context) error { return startErr }
			sleep := b.runner.Sleep
			b.runner.Sleep = func(ctx context.Context, d time.Duration) {
				if d > 2*time.Second {
					assert.LessOrEqual(t, d, 5*time.Second)
					cancel()
				}
				sleep(ctx, d)
			}
			if startErr == nil {
				b.runner.Server = downAfterStart{b.runner.Server, b}
			}
			r, err := b.runner.Run(ctx, "x", b.ask(jobs.KindStart, nil))
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, jobs.PhaseStarting, r.Phase, "for the watchdog")
			assert.Empty(t, r.Error)
			assert.Empty(t, b.history())
			assert.Empty(t, b.sent(notify.KindJobFailed))
		})
	}
	b := newBench(t)
	b.setState("inactive")
	b.onStart = func(context.Context) error { return errBoom }
	sleep := b.runner.Sleep
	var waits []time.Duration
	b.runner.Sleep = func(ctx context.Context, d time.Duration) { // the start itself sleeps too, as often as it gets its turn
		if d > 2*time.Second {
			waits = append(waits, d)
		}
		sleep(ctx, d)
	}
	b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, []time.Duration{5 * time.Second}, waits)
}

// downAfterStart is a server that systemd stops right after its start.
type downAfterStart struct {
	jobs.Server
	b *bench
}

func (s downAfterStart) Start(ctx context.Context, name string) error {
	err := s.Server.Start(ctx, name)
	s.b.setState("inactive")
	return err
}

func TestEvents(t *testing.T) {
	install := func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
		return []string{"RevGuns", "VPP"}, nil
	}
	for reason, text := range map[jobs.Reason]string{
		jobs.ReasonUpdate: "mod update", jobs.ReasonScheduled: "scheduled", jobs.ReasonManual: "manual", jobs.ReasonUpgrade: "upgrade",
	} {
		b := newBench(t)
		b.onDown = install
		b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = reason }))
		assert.Equal(t, []notify.Event{
			{Kind: notify.KindRestartStarted, Instance: "x", Data: map[string]any{"Reason": text}},
			{Kind: notify.KindModUpdateApplied, Instance: "x", Data: map[string]any{"Count": 2}},
		}, b.events)
	}

	b := newBench(t)
	b.run(b.ask(jobs.KindRestart, nil))
	assert.Len(t, b.events, 1, "nothing was installed")

	b = newBench(t)
	b.run(b.ask(jobs.KindStop, nil))
	assert.Empty(t, b.events, "a stop is no restart")

	for reason, job := range map[jobs.Reason]string{jobs.ReasonUpdate: "mod update of x", jobs.ReasonManual: "restart of x"} {
		b = newBench(t)
		b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
			return []string{"VPP"}, errBoom
		}
		b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Reason = reason }))
		assert.Equal(t, []notify.Event{{Kind: notify.KindJobFailed, Instance: "x", Data: map[string]any{"Job": job, "Error": "boom"}}}, b.events[1:])
	}
}

// Discord can take seconds: the first message to the players goes out all the same.
func TestEventsDoNotDelayTheCountdown(t *testing.T) {
	b := newBench(t)
	b.runner.Event = func(ctx context.Context, ev notify.Event) {
		if ev.Kind == notify.KindRestartStarted {
			assert.NoError(t, b.clk.wait(ctx, 10*time.Second))
		}
	}
	b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Text = "UP" }))
	assert.True(t, strings.HasPrefix(b.said(), "say -1 UP in 3 minutes|"), b.said())
}

// Somebody started the server by hand between two steps, or before a crashed job came back.
func TestNothingIsInstalledBelowARunningServer(t *testing.T) {
	for kind, want := range map[jobs.Kind]jobs.Phase{jobs.KindRestart: jobs.PhaseFailed, jobs.KindStart: jobs.PhaseDone} {
		b := newBench(t)
		b.setState("active")
		id := jobs.NewID()
		require.NoError(t, b.store.Save(jobs.Record{Request: jobs.Request{ID: id, Instance: "x", Kind: kind}, Phase: jobs.PhaseDeploying}))
		r := b.run(id)
		assert.Equal(t, want, r.Phase, kind)
		assert.NotContains(t, b.did(), "down", kind)
		assert.NotContains(t, b.did(), "stop", kind)
	}
}

func TestStopKeepsTheErrorOfTheInstallation(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	b.at[jobs.PhaseDeploying] = func() { b.takeOver(id) }
	b.onDown = func(ctx context.Context, _ jobs.Record, _ func(string) bool, _ func(string) error) ([]string, error) {
		_ = b.clk.wait(ctx, 5*time.Second)
		return []string{"VPP"}, errBoom
	}
	r := b.run(id)
	assert.Equal(t, jobs.PhaseDone, r.Phase, "the server is down, as asked")
	assert.Contains(t, r.Note, "boom")
	assert.Equal(t, []string{"VPP"}, r.Installed)
	assert.Empty(t, b.sent(notify.KindModUpdateApplied), "no server runs them")
}

func TestStopOfAStop(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindStop, func(r *jobs.Request) { r.Minutes = 30 })
	var now jobs.Request
	b.at[jobs.PhaseAnnouncing] = func() { now = b.takeOver(id) }
	b.at[jobs.PhaseStopping] = func() { b.takeOver(now.ID) }
	r := b.run(id)
	assert.Equal(t, now.ID, r.ID, "sooner in the countdown, ignored when it is stopping already")
	assert.Equal(t, []string{"stop"}, b.did())
	assert.Len(t, b.history(), 2)
}

func TestShutdownRightAfterTheCountdownUnlocks(t *testing.T) {
	b := newBench(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.runner.Now = func() time.Time { // the last look at the clock ends the countdown
		now := b.clk.Now()
		if now.Sub(at) >= 4*time.Minute {
			cancel()
		}
		return now
	}
	r, err := b.runner.Run(ctx, "x", b.ask(jobs.KindRestart, nil))
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseCancelled, r.Phase)
	assert.True(t, strings.HasSuffix(b.said(), "#kick -1|#unlock"), b.said())
	assert.Empty(t, b.did())
}

func TestStopThatFailsAndCannotUnlockSaysSo(t *testing.T) {
	b := newBench(t)
	b.onStop = func(context.Context) error { return errBoom }
	b.cmdErr["#unlock"] = errBoom
	r := b.run(b.ask(jobs.KindStop, nil))
	assert.Equal(t, "the stop failed: boom; the unlock failed, the server may still be locked", r.Error)
}

func TestStartNamesAMarkThatCannotBeRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	b := newBench(t)
	b.setState("inactive")
	require.NoError(t, b.store.SetMark("x", jobs.Mark{}))
	dir := filepath.Join(b.store.Dir, "maintenance")
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	b.runner.Server = skippingServer{fakeServer{b}}
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "permission denied")
}

func TestRunWithTheRealClock(t *testing.T) {
	b := newBench(t)
	b.runner.Now, b.runner.Sleep, b.runner.Event, b.runner.Log = nil, nil, nil, nil
	instant := func(context.Context) error { return nil }
	b.onStop, b.onStart = instant, instant
	b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
		return nil, nil
	}
	before := time.Now()
	r := b.run(b.ask(jobs.KindRestart, func(r *jobs.Request) { r.Timeline = jobs.Timeline{} }))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Less(t, time.Since(before), time.Second, "the end of a step is noticed at once")
}

// The user manager does not answer: stop, state and start fail together, and the old process runs on.
func TestAStopAndAStartThatFailUnlock(t *testing.T) {
	broken := func(b *bench) {
		b.stateErr = errBoom
		fails := func(context.Context) error { return errBoom }
		b.onStop, b.onStart = fails, fails
	}
	b := newBench(t)
	broken(b)
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Equal(t, "the stop failed: boom; the start failed: boom", r.Error)
	assert.True(t, strings.HasSuffix(b.said(), "#unlock"), b.said())

	b = newBench(t)
	broken(b)
	b.cmdErr["#unlock"] = errBoom
	r = b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, "the stop failed: boom; the start failed: boom; the unlock failed, the server may still be locked", r.Error)

	// Known to be down after all: there is nothing to unlock.
	b = newBench(t)
	b.onStop = func(context.Context) error { return errBoom }
	b.onStart = func(context.Context) error { b.setState("failed"); return errBoom }
	b.run(b.ask(jobs.KindRestart, nil))
	assert.NotContains(t, b.said(), "#unlock")
}

func TestResumeUnlocksAfterAFailedStop(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	b.onStop = func(context.Context) error { return errBoom }
	ctx, cancel := context.WithCancel(t.Context())
	b.at[jobs.PhaseStarting] = cancel // the process dies before the unlock
	_, err := b.runner.Run(ctx, "x", id)
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, b.said(), "#unlock")

	r := b.run(id)
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Equal(t, "the stop failed: boom", r.Error)
	assert.True(t, strings.HasSuffix(b.said(), "#unlock"), b.said())
}

func TestStartOfAServerThatStartsAlready(t *testing.T) {
	b := newBench(t)
	b.setState("activating")
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, []string{"start"}, b.did(), "done means that the server answers")
	assert.Empty(t, r.Error)
	assert.Equal(t, "was already starting", r.Note)
	b.run(r.ID)
	assert.Empty(t, b.history(), "nothing was installed: no entry, also not from a second process")

	b = newBench(t)
	b.setState("activating")
	b.onStart = func(context.Context) error { return errBoom }
	assert.Equal(t, jobs.PhaseFailed, b.run(b.ask(jobs.KindStart, nil)).Phase)
	assert.Len(t, b.history(), 1)
}

func TestStartOfAServerThatStops(t *testing.T) {
	stopsAfter := func(b *bench, d time.Duration) {
		sleep := b.runner.Sleep
		b.setState("deactivating")
		b.runner.Sleep = func(ctx context.Context, step time.Duration) {
			if b.clk.Now().Sub(at) >= d && len(b.did()) == 0 {
				b.setState("inactive")
			}
			sleep(ctx, step)
		}
	}
	b := newBench(t)
	stopsAfter(b, 20*time.Second)
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Empty(t, r.Error)
	assert.Equal(t, []string{"down", "start"}, b.did())

	b = newBench(t)
	stopsAfter(b, 24*time.Hour)
	r = b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "still deactivating after 5m0s")
	assert.Empty(t, b.did())

	b = newBench(t)
	b.runner.StopWait = 20 * time.Minute
	stopsAfter(b, 19*time.Minute)
	assert.Equal(t, jobs.PhaseDone, b.run(b.ask(jobs.KindStart, nil)).Phase)

	b = newBench(t)
	b.runner.StopWait = time.Minute
	stopsAfter(b, 2*time.Minute)
	assert.Contains(t, b.run(b.ask(jobs.KindStart, nil)).Error, "still deactivating after 1m0s")

	b = newBench(t)
	stopsAfter(b, 24*time.Hour)
	id := b.ask(jobs.KindStart, nil)
	b.at[jobs.PhaseDeploying] = func() { b.takeOver(id) }
	b.run(id)
	assert.Equal(t, []string{"stop"}, b.did(), "a stop does not wait")

	b = newBench(t)
	stopsAfter(b, 24*time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	b.at[jobs.PhaseDeploying] = cancel
	_, err := b.runner.Run(ctx, "x", b.ask(jobs.KindStart, nil))
	require.ErrorIs(t, err, context.Canceled)
}

// systemd is about to start the server, after a boot for example: nothing is installed below that start.
func TestAQueuedStartIsWaitedFor(t *testing.T) {
	becomes := func(b *bench, state string, d time.Duration) {
		sleep := b.runner.Sleep
		b.setState("queued")
		b.runner.Sleep = func(ctx context.Context, step time.Duration) {
			if b.clk.Now().Sub(at) >= d && len(b.did()) == 0 {
				b.setState(state)
			}
			sleep(ctx, step)
		}
	}
	dead := func(b *bench) string { // the host was rebooted
		r := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseDeploying}
		require.NoError(t, b.store.Save(r))
		return r.ID
	}
	b := newBench(t)
	becomes(b, "activating", 20*time.Second)
	r := b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Equal(t, "was already starting", r.Note)
	assert.Equal(t, []string{"start"}, b.did())

	b = newBench(t)
	becomes(b, "active", 20*time.Second)
	r = b.run(dead(b))
	assert.Contains(t, r.Error, "the server is active")
	assert.NotContains(t, b.did(), "down")

	b = newBench(t)
	becomes(b, "inactive", 20*time.Second) // something kept systemd from it
	assert.Equal(t, jobs.PhaseDone, b.run(dead(b)).Phase)
	assert.Equal(t, []string{"down", "start"}, b.did())

	b = newBench(t)
	becomes(b, "active", 24*time.Hour)
	r = b.run(b.ask(jobs.KindStart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "still queued after 5m0s")
	assert.Empty(t, b.did())
}

func TestResumeOfAStart(t *testing.T) {
	for phase, calls := range map[jobs.Phase][]string{
		jobs.PhaseChecking:  {"check", "down", "start"},
		jobs.PhaseDeploying: {"down", "start"},
		jobs.PhaseStarting:  {"start"},
	} {
		b := newBench(t)
		b.setState("inactive")
		id := jobs.NewID()
		require.NoError(t, b.store.SetMark("x", jobs.Mark{}))
		require.NoError(t, b.store.Save(jobs.Record{Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindStart}, Phase: phase}))
		r := b.run(id)
		assert.Equal(t, jobs.PhaseDone, r.Phase, phase)
		assert.Equal(t, calls, b.did(), phase)
		assert.Empty(t, b.said(), phase)
		assert.False(t, b.marked(), phase)
		assert.Len(t, b.history(), 1, phase)
	}
}

// A slow Discord must not hold up the stop, and a cancel in that time must not get lost.
func TestEventsDoNotDelayTheStop(t *testing.T) {
	b := newBench(t)
	stopped := make(chan struct{})
	b.onStop = func(context.Context) error { close(stopped); return nil }
	b.onStart = func(context.Context) error { return errBoom }
	var kinds []notify.Kind
	b.runner.Event = func(ctx context.Context, ev notify.Event) {
		if ev.Kind == notify.KindRestartStarted {
			select {
			case <-stopped:
			case <-ctx.Done():
				assert.Fail(t, "the stop waited for the notification")
			}
			for ctx.Err() == nil { // and it takes even longer than the job
				if r, _, _ := b.store.Load("x"); r.Final() {
					break
				}
			}
		}
		kinds = append(kinds, ev.Kind) // never two at once, the race detector would see it
	}
	b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, []notify.Kind{notify.KindRestartStarted, notify.KindJobFailed}, kinds)
}

// An error and the phase after it are one write: a crash between two would run a failed Down again,
// or leave the error on a run that went well.
func TestErrorsAreSavedWithTheNextPhase(t *testing.T) {
	fails := func(context.Context) error { return errBoom }
	for name, tc := range map[string]struct {
		set  func(b *bench)
		kind jobs.Kind
		in   jobs.Phase // must never be saved with an error
	}{
		"check":        {func(b *bench) { b.onCheck = fails }, jobs.KindRestart, jobs.PhaseChecking},
		"stop":         {func(b *bench) { b.onStop = fails }, jobs.KindRestart, jobs.PhaseStopping},
		"stop, a stop": {func(b *bench) { b.onStop = fails; b.cmdErr["#unlock"] = errBoom }, jobs.KindStop, jobs.PhaseStopping},
		"down": {func(b *bench) {
			b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
				return []string{"VPP"}, errBoom
			}
		}, jobs.KindRestart, jobs.PhaseDeploying},
		"start":  {func(b *bench) { b.onStart = fails }, jobs.KindRestart, jobs.PhaseStarting},
		"cancel": {func(b *bench) { b.cmdErr["#unlock"] = errBoom }, jobs.KindRestart, jobs.PhaseLocked},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			tc.set(b)
			id := b.ask(tc.kind, func(r *jobs.Request) { r.Check = true })
			if name == "cancel" {
				b.at[jobs.PhaseLocked] = func() { b.cancel(id) }
			}
			seen := watchRecord(t, b)
			r := b.run(id)
			require.NotEmpty(t, r.Error)
			for _, saved := range seen() {
				if saved.Phase == tc.in {
					assert.Empty(t, saved.Error)
					assert.Empty(t, saved.Installed)
				}
			}
		})
	}
}

// watchRecord collects the saved records: every write asks for the time first, so the one before it is
// seen then.
func watchRecord(t *testing.T, b *bench) (stop func() []jobs.Record) {
	t.Helper()
	var mu sync.Mutex
	var got []jobs.Record
	note := func() {
		if r, found, err := b.store.Load(b.name); err == nil && found {
			mu.Lock()
			defer mu.Unlock()
			if n := len(got); n == 0 || !got[n-1].Updated.Equal(r.Updated) || got[n-1].Error != r.Error || got[n-1].Phase != r.Phase {
				got = append(got, r)
			}
		}
	}
	now := b.runner.Now
	b.runner.Now = func() time.Time { note(); return now() }
	return func() []jobs.Record { note(); return got }
}

func TestStopControlStaysWhileTheRecordCannotBeSaved(t *testing.T) {
	for _, recovers := range []bool{false, true} {
		b := newBench(t)
		id := b.ask(jobs.KindRestart, nil)
		record, control := filepath.Join(b.store.Dir, "jobs", "x.json"), filepath.Join(b.store.Dir, "jobs", "x.control")
		var old jobs.Record
		b.at[jobs.PhaseLocked] = func() {
			old, _, _ = b.store.Load("x")
			b.takeOver(id)
			assert.NoError(t, os.Remove(record))
			assert.NoError(t, os.MkdirAll(filepath.Join(record, "in the way"), 0o750))
		}
		b.onStop = func(context.Context) error {
			assert.FileExists(t, control, "the record does not have the stop yet")
			if recovers {
				return os.RemoveAll(record)
			}
			return nil
		}
		r, err := b.runner.Run(t.Context(), "x", id)
		require.NoError(t, err)
		assert.Equal(t, jobs.KindStop, r.Kind)
		assert.Equal(t, jobs.PhaseDone, r.Phase)
		assert.Equal(t, []string{"stop"}, b.did())
		assert.Len(t, b.history(), 2, "taken over once")
		if recovers {
			assert.NoFileExists(t, control)
			continue
		}
		// The old record is all that a new process finds, and the control beside it.
		require.FileExists(t, control)
		require.NoError(t, os.RemoveAll(record))
		require.NoError(t, b.store.Save(old))
		b.onStop = func(context.Context) error { return nil }
		r = b.run(id)
		assert.Equal(t, jobs.KindStop, r.Kind)
		assert.NotContains(t, b.did(), "start")
		assert.NoFileExists(t, control)
	}
}

func TestStopAfterACrashInTheInstallationSaysSo(t *testing.T) {
	b := newBench(t)
	id := b.ask(jobs.KindRestart, nil)
	ctx, cancel := context.WithCancel(t.Context())
	b.onDown = func(ctx context.Context, _ jobs.Record, _ func(string) bool, _ func(string) error) ([]string, error) {
		stop := b.takeOver(id)
		for ctx.Err() == nil { // dies as soon as the stop has taken over
			if r, _, _ := b.store.Load("x"); r.ID == stop.ID {
				cancel()
			}
		}
		return nil, ctx.Err()
	}
	_, err := b.runner.Run(ctx, "x", id)
	require.ErrorIs(t, err, context.Canceled)
	r := b.run(id)
	assert.Equal(t, jobs.PhaseDone, r.Phase)
	assert.Contains(t, r.Note, "may be unfinished")
	assert.Equal(t, []string{"stop", "down", "stop"}, b.did())
}
