// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeTree puts these files below a fresh directory and loads it.
func writeTree(t *testing.T, files map[string]string) (*Tree, string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	tree, err := LoadTree(dir)
	require.NoError(t, err, "LoadTree")
	return tree, dir
}

const alphaFile = `name: alpha
product: dayz
map: m
mission_source: {preset: vanilla}
ports: {game: 2302}
network: host
mods:
  - {id: 1}  # One
`

func TestWithReplacesTheContent(t *testing.T) {
	tree, _ := writeTree(t, map[string]string{
		"site.yaml":                      "defaults:\n  updates:\n    policy: auto\n",
		"instances/alpha/instance.yaml":  alphaFile,
		"localmods/dzo-admin/config.cpp": "// x\n",
	})

	next, err := tree.With(map[string][]byte{
		"site.yaml":                     []byte("defaults:\n  updates:\n    policy: notify\n"),
		"instances/alpha/instance.yaml": []byte("name: alpha\nproduct: dayz\nmap: m\nmission_source: {preset: vanilla}\nports: {game: 2302}\nnetwork: host\nmods:\n  - {id: 2}\n"),
	})
	require.NoError(t, err, "With")

	assert.Equal(t, UpdatePolicy("notify"), next.Site.Defaults.Updates.Policy)
	assert.Equal(t, "m", next.Instances["alpha"].Map)
	assert.Equal(t, []ModRef{{ID: 2}}, next.Instances["alpha"].Mods)
	assert.Equal(t, next.Dir, tree.Dir)

	assert.Equal(t, UpdatePolicy("auto"), tree.Site.Defaults.Updates.Policy, "the tree itself is not changed")
	assert.Equal(t, "m", tree.Instances["alpha"].Map)

	// The maps are copies: a caller that changes the result leaves the tree alone.
	delete(next.Instances, "alpha")
	assert.Contains(t, tree.Instances, "alpha")
}

func TestWithAddsAServer(t *testing.T) {
	tree, _ := writeTree(t, map[string]string{"instances/alpha/instance.yaml": alphaFile})
	next, err := tree.With(map[string][]byte{
		"instances/beta/instance.yaml": []byte("name: beta\nproduct: dayz\nmap: m\nmission_source: {preset: vanilla}\nports: {game: 2402}\nnetwork: host\n"),
	})
	require.NoError(t, err, "With")
	assert.Equal(t, []string{"alpha", "beta"}, next.InstanceNames())
	assert.Equal(t, []string{"alpha"}, tree.InstanceNames())
}

func TestWithKeepsTheSameErrorsAsLoadTree(t *testing.T) {
	tree, dir := writeTree(t, map[string]string{
		"site.yaml":                     "defaults: {}\n",
		"instances/alpha/instance.yaml": alphaFile,
	})

	broken := map[string]map[string]string{
		"a file that is no YAML": {"instances/alpha/instance.yaml": "name: alpha\nmap: [\n"},
		"an unknown key":         {"instances/alpha/instance.yaml": "name: alpha\nproduct: dayz\nmap: m\nmission_source: {preset: vanilla}\nports: {game: 2302}\nnetwork: host\nwrong_key: 1\n"},
		"another name":           {"instances/alpha/instance.yaml": "name: beta\nproduct: dayz\nmap: m\nmission_source: {preset: vanilla}\nports: {game: 2402}\nnetwork: host\n"},
		"a stop method":          {"instances/alpha/instance.yaml": "name: alpha\nproduct: dayz\nmap: m\nmission_source: {preset: vanilla}\nports: {game: 2302}\nnetwork: host\nstop: {method: magic}\n"},
		"a broken site.yaml":     {"site.yaml": "defaults:\n  updates:\n    policy: [\n"},
		"an unknown site key":    {"site.yaml": "defaults:\n  updates:\n    wrong: 1\n"},
	}
	for name, files := range broken {
		t.Run(name, func(t *testing.T) {
			var want error
			for path, content := range files {
				// LoadTree reads the same bytes from the file of the same name.
				full := filepath.Join(dir, filepath.FromSlash(path))
				old, err := os.ReadFile(full) //nolint:gosec // a test reads its own temporary file
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
				_, want = LoadTree(dir)
				require.NoError(t, os.WriteFile(full, old, 0o600))
				require.Error(t, want, "LoadTree refuses it")
			}

			given := map[string][]byte{}
			for path, content := range files {
				given[path] = []byte(content)
			}
			got, err := tree.With(given)
			require.Error(t, err, "With refuses it")
			assert.Nil(t, got)
			assert.Equal(t, want.Error(), err.Error(), "the same text as LoadTree")

			var scope *ScopeError
			require.ErrorAs(t, err, &scope)
			if instance := files["instances/alpha/instance.yaml"]; instance != "" {
				assert.Equal(t, "alpha", scope.Instance)
			} else {
				assert.Empty(t, scope.Instance, "the site of all servers")
			}
		})
	}
}

func TestWithRefusesAnotherPath(t *testing.T) {
	tree, _ := writeTree(t, map[string]string{"instances/alpha/instance.yaml": alphaFile})
	for _, path := range []string{"overlays/x/init.c", "instances/alpha/serverDZ.cfg", "instances//instance.yaml"} {
		_, err := tree.With(map[string][]byte{path: []byte("x")})
		if path == "instances//instance.yaml" {
			// An empty name is no server; the message says which path it is.
			require.Error(t, err, "%s", path)
			continue
		}
		require.Error(t, err, "%s", path)
		assert.Contains(t, err.Error(), path)
	}
	var scope *ScopeError
	_, err := tree.With(map[string][]byte{"overlays/x/init.c": []byte("x")})
	require.ErrorAs(t, err, &scope)
	assert.Empty(t, scope.Instance)
}

func TestWithNoFilesIsTheSameTree(t *testing.T) {
	tree, _ := writeTree(t, map[string]string{
		"site.yaml":                     "defaults:\n  updates:\n    policy: notify\n",
		"instances/alpha/instance.yaml": alphaFile,
	})
	next, err := tree.With(nil)
	require.NoError(t, err)
	assert.Equal(t, tree.Site, next.Site)
	assert.Equal(t, tree.Instances, next.Instances)
}
