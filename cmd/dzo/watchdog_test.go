// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/resolve"
)

// alerted sends the alerts of a site to the test, and returns those that came.
func (e *cliEnv) alerted() func() string {
	e.t.Helper()
	var got syncBuf
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(&got, r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	e.t.Cleanup(srv.Close)
	b, err := os.ReadFile(e.cfgPath)
	require.NoError(e.t, err)
	writeFile(e.t, e.cfgPath, string(b)+"notify:\n  discord: [{name: default, url: \""+srv.URL+"\"}]\n")
	return got.String
}

// died leaves the record of a job of a server without its unit.
func (e *cliEnv) died(name string, kind jobs.Kind, phase jobs.Phase) {
	e.t.Helper()
	e.running(name, kind, phase)
	require.NoError(e.t, os.Remove(filepath.Join(e.dir, "unit-"+name)))
}

func TestWatchdogCommandGoesOnAfterAnError(t *testing.T) {
	t.Run("one server", func(t *testing.T) {
		e := newCLIEnv(t, allSite(t))
		alerts := e.alerted()
		e.put("fails-x", "")
		e.died("x", jobs.KindRestart, jobs.PhaseDeploying)
		e.died("y", jobs.KindRestart, jobs.PhaseLocked)
		out, err := e.run("watchdog")
		require.ErrorContains(t, err, "1 instance(s)")
		assert.Equal(t, 1, exitCode(err))
		assert.Contains(t, out, "x: jobs: the job of x was not started")
		assert.True(t, e.record("x").Relaunched)
		assert.Equal(t, jobs.PhaseInterrupted, e.record("y").Phase)
		assert.Contains(t, alerts(), "job of x failed: the restart: ")
		assert.Contains(t, alerts(), "job of y failed: the restart: ")

		// The second time the server is started without the job.
		_, err = e.run("watchdog")
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseFailed, e.record("x").Phase)
		assert.Contains(t, e.systemctl(), "--user start --no-block dzo-x.service")
		assert.NotContains(t, e.systemctl(), "dzo-y.service")

		out, err = e.run("watchdog")
		require.NoError(t, err)
		assert.Empty(t, out, "it is quiet when nothing is wrong")
	})
	t.Run("a site that does not load", func(t *testing.T) {
		e := newCLIEnv(t, allSite(t))
		alerts := e.alerted()
		writeFile(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), "bogus: [\n")
		e.put("state", "active")
		e.died("x", jobs.KindRestart, jobs.PhaseLocked)
		require.NoError(t, e.store.SetMark("gone", jobs.Mark{}))
		out, err := e.run("watchdog")
		require.NoError(t, err)
		assert.Contains(t, out, "y/instance.yaml")
		assert.Equal(t, jobs.PhaseInterrupted, e.record("x").Phase)
		assert.Contains(t, e.record("x").Error, "may still be locked", "RCon needs the site")
		assert.Contains(t, alerts(), "may still be locked")
		_, marked, err := e.store.Mark("gone")
		require.NoError(t, err)
		assert.False(t, marked, "the server runs")
	})
}

func TestWatchdogUnlocksOverRCon(t *testing.T) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	commands := make(chan string, 8)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, err := conn.ReadFromUDP(buf)
			switch {
			case err != nil:
				return
			case n >= 8 && buf[7] == 0x00:
				_, _ = conn.WriteToUDP(loginOK(), remote)
			case n >= 9 && buf[7] == 0x01:
				if n > 9 { // an empty one keeps the connection
					commands <- string(buf[9:n])
				}
				_, _ = conn.WriteToUDP(commandOK(buf[8], ""), remote)
			}
		}
	}()
	e := newCLIEnv(t, allSite(t))
	yaml := filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
	b, err := os.ReadFile(yaml)
	require.NoError(t, err)
	writeFile(t, yaml, strings.Replace(string(b), "rcon: 2306", "rcon: "+strconv.Itoa(conn.LocalAddr().(*net.UDPAddr).Port), 1))
	e.put("state", "active")
	e.died("x", jobs.KindRestart, jobs.PhaseLocked)
	out, err := e.run("watchdog")
	require.NoError(t, err, out)
	assert.Equal(t, "#unlock", <-commands)
	assert.Equal(t, "the job died in the phase locked; the server runs", e.record("x").Error)
	assert.Equal(t, jobs.PhaseInterrupted, e.record("x").Phase)
}

// The unit has the update already (dzo instance apply), and the job died twice before its hook and snapshot.
func TestWatchdogStartsWithoutTheUpdate(t *testing.T) {
	dead := func(t *testing.T, change func(r *jobs.Record)) *jobEnv {
		t.Helper()
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		e.apply()
		require.Contains(t, e.loaded(), "/tools/g2:")
		r := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseDeploying, Relaunched: true}
		change(&r)
		require.NoError(t, e.store.Save(r))
		return e
	}
	t.Run("put back", func(t *testing.T) {
		e := dead(t, func(*jobs.Record) {})
		out, err := runCmd(t, "watchdog", "--config", e.cfgPath)
		require.NoError(t, err, out)
		assert.Equal(t, "active", e.state())
		assert.Contains(t, e.loaded(), "/tools/g1:")
		assert.Equal(t, jobs.PhaseFailed, e.record().Phase)
	})
	t.Run("the update was allowed", func(t *testing.T) {
		e := dead(t, func(r *jobs.Record) { r.Points = []string{pointUnits} })
		_, err := runCmd(t, "watchdog", "--config", e.cfgPath)
		require.NoError(t, err)
		assert.Equal(t, "active", e.state())
		assert.Contains(t, e.loaded(), "/tools/g2:")
	})
	t.Run("not put back", func(t *testing.T) {
		e := dead(t, func(*jobs.Record) {})
		e.let("reload-fails", true)
		_, err := runCmd(t, "watchdog", "--config", e.cfgPath)
		require.NoError(t, err)
		assert.Equal(t, "inactive", e.state())
		assert.Contains(t, e.record().Error, "the server stays down")
		assert.Contains(t, e.record().Error, "daemon-reload")
	})
	t.Run("an upgrade", func(t *testing.T) {
		e := dead(t, func(r *jobs.Record) { r.Build, r.PrevBuild = "2", "1" })
		require.NoError(t, resolve.PinBuild(e.inst().Paths.Runtime, "2"))
		out, err := runCmd(t, "watchdog", "--config", e.cfgPath)
		require.NoError(t, err, out)
		assert.Equal(t, "1", e.pin())
		assert.Equal(t, "active", e.state())
	})
}

func TestWatchdogStartsAfterAReboot(t *testing.T) {
	e := newCLIEnv(t, allSite(t))
	e.put("stays-y", "")
	require.NoError(t, e.store.SetMark("y", jobs.Mark{BootID: "another", StartAfterReboot: true}))
	require.NoError(t, e.store.SetMark("x", jobs.Mark{BootID: "another"}))
	_, err := e.run("watchdog")
	require.NoError(t, err)
	r := e.request("y")
	assert.Equal(t, jobs.KindStart, r.Kind)
	assert.Equal(t, jobs.ReasonReboot, r.Reason)
	assert.Equal(t, "watchdog", r.Source)
	assert.NoFileExists(t, filepath.Join(e.dir, "request-x.json"))
}

func TestWatchdogRunsOnce(t *testing.T) {
	e := newCLIEnv(t, allSite(t))
	e.died("x", jobs.KindRestart, jobs.PhaseLocked)
	unlock, ok, err := e.store.LockWatchdog()
	require.NoError(t, err)
	require.True(t, ok)
	_, err = e.run("watchdog")
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseLocked, e.record("x").Phase)
	unlock()
	_, err = e.run("watchdog")
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseInterrupted, e.record("x").Phase)
}

func TestWatchdogWithoutAConfiguration(t *testing.T) {
	_, err := runCmd(t, "watchdog", "--config", filepath.Join(t.TempDir(), "none.yaml"))
	require.Error(t, err)
}
