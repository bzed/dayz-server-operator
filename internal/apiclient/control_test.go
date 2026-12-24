// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package apiclient_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// fakeControl knows one server, which is down after its first stop.
type fakeControl struct {
	down     bool
	mark     bool
	requests []jobs.Request
}

func (f *fakeControl) Launch(_ context.Context, r jobs.Request) (string, error) {
	f.requests = append(f.requests, r)
	f.down = r.Kind == jobs.KindStop
	return "id-" + string(r.Kind), nil
}

func (f *fakeControl) Cancel(_ context.Context, _, id, _ string) (jobs.Record, error) {
	if id != "id-restart" {
		return jobs.Record{}, jobs.ErrStaleJob
	}
	return jobs.Record{Request: jobs.Request{ID: id}}, nil
}

func (f *fakeControl) SetStartAfterReboot(_ context.Context, _ string, v bool) error {
	f.mark = v
	return nil
}

func (f *fakeControl) NotLaunched(jobs.Request, string) error { return nil }

func (f *fakeControl) History(_ string, limit int) ([]jobs.Entry, error) {
	return make([]jobs.Entry, limit), nil
}

func (f *fakeControl) State(context.Context, string) (jobs.State, error) {
	s := jobs.State{Server: "active", Announce: jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2}}
	if f.down {
		s.Server, s.Maintenance = "inactive", &jobs.Mark{StartAfterReboot: f.mark}
	}
	return s, nil
}

func TestControlRoundTrip(t *testing.T) {
	c, _, srv := setup(t)
	f := &fakeControl{}
	srv.Control = f
	t.Cleanup(srv.Close)
	ctx := t.Context()
	three, no := 3, false
	bye := `${HOME} <b>"%n`

	res, err := c.Restart(ctx, "alpha", api.CountdownBody{Minutes: &three, Text: &bye})
	require.NoError(t, err)
	assert.Equal(t, api.JobResult{Instance: "alpha", JobID: "id-restart"}, res)
	assert.Equal(t, jobs.Timeline{Minutes: 3, Lock: 3, Kick: 2, Text: bye}, f.requests[0].Timeline)
	assert.Equal(t, "web", f.requests[0].Source)

	res, err = c.CancelJob(ctx, "alpha", "id-restart")
	require.NoError(t, err)
	assert.Equal(t, "id-restart", res.JobID)
	_, err = c.CancelJob(ctx, "alpha", "older")
	var ae *apiclient.Error
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, apiclient.Error{Status: 409, Message: "this countdown is over"}, *ae)

	_, err = c.Start(ctx, "alpha")
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, 409, ae.Status)

	res, err = c.Stop(ctx, "alpha", api.CountdownBody{Now: true, StartAfterReboot: &no})
	require.NoError(t, err)
	assert.Equal(t, "id-stop", res.JobID)
	assert.False(t, f.requests[1].StartAfterReboot)

	st, err := c.SetStartAfterReboot(ctx, "alpha", true)
	require.NoError(t, err)
	require.NotNil(t, st.Maintenance)
	assert.True(t, st.Maintenance.StartAfterReboot)

	all, err := c.StartAll(ctx)
	require.NoError(t, err)
	assert.Equal(t, []api.JobResult{{Instance: "alpha", JobID: "id-start"}}, all)
	all, err = c.StopAll(ctx, api.CountdownBody{})
	require.NoError(t, err)
	assert.Equal(t, []api.JobResult{{Instance: "alpha", JobID: "id-stop"}}, all)
	assert.Equal(t, 30, f.requests[3].Minutes)
	assert.True(t, f.requests[3].StartAfterReboot)

	h, err := c.Restarts(ctx, "alpha", 7)
	require.NoError(t, err)
	assert.Len(t, h, 7)
	_, err = c.Restarts(ctx, "nope", 7)
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, 404, ae.Status)
}
