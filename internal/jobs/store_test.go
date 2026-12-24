// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"encoding/json"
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

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

var at = time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)

func newStore(t *testing.T) jobs.Store {
	t.Helper()
	return jobs.Store{Dir: filepath.Join(t.TempDir(), "db")}
}

func TestStoreRejectsNamesThatLeaveTheDirectory(t *testing.T) {
	for _, name := range []string{"../x", "a/b", `a\b`, "", ".", "..", ".hidden", "-x", "a\x00b", "a\nb"} {
		s := newStore(t)
		_, _, err := s.Load(name)
		require.Error(t, err, "Load %q", name)
		require.Error(t, s.Save(jobs.Record{Request: jobs.Request{Instance: name}}), "Save %q", name)
		require.Error(t, s.PutRequest(jobs.Request{ID: jobs.NewID(), Instance: name}), "PutRequest %q", name)
		require.Error(t, s.PutControl(name, jobs.Control{}), "PutControl %q", name)
		_, ok := s.TakeControl(name, "x")
		assert.False(t, ok, "TakeControl %q", name)
		_, err = s.Lock(name)
		require.Error(t, err, "Lock %q", name)
		_, _, err = s.Mark(name)
		require.Error(t, err, "Mark %q", name)
		require.Error(t, s.SetMark(name, jobs.Mark{}), "SetMark %q", name)
		require.Error(t, s.ClearMark(name), "ClearMark %q", name)
		assert.Empty(t, s.MarkPath(name), "MarkPath %q", name)
		require.Error(t, s.Append(name, jobs.Entry{}), "Append %q", name)
		_, err = s.History(name, 0)
		require.Error(t, err, "History %q", name)
		require.Error(t, s.Forget(name), "Forget %q", name)
		assert.NoDirExists(t, s.Dir, "%q", name)
	}
}

func TestReadingCreatesNothing(t *testing.T) {
	s := newStore(t)
	_, found, err := s.Load("x")
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = s.Mark("x")
	require.NoError(t, err)
	assert.False(t, found)
	h, err := s.History("x", 10)
	require.NoError(t, err)
	assert.Empty(t, h)
	_, ok := s.TakeControl("x", "id")
	assert.False(t, ok)
	_, err = s.TakeRequest(jobs.NewID())
	require.Error(t, err)
	require.NoError(t, s.ClearMark("x"))
	require.NoError(t, s.Forget("x"))
	assert.NoDirExists(t, s.Dir)
}

func fullRecord() jobs.Record {
	return jobs.Record{
		Request: jobs.Request{
			ID: jobs.NewID(), Instance: "livonia", Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate,
			Mods: []string{"RevGuns"}, Build: "1.30", PrevBuild: "1.29", Wipe: true, Actor: "anna", Source: "cli",
			Timeline: jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3, Text: "${HOME} %n"},
			Check:    true, StartAfterReboot: true, Stagger: true, Created: at,
		},
		LaunchID: "launched", StopFailed: true, Began: at, LockAt: at, KickAt: at, DownAt: at, Phase: jobs.PhaseStarting,
		Queued: true, Points: []string{"snapshot"}, Installed: []string{"VPP"}, Note: "n", Error: "e",
		EndedBy: "bob", Relaunched: true, BootID: "boot", Updated: at,
	}
}

func TestRecordRoundTrip(t *testing.T) {
	s := newStore(t)
	want := fullRecord()
	require.NoError(t, s.Save(want))
	got, found, err := s.Load("livonia")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, want, got)

	b, err := os.ReadFile(filepath.Join(s.Dir, "jobs", "livonia.json"))
	require.NoError(t, err)
	var keys map[string]any
	require.NoError(t, json.Unmarshal(b, &keys))
	for _, k := range []string{
		"id", "instance", "kind", "reason", "mods", "build", "wipe", "actor", "source", "minutes", "lock",
		"kick", "text", "check", "start_after_reboot", "stagger", "created", "prev_build", "began", "lock_at",
		"kick_at", "down_at", "phase", "queued", "points", "installed", "note", "error", "ended_by",
		"relaunched", "boot_id", "updated", "launch_id", "stop_failed",
	} {
		assert.Contains(t, keys, k)
	}

	require.NoError(t, s.Save(jobs.Record{Request: jobs.Request{Instance: "livonia"}}))
	b, err = os.ReadFile(filepath.Join(s.Dir, "jobs", "livonia.json"))
	require.NoError(t, err)
	for _, k := range []string{"created", "began", "lock_at", "kick_at", "down_at", "updated"} {
		assert.NotContains(t, string(b), `"`+k+`"`, "a zero time is left out")
	}
}

func TestLoadReportsABrokenRecord(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.Save(fullRecord()))
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "jobs", "livonia.json"), []byte("{"), 0o600))
	_, found, err := s.Load("livonia")
	require.Error(t, err)
	assert.False(t, found)
}

func TestFilesAreSecretAndAtomic(t *testing.T) {
	s := newStore(t)
	r := fullRecord()
	require.NoError(t, s.Save(r))
	require.NoError(t, s.PutRequest(r.Request))
	require.NoError(t, s.PutControl("livonia", jobs.Control{JobID: r.ID, Cancel: true}))
	require.NoError(t, s.SetMark("livonia", jobs.Mark{Since: at}))
	require.NoError(t, s.Append("livonia", jobs.Entry{ID: r.ID}))
	unlock, err := s.Lock("livonia")
	require.NoError(t, err)
	unlock()

	files := 0
	require.NoError(t, filepath.WalkDir(s.Dir, func(path string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		fi, err := d.Info()
		require.NoError(t, err)
		if d.IsDir() {
			assert.Equal(t, fs.FileMode(0o750), fi.Mode().Perm(), path)
			return nil
		}
		files++
		assert.Equal(t, fs.FileMode(0o600), fi.Mode().Perm(), path)
		assert.NotContains(t, d.Name(), ".tmp-")
		return nil
	}))
	assert.GreaterOrEqual(t, files, 5)

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(done)
		for i := range 200 {
			r.Note = strings.Repeat("x", 1+(i%2)*100000)
			assert.NoError(t, s.Save(r))
		}
	})
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		got, found, err := s.Load("livonia")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, r.ID, got.ID)
	}
	wg.Wait()
}

func TestTakeRequestRemovesIt(t *testing.T) {
	s := newStore(t)
	want := fullRecord().Request
	require.NoError(t, s.PutRequest(want))
	got, err := s.TakeRequest(want.ID)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	_, err = s.TakeRequest(want.ID)
	require.Error(t, err)

	for _, id := range []string{"", "abc", "../../../etc/passwd", "0123456789abcdeg", "0123456789ABCDEF", "0123456789abcdef0"} {
		_, err := s.TakeRequest(id)
		require.Error(t, err, id)
		require.Error(t, s.PutRequest(jobs.Request{ID: id, Instance: "x"}), id)
	}
}

func TestControlForAnotherJobIsDropped(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.PutControl("x", jobs.Control{JobID: "old", Cancel: true}))
	_, ok := s.TakeControl("x", "new")
	assert.False(t, ok)
	assert.NoFileExists(t, filepath.Join(s.Dir, "jobs", "x.control"))

	want := jobs.Control{JobID: "new", By: "anna", Stop: &jobs.Request{ID: jobs.NewID(), Kind: jobs.KindStop}}
	require.NoError(t, s.PutControl("x", want))
	got, ok := s.TakeControl("x", "new")
	require.True(t, ok)
	assert.Equal(t, want, got)
	_, ok = s.TakeControl("x", "new")
	assert.False(t, ok)

	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "jobs", "x.control"), []byte("{"), 0o600))
	_, ok = s.TakeControl("x", "new")
	assert.False(t, ok)
	assert.NoFileExists(t, filepath.Join(s.Dir, "jobs", "x.control"))
}

// A control must survive an error that has nothing to do with its content.
func TestControlSurvivesAReadError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	s := newStore(t)
	file := filepath.Join(s.Dir, "jobs", "x.control")
	want := jobs.Control{JobID: "new", Cancel: true, By: "anna"}
	require.NoError(t, s.PutControl("x", want))
	require.NoError(t, os.Chmod(file, 0))
	_, ok := s.TakeControl("x", "new")
	assert.False(t, ok)
	require.FileExists(t, file)

	require.NoError(t, os.Chmod(file, 0o600))
	got, ok := s.TakeControl("x", "new")
	require.True(t, ok)
	assert.Equal(t, want, got)
}

func TestLockExcludes(t *testing.T) {
	s := newStore(t)
	unlock, err := s.Lock("x")
	require.NoError(t, err)

	// Save and the control methods must work while the caller holds the lock.
	require.NoError(t, s.Save(jobs.Record{Request: jobs.Request{Instance: "x"}}))
	require.NoError(t, s.PutControl("x", jobs.Control{JobID: "a"}))
	_, ok := s.TakeControl("x", "a")
	require.True(t, ok)
	require.NoError(t, s.Append("x", jobs.Entry{}))

	acquired := make(chan error, 1)
	go func() {
		again, err := s.Lock("x")
		if err == nil {
			again()
		}
		acquired <- err
	}()
	assert.Never(t, func() bool { return len(acquired) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
	unlock()
	require.Eventually(t, func() bool { return len(acquired) > 0 }, 5*time.Second, time.Millisecond)
	require.NoError(t, <-acquired)
}

// Names are unrestricted: no file or lock of one server may be a file of another, or the request directory.
func TestOddNamesDoNotCollide(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.PutRequest(jobs.Request{ID: jobs.NewID(), Instance: "x"}))
	names := []string{"x", "x.json", "x.json.lock", "x.control", "x.lock", "x.log", "requests"}
	for i, name := range names {
		unlock, err := s.Lock(name)
		require.NoError(t, err, name)
		defer unlock() // all held at once: a shared lock file would block here
		require.NoError(t, s.Save(jobs.Record{Request: jobs.Request{Instance: name}, Note: strconv.Itoa(i)}), name)
		require.NoError(t, s.PutControl(name, jobs.Control{JobID: name}), name)
		require.NoError(t, s.SetMark(name, jobs.Mark{By: name}), name)
		require.NoError(t, s.Append(name, jobs.Entry{ID: name}), name)
	}
	for i, name := range names {
		r, found, err := s.Load(name)
		require.NoError(t, err, name)
		require.True(t, found, name)
		assert.Equal(t, strconv.Itoa(i), r.Note, name)
		c, ok := s.TakeControl(name, name)
		require.True(t, ok, name)
		assert.Equal(t, name, c.JobID)
		h, err := s.History(name, 0)
		require.NoError(t, err, name)
		require.Len(t, h, 1, name)
		assert.Equal(t, name, h[0].ID)
	}
}

func TestForget(t *testing.T) {
	s := newStore(t)
	mine, other := jobs.NewID(), jobs.NewID()
	for name, id := range map[string]string{"x": mine, "y": other} {
		require.NoError(t, s.Save(jobs.Record{Request: jobs.Request{Instance: name}}))
		require.NoError(t, s.PutRequest(jobs.Request{ID: id, Instance: name}))
		require.NoError(t, s.PutControl(name, jobs.Control{JobID: id}))
		require.NoError(t, s.SetMark(name, jobs.Mark{}))
		require.NoError(t, s.Append(name, jobs.Entry{}))
		require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "jobs", name+".log"), nil, 0o600))
	}
	require.NoError(t, s.Forget("x"))

	for _, file := range []string{
		"jobs/x.json", "jobs/x.log", "jobs/x.control", "maintenance/x.json", "restarts/x.jsonl",
		"jobs/requests/" + mine + ".json",
	} {
		assert.NoFileExists(t, filepath.Join(s.Dir, file))
	}
	for _, file := range []string{
		"jobs/y.json", "jobs/y.log", "jobs/y.control", "maintenance/y.json", "restarts/y.jsonl",
		"jobs/requests/" + other + ".json",
	} {
		assert.FileExists(t, filepath.Join(s.Dir, file))
	}
}

func TestUnusableDirectoryErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	s := jobs.Store{Dir: file}
	_, _, err := s.Load("x")
	require.Error(t, err)
	_, _, err = s.Mark("x")
	require.Error(t, err)
	_, err = s.History("x", 0)
	require.Error(t, err)
	_, err = s.Lock("x")
	require.Error(t, err)
	require.Error(t, s.Save(jobs.Record{Request: jobs.Request{Instance: "x"}}))
	require.Error(t, s.Append("x", jobs.Entry{}))
	require.Error(t, s.SetMark("x", jobs.Mark{}))
	require.Error(t, s.ClearMark("x"))
	require.Error(t, s.Forget("x"))

	require.Error(t, jobs.Store{}.Save(jobs.Record{Request: jobs.Request{Instance: "x"}}), "no directory")
}

func TestWithoutADirectoryNothingIsWritten(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	var s jobs.Store
	require.Error(t, s.Save(jobs.Record{Request: jobs.Request{Instance: "x"}}))
	require.Error(t, s.Append("x", jobs.Entry{}))
	require.Error(t, s.PutControl("x", jobs.Control{}))
	require.Error(t, s.PutRequest(jobs.Request{ID: jobs.NewID(), Instance: "x"}))
	_, err := s.Lock("x")
	require.Error(t, err)
	left, err := os.ReadDir(wd)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	s := newStore(t)
	r := fullRecord()
	require.NoError(t, s.Save(r))
	require.NoError(t, s.PutRequest(r.Request))
	require.NoError(t, s.PutControl("livonia", jobs.Control{JobID: r.ID}))
	require.NoError(t, s.SetMark("livonia", jobs.Mark{By: "anna"}))
	require.NoError(t, s.Append("livonia", jobs.Entry{ID: r.ID}))
	readOnly(t, s)

	got, found, err := s.Load("livonia")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, r, got)
	m, found, err := s.Mark("livonia")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "anna", m.By)
	h, err := s.History("livonia", 0)
	require.NoError(t, err)
	assert.Len(t, h, 1)

	require.Error(t, s.Save(r))
	require.Error(t, s.PutRequest(r.Request))
	_, err = s.TakeRequest(r.ID)
	require.Error(t, err)
	require.Error(t, s.PutControl("livonia", jobs.Control{}))
	require.Error(t, s.SetMark("livonia", jobs.Mark{}))
	require.Error(t, s.ClearMark("livonia"))
	require.Error(t, s.Append("livonia", jobs.Entry{}))
	require.Error(t, s.Forget("livonia"))
}

// readOnly takes the write permission from every directory of the store until the test ends.
func readOnly(t *testing.T, s jobs.Store) {
	t.Helper()
	var dirs []string
	require.NoError(t, filepath.WalkDir(s.Dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return err
	}))
	for _, dir := range dirs {
		require.NoError(t, os.Chmod(dir, 0o500))
	}
	t.Cleanup(func() {
		for _, dir := range dirs {
			_ = os.Chmod(dir, 0o700) // so that the temporary directory can be removed
		}
	})
}

func TestLogPath(t *testing.T) {
	s := newStore(t)
	assert.Equal(t, filepath.Join(s.Dir, "jobs", "x.log"), s.LogPath("x"))
	assert.Empty(t, s.LogPath("../x"))
}
