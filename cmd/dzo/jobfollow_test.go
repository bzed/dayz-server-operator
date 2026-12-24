// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// cliEnv is a site with the servers x and y, and a systemctl and a systemd-run in PATH. That systemd-run is
// the whole job: it writes the record of a job that has ended, or leaves it under way.
type cliEnv struct {
	t       *testing.T
	dir     string // the files of the fakes
	data    string
	cfgPath string
	cfg     *config.Config
	store   jobs.Store
}

// end-NAME are the last fields of the record, stays-NAME lets the job run, fails-NAME refuses it. unit-NAME
// is the unit of a job, with the id that it was launched for.
const fakeSystemdRun = `#!/bin/sh
cd DIR || exit 1
echo "$@" >> args
while [ "$1" != job ]; do shift; done
name=$2 id=$3
[ -e fails-$name ] && { echo no bus >&2; exit 1; }
[ -e unit-$name ] && { echo already loaded >&2; exit 1; }
cp DB/jobs/requests/$id.json request-$name.json
echo "a line of $name" > DB/jobs/$name.log
end=$(cat end-$name 2>/dev/null || echo '"phase":"done"')
[ -e stays-$name ] && echo $id > unit-$name
sed "s|}\$|,\"launch_id\":\"$id\",$end}|" DB/jobs/requests/$id.json > DB/jobs/$name.new
rm DB/jobs/requests/$id.json
mv DB/jobs/$name.new DB/jobs/$name.json
`

const fakeJobSystemctl = `#!/bin/sh
cd DIR || exit 1
echo "$@" >> log
for last do :; done
case "$*" in
*" show "*)
	case $last in
	dzo-job@*)
		name=${last#dzo-job@} name=${name%.service}
		id=$(cat unit-$name 2>/dev/null) || { echo ActiveState=inactive; exit 0; }
		echo ActiveState=active
		echo "ExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo instance job $name $id ; pid=0 }" ;;
	*) echo ActiveState=$(cat state) ;;
	esac ;;
esac
exit 0
`

func newCLIEnv(t *testing.T, cfgPath string) *cliEnv {
	t.Helper()
	isolatedHome(t)
	t.Setenv("USER", "anna")
	cfg := loadCfg(t, cfgPath)
	e := &cliEnv{t: t, dir: t.TempDir(), data: filepath.Dir(cfgPath), cfgPath: cfgPath, cfg: cfg, store: jobs.Store{Dir: cfg.Paths.DB}}
	fill := strings.NewReplacer("DIR", e.dir, "DB", cfg.Paths.DB)
	for name, script := range map[string]string{"systemctl": fakeJobSystemctl, "systemd-run": fakeSystemdRun} {
		e.put(name, fill.Replace(script))
		require.NoError(t, os.Chmod(filepath.Join(e.dir, name), 0o755)) //nolint:gosec // test fixture, needs to run
	}
	e.put("state", "inactive")
	t.Setenv("PATH", e.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return e
}

// announcingSite is allSite with a countdown.
func announcingSite(t testing.TB) string {
	t.Helper()
	cfg := allSite(t)
	writeFile(t, filepath.Join(filepath.Dir(cfg), "site", "site.yaml"), "defaults:\n  restarts: {announce: {minutes: 30, lock: 7, kick: 3}}\n")
	return cfg
}

func (e *cliEnv) put(name, text string) { writeFile(e.t, filepath.Join(e.dir, name), text) }

func (e *cliEnv) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(e.dir, name))
	return string(b)
}

func (e *cliEnv) run(args ...string) (string, error) {
	e.t.Helper()
	return runCmd(e.t, append(args, "--config", e.cfgPath)...)
}

// request is what the last job of a server was asked to do.
func (e *cliEnv) request(name string) jobs.Request {
	e.t.Helper()
	var r jobs.Request
	require.NoError(e.t, json.Unmarshal([]byte(e.read("request-"+name+".json")), &r))
	return r
}

// systemctl are the calls that change a unit.
func (e *cliEnv) systemctl() string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(e.read("log")), "\n") {
		if !strings.Contains(l, " show ") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// running is a job of a server that is under way.
func (e *cliEnv) running(name string, kind jobs.Kind, phase jobs.Phase) jobs.Record {
	e.t.Helper()
	r := jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: name, Kind: kind, Reason: jobs.ReasonManual, Actor: "bob"}, Phase: phase}
	r.LaunchID = r.ID
	e.save(r)
	e.put("unit-"+name, r.ID)
	return r
}

func (e *cliEnv) save(r jobs.Record) {
	e.t.Helper()
	require.NoError(e.t, e.store.Save(r))
}

func (e *cliEnv) record(name string) jobs.Record {
	e.t.Helper()
	r, _, err := e.store.Load(name)
	require.NoError(e.t, err)
	return r
}

// end ends the job of a server, as the runner does: the record, the history, and then the unit goes.
func (e *cliEnv) end(name string, change func(r *jobs.Record)) {
	e.t.Helper()
	r := e.record(name)
	change(&r)
	e.save(r)
	require.NoError(e.t, e.store.Append(name, jobs.Entry{ID: r.ID, Kind: r.Kind, Result: r.Phase, Error: r.Error, EndedBy: r.EndedBy}))
	require.NoError(e.t, os.Remove(filepath.Join(e.dir, "unit-"+name)))
}

func (e *cliEnv) log(name, text string) {
	e.t.Helper()
	f, err := os.OpenFile(e.store.LogPath(name), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	require.NoError(e.t, err)
	_, err = f.WriteString(text)
	require.NoError(e.t, err)
	require.NoError(e.t, f.Close())
}

// fastLauncher is a launcher whose clock moves only while it waits, and a command for its output. waited is
// how far it moved.
func (e *cliEnv) fastLauncher() (cmd *cobra.Command, l jobs.Launcher, waited func() time.Duration) {
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	now := start
	cmd = &cobra.Command{}
	cmd.SetOut(&syncBuf{})
	cmd.SetErr(&syncBuf{})
	l = launcherOf(cmd, e.cfg, e.cfgPath)
	l.Now = func() time.Time { return now }
	l.Sleep = func(_ context.Context, d time.Duration) { now = now.Add(d) }
	return cmd, l, func() time.Duration { return now.Sub(start) }
}

// background is a command that runs beside the test.
type background struct {
	t     *testing.T
	out   *syncBuf
	ended chan error
}

func (e *cliEnv) start(args ...string) *background {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	e.t.Cleanup(cancel)
	b := &background{t: e.t, out: &syncBuf{}, ended: make(chan error, 1)}
	root := newRootCmd()
	root.SetOut(b.out)
	root.SetErr(b.out)
	root.SetArgs(append(args, "--config", e.cfgPath))
	go func() { b.ended <- root.ExecuteContext(ctx) }()
	return b
}

func (b *background) says(text string) {
	b.t.Helper()
	require.Eventually(b.t, func() bool { return strings.Contains(b.out.String(), text) }, 10*time.Second, 5*time.Millisecond, "no %q", text)
}

func (b *background) wait() error {
	b.t.Helper()
	select {
	case err := <-b.ended:
		return err
	case <-time.After(20 * time.Second):
		require.Fail(b.t, "the command does not end", b.out.String())
		return nil
	}
}

func TestRestartLaunchesAndFollows(t *testing.T) {
	t.Run("done", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("end-x", `"phase":"done","installed":["@tools"],"points":["mods:@tools=g1"],"note":"RCon was not reachable, no announcement"`)
		out, err := e.run("restart", "x")
		require.NoError(t, err, out)
		assert.Contains(t, out, "x: a line of x\n")
		assert.Contains(t, out, "the restart is done")
		assert.Contains(t, out, "@tools")
		assert.Contains(t, out, "RCon was not reachable")
		assert.NotContains(t, out, "mods:", "the points are nobody's business")
		r := e.request("x")
		assert.Equal(t, jobs.KindRestart, r.Kind)
		assert.Equal(t, jobs.ReasonManual, r.Reason)
		assert.Equal(t, "anna", r.Actor)
		assert.Equal(t, "cli", r.Source)
		assert.Equal(t, 30, r.Minutes, "restarts.announce")
		assert.Equal(t, 7, r.Lock)
		assert.Equal(t, 3, r.Kick)
		assert.Empty(t, e.systemctl(), "the job stops and starts the server")
		assert.Contains(t, e.read("args"), "--user ")
		assert.Contains(t, e.read("args"), "--config "+e.cfgPath)
	})
	t.Run("failed", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("end-x", `"phase":"failed","error":"the start failed: boom"`)
		out, err := e.run("restart", "x", "--now")
		require.ErrorContains(t, err, "the start failed: boom", out)
		assert.Zero(t, e.request("x").Minutes)
		assert.Zero(t, e.request("x").Kick)
	})
	t.Run("cancelled", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("end-x", `"phase":"cancelled","ended_by":"bob"`)
		out, err := e.run("restart", "x")
		require.NoError(t, err)
		assert.Contains(t, out, "the restart was cancelled by bob")
		assert.NotContains(t, out, "warning")
	})
	t.Run("cancelled and still locked", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("end-x", `"phase":"cancelled","error":"the unlock failed, the server may still be locked"`)
		out, err := e.run("restart", "x")
		require.NoError(t, err)
		assert.Contains(t, out, "warning: the unlock failed, the server may still be locked")
		assert.Contains(t, out, "#unlock")
	})
	t.Run("not launched", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("fails-x", "")
		_, err := e.run("restart", "x")
		require.ErrorContains(t, err, "no bus")
	})
	t.Run("unknown", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		_, err := e.run("restart", "nope")
		require.Error(t, err)
		assert.Empty(t, e.read("args"))
	})
}

func TestActor(t *testing.T) {
	t.Setenv("USER", "an\x1b[31mna\n"+strings.Repeat("a", 500))
	got := actor()
	assert.True(t, strings.HasPrefix(got, "an[31mna aaa"), got)
	assert.LessOrEqual(t, len(got), 64)
	t.Setenv("USER", "")
	assert.NotEmpty(t, actor())
}

func TestScheduledRestartDoesNotFollow(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.put("stays-x", "")
	e.put("end-x", `"phase":"announcing"`)
	out, err := e.run("restart", "x", "--scheduled", "--minutes", "20")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "a line of x")
	r := e.request("x")
	assert.Equal(t, jobs.ReasonScheduled, r.Reason)
	assert.Empty(t, r.Actor)
	assert.Equal(t, 20, r.Minutes)
}

func TestScheduledRestartSkipsMaintenance(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	require.NoError(t, e.store.SetMark("x", jobs.Mark{By: "anna"}))
	out, err := e.run("restart", "x", "--scheduled")
	require.NoError(t, err)
	assert.Contains(t, out, "x is in maintenance, skipped")
	assert.Empty(t, e.read("args"))

	out, err = e.run("restart", "x")
	require.NoError(t, err, out)
	assert.NotEmpty(t, e.read("args"), "a restart by hand ends the maintenance")
}

func TestScheduledRestartSkipsARunningJob(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.running("x", jobs.KindStop, jobs.PhaseLocked)
	out, err := e.run("restart", "x", "--scheduled")
	require.NoError(t, err)
	assert.Contains(t, out, "skipped")
	assert.Contains(t, out, "a stop of x is running (locked, manual by bob)")

	_, err = e.run("restart", "x")
	require.ErrorContains(t, err, "a stop of x is running (locked, manual by bob)")
	assert.ErrorContains(t, err, "dzo stop x --cancel")
}

// Nobody reads the output of the timer.
func TestScheduledRestartThatCannotBegin(t *testing.T) {
	setup := func(t *testing.T) (e *cliEnv, alerts func() string) {
		t.Helper()
		e = newCLIEnv(t, announcingSite(t))
		alerts = e.alerted()
		return e, alerts
	}
	scheduled := []string{"restart", "x", "--scheduled", "--minutes", "20", "--lock", "5", "--kick", "2"}
	failed := func(e *cliEnv, alerts func() string, why string) {
		t := e.t
		t.Helper()
		h, err := e.store.History("x", 0)
		require.NoError(t, err)
		require.Len(t, h, 1)
		assert.False(t, h[0].Time.IsZero())
		h[0].Time = time.Time{}
		assert.Contains(t, h[0].Error, why)
		h[0].Error = ""
		assert.Equal(t, jobs.Entry{Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled, Source: "cli", Result: jobs.PhaseFailed}, h[0])
		assert.Equal(t, 1, strings.Count(alerts(), "job restart of x failed: "), alerts())
		assert.Contains(t, alerts(), why)
	}
	for name, breaks := range map[string]string{"x": "x", "another server": "y"} {
		t.Run("the site does not load because of "+name, func(t *testing.T) {
			e, _ := setup(t)
			writeFile(t, filepath.Join(e.data, "site", "instances", breaks, "instance.yaml"), "name: x\nbogus: [\n")
			out, err := e.run(scheduled...)
			require.NoError(t, err, out)
			r := e.request("x")
			assert.Equal(t, jobs.Timeline{Minutes: 20, Lock: 5, Kick: 2}, r.Timeline, "the numbers of the timer")
			assert.True(t, r.Check, "the job looks at the site before it does anything, and tells")
			assert.Equal(t, jobs.ReasonScheduled, r.Reason)
			assert.Contains(t, out, "warning")
		})
	}
	t.Run("the site does not load, and there are no numbers", func(t *testing.T) {
		e, alerts := setup(t)
		writeFile(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), "name: y\nbogus: [\n")
		_, err := e.run("restart", "x", "--scheduled")
		require.Error(t, err)
		assert.Empty(t, e.read("args"), "if the site loads again meanwhile, that would be a restart at once")
		failed(e, alerts, "not about this server")
		h, err := e.store.History("x", 0)
		require.NoError(t, err)
		assert.NotContains(t, h[0].Error, "instances/y")
	})
	t.Run("the launch fails", func(t *testing.T) {
		e, alerts := setup(t)
		e.put("fails-x", "")
		_, err := e.run(scheduled...)
		require.ErrorContains(t, err, "no bus")
		assert.Equal(t, 1, exitCode(err))
		failed(e, alerts, "no bus")
	})
	t.Run("the job does not begin", func(t *testing.T) {
		e, alerts := setup(t)
		e.put("systemd-run", "#!/bin/sh\nexit 0\n")
		_, err := e.run(scheduled...)
		require.ErrorContains(t, err, "ended before it began")
		failed(e, alerts, "ended before it began")
	})
	t.Run("the mark cannot be read", func(t *testing.T) {
		e, alerts := setup(t)
		writeFile(t, e.store.MarkPath("x"), "{")
		_, err := e.run(scheduled...)
		require.Error(t, err)
		assert.Empty(t, e.read("args"))
		failed(e, alerts, "maintenance")
	})
	t.Run("the host has an error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can read and write everything")
		}
		const host = "the host has an error: permission denied"
		for text, breaks := range map[string]func(e *cliEnv){
			host: func(e *cliEnv) {
				require.NoError(t, os.MkdirAll(filepath.Join(e.store.Dir, "jobs"), 0o750))
				require.NoError(t, os.Mkdir(filepath.Join(e.store.Dir, "jobs", "requests"), 0o500))
			},
			"the maintenance mark cannot be read, the server was not restarted: " + host: func(e *cliEnv) {
				writeFile(t, e.store.MarkPath("x"), "{}")
				require.NoError(t, os.Chmod(e.store.MarkPath("x"), 0))
			},
		} {
			e, alerts := setup(t)
			breaks(e)
			_, err := e.run(scheduled...)
			require.ErrorContains(t, err, "safefs: ", "the journal has all of it")
			failed(e, alerts, text)
			assert.NotContains(t, alerts(), "safefs: ")
			h, err := e.store.History("x", 0)
			require.NoError(t, err)
			assert.Equal(t, text, h[0].Error)
		}
	})
	t.Run("the history cannot be written", func(t *testing.T) {
		e, alerts := setup(t)
		e.put("fails-x", "")
		writeFile(t, filepath.Join(e.store.Dir, "restarts"), "in the way")
		out, err := e.run(scheduled...)
		require.ErrorContains(t, err, "no bus")
		assert.Contains(t, out, "the history was not written")
		assert.Contains(t, alerts(), "no bus")
	})
	t.Run("not when a job runs", func(t *testing.T) {
		e, alerts := setup(t)
		e.running("x", jobs.KindRestart, jobs.PhaseLocked)
		_, err := e.run(scheduled...)
		require.NoError(t, err)
		h, err := e.store.History("x", 0)
		require.NoError(t, err)
		assert.Empty(t, h)
		assert.Empty(t, alerts())
	})
	t.Run("not by hand", func(t *testing.T) {
		e, alerts := setup(t)
		e.put("fails-x", "")
		_, err := e.run("restart", "x", "--minutes", "20")
		require.Error(t, err)
		h, err := e.store.History("x", 0)
		require.NoError(t, err)
		assert.Empty(t, h)
		assert.Empty(t, alerts())
	})
}

func TestPlainStopWithABrokenConfig(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	writeFile(t, e.cfgPath, "paths: [\n")
	out, err := e.run("stop", "x")
	require.NoError(t, err, out)
	assert.Equal(t, "--user stop dzo-x.service", e.systemctl())
	assert.Contains(t, out, "not marked as in maintenance")
	assert.Empty(t, e.read("args"))

	_, err = e.run("stop", "x", "--graceful")
	require.Error(t, err, "a countdown needs the configuration")
	_, err = e.run("start", "x")
	require.Error(t, err)
}

func TestStopIsAJob(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	out, err := e.run("stop", "x")
	require.NoError(t, err, out)
	r := e.request("x")
	assert.Equal(t, jobs.KindStop, r.Kind)
	assert.Equal(t, jobs.Timeline{}, r.Timeline)
	assert.True(t, r.StartAfterReboot)
	assert.Empty(t, e.systemctl())

	_, err = e.run("stop", "x", "--graceful", "--no-start-after-reboot")
	require.NoError(t, err)
	r = e.request("x")
	assert.Equal(t, 30, r.Minutes)
	assert.Empty(t, r.Text, "not the text of a restart")
	assert.False(t, r.StartAfterReboot)

	_, err = e.run("stop", "typo")
	require.ErrorContains(t, err, "typo", "nothing to stop, and no mark for it")
	e.put("state", "active")
	_, err = e.run("stop", "typo")
	require.NoError(t, err, "a server that has left the site still runs")

	writeFile(t, filepath.Join(e.data, "site", "instances", "x", "instance.yaml"), "name: x\nbogus: [\n")
	_, err = e.run("stop", "x")
	require.NoError(t, err, "a broken site is a matter of the job")
}

func TestStopAllLaunchesEveryServerAtOnce(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	for _, n := range []string{"x", "y"} {
		e.put("stays-"+n, "")
		e.put("end-"+n, `"phase":"announcing"`)
	}
	b := e.start("stop", "--all", "--minutes", "5")
	b.says("x: a line of x")
	b.says("y: a line of y")
	e.end("x", func(r *jobs.Record) { r.Phase = jobs.PhaseDone })
	e.end("y", func(r *jobs.Record) { r.Phase, r.Error = jobs.PhaseFailed, "it hangs" })
	require.ErrorContains(t, b.wait(), "1 instance(s) failed")
	assert.Contains(t, b.out.String(), "x: the stop is done")
	assert.Contains(t, b.out.String(), "it hangs")
}

func TestStartAllIsStaggered(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	out, err := e.run("start", "--all")
	require.NoError(t, err, out)
	for _, n := range []string{"x", "y"} {
		r := e.request(n)
		assert.Equal(t, jobs.KindStart, r.Kind, n)
		assert.True(t, r.Stagger, n)
	}
	args := e.read("args")
	assert.Less(t, strings.Index(args, "job x "), strings.Index(args, "job y "), "in name order")

	_, err = e.run("start", "x")
	require.NoError(t, err)
	assert.False(t, e.request("x").Stagger)
}

func TestOldCancelFileIsRemoved(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	old := filepath.Join(e.cfg.Paths.Instances, "x", "runtime", "restart-cancel")
	for _, args := range [][]string{{"restart", "x"}, {"stop", "x"}, {"start", "x"}} {
		writeFile(t, old, "")
		out, err := e.run(args...)
		require.NoError(t, err)
		assert.Contains(t, out, "is done", "%v", args)
		assert.NoFileExists(t, old, "%v", args)
	}
	_, err := e.run("restart", "x", "--cancel")
	require.Error(t, err)
	assert.NoFileExists(t, old, "it is not written any more")
}

func TestOtherCommandsRefuseWhileAJobRuns(t *testing.T) {
	for _, args := range [][]string{
		{"instance", "start", "x"},
		{"instance", "stop", "x"},
		{"instance", "restart", "x"},
		{"instance", "restart", "x", "--graceful", "--rcon-addr", "127.0.0.1:1"},
		{"instance", "remove", "x", "--yes"},
		{"restore", "x", "20260101"},
		{"wipe", "x", "--restart", "--yes", "--no-snapshot"},
		{"rcon", "rotate", "x", "--restart"},
		{"mission", "reinit", "x", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cfg, root, _ := renderSetup(t)
			e := newCLIEnv(t, cfg)
			world := filepath.Join(root, "storage", "empty.m", "storage_1", "data.bin")
			writeFile(t, world, "world")
			password := filepath.Join(e.cfg.Paths.Secrets, "rcon", "x")
			writeFile(t, password, "old\n")
			e.running("x", jobs.KindRestart, jobs.PhaseDeploying)
			_, err := e.run(args...)
			require.ErrorContains(t, err, "a restart of x is running (deploying, manual by bob)")
			assert.Empty(t, e.systemctl())
			assert.FileExists(t, world)
			b, err := os.ReadFile(password) //nolint:gosec // test fixture
			require.NoError(t, err)
			assert.Equal(t, "old\n", string(b))
		})
	}
}

// Right after the end of a job its unit is still there for a moment.
func TestOtherCommandsWaitForTheEndOfAJob(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.running("x", jobs.KindStop, jobs.PhaseDone)
	b := e.start("instance", "start", "x")
	asked := func() int { return strings.Count(e.read("log"), "dzo-job@x.service") }
	require.Eventually(t, func() bool { return asked() > 1 }, 10*time.Second, 5*time.Millisecond, "it asks again")
	assert.Empty(t, e.systemctl())
	require.NoError(t, os.Remove(filepath.Join(e.dir, "unit-x")))
	require.NoError(t, b.wait())
	assert.Equal(t, "--user start dzo-x.service", e.systemctl())
}

// systemd skips the start of a server with a mark, and reports success.
func TestADirectStartEndsTheMaintenance(t *testing.T) {
	for _, args := range [][]string{
		{"instance", "start", "x"},
		{"instance", "restart", "x"},
		{"instance", "restart", "x", "--graceful", "--rcon-addr", "127.0.0.1:1", "--rcon-timeout", "10ms"},
		{"wipe", "x", "--restart", "--yes", "--no-snapshot"},
		{"rcon", "rotate", "x", "--restart"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cfg, _, _ := renderSetup(t)
			e := newCLIEnv(t, cfg)
			e.put("state", "active")
			require.NoError(t, e.store.SetMark("x", jobs.Mark{By: "anna"}))
			out, err := e.run(args...)
			require.NoError(t, err, out)
			assert.Regexp(t, `start dzo-x\.service$`, e.systemctl())
			_, marked, err := e.store.Mark("x")
			require.NoError(t, err)
			assert.False(t, marked)
		})
	}
	t.Run("not after a stop", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		require.NoError(t, e.store.SetMark("x", jobs.Mark{By: "anna"}))
		_, err := e.run("instance", "stop", "x")
		require.NoError(t, err)
		_, marked, _ := e.store.Mark("x")
		assert.True(t, marked)
	})
}

func TestRemoveForgetsTheJobs(t *testing.T) {
	cfg, root, _ := renderSetup(t)
	e := newCLIEnv(t, cfg)
	require.NoError(t, os.MkdirAll(root, 0o750))
	_, err := e.run("stop", "x")
	require.NoError(t, err)
	require.NoError(t, e.store.SetMark("x", jobs.Mark{}))
	require.NoError(t, e.store.Append("x", jobs.Entry{ID: jobs.NewID()}))
	out, err := e.run("instance", "remove", "x", "--yes")
	require.NoError(t, err, out)
	_, found, err := e.store.Load("x")
	require.NoError(t, err)
	assert.False(t, found)
	assert.NoFileExists(t, e.store.MarkPath("x"))
	h, err := e.store.History("x", 0)
	require.NoError(t, err)
	assert.Empty(t, h)
}

func TestInterruptedFollowNamesTheCancelCommand(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		phase string
		want  string
	}{
		{[]string{"restart", "x"}, "announcing", "the restart goes on; dzo restart x --cancel ends it"},
		{[]string{"stop", "x", "--graceful"}, "locked", "the stop goes on; dzo stop x --cancel ends it"},
		{[]string{"restart", "x"}, "starting", "the restart goes on; dzo stop x stops the server"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			e := newCLIEnv(t, announcingSite(t))
			e.put("stays-x", "")
			e.put("end-x", `"phase":"`+tc.phase+`"`)
			b := e.start(tc.args...)
			b.says("a line of x") // it follows, so the signal is handled
			require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
			assert.Equal(t, 130, exitCode(b.wait()))
			assert.Contains(t, b.out.String(), tc.want)
			assert.NotContains(t, b.out.String(), "exit status")
			_, asked := e.store.PeekControl("x", e.request("x").ID)
			assert.False(t, asked, "the job is left alone")
		})
	}
}

func TestInterruptedStopAllNamesEveryServer(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	_, tree, err := loadSite(e.cfgPath)
	require.NoError(t, err)
	names := tree.InstanceNames()
	require.Greater(t, len(names), 1)
	for _, n := range names {
		e.put("stays-"+n, "")
		e.put("end-"+n, `"phase":"announcing"`)
	}
	b := e.start("stop", "--all", "--graceful")
	for _, n := range names {
		b.says("a line of " + n)
	}
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
	assert.Equal(t, 130, exitCode(b.wait()))
	for _, n := range names {
		assert.Contains(t, b.out.String(), "the stop goes on; dzo stop "+n+" --cancel ends it")
	}
	assert.NotContains(t, b.out.String(), "failed")
}

func TestFollowPrintsWhatComes(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.put("stays-x", "")
	e.put("end-x", `"phase":"announcing"`)
	b := e.start("restart", "x")
	b.says("x: a line of x\n")
	e.log("x", "\x1b[2Jred\u009b1m \x07alert\r\tand a tab \xff\nhalf a ")
	b.says("x: [2Jred1m alert\tand a tab \ufffd\n")
	assert.NotContains(t, b.out.String(), "half")
	e.log("x", "line\n")
	b.says("x: half a line\n")

	// A new process of the job may begin a new log.
	require.NoError(t, os.Truncate(e.store.LogPath("x"), 0))
	e.log("x", "anew\n")
	b.says("x: anew\n")
	e.log("x", "no newline at the end")
	e.end("x", func(r *jobs.Record) { r.Phase, r.Note = jobs.PhaseDone, "a \x1b[31mnote" })
	require.NoError(t, b.wait())
	assert.Contains(t, b.out.String(), "x: no newline at the end\n")
	assert.Contains(t, b.out.String(), "a [31mnote")
	assert.NotContains(t, b.out.String(), "\x1b")
}

func TestFollowWhenAStopTakesOver(t *testing.T) {
	follow := func(t *testing.T) (*cliEnv, *background, jobs.Record) {
		t.Helper()
		e := newCLIEnv(t, announcingSite(t))
		e.put("stays-x", "")
		e.put("end-x", `"phase":"locked"`)
		b := e.start("restart", "x")
		b.says("a line of x")
		r := e.record("x")
		require.NoError(t, e.store.Append("x", jobs.Entry{ID: r.ID, Kind: r.Kind, Result: jobs.PhaseCancelled, EndedBy: "bob"}))
		r.Request = jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "bob"}
		r.Phase = jobs.PhaseStopping
		e.save(r)
		return e, b, r
	}
	t.Run("the follower sees the end of the stop", func(t *testing.T) {
		e, b, _ := follow(t)
		b.says("a stop (manual by bob) takes over")
		e.log("x", "stopping\n")
		b.says("x: stopping")
		e.end("x", func(r *jobs.Record) { r.Phase = jobs.PhaseDone })
		err := b.wait()
		require.ErrorContains(t, err, "the restart of x was replaced by a stop (manual by bob)")
	})
	t.Run("another job has replaced that one too", func(t *testing.T) {
		e, b, r := follow(t)
		b.says("a stop (manual by bob) takes over")
		r.Request = jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindStart, Reason: jobs.ReasonManual, Actor: "carl"}
		r.LaunchID = r.ID
		e.save(r)
		require.ErrorContains(t, b.wait(), "the restart of x was replaced by a stop (manual by bob)")
	})
}

func TestFollowAJobThatANewerOneReplaced(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.put("stays-x", "")
	e.put("end-x", `"phase":"announcing"`)
	b := e.start("restart", "x")
	b.says("a line of x")
	r := e.record("x")
	require.NoError(t, e.store.Append("x", jobs.Entry{ID: r.ID, Kind: r.Kind, Result: jobs.PhaseDone}))
	e.running("x", jobs.KindStart, jobs.PhaseDeploying)
	require.NoError(t, b.wait(), "the history knows the end")
	assert.Contains(t, b.out.String(), "the restart is done")
}

func TestFollowAJobThatDied(t *testing.T) {
	t.Run("on the way", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("end-x", `"phase":"deploying"`) // and its unit is gone
		out, err := e.run("restart", "x")
		require.ErrorContains(t, err, "watchdog", out)
		require.ErrorContains(t, err, "deploying")
	})
	t.Run("before it began", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("systemd-run", "#!/bin/sh\nexit 0\n")
		_, err := e.run("restart", "x")
		require.ErrorContains(t, err, "dzo-job@x.service")
	})
}

func TestFollowWithoutAnAnswerFromSystemd(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	r := e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
	e.put("systemctl", "#!/bin/sh\necho no bus >&2\nexit 1\n")
	cmd, l, waited := e.fastLauncher()
	err := followJob(t.Context(), cmd, l, "x", r.ID)
	require.ErrorContains(t, err, "it is not known whether the job of x goes on")
	require.ErrorContains(t, err, "no bus")
	assert.InDelta(t, time.Minute, waited(), float64(3*time.Second))
}

func TestFollowForgetsAShortSilenceOfSystemd(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	r := e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
	answers := e.read("systemctl")
	cmd, l, waited := e.fastLauncher()
	sleep, broken := l.Sleep, false
	l.Sleep = func(ctx context.Context, d time.Duration) { // 40 of 60 seconds without an answer
		sleep(ctx, d)
		if now := waited() % time.Minute; now < 40*time.Second != broken {
			broken = !broken
			text := answers
			if broken {
				text = "#!/bin/sh\nexit 1\n"
			}
			e.put("systemctl", text)
		}
		if waited() == 5*time.Minute {
			e.end("x", func(r *jobs.Record) { r.Phase = jobs.PhaseDone })
		}
	}
	require.NoError(t, followJob(t.Context(), cmd, l, "x", r.ID))
	assert.Equal(t, 5*time.Minute, waited())
}

func TestUpgradeIsAJob(t *testing.T) {
	cfg, _, _ := renderSetup(t)
	e := newCLIEnv(t, cfg)
	installBuild(t, e.data, "2")
	out, err := e.run("instance", "upgrade", "x", "--build", "2", "--wipe", "--yes", "--minutes", "4")
	require.NoError(t, err, out)
	r := e.request("x")
	assert.Equal(t, jobs.KindRestart, r.Kind)
	assert.Equal(t, jobs.ReasonUpgrade, r.Reason)
	assert.Equal(t, "2", r.Build)
	assert.Equal(t, "1", r.PrevBuild)
	assert.True(t, r.Wipe)
	assert.Equal(t, 4, r.Minutes)
	assert.Contains(t, out, "a line of x")
}

func TestUpdateCheckLaunchesAJob(t *testing.T) {
	setup := func(t *testing.T, end string) (*cliEnv, *jobEnv) {
		t.Helper()
		j := newJobEnv(t, t.TempDir())
		b, err := os.ReadFile(j.yaml())
		require.NoError(t, err)
		writeFile(t, j.yaml(), string(b)+"updates: {policy: auto, restart_announce: {minutes: 2, lock: 9, kick: 1, text: \"Mod\\nupdate\"}}\n")
		j.mod("g2")
		writeFile(t, filepath.Join(j.data, "src", "addons", "a.pbo"), "g2")
		e := newCLIEnv(t, j.cfgPath)
		e.put("end-x", end)
		return e, j
	}
	t.Run("launched", func(t *testing.T) {
		e, _ := setup(t, `"phase":"announcing"`)
		e.put("stays-x", "") // the job goes on
		out, err := e.run("update", "check", "--apply")
		require.NoError(t, err, out)
		assert.Contains(t, out, "x: launched [@tools]")
		assert.NotContains(t, out, "a line of x", "the check does not follow the job")
		r := e.request("x")
		assert.Equal(t, jobs.KindRestart, r.Kind)
		assert.Equal(t, jobs.ReasonUpdate, r.Reason)
		assert.Equal(t, []string{"@tools"}, r.Mods)
		assert.Empty(t, r.Actor)
		assert.False(t, r.Check)
		assert.Equal(t, 2, r.Lock, "lowered to fit")
		assert.Equal(t, "Mod update", r.Text, "one line")
	})
	t.Run("a job runs", func(t *testing.T) {
		e, _ := setup(t, "")
		e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
		out, err := e.run("update", "check", "--apply")
		require.NoError(t, err, out)
		assert.Contains(t, out, "x: waiting [@tools] (a restart of x is running")
	})
	t.Run("cancelled before", func(t *testing.T) {
		e, _ := setup(t, "")
		require.NoError(t, e.store.Append("x", jobs.Entry{Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Result: jobs.PhaseCancelled}))
		out, err := e.run("update", "check", "--apply")
		require.NoError(t, err, out)
		assert.Contains(t, out, "a restart was cancelled")
		assert.Empty(t, e.read("args"))
	})
	t.Run("in maintenance", func(t *testing.T) {
		e, _ := setup(t, "")
		require.NoError(t, e.store.SetMark("x", jobs.Mark{}))
		out, err := e.run("update", "check", "--apply")
		require.NoError(t, err, out)
		assert.Contains(t, out, "in maintenance")
		assert.Empty(t, e.read("args"))
		out, err = e.run("update", "status")
		require.NoError(t, err, out)
		assert.Contains(t, out, "(the server is in maintenance")
	})
}

// The real job behind the real command.
func TestRestartRunsTheJob(t *testing.T) {
	j := newJobEnv(t, t.TempDir())
	t.Setenv("USER", "anna")
	j.mod("g2")
	db := j.store.Dir
	writeFile(t, filepath.Join(j.ctl, "systemd-run"), "#!/bin/sh\nwhile [ \"$1\" != job ]; do shift; done\necho $3 > "+j.ctl+"/job\n")
	require.NoError(t, os.Chmod(filepath.Join(j.ctl, "systemd-run"), 0o755)) //nolint:gosec // test fixture, needs to run
	e := &cliEnv{t: t, dir: j.ctl, cfgPath: j.cfgPath, store: jobs.Store{Dir: db}}
	b := e.start("restart", "x", "--now")
	require.Eventually(t, func() bool { return strings.TrimSpace(e.read("job")) != "" }, 10*time.Second, 5*time.Millisecond)
	_, err := runCmd(t, "instance", "job", "x", strings.TrimSpace(e.read("job")), "--config", j.cfgPath)
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(j.ctl, "job")))
	require.NoError(t, b.wait())
	assert.Contains(t, b.out.String(), "x: phase deploying")
	assert.Contains(t, b.out.String(), "@tools")
	assert.Equal(t, "active", j.state())
	assert.Equal(t, "anna", j.history()[0].Actor)
}
