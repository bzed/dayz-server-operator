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

	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
)

func (e *env) unit() string {
	b, _ := os.ReadFile(filepath.Join(e.data, "q", "dzo-x.container"))
	if e.opts.Cfg.Remote() {
		b, _ = os.ReadFile(filepath.Join(e.data, "u", "dzo-x.service"))
	}
	return string(b)
}

// yaml changes the configuration of x.
func (e *env) yaml(old, now string) {
	e.t.Helper()
	p := filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
	b, err := os.ReadFile(p)
	require.NoError(e.t, err)
	require.Contains(e.t, string(b), old)
	write(e.t, p, strings.Replace(string(b), old, now, 1))
}

// applied is a server that runs g1, and whose unit has g2.
func applied(t *testing.T, remote bool) *env {
	t.Helper()
	e := newEnv(t)
	if remote {
		e.remote()
	}
	e.sync(false)
	require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
	e.localMod("tools", "g2")
	e.opts.Deploy = []string{"x"}
	e.sync(false)
	require.Contains(t, e.unit(), "/tools/g2:")
	return e
}

func TestPutBack(t *testing.T) {
	for name, remote := range map[string]bool{"quadlet": false, "supervised": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if remote {
				e.remote()
			}
			e.sync(false)
			before := e.unit()
			g, ok := resolve.UnitGens(before)
			require.True(t, ok, "the unit names its generations")
			assert.Equal(t, GensOf(e.inst("x")), g)
			require.NoError(t, RecordRunning(e.inst("x"), g))
			e.localMod("tools", "g2")
			e.opts.Deploy = []string{"x"}
			e.sync(false)
			require.NotEqual(t, before, e.unit())

			wrote, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
			require.NoError(t, err)
			assert.True(t, wrote)
			assert.Equal(t, before, e.unit())
			calls := e.calls()
			assert.Contains(t, calls[len(calls)-1], "daemon-reload")
			assert.Equal(t, []string{"@tools"}, Pending(e.inst("x")), "a sync holds it back again")

			wrote, err = PutBack(t.Context(), e.opts, e.lc, "x", "")
			require.NoError(t, err)
			assert.False(t, wrote)
			assert.Greater(t, len(e.calls()), len(calls), "but systemd may not know it yet")
		})
	}
}

func TestPutBackTheBuild(t *testing.T) {
	e := applied(t, false)
	e.install("dayz-stable", "2")
	require.NoError(t, resolve.PinBuild(e.inst("x").Paths.Runtime, "2"))
	e.sync(false)
	require.Contains(t, e.unit(), "/dayz-stable/2:/dayz")
	_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.NoError(t, err)
	assert.Contains(t, e.unit(), "/dayz-stable/2:/dayz", "that is for an upgrade to decide")
	assert.Contains(t, e.unit(), "/tools/g1:")
	_, err = PutBack(t.Context(), e.opts, e.lc, "x", "1")
	require.NoError(t, err)
	assert.Contains(t, e.unit(), "/dayz-stable/1:/dayz")
}

// The sync died after it wrote the unit, or the reload failed.
func TestPutBackLooksAtTheUnitToo(t *testing.T) {
	e := applied(t, false)
	i := e.inst("x")
	require.NoError(t, writeGens(gensFile(i.Paths.Runtime), Gens{Build: "1", Mods: map[string]string{"@tools": "g1"}}))
	wrote, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.NoError(t, err)
	assert.True(t, wrote)
	assert.Contains(t, e.unit(), "/tools/g1:")
}

func TestPutBackAChangedModList(t *testing.T) {
	t.Run("a new mod", func(t *testing.T) {
		e := applied(t, false)
		write(t, filepath.Join(e.data, "site", "site.yaml"), "image: localhost/dzo-runtime:test\nlocal_mods:\n  tools: {path: /nope}\n  more: {path: /nope}\n")
		e.yaml("  - {local: tools, server: true}\n", "  - {local: tools, server: true}\n  - {local: more, server: true}\n")
		e.localMod("more", "m1")
		e.sync(false)
		require.Contains(t, e.unit(), "@more")
		_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.NoError(t, err)
		assert.NotContains(t, e.unit(), "@more", "the server did not have it")
		assert.Contains(t, e.unit(), "/tools/g1:")
	})
	t.Run("a mod that left", func(t *testing.T) {
		e := applied(t, false)
		e.yaml("mods:\n  - {local: tools, server: true}\n", "")
		e.sync(false)
		_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.ErrorContains(t, err, "@tools")
	})
}

func TestPutBackFails(t *testing.T) {
	t.Run("the generation is gone", func(t *testing.T) {
		e := applied(t, false)
		require.NoError(t, product.LocalModStore(e.opts.Cfg.Paths.Cache, "tools").Remove("g1"))
		_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.ErrorContains(t, err, "not installed any more")
		assert.Contains(t, e.unit(), "/tools/g2:")
	})
	t.Run("what ran is not known", func(t *testing.T) {
		for _, file := range []string{"running.json", "generations.json"} {
			e := applied(t, false)
			write(t, filepath.Join(e.inst("x").Paths.Runtime, file), "{")
			_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
			require.ErrorContains(t, err, file)
		}
	})
}

func TestPutBackOfAServerThatWasNeverDeployed(t *testing.T) {
	e := newEnv(t)
	wrote, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.NoError(t, err)
	assert.False(t, wrote)
	assert.Empty(t, e.unit())
}
