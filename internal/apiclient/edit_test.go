// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package apiclient_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// editor answers the routes of the configuration of the API as the test says.
type editor struct {
	view     api.ConfigView
	defaults api.ConfigView
	item     api.WorkshopItem
	preview  api.Preview
	state    api.SaveState
	id       string
	err      error

	bodies  []api.SaveBody
	authors []string
	cancels []string
}

func (e *editor) InstanceConfig(context.Context, string) (api.ConfigView, error) {
	return e.view, e.err
}

func (e *editor) DefaultsConfig(context.Context) (api.ConfigView, error) { return e.defaults, e.err }

func (e *editor) WorkshopItem(context.Context, uint64) (api.WorkshopItem, error) {
	return e.item, e.err
}

func (e *editor) Preview(_ context.Context, b api.SaveBody) (api.Preview, error) {
	e.bodies = append(e.bodies, b)
	return e.preview, e.err
}

func (e *editor) Save(_ context.Context, b api.SaveBody, _, author string) (string, error) {
	if e.err != nil {
		return "", e.err
	}
	e.bodies = append(e.bodies, b)
	e.authors = append(e.authors, author)
	return e.id, nil
}

func (e *editor) SaveState(context.Context) (api.SaveState, error) { return e.state, e.err }

func (e *editor) CancelSave(_ context.Context, id string) error {
	e.cancels = append(e.cancels, id)
	return e.err
}

// sameFields are the fields of an error that a client and a server share.
func sameFields(t *testing.T, err error) api.EditError {
	t.Helper()
	var e *api.EditError
	require.ErrorAs(t, err, &e)
	return *e
}

func TestEditReads(t *testing.T) {
	c, _, srv := setup(t)
	ctx := t.Context()
	ed := &editor{
		view: api.ConfigView{Commit: "1a2b3c4", Editable: true, Mods: []api.ConfigEntry{{Mod: "1", ID: 1, On: true, Name: "One"}},
			Settings: []api.ConfigSetting{{Field: configedit.Field{Path: "updates.policy", Kind: configedit.KindPolicy},
				Default: json.RawMessage(`"auto"`)}},
			ModsWhy: "one line", Servers: []string{"alpha"}},
		defaults: api.ConfigView{Commit: "1a2b3c4", Servers: []string{"alpha"}},
		item:     api.WorkshopItem{ID: 3808737783, Title: "HASHIMA", Size: 1234, Updated: time.Unix(1e9, 0).UTC(), Listed: true},
		preview:  api.Preview{Files: []api.FileDiff{{Path: "instances/alpha/instance.yaml", Instance: "alpha"}}, Message: "alpha: switch off One"},
		state: api.SaveState{Record: savejob.Record{Request: savejob.Request{ID: "0123456789abcdef", Actor: "admin:alice"},
			Phase: savejob.PhaseFetching}, Running: true},
	}
	srv.Editor = ed

	view, err := c.InstanceConfig(ctx, "alpha")
	require.NoError(t, err)
	assert.Equal(t, ed.view, view)
	defaults, err := c.DefaultsConfig(ctx)
	require.NoError(t, err)
	assert.Equal(t, ed.defaults, defaults)
	item, err := c.WorkshopItem(ctx, 3808737783)
	require.NoError(t, err)
	assert.Equal(t, ed.item, item)
	body := api.SaveBody{Base: "1a2b3c4", Message: "alpha: switch off One",
		Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "1"}}}
	preview, err := c.Preview(ctx, body)
	require.NoError(t, err)
	assert.Equal(t, ed.preview, preview)
	state, err := c.SaveState(ctx)
	require.NoError(t, err)
	assert.Equal(t, ed.state, state)
	assert.Equal(t, body, ed.bodies[0], "the body went as it was")
}

func TestEditSaveAndCancel(t *testing.T) {
	c, _, srv := setup(t)
	ctx := t.Context()
	ed := &editor{id: "0123456789abcdef", state: api.SaveState{Record: savejob.Record{
		Request: savejob.Request{ID: "0123456789abcdef"}, Phase: savejob.PhaseCancelled}}}
	srv.Editor = ed

	b := api.SaveBody{Base: "1a2b3c4", Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "1"}}, Message: "alpha: off"}
	id, err := c.Save(ctx, b)
	require.NoError(t, err)
	assert.Equal(t, "0123456789abcdef", id)
	require.Len(t, ed.bodies, 1)
	assert.Equal(t, b, ed.bodies[0])
	assert.Equal(t, []string{"alice"}, ed.authors, "the person that the delegate token acts for")

	state, err := c.CancelSave(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, []string{id}, ed.cancels)
	assert.Equal(t, savejob.PhaseCancelled, state.Phase)
}

// The client gives back the same error with the same fields that the server had.
func TestEditErrors(t *testing.T) {
	c, _, srv := setup(t)
	ctx := t.Context()
	index := 2
	for _, want := range []api.EditError{
		{Status: 400, Text: "is not a policy", Field: "updates.policy", Index: &index},
		{Status: 404, Text: "beta is not in the site any more"},
		{Status: 409, Text: "the site cannot be saved from here", Blocked: api.BlockedDirty, Why: []string{"changed files: a.yaml"}},
		{Status: 409, Text: "1 of the changes cannot be made", Conflicts: []savejob.Conflict{{
			Edit:   configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "1"},
			By:     site.Commit{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"},
			Theirs: []configedit.DiffLine{{Op: "-", Text: "  - {id: 1}"}},
			Yours:  []configedit.DiffLine{{Op: "+", Text: "#  - {id: 1}"}},
		}}},
		{Status: 409, Text: "a save runs already, begun by web:76561198000000001", Save: &savejob.Record{
			Request: savejob.Request{ID: "0123456789abcdef", Actor: "web:76561198000000001"}, Phase: savejob.PhaseDownloading,
			Began: time.Date(2026, 12, 26, 17, 48, 0, 0, time.UTC)}},
		{Status: 503, Text: "the remote did not answer"},
	} {
		t.Run(want.Text, func(t *testing.T) {
			srv.Editor = &editor{err: &want}
			_, err := c.InstanceConfig(ctx, "alpha")
			got := sameFields(t, err)
			assert.Equal(t, want, got, "the same error, with the same fields")
			assert.Equal(t, want.Status, got.Status)
		})
	}
}
