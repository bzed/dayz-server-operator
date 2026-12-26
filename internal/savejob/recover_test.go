// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/savejob"
)

func TestRecoverWithoutARecord(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	rec, err := e.runner().Recover(t.Context())
	require.NoError(t, err)
	assert.Equal(t, savejob.Record{}, rec, "no record, nothing to close")
}

func TestRecoverKeepsAFinalRecord(t *testing.T) {
	t.Parallel()
	for _, phase := range []savejob.Phase{savejob.PhaseDone, savejob.PhaseFailed, savejob.PhaseCancelled} {
		e := newEnv(t)
		// The branch cannot be asked at all: a record that ended needs no question.
		require.NoError(t, os.Rename(e.repo.bare, e.repo.bare+"-away"))
		want := savejob.Record{
			Request: savejob.Request{ID: "0123456789abcdef", Message: "a save"},
			Phase:   phase,
			Commit:  strings.Repeat("c", 40),
			Pushed:  true,
		}
		require.NoError(t, e.store.Save(want))

		got, err := e.runner().Recover(t.Context())
		require.NoError(t, err, "phase %s", phase)
		assert.Equal(t, phase, got.Phase)
		assert.Equal(t, want.Commit, got.Commit)
		assert.Equal(t, want.Message, got.Message)
	}
}

func TestRecoverWithoutACommit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	require.NoError(t, e.store.Save(savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhaseDownloading,
	}))

	got, err := e.runner().Recover(t.Context())
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.False(t, got.Pushed)
	assert.Contains(t, got.Error, "the job ended before the change was in git")

	onDisk, found, lerr := e.store.Load()
	require.NoError(t, lerr)
	require.True(t, found)
	assert.Equal(t, savejob.PhaseFailed, onDisk.Phase, "the closed record is on disk")
	assert.True(t, onDisk.Final())
}

func TestRecoverACancelledSave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	require.NoError(t, e.store.Save(savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhaseFetching,
	}))
	require.NoError(t, e.store.PutCancel("0123456789abcdef"))

	got, err := e.runner().Recover(t.Context())
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseCancelled, got.Phase, "somebody asked the save to end")
}

func TestRecoverACommitInTheBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.repo.write(t, "instances/chernarus/notes.txt", "a note\n")
	inTheBranch := e.repo.commit(t, "chernarus: a note")
	require.NoError(t, e.store.Save(savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhasePushing,
		Commit:  inTheBranch,
	}))

	got, err := e.runner().Recover(t.Context())
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.True(t, got.Pushed, "the branch has the commit")
	assert.True(t, got.Stuck(), "saved in git, not on the servers yet")
	assert.Contains(t, got.Error, "the change is in git, but the job ended before the servers had it")
	assert.Equal(t, inTheBranch, got.Commit)
}

func TestRecoverACommitTheBranchDoesNotHave(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// A commit that only the work clone has: it never reached the branch.
	e.repo.write(t, "instances/chernarus/notes.txt", "a note\n")
	runGit(t, e.repo.work, "add", "-A")
	runGit(t, e.repo.work, "commit", "-q", "-m", "not pushed")
	orphan := e.repo.tip(t, "HEAD")
	require.NoError(t, e.store.Save(savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhasePushing,
		Commit:  orphan,
	}))

	got, err := e.runner().Recover(t.Context())
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.False(t, got.Pushed, "the change never reached the branch")
	assert.Contains(t, got.Error, "the job ended before the change was in git")
}

func TestRecoverCannotAskTheBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	want := savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhasePushing,
		Commit:  strings.Repeat("a", 40),
	}
	require.NoError(t, e.store.Save(want))
	require.NoError(t, os.Rename(e.repo.bare, e.repo.bare+"-away"))

	_, err := e.runner().Recover(t.Context())
	require.Error(t, err, "the caller has to try again later")

	onDisk, found, lerr := e.store.Load()
	require.NoError(t, lerr)
	require.True(t, found)
	assert.Equal(t, savejob.PhasePushing, onDisk.Phase, "the record is not final")
	assert.Empty(t, onDisk.Error, "nothing was decided")
}

func TestRecoverAPushedRecordNeedsNoQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	want := savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"},
		Phase:   savejob.PhaseApplying,
		Commit:  strings.Repeat("a", 40),
		Pushed:  true,
	}
	require.NoError(t, e.store.Save(want))
	require.NoError(t, os.Rename(e.repo.bare, e.repo.bare+"-away"))

	got, err := e.runner().Recover(t.Context())
	require.NoError(t, err, "a record that says pushed needs no question to the branch")
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.True(t, got.Stuck())
	assert.Contains(t, got.Error, "the change is in git, but the job ended before the servers had it")
}
