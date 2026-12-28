// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configview

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/savejob"
)

// preview is the review of these edits, as the page asks for it.
func (h *harness) preview(edits ...configedit.Edit) api.Preview {
	h.t.Helper()
	p, err := h.views.Preview(h.t.Context(), api.SaveBody{Base: h.head(), Edits: edits})
	require.NoError(h.t, err, "Preview")
	return p
}

// head is the newest commit of the branch.
func (h *harness) head() string {
	h.t.Helper()
	return strings.TrimSpace(git(h.t, h.remote.work, "rev-parse", "HEAD"))
}

// siteEffect is the effect of the whole site, which says what the save downloads first.
func siteEffect(t *testing.T, p api.Preview) string {
	t.Helper()
	for _, e := range p.Effects {
		if e.Instance == "" {
			return e.Text
		}
	}
	return ""
}

// instanceEffect is the effect of one server.
func instanceEffect(t *testing.T, p api.Preview, name string) string {
	t.Helper()
	for _, e := range p.Effects {
		if e.Instance == name {
			return e.Text
		}
	}
	require.FailNow(t, "the review has no effect for "+name)
	return ""
}

// texts is the texts of a list of scoped texts.
func texts(scoped []api.Scoped) []string {
	out := make([]string, 0, len(scoped))
	for _, s := range scoped {
		out = append(out, s.Text)
	}
	return out
}

func TestPreview(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.installedMods(1, 2)
	// The next restart of alpha is known: the review says when the change counts.
	h.views.Next = func(name string) time.Time {
		if name != "alpha" {
			return time.Time{}
		}
		return time.Now().In(time.Local).Add(2 * time.Hour).Truncate(time.Minute)
	}

	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})

	// The lines of a swap: the entry of mod 2 goes off.
	require.Len(t, p.Files, 1)
	assert.Equal(t, "instances/alpha/instance.yaml", p.Files[0].Path)
	assert.Equal(t, "alpha", p.Files[0].Instance)
	assert.Equal(t, []configedit.DiffLine{
		{Op: "-", Text: "  - {id: 2}  # Two"},
		{Op: "+", Text: "#  - {id: 2}  # Two"},
	}, p.Files[0].Lines)

	// What it does and when.
	assert.True(t, strings.HasPrefix(instanceEffect(t, p, "alpha"), "at the next start, scheduled "),
		instanceEffect(t, p, "alpha"))

	assert.Equal(t, "alpha: switch off Two", p.Message)

	// A setting: the update rules count at the next check, the new restart times at once.
	p = h.preview(
		configedit.Edit{Instance: "alpha", Action: configedit.Set, Setting: "updates.quiet_hours", Value: json.RawMessage(`["18:00-24:00"]`)},
		configedit.Edit{Instance: "alpha", Action: configedit.Set, Setting: "updates.restart_announce.minutes", Value: json.RawMessage("30")},
		configedit.Edit{Instance: "alpha", Action: configedit.Set, Setting: "restarts.schedule", Value: json.RawMessage(`["04:00"]`)},
	)
	assert.Equal(t, []string{
		"at the next update check",
		"at the next countdown, one that runs keeps its times",
		"the new restart times apply at once",
	}, texts(p.Effects))

	// A default is one text of the whole site that names no server.
	p, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Action: configedit.Set, Setting: "restarts.schedule", Value: json.RawMessage(`["04:00", "16:00"]`)},
	}})
	require.NoError(t, err)
	require.Len(t, p.Effects, 1)
	assert.Empty(t, p.Effects[0].Instance)
	assert.Equal(t, "the new restart times apply at once", p.Effects[0].Text)

	// A mod that the host does not have is downloaded first.
	h.steam.named(map[uint64]string{7: "New mod"})
	h.steam.items[7] = product.FileDetails{PublishedFileID: 7, Result: 1, Title: "New mod", FileSize: 400_000_000}
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: "7"})
	require.Len(t, p.Files, 1)
	assert.Equal(t, "downloads 400 MB first (1 mod)", siteEffect(t, p))

	// Sizes that Steam does not say.
	h.steam.named(map[uint64]string{8: "Another mod"})
	h.steam.items[8] = product.FileDetails{PublishedFileID: 8, Result: 1, Title: "Another mod"}
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: "8"})
	assert.Equal(t, "downloads 1 mod first", siteEffect(t, p), "a size that Steam does not say")
}

func TestPreviewWarnings(t *testing.T) {
	h := newHarness(t, defaultSite)
	// alpha runs mods 1 and 2, and beta runs dzo-admin.
	h.recordRunning("alpha", []string{"@1", "@2"})
	h.recordRunning("beta", []string{"@1", "@dzo-admin"})
	h.steam.named(map[uint64]string{1: "More DayZ", 2: "Flip Transport"})

	// The items of a mod that is off after the save are gone, and a snapshot is taken first.
	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	require.Len(t, p.Warnings, 1)
	assert.Equal(t, "alpha", p.Warnings[0].Instance)
	assert.Equal(t, "the items of Two disappear from the world at the next start; "+
		"dzo takes a snapshot before that", p.Warnings[0].Text)

	// Without the snapshot the warning says nothing about it.
	quietBackup := map[string]string{}
	for name, content := range defaultSite {
		quietBackup[name] = content
	}
	quietBackup["instances/alpha/instance.yaml"] = strings.Replace(defaultSite["instances/alpha/instance.yaml"],
		"network: host", "network: host\nbackup: {before: []}", 1)
	h2 := newHarness(t, quietBackup)
	h2.recordRunning("alpha", []string{"@1", "@2"})
	p = h2.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	require.Len(t, p.Warnings, 1)
	assert.Equal(t, "the items of Two disappear from the world at the next start", p.Warnings[0].Text)

	// dzo-admin goes from the last server that has it.
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModRemove, Mod: "dzo-admin", N: 0})
	joined := strings.Join(texts(p.Warnings), "\n")
	assert.Contains(t, joined, "without dzo-admin the map and the player actions of this server stop working")
	assert.Contains(t, joined, "the save will fail: no server would use dzo-admin any more")
	assert.Contains(t, joined, "set serve.enabled: true in config.yaml")

	// An item that Steam does not list can be added, with a warning.
	h.steam.items[4242] = product.FileDetails{PublishedFileID: 4242, Result: 9}
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: "4242"})
	assert.Contains(t, strings.Join(texts(p.Warnings), "\n"),
		"Steam does not list 4242: the save fails if this host cannot download it")

	// A server whose own 0 does not count against a new default says nothing.
	p, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Action: configedit.Set, Setting: "updates.min_restart_interval", Value: json.RawMessage(`"2h"`)},
	}})
	require.NoError(t, err)
	// The site default is 1h, so each server that sets nothing gets it and says nothing.
	assert.Empty(t, p.Warnings)
}

func TestPreviewOfADefault(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	// alpha says 0 for the interval of the restarts, which counts as "not set": the new
	// default of the site overrides it.
	files["instances/alpha/instance.yaml"] = strings.Replace(defaultSite["instances/alpha/instance.yaml"],
		"  policy: notify", "  policy: notify\n  min_restart_interval: 0s", 1)
	h := newHarness(t, files)

	p, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Action: configedit.Set, Setting: "updates.min_restart_interval", Value: json.RawMessage(`"2h"`)},
	}})
	require.NoError(t, err)
	require.Len(t, p.Warnings, 1, "the server whose own 0 does not count")
	assert.Equal(t, "alpha", p.Warnings[0].Instance)
	assert.Equal(t, "its own 0s does not count against the new default 2h", p.Warnings[0].Text)
}

func TestAlsoIn(t *testing.T) {
	h := newHarness(t, defaultSite)
	// Both servers list mod 1; only alpha lists mod 2.
	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "1", N: 0})
	require.Len(t, p.AlsoIn, 1)
	assert.Equal(t, "beta", p.AlsoIn[0].Instance)
	assert.Equal(t, "One", p.AlsoIn[0].Title)
	assert.Equal(t, configedit.Edit{Instance: "beta", Action: configedit.ModOff, Mod: "1", N: 0}, p.AlsoIn[0].Edit)

	// Switching a mod on is not offered for a server that has it on already.
	p = h.preview(configedit.Edit{Instance: "beta", Action: configedit.ModOn, Mod: "2", N: 0})
	assert.Empty(t, p.AlsoIn, "alpha has mod 2 on: there is nothing to switch on there")

	// Not for an add, a remove or a move.
	for _, action := range []configedit.Action{configedit.ModAdd, configedit.ModRemove, configedit.ModMove} {
		edit := configedit.Edit{Instance: "alpha", Action: action, Mod: "1", N: 0}
		if action == configedit.ModAdd {
			edit = configedit.Edit{Instance: "alpha", Action: action, Mod: "9"}
		}
		if action == configedit.ModMove {
			edit.To = 1
		}
		p := h.preview(edit)
		assert.Empty(t, p.AlsoIn, "%s", action)
	}

	// A change that the request makes on the other server already is not offered twice.
	p = h.preview(
		configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "1", N: 0},
		configedit.Edit{Instance: "beta", Action: configedit.ModOff, Mod: "1", N: 0},
	)
	assert.Empty(t, p.AlsoIn)
}

func TestPreviewOfABadEdit(t *testing.T) {
	h := newHarness(t, defaultSite)
	// A value that the editor refuses.
	_, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.Set, Setting: "updates.policy", Value: json.RawMessage(`"nonsense"`)},
	}})
	var field *configedit.FieldError
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "updates.policy", field.Field)

	// A server that cannot win against a site default.
	_, err = h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.Set, Setting: "updates.min_restart_interval", Value: json.RawMessage(`"0s"`)},
	}})
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "updates.min_restart_interval", field.Field)
	assert.Equal(t, "the site default is 1h, and a server cannot set 0s against it", field.Text)

	// An edit of a file that the editor will not touch.
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/beta/instance.yaml"] = strings.Replace(defaultSite["instances/beta/instance.yaml"],
		"mods:\n", "mods: [{id: 1}]\n", 1)
	h2 := newHarness(t, files)
	var unsafe *configedit.UnsafeError
	_, err = h2.views.Preview(t.Context(), api.SaveBody{Base: h2.head(), Edits: []configedit.Edit{
		{Instance: "beta", Action: configedit.ModAdd, Mod: "5"},
	}})
	require.ErrorAs(t, err, &unsafe)
	assert.Equal(t, "instances/beta/instance.yaml", unsafe.Path)

	// A page that was made from a commit that the branch does not have any more.
	old := strings.Repeat("0", 40)
	_, err = h.views.Preview(t.Context(), api.SaveBody{Base: old, Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "1", N: 0},
	}})
	require.ErrorIs(t, err, savejob.ErrRewritten)

	// A change of the same lines by somebody else.
	files = map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	h3 := newHarness(t, files)
	base := h3.head()
	h3.publish(map[string]string{"instances/alpha/instance.yaml": strings.Replace(
		defaultSite["instances/alpha/instance.yaml"], "  - {id: 2}  # Two", "  - {id: 5}  # Five", 1)})
	_, err = h3.views.Preview(t.Context(), api.SaveBody{Base: base, Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0},
	}})
	var conflict *ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Len(t, conflict.Conflicts, 1)
	assert.Equal(t, "Test", conflict.Conflicts[0].By.Author)
	assert.Equal(t, "a change of the tests", conflict.Conflicts[0].By.Subject)
	assert.NotEmpty(t, conflict.Conflicts[0].Theirs)
}

func TestPreviewOfASiteThatDoesNotLoad(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	h := newHarness(t, files)
	// Another server has a file that no YAML reads.
	h.publish(map[string]string{"instances/beta/instance.yaml": "name: beta\nmap: [\n"})

	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	require.Len(t, p.Files, 1, "the change itself is reviewed")
	assert.Empty(t, p.Effects, "nothing can be told about a site that does not load")
	require.Len(t, p.Warnings, 1)
	assert.Contains(t, p.Warnings[0].Text, "the site does not load, and the save fails unless this change repairs it")
	assert.Contains(t, p.Warnings[0].Text, "parse instances/beta/instance.yaml:", "the file of the repository, not the one of the cache")
	assert.NotContains(t, p.Warnings[0].Text, h.views.Mirror.Dir)
	assert.Equal(t, "alpha: switch off Two", p.Message, "the note of the line names the mod")

	// Both pages say why some of it is missing.
	for page, read := range map[string]func(context.Context) (api.ConfigView, error){
		"server":   func(ctx context.Context) (api.ConfigView, error) { return h.views.Instance(ctx, "alpha") },
		"defaults": h.views.Defaults,
	} {
		v, err := read(t.Context())
		require.NoError(t, err, page)
		why := strings.Join(v.Why, "\n")
		assert.Contains(t, why, "the site does not load: site: parse instances/beta/instance.yaml:", page)
		assert.NotContains(t, why, h.views.Mirror.Dir, page)
	}

	// A change that would leave a site that does not resolve.
	files["instances/beta/instance.yaml"] = defaultSite["instances/beta/instance.yaml"]
	h2 := newHarness(t, files)
	h2.steam.named(map[uint64]string{1: "More DayZ"})
	p, err := h2.views.Preview(t.Context(), api.SaveBody{Base: h2.head(), Edits: []configedit.Edit{
		{Instance: "beta", Action: configedit.Set, Setting: "restarts.schedule", Value: json.RawMessage(`["25:00"]`)},
	}})
	var field *configedit.FieldError
	require.ErrorAs(t, err, &field, "a restart time that no file can hold is refused before anything else")
	assert.Equal(t, "restarts.schedule", field.Field)

	p, err = h2.views.Preview(t.Context(), api.SaveBody{Base: h2.head(), Edits: []configedit.Edit{
		{Instance: "beta", Action: configedit.Set, Setting: "updates.policy", Value: json.RawMessage(`"manual"`)},
		{Instance: "alpha", Action: configedit.ModAdd, Mod: "nowhere", Local: true, Server: true},
	}})
	require.NoError(t, err)
	require.Len(t, p.Warnings, 1)
	assert.Equal(t, "alpha", p.Warnings[0].Instance, "the server whose local mod is not there")
	assert.Contains(t, p.Warnings[0].Text, "the save would fail")
	assert.Empty(t, p.Effects)
}

func TestPreviewWithoutEdits(t *testing.T) {
	h := newHarness(t, defaultSite)
	// The branch is ahead of the checkout: fetching and applying it brings these commits.
	h.publish(map[string]string{"site.yaml": "image: other\n"})
	h.steam.named(map[uint64]string{1: "More DayZ"})

	p, err := h.views.Preview(t.Context(), api.SaveBody{})
	require.NoError(t, err, "a save without edits fetches and applies")
	assert.Empty(t, p.Files)
	assert.Empty(t, p.Message, "nothing to commit")
	require.Len(t, p.Along, 1)
	assert.Equal(t, "a change of the tests", p.Along[0].Subject)
}

func TestPreviewWhileTheBranchIsBlocked(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.cfg.Site.AutoPush = false
	_, err := h.views.Preview(t.Context(), api.SaveBody{Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0},
	}})
	var blocked *BlockedError
	require.ErrorAs(t, err, &blocked)
	assert.Equal(t, api.BlockedAutoPush, blocked.Blocked)
	assert.NotEmpty(t, blocked.Why)
}

// TestNoForeignLinesAndNoSecrets requires a review to hold the lines of the change and nothing
// else of the files, and no secret of the site.
func TestNoForeignLinesAndNoSecrets(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"],
		"network: host", "network: host\ncontainer: {env: {RCON_PASSWORD: \"s3cr3t-value\"}}", 1)
	h := newHarness(t, files)
	h.views.Scrub = func(s string) string { return strings.ReplaceAll(s, "s3cr3t-value", "***") }
	h.recordRunning("alpha", []string{"@1", "@2"})

	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	require.Len(t, p.Files, 1)
	for _, line := range p.Files[0].Lines {
		assert.NotContains(t, line.Text, "password", "no other line of the file")
		assert.NotContains(t, line.Text, "container", "no other line of the file")
	}
	b, err := json.Marshal(p)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "s3cr3t-value")
	assert.NotContains(t, string(b), "RCON_PASSWORD")
}

// TestPreviewOfAConflictWithTheFileOnDisk requires a refused review to name the commit of the
// other side with its scrubbed text.
func TestTheConflictsOfASaveAndOfAReviewAreTheSame(t *testing.T) {
	h := newHarness(t, defaultSite)
	base := h.head()
	h.publish(map[string]string{"instances/alpha/instance.yaml": strings.Replace(
		defaultSite["instances/alpha/instance.yaml"], "  - {id: 2}  # Two", "  - {id: 5}  # Five", 1)})
	edits := []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0}}

	_, err := h.views.Preview(t.Context(), api.SaveBody{Base: base, Edits: edits})
	var conflict *ConflictError
	require.ErrorAs(t, err, &conflict)

	// The same edits, as the save explains them.
	save := h.save(base, func() error { return nil })
	request, err := save.Store.TakeRequest("the-save")
	require.NoError(t, err)
	request.Edits = edits
	along, err := h.mirror.Repo.Log(t.Context(), base, h.head(), 0)
	require.NoError(t, err, "Log")
	got, err := savejob.Explain(func(commit, path string) ([]byte, error) {
		return h.mirror.Repo.File(t.Context(), commit, path)
	}, base, h.head(), along, request.Edits, edits)
	require.NoError(t, err)
	assert.Equal(t, got, conflict.Conflicts)
}

// TestASaveThatChangesTheScheduleNamesNoTime requires the review to name no time when the same save changes
// the restart times that count for the server: the time of the timer is then the one of the old schedule.
func TestASaveThatChangesTheScheduleNamesNoTime(t *testing.T) {
	h := newHarness(t, defaultSite)
	at := time.Now().In(time.Local).Add(2 * time.Hour).Truncate(time.Minute)
	h.views.Next = func(string) time.Time { return at }
	off := configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0}
	set := func(instance string) configedit.Edit {
		return configedit.Edit{Instance: instance, Action: configedit.Set, Setting: "restarts.schedule",
			Value: json.RawMessage(`["04:00"]`)}
	}

	// alpha sets no own schedule: the one of the site defaults counts for it.
	p := h.preview(off, set(""))
	assert.Equal(t, "at the next start", instanceEffect(t, p, "alpha"))

	// Its own schedule.
	p = h.preview(off, set("alpha"))
	assert.Equal(t, "at the next start", instanceEffect(t, p, "alpha"))

	// beta sets its own schedule, so the default does not count for it.
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/beta/instance.yaml"] = strings.Replace(defaultSite["instances/beta/instance.yaml"],
		"mods:", "restarts:\n  schedule: [\"06:00\"]\nmods:", 1)
	h = newHarness(t, files)
	h.views.Next = func(string) time.Time { return at }
	p = h.preview(configedit.Edit{Instance: "beta", Action: configedit.ModOff, Mod: "1", N: 0}, set(""))
	assert.Equal(t, "at the next start, scheduled "+when(at), instanceEffect(t, p, "beta"),
		"the default does not change the times of this server")
}

// TestTheRestartOfAServerIsInTheReview requires the hour of the next restart to be the one of
// the host.
func TestTheRestartOfAServerIsInTheReview(t *testing.T) {
	h := newHarness(t, defaultSite)
	at := time.Date(2030, time.March, 28, 18, 0, 0, 0, time.Local)
	h.views.Next = func(string) time.Time { return at }
	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	assert.Equal(t, "at the next start, scheduled "+at.Format("Mon 02 Jan 15:04"), instanceEffect(t, p, "alpha"),
		"another day carries the day")
}

// TestALocalModCountsAsADownload requires a mod that Steam has no size for to be counted
// without one.
func TestALocalModCountsAsADownload(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.installedMods(1, 2)
	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: "other", Local: true, Server: true})
	assert.Equal(t, "downloads 1 mod first", siteEffect(t, p), "a local mod has no size from Steam")
	require.Len(t, p.Files, 1)
}

// modServer is the file of a server with this port and this mod list.
func modServer(name string, port int, mods string) string {
	return fmt.Sprintf("name: %s\nproduct: dayz\nmap: chernarusplus\nmission_source: {preset: vanilla}\n"+
		"ports: {game: %d, rcon: %d, query: %d}\nnetwork: host\nmods:\n%s", name, port, port+1, port+2, mods)
}

// TestAlsoInOfSwitchingOn requires the offer for a server that has the entry off and no entry
// of the mod on, and for no other.
func TestAlsoInOfSwitchingOn(t *testing.T) {
	files := map[string]string{
		"site.yaml":                      "image: img\n",
		"integrations/maps/vanilla.yaml": "git: https://example.invalid/ce\nref: main\npath: maps\n",
		"instances/x/instance.yaml":      modServer("x", 2302, "  #  - {id: 9}  # Nine\n"),
		"instances/off/instance.yaml":    modServer("off", 2402, "  #  - {id: 9}  # Nine\n"),
		"instances/on/instance.yaml":     modServer("on", 2502, "  - {id: 9}  # Nine\n"),
		"instances/both/instance.yaml":   modServer("both", 2602, "  - {id: 9}  # Nine\n  #  - {id: 9}\n"),
		"instances/none/instance.yaml":   modServer("none", 2702, "  - {id: 1}  # One\n"),
	}
	h := newHarness(t, files)

	p := h.preview(configedit.Edit{Instance: "x", Action: configedit.ModOn, Mod: "9", N: 0})
	require.Len(t, p.AlsoIn, 1)
	assert.Equal(t, "off", p.AlsoIn[0].Instance)
	assert.Equal(t, "Nine", p.AlsoIn[0].Title, "the note of the line")
	assert.Equal(t, configedit.Edit{Instance: "off", Action: configedit.ModOn, Mod: "9", N: 0}, p.AlsoIn[0].Edit)
}

// TestAlsoInOffersAServerOnce requires one offer per server, also when the request changes
// the same mod on several servers.
func TestAlsoInOffersAServerOnce(t *testing.T) {
	files := map[string]string{
		"site.yaml":                      "image: img\n",
		"integrations/maps/vanilla.yaml": "git: https://example.invalid/ce\nref: main\npath: maps\n",
		"instances/x/instance.yaml":      modServer("x", 2302, "  #  - {id: 9}  # Nine\n"),
		"instances/y/instance.yaml":      modServer("y", 2402, "  #  - {id: 9}  # Nine\n"),
		"instances/z/instance.yaml":      modServer("z", 2502, "  #  - {id: 9}  # Nine\n"),
	}
	h := newHarness(t, files)

	p := h.preview(
		configedit.Edit{Instance: "x", Action: configedit.ModOn, Mod: "9", N: 0},
		configedit.Edit{Instance: "y", Action: configedit.ModOn, Mod: "9", N: 0},
	)
	require.Len(t, p.AlsoIn, 1, "z once, and neither x nor y")
	assert.Equal(t, "z", p.AlsoIn[0].Instance)
}

// TestAlsoInOffersEveryServerOnce requires one offer per server: one edit offers each server
// that has the entry, and two edits of the same mod offer the third server once.
func TestAlsoInOffersEveryServerOnce(t *testing.T) {
	site := func(entry string) map[string]string {
		return map[string]string{
			"site.yaml":                      "image: img\n",
			"integrations/maps/vanilla.yaml": "git: https://example.invalid/ce\nref: main\npath: maps\n",
			"instances/x/instance.yaml":      modServer("x", 2302, entry),
			"instances/y/instance.yaml":      modServer("y", 2402, entry),
			"instances/z/instance.yaml":      modServer("z", 2502, entry),
		}
	}
	on := "  - {id: 9}  # Nine\n"
	off := "  #  - {id: 9}  # Nine\n"

	// One edit offers each server that has the entry on.
	h := newHarness(t, site(on))
	p := h.preview(configedit.Edit{Instance: "x", Action: configedit.ModOff, Mod: "9", N: 0})
	require.Len(t, p.AlsoIn, 2)
	assert.Equal(t, []string{"y", "z"}, []string{p.AlsoIn[0].Instance, p.AlsoIn[1].Instance})

	// Two edits of the same change offer the server that neither touches once.
	h = newHarness(t, site(off))
	p = h.preview(
		configedit.Edit{Instance: "x", Action: configedit.ModOn, Mod: "9", N: 0},
		configedit.Edit{Instance: "y", Action: configedit.ModOn, Mod: "9", N: 0},
	)
	require.Len(t, p.AlsoIn, 1, "z once")
	assert.Equal(t, "z", p.AlsoIn[0].Instance)
}

// TestNamesInAReview requires the names of a review to be the note of the line, else the
// title from Steam, else the key, with one call of Steam for all of them.
func TestNamesInAReview(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(defaultSite["instances/alpha/instance.yaml"],
		"  - {id: 2}  # Two", "  - {id: 2}", 1)
	files["instances/beta/instance.yaml"] = strings.Replace(defaultSite["instances/beta/instance.yaml"],
		"  #  - {id: 2}  # Two", "  - {id: 2}", 1)
	h := newHarness(t, files)
	h.installedMods(1, 2)
	h.steam.named(map[uint64]string{1: "More DayZ", 2: "Flip Transport"})
	h.recordRunning("alpha", []string{"@1", "@2"})

	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0})
	assert.Equal(t, "alpha: switch off Flip Transport", p.Message, "the title from Steam")
	require.Len(t, p.Warnings, 1)
	assert.Equal(t, "the items of Flip Transport disappear from the world at the next start; "+
		"dzo takes a snapshot before that", p.Warnings[0].Text)
	require.Len(t, p.AlsoIn, 1)
	assert.Equal(t, "Flip Transport", p.AlsoIn[0].Title, "the title from Steam")
	assert.Len(t, h.steam.calls(), 1, "one call of Steam for every name")
	assert.ElementsMatch(t, []uint64{2}, h.steam.calls()[0])

	// An add carries the title that the person saw.
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: "8", Title: "Chosen by hand"})
	assert.Equal(t, "alpha: add Chosen by hand", p.Message)
}

// TestNoSecretsInAConflict requires the lines and the commit of a conflict to hold no secret
// of the site, and the error to stay a *ConflictError.
func TestNoSecretsInAConflict(t *testing.T) {
	h := newHarness(t, defaultSite)
	h.views.Scrub = func(s string) string { return strings.ReplaceAll(s, "s3cr3t-value", "***") }
	base := h.head()
	changed := strings.Replace(defaultSite["instances/alpha/instance.yaml"], "network: host",
		"network: host\ncontainer: {env: {RCON_PASSWORD: \"s3cr3t-value\"}}", 1)
	changed = strings.Replace(changed, "  - {id: 2}  # Two", "  - {id: 5}  # Five", 1)
	h.remote.write(t, "instances/alpha/instance.yaml", changed)
	git(t, h.remote.work, "add", "-A")
	git(t, h.remote.work, "commit", "-q", "-m", "the password s3cr3t-value")
	git(t, h.remote.work, "push", "-q", "origin", "main")

	_, err := h.views.Preview(t.Context(), api.SaveBody{Base: base, Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0},
	}})
	var conflict *ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Len(t, conflict.Conflicts, 1)
	b, merr := json.Marshal(conflict)
	require.NoError(t, merr)
	assert.NotContains(t, string(b), "s3cr3t-value")
	assert.NotContains(t, err.Error(), "s3cr3t-value")
	assert.Contains(t, string(b), "***", "the line of the other side, with the secret removed")
	assert.Equal(t, "the password ***", conflict.Conflicts[0].By.Subject)
}

// TestNoSecretsInAPageThatCannotBeRead requires the errors of a page to hold no secret of the
// site: a parser quotes the value that it cannot read.
func TestNoSecretsInAPageThatCannotBeRead(t *testing.T) {
	files := map[string]string{}
	for name, content := range defaultSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(defaultSite["instances/alpha/instance.yaml"],
		"ports: {game: 2302, rcon: 2303, query: 27016}", "ports: {game: s3cr3t-value}", 1)
	h := newHarness(t, files)
	h.views.Scrub = func(s string) string { return strings.ReplaceAll(s, "s3cr3t-value", "***") }

	v, err := h.views.Instance(t.Context(), "alpha")
	require.NoError(t, err, "the page of a file that no YAML reads")
	b, merr := json.Marshal(v)
	require.NoError(t, merr)
	assert.NotContains(t, string(b), "s3cr3t-value")
	assert.NotEmpty(t, v.Why, "the page says what is wrong")

	// A value that the editor refuses: it quotes the value, and the error keeps its type.
	h2 := newHarness(t, defaultSite)
	h2.views.Scrub = func(s string) string { return strings.ReplaceAll(s, "s3cr3t-value", "***") }
	_, err = h2.views.Preview(t.Context(), api.SaveBody{Base: h2.head(), Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.Set, Setting: "updates.check_interval", Value: json.RawMessage(`"s3cr3t-value"`)},
	}})
	var field *configedit.FieldError
	require.ErrorAs(t, err, &field, "the type of the error stays for a caller")
	assert.NotContains(t, err.Error(), "s3cr3t-value")
	assert.Contains(t, field.Text, "***", "and what it says is reported, with the secret removed")
}

// TestConflictsOfACommitThatTheCheckoutHas requires the commit of a conflict to be found
// also when the servers' checkout brought it already: somebody ran `dzo site pull`.
func TestConflictsOfACommitThatTheCheckoutHas(t *testing.T) {
	h := newHarness(t, defaultSite)
	base := h.head()
	h.publish(map[string]string{"instances/alpha/instance.yaml": strings.Replace(
		defaultSite["instances/alpha/instance.yaml"], "  - {id: 2}  # Two", "  - {id: 5}  # Five", 1)})
	tip, err := h.servers.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	require.NoError(t, h.servers.FastForward(t.Context(), tip), "the checkout of the servers has it")

	_, err = h.views.Preview(t.Context(), api.SaveBody{Base: base, Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0},
	}})
	var conflict *ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Len(t, conflict.Conflicts, 1)
	assert.Equal(t, "a change of the tests", conflict.Conflicts[0].By.Subject,
		"the commit that changed the lines, also when the checkout has it")
}

// TestTheLastDzoAdminNeedsAUnit requires the warning about the unit of dzo serve for a host
// that lets config.yaml decide, and no warning for one that asks for dzo serve in any case.
func TestTheLastDzoAdminNeedsAUnit(t *testing.T) {
	// beta lists dzo-admin too, with the integration turned off.
	withBeta := func(admin string) map[string]string {
		files := map[string]string{}
		for name, content := range defaultSite {
			files[name] = content
		}
		files["instances/beta/instance.yaml"] = strings.Replace(defaultSite["instances/beta/instance.yaml"],
			"  - {id: 1}  # One", "  - {id: 1}  # One\n  - {local: dzo-admin, server: true}\n"+admin, 1)
		return files
	}
	// alpha is the last server that uses the integration: beta has it off.
	h := newHarness(t, withBeta("admin: {disabled: true}"))
	p := h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModRemove, Mod: "dzo-admin", N: 0})
	assert.Contains(t, strings.Join(texts(p.Warnings), "\n"), "dzo serve would lose its unit",
		"serve.enabled is not set at all, and beta does not use the integration")

	// The same with a server that uses the integration: dzo serve keeps its unit.
	h = newHarness(t, withBeta(""))
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModRemove, Mod: "dzo-admin", N: 0})
	assert.NotContains(t, strings.Join(texts(p.Warnings), "\n"), "dzo serve would lose its unit")

	// A host that asks for dzo serve in any case has no unit to lose.
	h = newHarness(t, defaultSite)
	off := false
	h.cfg.Serve.Enabled = &off
	p = h.preview(configedit.Edit{Instance: "alpha", Action: configedit.ModRemove, Mod: "dzo-admin", N: 0})
	assert.NotContains(t, strings.Join(texts(p.Warnings), "\n"), "dzo serve would lose its unit")
}

// Nothing of a request is an option of git or a path: the commit of the page is an id and nothing else, a
// local mod is a plain name, and a text stays the value of its key.
func TestHostileValuesOfARequest(t *testing.T) {
	h := newHarness(t, defaultSite)
	written := filepath.Join(t.TempDir(), "written")
	off := configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2"}
	for _, base := range []string{
		"--output=" + written, "--upload-pack=touch " + written, "-1", "HEAD", "main", h.head() + " --output=" + written,
		h.head() + "\n", h.head()[:39] + ";",
	} {
		_, err := h.views.Preview(t.Context(), api.SaveBody{Base: base, Edits: []configedit.Edit{off}})
		require.ErrorContains(t, err, "is not a commit id", base)
	}
	assert.NoFileExists(t, written)

	for _, name := range []string{"../../../etc", "..", "/etc", "a/../../b", "-v", "a\nproduct: x", "a b", ""} {
		add := configedit.Edit{Instance: "alpha", Action: configedit.ModAdd, Mod: name, Local: true, Server: true}
		_, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{add}})
		require.Error(t, err, "%q", name)
	}
	for _, name := range []string{"../alpha", "..", "/etc", "alpha/../beta", ""} {
		away := off
		away.Instance = name
		_, err := h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{away}})
		require.Error(t, err, "%q", name)
	}

	// The text of a countdown cannot write another key.
	text, err := json.Marshal("bye\"\nproduct: ../../etc\n#")
	require.NoError(t, err)
	_, err = h.views.Preview(t.Context(), api.SaveBody{Base: h.head(), Edits: []configedit.Edit{
		{Instance: "alpha", Action: configedit.Set, Setting: "restarts.announce.text", Value: text}}})
	require.ErrorContains(t, err, "a control character or a line break")
}
