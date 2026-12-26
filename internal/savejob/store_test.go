// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

var (
	at    = time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	later = at.Add(90 * time.Second)
)

// newStore is a Store in a directory of its own.
func newStore(t *testing.T) savejob.Store {
	t.Helper()
	return savejob.Store{Dir: filepath.Join(t.TempDir(), "db")}
}

// saveFile is the path of one file of a save below the store.
func saveFile(dir, name string) string {
	return filepath.Join(dir, "save", name)
}

func TestARequestIsTakenOnce(t *testing.T) {
	s := newStore(t)
	want := savejob.Request{
		ID:      "0123456789abcdef",
		Actor:   "anna",
		Author:  "Anna",
		Message: "livonia: switch off Early Winter",
		Base:    strings.Repeat("a", 40),
		Edits: []configedit.Edit{
			{Instance: "livonia", Action: configedit.ModOff, Mod: "3808737783"},
			{Instance: "livonia", Action: configedit.Set, Setting: "map", Value: json.RawMessage(`"m"`)},
		},
	}
	require.NoError(t, s.PutRequest(want), "PutRequest")

	got, err := s.TakeRequest(want.ID)
	require.NoError(t, err, "TakeRequest")
	assert.Equal(t, want, got)

	_, err = s.TakeRequest(want.ID)
	require.ErrorIs(t, err, fs.ErrNotExist, "a request is taken by one caller only")
}

func TestARequestForAnotherSaveStays(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.PutRequest(savejob.Request{ID: "aaaa", Message: "mine"}))

	_, err := s.TakeRequest("bbbb")
	require.Error(t, err, "another id is not the request")
	assert.NoFileExists(t, saveFile(s.Dir, "x"))
	assert.FileExists(t, saveFile(s.Dir, "request.json"), "the request of the other save stays")

	got, err := s.TakeRequest("aaaa")
	require.NoError(t, err, "the request is still there")
	assert.Equal(t, "mine", got.Message)
}

func TestAnInvalidIDIsRefused(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"", "a/b", "../x", "a\nb", strings.Repeat("a", 65)} {
		require.Error(t, s.PutRequest(savejob.Request{ID: id}), "PutRequest %q", id)
		_, err := s.TakeRequest(id)
		require.Error(t, err, "TakeRequest %q", id)
		require.Error(t, s.PutCancel(id), "PutCancel %q", id)
		assert.False(t, s.Cancelled(id), "Cancelled %q", id)
	}
	assert.NoDirExists(t, s.Dir, "nothing was written")
}

func TestTheRecordRoundTrips(t *testing.T) {
	s := newStore(t)
	conflict := savejob.Conflict{
		Edit: configedit.Edit{Instance: "livonia", Action: configedit.ModOn, Mod: "3808737783"},
		By: site.Commit{
			ID: strings.Repeat("b", 40), Author: "Bob", Subject: "chernarus: add a mod",
			Time: at, Files: []string{"instances/chernarus/instance.yaml"},
		},
		Theirs: []configedit.DiffLine{{Op: "-", Text: "  - {id: 1}"}, {Op: "+", Text: "  - {id: 2}"}},
		Yours:  []configedit.DiffLine{{Op: "-", Text: "  - {id: 1}"}},
	}
	want := savejob.Record{
		Request: savejob.Request{
			ID: "0123456789abcdef", Actor: "anna", Author: "Anna",
			Message: "livonia: switch off Early Winter", Base: strings.Repeat("a", 40),
			Edits: []configedit.Edit{{Instance: "livonia", Action: configedit.ModOff, Mod: "3808737783"}},
		},
		Phase:    savejob.PhaseFailed,
		Began:    at,
		Updated:  later,
		Ended:    later.Add(time.Second),
		Download: &savejob.Download{Mod: "3808737783", Title: "HASHIMA", Done: 3, Total: 10, Waiting: true},
		Round:    2,
		Commit:   strings.Repeat("c", 40),
		Pushed:   true,
		Along: []site.Commit{{
			ID: strings.Repeat("d", 40), Author: "Bob", Subject: "chernarus: a mod",
			Time: at, Files: []string{"instances/chernarus/instance.yaml"},
		}},
		Conflict: []savejob.Conflict{conflict},
		Warnings: []string{"3808737783 is installed already"},
		Error:    "the save was stopped",
		Audited:  true,
	}
	require.NoError(t, s.Save(want), "Save")

	got, found, err := s.Load()
	require.NoError(t, err, "Load")
	require.True(t, found, "Load finds the record")

	// The record that the same JSON gives, so that a time does not differ in its form.
	data, err := json.Marshal(want)
	require.NoError(t, err)
	var round savejob.Record
	require.NoError(t, json.Unmarshal(data, &round))
	assert.Equal(t, round, got)

	assert.Equal(t, want.Message, got.Message, "the request is embedded flat")
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.Equal(t, []int{3, 10}, []int{got.Download.Done, got.Download.Total})
	require.Len(t, got.Conflict, 1)
	assert.Equal(t, "Bob", got.Conflict[0].By.Author)
	assert.Equal(t, []configedit.DiffLine{{Op: "-", Text: "  - {id: 1}"}}, got.Conflict[0].Yours)
	assert.True(t, got.Stuck(), "failed, and in git")
}

func TestAnEmptyStoreHasNoRecord(t *testing.T) {
	s := newStore(t)
	_, found, err := s.Load()
	require.NoError(t, err)
	assert.False(t, found)
	assert.NoDirExists(t, s.Dir, "reading writes nothing")
}

func TestTheFilesArePrivate(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.Save(savejob.Record{Phase: savejob.PhaseFetching}))
	require.NoError(t, s.PutRequest(savejob.Request{ID: "aaaa"}))
	require.NoError(t, s.PutCancel("aaaa"))

	dir, err := os.Stat(filepath.Join(s.Dir, "save"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o750), dir.Mode().Perm(), "the directory is not open for others")
	for _, name := range []string{"record.json", "request.json", "cancel.json"} {
		info, err := os.Stat(saveFile(s.Dir, name))
		require.NoError(t, err, name)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
	}
}

func TestABrokenFileIsAnError(t *testing.T) {
	tests := []struct {
		name string
		file string
		body string
	}{
		{"a record that is not JSON", "record.json", "{not json"},
		{"a record that is not an object", "record.json", "[]"},
		{"a record with a field of the wrong type", "record.json", `{"phase": 7}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			require.NoError(t, os.MkdirAll(filepath.Join(s.Dir, "save"), 0o750))
			require.NoError(t, os.WriteFile(saveFile(s.Dir, tc.file), []byte(tc.body), 0o600))
			_, found, err := s.Load()
			require.Error(t, err, "Load")
			assert.False(t, found)
		})
	}
}

func TestAnOversizedFileIsAnError(t *testing.T) {
	s := newStore(t)
	require.NoError(t, os.MkdirAll(filepath.Join(s.Dir, "save"), 0o750))
	big := make([]byte, 1<<20+1)
	for i := range big {
		big[i] = ' '
	}
	// A record of more than a megabyte: the limit far above any record of a save.
	require.NoError(t, os.WriteFile(saveFile(s.Dir, "record.json"), append([]byte(`{"error":"`), append(big, '"', '}')...), 0o600))
	_, _, err := s.Load()
	require.ErrorIs(t, err, safefs.ErrTooLarge, "an oversized record is refused, not read")

	require.NoError(t, os.WriteFile(saveFile(s.Dir, "request.json"), big, 0o600))
	_, err = s.TakeRequest("aaaa")
	require.ErrorIs(t, err, safefs.ErrTooLarge)
	assert.FileExists(t, saveFile(s.Dir, "request.json"), "a request that could not be read stays")
}

func TestACancelCountsOnlyForItsSave(t *testing.T) {
	s := newStore(t)
	assert.False(t, s.Cancelled("aaaa"), "no cancel file, no cancel")

	require.NoError(t, s.PutCancel("bbbb"))
	assert.False(t, s.Cancelled("aaaa"), "the cancel of another save does not count")
	assert.True(t, s.Cancelled("bbbb"))

	// A cancel stays after it was read: a save that wrote it may be asked again
	// about the same id.
	assert.True(t, s.Cancelled("bbbb"), "the cancel is kept")

	require.NoError(t, os.WriteFile(saveFile(s.Dir, "cancel.json"), []byte("{not json"), 0o600))
	assert.False(t, s.Cancelled("bbbb"), "a broken cancel counts for nobody")
}

func TestStuckAndFinal(t *testing.T) {
	tests := []struct {
		phase  savejob.Phase
		pushed bool
		final  bool
		stuck  bool
	}{
		{savejob.PhaseFetching, false, false, false},
		{savejob.PhaseDownloading, false, false, false},
		{savejob.PhaseChecking, false, false, false},
		{savejob.PhasePushing, false, false, false},
		{savejob.PhasePushing, true, false, false},
		{savejob.PhaseApplying, true, false, false},
		{savejob.PhaseDone, true, true, false},
		{savejob.PhaseFailed, false, true, false},
		{savejob.PhaseFailed, true, true, true},
		{savejob.PhaseCancelled, false, true, false},
	}
	for _, tc := range tests {
		r := savejob.Record{Phase: tc.phase, Pushed: tc.pushed}
		assert.Equal(t, tc.final, r.Final(), "Final of %s (pushed %v)", tc.phase, tc.pushed)
		assert.Equal(t, tc.stuck, r.Stuck(), "Stuck of %s (pushed %v)", tc.phase, tc.pushed)
	}
}

func TestTheRecordStaysSmall(t *testing.T) {
	s := newStore(t)
	along := make([]site.Commit, 0, 200)
	for range 200 {
		files := make([]string, 0, 50)
		for j := range 50 {
			files = append(files, "instances/s"+strings.Repeat("x", j)+"/instance.yaml")
		}
		along = append(along, site.Commit{ID: strings.Repeat("a", 40), Author: "Ann", Subject: "a commit", Files: files})
	}
	warnings := make([]string, 0, 200)
	for range 200 {
		warnings = append(warnings, "3808737783 is installed already")
	}
	theirs := make([]configedit.DiffLine, 0, 500)
	for range 500 {
		theirs = append(theirs, configedit.DiffLine{Op: "-", Text: "  - {id: 3808737783}  # HASHIMA"})
	}
	long := strings.Repeat("ä", 5000) // cut at a border between two characters
	require.NoError(t, s.Save(savejob.Record{
		Phase:    savejob.PhaseFailed,
		Along:    along,
		Warnings: warnings,
		Error:    long,
		Conflict: []savejob.Conflict{{Edit: configedit.Edit{Action: configedit.ModOff}, Theirs: theirs, Yours: theirs}},
	}))

	got, found, err := s.Load()
	require.NoError(t, err, "a bounded record is still readable")
	require.True(t, found)
	assert.Len(t, got.Along, 50, "at most 50 commits of others")
	assert.Len(t, got.Along[0].Files, 20, "at most 20 files of a commit")
	assert.Len(t, got.Warnings, 50, "at most 50 warnings")
	assert.LessOrEqual(t, len(got.Error), 4<<10, "the error is cut")
	assert.True(t, strings.HasPrefix(got.Error, "ä"), "the cut leaves the beginning")
	assert.Equal(t, strings.ToValidUTF8(got.Error, ""), got.Error, "the cut is at a border between characters")
	require.Len(t, got.Conflict, 1)
	assert.Len(t, got.Conflict[0].Theirs, 100, "at most 100 lines of a side")
	assert.Len(t, got.Conflict[0].Yours, 100)
}

// A record is read with a limit of 1 MiB: a save with many long conflicts is cut down to
// less than that, whatever the site holds.
func TestAHugeRecordIsStillReadable(t *testing.T) {
	s := newStore(t)
	long := strings.Repeat("ä", 1000)
	conflicts := make([]savejob.Conflict, 0, 40)
	for range 40 {
		side := make([]configedit.DiffLine, 0, 100)
		for range 100 {
			side = append(side, configedit.DiffLine{Op: "-", Text: long})
		}
		conflicts = append(conflicts, savejob.Conflict{Edit: configedit.Edit{Action: configedit.ModOff}, Theirs: side, Yours: side})
	}
	require.NoError(t, s.Save(savejob.Record{
		Phase: savejob.PhaseFailed, Conflict: conflicts, Error: "the save was stopped",
	}))

	got, found, err := s.Load()
	require.NoError(t, err, "the record is written small enough to be read")
	require.True(t, found)
	assert.NotEmpty(t, got.Conflict, "the first conflicts stay")
	assert.Less(t, len(got.Conflict), 40, "the conflicts that do not fit are dropped")
	assert.Equal(t, "the save was stopped", got.Error, "what the save says is not cut")
	info, err := os.Stat(saveFile(s.Dir, "record.json"))
	require.NoError(t, err)
	assert.Less(t, info.Size(), int64(1<<20))
}
