// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (e *env) dropIn(name string) string {
	return filepath.Join(e.data, "u", "dzo-"+name+".service.d", "10-dzo-maintenance.conf")
}

func (e *env) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.data, rel))
	require.NoError(e.t, err)
	return string(b)
}

func (e *env) condition(name string) string {
	return Header + "[Unit]\nConditionPathExists=!" + filepath.Join(e.opts.Cfg.Paths.DB, "maintenance", name+".json") + "\n"
}

func TestRestartTimerCarriesItsTimeline(t *testing.T) {
	e := newEnv(t)
	e.opts.ConfigPath = "/srv/c.yaml"
	e.yaml("announce: {minutes: 30, lock: 7, kick: 3}}\nbackup", "announce: {minutes: 30, lock: 7, kick: 3, text: \"see you\"}}\nbackup")
	e.sync(false)
	service := e.read("u/dzo-restart-x.service")
	const exec = "/usr/bin/dzo restart x --scheduled --minutes 30 --lock 7 --kick 3 --config /srv/c.yaml"
	assert.Contains(t, service, "\nExecStart="+exec+"\n")
	assert.NotContains(t, service, "see you", "a text never goes on a command line")
	assert.Contains(t, e.read("u/dzo-restart-x.timer"), "\nAccuracySec=1s\n")

	// The next restart of systemd is the next elapse of the timer and the countdown of that line.
	write(t, filepath.Join(e.data, "systemctl"), "#!/bin/sh\ncat <<'END'\n"+
		"Id=dzo-restart-x.timer\nLoadState=loaded\nNextElapseUSecRealtime=@1800000000\n\n"+
		"Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]="+exec+" ; ignore_errors=no }\nEND\n")
	s, err := e.lc.NextRestart(t.Context(), "x")
	require.NoError(t, err)
	require.True(t, s.Known)
	assert.Equal(t, time.Unix(1800000000, 0).Add(30*time.Minute), s.Next)
}

func TestTheWatchdogTimer(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	tm := e.read("u/dzo-watchdog.timer")
	assert.Contains(t, tm, "\nOnCalendar=minutely\nAccuracySec=1s\nPersistent=false\n")
	assert.Contains(t, e.read("u/dzo-watchdog.service"), "\nExecStart=/usr/bin/dzo watchdog\n")
	assert.Contains(t, strings.Join(e.calls(), "\n"), "dzo-watchdog.timer")
	assert.NotContains(t, e.read("u/dzo-status.timer"), "AccuracySec", "the others keep systemd's default")
}

func TestMaintenanceDropIn(t *testing.T) {
	for name, remote := range map[string]bool{"quadlet": false, "supervised": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if remote {
				e.remote()
			}
			e.sync(false)
			b, err := os.ReadFile(e.dropIn("x"))
			require.NoError(t, err)
			assert.Equal(t, e.condition("x"), string(b))
			b, err = os.ReadFile(e.dropIn("y"))
			require.NoError(t, err, "also for a server that is not installed")
			assert.Equal(t, e.condition("y"), string(b))
			assert.NoDirExists(t, filepath.Join(e.opts.Cfg.Paths.Instances, "y"), "its data directory is for dzo instance create")
		})
	}
	t.Run("a percent sign is one for systemd too and a space needs no quotes", func(t *testing.T) {
		e := newEnv(t)
		e.opts.Cfg.Paths.DB = filepath.Join(e.data, "my db%h")
		e.sync(false)
		b, err := os.ReadFile(e.dropIn("x"))
		require.NoError(t, err)
		assert.Contains(t, string(b), "\nConditionPathExists=!"+e.data+"/my db%%h/maintenance/x.json\n")
	})
	t.Run("a dry run only says it", func(t *testing.T) {
		e := newEnv(t)
		res := e.sync(true)
		assert.Contains(t, res.Written, e.dropIn("x"))
		assert.NoFileExists(t, e.dropIn("x"))
	})
}

func TestDropInOfARemovedServerGoes(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	require.NoError(t, os.RemoveAll(filepath.Join(e.data, "site", "instances", "y")))
	res := e.sync(false)
	assert.Contains(t, res.Removed, e.dropIn("y"))
	assert.NoDirExists(t, filepath.Dir(e.dropIn("y")))
	assert.FileExists(t, e.dropIn("x"))

	// A file of the admin stays, and so does the directory for it. A directory without a file of dzo
	// is not touched.
	own := filepath.Join(filepath.Dir(e.dropIn("x")), "50-mine.conf")
	write(t, own, "[Service]\n")
	empty := filepath.Join(e.data, "u", "dzo-z.service.d")
	require.NoError(t, os.MkdirAll(empty, 0o750))
	require.NoError(t, os.RemoveAll(filepath.Join(e.data, "site", "instances", "x")))
	e.sync(false)
	assert.NoFileExists(t, e.dropIn("x"))
	assert.FileExists(t, own)
	assert.DirExists(t, empty)
	assert.NotContains(t, strings.Join(e.calls(), "\n"), "10-dzo-maintenance", "a drop-in is not disabled")
}

func TestDropInDoesNotTouchAHeldUnit(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	unit := e.unit()
	require.NoError(t, os.RemoveAll(filepath.Dir(e.dropIn("x"))))
	e.localMod("tools", "g2")
	calls := len(e.calls())
	res := e.sync(false)
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "keeps the generations", "x is held back")
	assert.Equal(t, []string{e.dropIn("x")}, res.Written)
	assert.Equal(t, unit, e.unit())
	assert.FileExists(t, e.dropIn("x"))
	assert.Contains(t, e.calls()[calls], "daemon-reload")
	assert.Empty(t, unread(e.opts), "the unit of the server did not change")

	require.NoError(t, os.RemoveAll(filepath.Join(e.data, "site", "instances", "y")))
	calls = len(e.calls())
	e.sync(false)
	assert.Contains(t, e.calls()[calls], "daemon-reload", "for a removed drop-in too")
}

// instance remove takes no lock, so a file can go between the look at it and its removal.
func TestAStaleUnitThatIsGoneAlready(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	stale := filepath.Join(e.data, "u", "dzo-gone.timer")
	require.NoError(t, syscall.Mkfifo(stale, 0o600)) // the sync waits for its content
	removed := make(chan error, 1)
	go func() {
		f, err := os.OpenFile(stale, os.O_WRONLY, 0)
		if err == nil {
			_, err = f.WriteString(Header)
			err = errors.Join(err, os.Remove(stale), f.Close())
		}
		removed <- err
	}()
	res := e.sync(false)
	require.NoError(t, <-removed)
	assert.Equal(t, []string{stale}, res.Removed)
	assert.Contains(t, strings.Join(e.calls(), "\n"), "disable --now dzo-gone.timer")
}

func TestParallelSyncs(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	// The server y is removed, and the schedules of x.
	require.NoError(t, os.RemoveAll(filepath.Join(e.data, "site", "instances", "y")))
	e.yaml("backup: {schedule: [\"00:00\", \"Sat 12:30\"]}\n", "")
	for i := range 20 {
		write(t, filepath.Join(e.data, "u", "dzo-gone"+strings.Repeat("x", i)+".timer"), Header)
		write(t, filepath.Join(e.data, "u", "dzo-gone"+strings.Repeat("x", i)+".service.d", "10-dzo-maintenance.conf"), Header)
	}
	tree := e.tree()
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = Sync(t.Context(), e.opts, tree, e.lc, false) })
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	left, err := filepath.Glob(filepath.Join(e.data, "u", "dzo-*"))
	require.NoError(t, err)
	for _, f := range left {
		assert.NotContains(t, f, "gone")
		assert.NotContains(t, f, "dzo-backup-x")
		assert.NotContains(t, f, "dzo-y.")
	}
	assert.FileExists(t, e.dropIn("x"))
	res := e.sync(false)
	assert.Empty(t, res.Written)
	assert.Empty(t, res.Removed)
}
