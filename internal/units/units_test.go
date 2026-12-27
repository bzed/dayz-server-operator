// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t testing.TB, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

type env struct {
	t     testing.TB
	data  string
	opts  Options
	lc    instance.Lifecycle
	calls func() []string
}

func newEnv(t testing.TB) *env {
	t.Helper()
	data := t.TempDir()
	cfg, err := config.Parse([]byte("paths:\n  data: " + data + "\n"))
	require.NoError(t, err)
	e := &env{t: t, data: data}
	e.opts = Options{Cfg: cfg, DzoBin: "/usr/bin/dzo", QuadletDir: filepath.Join(data, "q"), UnitDir: filepath.Join(data, "u")}

	logf := filepath.Join(data, "systemctl.log")
	sc := filepath.Join(data, "systemctl")
	write(t, sc, "#!/bin/sh\necho \"$@\" >> "+logf+"\n")
	require.NoError(t, os.Chmod(sc, 0o755)) //nolint:gosec // fixture
	e.lc = instance.Lifecycle{Command: sc, UserMode: true}
	e.calls = func() []string {
		b, _ := os.ReadFile(logf)
		if len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}

	write(t, filepath.Join(data, "site", "site.yaml"), "image: localhost/dzo-runtime:test\nlocal_mods:\n  tools: {path: "+filepath.Join(data, "toolsrc")+"}\n")
	write(t, filepath.Join(data, "site", "instances", "x", "instance.yaml"), `name: x
product: dayz-stable
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2302, rcon: 2306, query: 27016}
network: host
mods:
  - {local: tools, server: true}
restarts: {schedule: ["04:00"], announce: {minutes: 30, lock: 7, kick: 3}}
backup: {schedule: ["00:00", "Sat 12:30"]}
updates: {check_interval: 30m, restart_minute: 0, restart_announce: {minutes: 30, lock: 7, kick: 3}}
`)
	write(t, filepath.Join(data, "site", "instances", "y", "instance.yaml"), `name: y
product: dayz-experimental
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2402, rcon: 2406, query: 27026}
network: host
`)
	e.install("dayz-stable", "1")
	e.localMod("tools", "g1")
	return e
}

func (e *env) install(prod, build string) {
	e.t.Helper()
	store := product.ProductStore(e.opts.Cfg.Paths.Cache, prod)
	dir, err := store.NewGeneration(build)
	require.NoError(e.t, err)
	write(e.t, filepath.Join(dir, "DayZServer"), "bin")
	require.NoError(e.t, store.SetCurrent(build))
}

func (e *env) localMod(name, gen string) {
	e.t.Helper()
	store := product.LocalModStore(e.opts.Cfg.Paths.Cache, name)
	dir, err := store.NewGeneration(gen)
	require.NoError(e.t, err)
	write(e.t, filepath.Join(dir, "addons", "a.pbo"), gen)
	require.NoError(e.t, store.SetCurrent(gen))
}

// current makes an installed generation of a local mod the current one.
func (e *env) current(name, gen string) {
	e.t.Helper()
	require.NoError(e.t, product.LocalModStore(e.opts.Cfg.Paths.Cache, name).SetCurrent(gen))
}

func (e *env) tree() *site.Tree {
	e.t.Helper()
	tree, err := site.LoadTree(e.opts.Cfg.Paths.Site)
	require.NoError(e.t, err)
	return tree
}

// remote switches the environment to podman.mode remote with a binary that
// exists, as the appliance has one.
func (e *env) remote() {
	e.t.Helper()
	bin := filepath.Join(e.data, "dzo")
	write(e.t, bin, "dzo v1")
	require.NoError(e.t, os.Chmod(bin, 0o755)) //nolint:gosec // fixture
	e.opts.Cfg.Binary = bin
	e.opts.Cfg.Podman.Mode = config.PodmanRemote
}

func (e *env) sync(dry bool) Result {
	e.t.Helper()
	res, err := Sync(e.t.Context(), e.opts, e.tree(), e.lc, dry)
	require.NoError(e.t, err)
	return res
}

func TestSyncWritesTheUnitsAnInstallationNeeds(t *testing.T) {
	e := newEnv(t)
	res := e.sync(false)
	for _, f := range []string{
		"q/dzo-x.container",
		"u/dzo-restart-x.timer", "u/dzo-restart-x.service", "u/dzo-backup-x.timer", "u/dzo-backup-x.service",
		"u/dzo-update-check.timer", "u/dzo-update-check.service", "u/dzo-backup-prune.timer", "u/dzo-status.timer", "u/dzo-exporter.service",
	} {
		b, err := os.ReadFile(filepath.Join(e.data, f))
		require.NoError(t, err, f)
		assert.True(t, strings.HasPrefix(string(b), Header), "%s:\n%s", f, b)
	}
	assert.NoFileExists(t, filepath.Join(e.data, "q", "dzo-y.container"), "an instance without its server build has no unit")
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "instance y is not deployed")
	read := func(f string) string { b, _ := os.ReadFile(filepath.Join(e.data, f)); return string(b) }
	assert.Contains(t, read("u/dzo-restart-x.service"), "ExecStart=/usr/bin/dzo restart x --scheduled --minutes 30 --lock 7 --kick 3\n")
	assert.Contains(t, read("u/dzo-restart-x.timer"), "OnCalendar=*-*-* 03:30:00")
	bt := read("u/dzo-backup-x.timer")
	assert.Contains(t, bt, "OnCalendar=*-*-* 00:00:00\n")
	assert.Contains(t, bt, "OnCalendar=Sat *-*-* 12:30:00\n")
	assert.Contains(t, read("u/dzo-backup-x.service"), "backup create x --reason scheduled")
	assert.Contains(t, read("u/dzo-backup-x.timer"), "Persistent=true")
	assert.Contains(t, read("u/dzo-update-check.timer"), "OnCalendar=*:0/30", "update check follows the smallest check_interval")
	assert.Contains(t, read("u/dzo-update-check.timer"), "OnCalendar=*:30:00", "update check follows the smallest check_interval")
	assert.Contains(t, read("u/dzo-update-check.service"), "update check --apply")
	assert.Contains(t, read("u/dzo-exporter.service"), "ExecReload=/bin/kill -HUP $MAINPID")
	assert.Contains(t, read("u/dzo-exporter.service"), "ExecStart=/usr/bin/dzo exporter")
	assert.Contains(t, read("q/dzo-x.container"), "Image=localhost/dzo-runtime:test")
	calls := strings.Join(e.calls(), "\n")
	assert.Contains(t, calls, "--user daemon-reload")
	assert.Contains(t, calls, "enable --now")
	assert.Contains(t, calls, "dzo-exporter.service")
	assert.Contains(t, calls, "dzo-restart-x.timer")
	assert.NotContains(t, calls, "dzo-x.service", "a game server must never be started by a sync")
}

func TestSyncIsIdempotentAndRemovesWhatNoLongerApplies(t *testing.T) {
	e := newEnv(t)
	first := e.sync(false)
	n := len(e.calls())
	second := e.sync(false)
	assert.Empty(t, second.Written, "a second sync must change nothing")
	assert.Equal(t, len(first.Written), second.Unchanged, "a second sync must change nothing")
	if got := e.calls(); len(got) == n || strings.Contains(strings.Join(got[n:], "\n"), "daemon-reload") {
		t.Logf("calls after the second sync: %v", got[n:])
	}
	assert.NotContains(t, strings.Join(e.calls()[n:], "\n"), "daemon-reload", "no daemon-reload when nothing changed")

	// the schedule goes: its timer must go, with a disable first
	write(t, filepath.Join(e.data, "site", "instances", "x", "instance.yaml"), `name: x
product: dayz-stable
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2302, rcon: 2306, query: 27016}
network: host
mods:
  - {local: tools, server: true}
`)
	// a unit that is not ours stays
	write(t, filepath.Join(e.data, "u", "dzo-image-refresh.timer"), "[Timer]\nOnCalendar=weekly\n")
	third := e.sync(false)
	assert.Len(t, third.Removed, 4, "restart timer+service, backup timer+service") // removed = %v
	assert.NoFileExists(t, filepath.Join(e.data, "u", "dzo-restart-x.timer"), "the restart timer must be gone")
	assert.FileExists(t, filepath.Join(e.data, "u", "dzo-image-refresh.timer"), "a unit without dzo's header is not ours and must stay")
	for _, u := range []string{"dzo-backup-x.service", "dzo-backup-x.timer", "dzo-restart-x.service", "dzo-restart-x.timer"} {
		assert.Contains(t, e.calls(), "--user disable --now "+u)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	res := e.sync(true)
	assert.NotEmpty(t, res.Written, "a dry run reports what it would write")
	assert.NoDirExists(t, e.opts.UnitDir, "a dry run must not create anything")
	assert.Empty(t, e.calls(), "a dry run must not call systemctl")
}

func TestPendingIsWhatChangedSinceTheUnitWasWritten(t *testing.T) {
	e := newEnv(t)
	inst := func() *resolve.Instance {
		i, err := resolve.Resolve(e.opts.Cfg, e.tree(), "x")
		require.NoError(t, err)
		return i
	}
	assert.Nil(t, Pending(inst()), "an instance that was never deployed has nothing pending")
	e.sync(false)
	assert.Empty(t, Pending(inst()), "just deployed")
	g, ok := Applied(inst())
	require.True(t, ok)
	assert.Equal(t, "1", g.Build)
	assert.Equal(t, "g1", g.Mods["@tools"])
	e.localMod("tools", "g2")
	assert.Equal(t, []string{"@tools"}, Pending(inst()), "a new mod generation")
	e.install("dayz-stable", "2")
	assert.Equal(t, []string{"@tools", "build"}, Pending(inst()), "a new build too")
	e.sync(false)
	assert.Len(t, Pending(inst()), 2, "a plain sync does not deploy pending updates")
	e.opts.Deploy = []string{"x"}
	e.sync(false)
	assert.Equal(t, []string{"build"}, Pending(inst()), "deploying brings the mods up to date, the build waits for an upgrade")
	g, _ = Applied(inst())
	assert.Equal(t, "1", g.Build, "the unit still runs build 1")
	i := inst()
	assert.Equal(t, "1", i.Product.Build, "pinned")
	assert.Equal(t, "2", i.Product.Latest, "latest")
	require.NoError(t, resolve.PinBuild(inst().Paths.Runtime, "2"))
	e.sync(false)
	assert.Empty(t, Pending(inst()), "after the upgrade nothing is pending")
	g, _ = Applied(inst())
	assert.Equal(t, "2", g.Build, "the unit runs build 2 now")
}

func TestCalendar(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "hourly", 30 * time.Minute: "*:0/30", 15 * time.Minute: "*:0/15", 7 * time.Minute: "hourly", time.Hour: "hourly",
		2 * time.Hour: "*-*-* 0/2:00", 6 * time.Hour: "*-*-* 0/6:00", 5 * time.Hour: "daily", 24 * time.Hour: "daily",
	} {
		assert.Equal(t, want, Calendar(d), "Calendar(%s)", d)
	}
}

func TestConfigPathIsPassedOnWhenItIsNotTheDefault(t *testing.T) {
	e := newEnv(t)
	e.opts.ConfigPath = "/srv/dzo/config.yaml"
	files, _, err := Desired(e.opts, e.tree())
	require.NoError(t, err)
	for _, f := range files {
		if f.Name == "dzo-update-check.service" {
			assert.Contains(t, f.Content, "update check --apply --config /srv/dzo/config.yaml", "the units must run with the same config")
		}
	}
	e.opts.ConfigPath = DefaultConfig
	files, _, _ = Desired(e.opts, e.tree())
	for _, f := range files {
		assert.NotContains(t, f.Content, "--config", "the default config path is not repeated")
	}
}

func TestPendingUpdatesAreHeldBackUntilTheInstanceIsDeployed(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	unit := filepath.Join(e.data, "q", "dzo-x.container")
	before, _ := os.ReadFile(unit)

	e.localMod("tools", "g2") // an update lands in the cache
	res := e.sync(false)
	after, _ := os.ReadFile(unit)
	assert.Equal(t, string(before), string(after), "a pending update must not reach the unit of a running server")
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "instance x: @tools pending")
	}
	assert.True(t, warned, "warnings = %v", res.Warnings)
	inst, _ := resolve.Resolve(e.opts.Cfg, e.tree(), "x")
	assert.Len(t, Pending(inst), 1, "the update must stay pending")
	for _, f := range res.Removed {
		assert.False(t, strings.HasSuffix(f, "dzo-x.container"), "a held unit must not be removed as stale")
	}

	e.opts.Deploy = []string{"x"}
	e.sync(false)
	after, _ = os.ReadFile(unit)
	assert.NotEqual(t, string(before), string(after), "deploying writes the new generation")
	assert.Contains(t, string(after), "g2", "deploying writes the new generation")
	assert.Empty(t, Pending(inst), "deployed")

	// "*" deploys everything
	e.localMod("tools", "g3")
	e.opts.Deploy = []string{"*"}
	e.sync(false)
	after, _ = os.ReadFile(unit)
	assert.Contains(t, string(after), "g3", "* deploys every instance")
}

// addMod puts the local mod name at the end of the list of x, with gen as the generation that is current.
func (e *env) addMod(name, gen string) {
	e.t.Helper()
	siteYAML := filepath.Join(e.data, "site", "site.yaml")
	b, err := os.ReadFile(siteYAML)
	require.NoError(e.t, err)
	if !strings.Contains(string(b), "\n  "+name+":") {
		write(e.t, siteYAML, string(b)+"  "+name+": {path: "+filepath.Join(e.data, name+"src")+"}\n")
	}
	e.yaml("  - {local: tools, server: true}\n", "  - {local: tools, server: true}\n  - {local: "+name+", server: true}\n")
	e.localMod(name, gen)
}

// dropMod takes the local mod name out of the list of x.
func (e *env) dropMod(name string) {
	e.t.Helper()
	e.yaml("\n  - {local: "+name+", server: true}", "")
}

// A server that waits for a restart gets the mod list of the site: the render of the start that systemd does
// after a crash must be for the list that the unit names. The mods that it runs keep their generation.
func TestAHeldServerGetsItsNewModList(t *testing.T) {
	e := newEnv(t)
	e.addMod("old", "c1")
	e.sync(false)
	unit := e.opts.quadletFile("x")
	before, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	require.Contains(t, string(before), "/old/c1:")
	require.NotContains(t, string(before), "@more")

	e.localMod("tools", "g2") // waits for the restart
	e.addMod("more", "m1")
	e.dropMod("old")
	plan := e.sync(true)
	assert.Contains(t, plan.Written, unit, "a dry run says that the unit would be written")
	still, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Equal(t, string(before), string(still), "a dry run writes nothing")

	res := e.sync(false)
	after, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Contains(t, res.Written, unit, "the list of the unit changed")
	assert.Contains(t, string(after), "/dayz-stable/1:/dayz", "the build it runs stays")
	assert.Contains(t, string(after), "/tools/g1:", "a mod of the unit keeps the generation the server runs")
	assert.Contains(t, string(after), "/more/m1:", "a mod that joins the list gets the current generation")
	assert.NotContains(t, string(after), "@old", "a mod that leaves the list leaves the unit")
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "instance x: @tools pending")
	assert.Empty(t, e.sync(false).Written, "a second sync changes nothing")
}

func TestAHeldServerKeepsItsUnitWithoutAListChange(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	unit := e.opts.quadletFile("x")
	before, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	e.localMod("tools", "g2")
	res := e.sync(false)
	after, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "only the update waits")
	assert.NotContains(t, res.Written, unit, "a unit is written only when its list changed")
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "instance x: @tools pending")

	// The unit of an older dzo names no generations: which ones it runs is not known, so it stays.
	t.Run("a unit without generations", func(t *testing.T) {
		e := newEnv(t)
		e.sync(false)
		unit := e.opts.quadletFile("x")
		b, err := os.ReadFile(unit) //nolint:gosec // test fixture
		require.NoError(t, err)
		without, rest, ok := strings.Cut(string(b), "ExecStartPre=/usr/bin/dzo instance render")
		require.True(t, ok)
		_, tail, ok := strings.Cut(rest, "\n")
		require.True(t, ok)
		write(t, unit, without+tail)
		e.localMod("tools", "g2")
		res := e.sync(false)
		after, err := os.ReadFile(unit) //nolint:gosec // test fixture
		require.NoError(t, err)
		assert.Equal(t, without+tail, string(after), "the unit it has stays")
		assert.NotContains(t, res.Written, unit)
		assert.NotContains(t, strings.Join(res.Warnings, "\n"), "keeps the mod list")
	})
}

// The generation of a mod that the unit runs is gone: no unit can be written, and the unit that is there stays.
func TestAHeldServerWhoseVersionIsGone(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	unit := e.opts.quadletFile("x")
	before, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	e.localMod("tools", "g2")
	require.NoError(t, product.LocalModStore(e.opts.Cfg.Paths.Cache, "tools").Remove("g1"))
	res := e.sync(false)
	after, err := os.ReadFile(unit) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "without the generation nothing can be written")
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "not installed any more")
	assert.Equal(t, []string{"@tools"}, Pending(e.inst("x")), "the update still waits")
}

// The record of the applied generations stays that of the unit: the restart job announces and installs the
// update that waits. A record of the current ones would say that nothing waits.
func TestAHeldServerStillHasAPendingUpdate(t *testing.T) {
	e := newEnv(t)
	e.addMod("old", "c1")
	e.sync(false)
	e.localMod("tools", "g2")
	e.addMod("more", "m1")
	e.dropMod("old")
	res := e.sync(false)
	unit := e.opts.quadletFile("x")
	assert.Contains(t, res.Written, unit, "it is the rewrite of the unit that is measured here")
	assert.Equal(t, []string{"@tools"}, Pending(e.inst("x")))
	g, ok := Applied(e.inst("x"))
	require.True(t, ok)
	assert.Equal(t, Gens{Build: "1", Mods: map[string]string{"@tools": "g1", "@old": "c1"}}, g,
		"the record is what the unit ran, not what the site lists")
}

func TestDesiredRemoteWritesService(t *testing.T) {
	e := newEnv(t)
	e.remote()
	files, _, err := Desired(e.opts, e.tree())
	require.NoError(t, err)
	var service *File
	for i := range files {
		f := &files[i]
		assert.False(t, strings.HasSuffix(f.Name, ".container"), "remote mode writes no quadlet: %+v", *f)
		if f.Name == "dzo-x.service" {
			service = f
		}
	}
	require.NotNil(t, service, "want dzo-x.service")
	assert.Equal(t, Systemd, service.Dir, "the supervised unit is a plain systemd unit")
	assert.True(t, service.Install, "the instance unit must be enabled (and never started)")
	assert.Contains(t, service.Content, "Type=notify\n")
	assert.Contains(t, service.Content, "ExecStart=/usr/bin/dzo instance supervise x -- run --name dzo-x --replace --rm --network host ",
		"the unit carries the supervisor and the podman run arguments")

	e.sync(false)
	assert.NoFileExists(t, filepath.Join(e.opts.QuadletDir, "dzo-x.container"), "no quadlet in remote mode")
	assert.FileExists(t, filepath.Join(e.opts.UnitDir, "dzo-x.service"))
}

// assertNeverStops fails for every systemctl call that stops or disables unit.
func assertNeverStops(t *testing.T, calls []string, unit string) {
	t.Helper()
	for _, c := range calls {
		if !strings.Contains(c, unit) {
			continue
		}
		for _, verb := range []string{"disable", "stop", "start", "--now"} {
			// "start" also covers "restart".
			assert.NotContains(t, c, verb, "a sync must never stop or start %s: %q", unit, c)
		}
	}
}

func TestSyncModeSwitchKeepsRunningInstance(t *testing.T) {
	e := newEnv(t)
	e.sync(false) // local: a quadlet
	container := filepath.Join(e.opts.QuadletDir, "dzo-x.container")
	service := filepath.Join(e.opts.UnitDir, "dzo-x.service")
	assert.FileExists(t, container)

	// local -> remote: the quadlet goes, the supervised unit comes, nothing is stopped
	e.remote()
	res := e.sync(false)
	assert.Contains(t, res.Removed, container, "the quadlet must be replaced")
	assert.NoFileExists(t, container)
	assert.FileExists(t, service)
	calls := strings.Join(e.calls(), "\n")
	assert.Contains(t, calls, "enable dzo-x.service", "the supervised unit must be enabled")
	assertNeverStops(t, e.calls(), "dzo-x.service")

	// remote -> local: the supervised unit goes, the quadlet comes back, still nothing is stopped
	e.opts.Cfg.Podman.Mode = config.PodmanLocal
	res = e.sync(false)
	assert.Contains(t, res.Removed, service, "the supervised unit must be replaced")
	assert.NoFileExists(t, service)
	assert.FileExists(t, container)
	assertNeverStops(t, e.calls(), "dzo-x.service")
}

func TestSyncRemoteHoldsPendingUpdate(t *testing.T) {
	e := newEnv(t)
	e.remote()
	e.sync(false)
	unit := filepath.Join(e.opts.UnitDir, "dzo-x.service")
	before, err := os.ReadFile(unit)
	require.NoError(t, err)
	assert.Contains(t, string(before), "g1", "the deployed unit carries the generation it runs")
	inst := func() *resolve.Instance {
		i, err := resolve.Resolve(e.opts.Cfg, e.tree(), "x")
		require.NoError(t, err)
		return i
	}

	e.localMod("tools", "g2") // an update lands in the cache
	res := e.sync(false)
	after, err := os.ReadFile(unit)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "a pending update must not change the unit")
	assert.Contains(t, string(after), "g1", "the held unit keeps the arguments of the generation it runs")
	assert.Len(t, Pending(inst()), 1, "the hold is looked up in the systemd dir: the update stays pending")
	warned := false
	for _, w := range res.Warnings {
		warned = warned || strings.Contains(w, "instance x: @tools pending")
	}
	assert.True(t, warned, "warnings = %v", res.Warnings)
	assert.NotContains(t, res.Removed, unit, "a held unit must not be removed as stale")

	e.opts.Deploy = []string{"x"}
	e.sync(false)
	after, err = os.ReadFile(unit)
	require.NoError(t, err)
	assert.Contains(t, string(after), "g2", "deploying writes the new generation into the unit")
	assert.Empty(t, Pending(inst()), "deploying records the new generations")
}

func TestSyncModeSwitchWithPendingUpdateWritesTheNewUnit(t *testing.T) {
	e := newEnv(t)
	e.sync(false) // local: the quadlet is what exists
	inst := func() *resolve.Instance {
		i, err := resolve.Resolve(e.opts.Cfg, e.tree(), "x")
		require.NoError(t, err)
		return i
	}
	e.localMod("tools", "g2")

	// Nothing to hold: the unit of the other mode is what is there, so the
	// switch must write (and record) the new one instead of waiting.
	e.remote()
	res := e.sync(false)
	assert.FileExists(t, filepath.Join(e.opts.UnitDir, "dzo-x.service"))
	assert.Empty(t, Pending(inst()), "a mode switch writes the new unit and records the generations")
	for _, w := range res.Warnings {
		assert.NotContains(t, w, "pending", "nothing is held across a mode switch, warnings = %v", res.Warnings)
	}
}

func unitNames(t testing.TB, e *env) map[string]string {
	t.Helper()
	files, _, err := Desired(e.opts, e.tree())
	require.NoError(t, err)
	out := map[string]string{}
	for _, f := range files {
		out[f.Name] = f.Content
	}
	return out
}

func TestServeAndWebUnits(t *testing.T) {
	e := newEnv(t)
	got := unitNames(t, e)
	assert.NotContains(t, got, "dzo-serve.service", "without an instance that runs dzo-admin, dzo serve is not needed")
	assert.NotContains(t, got, "dzo-web.service", "the web interface is optional: off until it is set up")
	// set up: this host's API token exists
	write(t, filepath.Join(e.opts.Cfg.Paths.Secrets, "web.token"), "tok")
	assert.Contains(t, unitNames(t, e), "dzo-web.service", "with web.token in place the web interface is set up")
	off := false
	e.opts.Cfg.Web.Enabled = &off
	assert.NotContains(t, unitNames(t, e), "dzo-web.service", "web.enabled: false switches the unit off")
	e.opts.Cfg.Web.Enabled = nil
	require.NoError(t, os.Remove(filepath.Join(e.opts.Cfg.Paths.Secrets, "web.token")))
	// set up: an API of its own
	e.opts.Cfg.Web.API.URL, e.opts.Cfg.Web.API.TokenFile = "https://serve.example", "/x"
	assert.Contains(t, unitNames(t, e), "dzo-web.service", "with web.api the web interface is set up")
	e.opts.Cfg.Web.API.URL, e.opts.Cfg.Web.API.TokenFile = "", ""

	yes, no := true, false
	e.opts.Cfg.Serve.Enabled, e.opts.Cfg.Web.Enabled = &yes, &yes
	got = unitNames(t, e)
	assert.Contains(t, got["dzo-serve.service"], "ExecStart=/usr/bin/dzo serve\n")
	assert.Contains(t, got["dzo-serve.service"], "ExecReload=/bin/kill -HUP $MAINPID")
	assert.Contains(t, got["dzo-web.service"], "ExecStart=/usr/bin/dzo web\n")
	assert.Contains(t, got["dzo-web.service"], "ExecReload=/bin/kill -HUP $MAINPID", "a reload re-reads the certificate files")
	assert.Contains(t, got["dzo-web.service"], "WantedBy=default.target")
	for _, unit := range []string{"dzo-serve.service", "dzo-web.service", "dzo-exporter.service"} {
		service, _, _ := strings.Cut(got[unit], "[Install]")
		_, service, _ = strings.Cut(service, "[Service]")
		assert.Contains(t, service, "\nRestartForceExitStatus=SIGHUP\n", "%s: systemd takes the death by a HUP for a clean exit", unit)
	}

	// an instance with the dzo-admin mod needs serve, unless it is switched off
	write(t, filepath.Join(e.data, "site", "site.yaml"), "image: localhost/dzo-runtime:test\nlocal_mods:\n  tools: {path: "+filepath.Join(e.data, "toolsrc")+"}\n  dzo-admin: {path: "+filepath.Join(e.data, "toolsrc")+"}\n")
	write(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), `name: y
product: dayz-experimental
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2402, rcon: 2406, query: 27026}
network: host
mods:
  - {local: dzo-admin, server: true}
`)
	e.opts.Cfg.Serve.Enabled = nil
	assert.Contains(t, unitNames(t, e), "dzo-serve.service", "an instance that runs dzo-admin needs dzo serve")
	e.opts.Cfg.Serve.Enabled = &no
	assert.NotContains(t, unitNames(t, e), "dzo-serve.service", "serve.enabled: false switches the unit off")
}

func adminEnv(t testing.TB) *env {
	t.Helper()
	e := newEnv(t)
	write(t, filepath.Join(e.data, "site", "site.yaml"), "image: localhost/dzo-runtime:test\nlocal_mods:\n  tools: {path: "+filepath.Join(e.data, "toolsrc")+"}\n  dzo-admin: {path: "+filepath.Join(e.data, "toolsrc")+"}\n")
	write(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), `name: y
product: dayz-experimental
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2402, rcon: 2406, query: 27026}
network: host
mods:
  - {local: dzo-admin, server: true}
`)
	return e
}

func TestSyncCopiesHealthBinary(t *testing.T) {
	e := newEnv(t)
	e.remote()
	dst := filepath.Join(e.data, "bin", "dzo")

	e.sync(true)
	assert.NoFileExists(t, dst, "a dry run must not copy the health binary")

	e.sync(false)
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "dzo v1", string(got))
	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the host's podman and the container must be able to read and run the copy")
	unit, err := os.ReadFile(filepath.Join(e.opts.UnitDir, "dzo-x.service"))
	require.NoError(t, err)
	assert.Contains(t, string(unit), dst+":/usr/local/bin/dzo:ro", "the unit mounts the copy, not the appliance's binary")

	// The same content is not written again: rewriting it would give the copy a
	// new inode for nothing, and a running container pins the one it has.
	e.sync(false)
	again, err := os.Stat(dst)
	require.NoError(t, err)
	assert.True(t, os.SameFile(info, again), "an unchanged binary must not be rewritten")
}

func TestSyncReplacesHealthBinaryAtomically(t *testing.T) {
	e := newEnv(t)
	e.remote()
	e.sync(false)
	dst := filepath.Join(e.data, "bin", "dzo")

	old, err := os.Open(dst)
	require.NoError(t, err)
	defer old.Close() //nolint:errcheck // read-only fixture

	write(t, e.opts.Cfg.Binary, "dzo v2")
	e.sync(false)

	// A bind mount pins the inode: what a running container already opened still
	// reads the binary it started with, exactly as with /usr/bin/dzo on a host.
	buf := make([]byte, len("dzo v1"))
	_, err = io.ReadFull(old, buf)
	require.NoError(t, err)
	assert.Equal(t, "dzo v1", string(buf), "the open handle keeps the old binary")
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "dzo v2", string(got), "the path has the new binary")
}

func TestSyncCreatesTheAnnounceToken(t *testing.T) {
	e := adminEnv(t)
	tree, err := site.LoadTree(filepath.Join(e.data, "site"))
	require.NoError(t, err)
	path := filepath.Join(e.opts.Cfg.Paths.Secrets, "announce.token")
	_, err = Sync(t.Context(), e.opts, tree, e.lc, true)
	require.NoError(t, err)
	require.NoFileExists(t, path, "a dry run must not create the token")
	_, err = Sync(t.Context(), e.opts, tree, e.lc, false)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "announce.token")
	first, _ := os.ReadFile(path)
	store := api.NewTokenStore(filepath.Join(e.opts.Cfg.Paths.Secrets, "api-tokens.json"))
	p, ok := store.Lookup(strings.TrimSpace(string(first)))
	require.True(t, ok, "want a valid announcer token")
	require.Equal(t, api.RoleAnnouncer, p.Token.Role)
	_, err = Sync(t.Context(), e.opts, tree, e.lc, false)
	require.NoError(t, err)
	again, _ := os.ReadFile(path)
	assert.Equal(t, string(first), string(again), "a valid token must be kept")
	toks, _ := store.List()
	require.NoError(t, store.Revoke(toks[0].ID))
	_, err = Sync(t.Context(), e.opts, tree, e.lc, false)
	require.NoError(t, err)
	again, _ = os.ReadFile(path)
	assert.NotEqual(t, string(first), string(again), "a revoked token must be replaced")
}

func TestSyncWithoutTheAdminModMakesNoAnnounceToken(t *testing.T) {
	e := newEnv(t)
	tree, err := site.LoadTree(filepath.Join(e.data, "site"))
	require.NoError(t, err)
	_, err = Sync(t.Context(), e.opts, tree, e.lc, false)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(e.opts.Cfg.Paths.Secrets, "announce.token"), "no instance runs dzo-admin: no token needed")
}

// A check that runs less than once an hour can fall into quiet_hours every time.
func TestTheUpdateCheckRunsAtLeastHourly(t *testing.T) {
	for _, interval := range []string{"24h", "5h", "2h"} {
		e := newEnv(t)
		yaml := filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
		b, err := os.ReadFile(yaml)
		require.NoError(t, err)
		write(t, yaml, strings.Replace(string(b), "check_interval: 30m, restart_minute: 0, ", "check_interval: "+interval+", ", 1))
		e.sync(false)
		timer, err := os.ReadFile(filepath.Join(e.data, "u", "dzo-update-check.timer"))
		require.NoError(t, err)
		assert.Contains(t, string(timer), "OnCalendar=hourly\n", interval)
	}
}

// An error of a file of one server is about that server, also if the file is not its unit: the job of another
// server must not name it, and that of its own must.
func TestAnErrorOfAFileIsAboutItsServer(t *testing.T) {
	for file, dir := range map[string]bool{
		"dzo-restart-x.timer": true, "dzo-restart-x.service": true, "dzo-backup-x.timer": true, "dzo-x.service.d": false,
	} {
		e := newEnv(t)
		path := filepath.Join(e.opts.UnitDir, file)
		if dir { // in the way of the rename
			write(t, filepath.Join(path, "x"), "")
		} else { // in the way of the directory
			write(t, path, "")
		}
		_, err := Sync(t.Context(), e.opts, e.tree(), e.lc, false)
		var scope *site.ScopeError
		require.ErrorAs(t, err, &scope, file)
		assert.Equal(t, "x", scope.Instance, file)
	}
	// A timer that is not wanted any more.
	e := newEnv(t)
	e.sync(false)
	p := filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	write(t, p, strings.Replace(string(b), `schedule: ["04:00"], `, "", 1))
	dir := e.opts.UnitDir
	require.NoError(t, os.Chmod(dir, 0o500))       //nolint:gosec // fixture
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // fixture
	_, err = Sync(t.Context(), e.opts, e.tree(), e.lc, false)
	var scope *site.ScopeError
	if os.Getuid() != 0 {
		require.ErrorAs(t, err, &scope)
		assert.Equal(t, "x", scope.Instance)
	}

	e = newEnv(t)
	write(t, filepath.Join(e.opts.UnitDir, "dzo-logs.timer", "x"), "")
	_, err = Sync(t.Context(), e.opts, e.tree(), e.lc, false)
	scope = nil
	require.ErrorAs(t, err, &scope)
	assert.Empty(t, scope.Instance)
}

// The timers of a server are not its unit: they are written while that is held back.
func TestTheTimersOfAHeldServerAreWritten(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.localMod("tools", "g2")
	p := filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	write(t, p, strings.Replace(string(b), "04:00", "05:00", 1))
	res := e.sync(false)
	assert.Equal(t, []string{filepath.Join(e.opts.UnitDir, "dzo-restart-x.timer")}, res.Written)
	assert.NoFileExists(t, filepath.Join(e.data, "instances", "x", "runtime", "unread.json"))
}

// A mod is in the list of the site before it is downloaded. The server needs its unit to start again after a crash.
func TestAServerWithAMissingModKeepsItsUnit(t *testing.T) {
	const more = "\n  - {id: 1559212036}"
	for _, mode := range []string{"local", "remote"} {
		for _, deploy := range []string{"", "*"} {
			t.Run(mode+deploy, func(t *testing.T) {
				e := newEnv(t)
				unit := e.opts.quadletFile("x")
				if mode == "remote" {
					e.remote()
					unit = e.opts.serviceFile("x")
				}
				if deploy != "" {
					e.opts.Deploy = []string{deploy}
				}
				e.sync(false)
				before, err := os.ReadFile(unit) //nolint:gosec // test fixture
				require.NoError(t, err)
				e.yaml("{local: tools, server: true}", "{local: tools, server: true}"+more)
				e.yaml("04:00", "06:00")

				assert.NotContains(t, e.sync(true).Removed, unit)
				res := e.sync(false)
				assert.Empty(t, res.Removed)
				assert.Equal(t, []string{"dzo-restart-x.timer"}, names(res.Written), "its timers follow the site")
				after, err := os.ReadFile(unit) //nolint:gosec // test fixture
				require.NoError(t, err)
				assert.Equal(t, string(before), string(after))
				assert.Contains(t, strings.Join(res.Warnings, "\n"),
					"instance x keeps the unit it has, a restart is not possible yet: mod 1559212036: not downloaded")
				assertNeverStops(t, e.calls(), "dzo-x.service")
				g, _, err := readGens(gensFile(e.opts.runtime("x")))
				require.NoError(t, err)
				assert.Len(t, g.Mods, 1, "the record is that of the unit")

				store := product.ModStore(e.opts.Cfg.Paths.Cache, 221100, 1559212036)
				dir, err := store.NewGeneration("m1")
				require.NoError(t, err)
				write(t, filepath.Join(dir, "addons", "a.pbo"), "m1")
				require.NoError(t, store.SetCurrent("m1"))
				assert.Equal(t, []string{filepath.Base(unit)}, names(e.sync(false).Written), "the download brings the new unit")
				after, err = os.ReadFile(unit) //nolint:gosec // test fixture
				require.NoError(t, err)
				assert.Contains(t, string(after), "m1")
			})
		}
	}
}

// After a switch of podman.mode, the unit of the other mode is the only one that can start the server.
func TestAServerWithAMissingModKeepsTheUnitOfTheOtherMode(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.yaml("{local: tools, server: true}", "{local: tools, server: true}\n  - {id: 1559212036}")
	e.remote()
	res := e.sync(false)
	assert.Empty(t, res.Removed)
	assert.FileExists(t, e.opts.quadletFile("x"))
	assert.NoFileExists(t, e.opts.serviceFile("x"))

	e.yaml("\n  - {id: 1559212036}", "")
	res = e.sync(false)
	assert.Equal(t, []string{"dzo-x.container"}, names(res.Removed))
	assert.FileExists(t, e.opts.serviceFile("x"))

	e.yaml("{local: tools, server: true}", "{local: tools, server: true}\n  - {id: 1559212036}")
	e.opts.Cfg.Podman.Mode = config.PodmanLocal
	assert.Empty(t, e.sync(false).Removed)
	assert.FileExists(t, e.opts.serviceFile("x"))
	assertNeverStops(t, e.calls(), "dzo-x.service")
}
