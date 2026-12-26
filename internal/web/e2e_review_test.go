// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/configview"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// saveSite is the site of the browser tests of a save: one server with two mods, and dzo-admin.
var saveSite = map[string]string{
	"site.yaml": `image: img
local_mods:
  dzo-admin: {path: /srv/dzo-admin}
`,
	"integrations/maps/vanilla.yaml": "git: https://example.invalid/ce\nref: main\npath: maps\n",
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
`,
}

// twoServers is the site of the tests with a second server that lists the same mods: a change can go to both.
func twoServers() map[string]string {
	files := make(map[string]string, len(saveSite)+1)
	for name, content := range saveSite {
		files[name] = content
	}
	files["instances/deerisle/instance.yaml"] = `name: deerisle
product: dayz
map: chernarusplus
mission_source: {preset: vanilla}
ports: {game: 2402, rcon: 2403, query: 28016}
network: host
mods:
  - {id: 1}  # One
  - {id: 2}  # Two
  - {local: dzo-admin, server: true}
`
	return files
}

// saves is an installation whose settings can be saved: a real bare repository, the real viewer of the
// site, and the real save job behind it. Only the steps of the job are fake, and they wait where a test
// wants to look at a save that runs.
type saves struct {
	t      *testing.T
	env    *env
	saver  *saver
	remote *siteRepo
}

// siteRepo is a bare repository and a work clone that commits into it.
type siteRepo struct {
	bare, work string
	env        []string
}

// git runs git in dir and answers what it said.
func (r *siteRepo) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return string(out)
}

// publish commits a change that somebody else made, and answers its id.
func (r *siteRepo) publish(t *testing.T, who, subject string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(r.work, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	r.git(t, r.work, "add", "-A")
	cmd := exec.CommandContext(t.Context(), "git", "commit", "-q", "-m", subject,
		"--author", who+" <"+who+"@example.invalid>")
	cmd.Dir, cmd.Env = r.work, r.env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git commit: %s", out)
	r.git(t, r.work, "push", "-q", "origin", "main")
	return strings.TrimSpace(r.git(t, r.work, "rev-parse", "HEAD"))
}

// newSaves makes a site, its repository and the editor of the tests behind the pages.
func newSaves(t *testing.T) *saves {
	t.Helper()
	return newSavesAt(t, saveSite)
}

// newSavesAt makes that site out of the files of a test.
func newSavesAt(t *testing.T, files map[string]string) *saves {
	t.Helper()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	dir := t.TempDir()
	remote := &siteRepo{bare: filepath.Join(dir, "remote.git"), work: filepath.Join(dir, "work"),
		env: append(os.Environ(), "HOME="+dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")}
	remote.git(t, dir, "init", "-q", "--bare", "--initial-branch=main", remote.bare)
	remote.git(t, dir, "init", "-q", "--initial-branch=main", remote.work)
	remote.git(t, remote.work, "remote", "add", "origin", remote.bare)
	remote.publish(t, "Test", "the site of the tests", files)

	cfg := &config.Config{
		Site:     config.Site{Remote: remote.bare, Branch: "main", AutoPush: true},
		Paths:    config.Paths{Cache: filepath.Join(dir, "cache"), Site: filepath.Join(dir, "site"), DB: filepath.Join(dir, "db")},
		Products: map[string]config.Product{"dayz": {AppID: 223350, WorkshopAppID: 221100}},
	}
	// The host has dzo-admin, and no other mod.
	store := product.LocalModStore(cfg.Paths.Cache, resolve.AdminName)
	require.NoError(t, store.EnsureRoot())
	require.NoError(t, os.MkdirAll(filepath.Join(store.Root, "gen"), 0o750))
	require.NoError(t, store.SetCurrent("gen"))

	servers := &site.Repo{Dir: cfg.Paths.Site, RemoteURL: remote.bare, Branch: "main", Batch: true}
	require.NoError(t, servers.Ensure(t.Context(), false), "the checkout of the servers")
	mirror := &configview.Mirror{
		Repo: &site.Repo{Dir: filepath.Join(cfg.Paths.Cache, "web", "view.git"), RemoteURL: remote.bare, Branch: "main", Batch: true},
		Dir:  filepath.Join(cfg.Paths.Cache, "web"),
	}
	t.Cleanup(mirror.Close)
	views := &configview.Viewer{
		Mirror:  mirror,
		Servers: servers,
		Units:   func() (units.Options, error) { return units.Options{Cfg: cfg}, nil },
		Details: func(_ context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
			out := map[uint64]product.FileDetails{}
			for _, id := range ids {
				out[id] = product.FileDetails{PublishedFileID: id, Result: 1, Title: "Mod " + strconv.FormatUint(id, 10)}
			}
			return out, nil
		},
	}

	steps := &fakeSteps{goOn: make(chan struct{})}
	clone := &site.Repo{Dir: filepath.Join(cfg.Paths.Cache, "save"), RemoteURL: remote.bare, Branch: "main", Batch: true}
	runner := savejob.Runner{
		Store:   savejob.Store{Dir: cfg.Paths.DB},
		Clone:   clone,
		Servers: servers,
		Lock:    func(context.Context) (func(), error) { return func() {}, nil },
		Now:     time.Now,
		Steps: savejob.Steps{
			Download: steps.download, Check: steps.check, Load: steps.load, Apply: steps.apply,
		},
	}
	s := &saver{t: t, views: views, runner: runner, store: savejob.Store{Dir: cfg.Paths.DB}, steps: steps}
	e.api.Editor = s
	e.srv.forgetInfo(e.session)
	return &saves{t: t, env: e, saver: s, remote: remote}
}

// saver is the api.Editor of these tests: the real viewer of the site, and the real save job behind it.
type saver struct {
	t      *testing.T
	views  *configview.Viewer
	runner savejob.Runner
	store  savejob.Store
	steps  *fakeSteps

	mu     sync.Mutex
	ids    int
	refuse error // what Save answers instead of starting one
}

func (s *saver) InstanceConfig(ctx context.Context, name string) (api.ConfigView, error) {
	return s.views.Instance(ctx, name)
}

func (s *saver) DefaultsConfig(ctx context.Context) (api.ConfigView, error) {
	return s.views.Defaults(ctx)
}

func (s *saver) WorkshopItem(_ context.Context, id uint64) (api.WorkshopItem, error) {
	return api.WorkshopItem{ID: id, Title: "Mod " + strconv.FormatUint(id, 10), Listed: true}, nil
}

func (s *saver) Preview(ctx context.Context, b api.SaveBody) (api.Preview, error) {
	out, err := s.views.Preview(ctx, b)
	return out, edited(err)
}

// edited is an error of the editor as the service of a save answers it: a refusal that names what a person can
// do about it, and nothing that a page may not show.
func edited(err error) error {
	var conflict *configview.ConflictError
	if errors.As(err, &conflict) {
		return &api.EditError{Status: http.StatusConflict, Text: conflict.Error(), Conflicts: conflict.Conflicts}
	}
	return err
}

// Save writes the request, starts the job in a goroutine and answers its id. The job says itself how far
// it is, as the service of a save does.
func (s *saver) Save(ctx context.Context, b api.SaveBody, actor, author string) (string, error) {
	preview, err := s.views.Preview(ctx, b)
	if err != nil {
		return "", edited(err)
	}
	message := b.Message
	if message == "" {
		message = preview.Message
	}
	s.mu.Lock()
	if s.refuse != nil {
		refuse := s.refuse
		s.mu.Unlock()
		return "", refuse
	}
	s.ids++
	id := fmt.Sprintf("%016x", s.ids)
	s.mu.Unlock()
	req := savejob.Request{ID: id, Actor: actor, Author: author, Message: message, Base: b.Base, Edits: b.Edits}
	if err := s.store.PutRequest(req); err != nil {
		return "", err
	}
	run, stop := context.WithCancel(context.Background())
	s.t.Cleanup(stop)
	go func() {
		_ = s.runner.Run(run, id) // the record of the save is what its page reads
		// The pages see the commit of the save at once, as they do when the service forgets the trees of
		// the newest commit after a save.
		s.views.Mirror.Forget()
	}()
	return id, nil
}

func (s *saver) SaveState(context.Context) (api.SaveState, error) {
	rec, found, err := s.store.Load()
	if err != nil || !found {
		return api.SaveState{}, err
	}
	// A record that is not final is a save whose service runs: the job writes the record while it runs.
	return api.SaveState{Record: rec, Running: !rec.Final()}, nil
}

func (s *saver) CancelSave(_ context.Context, id string) error {
	rec, found, err := s.store.Load()
	if err != nil {
		return err
	}
	if !found || rec.ID != id {
		return &api.EditError{Status: http.StatusNotFound, Text: "there is no save with this id"}
	}
	switch rec.Phase {
	case savejob.PhasePushing, savejob.PhaseApplying:
		return &api.EditError{Status: http.StatusConflict, Text: "it is too late to cancel"}
	}
	if rec.Final() {
		return &api.EditError{Status: http.StatusConflict, Text: "it is too late to cancel"}
	}
	return s.store.PutCancel(id)
}

// fakeSteps are the parts of a save that touch Steam, the site and the servers. The download says what it
// does and waits until a test lets it go on, so that a test can look at a save that runs.
type fakeSteps struct {
	goOn     chan struct{} // closed when the download may go on
	checkErr error
}

// let lets a download go on, once.
func (f *fakeSteps) let() {
	select {
	case <-f.goOn:
	default:
		close(f.goOn)
	}
}

func (f *fakeSteps) download(ctx context.Context, _ string, _ []string, say func(savejob.Download)) ([]string, error) {
	say(savejob.Download{Mod: "2", Title: "Two", Done: 0, Total: 2})
	select {
	case <-f.goOn:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	say(savejob.Download{Mod: "2", Title: "Two", Done: 1, Total: 2})
	return nil, nil
}

func (f *fakeSteps) check(context.Context, string, []string) error { return f.checkErr }

func (f *fakeSteps) load(context.Context, string) error { return nil }

func (f *fakeSteps) apply(context.Context) error { return nil }

// fresh waits until htmx has the element that it swapped in under control: a key before that sends a form
// without htmx.
func (b *browser) fresh(t *testing.T, sel string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return b.truth(`(function(){var e=document.querySelector(` + jsString(sel) + `);return !!e && !e.closest('.htmx-added');})()`)
	}, 10*time.Second, 20*time.Millisecond, "%s belongs to htmx", sel)
}

// settingsReady opens the Settings tab of alpha of a site that can be saved, with the script under control.
func (s *saves) settingsReady(t *testing.T, path string) *browser {
	t.Helper()
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(1200, 800), chromedp.Navigate(s.env.url(path)),
		chromedp.WaitVisible(".setform", chromedp.ByQuery))
	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('.setform.live')`) },
		10*time.Second, 20*time.Millisecond, "the script has the form")
	return b
}

// switchOff switches the first row off without a mouse, and waits until the form says so.
func (s *saves) switchOff(t *testing.T, b *browser) {
	t.Helper()
	b.run(t, chromedp.Focus(".mods .mod:nth-child(1) input[role=switch]", chromedp.ByQuery))
	b.key(t, " ")
	require.Eventually(t, func() bool { return b.fields()[0] == "0:0" }, 10*time.Second, 20*time.Millisecond,
		"the form says that the mod is off: %v", b.fields())
	require.False(t, b.barHidden(), "there is a change")
}

// review opens the review of the changes with the keyboard.
func (s *saves) review(t *testing.T, b *browser) {
	t.Helper()
	b.run(t, chromedp.Focus(".setbar .review", chromedp.ByQuery))
	b.key(t, kb.Enter)
	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('#review[open]')`) },
		15*time.Second, 20*time.Millisecond, "the review opens")
}

// The whole way by keyboard: switch a mod off, review it, write the message, save it, and see what came of
// it. The repository gets one commit, and the servers get the new list.
func TestE2EReviewSavesASwitch(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	b := s.settingsReady(t, alpha+"/settings")

	s.switchOff(t, b)
	s.review(t, b)
	// The message has the focus, and the dialog holds what the change does.
	b.focusOn(t, `#review:modal textarea[name=message]`, "the message has the focus")
	b.shows(t, "#review", "at the next start", "what the change does")
	assert.Contains(t, b.valueOf(`#review textarea[name=message]`), "switch off One", "the message that dzo proposes")
	b.shows(t, "#review", "instances/alpha/instance.yaml", "the file of the change")
	assert.Contains(t, b.textOf("#review"), "-  - {id: 1}  # One", "the line that goes")
	assert.Equal(t, 1, b.count("#review .dl .del"), "one line that the change takes away")
	assert.Equal(t, 1, b.count("#review .dl .add"), "one line that it writes")

	// The message is the person's, and the save needs the keyboard only.
	b.run(t, chromedp.Evaluate(`document.activeElement.select()`, nil))
	b.key(t, "Winter is over")
	assert.Equal(t, "Winter is over", b.valueOf(`#review textarea[name=message]`), "the message of the person")
	b.key(t, kb.Tab)
	b.focusOn(t, `#review:modal button[type=submit]`, "the focus goes on to Save")
	b.key(t, kb.Enter)

	// The page loads itself again and says how far the save is, then what came of it.
	b.shows(t, "#savestate", "Downloading 1 of 2: Two", "the download of the save")
	b.shows(t, "#savestate", "Fixture, since", "who began it")
	s.saver.steps.let()
	b.shows(t, "#savestate", "Saved as ", "what came of it")
	b.shows(t, "#savestate", "and the servers have it", "the commit is on the servers")

	// One commit, with the message of the person, and the list of the page says that the mod is off.
	out := s.remote.git(t, s.remote.bare, "log", "-1", "--format=%s%n%an", "main")
	assert.Contains(t, out, "Winter is over\n", out)
	require.Eventually(t, func() bool {
		_, body, _ := s.env.get("/b/main/i/alpha/settings")
		return strings.Contains(body, `name="mod" value="0:0"`)
	}, 15*time.Second, 50*time.Millisecond, "the list of the page is the saved one")
	require.True(t, b.barHidden(), "nothing is left unsaved")
}

// afterBox is what the page offers after a save that ended.
const afterBox = `[aria-label="After the save"]`

// A save that failed says what came of it, with the reason, and its changes can be opened again.
func TestE2EReviewOfAFailedSaveOpenedAgain(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	s.saver.steps.let() // nothing waits
	s.saver.steps.checkErr = errors.New("the render of alpha failed")
	b := s.settingsReady(t, alpha+"/settings")

	s.switchOff(t, b)
	s.review(t, b)
	b.run(t, chromedp.Focus("#review button[type=submit]", chromedp.ByQuery))
	b.key(t, kb.Enter)

	b.shows(t, "#savestate", "The save failed. Nothing was changed.", "what came of it")
	b.shows(t, "#savestate", "the render of alpha failed", "why")
	b.shows(t, afterBox, "Open these changes again", "the way back to its changes")

	// Nothing was pushed: the list of the server is what it was.
	out := s.remote.git(t, s.remote.bare, "log", "-1", "--format=%s", "main")
	assert.Equal(t, "the site of the tests\n", out, "no commit of a failed save")

	// The changes come back on the page, and it counts them as its own.
	b.click(t, afterBox+" a[href*='again=']")
	require.Eventually(t, func() bool { return b.truth(`location.search.indexOf("again=") >= 0`) },
		10*time.Second, 20*time.Millisecond, "the page that holds the changes")
	require.Eventually(t, func() bool {
		return b.truth(`!document.querySelector('.setbar').hidden`)
	}, 15*time.Second, 50*time.Millisecond, "the changes are on the page again")
	assert.Equal(t, []string{"0:0", "1:1", "2:1"}, b.fields())
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))

	// Discard goes to the page without the address of the save: the changes of the save do not come back.
	b.run(t, chromedp.Focus(".setbar .discard", chromedp.ByQuery))
	b.key(t, kb.Enter)
	require.Eventually(t, func() bool { return b.truth(`location.search === ""`) },
		15*time.Second, 20*time.Millisecond, "the address of the page without the save")
	require.Eventually(t, func() bool {
		return b.truth(`document.querySelectorAll('.mod')[0].querySelector('input[name=mod]').value === '0:1'`)
	},
		15*time.Second, 20*time.Millisecond, "the list of the repository")
	assert.True(t, b.barHidden(), "nothing is unsaved")
}

// Somebody else changed the same lines in the meantime: the review says who, and what both sides are.
func TestE2EReviewOfAConflict(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	s.saver.steps.let()
	b := s.settingsReady(t, alpha+"/settings")

	// The page is older than the commit of somebody else, which switches the same mod off.
	s.remote.publish(t, "Rita", "Winter comes to Livonia", map[string]string{"instances/alpha/instance.yaml": strings.Replace(
		saveSite["instances/alpha/instance.yaml"], "  - {id: 1}  # One", "#  - {id: 1}  # One", 1)})
	s.saver.views.Mirror.Forget() // the page reads the commit of Rita, as it does when the mirror asks again
	s.switchOff(t, b)
	s.review(t, b)

	b.shows(t, "#review", "Rita changed this list", "who changed it")
	b.shows(t, "#review", "Winter comes to Livonia", "what the commit says")
	b.shows(t, "#review", "In the repository now", "their lines")
	b.shows(t, "#review", "Your change", "the lines of the page")
	b.shows(t, "#review", "Load the current state", "the way to the current list")
	assert.Equal(t, 0, b.count("#review button[type=submit]"), "a conflict is no change to save")

	// The current state is the list with the mod off.
	b.click(t, "#review a[href$='/settings']")
	require.Eventually(t, func() bool {
		return b.truth(`document.querySelector('input[name=mod]').value === '0:0'`)
	}, 15*time.Second, 50*time.Millisecond, "the list of the repository")
	require.True(t, b.barHidden(), "the page is the list of the repository")
}

// A page that is opened while a save runs says who began it and how far it is, and it says what came of
// the save when that ends.
func TestE2EThePageOpenedDuringASave(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	b := s.settingsReady(t, alpha+"/settings")

	s.switchOff(t, b)
	s.review(t, b)
	b.run(t, chromedp.Focus("#review button[type=submit]", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, "#savestate", "Downloading 1 of 2: Two", "the page of the save")

	// The person closes the page and opens it again while the save waits for Steam.
	b.run(t, chromedp.Navigate(s.env.url("/")))
	b.run(t, chromedp.Navigate(s.env.url(alpha+"/settings")), chromedp.WaitVisible(".setform", chromedp.ByQuery))
	b.shows(t, "#savestate", "Downloading 1 of 2: Two", "the state of the save")
	b.shows(t, "#savestate", "Fixture, since", "who began it")
	assert.Equal(t, 1, b.count("#savestate form"), "the cancel of the save")

	// Then the save goes on, and the page says what came of it by itself.
	s.saver.steps.let()
	b.shows(t, "#savestate", "Saved as ", "what came of it")
	require.Eventually(t, func() bool {
		return b.truth(`Array.prototype.every.call(document.querySelectorAll('.mods .mod input[name=mod]'),
			function (i, n) { return n > 0 || i.value === '0:0' })`)
	}, 20*time.Second, 50*time.Millisecond, "the page shows the list of the save")
}

// A commit that the servers do not have comes to them with Fetch and apply, on a page that knows no save yet.
func TestE2ETheServersGetTheCommitOfSomebodyElse(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	s.saver.steps.let() // nothing waits
	b := s.settingsReady(t, alpha+"/settings")

	// Somebody else pushed a commit that the servers do not have yet.
	s.remote.publish(t, "Rita", "Winter comes to Livonia", map[string]string{
		"site.yaml": saveSite["site.yaml"] + "# the comment of Rita\n"})
	s.saver.views.Mirror.Forget()
	b.run(t, chromedp.Navigate(s.env.url(alpha+"/settings")), chromedp.WaitVisible(".setform", chromedp.ByQuery))
	box := `[aria-label="Changes that the servers do not have yet"]`
	b.shows(t, box, "1 change in the repository is not on the servers yet", "what the servers lack")
	b.shows(t, box, "Winter comes to Livonia", "the commit")

	// The button is a save of no changes, and it is reached without a mouse.
	b.run(t, chromedp.Focus("[data-fetch]", chromedp.ByQuery))
	b.focusOn(t, "[data-fetch]", "the button that brings the commit")
	b.key(t, kb.Enter)
	b.shows(t, "#savestate", "The servers have the newest commit of the repository", "what came of it")
	require.Eventually(t, func() bool { return b.count(box) == 0 }, 15*time.Second, 50*time.Millisecond,
		"the servers have the commit: the box is gone")
	assert.True(t, b.barHidden(), "the page has no change to save")
}

// A save that the API refuses says who saves, and the focus goes back to the button that asked.
func TestE2ETheRefusalOfAFetch(t *testing.T) {
	t.Parallel()
	s := newSaves(t)
	s.saver.steps.let()
	b := s.settingsReady(t, alpha+"/settings")
	s.remote.publish(t, "Rita", "Winter comes to Livonia", map[string]string{
		"site.yaml": saveSite["site.yaml"] + "# the comment of Rita\n"})
	s.saver.views.Mirror.Forget()
	b.run(t, chromedp.Navigate(s.env.url(alpha+"/settings")), chromedp.WaitVisible(".setform", chromedp.ByQuery))

	// Somebody else saves: the answer names them.
	s.saver.mu.Lock()
	s.saver.refuse = &api.EditError{Status: http.StatusConflict, Text: "another save runs",
		Save: &savejob.Record{Request: savejob.Request{ID: "1a2b3c4d", Actor: "web:76561198000000077"},
			Phase: savejob.PhaseDownloading, Began: time.Now(), Updated: time.Now()}}
	s.saver.mu.Unlock()
	b.run(t, chromedp.Focus("[data-fetch]", chromedp.ByQuery))
	b.focusOn(t, "[data-fetch]", "the button that brings the commit")
	b.key(t, kb.Enter)

	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('#review[open]')`) },
		15*time.Second, 20*time.Millisecond, "the refusal opens the review")
	b.shows(t, "#review", "Fixture is saving since", "who saves")
	assert.Equal(t, 0, b.count("#review button[type=submit]"), "a refused save has no Save")

	// The dialog goes back to the button, not to the form that sent it.
	b.run(t, chromedp.Evaluate(`document.querySelector('#review [data-dialog-close]').click()`, nil))
	require.Eventually(t, func() bool {
		return b.truth(`document.activeElement === document.querySelector('[data-fetch]')`)
	}, 10*time.Second, 20*time.Millisecond, "the focus is on the button that asked")
}

// A ticked box of another server takes the change along, keeps the message of the person, and the save loads
// the page of the first server.
func TestE2EReviewTakesASecondServerAlong(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, twoServers())
	s.saver.steps.let()
	b := s.settingsReady(t, alpha+"/settings")

	s.switchOff(t, b)
	s.review(t, b)
	b.shows(t, "#review", "The same mod is also on:", "the offer")
	b.shows(t, "#review", "deerisle", "the other server")
	// An answer belongs to htmx only a moment after it is in the page. A form that is sent before that must not
	// leave the page, with the changes on it.
	assert.True(t, b.truth(`(function () {
		var f = document.createElement('form');
		document.getElementById('review').appendChild(f);
		var goes = f.dispatchEvent(new Event('submit', {bubbles: true, cancelable: true}));
		f.remove();
		return !goes;
	})()`), "the browser sends no form of the review by itself")

	// The person writes a message, then ticks the box of the other server.
	b.run(t, chromedp.Focus(`#review [name=message]`, chromedp.ByQuery))
	b.run(t, chromedp.Evaluate(`document.activeElement.select()`, nil))
	b.key(t, "Winter is over")
	b.click(t, `#review input[name=also]`)
	require.Eventually(t, func() bool { return b.count("#review .dl") == 2 }, 15*time.Second, 20*time.Millisecond,
		"the lines of the second server")
	assert.Equal(t, "Winter is over", b.valueOf(`#review [name=message]`), "the message of the person stays")

	// The form of the second round is htmx's like the first one, and only then sends it.
	b.fresh(t, "#review button[type=submit]")
	b.run(t, chromedp.Focus("#review button[type=submit]", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, "#savestate", "and the servers have it", "what came of it")

	// Both files are in the commit, and the page is the one of the server whose row the person changed.
	out := s.remote.git(t, s.remote.bare, "show", "--stat", "--format=%s", "main")
	assert.Contains(t, out, "Winter is over", out)
	assert.Contains(t, out, "instances/alpha/instance.yaml", out)
	assert.Contains(t, out, "instances/deerisle/instance.yaml", out)
	var here string
	b.run(t, chromedp.Location(&here))
	assert.True(t, strings.HasSuffix(here, "/b/main/i/alpha/settings"), here)
}

// The dialog can be read in both themes and on a phone, also with an error that has a long word in it.
func TestE2EReviewCanBeRead(t *testing.T) {
	t.Parallel()
	files := twoServers()
	files["instances/deerisle/instance.yaml"] = "name: deerisle\n" + strings.Repeat("x", 200) + ": 1\n"
	s := newSavesAt(t, files)
	b := s.settingsReady(t, alpha+"/settings")
	s.switchOff(t, b)
	s.review(t, b)
	b.shows(t, "#review", "the site does not load", "the warning")
	for _, scheme := range []string{"light", "dark"} {
		b.run(t, emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}))
		assert.True(t, b.truth(`(function(){
			var area = getComputedStyle(document.querySelector('#review textarea')), box = getComputedStyle(document.querySelector('#review'));
			return area.backgroundColor === box.backgroundColor && area.color === box.color;
		})()`), "%s: the message has the colours of its dialog", scheme)
	}
	b.run(t, chromedp.EmulateViewport(375, 800))
	assert.True(t, b.truth(`(function(){var d=document.querySelector('#review');return d.scrollWidth <= d.clientWidth;})()`), "nothing runs out of the dialog")
	assert.True(t, b.truth(`Array.prototype.every.call(document.querySelectorAll('.cfg p'), function (p) { return p.scrollWidth <= p.clientWidth; })`), "nor out of the box")
}
