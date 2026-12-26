// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// jsonOf is v as JSON, with the keys sorted.
func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// roundTrip marshals v and reads it back into a new value of the same type.
func roundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(b, &out), string(b))
	return out
}

func TestConfigEntryJSON(t *testing.T) {
	e := ConfigEntry{
		Mod: "3808737783", ID: 3808737783, Server: true, DebugClient: true, On: true, N: 2,
		Name: "HASHIMA AGG Halloween", Running: "starts",
	}
	assert.JSONEq(t, `{"mod":"3808737783","id":3808737783,"server":true,"debug_client":true,"on":true,"n":2,`+
		`"name":"HASHIMA AGG Halloween","running":"starts"}`, jsonOf(t, e))
	assert.Equal(t, e, roundTrip(t, e))

	off := ConfigEntry{Mod: "dzo-admin", Name: "dzo-admin"}
	assert.JSONEq(t, `{"mod":"dzo-admin","id":0,"on":false,"n":0,"name":"dzo-admin"}`, jsonOf(t, off),
		"a local mod has no id, and an empty running says nothing")
	assert.Equal(t, off, roundTrip(t, off))
}

func TestConfigSettingJSON(t *testing.T) {
	s := ConfigSetting{
		Field:       configedit.Field{Path: "updates.quiet_hours", Kind: configedit.KindRanges},
		Own:         json.RawMessage(`["18:00-24:00"]`),
		Off:         json.RawMessage(`["20:00-23:00"]`),
		Default:     json.RawMessage(`["06:00-10:00"]`),
		DefaultFrom: "site",
	}
	assert.JSONEq(t, `{"field":{"path":"updates.quiet_hours","kind":"ranges"},`+
		`"own":["18:00-24:00"],"off":["20:00-23:00"],"default":["06:00-10:00"],"default_from":"site"}`,
		jsonOf(t, s))
	assert.Equal(t, s, roundTrip(t, s))

	bare := ConfigSetting{
		Field:   configedit.Field{Path: "updates.window", Kind: configedit.KindRanges, Advanced: true},
		Default: json.RawMessage("null"),
	}
	assert.JSONEq(t, `{"field":{"path":"updates.window","kind":"ranges","advanced":true},"default":null}`, jsonOf(t, bare),
		"a setting without any value has no own, no off and no default of a place")
	assert.Equal(t, bare, roundTrip(t, bare))
}

func TestConfigViewJSON(t *testing.T) {
	v := ConfigView{
		Commit:   "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
		Editable: true,
		Why:      []string{"site.auto_push is false"},
		Blocked:  "auto_push",
		Mods:     []ConfigEntry{{Mod: "1", ID: 1, On: true, Name: "One"}},
		Settings: []ConfigSetting{{Field: configedit.Field{Path: "updates.policy", Kind: configedit.KindPolicy},
			Own: json.RawMessage(`"notify"`), Default: json.RawMessage(`"auto"`), DefaultFrom: "dzo"}},
		Ways:    []string{"rcon", "chat"},
		Locals:  []string{"dzo-admin"},
		Behind:  []site.Commit{{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"}},
		Servers: []string{"alpha", "beta"},
	}
	assert.JSONEq(t, `{"commit":"1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d","editable":true,`+
		`"why":["site.auto_push is false"],"blocked":"auto_push",`+
		`"mods":[{"mod":"1","id":1,"on":true,"n":0,"name":"One"}],`+
		`"settings":[{"field":{"path":"updates.policy","kind":"policy"},"own":"notify","default":"auto","default_from":"dzo"}],`+
		`"ways":["rcon","chat"],"locals":["dzo-admin"],`+
		`"behind":[{"id":"ffeeddccbbaa99887766554433221100ffeeddcc","author":"Ann","subject":"fix"}],`+
		`"servers":["alpha","beta"]}`, jsonOf(t, v))
	assert.Equal(t, v, roundTrip(t, v))

	empty := ConfigView{Mods: []ConfigEntry{}, Settings: []ConfigSetting{}}
	assert.JSONEq(t, `{"commit":"","editable":false,"mods":[],"settings":[]}`, jsonOf(t, empty),
		"the lists of the page are never null")
}

func TestSaveBodyJSON(t *testing.T) {
	b := SaveBody{
		Base: "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
		Edits: []configedit.Edit{
			{Instance: "alpha", Action: configedit.ModOff, Mod: "3808737783", N: 1},
			{Action: configedit.Set, Setting: "updates.policy", Value: json.RawMessage(`"manual"`)},
		},
		Message: "alpha: switch off HASHIMA",
	}
	assert.JSONEq(t, `{"base":"1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d","edits":[`+
		`{"instance":"alpha","action":"mod_off","mod":"3808737783","n":1},`+
		`{"action":"set","setting":"updates.policy","value":"manual"}],`+
		`"message":"alpha: switch off HASHIMA"}`, jsonOf(t, b))
	assert.Equal(t, b, roundTrip(t, b))
}

func TestPreviewJSON(t *testing.T) {
	p := Preview{
		Files: []FileDiff{{
			Path: "instances/alpha/instance.yaml", Instance: "alpha",
			Lines: []configedit.DiffLine{{Op: "-", Text: "#  - {id: 1}"}, {Op: "+", Text: "  - {id: 1}"}},
		}},
		Effects:  []Scoped{{Instance: "alpha", Text: "at the next start"}, {Text: "downloads 3 mods first"}},
		Warnings: []Scoped{{Instance: "alpha", Text: "dzo-admin goes away"}},
		AlsoIn: []AlsoIn{{Instance: "beta", Title: "HASHIMA", Edit: configedit.Edit{
			Instance: "beta", Action: configedit.ModOff, Mod: "1"}}},
		Along:   []site.Commit{{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"}},
		Message: "alpha: switch off HASHIMA",
	}
	assert.JSONEq(t, `{"files":[{"path":"instances/alpha/instance.yaml","instance":"alpha",`+
		`"lines":[{"op":"-","text":"#  - {id: 1}"},{"op":"+","text":"  - {id: 1}"}]}],`+
		`"effects":[{"instance":"alpha","text":"at the next start"},{"text":"downloads 3 mods first"}],`+
		`"warnings":[{"instance":"alpha","text":"dzo-admin goes away"}],`+
		`"also_in":[{"instance":"beta","title":"HASHIMA","edit":{"instance":"beta","action":"mod_off","mod":"1"}}],`+
		`"along":[{"id":"ffeeddccbbaa99887766554433221100ffeeddcc","author":"Ann","subject":"fix"}],`+
		`"message":"alpha: switch off HASHIMA"}`, jsonOf(t, p))
	assert.Equal(t, p, roundTrip(t, p))

	none := Preview{Message: ""}
	assert.JSONEq(t, `{"message":""}`, jsonOf(t, none), "a preview without any part")
}

func TestWorkshopItemJSON(t *testing.T) {
	w := WorkshopItem{
		ID: 3808737783, Title: "HASHIMA AGG Halloween", Size: 123456789,
		Updated: time.Unix(1e9, 0).UTC(), Listed: true,
	}
	assert.JSONEq(t, `{"id":3808737783,"title":"HASHIMA AGG Halloween","size":123456789,`+
		`"updated":"2001-09-09T01:46:40Z","listed":true}`, jsonOf(t, w))
	assert.Equal(t, w, roundTrip(t, w))

	bare := WorkshopItem{ID: 5}
	assert.JSONEq(t, `{"id":5,"listed":false}`, jsonOf(t, bare))
	assert.Equal(t, bare, roundTrip(t, bare))
}

// The routes of the configuration, as the pages of the site call them.
const (
	instanceConfigPath = "/api/v1/instances/alpha/config"
	defaultsPath       = "/api/v1/config/defaults"
	modsPath           = "/api/v1/config/mods/3808737783"
	previewPath        = "/api/v1/config/preview"
	savePath           = "/api/v1/config/save"
	cancelSavePath     = "/api/v1/config/save/cancel"
)

// fakeEditor answers the routes of the configuration as the test says, and notes what it was asked.
type fakeEditor struct {
	mu       sync.Mutex
	view     ConfigView
	defaults ConfigView
	item     WorkshopItem
	preview  Preview
	state    SaveState
	id       string
	err      error

	bodies  []SaveBody
	saved   []string // "actor author" of each save
	cancels []string
	items   []uint64
	logs    []string
}

// logged is what dzo serve wrote into its log.
func (f *fakeEditor) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.logs, "\n")
}

func (f *fakeEditor) InstanceConfig(context.Context, string) (ConfigView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view, f.err
}

func (f *fakeEditor) DefaultsConfig(context.Context) (ConfigView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.defaults, f.err
}

func (f *fakeEditor) WorkshopItem(_ context.Context, id uint64) (WorkshopItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append(f.items, id)
	return f.item, f.err
}

func (f *fakeEditor) Preview(_ context.Context, b SaveBody) (Preview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies = append(f.bodies, b)
	return f.preview, f.err
}

func (f *fakeEditor) Save(_ context.Context, b SaveBody, actor, author string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.bodies = append(f.bodies, b)
	f.saved = append(f.saved, actor+" "+author)
	return f.id, nil
}

func (f *fakeEditor) SaveState(context.Context) (SaveState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, f.err
}

func (f *fakeEditor) CancelSave(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	return f.err
}

// newEditEnv makes an API whose server can edit the site.
func newEditEnv(t *testing.T) (*env, *fakeEditor) {
	t.Helper()
	e := newEnv(t)
	f := &fakeEditor{
		view: ConfigView{Commit: "1a2b3c4", Editable: true, Mods: []ConfigEntry{}, Settings: []ConfigSetting{}},
		item: WorkshopItem{ID: 3808737783, Title: "HASHIMA", Listed: true},
		preview: Preview{Files: []FileDiff{{Path: "instances/alpha/instance.yaml", Instance: "alpha"}},
			Message: "alpha: switch off HASHIMA"},
		id: "0123456789abcdef",
	}
	e.srv.Editor = f
	e.srv.Logf = func(format string, a ...any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.logs = append(f.logs, fmt.Sprintf(format, a...))
	}
	return e, f
}

type editRoute struct{ method, path, body string }

func editRoutes() []editRoute {
	return []editRoute{
		{"GET", instanceConfigPath, ""},
		{"GET", defaultsPath, ""},
		{"GET", modsPath, ""},
		{"POST", previewPath, `{}`},
		{"POST", savePath, `{}`},
		{"GET", savePath, ""},
		{"POST", cancelSavePath, `{"id":"0123456789abcdef"}`},
	}
}

// The lists and the times are for an operator of the server; changing them is for an admin of the whole
// installation.
func TestEditRoutesOfEveryRole(t *testing.T) {
	e, f := newEditEnv(t)
	for _, role := range []Role{RoleViewer, RoleDetector} {
		for _, r := range editRoutes() {
			code, b := e.do(r.method, r.path, e.token(role, nil, false), r.body)
			assert.Equal(t, 403, code, "%s %s %s", role, r.method, r.path)
			assert.Contains(t, string(b), "lacks", "%s %s", role, r.path)
		}
	}
	for _, r := range editRoutes() {
		code, _ := e.do(r.method, r.path, "", r.body)
		assert.Equal(t, 401, code, r.path)
	}

	// An operator reads the page of a server, and nothing else.
	op := e.token(RoleOperator, nil, false)
	code, b := e.do("GET", instanceConfigPath, op, "")
	assert.Equal(t, 200, code, string(b))
	for _, r := range editRoutes()[1:] {
		code, _ = e.do(r.method, r.path, op, r.body)
		assert.Equal(t, 403, code, "%s %s", op, r.path)
	}
	// A server of the site that the page does not know.
	code, _ = e.do("GET", "/api/v1/instances/nope/config", op, "")
	assert.Equal(t, 404, code)

	// An admin of one server sees its page, and cannot edit the site.
	one := e.token(RoleAdmin, []string{"alpha"}, false)
	code, _ = e.do("GET", instanceConfigPath, one, "")
	assert.Equal(t, 200, code)
	for _, r := range editRoutes()[1:] {
		code, _ = e.do(r.method, r.path, one, r.body)
		assert.Equal(t, 403, code, "admin of alpha: %s", r.path)
	}
	assert.Empty(t, f.saved)
	assert.Empty(t, f.cancels)

	// An admin of the whole installation does it all.
	admin := e.token(RoleAdmin, nil, false)
	for _, r := range editRoutes() {
		code, b = e.do(r.method, r.path, admin, r.body)
		assert.Contains(t, []int{200, 202}, code, "%s: %s", r.path, b)
	}
	assert.Equal(t, []uint64{3808737783}, f.items)
	assert.Equal(t, []string{"0123456789abcdef"}, f.cancels)
	require.Len(t, f.saved, 1)
}

func TestNoEditorIsA503(t *testing.T) {
	e, _ := newEditEnv(t)
	e.srv.Editor = nil
	admin := e.token(RoleAdmin, nil, false)
	for _, r := range editRoutes() {
		code, b := e.do(r.method, r.path, admin, r.body)
		assert.Equal(t, 503, code, r.path)
		assert.Contains(t, string(b), "does not offer")
	}
	code, b := e.do("GET", instanceConfigPath, e.token(RoleOperator, nil, false), "")
	assert.Equal(t, 503, code, string(b), "the route of a server as well")
}

// Whoever may not edit the site reads the lists and the times, and one general sentence in place of the
// reasons: files and commits can be about other servers.
func TestConfigViewOfAnOperator(t *testing.T) {
	e, f := newEditEnv(t)
	f.view = ConfigView{
		Commit: "1a2b3c4", Editable: false, Why: []string{"the checkout of the servers has changed files: instances/beta/instance.yaml"},
		Blocked:  BlockedDirty,
		Mods:     []ConfigEntry{{Mod: "3808737783", ID: 3808737783, On: true, Name: "HASHIMA"}},
		ModsWhy:  "the list is in one line",
		Settings: []ConfigSetting{{Field: configedit.Field{Path: "updates.policy", Kind: configedit.KindPolicy}, Default: json.RawMessage(`"auto"`)}},
		Behind:   []site.Commit{{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"}},
	}
	code, b := e.do("GET", instanceConfigPath, e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, code, string(b))
	var got ConfigView
	require.NoError(t, json.Unmarshal(b, &got))
	assert.False(t, got.Editable)
	assert.Equal(t, []string{generalWhy}, got.Why)
	assert.Equal(t, BlockedDirty, got.Blocked)
	assert.Nil(t, got.Behind)
	assert.Equal(t, "the list is in one line", got.ModsWhy)
	assert.Equal(t, f.view.Mods, got.Mods)
	assert.Equal(t, f.view.Settings, got.Settings)
	assert.NotContains(t, string(b), "instances/beta")

	// An admin of the whole installation has it all.
	code, b = e.do("GET", instanceConfigPath, e.token(RoleAdmin, nil, false), "")
	require.Equal(t, 200, code)
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, f.view, got)
}

// Every error of the editor comes out as it is, with the fields of the answer that a client shows.
func TestEditErrors(t *testing.T) {
	e, f := newEditEnv(t)
	admin := e.token(RoleAdmin, nil, false)
	index := 2
	began := time.Date(2026, 12, 26, 17, 48, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		err  error
		path string
		code int
		want string
	}{
		{"a field", &EditError{Status: 400, Text: "is not a policy", Field: "updates.policy", Index: &index}, previewPath, 400,
			`{"error":"is not a policy","field":"updates.policy","index":2}`},
		{"a server that the site does not have", &EditError{Status: 404, Text: "beta is not in the site any more"},
			"/api/v1/instances/alpha/config", 404, `{"error":"beta is not in the site any more"}`},
		{"a blocked site", &EditError{Status: 409, Text: "the site cannot be saved from here: dirty", Blocked: BlockedDirty,
			Why: []string{"the checkout of the servers has changed files"}}, savePath, 409,
			`{"error":"the site cannot be saved from here: dirty","blocked":"dirty","why":["the checkout of the servers has changed files"]}`},
		{"a conflict", &EditError{Status: 409, Text: "1 of the changes cannot be made", Conflicts: []savejob.Conflict{{
			Edit:   configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "1"},
			By:     site.Commit{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"},
			Theirs: []configedit.DiffLine{{Op: "-", Text: "  - {id: 1}"}}, Yours: []configedit.DiffLine{{Op: "+", Text: "#  - {id: 1}"}},
		}}}, previewPath, 409, `{"error":"1 of the changes cannot be made","conflicts":[{"edit":{"instance":"alpha","action":"mod_off","mod":"1"},` +
			`"by":{"id":"ffeeddccbbaa99887766554433221100ffeeddcc","author":"Ann","subject":"fix"},` +
			`"theirs":[{"op":"-","text":"  - {id: 1}"}],"yours":[{"op":"+","text":"#  - {id: 1}"}]}]}`},
		{"a save that is in the way", &EditError{Status: 409, Text: "a save runs already, begun by web:76561198000000001 at 17:48",
			Save: &savejob.Record{Request: savejob.Request{ID: "0123456789abcdef", Actor: "web:76561198000000001"},
				Phase: savejob.PhaseDownloading, Began: began}}, savePath, 409,
			`{"error":"a save runs already, begun by web:76561198000000001 at 17:48","save":{"id":"0123456789abcdef",` +
				`"actor":"web:76561198000000001","phase":"downloading","began":"2026-12-26T17:48:00Z"}}`},
		{"no answer", &EditError{Status: 503, Text: "the remote did not answer"}, previewPath, 503, `{"error":"the remote did not answer"}`},
		{"nothing that the editor shaped", errors.New("savejob: /srv/site/instances/alpha: no such file"), previewPath, 500,
			`{"error":"the settings could not be changed"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.err = c.err
			code, b := e.do("POST", c.path, admin, `{}`)
			if c.path == instanceConfigPath {
				code, b = e.do("GET", c.path, e.token(RoleOperator, nil, false), "")
			}
			assert.Equal(t, c.code, code, string(b))
			assert.JSONEq(t, c.want, string(b))
		})
	}
	assert.Contains(t, f.logged(), "/srv/site/instances/alpha", "the log has the error that a caller may not see")
}

// The body of a review or a save is limited, and a field that the API does not know is refused.
func TestEditBody(t *testing.T) {
	e, _ := newEditEnv(t)
	admin := e.token(RoleAdmin, nil, false)
	big := `{"message":"` + strings.Repeat("a", 300<<10) + `"}`
	for _, path := range []string{previewPath, savePath} {
		code, b := e.do("POST", path, admin, big)
		assert.Equal(t, 400, code, path)
		assert.Contains(t, string(b), "too large", string(b))

		code, b = e.do("POST", path, admin, `{"nope":true}`)
		assert.Equal(t, 400, code, path)
		assert.Contains(t, string(b), "unknown field", string(b))

		// Just below the limit is read.
		code, _ = e.do("POST", path, admin, `{"message":"`+strings.Repeat("a", (256<<10)-100)+`"}`)
		assert.Contains(t, []int{200, 202}, code, path)
	}
}

// dzo asks Steam for a workshop item and the branch for a review: a client may do that, but not without end.
func TestEditRateLimit(t *testing.T) {
	e, _ := newEditEnv(t)
	codes := map[int]bool{}
	mods := e.token(RoleAdmin, nil, false)
	for range perTargetPerMin + 1 {
		code, _ := e.do("GET", modsPath, mods, "")
		codes[code] = true
	}
	assert.True(t, codes[429], "the workshop item is bounded")

	// The review is not bounded per target: a page asks for one at every change. Only a client that asks
	// without end reaches the limit of the actions.
	reviews := e.token(RoleAdmin, nil, false)
	codes = map[int]bool{}
	for range actionsPerMin {
		code, _ := e.do("POST", previewPath, reviews, `{}`)
		codes[code] = true
	}
	assert.False(t, codes[429], "a page asks for a review at every change")
	code, _ := e.do("POST", previewPath, reviews, `{}`)
	assert.Equal(t, 429, code)
}

// The audit log has the save and the cancel, and the review only when it is refused.
func TestEditAudit(t *testing.T) {
	e, f := newEditEnv(t)
	admin := e.token(RoleAdmin, nil, false)
	body := `{"base":"1a2b3c4","edits":[{"instance":"alpha","action":"mod_off","mod":"1"},{"action":"set","setting":"updates.policy","value":"manual"}]}`

	f.err = &EditError{Status: 409, Text: "the site cannot be saved from here: auto_push", Blocked: BlockedAutoPush}
	code, _ := e.do("POST", previewPath, admin, body)
	require.Equal(t, 409, code)
	entries := e.audited("")
	require.Len(t, entries, 1)
	assert.Equal(t, "config.preview", entries[0].Action)
	assert.Equal(t, "alpha, site defaults", entries[0].Instance)
	assert.Equal(t, "t-admin", entries[0].Actor)
	assert.Equal(t, "the site cannot be saved from here: auto_push", entries[0].Result)
	assert.False(t, entries[0].OK)

	// A review that works is not noted, and neither is a host that does not answer.
	f.err = nil
	code, _ = e.do("POST", previewPath, admin, body)
	require.Equal(t, 200, code)
	f.err = &EditError{Status: 503, Text: "the remote did not answer"}
	code, _ = e.do("POST", previewPath, admin, body)
	require.Equal(t, 503, code)
	assert.Len(t, e.audited(""), 1)

	f.err = nil
	code, b := e.do("POST", savePath, admin, body)
	require.Equal(t, 202, code, string(b))
	assert.JSONEq(t, `{"id":"0123456789abcdef"}`, string(b))
	entries = e.audited("")
	require.Len(t, entries, 2)
	assert.Equal(t, "config.save", entries[0].Action)
	assert.Equal(t, "alpha, site defaults", entries[0].Instance)
	assert.Equal(t, "save 0123456789abcdef", entries[0].Result)
	assert.True(t, entries[0].OK)

	// A save that could not begin says so.
	f.err = &EditError{Status: 409, Text: "a save runs already, begun by web:76561198000000001"}
	code, _ = e.do("POST", savePath, admin, body)
	require.Equal(t, 409, code)
	entries = e.audited("")
	require.Len(t, entries, 3)
	assert.Equal(t, "config.save", entries[0].Action)
	assert.Equal(t, "a save runs already, begun by web:76561198000000001", entries[0].Result)
	assert.False(t, entries[0].OK)

	// The cancel says which servers the save was about.
	f.err = nil
	f.state = SaveState{Record: savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef", Edits: []configedit.Edit{{Instance: "beta", Action: configedit.ModOff, Mod: "2"}}},
		Phase:   savejob.PhaseCancelled}, Running: false}
	code, b = e.do("POST", cancelSavePath, admin, `{"id":"0123456789abcdef"}`)
	require.Equal(t, 200, code, string(b))
	var st SaveState
	require.NoError(t, json.Unmarshal(b, &st))
	assert.Equal(t, savejob.PhaseCancelled, st.Phase)
	assert.False(t, st.Running)
	entries = e.audited("")
	require.Len(t, entries, 4)
	assert.Equal(t, "config.save_cancel", entries[0].Action)
	assert.Equal(t, "beta", entries[0].Instance)
	assert.Equal(t, "cancelled", entries[0].Result)
	assert.True(t, entries[0].OK)

	// A cancel that is too late names the servers of the record that is in the way.
	f.err = &EditError{Status: 409, Text: "it is too late to cancel", Save: &savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef", Edits: []configedit.Edit{{Instance: "beta"}}}, Phase: savejob.PhasePushing}}
	code, _ = e.do("POST", cancelSavePath, admin, `{"id":"0123456789abcdef"}`)
	require.Equal(t, 409, code)
	entries = e.audited("")
	require.Len(t, entries, 5)
	assert.Equal(t, "config.save_cancel", entries[0].Action)
	assert.Equal(t, "beta", entries[0].Instance)
	assert.Equal(t, "it is too late to cancel", entries[0].Result)
	assert.False(t, entries[0].OK)
}

// The commit of a save says the name of the person, else that of the token: never the Steam ID.
func TestSaveAuthor(t *testing.T) {
	w := newWebEnv(t)
	f := &fakeEditor{id: "0123456789abcdef"}
	w.srv.Editor = f
	tok := w.webToken(RoleAdmin)
	person := w.login(steamA, g("*", RoleAdmin))
	code, b := w.as("POST", savePath, tok, person, `{}`)
	require.Equal(t, 202, code, string(b))
	require.Len(t, f.saved, 1)
	assert.Equal(t, "web:"+steamA+" P1", f.saved[0], "the person's name, not the Steam ID")

	// A plain token has no person behind it.
	e, g2 := newEditEnv(t)
	code, _ = e.do("POST", savePath, e.token(RoleAdmin, nil, false), `{}`)
	require.Equal(t, 202, code)
	require.Len(t, g2.saved, 1)
	assert.Equal(t, "t-admin t-admin", g2.saved[0])
}

func TestSaveStateJSON(t *testing.T) {
	st := SaveState{Record: savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef", Actor: "web:76561198000000001", Message: "alpha: switch off HASHIMA",
			Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "1"}}},
		Phase: savejob.PhaseDownloading, Commit: "1a2b3c4",
		Download: &savejob.Download{Mod: "3808737783", Title: "HASHIMA", Done: 1, Total: 3, Waiting: true},
	}, Running: true}
	b, err := json.Marshal(st)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"running":true`)
	assert.Contains(t, string(b), `"phase":"downloading"`)
	assert.Contains(t, string(b), `"download":{"mod":"3808737783"`)
	assert.Equal(t, st, roundTrip(t, st))

	none := SaveState{}
	b, err = json.Marshal(none)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"running":false`)
}
