// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// steamStub is what Steam says in a test: the items, and how often it was asked.
type steamStub struct {
	mu    sync.Mutex
	items map[uint64]product.FileDetails
	asked [][]uint64
	// block makes it wait for its context, as a remote that does not answer.
	block bool
}

func (s *steamStub) details(ctx context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
	s.mu.Lock()
	s.asked = append(s.asked, slices.Clone(ids))
	items, block := s.items, s.block
	s.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	out := map[uint64]product.FileDetails{}
	for _, id := range ids {
		if fd, ok := items[id]; ok {
			out[id] = fd
		}
	}
	return out, nil
}

// calls is how often Steam was asked, with the ids of each call.
func (s *steamStub) calls() [][]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

// named makes the stub answer with a title for each of these ids.
func (s *steamStub) named(titles map[uint64]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, title := range titles {
		s.items[id] = product.FileDetails{PublishedFileID: id, Result: 1, Title: title, FileSize: 1024, TimeUpdated: 1e9}
	}
}

// harness is a site with a remote, a checkout of the servers, a mirror and a viewer.
type harness struct {
	t        *testing.T
	dir      string
	remote   *gitRepo
	checkout string
	mirror   *Mirror
	servers  *site.Repo
	cfg      *config.Config
	steam    *steamStub
	views    *Viewer
}

// defaultSite is the site of most tests: two servers, defaults, and a local mod that the
// repository has and alpha does not list.
var defaultSite = map[string]string{
	"site.yaml": `image: img
local_mods:
  dzo-admin: {path: /srv/dzo-admin}
defaults:
  updates:
    quiet_hours: ["06:00-10:00"]
    min_restart_interval: 1h
`,
	"integrations/maps/vanilla.yaml": "git: https://example.invalid/ce\nref: main\npath: maps\n",
	"localmods/other/init.c":         "// other\n",
	"instances/alpha/instance.yaml": `name: alpha
product: dayz
map: chernarusplus
mission_source: {preset: vanilla}
ports: {game: 2302, rcon: 2303, query: 27016}
network: host
mods:
  - {id: 1}  # One
  - {id: 2}  # Two
  - {local: dzo-admin, server: true}
updates:
  #quiet_hours: ["20:00-23:00"]
  policy: notify
`,
	"instances/beta/instance.yaml": `name: beta
product: dayz
map: livonia
mission_source: {preset: vanilla}
ports: {game: 2402, rcon: 2403, query: 27017}
network: host
mods:
  - {id: 1}  # One
  #  - {id: 2}  # Two
`,
}

// newHarness makes a site from these files, clones the checkout of the servers at it, and
// makes the viewer of the tests.
func newHarness(t *testing.T, files map[string]string) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), remote: newGitRepo(t), steam: &steamStub{items: map[uint64]product.FileDetails{}}}
	for name, content := range files {
		h.remote.write(t, name, content)
	}
	h.remote.commit(t, "the site")
	h.checkout = filepath.Join(h.dir, "site")
	h.servers = &site.Repo{Dir: h.checkout, RemoteURL: h.remote.bare, Branch: "main", Batch: true}
	require.NoError(t, h.servers.Ensure(t.Context(), false), "clone the checkout of the servers")
	h.cfg = &config.Config{
		Site:  config.Site{Remote: h.remote.bare, Branch: "main", AutoPush: true},
		Paths: config.Paths{Cache: filepath.Join(h.dir, "cache"), Site: h.checkout, Instances: filepath.Join(h.dir, "instances"), DB: filepath.Join(h.dir, "db")},
		Products: map[string]config.Product{
			"dayz": {AppID: 223350, WorkshopAppID: 221100},
		},
	}
	h.mirror = &Mirror{
		Repo: &site.Repo{Dir: filepath.Join(h.cfg.Paths.Cache, "web", "view.git"), RemoteURL: h.remote.bare, Branch: "main", Batch: true},
		Dir:  filepath.Join(h.cfg.Paths.Cache, "web"),
	}
	t.Cleanup(h.mirror.Close)
	// Every site of these tests lists dzo-admin, and the host has it.
	h.installedLocal(resolve.AdminName)
	h.views = &Viewer{
		Mirror:  h.mirror,
		Servers: h.servers,
		Units:   func() (units.Options, error) { return units.Options{Cfg: h.cfg}, nil },
		Details: h.steam.details,
	}
	return h
}

// publish commits these files to the branch and returns the commit.
func (h *harness) publish(files map[string]string) string {
	h.t.Helper()
	for name, content := range files {
		h.remote.write(h.t, name, content)
	}
	return h.remote.commit(h.t, "a change of the tests")
}

// view is the settings page of a server.
func (h *harness) view(name string) api.ConfigView {
	h.t.Helper()
	v, err := h.views.Instance(h.t.Context(), name)
	require.NoError(h.t, err, "Instance %s", name)
	return v
}

// defaults is the settings page of the site defaults.
func (h *harness) defaults() api.ConfigView {
	h.t.Helper()
	v, err := h.views.Defaults(h.t.Context())
	require.NoError(h.t, err, "Defaults")
	return v
}

// setting is one setting of a page.
func setting(t *testing.T, v api.ConfigView, path string) api.ConfigSetting {
	t.Helper()
	for _, s := range v.Settings {
		if s.Field.Path == path {
			return s
		}
	}
	require.FailNow(t, "the page has no setting "+path)
	return api.ConfigSetting{}
}

// entry is the entry of a page with this key and N.
func entry(t *testing.T, v api.ConfigView, key string, n int) api.ConfigEntry {
	t.Helper()
	for _, e := range v.Mods {
		if e.Mod == key && e.N == n {
			return e
		}
	}
	require.FailNow(t, "the page has no entry "+key)
	return api.ConfigEntry{}
}

func TestBlocked(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, h *harness)
		blocked string
		// shows is the mod list that the page shows: the newest commit or the checkout.
		shows  []string
		whyHas []string
	}{
		{
			name: "site.remote is not set",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				h.cfg.Site.Remote = ""
			},
			blocked: api.BlockedRemote,
			shows:   []string{"1", "2", "dzo-admin"},
			whyHas:  []string{"site.remote"},
		},
		{
			name: "site.auto_push is false",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				h.cfg.Site.AutoPush = false
			},
			blocked: api.BlockedAutoPush,
			shows:   []string{"1", "2", "dzo-admin"},
			whyHas:  []string{"site.auto_push"},
		},
		{
			name: "no checkout of the servers",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				require.NoError(t, os.RemoveAll(h.checkout))
			},
			blocked: api.BlockedRemote,
			shows:   nil,
			whyHas:  []string{"dzo site pull"},
		},
		{
			name: "a remote that does not answer",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				h.mirror.Repo.RemoteURL = filepath.Join(h.dir, "nowhere")
			},
			blocked: api.BlockedUnreachable,
			shows:   []string{"1", "2", "dzo-admin"},
			whyHas:  []string{"dzo site pull"},
		},
		{
			name: "a changed file in the checkout",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(h.checkout, "instances/alpha/instance.yaml"), []byte("changed\n"), 0o600))
			},
			blocked: api.BlockedDirty,
			shows:   []string{"1", "3", "dzo-admin"},
			whyHas:  []string{"instances/alpha/instance.yaml", "dzo site commit"},
		},
		{
			name: "a commit of the checkout on top of the branch",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				// The checkout fetches the commit of the branch and commits on top of it.
				tip, err := h.servers.Fetch(t.Context())
				require.NoError(t, err, "Fetch")
				require.NoError(t, h.servers.FastForward(t.Context(), tip), "FastForward")
				git(t, h.checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "of the checkout")
			},
			blocked: api.BlockedAhead,
			shows:   []string{"1", "3", "dzo-admin"},
			whyHas:  []string{"of the checkout", "dzo site commit --push"},
		},
		{
			name: "a commit of the checkout and a commit of the branch, not fetched",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				// A commit of its own and a commit of the branch that it never fetched: git
				// alone tells whether the first is above the second, so this is what the job
				// calls parted.
				git(t, h.checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "of the checkout")
			},
			blocked: api.BlockedSplit,
			shows:   []string{"1", "3", "dzo-admin"},
			whyHas:  []string{"git by hand"},
		},
		{
			name: "a checkout and a branch that have parted",
			prepare: func(t *testing.T, h *harness) {
				t.Helper()
				// The checkout follows the branch, and then the branch is rewritten: the
				// commit of the checkout is in no history of it any more.
				_, err := h.servers.Fetch(t.Context())
				require.NoError(t, err, "Fetch")
				tip := strings.TrimSpace(git(t, h.remote.work, "rev-parse", "HEAD"))
				require.NoError(t, h.servers.FastForward(t.Context(), tip), "FastForward")
				git(t, h.remote.work, "commit", "-q", "--amend", "-m", "rewritten")
				git(t, h.remote.work, "push", "-q", "--force", "origin", "main")
			},
			blocked: api.BlockedSplit,
			shows:   []string{"1", "3", "dzo-admin"},
			whyHas:  []string{"git by hand"},
		},
		{
			name:    "nothing in the way",
			prepare: func(t *testing.T, h *harness) { t.Helper() },
			blocked: "",
			shows:   []string{"1", "3", "dzo-admin"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, defaultSite)
			// The branch gets a commit that the checkout of the servers does not have:
			// mod 2 goes, mod 3 comes.
			h.publish(map[string]string{"instances/alpha/instance.yaml": strings.Replace(
				defaultSite["instances/alpha/instance.yaml"], "  - {id: 2}  # Two", "  - {id: 3}  # Three", 1)})
			tc.prepare(t, h)

			v := h.view("alpha")
			assert.Equal(t, tc.blocked, v.Blocked)
			assert.Equal(t, tc.blocked == "", v.Editable)
			if tc.blocked != "" {
				require.NotEmpty(t, v.Why, "a blocked page says why")
				joined := strings.Join(v.Why, "\n")
				for _, part := range tc.whyHas {
					assert.Contains(t, joined, part)
				}
			} else {
				assert.Empty(t, v.Why)
			}
			var keys []string
			for _, e := range v.Mods {
				if e.On {
					keys = append(keys, e.Mod)
				}
			}
			slices.Sort(keys)
			assert.Equal(t, tc.shows, keys, "the mods of the file that the page shows")
			if tc.blocked == "" || tc.blocked == api.BlockedDirty {
				// The commit of the branch that the servers do not have comes with the save.
				assert.Len(t, v.Behind, 1, "a page that shows the newest commit lists what comes with it")
			}
		})
	}
}

func TestInstanceView(t *testing.T) {
	h := newHarness(t, defaultSite)
	// The branch gets a commit that the checkout does not have: beta switches mod 2 off.
	h.publish(map[string]string{"instances/beta/instance.yaml": defaultSite["instances/beta/instance.yaml"]})
	h.steam.named(map[uint64]string{1: "More DayZ", 2: "Flip Transport"})

	// What the servers run: alpha without mod 2, beta with it.
	h.recordRunning("alpha", []string{"@1", "@dzo-admin"})
	h.recordRunning("beta", []string{"@1", "@2"})

	v := h.view("alpha")
	assert.True(t, v.Editable)
	assert.Equal(t, strings.TrimSpace(git(t, h.remote.work, "rev-parse", "HEAD")), v.Commit, "the newest commit")
	assert.Len(t, v.Behind, 1, "the commit that is in git and not on the servers")
	assert.Equal(t, "a change of the tests", v.Behind[0].Subject)

	// Names: the note of the line first.
	assert.Equal(t, "One", entry(t, v, "1", 0).Name)
	assert.Equal(t, "Two", entry(t, v, "2", 0).Name)
	assert.Equal(t, "dzo-admin", entry(t, v, "dzo-admin", 0).Name, "a local mod has no title from Steam")
	assert.Equal(t, []string{"other"}, v.Locals, "a local mod of the repository that alpha does not list")

	// What the server runs against what its list says.
	assert.Empty(t, entry(t, v, "1", 0).Running, "it runs mod 1")
	assert.Equal(t, api.RunningStarts, entry(t, v, "2", 0).Running, "mod 2 is in both lists and not loaded yet")

	beta := h.view("beta")
	assert.Equal(t, api.RunningStops, entry(t, beta, "2", 0).Running, "still loaded until the next start")
	assert.False(t, entry(t, beta, "2", 0).On)
	assert.Empty(t, entry(t, beta, "1", 0).Running)

	// Own, off and default of a setting.
	quiet := setting(t, v, "updates.quiet_hours")
	assert.Nil(t, quiet.Own, "alpha has no quiet hours of its own")
	assert.JSONEq(t, `["20:00-23:00"]`, string(quiet.Off), "the switched-off line")
	assert.JSONEq(t, `["06:00-10:00"]`, string(quiet.Default))
	assert.Equal(t, "site", quiet.DefaultFrom)
	policy := setting(t, v, "updates.policy")
	assert.JSONEq(t, `"notify"`, string(policy.Own))
	assert.JSONEq(t, `"auto"`, string(policy.Default))
	assert.Equal(t, "dzo", policy.DefaultFrom)
	interval := setting(t, v, "updates.check_interval")
	assert.Equal(t, "dzo", interval.DefaultFrom)
	assert.JSONEq(t, `"1h"`, string(interval.Default))
	assert.JSONEq(t, `null`, string(setting(t, v, "updates.window").Default), "a setting without a default")

	// Ways are shown, not edited.
	assert.NotEmpty(t, v.Ways)
	assert.True(t, slices.Contains(v.Ways, "rcon"))

	// A server that the site does not have.
	_, err := h.views.Instance(t.Context(), "gamma")
	var missing *configedit.MissingError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, "gamma", missing.Name)
	_, err = h.views.Instance(t.Context(), "../../etc")
	require.ErrorAs(t, err, &missing, "no path is built from a name that is not a server")
}

// save is a save of the web interface for one edit of alpha, with steps that touch nothing.
// check is the step that looks at the site.
func (h *harness) save(base string, check func() error) savejob.Runner {
	h.t.Helper()
	store := savejob.Store{Dir: h.cfg.Paths.DB}
	require.NoError(h.t, store.PutRequest(savejob.Request{
		ID: "the-save", Actor: "mara", Author: "Mara", Base: base, Message: "alpha: write a line",
		Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.policy", Value: json.RawMessage(`"manual"`)}},
	}), "PutRequest")
	nothing := func(context.Context) error { return nil }
	return savejob.Runner{
		Store:   store,
		Clone:   &site.Repo{Dir: filepath.Join(h.cfg.Paths.Cache, "web", "save"), RemoteURL: h.remote.bare, Branch: "main", Batch: true},
		Servers: h.servers,
		Lock:    func(context.Context) (func(), error) { return func() {}, nil },
		Now:     time.Now,
		Steps: savejob.Steps{
			Download: func(context.Context, string, []string, func(savejob.Download)) ([]string, error) {
				return nil, nil
			},
			Check: func(context.Context, string, []string) error { return check() },
			Load:  func(context.Context, string) error { return nil },
			Apply: nothing,
			Scrub: func(s string) string { return s },
		},
	}
}

// installedMods makes this host have a version of these workshop mods.
func (h *harness) installedMods(ids ...uint64) {
	h.t.Helper()
	for _, id := range ids {
		store := product.ModStore(h.cfg.Paths.Cache, h.cfg.Products["dayz"].WorkshopAppID, id)
		require.NoError(h.t, store.EnsureRoot())
		require.NoError(h.t, os.MkdirAll(filepath.Join(store.Root, "gen"), 0o750))
		require.NoError(h.t, store.SetCurrent("gen"))
	}
}

// installedLocal is installedMods for a local mod of the site.
func (h *harness) installedLocal(name string) {
	h.t.Helper()
	store := product.LocalModStore(h.cfg.Paths.Cache, name)
	require.NoError(h.t, store.EnsureRoot())
	require.NoError(h.t, os.MkdirAll(filepath.Join(store.Root, "gen"), 0o750))
	require.NoError(h.t, store.SetCurrent("gen"))
}

// recordRunning notes what the server runs: the mods of these keys.
func (h *harness) recordRunning(name string, keys []string) {
	h.t.Helper()
	tree, err := site.LoadTree(h.checkout)
	require.NoError(h.t, err, "LoadTree")
	inst, err := resolve.Resolve(h.cfg, tree, name)
	require.NoError(h.t, err, "Resolve %s", name)
	require.NoError(h.t, os.MkdirAll(inst.Paths.Runtime, 0o750))
	gens := resolve.Gens{Build: "b", Mods: map[string]string{}}
	for _, key := range keys {
		gens.Mods[key] = "gen" + key
	}
	require.NoError(h.t, units.RecordRunning(inst, gens), "RecordRunning")
}

// TestDzoDefaults compares the values that a page shows for a setting that nobody sets with
// what the code that reads the setting does then.
func TestDzoDefaults(t *testing.T) {
	// Every setting of a page is either in the table or counts with nothing.
	without := []string{
		"restarts.schedule", "restarts.announce.text",
		"updates.quiet_hours", "updates.window", "updates.min_restart_interval",
		"updates.batch_delay", "updates.max_delay", "updates.restart_minute",
		"updates.restart_announce.text",
	}
	fields := configedit.Fields()
	require.Len(t, fields, len(dzoDefaults)+len(without), "every setting is in one of the two")
	for _, f := range fields {
		def, ok := dzoDefault(f.Path)
		if slices.Contains(without, f.Path) {
			assert.False(t, ok, "%s counts with nothing", f.Path)
			continue
		}
		require.True(t, ok, "%s has a default", f.Path)
		// A value that the editor takes, so it is of the kind of its setting.
		require.NoError(t, configedit.Validate([]configedit.Edit{
			{Action: configedit.Set, Setting: f.Path, Value: def},
		}), f.Path)
	}

	// The policy is auto, the word that site and the update check use.
	def, ok := dzoDefault("updates.policy")
	require.True(t, ok)
	assert.JSONEq(t, strconv.Quote(string(site.PolicyAuto)), string(def))
	// The update check asks Steam every hour without a value (internal/updates), and the
	// timer runs every hour then.
	def, ok = dzoDefault("updates.check_interval")
	require.True(t, ok)
	var interval string
	require.NoError(t, json.Unmarshal(def, &interval))
	one, err := time.ParseDuration(interval)
	require.NoError(t, err)
	assert.Equal(t, units.Calendar(time.Hour), units.Calendar(one), "the timer of the update check")
	// A countdown that no file sets is no countdown: no minutes, no lock, no kick.
	require.NoError(t, jobs.Configured(0, 0, 0, "").Validate())
	var unsaid resolve.Instance
	for _, path := range []string{"restarts.announce.minutes", "restarts.announce.lock", "restarts.announce.kick",
		"updates.restart_announce.minutes", "updates.restart_announce.lock", "updates.restart_announce.kick"} {
		def, ok := dzoDefault(path)
		require.True(t, ok, path)
		assert.JSONEq(t, "0", string(def), path)
	}
	assert.Zero(t, unsaid.Updates.RestartAnnounce.Minutes, "an instance that sets no countdown")
	// A restart that uses the next maintenance restart is off unless a file says so.
	def, ok = dzoDefault("updates.apply_with_scheduled_restart")
	require.True(t, ok)
	assert.JSONEq(t, "false", string(def))
	assert.False(t, unsaid.Updates.ApplyWithScheduledRestart)
}

func TestTitlesFromSteam(t *testing.T) {
	t.Run("asked once for all, and kept", func(t *testing.T) {
		h := newHarness(t, defaultSite)
		h.steam.named(map[uint64]string{1: "More DayZ", 2: "Flip Transport"})
		file := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "  - {id: 1}  # One", "  - {id: 1}", 1)
		file = strings.Replace(file, "  - {id: 2}  # Two", "  - {id: 2}", 1)
		h.publish(map[string]string{"instances/alpha/instance.yaml": file})

		v := h.view("alpha")
		assert.Equal(t, "More DayZ", entry(t, v, "1", 0).Name, "the title from Steam")
		assert.Equal(t, "Flip Transport", entry(t, v, "2", 0).Name)
		calls := h.steam.calls()
		require.Len(t, calls, 1, "one call of Steam for both")
		assert.ElementsMatch(t, []uint64{1, 2}, calls[0])

		h.view("alpha")
		assert.Len(t, h.steam.calls(), 1, "kept: the next page asks nothing")
	})
	t.Run("never asks when every entry has a note", func(t *testing.T) {
		h := newHarness(t, defaultSite)
		h.view("alpha")
		assert.Empty(t, h.steam.calls(), "every entry of alpha has a note")
	})
	t.Run("no answer within three seconds", func(t *testing.T) {
		h := newHarness(t, defaultSite)
		h.steam.block = true
		file := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "  - {id: 1}  # One", "  - {id: 1}", 1)
		h.publish(map[string]string{"instances/alpha/instance.yaml": file})

		start := time.Now()
		v := h.view("alpha")
		assert.Equal(t, "1", entry(t, v, "1", 0).Name, "the key")
		assert.Less(t, time.Since(start), 10*time.Second, "a page does not wait for Steam")

		before := len(h.steam.calls())
		h.view("alpha")
		assert.Len(t, h.steam.calls(), before, "a failure is remembered")
	})
	t.Run("a title that is no one line", func(t *testing.T) {
		h := newHarness(t, defaultSite)
		h.steam.named(map[uint64]string{1: "bad\x1bname\nsecond line " + strings.Repeat("x", 200)})
		file := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "  - {id: 1}  # One", "  - {id: 1}", 1)
		h.publish(map[string]string{"instances/alpha/instance.yaml": file})

		name := entry(t, h.view("alpha"), "1", 0).Name
		assert.NotContains(t, name, "\n")
		assert.Len(t, []rune(name), 80)
	})
}

func TestWorkshopItem(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.steam.named(map[uint64]string{1: "More DayZ"})

	item, err := h.views.Workshop(t.Context(), 1)
	require.NoError(t, err)
	assert.True(t, item.Listed)
	assert.Equal(t, "More DayZ", item.Title)
	assert.Equal(t, int64(1024), item.Size)
	assert.Equal(t, time.Unix(1e9, 0).UTC(), item.Updated)

	item, err = h.views.Workshop(t.Context(), 99)
	require.NoError(t, err, "an item that Steam does not list")
	assert.False(t, item.Listed)
	assert.Empty(t, item.Title)

	h.steam.block = true
	_, err = h.views.Workshop(t.Context(), 7)
	require.Error(t, err, "a failure of Steam is an error here")
}

func TestDefaultsView(t *testing.T) {
	h := newHarness(t, defaultSite)
	v, err := h.views.Defaults(t.Context())
	require.NoError(t, err)
	assert.True(t, v.Editable)
	assert.Equal(t, []string{"alpha", "beta"}, v.Servers)
	assert.Empty(t, v.Mods, "the defaults have no mod list")

	quiet := setting(t, v, "updates.quiet_hours")
	assert.JSONEq(t, `["06:00-10:00"]`, string(quiet.Own), "the value of site.yaml")
	assert.Empty(t, quiet.DefaultFrom, "dzo uses no quiet hours without them")
	assert.JSONEq(t, `null`, string(quiet.Default))
	policy := setting(t, v, "updates.policy")
	assert.Equal(t, "dzo", policy.DefaultFrom, "the value that dzo uses without it")
	assert.JSONEq(t, `"auto"`, string(policy.Default))
	assert.JSONEq(t, `["06:00-10:00"]`, string(setting(t, h.view("alpha"), "updates.quiet_hours").Default))
}

// secrets is a site whose files hold a password, and what a page may not show.
func TestNoSecretsInAView(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"],
		"network: host", "network: host\ncontainer: {env: {RCON_PASSWORD: \"s3cr3t-value\"}}", 1)
	h := newHarness(t, files)
	h.views.Scrub = func(s string) string { return strings.ReplaceAll(s, "s3cr3t-value", "***") }

	v := h.view("alpha")
	b, err := json.Marshal(v)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "s3cr3t-value")
}

// TestTheMirrorAndTheJobAtOnce reads the pages while a save runs in its clone, and requires
// the clone of the save and the checkout of the servers to be what they are.
func TestTheMirrorAndTheJobAtOnce(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.steam.named(map[uint64]string{1: "More DayZ"})
	h.publish(map[string]string{
		"instances/beta/instance.yaml": defaultSite["instances/beta/instance.yaml"],
		"instances/alpha/instance.yaml": strings.Replace(defaultSite["instances/alpha/instance.yaml"],
			"  - {id: 2}  # Two", "#  - {id: 2}  # Two", 1),
	})
	base := h.view("alpha").Commit
	served := strings.TrimSpace(git(t, h.checkout, "rev-parse", "HEAD"))
	require.NotEqual(t, served, base, "the checkout of the servers is behind the branch")
	inCheck := make(chan struct{})
	goOn := make(chan struct{})
	var once sync.Once
	save := h.save(base, func() error {
		once.Do(func() { close(inCheck) })
		<-goOn
		return nil
	})

	done := make(chan error, 1)
	go func() { done <- save.Run(t.Context(), "the-save") }()
	<-inCheck

	// The pages are read while the save waits in its check.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			view, err := h.views.Instance(t.Context(), "alpha")
			if err == nil {
				assert.Equal(t, base, view.Commit)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, served, strings.TrimSpace(git(t, h.checkout, "rev-parse", "HEAD")),
		"the checkout of the servers is where it was")
	assert.Empty(t, strings.TrimSpace(git(t, h.checkout, "status", "--porcelain")), "and no page wrote in it")
	assert.Equal(t, base, strings.TrimSpace(git(t, save.Clone.Dir, "rev-parse", "HEAD")),
		"the clone of the save holds the branch")
	assert.Equal(t, "M instances/alpha/instance.yaml", strings.TrimSpace(git(t, save.Clone.Dir, "status", "--porcelain")),
		"the clone of the save holds the edit of the save, and nothing that a page wrote")
	assert.DirExists(t, h.mirror.treeDirOf(base), "the page reads a tree of its own")

	close(goOn)
	require.NoError(t, <-done, "the save")

	// The save made its commit and brought the checkout of the servers to it.
	after := strings.TrimSpace(git(t, h.checkout, "rev-parse", "HEAD"))
	assert.NotEqual(t, served, after, "the save changed the checkout")
	assert.Empty(t, strings.TrimSpace(git(t, h.checkout, "status", "--porcelain")))
	assert.Equal(t, after, strings.TrimSpace(git(t, save.Clone.Dir, "rev-parse", "HEAD")))
	h.mirror.Forget()
	view := h.view("alpha")
	assert.Equal(t, after, view.Commit, "and the page shows the commit of the save")
	assert.JSONEq(t, `"manual"`, string(setting(t, view, "updates.policy").Own), "the file of the save")
}

// keys is the keys of the entries of a page that are on, sorted.
func keys(t *testing.T, v api.ConfigView) []string {
	t.Helper()
	var out []string
	for _, e := range v.Mods {
		if e.On {
			out = append(out, e.Mod)
		}
	}
	slices.Sort(out)
	return out
}

// TestASiteWithoutGit requires the page of a directory that is no clone of the branch: many
// hosts have one, and the servers run what is there.
func TestASiteWithoutGit(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.cfg.Site.Remote = ""
	require.NoError(t, os.RemoveAll(filepath.Join(h.checkout, ".git")))

	v := h.view("alpha")
	assert.Equal(t, api.BlockedRemote, v.Blocked)
	assert.False(t, v.Editable)
	assert.Empty(t, v.Commit, "there is no commit to show")
	assert.Equal(t, []string{"1", "2", "dzo-admin"}, keys(t, v), "the list of the directory")
	assert.JSONEq(t, `"notify"`, string(setting(t, v, "updates.policy").Own))
	assert.Equal(t, []string{"other"}, v.Locals)
}

// TestAChangeThatIsNotCommitted requires the page to show the value that the checkout holds,
// not the one of the commit: it is what the servers read.
func TestAChangeThatIsNotCommitted(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.cfg.Site.AutoPush = false
	path := filepath.Join(h.checkout, "instances/alpha/instance.yaml")
	changed := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "policy: notify", "policy: manual", 1)
	require.NoError(t, os.WriteFile(path, []byte(changed), 0o600))

	v := h.view("alpha")
	assert.Equal(t, api.BlockedAutoPush, v.Blocked)
	assert.JSONEq(t, `"manual"`, string(setting(t, v, "updates.policy").Own), "the file on the disk")
	assert.Equal(t, []string{"1", "2", "dzo-admin"}, keys(t, v))
}

// TestAChangeThatIsNotCommittedWithARemoteThatDoesNotAnswer requires the same for a remote
// that is not there: the checkout is all that a page has then.
func TestAChangeThatIsNotCommittedWithARemoteThatDoesNotAnswer(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.mirror.Repo.RemoteURL = filepath.Join(h.dir, "nowhere")
	path := filepath.Join(h.checkout, "instances/alpha/instance.yaml")
	changed := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "policy: notify", "policy: manual", 1)
	require.NoError(t, os.WriteFile(path, []byte(changed), 0o600))

	v := h.view("alpha")
	assert.Equal(t, api.BlockedUnreachable, v.Blocked)
	assert.JSONEq(t, `"manual"`, string(setting(t, v, "updates.policy").Own))
}

// TestAServerFileThatIsASymbolicLink requires the page of a server whose file is a link to
// show the list of the tree, read-only, and to say what stands in the way of an edit.
func TestAServerFileThatIsASymbolicLink(t *testing.T) {
	h := newHarness(t, defaultSite)
	// The file of alpha in the branch is a link to another file of the same server.
	h.remote.write(t, "instances/alpha/real.yaml", defaultSite["instances/alpha/instance.yaml"])
	require.NoError(t, os.Remove(filepath.Join(h.remote.work, "instances/alpha/instance.yaml")))
	require.NoError(t, os.Symlink("real.yaml", filepath.Join(h.remote.work, "instances/alpha/instance.yaml")))
	h.publish(nil)

	v := h.view("alpha")
	assert.True(t, v.Editable, "the site may be edited, only not this file")
	assert.Equal(t, []string{"1", "2", "dzo-admin"}, keys(t, v), "the list of the tree")
	assert.Equal(t, "instances/alpha/instance.yaml is a symbolic link, so this change has to be made in git", v.ModsWhy)
	assert.NotEmpty(t, v.Why, "and the page says why")
	for _, s := range v.Settings {
		assert.Nil(t, s.Own, s.Field.Path)
	}
	assert.JSONEq(t, `"auto"`, string(setting(t, v, "updates.policy").Default), "what dzo uses")
}

// TestASiteFileThatIsASymbolicLink requires the page of the defaults to show what dzo uses
// instead of failing.
func TestASiteFileThatIsASymbolicLink(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.remote.write(t, "defaults.yaml", defaultSite["site.yaml"])
	require.NoError(t, os.Remove(filepath.Join(h.remote.work, "site.yaml")))
	require.NoError(t, os.Symlink("defaults.yaml", filepath.Join(h.remote.work, "site.yaml")))
	h.publish(nil)

	v, err := h.views.Defaults(t.Context())
	require.NoError(t, err, "Defaults")
	assert.Equal(t, []string{"alpha", "beta"}, v.Servers)
	assert.Contains(t, strings.Join(v.Why, "\n"), "site.yaml is a symbolic link")
	for _, s := range v.Settings {
		assert.Nil(t, s.Own, s.Field.Path)
	}
	assert.JSONEq(t, `"auto"`, string(setting(t, v, "updates.policy").Default))

	// A server still has its own page: only the defaults are what no page reads.
	own := h.view("alpha")
	assert.Equal(t, []string{"1", "2", "dzo-admin"}, keys(t, own))
	assert.JSONEq(t, `"notify"`, string(setting(t, own, "updates.policy").Own))
}

// TestSteamFailureOfACallerThatWentAway requires a caller whose context ended not to be
// remembered as Steam not answering.
func TestSteamFailureOfACallerThatWentAway(t *testing.T) {
	calls := 0
	d := &details{
		have: map[uint64]product.FileDetails{}, at: map[uint64]time.Time{}, now: time.Now,
		ask: func(ctx context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
			calls++
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			out := map[uint64]product.FileDetails{}
			for _, id := range ids {
				out[id] = product.FileDetails{PublishedFileID: id, Result: 1, Title: "More DayZ"}
			}
			return out, nil
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := d.all(ctx, []uint64{1})
	require.Error(t, err, "a caller that went away")

	got, err := d.all(t.Context(), []uint64{1})
	require.NoError(t, err, "the caller after it asks again")
	assert.Equal(t, "More DayZ", got[1].Title)
	assert.Equal(t, 2, calls)
}

// The page names the time zone of the host, because every time of a setting counts in it.
func TestTheZoneOfTheHost(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.views.Zone = func() string { return "Europe/Berlin (CET)" }
	assert.Equal(t, "Europe/Berlin (CET)", h.view("alpha").Zone)
	assert.Equal(t, "Europe/Berlin (CET)", h.defaults().Zone, "the page of the site defaults names it too")

	// A zone with a name that a person knows says both: its name and its abbreviation.
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err, "the test needs the zoneinfo of Europe/Berlin")
	assert.Equal(t, "Europe/Berlin (CET)", zoneName(berlin, time.Date(2026, 1, 12, 10, 0, 0, 0, berlin)))
	assert.Equal(t, "Europe/Berlin (CEST)", zoneName(berlin, time.Date(2026, 7, 12, 10, 0, 0, 0, berlin)))
	// A zone without one is its abbreviation.
	assert.Equal(t, "CET", zoneName(time.FixedZone("CET", 3600), time.Date(2026, 1, 12, 10, 0, 0, 0, time.UTC)))
}

// A value that its kind cannot hold is no reason to refuse the whole file: the page shows
// it as the file says it, and the settings beside it are what they are.
func TestAValueThatNoKindCanRead(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"],
		"  policy: notify\n", "  policy: notify\n  check_interval: banana\n  max_delay: 2h\n", 1)
	h := newHarness(t, files)

	v := h.view("alpha")
	assert.Equal(t, `"banana"`, string(setting(t, v, "updates.check_interval").Own))
	assert.Equal(t, `"2h"`, string(setting(t, v, "updates.max_delay").Own), "the settings beside it are read")
	assert.NotContains(t, strings.Join(v.Why, " "), "check_interval", "the page is not refused over it")
	assert.Equal(t, `"notify"`, string(setting(t, v, "updates.policy").Own))
}
