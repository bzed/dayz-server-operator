// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package apiclient

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// The calls below that change something answer when the job is launched, not when it has ended. If the result
// is Pending, or the error is not an *Error (the API was not reached, or did not answer in time), or it is a
// Foreign one with a status of 500 or more, the outcome is open: the state of the server says what happens.

// Restart restarts a server after a countdown.
func (c *Client) Restart(ctx context.Context, name string, b api.CountdownBody) (out api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, inst(name)+"/restart", b, http.StatusAccepted, &out)
}

// Stop stops a server after a countdown and puts it into maintenance.
func (c *Client) Stop(ctx context.Context, name string, b api.CountdownBody) (out api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, inst(name)+"/stop", b, http.StatusAccepted, &out)
}

// Start starts a server that is down, which ends its maintenance.
func (c *Client) Start(ctx context.Context, name string) (out api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, inst(name)+"/start", nil, http.StatusAccepted, &out)
}

// CancelJob ends the countdown of the job with this id.
func (c *Client) CancelJob(ctx context.Context, name, id string) (out api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, inst(name)+"/job/cancel", api.CancelBody{ID: id}, http.StatusAccepted, &out)
}

// SetStartAfterReboot changes whether a server in maintenance starts again after a reboot of the host, and
// returns its new state.
func (c *Client) SetStartAfterReboot(ctx context.Context, name string, v bool) (out jobs.State, err error) {
	return out, c.send(ctx, http.MethodPut, inst(name)+"/maintenance", api.MaintenanceBody{StartAfterReboot: &v}, http.StatusOK, &out)
}

// Restarts returns the last restarts, stops and starts of a server, newest first.
func (c *Client) Restarts(ctx context.Context, name string, limit int) (out []jobs.Entry, err error) {
	return out, c.get(ctx, fmt.Sprintf("%s/restarts?limit=%d", inst(name), limit), &out)
}

// StopAll stops every server of the installation at the same time; there is one result for each.
func (c *Client) StopAll(ctx context.Context, b api.CountdownBody) (out []api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, "/api/v1/instances/stop", b, http.StatusOK, &out)
}

// StartAll starts every server that does not run, one after another; there is one result for each of them.
func (c *Client) StartAll(ctx context.Context) (out []api.JobResult, err error) {
	return out, c.send(ctx, http.MethodPost, "/api/v1/instances/start", nil, http.StatusOK, &out)
}

// ConfigState says whether the configuration was changed since it was applied, and what came of the last apply.
func (c *Client) ConfigState(ctx context.Context) (out api.ConfigState, err error) {
	return out, c.get(ctx, "/api/v1/config/state", &out)
}

// ApplyConfig begins to apply the configuration. What comes of it is in the ConfigState later.
func (c *Client) ApplyConfig(ctx context.Context) error {
	var out struct{}
	return c.send(ctx, http.MethodPost, "/api/v1/config/apply", nil, http.StatusAccepted, &out)
}
