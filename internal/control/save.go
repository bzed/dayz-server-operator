// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/configview"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// SaveUnit applies a save of the web interface: the commit on the branch, and its configuration on the
	// servers. The name is fixed, so that only one save runs at a time.
	SaveUnit = "dzo-apply@save.service"
	// saveWait is how long a cancel waits for the record of the save to end.
	saveWait = 10 * time.Second
	// saveRecover is how long the branch may take to say whether the commit of a killed save is there.
	saveRecover = 60 * time.Second
	// saveAgain is when the record is looked at again after the branch did not answer.
	saveAgain = time.Minute
	// saveEvery is how often a record that is not over yet is looked at again although its file does not
	// change: a job writes its last record before its unit goes, and a job that a reboot killed writes nothing.
	saveEvery = 2 * time.Second
	// savePoll is how often a cancel looks at the record if Options.SavePoll is nil.
	savePoll = 200 * time.Millisecond
	// maxMessage bounds the message of a commit, in bytes.
	maxMessage = 2000
	// saveIDBytes is how many random bytes name one save.
	saveIDBytes = 16
)

// saveLimits end a save that hangs: a download may take hours, and systemd gives the service 90 seconds to
// write its result.
var saveLimits = []string{"RuntimeMaxSec=14400", "TimeoutStopSec=90"}

// ErrSettling is why a save cannot begin: the last one was killed, and the branch does not answer whether its
// change is in git.
var ErrSettling = errors.New("the last save is not settled yet")

// SavingError is why a save cannot begin: another one runs, or nobody knows whether it does.
type SavingError struct{ Record savejob.Record }

func (e *SavingError) Error() string {
	rec := e.Record
	switch {
	case rec.Actor == "":
		return "a save runs already"
	case rec.Began.IsZero():
		return "a save runs already, begun by " + rec.Actor
	}
	return "a save runs already, begun by " + rec.Actor + " at " + rec.Began.Format(time.RFC3339)
}

// Trees are the trees of the newest commit of the branch. A save forgets them when the servers' checkout has
// its commit: the pages show the configuration of the servers then. *configview.Mirror implements it.
type Trees interface{ Forget() }

// EditOptions are what Watch looks after of a save: the clone that a save makes its commit in, the trees of
// the newest commit of the branch, and the audit log. Without them, nothing happens beside the routes of the
// API.
type EditOptions struct {
	Mirror Trees
	Clone  *site.Repo
	Audit  *admin.Audit
}

// ConfigViewer is what a save needs of the pages of the configuration: the review of the edits, before
// anything is written. *configview.Viewer implements it.
type ConfigViewer interface {
	Instance(ctx context.Context, name string) (api.ConfigView, error)
	Defaults(ctx context.Context) (api.ConfigView, error)
	Workshop(ctx context.Context, id uint64) (api.WorkshopItem, error)
	Preview(ctx context.Context, b api.SaveBody) (api.Preview, error)
}

// Editor answers the routes of the configuration: the pages of the site, and the saves of the web interface.
type Editor struct {
	ctl  *Control
	view ConfigViewer
}

var _ api.Editor = (*Editor)(nil)

// NewEditor joins the pages of the configuration with the saves of a Control.
func NewEditor(c *Control, v ConfigViewer) *Editor { return &Editor{ctl: c, view: v} }

// InstanceConfig is the settings page of one server.
func (e *Editor) InstanceConfig(ctx context.Context, name string) (api.ConfigView, error) {
	view, err := e.view.Instance(ctx, name)
	return view, e.ctl.editErr(err)
}

// DefaultsConfig is the settings page of the site defaults.
func (e *Editor) DefaultsConfig(ctx context.Context) (api.ConfigView, error) {
	view, err := e.view.Defaults(ctx)
	return view, e.ctl.editErr(err)
}

// WorkshopItem is one workshop item as the page of an added mod shows it. Steam is outside: a failure of it
// is a 502, as the other lookups of the API say it.
func (e *Editor) WorkshopItem(ctx context.Context, id uint64) (api.WorkshopItem, error) {
	item, err := e.view.Workshop(ctx, id)
	if err != nil {
		return api.WorkshopItem{}, &api.EditError{Status: http.StatusBadGateway,
			Text: "the workshop item could not be read: " + e.ctl.editText(err)}
	}
	return item, nil
}

// Preview is what a save would do, before anything is written.
func (e *Editor) Preview(ctx context.Context, b api.SaveBody) (api.Preview, error) {
	preview, err := e.view.Preview(ctx, b)
	return preview, e.ctl.editErr(err)
}

// Save starts a save: it reviews the body as the page does, takes the one save of the installation and starts
// its service. The id names the save, whose record says how far it is.
func (e *Editor) Save(ctx context.Context, b api.SaveBody, actor, author string) (string, error) {
	message, err := saveMessage(b.Message) // before the look at the files: a refusal costs no fetch
	if err != nil {
		return "", err
	}
	preview, err := e.view.Preview(ctx, b)
	if err != nil {
		return "", e.ctl.editErr(err)
	}
	if message == "" {
		message = preview.Message // the proposal of the review, for a client that wrote none
	}
	b.Message = message
	return e.ctl.startSave(ctx, b, actor, author)
}

// SaveState is the record of the last save, and whether its service runs.
func (e *Editor) SaveState(ctx context.Context) (api.SaveState, error) {
	rec, found, err := e.ctl.saveStore().Load()
	if err != nil {
		return api.SaveState{}, e.ctl.editErr(err)
	}
	if !found {
		return api.SaveState{}, nil
	}
	st := api.SaveState{Record: e.ctl.quiet(rec)}
	if rec.Final() {
		return st, nil // an ended save is not asked about: the answer cannot change
	}
	up, err := e.ctl.saveRuns(ctx)
	if err != nil {
		e.ctl.problem("save", err)
		up = true // nobody may be told that it ended
	}
	st.Running = up
	return st, nil
}

// CancelSave asks the save with this id to end, and answers when its record says how it ended, or after ten
// seconds: a save that has not ended by then is no error, its state says how far it is.
func (e *Editor) CancelSave(ctx context.Context, id string) error {
	store := e.ctl.saveStore()
	rec, found, err := store.Load()
	if err != nil {
		return e.ctl.editErr(err)
	}
	if !found || id == "" || rec.ID != id {
		return &api.EditError{Status: http.StatusNotFound, Text: "there is no save with this id"}
	}
	switch {
	case rec.Phase == savejob.PhasePushing, rec.Phase == savejob.PhaseApplying, rec.Final():
		rec = e.ctl.quiet(rec)
		return &api.EditError{Status: http.StatusConflict, Text: "it is too late to cancel", Save: &rec}
	}
	deadline := e.ctl.now().Add(saveWait)
	if err := store.PutCancel(id); err != nil {
		return e.ctl.editErr(err)
	}
	// The save looks for the cancel by itself. This looks at the record until it has ended.
	tick := e.ctl.o.SavePoll
	if tick == nil {
		timer := time.NewTicker(savePoll)
		defer timer.Stop()
		tick = timer.C
	}
	for {
		if rec, found, err := store.Load(); err == nil && (!found || rec.Final()) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil // the cancel is written, and the save ends without this request
		case <-tick:
			if !e.ctl.now().Before(deadline) {
				return nil
			}
		}
	}
}

// startSave takes the one save of the installation for this body, and starts its service.
func (c *Control) startSave(ctx context.Context, b api.SaveBody, actor, author string) (string, error) {
	unlock, err := c.lockSave(ctx)
	if err != nil {
		// The look at the record of the last save does not end in time: a second save on top of it could lose
		// what it says.
		return "", &api.EditError{Status: http.StatusServiceUnavailable, Text: "the last save is being settled"}
	}
	defer unlock()
	store := c.saveStore()
	up, err := c.saveRuns(ctx)
	if err != nil {
		return "", &api.EditError{Status: http.StatusServiceUnavailable,
			Text: "systemd does not say whether a save runs: " + c.shown(err.Error())}
	}
	if up {
		rec, _, _ := store.Load() // the save that is in the way: who began it, and when
		return "", c.editErr(&SavingError{Record: rec})
	}
	rec, found, err := store.Load()
	switch {
	case errors.Is(err, savejob.ErrBroken):
		// The record cannot be read and its unit is down: this save replaces it. The log says what was wrong
		// with it, once.
		c.problem("save", err)
		rec = savejob.Record{}
	case err != nil:
		return "", c.editErr(err)
	case found && !rec.Final():
		// Its service is gone, and a new save on top of it would lose the question whether its commit is in
		// git.
		if rec, err = c.settle(ctx); err != nil {
			return "", c.editErr(fmt.Errorf("%w: %w", ErrSettling, err))
		}
	}
	if rec.Final() && !rec.Audited { // this save writes over the record, and Watch did not note it yet
		c.problem("save", c.noteSave(rec))
		c.afterSave()
	}
	id, err := newSaveID()
	if err != nil {
		return "", c.editErr(err)
	}
	request := savejob.Request{ID: id, Actor: actor, Author: author, Message: b.Message, Base: b.Base, Edits: b.Edits}
	if err := store.PutRequest(request); err != nil {
		return "", c.editErr(err)
	}
	now := c.now()
	rec = savejob.Record{Request: request, Phase: savejob.PhaseFetching, Began: now, Updated: now}
	if err := store.Save(rec); err != nil {
		return "", c.editErr(err)
	}
	// From here on the save is not given up when the client goes: nobody would know what became of it.
	run := context.WithoutCancel(ctx)
	err = c.launcher.StartUnit(run, SaveUnit, saveLimits, "site", "save", "--id", id)
	if err == nil {
		return id, nil
	}
	up, uerr := c.saveRuns(run)
	if uerr != nil {
		// Nobody knows whether it runs: its record stays as it is, and the look at the record settles it. A
		// save that is declared dead while it runs would be the worse of the two.
		return "", &api.EditError{Status: http.StatusServiceUnavailable,
			Text: "it is not known whether the save runs: " + c.shown(uerr.Error())}
	}
	if up {
		return id, nil // it began after all, as the apply of dzo serve does
	}
	got, found, lerr := store.Load()
	if lerr != nil {
		c.problem("save", lerr)
		return id, nil // nobody may say that the save did not begin
	}
	if !found || got.ID != id {
		return id, nil // the record of this request is gone: nobody knows what became of it
	}
	if got.Final() || !got.Updated.Equal(rec.Updated) {
		return id, nil // the service took the request over and wrote its own record
	}
	// The job did not begin, and no phase of it says more: the record of this request says why.
	got.Phase, got.Error = savejob.PhaseFailed, c.shown(err.Error())
	got.Ended, got.Updated = c.now(), c.now()
	c.problem("save", store.Save(got))
	return "", &api.EditError{Status: http.StatusServiceUnavailable, Text: "the save was not started: " + c.shown(err.Error())}
}

// settle ends the record of a save whose service is gone: the branch says whether the change of a killed save
// is in git.
func (c *Control) settle(ctx context.Context) (savejob.Record, error) {
	rec, found, err := c.saveStore().Load()
	if err != nil || !found || rec.Final() {
		return rec, err
	}
	ctx, cancel := context.WithTimeout(ctx, saveRecover)
	defer cancel()
	runner := savejob.Runner{Store: c.saveStore(), Clone: c.o.Edit.Clone, Now: c.now}
	return runner.Recover(ctx)
}

func (c *Control) saveStore() savejob.Store { return savejob.Store{Dir: c.o.Cfg.Paths.DB} }

// saveRuns asks systemd whether the unit of a save runs.
func (c *Control) saveRuns(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, systemdWait)
	defer cancel()
	state, err := c.o.Lifecycle.UnitState(ctx, SaveUnit)
	return err == nil && !instance.Down(state), err
}

// saveApplying reports whether the unit of a save runs. known is false if systemd does not say.
func (c *Control) saveApplying(ctx context.Context) (running, known bool) {
	up, err := c.saveRuns(ctx)
	if ctx.Err() == nil { // else nobody waits any more
		c.problem("save", err)
	}
	if err != nil {
		return false, false
	}
	return up, true
}

// savingNow reports whether a save applies the configuration now: an apply of the whole site would take its
// lock and write the same units.
func (c *Control) savingNow(ctx context.Context) bool {
	rec, found, err := c.saveStore().Load()
	if err != nil || !found || rec.Final() || rec.Phase != savejob.PhaseApplying {
		return false
	}
	up, err := c.saveRuns(ctx)
	return err != nil || up // nobody runs two applies
}

// Next is when a server starts next, which is when a configuration that is saved now counts: the time that a
// restart which counts down goes down and starts the server again, else the next scheduled restart. The zero
// time means that no start has a time to name, see jobs.State.NextStart. Watch keeps the state for the pages
// of the configuration.
func (c *Control) Next(name string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	known := c.servers[name]
	if known == nil {
		return time.Time{}
	}
	return compose(name, *known, c.answer, c.oldest()).NextStart()
}

// saveLookDue reports whether Watch looks at the record of a save now: its file changed, or the record that
// was read last is not over and noted, and its rhythm has come.
func (c *Control) saveLookDue() bool {
	if !c.editing() {
		return false // nothing here looks after the saves of this control
	}
	stamps := stampsOf([]string{c.saveStore().RecordPath()})
	now := c.now()
	c.lookMu.Lock()
	defer c.lookMu.Unlock()
	if !slices.Equal(stamps, c.lookStamps) {
		return true
	}
	return c.lookAgain && !now.Before(c.lookNext)
}

// editing reports whether this control looks after the saves of the web interface.
func (c *Control) editing() bool {
	return c.o.Edit.Audit != nil || c.o.Edit.Mirror != nil || c.o.Edit.Clone != nil
}

// lookSave looks at the record of a save: it settles one whose service is gone, and notes one that ended. It
// asks systemd and the branch, so it holds the save of the installation for all of its work.
func (c *Control) lookSave(ctx context.Context) {
	stamps := stampsOf([]string{c.saveStore().RecordPath()}) // before the record is read, so that a change is not lost
	over, retry := c.settleSave(ctx)
	c.lookMu.Lock()
	c.lookStamps, c.lookAgain, c.lookNext = stamps, !over, c.now().Add(retry)
	c.lookMu.Unlock()
}

// settleSave is one look at the record under the lock of the save. over says that the record is over and noted,
// so that nothing has to happen until its file changes; retry is when to look at it again otherwise.
func (c *Control) settleSave(ctx context.Context) (over bool, retry time.Duration) {
	unlock, err := c.lockSave(ctx)
	if err != nil {
		return false, saveEvery // Watch is ending
	}
	defer unlock()
	store := c.saveStore()
	rec, found, err := store.Load()
	if err != nil {
		c.problem("save", err)
		return false, saveAgain
	}
	if !found {
		return true, 0
	}
	up, err := c.saveRuns(ctx)
	if err != nil {
		c.problem("save", err) // nothing is declared dead while systemd does not answer
		return false, saveEvery
	}
	switch {
	case up:
		return false, saveEvery
	case !rec.Final():
		// Its service is gone: the branch says whether the change of the killed save is in git.
		settled, err := c.settle(ctx)
		if err != nil {
			c.problem("save", err)
			return false, saveAgain // the branch does not answer: not sooner than a minute
		}
		rec = settled
	}
	if !rec.Final() {
		return false, saveEvery // a job took the record over while it was read
	}
	if rec.Audited {
		return true, 0
	}
	// The audit entry first, and Audited after it: twice is better than never.
	if err := c.noteSave(rec); err != nil {
		c.problem("save", err)
		return false, saveAgain
	}
	rec.Audited = true
	if err := store.Save(rec); err != nil {
		c.problem("save", err)
		return false, saveAgain
	}
	c.afterSave()
	return true, 0
}

// lockSave takes the one save of the installation, and gives it back. A caller waits for it as long as its
// context allows.
func (c *Control) lockSave(ctx context.Context) (func(), error) {
	select {
	case c.saveLock <- struct{}{}:
		return func() { <-c.saveLock }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("control: %w", ctx.Err())
	}
}

// noteSave writes the entry of a save that ended, with the commit and the result. Watch writes it, so that a
// save that ends while nobody asks is in the audit log too.
func (c *Control) noteSave(rec savejob.Record) error {
	if c.o.Edit.Audit == nil {
		return nil
	}
	e := admin.AuditEntry{Actor: rec.Actor, Action: "config.saved", Instance: api.ServersOf(rec.Edits), Target: rec.Commit}
	e.OK = rec.Phase == savejob.PhaseDone
	e.Result = string(rec.Phase)
	if rec.Error != "" {
		e.Result += ": " + rec.Error
	}
	return c.o.Edit.Audit.Log(e)
}

// afterSave forgets the trees of the newest commit, which the servers' checkout has now, and makes the
// configuration be compared again: the site on the servers may have changed.
func (c *Control) afterSave() {
	if c.o.Edit.Mirror != nil {
		c.o.Edit.Mirror.Forget()
	}
	c.config.mu.Lock()
	c.config.stale = true
	c.config.mu.Unlock()
}

// quiet is the record with the secrets of the host taken out of its texts. Every text of the record went
// through the scrubber of the save; the values of the site may have changed since.
func (c *Control) quiet(rec savejob.Record) savejob.Record {
	rec.Message = c.scrub(rec.Message)
	rec.Error = c.scrub(rec.Error)
	rec.Warnings = slices.Clone(rec.Warnings)
	for i := range rec.Warnings {
		rec.Warnings[i] = c.scrub(rec.Warnings[i])
	}
	rec.Along = slices.Clone(rec.Along)
	for i := range rec.Along {
		rec.Along[i].Author, rec.Along[i].Subject = c.scrub(rec.Along[i].Author), c.scrub(rec.Along[i].Subject)
	}
	rec.Conflict = slices.Clone(rec.Conflict)
	for i := range rec.Conflict {
		c.quietConflict(&rec.Conflict[i])
	}
	return rec
}

// quietConflict hides the secrets in the lines of both sides of a conflict.
func (c *Control) quietConflict(conflict *savejob.Conflict) {
	conflict.By.Author, conflict.By.Subject = c.scrub(conflict.By.Author), c.scrub(conflict.By.Subject)
	conflict.Theirs, conflict.Yours = c.quietLines(conflict.Theirs), c.quietLines(conflict.Yours)
}

// quietLines is a copy of the lines of one side of a conflict, without the secrets of the host: the record of
// a save is written again after it was given out, so it stays as it is.
func (c *Control) quietLines(lines []configedit.DiffLine) []configedit.DiffLine {
	out := slices.Clone(lines)
	for i := range out {
		out[i].Text = c.scrub(out[i].Text)
	}
	return out
}

// saveMessage checks the message of a save: one text, at most 2000 bytes, without control characters but the
// ends of its lines, and without the blanks at both ends.
func saveMessage(s string) (string, error) {
	bad := func(text string) error {
		return &api.EditError{Status: http.StatusBadRequest, Text: text, Field: "message"}
	}
	if !utf8.ValidString(s) {
		return "", bad("the message is not valid UTF-8")
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		return "", bad("the message has a control character")
	}
	s = strings.TrimSpace(s)
	if len(s) > maxMessage {
		return "", bad(fmt.Sprintf("the message is longer than %d bytes", maxMessage))
	}
	return s, nil
}

// newSaveID names one save: 16 random bytes in hex.
func newSaveID() (string, error) {
	var raw [saveIDBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("control: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// editErr is the error of a route of the configuration as the client gets it. An error that it does not know
// stays as it is: the API answers it with a general text and writes it into the log, because it can name
// paths and values of the site.
func (c *Control) editErr(err error) error {
	if err == nil {
		return nil
	}
	var (
		field    *configedit.FieldError
		unsafe   *configedit.UnsafeError
		gone     *configedit.GoneError
		missing  *configedit.MissingError
		blocked  *configview.BlockedError
		conflict *configview.ConflictError
		saving   *SavingError
	)
	switch {
	case errors.As(err, &field):
		index := field.Index
		return &api.EditError{Status: http.StatusBadRequest, Text: field.Text, Field: field.Field, Index: &index}
	case errors.As(err, &unsafe), errors.As(err, &gone):
		return &api.EditError{Status: http.StatusBadRequest, Text: c.editText(err)}
	case errors.As(err, &missing):
		return &api.EditError{Status: http.StatusNotFound, Text: missing.Error()}
	case errors.As(err, &blocked):
		return &api.EditError{Status: http.StatusConflict, Text: blocked.Error(), Blocked: blocked.Blocked, Why: blocked.Why}
	case errors.As(err, &conflict):
		return &api.EditError{Status: http.StatusConflict, Text: conflict.Error(), Conflicts: conflict.Conflicts}
	case errors.As(err, &saving):
		rec := c.quiet(saving.Record)
		return &api.EditError{Status: http.StatusConflict, Text: saving.Error(), Save: &rec}
	case errors.Is(err, savejob.ErrRewritten):
		return &api.EditError{Status: http.StatusConflict, Text: savejob.ErrRewritten.Error()}
	case errors.Is(err, configview.ErrNoAnswer), errors.Is(err, ErrSettling):
		return &api.EditError{Status: http.StatusServiceUnavailable, Text: c.editText(err)}
	}
	return err
}

// editText is the text of an error for a client: one line, without the name of the package, and without the
// secrets of the host.
func (c *Control) editText(err error) string {
	text := err.Error()
	for _, prefix := range []string{"configview: ", "configedit: ", "savejob: ", "control: ", "jobs: "} {
		text = strings.TrimPrefix(text, prefix)
	}
	return c.shown(text)
}
