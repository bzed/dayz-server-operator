// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	historyKept = 200
	maxError    = 4096 // bytes of the error text of an entry, so the file stays readable
)

// EndedByShutdown is the EndedBy of a job that a shutdown of the host cancelled.
const EndedByShutdown = "system shutdown"

// Entry is one finished restart, stop or start in the history of a server.
type Entry struct {
	ID     string    `json:"id,omitempty"`
	Time   time.Time `json:"time,omitzero"`
	Kind   Kind      `json:"kind"`
	Reason Reason    `json:"reason"`
	Mods   []string  `json:"mods,omitempty"`
	Build  string    `json:"build,omitempty"`
	Actor  string    `json:"actor,omitempty"`
	Source string    `json:"source,omitempty"`
	Result Phase     `json:"result"`
	Error  string    `json:"error,omitempty"`
	// Note is what the job says about a step that went wrong without ending it, see Steps.Note.
	Note    string `json:"note,omitempty"`
	EndedBy string `json:"ended_by,omitempty"`
	Seconds int    `json:"seconds,omitempty"`
}

// readHistory returns the entries of a history file, oldest first. A broken line is skipped.
func (s Store) readHistory(rel string) ([]Entry, error) {
	data, _, err := s.read(rel)
	if err != nil {
		return nil, err
	}
	var h []Entry
	for line := range bytes.Lines(data) {
		var e Entry
		if json.Unmarshal(line, &e) == nil {
			h = append(h, e)
		}
	}
	return h, nil
}

// Append adds an entry to the history of a server, which keeps the newest 200.
func (s Store) Append(name string, e Entry) error {
	rel, err := serverFile(restartsDir, name, historySuffix)
	if err != nil {
		return err
	}
	if len(e.Error) > maxError {
		e.Error = strings.ToValidUTF8(e.Error[:maxError], "")
	}
	unlock, err := s.flock(rel)
	if err != nil {
		return err
	}
	defer unlock()
	h, err := s.readHistory(rel)
	if err != nil {
		return err
	}
	h = append(h, e)
	h = h[max(0, len(h)-historyKept):]
	var out bytes.Buffer
	enc := json.NewEncoder(&out) // one entry per line
	for _, e := range h {
		if err := enc.Encode(e); err != nil {
			return fmt.Errorf("jobs: %s: %w", rel, err)
		}
	}
	return s.write(rel, out.Bytes())
}

// History returns the last entries of a server, newest first, at most limit of them (all of them
// if limit <= 0).
func (s Store) History(name string, limit int) ([]Entry, error) {
	rel, err := serverFile(restartsDir, name, historySuffix)
	if err != nil {
		return nil, err
	}
	h, err := s.readHistory(rel)
	if err != nil {
		return nil, err
	}
	slices.Reverse(h)
	if limit > 0 && len(h) > limit {
		h = h[:limit]
	}
	return h, nil
}

// Held reports whether the update check must not restart a server, and why. h is its history,
// newest first. A cancelled countdown, or a failed update restart, holds the server until a
// restart or start through dzo has run; a crash, a reboot and a stop do not end the hold. A
// countdown that a shutdown of the host cancelled does not count at all.
func Held(h []Entry) (held bool, why string) {
	for _, e := range h {
		switch {
		case e.Result == PhaseCancelled && e.EndedBy == EndedByShutdown:
			continue
		case e.Result == PhaseCancelled:
			return true, fmt.Sprintf("a %s was cancelled", e.Kind)
		case e.Result == PhaseFailed && e.Reason == ReasonUpdate:
			return true, "an update restart failed"
		case e.Result == PhaseDone && e.Kind != KindStop && e.Reason != ReasonCrash && e.Reason != ReasonReboot:
			return false, ""
		}
	}
	return false, ""
}

// LastRestart is the time of the newest restart or start that was done, whatever its reason; zero
// if there is none. h is newest first.
func LastRestart(h []Entry) time.Time {
	for _, e := range h {
		if e.Result == PhaseDone && e.Kind != KindStop {
			return e.Time
		}
	}
	return time.Time{}
}
