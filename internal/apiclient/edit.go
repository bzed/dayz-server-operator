// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package apiclient

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bzed/dayz-server-operator/internal/api"
)

// The calls of the configuration of the site. Each one that the API refuses gives back an *api.EditError with
// the fields that the server had; every other failure is an *Error or no answer of the API at all.

// InstanceConfig is the mods and times of a server, and whether they can be changed here.
func (c *Client) InstanceConfig(ctx context.Context, name string) (out api.ConfigView, err error) {
	return out, c.editGet(ctx, inst(name)+"/config", &out)
}

// DefaultsConfig is the same page for the site defaults.
func (c *Client) DefaultsConfig(ctx context.Context) (out api.ConfigView, err error) {
	return out, c.editGet(ctx, "/api/v1/config/defaults", &out)
}

// WorkshopItem is title, size and time of a workshop item, before it is added to a server.
func (c *Client) WorkshopItem(ctx context.Context, id uint64) (out api.WorkshopItem, err error) {
	return out, c.editGet(ctx, "/api/v1/config/mods/"+strconv.FormatUint(id, 10), &out)
}

// Preview is what a save would do, before anything is written.
func (c *Client) Preview(ctx context.Context, b api.SaveBody) (out api.Preview, err error) {
	return out, c.editSend(ctx, http.MethodPost, "/api/v1/config/preview", b, http.StatusOK, &out)
}

// Save starts a save and answers its id. Its record says how far it is (SaveState).
func (c *Client) Save(ctx context.Context, b api.SaveBody) (id string, err error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := c.editSend(ctx, http.MethodPost, "/api/v1/config/save", b, http.StatusAccepted, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// SaveState is the record of the current or the last save, and whether its service runs.
func (c *Client) SaveState(ctx context.Context) (out api.SaveState, err error) {
	return out, c.editGet(ctx, "/api/v1/config/save", &out)
}

// CancelSave ends the save with this id, and answers the state that it leaves.
func (c *Client) CancelSave(ctx context.Context, id string) (out api.SaveState, err error) {
	return out, c.editSend(ctx, http.MethodPost, "/api/v1/config/save/cancel", api.CancelBody{ID: id}, http.StatusOK, &out)
}

// editGet reads an answer of the routes of the configuration.
func (c *Client) editGet(ctx context.Context, path string, out any) error {
	return c.editSend(ctx, http.MethodGet, path, nil, http.StatusOK, out)
}

// editSend is one request of the routes of the configuration, which answers with the status that want names.
func (c *Client) editSend(ctx context.Context, method, path string, body any, want int, out any) error {
	status, b, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	if status != want {
		return editErr(status, b)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// editErr is the error of a refused route of the configuration: the same type and the same fields that the
// server had, with the status of its answer.
func editErr(status int, b []byte) error {
	var e api.EditError
	if json.Unmarshal(b, &e) != nil || e.Text == "" {
		return apiErr(status, b) // something in between answered, as a reverse proxy does
	}
	e.Status = status
	return &e
}
