// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/configview"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// aRun is systemd-run for a save that starts: it notes the arguments and writes the unit that systemd would
// have started.
const aRun = `#!/bin/sh
echo "$@" >> @DIR@/runs
printf 'Id=dzo-apply@save.service\nLoadState=loaded\nActiveState=active\n' > @DIR@/unit/dzo-apply@save.service
`

// viewer answers the pages of the configuration as the test says, and notes the bodies that a save gave it.
type viewer struct {
	mu      sync.Mutex
	preview api.Preview
	err     error
	bodies  []api.SaveBody
}

func (v *viewer) Instance(context.Context, string) (api.ConfigView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return api.ConfigView{}, v.err
}

func (v *viewer) Defaults(context.Context) (api.ConfigView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return api.ConfigView{}, v.err
}

func (v *viewer) Workshop(context.Context, uint64) (api.WorkshopItem, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return api.WorkshopItem{}, v.err
}

func (v *viewer) Preview(_ context.Context, b api.SaveBody) (api.Preview, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.bodies = append(v.bodies, b)
	if v.err != nil {
		return api.Preview{}, v.err
	}
	return v.preview, nil
}

// editEnv is an installation whose site can be saved from the web interface.
type editEnv struct {
	*env
	view  *viewer
	ed    *Editor
	audit *admin.Audit
	saves chan time.Time
}

func newEditEnv(t *testing.T) *editEnv {
	t.Helper()
	e := asked(t)
	x := &editEnv{env: e, view: &viewer{}, saves: make(chan time.Time)}
	x.audit = admin.NewAudit(filepath.Join(e.dir, "audit.jsonl"))
	require.NoError(t, os.MkdirAll(filepath.Join(e.dir, "unit"), 0o750))
	e.c.o.Edit = EditOptions{Audit: x.audit}
	e.c.o.SavePoll = x.saves
	x.ed = NewEditor(e.c, x.view)
	x.systemdRun(aRun)
	return x
}

// systemdRun replaces systemd-run of the test.
func (x *editEnv) systemdRun(body string) {
	x.t.Helper()
	x.write("systemd-run", strings.ReplaceAll(body, "@DIR@", x.dir))
	require.NoError(x.t, os.Chmod(filepath.Join(x.dir, "systemd-run"), 0o755)) //nolint:gosec // fixture
	x.c.launcher.SystemdRun = filepath.Join(x.dir, "systemd-run")
}

// saveUnit says what systemd tells about the unit of a save; "" means that it is not there.
func (x *editEnv) saveUnit(state string) {
	x.t.Helper()
	if state == "" {
		if err := os.Remove(filepath.Join(x.dir, "unit", SaveUnit)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			require.NoError(x.t, err)
		}
		return
	}
	x.unit(SaveUnit, state, "")
}

// runs are the calls of systemd-run so far.
func (x *editEnv) runs() []string {
	b, err := os.ReadFile(filepath.Join(x.dir, "runs"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// silentSystemd makes systemctl fail, as it does without a bus.
func (x *editEnv) silentSystemd() {
	x.t.Helper()
	x.write("systemctl", "#!/bin/sh\necho 'Failed to connect to bus' >&2\nexit 1\n")
	require.NoError(x.t, os.Chmod(filepath.Join(x.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
}

func (x *editEnv) store() savejob.Store { return savejob.Store{Dir: x.cfg.Paths.DB} }

func (x *editEnv) record() savejob.Record {
	x.t.Helper()
	rec, found, err := x.store().Load()
	require.NoError(x.t, err)
	require.True(x.t, found, "there is no record")
	return rec
}

func (x *editEnv) putRecord(rec savejob.Record) {
	x.t.Helper()
	require.NoError(x.t, x.store().Save(rec))
}

// audited are the entries of the audit log.
func (x *editEnv) audited() []admin.AuditEntry {
	x.t.Helper()
	entries, err := x.audit.Tail("", 0)
	require.NoError(x.t, err)
	return entries
}

// editsOf is one change of a mod list, as a page sends it.
func editsOf() []configedit.Edit {
	return []configedit.Edit{{Instance: "x", Action: configedit.ModOff, Mod: "3808737783"}}
}

// asEdit is an error of the editor as the client gets it.
func asEdit(t *testing.T, err error) *api.EditError {
	t.Helper()
	var e *api.EditError
	require.ErrorAs(t, err, &e)
	return e
}

// The service of a save has a name of its own, a limit that a long download fits in, and nothing of the
// request on its command line.
func TestASaveStartsItsUnit(t *testing.T) {
	x := newEditEnv(t)
	id, err := x.ed.Save(t.Context(), api.SaveBody{Base: "1a2b", Edits: editsOf(), Message: "x: switch off HASHIMA\n\nhunter2"},
		"web:76561198000000001", "P1")
	require.NoError(t, err)
	assert.Len(t, id, 32, "16 bytes in hex")

	runs := x.runs()
	require.Len(t, runs, 1)
	run := runs[0]
	assert.Contains(t, run, "--unit="+SaveUnit)
	assert.Contains(t, run, "-p RuntimeMaxSec=14400")
	assert.Contains(t, run, "-p TimeoutStopSec=90")
	assert.True(t, strings.HasSuffix(run, "-- /usr/bin/dzo site save --id "+id), run)
	assert.NotContains(t, run, "HASHIMA", "nothing of the request on the command line")

	rec := x.record()
	assert.Equal(t, id, rec.ID)
	assert.Equal(t, "web:76561198000000001", rec.Actor)
	assert.Equal(t, "P1", rec.Author)
	assert.Equal(t, "x: switch off HASHIMA\n\nhunter2", rec.Message)
	assert.Equal(t, "1a2b", rec.Base)
	assert.Equal(t, editsOf(), rec.Edits)
	assert.Equal(t, savejob.PhaseFetching, rec.Phase)
	assert.True(t, rec.Began.Equal(x.now()))

	// The request is a file of its own, and only its id is on the command line.
	request := filepath.Join(x.cfg.Paths.DB, "save", "request.json")
	b, err := os.ReadFile(request) //nolint:gosec // the file of the test
	require.NoError(t, err)
	assert.Contains(t, string(b), "HASHIMA")
	fi, err := os.Stat(request)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	// The message of the review is taken when the body has none.
	x.saveUnit("")
	x.view.preview = api.Preview{Message: "x: switch off HASHIMA AGG Halloween"}
	id2, err := x.ed.Save(t.Context(), api.SaveBody{Base: "1a2b", Edits: editsOf()}, "web:76561198000000002", "P2")
	require.NoError(t, err)
	assert.NotEqual(t, id, id2)
	assert.Equal(t, "x: switch off HASHIMA AGG Halloween", x.record().Message)
}

func TestASaveRefusesAMessageThatCannotBeACommit(t *testing.T) {
	x := newEditEnv(t)
	for name, msg := range map[string]string{
		"a control character": "x: switch\x00off",
		"too long":            strings.Repeat("ü", 1001),
		"not UTF-8":           "x: switch \xff off",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf(), Message: msg}, "web:1", "P1")
			e := asEdit(t, err)
			assert.Equal(t, 400, e.Status)
			assert.Equal(t, "message", e.Field)
			assert.Empty(t, x.runs(), "nothing is started")
		})
	}
	// A message that ends in blank lines is trimmed.
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf(), Message: "  x: switch off\n\n "}, "web:1", "P1")
	require.NoError(t, err)
	assert.Equal(t, "x: switch off", x.record().Message)
}

// The refusals of the review are those of the save, also for a client that asked for no review.
func TestASaveTakesTheRefusalsOfTheReview(t *testing.T) {
	x := newEditEnv(t)
	x.view.err = &configview.BlockedError{Blocked: api.BlockedAutoPush, Why: []string{"site.auto_push is false"}}
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	e := asEdit(t, err)
	assert.Equal(t, 409, e.Status)
	assert.Equal(t, api.BlockedAutoPush, e.Blocked)
	assert.Equal(t, []string{"site.auto_push is false"}, e.Why)
	assert.Empty(t, x.runs())

	x.view.err = &configview.ConflictError{Conflicts: []savejob.Conflict{{Edit: editsOf()[0]}}}
	_, err = x.ed.Save(t.Context(), api.SaveBody{Base: "1a2b", Edits: editsOf()}, "web:1", "P1")
	e = asEdit(t, err)
	assert.Equal(t, 409, e.Status)
	require.Len(t, e.Conflicts, 1)

	x.view.err = savejob.ErrRewritten
	_, err = x.ed.Save(t.Context(), api.SaveBody{Base: "1a2b", Edits: editsOf()}, "web:1", "P1")
	assert.Equal(t, 409, asEdit(t, err).Status)

	x.view.err = &configedit.MissingError{Name: "x"}
	_, err = x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	assert.Equal(t, 404, asEdit(t, err).Status)

	x.view.err = &configedit.FieldError{Index: 1, Field: "updates.policy", Text: "is not a policy"}
	_, err = x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	e = asEdit(t, err)
	assert.Equal(t, 400, e.Status)
	assert.Equal(t, "updates.policy", e.Field)
	require.NotNil(t, e.Index)
	assert.Equal(t, 1, *e.Index)
	assert.Equal(t, "is not a policy", e.Text)

	x.view.err = errors.New("configview: the remote did not answer")
	_, err = x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	var unknown *api.EditError
	assert.NotErrorAs(t, err, &unknown, "an error that the editor does not know stays as it is")
	assert.ErrorContains(t, err, "did not answer")
}

// Two requests at the same moment: one save, and one answer that names the other.
func TestOnlyOneSaveAtATime(t *testing.T) {
	x := newEditEnv(t)
	var wg sync.WaitGroup
	ids := make([]string, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			ids[i], errs[i] = x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:76561198000000001", "P1")
		})
	}
	wg.Wait()
	require.Len(t, x.runs(), 1, "one unit")
	var ok int
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		e := asEdit(t, err)
		assert.Equal(t, 409, e.Status)
		require.NotNil(t, e.Save, "the answer names the save that is in the way")
		assert.Contains(t, e.Text, "a save runs already")
	}
	assert.Equal(t, 1, ok, "one save")
	require.Contains(t, ids, x.record().ID)

	// A save that ended leaves room for the next one.
	rec := x.record()
	rec.Phase = savejob.PhaseDone
	x.putRecord(rec)
	x.saveUnit("")
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:2", "P2")
	require.NoError(t, err)
	assert.Len(t, x.runs(), 2)
}

// A launch that fails leaves a record that says so, and the reason is without secrets.
func TestASaveThatIsNotStarted(t *testing.T) {
	x := newEditEnv(t)
	x.c.o.Scrub = func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }
	x.systemdRun("#!/bin/sh\necho 'no bus https://bot:hunter2@host/x' >&2\nexit 1\n")
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	e := asEdit(t, err)
	assert.Equal(t, 503, e.Status)
	assert.Contains(t, e.Text, "no bus")
	assert.NotContains(t, e.Text, "hunter2")

	rec := x.record()
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "no bus")
	assert.NotContains(t, rec.Error, "hunter2")
	assert.False(t, rec.Pushed)
}

// A record of a kill that systemd took over is not declared failed.
func TestASaveThatTheServiceTookOver(t *testing.T) {
	x := newEditEnv(t)
	x.systemdRun("#!/bin/sh\nprintf 'Id=dzo-apply@save.service\nLoadState=loaded\nActiveState=active\n' > " +
		x.dir + "/unit/dzo-apply@save.service\nexit 1\n")
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err, "the service runs although systemd-run said no")
	assert.Equal(t, savejob.PhaseFetching, x.record().Phase)
}

// A save does not begin on top of a record that nobody settled.
func TestASaveNeedsTheLastOneSettled(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("")
	old := savejob.Record{Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhasePushing, Commit: "1a2b3c4"}
	old.Began, old.Updated = x.now().Add(-time.Hour), x.now().Add(-time.Hour)
	x.putRecord(old)
	_, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.Error(t, err)
	e := asEdit(t, err)
	assert.Equal(t, 503, e.Status)
	assert.Contains(t, e.Text, "not settled")
	assert.Empty(t, x.runs(), "nothing is started")
	assert.Equal(t, savejob.PhasePushing, x.record().Phase, "the record stays as it is")
}

// A record of a save that ended before its commit is settled, and then a save begins.
func TestASaveSettlesARecordOfAKilledOne(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("")
	old := savejob.Record{Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhaseFetching}
	old.Began, old.Updated = x.now().Add(-time.Hour), x.now().Add(-time.Hour)
	x.putRecord(old)
	id, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err)
	assert.NotEqual(t, old.ID, id)
	require.Len(t, x.runs(), 1)
	assert.Equal(t, id, x.record().ID)
}

func TestCancelASave(t *testing.T) {
	x := newEditEnv(t)
	id, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- x.ed.CancelSave(t.Context(), id) }()
	require.Eventually(t, func() bool { return x.store().Cancelled(id) }, patience, 5*time.Millisecond, "no cancel was written")
	select {
	case <-done:
		require.FailNow(t, "it answers before the record ended")
	default:
	}
	x.putRecord(savejob.Record{Request: savejob.Request{ID: id}, Phase: savejob.PhaseCancelled,
		Began: x.now(), Updated: x.now(), Ended: x.now()})
	x.saves <- x.now()
	require.NoError(t, <-done)

	// A save that did not end in these ten seconds is no error: its state says how far it is.
	x.saveUnit("")
	id2, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:2", "P2")
	require.NoError(t, err)
	done = make(chan error, 1)
	go func() { done <- x.ed.CancelSave(t.Context(), id2) }()
	require.Eventually(t, func() bool { return x.store().Cancelled(id2) }, patience, 5*time.Millisecond)
	x.forward(saveWait)
	x.saves <- x.now()
	require.NoError(t, <-done, "the record says how far it is")
}

func TestCancelRefuses(t *testing.T) {
	x := newEditEnv(t)
	err := x.ed.CancelSave(t.Context(), "0123456789abcdef")
	assert.Equal(t, 404, asEdit(t, err).Status, "no save at all")

	id, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err)
	err = x.ed.CancelSave(t.Context(), "ffffffffffffffff")
	assert.Equal(t, 404, asEdit(t, err).Status, "another save")

	for _, phase := range []savejob.Phase{savejob.PhasePushing, savejob.PhaseApplying, savejob.PhaseDone, savejob.PhaseCancelled} {
		rec := x.record()
		rec.Phase = phase
		x.putRecord(rec)
		err = x.ed.CancelSave(t.Context(), id)
		e := asEdit(t, err)
		assert.Equal(t, 409, e.Status, phase)
		require.NotNil(t, e.Save, phase)
		assert.Equal(t, id, e.Save.ID, phase)
	}
}

func TestSaveState(t *testing.T) {
	x := newEditEnv(t)
	st, err := x.ed.SaveState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, api.SaveState{}, st, "no record is the zero value")

	id, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err)
	st, err = x.ed.SaveState(t.Context())
	require.NoError(t, err)
	assert.True(t, st.Running)
	assert.Equal(t, id, st.ID)
	assert.Equal(t, savejob.PhaseFetching, st.Phase)

	// systemd does not answer: nobody may be told that it ended.
	x.silentSystemd()
	st, err = x.ed.SaveState(t.Context())
	require.NoError(t, err)
	assert.True(t, st.Running)

	// An ended save is not asked about at all.
	rec := x.record()
	rec.Phase, rec.Commit, rec.Pushed = savejob.PhaseFailed, "1a2b3c4", true
	x.putRecord(rec)
	x.write("systemctl", "#!/bin/sh\ntouch "+x.dir+"/asked\nexit 1\n")
	require.NoError(t, os.Chmod(filepath.Join(x.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
	st, err = x.ed.SaveState(t.Context())
	require.NoError(t, err)
	assert.False(t, st.Running)
	assert.Equal(t, "1a2b3c4", st.Commit)
	_, statErr := os.Stat(filepath.Join(x.dir, "asked"))
	assert.ErrorIs(t, statErr, fs.ErrNotExist, "systemd is not asked about a record that ended")
}

// Everything in the record that is a text goes through the scrubber of the host once more.
func TestNoSecretsInASaveState(t *testing.T) {
	x := newEditEnv(t)
	x.c.o.Scrub = func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }
	x.putRecord(savejob.Record{
		Request:  savejob.Request{ID: "0123456789abcdef", Message: "x hunter2", Edits: editsOf()},
		Phase:    savejob.PhaseFailed,
		Error:    "failed with hunter2",
		Warnings: []string{"a warning about hunter2"},
		Conflict: []savejob.Conflict{{Edit: editsOf()[0], By: site.Commit{ID: "1a2b3c4", Author: "hunter2", Subject: "and hunter2"},
			Theirs: []configedit.DiffLine{{Op: "+", Text: "  - {id: 1}  # hunter2"}}}},
	})
	st, err := x.ed.SaveState(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "x ***", st.Message)
	assert.Equal(t, "failed with ***", st.Error)
	assert.Equal(t, []string{"a warning about ***"}, st.Warnings)
	assert.Equal(t, "***", st.Conflict[0].By.Author)
	assert.Equal(t, "and ***", st.Conflict[0].By.Subject)
	assert.Equal(t, "  - {id: 1}  # ***", st.Conflict[0].Theirs[0].Text)
	assert.Equal(t, editsOf(), st.Edits, "the edits stay as they are")
}

// Watch ends the record of a save whose service is gone, also when dzo serve was down when it was killed.
func TestWatchSettlesASaveWhoseServiceIsGone(t *testing.T) {
	for name, rec := range map[string]savejob.Record{
		"killed before the push": {Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhaseDownloading},
		"before a reboot":        {Request: savejob.Request{ID: "fedcba9876543210"}, Phase: savejob.PhaseChecking},
	} {
		t.Run(name, func(t *testing.T) {
			x := newEditEnv(t)
			x.saveUnit("")
			rec.Began, rec.Updated = x.now().Add(-time.Hour), x.now().Add(-time.Hour)
			x.putRecord(rec)
			x.watch()
			require.Eventually(t, func() bool { x.round(); return x.record().Final() }, patience, 5*time.Millisecond,
				"the record is not settled")
			got := x.record()
			assert.Equal(t, savejob.PhaseFailed, got.Phase)
			assert.Contains(t, got.Error, "before the change was in git")
		})
	}
}

// Nothing is declared dead while systemd does not answer.
func TestWatchLeavesASaveAloneWhileSystemdIsSilent(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("")
	x.silentSystemd()
	rec := savejob.Record{Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhaseDownloading}
	rec.Began, rec.Updated = x.now().Add(-time.Hour), x.now().Add(-time.Hour)
	x.putRecord(rec)
	x.watch()
	for range 3 {
		x.round()
	}
	assert.False(t, x.record().Final())
	assert.Contains(t, x.logged(), "Failed to connect to bus")
}

// The end of a save goes to the audit log once, with the commit and the result, also when dzo serve was down
// when it ended.
func TestWatchNotesASaveThatEnded(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("")
	rec := savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef", Actor: "web:76561198000000001",
			Edits: []configedit.Edit{{Instance: "x", Action: configedit.ModOff, Mod: "1"}, {Action: configedit.Set, Setting: "updates.policy"}}},
		Phase:  savejob.PhaseFailed,
		Commit: "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
		Error:  "the change is in git, but the job ended before the servers had it",
	}
	rec.Began, rec.Updated = x.now().Add(-time.Hour), x.now().Add(-time.Hour)
	x.putRecord(rec)
	x.watch()
	require.Eventually(t, func() bool { x.round(); return len(x.audited()) == 1 }, patience, 5*time.Millisecond,
		"no audit entry")
	e := x.audited()[0]
	assert.Equal(t, "config.saved", e.Action)
	assert.Equal(t, "web:76561198000000001", e.Actor)
	assert.Equal(t, "site defaults, x", e.Instance)
	assert.Equal(t, "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d", e.Target)
	assert.False(t, e.OK)
	assert.Contains(t, e.Result, "failed")
	assert.Contains(t, e.Result, "in git")

	assert.True(t, x.record().Audited, "the record says that it is noted")
	for range 3 {
		x.round()
	}
	assert.Len(t, x.audited(), 1, "twice is no better here")

	// A save that worked says so.
	rec.Phase, rec.Error, rec.Audited = savejob.PhaseDone, "", false
	rec.Updated = x.now()
	x.putRecord(rec)
	require.Eventually(t, func() bool { x.round(); return len(x.audited()) == 2 }, patience, 5*time.Millisecond)
	assert.True(t, x.audited()[0].OK)
	assert.Equal(t, "done", x.audited()[0].Result)
}

// A save that runs is left alone while it runs, and looked at again when its record changes.
func TestWatchFollowsASave(t *testing.T) {
	x := newEditEnv(t)
	id, err := x.ed.Save(t.Context(), api.SaveBody{Edits: editsOf()}, "web:1", "P1")
	require.NoError(t, err)
	x.watch()
	for range 2 {
		x.round()
	}
	assert.Empty(t, x.audited(), "it runs")
	assert.Len(t, x.runs(), 1)

	rec := x.record()
	rec.Phase, rec.Commit, rec.Pushed, rec.Updated = savejob.PhaseDone, "1a2b3c4", true, x.now()
	x.putRecord(rec)
	x.saveUnit("")
	require.Eventually(t, func() bool { x.round(); return len(x.audited()) == 1 }, patience, 5*time.Millisecond)
	assert.Equal(t, id, x.record().ID)
}

// A save that applies shows as an apply, and the state names its own service.
func TestConfigStateWhileASaveApplies(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("active")
	rec := savejob.Record{Request: savejob.Request{ID: "0123456789abcdef", Actor: "P1"}, Phase: savejob.PhaseApplying}
	rec.Began, rec.Updated = x.now(), x.now()
	x.putRecord(rec)
	require.NoError(t, BeginApply(x.applyFile(), SaveUnit, x.now(), "P1"))

	s := x.config()
	assert.True(t, s.Applying)
	assert.Nil(t, s.Last)

	x.saveUnit("")
	s = x.config()
	assert.False(t, s.Applying)
	require.NotNil(t, s.Last)
	assert.Contains(t, s.Last.Output, "journalctl --user -u dzo-apply@save")
	assert.NotContains(t, s.Last.Output, "dzo-apply@site")

	// What dzo serve applies itself keeps its own service in the text.
	require.NoError(t, BeginApply(x.applyFile(), "", x.now(), "mara"))
	s = x.config()
	require.NotNil(t, s.Last)
	assert.Contains(t, s.Last.Output, "journalctl --user -u dzo-apply@site")
}

// An apply of the whole site does not begin while a save puts its commit on the servers.
func TestNoApplyWhileASaveApplies(t *testing.T) {
	x := newEditEnv(t)
	x.saveUnit("active")
	rec := savejob.Record{Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhaseApplying}
	rec.Began, rec.Updated = x.now(), x.now()
	x.putRecord(rec)
	require.ErrorIs(t, x.c.Apply(t.Context(), "P1"), api.ErrApplying)

	// A save that downloads is no apply.
	rec.Phase = savejob.PhaseDownloading
	x.putRecord(rec)
	require.NoError(t, x.c.Apply(t.Context(), "P1"))
}

// The next restart that the pages show is the one of the timers.
func TestNextRestart(t *testing.T) {
	x := newEditEnv(t)
	at := x.clock("20:00")
	start := at.Add(-30 * time.Minute).Unix()
	x.write("unit/dzo-restart-x.timer", "Id=dzo-restart-x.timer\nLoadState=loaded\nActiveState=active\nNextElapseUSecRealtime=@"+
		strconv.FormatInt(start, 10)+"\n")
	x.write("unit/dzo-restart-x.service", "Id=dzo-restart-x.service\nLoadState=loaded\nActiveState=inactive\n"+
		"ExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --scheduled --minutes 30 --lock 7 --kick 3 ; }\n")
	assert.True(t, x.c.Next("x").IsZero(), "systemd was not asked yet")
	x.watch()
	require.Eventually(t, func() bool { x.round(); return x.c.Next("x").Equal(at) }, patience, 5*time.Millisecond,
		"next = %v", x.c.Next("x"))
	assert.True(t, x.c.Next("y").IsZero(), "nothing is known about y")
}
