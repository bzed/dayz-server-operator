// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/resolve"
)

func (e *env) inst(name string) *resolve.Instance {
	e.t.Helper()
	i, err := resolve.Resolve(e.opts.Cfg, e.tree(), name)
	require.NoError(e.t, err)
	return i
}

func TestWaitingAfterApply(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
	assert.Empty(t, Waiting(e.inst("x")), "just started")

	e.localMod("tools", "g2")
	e.install("dayz-stable", "2")
	assert.Equal(t, []string{"@tools"}, Waiting(e.inst("x")), "a new build is not in it")
	e.opts.Deploy = []string{"x"} // what `dzo instance apply` does
	e.sync(false)
	assert.Equal(t, []string{"build"}, Pending(e.inst("x")), "the unit has g2")
	assert.Equal(t, []string{"@tools"}, Waiting(e.inst("x")), "the server still runs g1")
	g, ok := Running(e.inst("x"))
	require.True(t, ok)
	assert.Equal(t, Gens{Build: "1", Mods: map[string]string{"@tools": "g1"}}, g)

	require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))), "the next start")
	assert.Empty(t, Waiting(e.inst("x")))
	fi, err := os.Stat(filepath.Join(e.inst("x").Paths.Runtime, "running.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), fi.Mode().Perm())
}

func TestWaitingWithoutARunningRecord(t *testing.T) {
	e := newEnv(t)
	assert.Nil(t, Waiting(e.inst("x")), "never deployed")
	e.sync(false)
	e.localMod("tools", "g2")
	assert.Equal(t, []string{"@tools"}, Waiting(e.inst("x")), "compared with the unit")
	e.opts.Deploy = []string{"x"}
	e.sync(false)
	assert.Empty(t, Waiting(e.inst("x")))
}

func TestWaitingIgnoresAModThatIsNotInstalled(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
	i := e.inst("x")
	i.Mods[0].Generation = ""
	assert.Empty(t, Waiting(i), "there is nothing to install")
}

// ListChanged compares the list with what the server ran, by name: another order or another generation is no
// change, and a server that was never deployed has nothing to compare with.
func TestListChanged(t *testing.T) {
	t.Run("no record of a run", func(t *testing.T) {
		e := newEnv(t)
		added, removed := ListChanged(e.inst("x"))
		assert.Empty(t, added)
		assert.Empty(t, removed)
	})

	e := newEnv(t)
	e.sync(false)
	// list is the mod list of x as the instance resolves it, each mod as "@tools=g1".
	list := func(mods ...string) *resolve.Instance {
		i := e.inst("x")
		i.Mods = nil
		for _, m := range mods {
			name, gen, _ := strings.Cut(m, "=")
			i.Mods = append(i.Mods, resolve.Mod{Name: name, Generation: gen})
		}
		return i
	}
	for name, tc := range map[string]struct {
		ran     map[string]string
		list    []string
		added   []string
		removed []string
	}{
		"a mod that the server did not run": {map[string]string{"@tools": "g1"}, []string{"@more=m1", "@tools=g1"}, []string{"@more"}, nil},
		"a mod that is not in the list":     {map[string]string{"@more": "m1", "@tools": "g1"}, []string{"@tools=g1"}, nil, []string{"@more"}},
		"both at once":                      {map[string]string{"@more": "m1", "@tools": "g1"}, []string{"@tools=g1", "@new=n1"}, []string{"@new"}, []string{"@more"}},
		"another order":                     {map[string]string{"@more": "m1", "@tools": "g1"}, []string{"@tools=g1", "@more=m1"}, nil, nil},
		"another generation":                {map[string]string{"@tools": "g1"}, []string{"@tools=g2"}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, RecordRunning(e.inst("x"), Gens{Build: "1", Mods: tc.ran}))
			added, removed := ListChanged(list(tc.list...))
			assert.Equal(t, tc.added, added)
			assert.Equal(t, tc.removed, removed)
		})
	}
}

func TestWaitingFilesAndStarted(t *testing.T) {
	e := newEnv(t)
	assert.True(t, Started(e.inst("x")).IsZero())
	e.sync(false)
	require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
	assert.False(t, Started(e.inst("x")).IsZero())
	files := WaitingFiles(e.opts.Cfg, e.inst("x"))
	require.Len(t, files, 3)
	for _, f := range files {
		_, err := os.Lstat(f)
		require.NoError(t, err)
	}
	link, err := os.Readlink(files[2])
	require.NoError(t, err)
	assert.Equal(t, "g1", link)
	i := e.inst("x")
	i.Mods[0].Local, i.Mods[0].ID, i.Product.WorkshopAppID = "", 42, 7
	assert.Contains(t, WaitingFiles(e.opts.Cfg, i)[2], "workshop/7/42/")
}
