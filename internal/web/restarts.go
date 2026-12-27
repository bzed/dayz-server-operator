// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// restartRows is how many of the last restarts the overview lists.
const restartRows = 10

const noAnswer = "systemd does not answer"

// restartView is what the pages say about the restarts of a server. The texts are ready to print; restart.js
// counts the minutes down between two refreshes. Times are in the zone of the host of the server.
type restartView struct {
	Tone  string // "", "soon" (countdown), "down" (maintenance, down), "stale" (not known, or not true any more)
	Text  string // "restart 18:00, in 12 min"
	Short string // the reason in a few words: "mod update"
	Long  string // the whole reason: "Mod update: RevGuns, VPP"
	At    time.Time
	JobID string // set while a cancel is possible

	// The countdown line, only while a countdown runs. Part is how much of it is over, 0 to 1.
	Begin, Lock, Kick, Down time.Time
	Part                    float64

	Waiting string   // "2 mod updates waiting, install at 20:00"
	Mods    []string // these updates
	Why     string   // why the update check does not restart the server for them
	Failed  string   // "the restart failed: exit status 1"

	Controls *controls // what the person can do, nil for nothing

	// Text is stem and left, and left is the part that changes with the clock: until At, or since Since. With
	// short it is written as for an older dzo serve, "in 12m".
	stem, left string
	short      bool
	Since      time.Time
}

// Stem is the part of Text that stays as it is.
func (v restartView) Stem() string { return v.stem }

// Left is the part of Text that the page counts on, "" if none.
func (v restartView) Left() string { return v.left }

// ShortLeft reports whether Left is written as for an older dzo serve.
func (v restartView) ShortLeft() bool { return v.short }

// Title is the tooltip of the reason in the instance bar, where it can be cut off.
func (v restartView) Title() string {
	short := upperFirst(v.Short)
	switch {
	case strings.HasPrefix(v.Long, short):
		return v.Long
	case strings.HasPrefix(short, v.Long):
		return short
	}
	return short + ". " + v.Long
}

// Icon is the icon of the line.
func (v restartView) Icon() string {
	switch v.Tone {
	case "down":
		return "power-off"
	case "stale":
		return "question-circle-o"
	}
	return "refresh"
}

func (v *restartView) say(stem, left string) { v.stem, v.left, v.Text = stem, left, stem+left }

func (v *restartView) because(short, long string) { v.Short, v.Long = short, upperFirst(long) }

// restartOf says in words what the status tells about the restarts. Whatever is not known is called unknown.
func restartOf(s admin.Status, now time.Time) restartView {
	var v restartView
	if s.Restart == nil { // a dzo serve from before the restart jobs
		if s.NextRestart != nil {
			v.At, v.short = *s.NextRestart, true
			v.say("restart ", "now")
			if s.NextRestart.After(now) {
				v.say("restart ", "in "+span(s.NextRestart.Sub(now)))
			}
		}
		return v
	}
	st := *s.Restart
	switch j := st.Job; {
	case j != nil && !j.Final():
		v.job(*j, st.Waiting, now)
	default:
		if j != nil {
			v.Failed = failure(j.Kind, j.Phase, j.Error)
		}
		v.idle(st, now)
	}
	v.waiting(st, now)
	return v
}

// job describes the job that runs. waiting are the updates that the next start takes into use.
func (v *restartView) job(j jobs.Record, waiting []string, now time.Time) {
	v.because(reasonOf(j.Reason, j.Actor), reasonInFull(j.Reason, j.Mods, j.Build, j.Actor))
	if j.CountingDown() {
		v.JobID = j.ID
	}
	switch {
	case j.Queued:
		v.say("waiting for its turn to start", "")
	case j.Phase == jobs.PhaseChecking:
		v.say("checking the configuration", "")
	case j.CountingDown():
		v.Tone, v.At = "soon", j.DownAt
		v.say(string(j.Kind)+" "+clock(j.DownAt, now)+", ", until(j.DownAt, now))
		if j.Minutes > 0 {
			v.Begin, v.Lock, v.Kick, v.Down = j.DownAt.Add(-time.Duration(j.Minutes)*time.Minute), j.LockAt, j.KickAt, j.DownAt
			v.Part = min(1, max(0, float64(now.Sub(v.Begin))/float64(v.Down.Sub(v.Begin))))
		}
		if j.Kind == jobs.KindRestart && j.Reason != jobs.ReasonUpdate && len(waiting) > 0 {
			v.Short += ", installs " + modUpdates(len(waiting))
		}
	case j.Phase == jobs.PhaseStopping:
		v.say("stopping", "")
	case j.Phase == jobs.PhaseDeploying:
		all := slices.Concat(j.Mods, waiting)
		slices.Sort(all)
		switch n := len(slices.Compact(all)); {
		case j.Reason == jobs.ReasonUpgrade:
			v.say("installing the server update", "")
		case n > 0:
			v.say("installing "+modUpdates(n), "")
		default:
			v.say("preparing the start", "")
		}
	case j.Phase == jobs.PhaseStarting:
		v.Since = j.Updated
		v.say("starting", since(j.Updated, now))
	default:
		v.say(string(j.Kind)+" is running", "")
	}
}

// idle describes a server without a job.
func (v *restartView) idle(st jobs.State, now time.Time) {
	switch m := st.Maintenance; {
	case m != nil:
		v.Tone = "down"
		text := "in maintenance"
		if !m.Since.IsZero() { // else the mark cannot be read
			v.At = m.Since
			text += " since " + clock(m.Since, now)
		}
		v.say(text, "")
		switch {
		case st.Server == "": // it may run, and then the mark means nothing
			v.Tone = "stale"
			v.because(noAnswer, noAnswer)
		case m.By != "":
			by := "stopped by " + person(m.By)
			v.because(by, by)
		}
	case st.Server == "failed" || st.Server == "inactive":
		v.Tone = "down"
		v.say("server is down", "")
		if st.NextUnknown { // a restart can be the reason
			const why = "the state of its restart cannot be read"
			v.because(why, why)
			return
		}
		const why = "not in maintenance"
		long := why
		if st.Next != nil && st.Next.After(now) {
			long += ", next restart " + clock(*st.Next, now)
		}
		v.because(why, long)
	case st.Server == "activating":
		v.say("starting", "")
	case st.Server == "deactivating":
		v.say("stopping", "")
	case st.Server == "queued":
		v.say("waiting for systemd", "")
	case st.NextUnknown:
		why := "the timer or a record cannot be read"
		if st.Server == "" {
			why = noAnswer
		}
		v.Tone = "stale"
		v.say("restart time unknown", "")
		v.because(why, why)
	case st.Next == nil:
		v.say("no restart scheduled", "")
		if n := len(st.Waiting); n > 0 {
			v.Short = modUpdates(n) + " waiting"
		}
	default:
		v.At = *st.Next
		v.because("scheduled", "scheduled")
		if !v.At.After(now) {
			v.Tone = "stale"
			v.say("restart was due "+clock(v.At, now), "")
			return
		}
		v.say("next restart "+clock(v.At, now), "")
		if n := len(st.Waiting); n > 0 {
			v.Short += ", installs " + modUpdates(n)
		}
	}
}

// waiting tells which updates the next start of the server takes into use, and when that is.
func (v *restartView) waiting(st jobs.State, now time.Time) {
	if st.WaitingUnknown {
		v.Waiting = "it is not known which mod updates wait"
		return
	}
	mods := st.Waiting
	if j := st.Job; j != nil && !j.Final() && j.Kind != jobs.KindStop {
		if j.Phase == jobs.PhaseDeploying || j.Phase == jobs.PhaseStarting {
			return // it has them already
		}
		mods = slices.DeleteFunc(slices.Clone(mods), func(m string) bool { return slices.Contains(j.Mods, m) }) // the reason names these
		if n := len(mods); n > 0 {
			them := "them"
			if n == 1 {
				them = "it"
			}
			v.Waiting, v.Mods = fmt.Sprintf("%s waiting, this %s installs %s", modUpdates(n), j.Kind, them), mods
		}
		return
	}
	n := len(mods)
	if n == 0 {
		return
	}
	install := "install"
	if n == 1 {
		install = "installs"
	}
	when := " at the next start"
	switch {
	case st.WaitingAt != nil && sameDay(*st.WaitingAt, now):
		when = " at " + clock(*st.WaitingAt, now)
	case st.WaitingAt != nil:
		when = " " + clock(*st.WaitingAt, now)
	}
	v.Waiting, v.Mods, v.Why = modUpdates(n)+" waiting, "+install+when, mods, st.WaitingWhy
}

// failure is how a job ended that did not do what it was asked for. The reader may not be allowed to see err.
func failure(kind jobs.Kind, phase jobs.Phase, err string) string {
	text := fmt.Sprintf("the %s failed", kind)
	if phase == jobs.PhaseInterrupted {
		text = fmt.Sprintf("the %s was interrupted", kind)
	}
	err = strings.TrimPrefix(err, text+": ") // a job says itself which step failed
	if err == "" {
		return text
	}
	return text + ": " + err
}

// reasonOf is why a job runs, in a few words.
func reasonOf(r jobs.Reason, actor string) string {
	switch r {
	case jobs.ReasonUpdate:
		return "mod update"
	case jobs.ReasonUpgrade:
		return "server update"
	case jobs.ReasonReboot:
		return "after a host reboot"
	case jobs.ReasonCrash:
		return "after a crash"
	case jobs.ReasonManual:
		if actor == "" {
			return "by hand"
		}
		return "by " + person(actor)
	}
	return string(r)
}

// reasonInFull is reasonOf with what is installed.
func reasonInFull(r jobs.Reason, mods []string, build, actor string) string {
	text := reasonOf(r, actor)
	switch {
	case r == jobs.ReasonUpdate && len(mods) > 0:
		text += ": " + strings.Join(mods, ", ")
	case r == jobs.ReasonUpgrade:
		if build != "" {
			text += " to build " + build
		}
		if actor != "" {
			text += ", by " + person(actor)
		}
	}
	return text
}

// webActor is a person who used a web interface: the name of its token and their Steam ID.
var webActor = regexp.MustCompile(`^[^:]+:(\d{17})$`)

func person(actor string) string {
	if m := webActor.FindStringSubmatch(actor); m != nil {
		return m[1]
	}
	return actor
}

// callMe puts the name of the person who looks into a state, in place of their Steam ID.
func callMe(info api.Info, st *jobs.State) {
	if st == nil {
		return
	}
	if st.Job != nil {
		me(info, &st.Job.Actor)
	}
	if st.Maintenance != nil {
		me(info, &st.Maintenance.By)
	}
}

func me(info api.Info, actor *string) {
	if u := info.User; u != nil && u.SteamID != "" && person(*actor) == u.SteamID {
		*actor = cmp.Or(u.Username, u.Name, u.SteamID)
	}
}

func modUpdates(n int) string {
	if n == 1 {
		return "1 mod update"
	}
	return fmt.Sprintf("%d mod updates", n)
}

func upperFirst(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func sameDay(a, b time.Time) bool {
	return a.Format(time.DateOnly) == b.In(a.Location()).Format(time.DateOnly)
}

// clock is the time of day in the zone of at, with the day unless it is today.
func clock(at, now time.Time) string {
	hour := at.Format("15:04")
	switch {
	case sameDay(at, now):
		return hour
	case sameDay(at, now.AddDate(0, 0, 1)):
		return "tomorrow " + hour
	case sameDay(at, now.AddDate(0, 0, -1)):
		return "yesterday " + hour
	}
	return at.Format("2 Jan ") + hour
}

// until and since count minutes, as restart.js does. A minute that has begun counts for until, and only a full
// one for since.
func until(at, now time.Time) string {
	left := at.Sub(now)
	if left <= 0 {
		return "now"
	}
	return "in " + minutes(int((left+time.Minute-1)/time.Minute))
}

func since(at, now time.Time) string {
	n := int(now.Sub(at) / time.Minute)
	if at.IsZero() || n < 1 {
		return ""
	}
	return ", since " + minutes(n)
}

func minutes(n int) string {
	switch h, m := n/60, n%60; {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %d min", h, m)
	}
}

// Countdown is the countdown line in words. It has no minutes that are left: they are beside the line.
func (v restartView) Countdown() string {
	var steps []string
	if v.Lock.Before(v.Down) {
		steps = append(steps, "the server is locked at "+v.Lock.Format("15:04"))
	}
	if v.Kick.Before(v.Down) {
		steps = append(steps, "the players are kicked at "+v.Kick.Format("15:04"))
	}
	kind, _, _ := strings.Cut(v.Text, " ")
	return "Countdown from " + v.Begin.Format("15:04") + ", " + strings.Join(append(steps, kind+" at "+v.Down.Format("15:04")), ", ")
}

// cdKey is a mark on the countdown line.
type cdKey struct {
	Label, Clock string
	Left         string // where it is on the line, "76.7%"
	Above        bool   // it is named above the line, else below: a lock and a kick close together have room
}

// Keys are the lock and the kick. Steps at the same time are one, and one at the end of the countdown is none.
func (v restartView) Keys() []cdKey {
	key := func(label string, at time.Time, above bool) cdKey {
		return cdKey{Label: label, Clock: at.Format("15:04"), Left: percent(float64(at.Sub(v.Begin)) / float64(v.Down.Sub(v.Begin))), Above: above}
	}
	lock, kick := v.Lock.Before(v.Down), v.Kick.Before(v.Down)
	if lock && kick && v.Lock.Equal(v.Kick) {
		return []cdKey{key("lock and kick", v.Lock, true)}
	}
	var out []cdKey
	if lock {
		out = append(out, key("lock", v.Lock, true))
	}
	if kick {
		out = append(out, key("kick", v.Kick, false))
	}
	return out
}

// Done is Part as a width.
func (v restartView) Done() string { return percent(v.Part) }

func percent(f float64) string { return fmt.Sprintf("%.1f%%", 100*min(1, max(0, f))) }

// restartRow is one line of the list of the last restarts.
type restartRow struct {
	Time                               time.Time
	When, What, Why, Result, Err, Note string
	Bad                                bool // it failed
}

func restartRowsOf(h []jobs.Entry, info api.Info, now time.Time) []restartRow {
	out := make([]restartRow, len(h))
	for i, e := range h {
		me(info, &e.Actor)
		me(info, &e.EndedBy)
		row := restartRow{Time: e.Time, When: clock(e.Time, now), What: string(e.Kind), Why: reasonInFull(e.Reason, e.Mods, e.Build, e.Actor),
			Result: string(e.Result), Err: e.Error, Note: e.Note}
		switch e.Result {
		case jobs.PhaseDone:
			if e.Reason == jobs.ReasonCrash && e.Error != "" {
				row.Result = "" // the error says how the server ended, nothing was asked for that could be done
			} else if e.Seconds > 0 {
				row.Result += " in " + seconds(e.Seconds)
			}
		case jobs.PhaseCancelled:
			if e.EndedBy != "" {
				row.Result += " by " + person(e.EndedBy)
			}
		case jobs.PhaseFailed, jobs.PhaseInterrupted:
			row.Bad = true
		}
		out[i] = row
	}
	return out
}

func seconds(n int) string {
	switch m, s := n/60, n%60; {
	case m == 0:
		return fmt.Sprintf("%d s", s)
	case s == 0:
		return minutes(m)
	default:
		return fmt.Sprintf("%s %d s", minutes(m), s)
	}
}

// restartsView is the part of the overview about the restarts.
type restartsView struct {
	Backend, Instance string
	restartView
	History bool // dzo serve has one
	HistErr string
	Rows    []restartRow
}

// restartsOf asks for the last restarts beside the status. An older dzo serve has none.
func (s *Server) restartsOf(r *http.Request, c *apiclient.Client, backend string, st admin.Status) restartsView {
	v := restartsView{Backend: backend, Instance: st.Instance, restartView: s.lineFor(r, backend, st)}
	if st.Restart == nil {
		return v
	}
	h, err := c.Restarts(r.Context(), st.Instance, restartRows)
	var ae *apiclient.Error
	switch {
	case errors.As(err, &ae) && ae.Status == http.StatusNotFound:
		return v
	case err != nil:
		v.HistErr = "The history of the restarts cannot be read."
	}
	v.History, v.Rows = true, restartRowsOf(h, infoOf(r), s.now())
	return v
}

// restartStatus asks for the status of the instance of a request. An error is answered as one: the page then keeps
// what it shows, and says that it is not current.
func (s *Server) restartStatus(w http.ResponseWriter, r *http.Request) (backend string, c *apiclient.Client, st admin.Status, ok bool) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return "", nil, st, false
	}
	st, err := c.Status(r.Context(), inst)
	if err != nil {
		code := http.StatusBadGateway
		var ae *apiclient.Error
		if errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusForbidden) {
			code = ae.Status
		}
		http.Error(w, err.Error(), code)
		return "", nil, st, false
	}
	callMe(infoOf(r), st.Restart)
	return b.Name, c, st, true
}

// restartBar is the line of the instance bar.
func (s *Server) restartBar(w http.ResponseWriter, r *http.Request) {
	if b, _, st, ok := s.restartStatus(w, r); ok {
		s.render(w, "restartline", s.lineFor(r, b, st))
	}
}

// restartFull is the part of the overview.
func (s *Server) restartFull(w http.ResponseWriter, r *http.Request) {
	if b, c, st, ok := s.restartStatus(w, r); ok {
		s.render(w, "restarts", s.restartsOf(r, c, b, st))
	}
}
