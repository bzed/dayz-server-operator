// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// maxChanged is how many changed files an answer lists.
const maxChanged = 200

// configError stands for the errors that a reader may not see.
const configError = "the configuration has an error, ask an admin"

// ErrApplying is the error of Control.Apply while the configuration is being applied.
var ErrApplying = errors.New("the configuration is being applied already")

// ConfigError is why a configuration does not load, so that it cannot be applied.
type ConfigError struct{ Text string }

func (e *ConfigError) Error() string { return "the configuration has an error: " + e.Text }

// ConfigState says whether the configuration was changed since it was applied.
type ConfigState struct {
	// Changed are the site files that differ from the ones that dzo serve has loaded, and the unit files that
	// a sync would write or remove, sorted.
	Changed []string `json:"changed"`
	// More means that there are others: the reader may not see them, or they are too many.
	More bool `json:"more,omitempty"`
	// Error is why the site does not load.
	Error    string       `json:"error,omitempty"`
	Applying bool         `json:"applying,omitempty"`
	Last     *ApplyResult `json:"last,omitempty"`
	// Announce is the countdown of the site defaults, for a stop of all servers.
	Announce jobs.Timeline `json:"announce"`

	// Files and Errors are Changed and Error in parts, for a reader who may not see all servers.
	Files  []Scoped `json:"-"`
	Errors []Scoped `json:"-"`
}

// Scoped is a text that is about one server, or with "" about the installation or several servers.
type Scoped struct {
	Instance string `json:"instance,omitempty"`
	Text     string `json:"text"`
}

// ApplyResult is what came of the last apply.
type ApplyResult struct {
	Time   time.Time `json:"time"`
	OK     bool      `json:"ok"`
	Output string    `json:"output,omitempty"` // the end of it
	Actor  string    `json:"actor,omitempty"`
}

// configAs is the state as somebody may see it. Who does not see all servers gets the files and errors of
// their servers, and learns of the others only that there are some. As in a status, errors, texts and actors are
// for operators; those of the whole installation for operators of all servers.
func configAs(s ConfigState, who Principal) ConfigState {
	changed := s.Changed
	if !who.CanAll(PermView) {
		changed = nil
		for _, f := range s.Files {
			if f.Instance != "" && who.Can(f.Instance, PermView) {
				changed = append(changed, f.Text)
			}
		}
	}
	changed = changed[:min(len(changed), maxChanged)]
	s.More = s.More || len(changed) < max(len(s.Changed), len(s.Files))
	s.Changed = append([]string{}, changed...) // never null
	if who.RoleOn("*").Rank() >= RoleOperator.Rank() {
		return s
	}
	if s.Error != "" {
		var texts []string
		for _, e := range s.Errors {
			if e.Instance != "" && who.RoleOn(e.Instance).Rank() >= RoleOperator.Rank() {
				texts = append(texts, e.Text)
			}
		}
		if len(texts) == 0 || len(texts) < len(s.Errors) {
			texts = append(texts, configError)
		}
		s.Error = strings.Join(texts, "\n")
	}
	s.Announce.Text = ""
	if s.Last != nil {
		last := ApplyResult{Time: s.Last.Time, OK: s.Last.OK}
		if s.Last.Actor != "" {
			last.Actor = jobs.AnAdmin
		}
		s.Last = &last
	}
	return s
}

func (s *Server) configState(w http.ResponseWriter, r *http.Request, c *call, ctl Control, _ <-chan time.Time) {
	ctx, cancel := context.WithTimeout(r.Context(), maxWait) // the next request goes on with the look
	defer cancel()
	st, err := ctl.ConfigState(ctx)
	if err != nil {
		code, text := controlError(err, c.who.RoleOn("*"))
		fail(w, code, "%s", text)
		return
	}
	st = configAs(st, c.who)
	if st.Last != nil {
		last := *st.Last // the state of Control stays
		last.Actor = s.namesIn(ctx).of(last.Actor)
		st.Last = &last
	}
	writeJSON(w, http.StatusOK, st)
}

// applyConfig begins to apply the configuration. What comes of it is in the state later.
func (s *Server) applyConfig(w http.ResponseWriter, r *http.Request, c *call, ctl Control, answer <-chan time.Time) {
	if !noBody(w, r) {
		return
	}
	e := admin.AuditEntry{Actor: c.actor, Source: c.src, Client: c.client, Action: PermConfigApply}
	if err := s.limited(c, "*config"); err != nil {
		s.deny(w, r, e, RoleAdmin, err)
		return
	}
	o := s.carryOut(r.Context(), answer, []deed{{entry: e, do: func(ctx context.Context) (string, error) {
		return "", ctl.Apply(ctx, c.actor)
	}}})[0]
	if o.err != nil {
		code, text := controlError(o.err, RoleAdmin)
		fail(w, code, "%s", text)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Applying bool `json:"applying"`
	}{true})
}
