// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Kind is what a job does.
type Kind string

// The kinds of a job.
const (
	KindRestart Kind = "restart"
	KindStop    Kind = "stop"
	KindStart   Kind = "start"
)

// Reason is why a job runs.
type Reason string

// The reasons of a job.
const (
	ReasonScheduled Reason = "scheduled"
	ReasonUpdate    Reason = "update"
	ReasonManual    Reason = "manual"
	ReasonUpgrade   Reason = "upgrade"
	ReasonReboot    Reason = "reboot"
	ReasonCrash     Reason = "crash"
)

// Phase is how far a job is. A history entry has one of the final phases as its result.
type Phase string

// The phases of a job, in their order; the last four are final.
const (
	PhaseChecking    Phase = "checking"
	PhaseAnnouncing  Phase = "announcing"
	PhaseLocked      Phase = "locked"
	PhaseKicked      Phase = "kicked"
	PhaseStopping    Phase = "stopping"
	PhaseDeploying   Phase = "deploying"
	PhaseStarting    Phase = "starting"
	PhaseDone        Phase = "done"
	PhaseCancelled   Phase = "cancelled"
	PhaseFailed      Phase = "failed"
	PhaseInterrupted Phase = "interrupted"
)

// PointUnits is the point of Record.Points after which the unit of the server has what the job installs.
const PointUnits = "units"

// The limits of a timeline; MaxText is the one of its text.
const (
	maxMinutes = 24 * 60
	MaxText    = 400 // bytes, as for a broadcast
)

// Timeline is the countdown of a job, in minutes before the server goes down (see
// instance.Announcement).
type Timeline struct {
	Minutes int    `json:"minutes"`
	Lock    int    `json:"lock"`
	Kick    int    `json:"kick"`
	Text    string `json:"text,omitempty"`
}

// Configured is a countdown of the configuration in the form that a job takes: the text on one line, without
// control characters and cut to the limit, and the numbers fitted.
func Configured(minutes, lock, kick int, text string) Timeline {
	return Timeline{Minutes: minutes, Lock: lock, Kick: kick, Text: OneLine(text, MaxText)}.Fitted(false, false)
}

// OneLine is a text without control characters, cut to limit bytes. White space becomes one space.
func OneLine(s string, limit int) string {
	s = Printable(strings.Join(strings.Fields(s), " "))
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	return s
}

// Printable is a text that does nothing to a terminal but fill it. Tabs stay.
func Printable(s string) string {
	return strings.Map(func(r rune) rune { // which also replaces invalid UTF-8
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// Fitted lowers the lock and the kick to the other numbers, unless they were given. The lock is never
// later than the kick, which locks the server too. It is how the numbers of the configuration become a
// countdown, on the command line and in the units.
func (t Timeline) Fitted(lockGiven, kickGiven bool) Timeline {
	if !kickGiven {
		t.Kick = min(t.Kick, t.Minutes)
		if lockGiven {
			t.Kick = min(t.Kick, t.Lock)
		}
	}
	if !lockGiven {
		t.Lock = max(min(t.Lock, t.Minutes), t.Kick)
	}
	return t
}

// Validate refuses a timeline unless 1440 >= minutes >= lock >= kick >= 0 and the text has at most
// 400 bytes of valid UTF-8 without a control character.
func (t Timeline) Validate() error {
	if t.Kick < 0 || t.Lock < t.Kick || t.Minutes < t.Lock || t.Minutes > maxMinutes {
		return fmt.Errorf("jobs: need %d >= minutes >= lock >= kick >= 0, got minutes %d, lock %d, kick %d",
			maxMinutes, t.Minutes, t.Lock, t.Kick)
	}
	if len(t.Text) > MaxText {
		return fmt.Errorf("jobs: the message has %d bytes, at most %d", len(t.Text), MaxText)
	}
	if !utf8.ValidString(t.Text) {
		return fmt.Errorf("jobs: the message is not valid UTF-8")
	}
	if strings.ContainsFunc(t.Text, unicode.IsControl) {
		return fmt.Errorf("jobs: the message has a control character")
	}
	return nil
}

// Request is what a job is asked to do.
type Request struct {
	ID       string   `json:"id"`
	Instance string   `json:"instance"`
	Kind     Kind     `json:"kind"`
	Reason   Reason   `json:"reason"`
	Mods     []string `json:"mods,omitempty"`
	Build    string   `json:"build,omitempty"`
	// PrevBuild is the build that the server had before an upgrade to Build.
	PrevBuild string `json:"prev_build,omitempty"`
	Wipe      bool   `json:"wipe,omitempty"`
	Actor     string `json:"actor,omitempty"`
	Source    string `json:"source,omitempty"`
	Timeline
	Check            bool `json:"check,omitempty"`
	StartAfterReboot bool `json:"start_after_reboot,omitempty"`
	// KeepMark is for a stop of all servers: one that is in maintenance already keeps its mark, see stopMark.
	KeepMark bool      `json:"keep_mark,omitempty"`
	Stagger  bool      `json:"stagger,omitempty"`
	Created  time.Time `json:"created,omitzero"`
}

// Record is the state of the last job of a server.
type Record struct {
	Request
	// LaunchID is the id the process of the job was launched with. It differs from ID after a stop
	// has taken the job over, and is how a process that systemd started again finds its record.
	LaunchID string    `json:"launch_id,omitempty"`
	Began    time.Time `json:"began,omitzero"`
	LockAt   time.Time `json:"lock_at,omitzero"`
	KickAt   time.Time `json:"kick_at,omitzero"`
	DownAt   time.Time `json:"down_at,omitzero"`
	Phase    Phase     `json:"phase"`
	// Queued means that the job waits for the start of another server (Stagger).
	Queued    bool     `json:"queued,omitempty"`
	Points    []string `json:"points,omitempty"` // finished snapshot and hook points
	Installed []string `json:"installed,omitempty"`
	// StopFailed means that the server may still run, locked by the countdown.
	StopFailed bool `json:"stop_failed,omitempty"`
	// Unmarked means that a stop could not write the maintenance mark. The note says why.
	Unmarked   bool      `json:"unmarked,omitempty"`
	Note       string    `json:"note,omitempty"`
	Error      string    `json:"error,omitempty"`
	EndedBy    string    `json:"ended_by,omitempty"`
	Relaunched bool      `json:"relaunched,omitempty"`
	BootID     string    `json:"boot_id,omitempty"`
	Updated    time.Time `json:"updated,omitzero"`
}

// Final reports whether the job has ended.
func (r Record) Final() bool {
	switch r.Phase {
	case PhaseDone, PhaseCancelled, PhaseFailed, PhaseInterrupted:
		return true
	}
	return false
}

// CountingDown reports whether the server is not yet going down, so that the job can be cancelled.
func (r Record) CountingDown() bool {
	switch r.Phase {
	case PhaseChecking, PhaseAnnouncing, PhaseLocked, PhaseKicked:
		return true
	}
	return false
}

// Control tells a running job to end (Cancel) or to stop the server instead (Stop). JobID names the
// job it is meant for.
type Control struct {
	JobID  string   `json:"job_id"`
	Cancel bool     `json:"cancel,omitempty"`
	By     string   `json:"by,omitempty"`
	Stop   *Request `json:"stop,omitempty"`
}

const idBytes = 8

// NewID returns a new job id of 16 hex digits.
func NewID() string {
	var b [idBytes]byte
	_, _ = rand.Read(b[:]) // never fails, see crypto/rand.Read
	return hex.EncodeToString(b[:])
}

// validID reports whether id has the form NewID gives, and so is safe as a file name.
func validID(id string) bool {
	return len(id) == 2*idBytes && strings.Trim(id, "0123456789abcdef") == ""
}
