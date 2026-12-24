// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// realSystemd is the systemd of the user, with the files of the test.
type realSystemd struct {
	t       *testing.T
	prefix  string // of the names of all servers
	unitDir string
	out     string // what the dummies and the jobs write
	site    *config.Config
	store   jobs.Store
	lc      instance.Lifecycle
	epoch   time.Time
	restart time.Time // the next one of the schedule

	mu     sync.Mutex
	closed bool     // the cleanup has begun, no unit may come any more
	units  []string // all that may be loaded
	files  []string // and directories, in the order of their removal

	skipQuadlet string
	once        sync.Once
}

func newRealSystemd(t *testing.T) *realSystemd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--version").Output()
	if err != nil {
		t.Skipf("there is no systemctl: %v", err)
	}
	if v, ok := systemdVersion(string(out)); !ok || v < minSystemd {
		first, _, _ := strings.Cut(string(out), "\n")
		t.Skipf("dzo needs systemd %d, this is %q", minSystemd, first)
	}
	out, _ = exec.CommandContext(ctx, "systemctl", "--user", "is-system-running").Output() // "degraded" is an exit code too
	state := strings.TrimSpace(string(out))
	if !slices.Contains([]string{"running", "degraded", "starting"}, state) {
		t.Skipf("there is no systemd of the user (%q)", state)
	}
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if runtime == "" {
		t.Skip("XDG_RUNTIME_DIR is not set")
	}
	// systemd must take the path of the configuration and of the marks as it is.
	data := filepath.Join(t.TempDir(), "50%h ${HOME}")
	cfg, err := config.Parse([]byte("paths:\n  data: '" + data + "'\n"))
	require.NoError(t, err)
	s := &realSystemd{
		t: t, prefix: "zztest" + jobs.NewID()[:8], unitDir: filepath.Join(runtime, "systemd", "user"), out: t.TempDir(),
		site: cfg, store: jobs.Store{Dir: cfg.Paths.DB}, lc: instance.Lifecycle{UserMode: true}, epoch: time.Now(),
		restart: time.Now().In(hostZone(t)).Add(6 * time.Hour).Truncate(time.Hour),
	}
	// The tests use these links, so that an interrupt can cut them off from systemd.
	for _, program := range []string{"systemctl", "systemd-run"} {
		path, err := exec.LookPath(program)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(s.out, program)))
	}
	s.lc.Command = filepath.Join(s.out, "systemctl")
	t.Cleanup(s.cleanup)
	// SIGPIPE: the reader of the output is gone, as with "| head" or a closed terminal.
	interrupt, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	t.Cleanup(stop)
	go func() {
		<-interrupt.Done()
		if t.Context().Err() == nil {
			// Go runs no cleanup then, and the tests go on until the exit.
			_ = os.Remove(s.lc.Command)
			_ = os.Remove(filepath.Join(s.out, "systemd-run"))
			s.cleanup()
			for range 5 { // a test may still write
				if os.RemoveAll(filepath.Dir(s.out)) == nil { // the parent of all t.TempDir()
					break
				}
			}
			os.Exit(1)
		}
	}()
	return s
}

// systemdVersion reads the output of systemctl --version, "systemd 257 (257.13-1~deb13u1)".
func systemdVersion(out string) (version int, ok bool) {
	fields := strings.Fields(out)
	if len(fields) < 2 || fields[0] != "systemd" {
		return 0, false
	}
	version, err := strconv.Atoi(fields[1])
	return version, err == nil
}

func TestSystemdVersion(t *testing.T) {
	for out, want := range map[string]int{
		"systemd 257 (257.13-1~deb13u1)\n+PAM +AUDIT\n": 257,
		"systemd 262 (262.2-1)\n":                       262,
		"systemd 255 (255.4-1ubuntu8.8)\n+PAM\n":        255,
		"systemd 99\n":                                  99,
		"":                                              0,
		"systemd\n":                                     0,
		"systemd abc (257)\n":                           0,
		"busybox 257\n":                                 0,
	} {
		got, ok := systemdVersion(out)
		assert.Equal(t, want, got, "%q", out)
		assert.Equal(t, want > 0, ok, "%q", out)
	}
}

// hostZone is the time zone of systemd, which TZ of this process does not change.
func hostZone(t *testing.T) *time.Location {
	t.Helper()
	b, err := os.ReadFile("/etc/localtime")
	if err != nil {
		return time.UTC
	}
	zone, err := time.LoadLocationFromTZData("host", b)
	require.NoError(t, err)
	return zone
}

// dummy is a server of a subtest: a unit, and its jobs.
type dummy struct {
	t             *testing.T
	s             *realSystemd
	name, suffix  string
	unit, job     string
	config        string
	service, down string
}

func (s *realSystemd) dummy(suffix, service, down string) *dummy {
	name := s.prefix + "-" + suffix
	return &dummy{
		s: s, name: name, suffix: suffix, unit: "dzo-" + name + ".service", job: jobs.UnitName(name),
		config: filepath.Join(s.site.Paths.Data, name+".json"), service: service, down: down,
	}
}

func (s *realSystemd) cfg(d *dummy) jobConfig {
	return jobConfig{DB: s.store.Dir, Out: s.out, Epoch: s.epoch, Down: d.down}
}

func (s *realSystemd) launcher(d *dummy) jobs.Launcher {
	bin, err := os.Executable()
	require.NoError(d.t, err)
	return jobs.Launcher{Store: s.store, LC: s.lc, SystemdRun: filepath.Join(s.out, "systemd-run"), Bin: bin, ConfigPath: d.config}
}

func (s *realSystemd) write(file, text string) {
	s.t.Helper()
	require.NoError(s.t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(s.t, os.WriteFile(file, []byte(text), 0o600))
}

// unitFile writes a unit, or a drop-in of one, unless the cleanup of an interrupt has begun.
func (s *realSystemd) unitFile(name, text string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	file := filepath.Join(s.unitDir, name)
	s.files = append(s.files, file)
	if dir := filepath.Dir(file); dir == s.unitDir {
		s.units = append(s.units, name)
	} else {
		s.files = append(s.files, dir)
	}
	s.write(file, text)
}

// renamedUnits is a systemctl for the timer of the subtest "schedule". Its units have other names than those of
// dzo, which it translates: units named dzo-restart-... are those of real servers.
const renamedUnits = `#!/bin/sh
for a do
	shift
	case $a in dzo-restart-NAME.*) a="dzo-NAME-restart.${a##*.}" ;; esac
	set -- "$@" "$a"
done
out=$(systemctl "$@") || exit
printf '%s\n' "$out" | sed 's/^Id=dzo-NAME-restart\./Id=dzo-restart-NAME./'
`

// waitGate waits until its argument exists, or the file "open" that the cleanup makes. It gives up after about
// two minutes, for a test that was killed.
const waitGate = `i=0
while [ ! -e "$1" ] && [ ! -e DIR/open ] && [ $i -lt 2400 ]; do
	sleep 0.05
	i=$((i + 1))
done
`

// load writes the units and tells systemd: the services of the dummies, and what dzo generates for them.
func (s *realSystemd) load(dummies []*dummy) {
	s.write(filepath.Join(s.out, "wait-gate"), strings.ReplaceAll(waitGate, "DIR", s.out))
	for _, d := range dummies {
		s.mu.Lock()
		s.units = append(s.units, d.job)
		s.mu.Unlock()
		b, err := json.Marshal(s.cfg(d))
		require.NoError(s.t, err)
		s.write(d.config, string(b))
		unit := ""
		switch d.suffix {
		case "states":
			first := "dzo-" + d.name + "-first.service"
			s.unitFile(first, "[Service]\n"+d.gated(firstService))
			unit = "Wants=" + first + "\nAfter=" + first + "\n"
		case "failed":
			unit = startLimit
		case "start-limit":
			unit = startLimit
			s.unitFile("dzo-"+d.name+"-ref.service", "[Unit]\nAfter="+d.unit+"\n[Service]\n"+plainService)
		case "schedule":
			// Not in the subtest: a program that was just written is busy while another one forks.
			program := filepath.Join(s.out, "renamed-units")
			s.write(program, strings.ReplaceAll(renamedUnits, "NAME", d.name))
			require.NoError(s.t, os.Chmod(program, 0o700)) //nolint:gosec // a program
		case "removed-units":
			s.unitFile("dzo-"+d.name+"-old.service", "[Service]\n"+plainService)
			s.unitFile("dzo-"+d.name+"-old.timer", "[Timer]\nOnActiveSec=1h\n")
		}
		if d.service != "" {
			s.unitFile(d.unit, fmt.Sprintf("[Unit]\n%s[Service]\n%sTimeoutStopSec=60\nExecStartPre=sh -c 'echo >>%s'\nExecStopPost=sh -c 'echo >>%s'\n",
				unit, d.gated(d.service), d.startsFile(), d.stopsFile()))
		}
	}
	s.generated(dummies)
	require.NoError(s.t, s.lc.DaemonReload(s.t.Context()))
}

// generated writes what the generator of dzo makes for the dummies: the drop-ins, one timer and one quadlet.
func (s *realSystemd) generated(dummies []*dummy) {
	build, err := product.ProductStore(s.site.Paths.Cache, "dayz-stable").NewGeneration("1")
	require.NoError(s.t, err)
	s.write(filepath.Join(build, "DayZServer"), "")
	require.NoError(s.t, product.ProductStore(s.site.Paths.Cache, "dayz-stable").SetCurrent("1"))
	s.write(filepath.Join(s.site.Paths.Site, "site.yaml"), "image: localhost/dzo-zztest:none\n")
	for i, d := range dummies {
		s.write(filepath.Join(s.site.Paths.Site, "instances", d.name, "instance.yaml"), fmt.Sprintf(`name: %s
product: dayz-stable
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: %d, rcon: %d, query: %d}
network: host
restarts: {schedule: ["%s"], announce: {minutes: 45, lock: 7, kick: 3}}
`, d.name, 2302+100*i, 2306+100*i, 27016+100*i, s.restart.Format("15:04")))
	}
	tree, err := site.LoadTree(s.site.Paths.Site)
	require.NoError(s.t, err)
	files, _, err := units.Desired(units.Options{Cfg: s.site, DzoBin: "/bin/true"}, tree)
	require.NoError(s.t, err)
	for _, d := range dummies {
		for _, f := range files {
			timer := strings.TrimPrefix(f.Name, "dzo-restart-"+d.name)
			switch {
			case filepath.Join(s.unitDir, f.Name) == units.MaintenanceDropIn(s.unitDir, d.name):
				s.unitFile(f.Name, f.Content)
			case d.suffix == "schedule" && timer != f.Name:
				s.unitFile("dzo-"+d.name+"-restart"+timer, f.Content)
			case d.service == "" && f.Name == "dzo-"+d.name+".container":
				s.quadlet(d, f)
			}
		}
	}
}

// quadlet writes the service that podman generates for a quadlet, without giving the quadlet to systemd.
func (s *realSystemd) quadlet(d *dummy, f units.File) {
	for _, p := range []string{quadletGenerator, "/usr/bin/podman"} {
		if _, err := os.Stat(p); err != nil {
			s.skipQuadlet = "there is no " + p
			return
		}
	}
	dir := s.t.TempDir()
	s.write(filepath.Join(dir, f.Name), f.Content)
	cmd := exec.CommandContext(s.t.Context(), quadletGenerator, "-user", "-dryrun")
	cmd.Env = append(cmd.Environ(), "QUADLET_UNIT_DIRS="+dir)
	out, err := cmd.Output()
	require.NoError(s.t, err)
	_, unit, ok := strings.Cut(string(out), "---"+d.unit+"---\n")
	require.True(s.t, ok, "%s", out)
	s.unitFile(d.unit, unit)
}

// cleanup stops and removes every unit of the test, each by its full name. It also runs after a failure.
func (s *realSystemd) cleanup() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true // so units and files do not change any more
		s.mu.Unlock()
		_ = os.WriteFile(filepath.Join(s.out, "open"), nil, 0o600) // else a stop may wait for its gate
		left := ""
		for range 3 { // a call of an interrupted test may have been under way
			if left = s.remove(); left == "" {
				return
			}
		}
		fmt.Fprintln(os.Stderr, "units are left:", left)
		s.t.Fail()
	})
}

// remove is one try of cleanup. It returns what is left.
func (s *realSystemd) remove() string {
	if len(s.units) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Each unit in a call of its own: systemd does nothing at all if it does not know one of them, and that is
	// normal here. The jobs come first, they would start their servers again.
	each := func(verb string, which func(unit string) bool) {
		var wg sync.WaitGroup
		for _, u := range s.units {
			if which(u) {
				wg.Go(func() {
					_ = exec.CommandContext(ctx, "systemctl", "--user", "--quiet", verb, u).Run() //nolint:gosec // a unit of this test
				})
			}
		}
		wg.Wait()
	}
	job := func(u string) bool { return strings.HasPrefix(u, "dzo-job@") }
	each("stop", job)
	each("stop", func(u string) bool { return !job(u) })
	for _, f := range s.files {
		_ = os.Remove(f) // a directory only if it is empty
	}
	if err := (instance.Lifecycle{UserMode: true}).DaemonReload(ctx); err != nil {
		return err.Error()
	}
	each("reset-failed", func(string) bool { return true })
	left, err := exec.CommandContext(ctx, "systemctl", "--user", "list-units", "--all", "--plain", "--no-legend", //nolint:gosec // only lists
		"dzo-"+s.prefix+"*", "dzo-job@"+s.prefix+"*").Output()
	if err != nil {
		return err.Error()
	}
	return string(left)
}

func (d *dummy) startsFile() string { return filepath.Join(d.s.out, d.name+".starts") }
func (d *dummy) stopsFile() string  { return filepath.Join(d.s.out, d.name+".stops") }

// gated is a [Service] section in which each "WAIT" waits for a gate of this dummy.
func (d *dummy) gated(service string) string {
	return strings.ReplaceAll(service, "WAIT", "sh "+filepath.Join(d.s.out, "wait-gate")+" "+filepath.Join(d.s.out, d.name))
}

// open lets a service go on that waits for this gate, for good.
func (d *dummy) open(gate string) { d.s.write(filepath.Join(d.s.out, d.name+"."+gate), "") }

func (d *dummy) read(file string) string {
	b, err := os.ReadFile(file) //nolint:gosec // of this test
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(d.t, err)
	}
	return string(b)
}

func (d *dummy) logged() string { return d.read(d.s.cfg(d).logFile(d.name)) }
func (d *dummy) rcon() string   { return d.read(d.s.cfg(d).rconFile(d.name)) }

// report shows the log of the jobs of a subtest that failed.
func (d *dummy) report() {
	if d.t.Failed() {
		rec, _, _ := d.s.store.Load(d.name)
		d.t.Logf("record: %+v\nlog:\n%s", rec, d.logged())
	}
}

func (d *dummy) systemctl(args ...string) string {
	d.t.Helper()
	cmd := exec.CommandContext(d.t.Context(), d.s.lc.Command, append([]string{"--user"}, args...)...) //nolint:gosec // the units of this test
	out, err := cmd.CombinedOutput()
	require.NoError(d.t, err, "systemctl %v: %s", args, out)
	return string(out)
}

func (d *dummy) show(unit string, properties ...string) map[string]string {
	d.t.Helper()
	m := map[string]string{}
	for line := range strings.Lines(d.systemctl("show", "-p", strings.Join(properties, ","), unit)) {
		k, v, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		m[k] = v
	}
	return m
}

func (d *dummy) start() {
	d.t.Helper()
	require.NoError(d.t, d.s.lc.Start(d.t.Context(), d.name))
	d.is("active", 1, 0)
}

// is looks at the server: its state, how often it was started, and how often it ended.
func (d *dummy) is(state string, starts, stops int) {
	d.t.Helper()
	got, err := d.s.lc.State(d.t.Context(), d.name)
	require.NoError(d.t, err)
	assert.Equal(d.t, state, got)
	assert.Len(d.t, d.read(d.startsFile()), starts, "starts")
	assert.Len(d.t, d.read(d.stopsFile()), stops, "stops")
}

func (d *dummy) eventually(what string, ok func() bool) {
	d.t.Helper()
	require.Eventually(d.t, ok, unitWait, unitTick, what)
}

// state waits for a state of the server.
func (d *dummy) state(want string) {
	d.t.Helper()
	d.eventually("the server is not "+want, func() bool {
		got, err := d.s.lc.State(d.t.Context(), d.name)
		return err == nil && got == want
	})
}

// logs waits until the log of the job has a text that often.
func (d *dummy) logs(text string, times int) {
	d.t.Helper()
	d.eventually(fmt.Sprintf("the job does not log %q %d times", text, times), func() bool {
		return strings.Count(d.logged(), text) >= times
	})
}

// jobState waits for a state of the unit of the job.
func (d *dummy) jobState(want string) {
	d.t.Helper()
	d.eventually("the job is not "+want, func() bool {
		got, err := d.s.lc.UnitState(d.t.Context(), d.job)
		return err == nil && got == want
	})
}

// jobGone waits until systemd has forgotten the unit of the job, so that nothing starts it again.
func (d *dummy) jobGone() {
	d.t.Helper()
	d.eventually("the unit of the job is still there", func() bool {
		return d.show(d.job, "LoadState")["LoadState"] == "not-found"
	})
}

func (d *dummy) launch(kind jobs.Kind, minutes int, change func(*jobs.Request)) (id string) {
	d.t.Helper()
	r := jobs.Request{
		Instance: d.name, Kind: kind, Reason: jobs.ReasonManual, Actor: "anna", Source: "cli",
		Timeline: jobs.Timeline{Minutes: minutes, Lock: max(minutes-1, 0)}, StartAfterReboot: true,
	}
	if change != nil {
		change(&r)
	}
	id, err := d.s.launcher(d).Launch(d.t.Context(), r)
	require.NoError(d.t, err)
	return id
}

// refuses checks that the job id runs, and that a second one is refused.
func (d *dummy) refuses(id string) {
	d.t.Helper()
	l := d.s.launcher(d)
	busy, err := l.Busy(d.t.Context(), d.name)
	require.NoError(d.t, err)
	require.NotNil(d.t, busy)
	assert.Equal(d.t, id, busy.Record.ID)
	_, err = l.Launch(d.t.Context(), jobs.Request{Instance: d.name, Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled})
	require.ErrorAs(d.t, err, &busy)
	assert.Equal(d.t, id, busy.Record.ID)
}

// killJob kills the process of the job, as the kernel does without memory.
func (d *dummy) killJob() {
	d.t.Helper()
	d.signalJob(syscall.SIGKILL)
}

func (d *dummy) signalJob(sig syscall.Signal) {
	d.t.Helper()
	pid, err := strconv.Atoi(d.show(d.job, "MainPID")["MainPID"])
	require.NoError(d.t, err)
	require.Greater(d.t, pid, 1)
	require.NoError(d.t, syscall.Kill(pid, sig))
}

// phase waits until the job is in one of the phases, if there are any, and returns the record.
func (d *dummy) phase(want ...jobs.Phase) (r jobs.Record) {
	d.t.Helper()
	d.eventually(fmt.Sprintf("the job is not %v", want), func() bool {
		rec, found, err := d.s.store.Load(d.name)
		r = rec
		return err == nil && found && (len(want) == 0 || slices.Contains(want, rec.Phase))
	})
	return r
}

// hangs waits until Steps.Down of the job hangs.
func (d *dummy) hangs() {
	d.t.Helper()
	d.eventually("the job does not work on the server", func() bool {
		return slices.Contains(d.phase().Points, pointHook)
	})
}

// ended waits for the end of a job and of its unit, and returns the record.
func (d *dummy) ended(id string) jobs.Record {
	d.t.Helper()
	d.eventually("the job does not end", func() bool {
		r := d.phase()
		return r.ID == id && r.Final()
	})
	d.jobGone()
	return d.phase()
}

func (d *dummy) history() (list []string) {
	d.t.Helper()
	h, err := d.s.store.History(d.name, 0)
	require.NoError(d.t, err)
	for _, e := range h {
		list = append(list, fmt.Sprintf("%s %s", e.Kind, e.Result))
	}
	return list
}

func (d *dummy) watchdog() (w jobs.Watchdog, alerts *[]string) {
	d.t.Helper()
	boot, err := jobs.BootID()
	require.NoError(d.t, err)
	alerts = new([]string)
	return jobs.Watchdog{
		Store: d.s.store, Server: d.s.lc, Launcher: d.s.launcher(d), BootID: boot,
		Unlock:  func(context.Context, string) error { return nil },
		Alert:   func(_ context.Context, _, what string) { *alerts = append(*alerts, what) },
		PutBack: func(context.Context, jobs.Record) error { return nil },
		Log:     func(f string, a ...any) { d.t.Logf("watchdog: "+f, a...) },
	}, alerts
}
