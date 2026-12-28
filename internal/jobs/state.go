// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// State is what a client sees of the restarts of a server. Whatever is not known is left out or marked as
// unknown.
type State struct {
	// Server is the ActiveState of its unit, or instance.StateQueued; "" when unknown.
	Server string `json:"server"`
	// Job is the running job, or the last one if it failed or was interrupted.
	Job *Record `json:"job,omitempty"`
	// Next is the next scheduled restart; without NextUnknown nil means that there is none.
	Next        *time.Time `json:"next,omitempty"`
	NextUnknown bool       `json:"next_unknown,omitempty"`
	// Waiting are the mods that the next restart updates; empty without WaitingUnknown means that none waits.
	Waiting        []string `json:"waiting,omitempty"`
	WaitingUnknown bool     `json:"waiting_unknown,omitempty"`
	// WaitingAt is the scheduled restart that installs them.
	WaitingAt *time.Time `json:"waiting_at,omitempty"`
	// WaitingWhy is why the update check does not restart the server for them.
	WaitingWhy  string `json:"waiting_why,omitempty"`
	Maintenance *Mark  `json:"maintenance,omitempty"`
	// Last is the newest entry of the history; without LastUnknown nil means that there is none.
	Last        *Entry `json:"last,omitempty"`
	LastUnknown bool   `json:"last_unknown,omitempty"`
	// Announce is the countdown that a restart of the server has by default. It is empty with
	// AnnounceUnknown, which does not mean a restart at once.
	Announce        Timeline `json:"announce"`
	AnnounceUnknown bool     `json:"announce_unknown,omitempty"`
}

// AnAdmin stands for a name that the reader may not see.
const AnAdmin = "an admin"

// NextStart is when the server starts next, which is when a configuration that is saved now counts. While a
// restart counts down, that is the time it goes down and starts again. The zero time means that no start has a
// time to name: a job that stops the server, a job that has begun to stop it or to start it, or a server in
// maintenance.
func (s State) NextStart() time.Time {
	if j := s.Job; j != nil && !j.Final() {
		if j.Kind == KindStop {
			return time.Time{} // it ends in maintenance
		}
		if !j.CountingDown() || j.DownAt.IsZero() {
			return time.Time{} // it stops the server, or starts it, now
		}
		return j.DownAt
	}
	if s.Maintenance != nil || s.Next == nil {
		return time.Time{}
	}
	return *s.Next
}

// Shown is the record without the bookkeeping of the job, which clients have no use for.
func (r Record) Shown() Record {
	return Record{
		Request: Request{
			ID: r.ID, Instance: r.Instance, Kind: r.Kind, Reason: r.Reason, Mods: r.Mods, Build: r.Build, PrevBuild: r.PrevBuild,
			Actor: r.Actor, Source: r.Source, Timeline: r.Timeline,
		},
		Began: r.Began, LockAt: r.LockAt, KickAt: r.KickAt, DownAt: r.DownAt, Phase: r.Phase, Queued: r.Queued,
		Installed: r.Installed, Note: r.Note, Error: r.Error, EndedBy: r.EndedBy, Updated: r.Updated,
	}
}

// WithoutActors is the state for a reader who may not know which admin did something.
func (s State) WithoutActors() State {
	var names []string
	s = s.WithActors(func(name string) string {
		if name == EndedByShutdown {
			return name
		}
		names = append(names, name)
		return AnAdmin
	})
	// One name can be a part of another.
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	var pairs []string
	for _, n := range names {
		pairs = append(pairs, n, AnAdmin)
	}
	texts := strings.NewReplacer(pairs...)
	s.WaitingWhy = texts.Replace(s.WaitingWhy)
	if s.Job != nil {
		s.Job.Note, s.Job.Error = texts.Replace(s.Job.Note), texts.Replace(s.Job.Error)
	}
	if s.Last != nil {
		s.Last.Error = texts.Replace(s.Last.Error)
		s.Last.Note = texts.Replace(s.Last.Note)
	}
	return s
}

// WithActors is the state with what call says for everybody who did something.
func (s State) WithActors(call func(name string) string) State {
	s = s.clone()
	set := func(names ...*string) {
		for _, n := range names {
			if *n != "" {
				*n = call(*n)
			}
		}
	}
	if s.Job != nil {
		set(&s.Job.Actor, &s.Job.EndedBy)
	}
	if s.Maintenance != nil {
		set(&s.Maintenance.By)
	}
	if s.Last != nil {
		set(&s.Last.Actor, &s.Last.EndedBy)
	}
	return s
}

// WithoutDetails is the state without the messages to the players, and without errors and notes, which can
// name paths of the host. The phase still says that a job failed.
func (s State) WithoutDetails() State {
	s = s.clone()
	s.Announce.Text = ""
	if s.Job != nil {
		s.Job.Text, s.Job.Note, s.Job.Error = "", "", ""
	}
	if s.Maintenance != nil {
		s.Maintenance.Message = ""
	}
	if s.Last != nil {
		s.Last.Error, s.Last.Note = "", ""
	}
	return s
}

// clone copies the parts that the methods above change.
func (s State) clone() State {
	if s.Job != nil {
		j := *s.Job
		s.Job = &j
	}
	if s.Maintenance != nil {
		m := *s.Maintenance
		s.Maintenance = &m
	}
	if s.Last != nil {
		l := *s.Last
		s.Last = &l
	}
	return s
}

// Same reports whether a client sees no difference to o. A job that only saved its record again
// (Record.Updated) is none.
func (s State) Same(o State) bool {
	visible := func(s State) []byte {
		s = s.clone()
		if s.Job != nil {
			s.Job.Updated = time.Time{}
		}
		b, _ := json.Marshal(s) // it has nothing that JSON cannot say
		return b
	}
	return bytes.Equal(visible(s), visible(o))
}

// StateFiles are the files that the State of a server comes from: the record, the mark and the history. Each
// is replaced as a whole when it changes.
func (s Store) StateFiles(name string) []string {
	if checkName(name) != nil {
		return nil
	}
	return []string{
		s.path(jobsDir + "/" + name + recordSuffix),
		s.path(maintenanceDir + "/" + name + recordSuffix),
		s.path(restartsDir + "/" + name + historySuffix),
	}
}
