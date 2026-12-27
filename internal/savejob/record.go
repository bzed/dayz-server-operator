// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package savejob runs one save of the web interface: the record of its progress below
// paths.db, and the work that turns the edited lines into a commit on the branch and
// onto the servers.
package savejob

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// Phase is how far a save is. A save in one of the last three has ended.
type Phase string

// The phases of a save, in their order.
const (
	PhaseFetching    Phase = "fetching"
	PhaseDownloading Phase = "downloading"
	PhaseChecking    Phase = "checking"
	PhasePushing     Phase = "pushing"
	PhaseApplying    Phase = "applying"
	PhaseDone        Phase = "done"
	PhaseFailed      Phase = "failed"
	PhaseCancelled   Phase = "cancelled"
)

// Request is what a save is asked to do. It is a file, never a command line: the message
// and the name are untrusted text.
type Request struct {
	ID      string            `json:"id"`
	Actor   string            `json:"actor,omitempty"`
	Author  string            `json:"author,omitempty"` // the name that the commit says
	Message string            `json:"message,omitempty"`
	Base    string            `json:"base,omitempty"`  // the commit that the page was made from
	Edits   []configedit.Edit `json:"edits,omitempty"` // none: fetch the branch and apply it
}

// Download is the mod that a save installs, with how far it is. Waiting means that it
// waits for another download of Steam.
type Download struct {
	Mod     string `json:"mod"`
	Title   string `json:"title,omitempty"`
	Done    int    `json:"done,omitempty"`
	Total   int    `json:"total,omitempty"`
	Waiting bool   `json:"waiting,omitempty"`
}

// Record is the state of the last save; it is written at every change of phase.
type Record struct {
	Request
	Phase    Phase     `json:"phase"`
	Began    time.Time `json:"began,omitzero"`
	Updated  time.Time `json:"updated,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	Download *Download `json:"download,omitempty"`
	Round    int       `json:"round,omitempty"`  // the second or third try on a branch that moved
	Commit   string    `json:"commit,omitempty"` // in the clone before the push, on the branch after it
	Pushed   bool      `json:"pushed,omitempty"`
	// Along are the commits of others that came with this save without having been seen.
	Along    []site.Commit `json:"along,omitempty"`
	Conflict []Conflict    `json:"conflict,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
	Error    string        `json:"error,omitempty"`
	Audited  bool          `json:"audited,omitempty"`
}

// Conflict is one edit that somebody else changed in the meantime: the person has to make
// it again on top of the newest commit.
type Conflict struct {
	Edit   configedit.Edit       `json:"edit"`
	By     site.Commit           `json:"by,omitzero"`      // the newest commit that changed the file
	Theirs []configedit.DiffLine `json:"theirs,omitempty"` // the lines of the file in the newest commit
	Yours  []configedit.DiffLine `json:"yours,omitempty"`  // the lines that this save writes
}

// Final reports whether the save has ended.
func (r Record) Final() bool {
	switch r.Phase {
	case PhaseDone, PhaseFailed, PhaseCancelled:
		return true
	}
	return false
}

// Stuck reports whether the save failed after its push: the change is in git, not on the
// servers yet.
func (r Record) Stuck() bool { return r.Phase == PhaseFailed && r.Pushed }

// The limits of a record. A record is read with a limit of 1 MiB, and the texts in it come
// from outside: from git, from Steam and from the site.
const (
	maxText     = 4 << 10
	maxAlong    = 50
	maxFiles    = 20
	maxLines    = 100
	maxWarnings = 50
)

// bounded is the record as far as it is written: the texts and the lists are cut, so that
// a broken file or a busy branch cannot make the record unreadable.
func (r Record) bounded() Record {
	r.Error = cutText(r.Error)
	r.Warnings = r.Warnings[:min(len(r.Warnings), maxWarnings)]
	r.Warnings = slices.Clone(r.Warnings)
	for i := range r.Warnings {
		r.Warnings[i] = cutText(r.Warnings[i])
	}
	r.Along = slices.Clone(r.Along[:min(len(r.Along), maxAlong)])
	for i := range r.Along {
		r.Along[i].Files = slices.Clone(r.Along[i].Files[:min(len(r.Along[i].Files), maxFiles)])
	}
	r.Conflict = slices.Clone(r.Conflict)
	for i := range r.Conflict {
		r.Conflict[i].Theirs = lines(r.Conflict[i].Theirs)
		r.Conflict[i].Yours = lines(r.Conflict[i].Yours)
	}
	return r
}

// maxRecord is the largest record that Save writes: a record is read with a limit of
// 1 MiB, and a save with many conflicts could hold more than that.
const maxRecord = 512 << 10

// written is the record as Save writes it: bounded, and small enough that Load reads it
// again. What is dropped goes from the end: the conflicts first, then the warnings, then
// the commits of others.
func (r Record) written() Record {
	r = r.bounded()
	for {
		data, err := json.Marshal(r)
		if err != nil || len(data) <= maxRecord {
			return r
		}
		switch {
		case len(r.Conflict) > 1:
			r.Conflict = r.Conflict[:len(r.Conflict)/2]
		case len(r.Conflict) == 1:
			c := r.Conflict[0]
			c.Theirs = c.Theirs[:len(c.Theirs)/2]
			c.Yours = c.Yours[:len(c.Yours)/2]
			if len(c.Theirs) == 0 && len(c.Yours) == 0 {
				r.Conflict = nil
				continue
			}
			r.Conflict[0] = c
		case len(r.Warnings) > 0:
			r.Warnings = r.Warnings[:len(r.Warnings)/2]
		case len(r.Along) > 0:
			r.Along = r.Along[:len(r.Along)/2]
		default:
			return r
		}
	}
}

// cutText keeps a text below the limit of a record, at a border between two characters.
func cutText(s string) string {
	if len(s) <= maxText {
		return s
	}
	return strings.ToValidUTF8(s[:maxText], "")
}

// lines is the lines of one side of a conflict, cut.
func lines(ls []configedit.DiffLine) []configedit.DiffLine {
	out := slices.Clone(ls[:min(len(ls), maxLines)])
	for i := range out {
		out[i].Text = cutText(out[i].Text)
	}
	return out
}
