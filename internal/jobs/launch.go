// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

const (
	// defaultConfig is where dzo looks for its configuration without --config.
	defaultConfig = "/etc/dzo/config.yaml"
	// maxLaunches is how often a launch tries again after a job that was in its way.
	maxLaunches = 3
	// takeOverWait is how long a stop waits until the running job is that stop. A countdown looks for
	// controls once a second, but while RCon hangs a command and the login before it, each tried twice,
	// can hold it up for well over 20 seconds.
	takeOverWait = 45 * time.Second
	// settleWait is how long a launch waits for a job that is just beginning or ending.
	settleWait = 10 * time.Second
	// beginWait is how long a launch waits until the process that systemd started has begun its job.
	beginWait = 10 * time.Second
	// takeOverPoll is how often it looks.
	takeOverPoll = 250 * time.Millisecond
	// defaultTimeout bounds one call of systemd.
	defaultTimeout = 15 * time.Second
)

// Why there is nothing to cancel.
var (
	ErrNoJob    = errors.New("jobs: no job is running")
	ErrStaleJob = errors.New("jobs: this job is not the running one any more")
	ErrTooLate  = errors.New("jobs: it is too late to cancel")
)

// BusyError says that a job runs for the server already. Its record is the one of that job. A final one
// means that the job is just ending. One without a phase means that it is just beginning, and has at most
// its request.
type BusyError struct{ Record Record }

func (e *BusyError) Error() string {
	r := e.Record
	if !r.live() {
		return fmt.Sprintf("a job of %s is just beginning or ending", r.Instance)
	}
	why := string(r.Reason)
	if r.Actor != "" {
		why += " by " + r.Actor
	}
	return fmt.Sprintf("a %s of %s is running (%s, %s)", r.Kind, r.Instance, r.Phase, why)
}

// InvalidError says that a request can never be launched as it is.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// UnknownError says that a launch failed with Err, but that it is not known whether the request was taken back
// in time, because of Why: the job may still happen.
type UnknownError struct {
	Kind     Kind
	Err, Why error
}

// Error is the text of Err and Why.
func (e *UnknownError) Error() string { return fmt.Sprintf("%v; %s: %v", e.Err, e.Outcome(), e.Why) }

// Outcome says only what is not known.
func (e *UnknownError) Outcome() string {
	return fmt.Sprintf("it is not known whether the %s was taken back in time", e.Kind)
}

// Unwrap returns both errors.
func (e *UnknownError) Unwrap() []error { return []error{e.Err, e.Why} }

// LaunchText is the text of an error of Launch for a client, a history or an alert. An error of the host is in it
// without the paths, so the caller logs err.
func LaunchText(err error) string {
	text := safefs.HostText(err, "")
	var unknown *UnknownError
	switch {
	case text == "":
		return err.Error()
	case errors.As(err, &unknown):
		return text + "; " + unknown.Outcome()
	}
	return text
}

// live reports whether this is the record of a job that is under way.
func (r Record) live() bool { return r.Phase != "" && !r.Final() }

// Launcher starts the jobs of the servers as transient units, and talks to the running ones. The state
// of its unit says whether a job runs; a record alone does not, its process may be dead.
type Launcher struct {
	Store      Store
	LC         instance.Lifecycle
	SystemdRun string // "" means "systemd-run"
	Bin        string // the path of dzo
	ConfigPath string // "" or the default is not passed on
	// Timeout bounds one call of systemd, 0 means 15 seconds.
	Timeout time.Duration
	Now     func() time.Time
	Sleep   func(context.Context, time.Duration)
	// Waiting is told, before each sleep of a launch, which job is in the way. Its record is like that of
	// a BusyError.
	Waiting func(Record)
}

// UnitName is the unit of the job of a server. There is one name per server, so that systemd refuses a
// second job.
func UnitName(name string) string { return "dzo-job@" + name + ".service" }

// Launch starts a job under a new id, which it returns. If a job runs already, that is a *BusyError,
// but a stop takes the running job over unless the server is stopping for good already. A bad request is an
// *InvalidError. After an *UnknownError the job may still begin. No error means
// that the job has begun or is about to, or that the running job became the stop.
//
// It takes the lock of the record; do not hold it.
func (l Launcher) Launch(ctx context.Context, r Request) (id string, err error) {
	r.ID, r.Created = NewID(), l.now()
	if err := r.validate(r.Instance); err != nil {
		return "", &InvalidError{Err: err}
	}
	if err := l.Store.PutRequest(r); err != nil {
		return "", err
	}
	if err := l.launch(ctx, r); err != nil {
		begun, lerr := l.withdraw(ctx, r)
		switch {
		case begun:
		case lerr != nil:
			return "", &UnknownError{Kind: r.Kind, Err: err, Why: lerr}
		default:
			return "", err
		}
	}
	return r.ID, nil
}

func (l Launcher) launch(ctx context.Context, r Request) error {
	var first error
	for range maxLaunches {
		err := l.run(ctx, r.Instance, r.ID)
		if err == nil {
			return l.awaitBegin(ctx, r)
		}
		if first == nil {
			first = err
		}
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		begun, err := l.await(ctx, r)
		if err != nil {
			return because(err, first)
		}
		if begun {
			// A job that was taken over does not read the request.
			_, _ = l.Store.TakeRequest(r.ID)
			return nil
		}
	}
	if busy, err := l.Busy(ctx, r.Instance); err == nil && busy != nil {
		return because(busy, first)
	}
	return first
}

// awaitBegin waits until the process of a job has saved its first record. One that cannot do that ends, and
// has done nothing. A process that takes its time is no error, nor is an end of ctx: the job goes on.
func (l Launcher) awaitBegin(ctx context.Context, r Request) error {
	for since := l.now(); !l.begun(r) && ctx.Err() == nil && l.now().Sub(since) < beginWait; l.sleep(ctx, takeOverPoll) {
		// The unit can be that of the next job already. Without an id it is just coming or going.
		if up, id, err := l.unit(ctx, r.Instance); err != nil || up && (id == "" || id == r.ID) {
			continue
		}
		if !l.begun(r) { // it may have begun and ended since the last look
			return fmt.Errorf("jobs: the job of %s ended before it began, see journalctl --user -u %s", r.Instance, UnitName(r.Instance))
		}
	}
	return nil
}

// because adds why systemd-run failed, unless err names the job that is in the way.
func because(err, first error) error {
	var busy *BusyError
	if errors.As(err, &busy) && busy.Record.live() {
		return err
	}
	return fmt.Errorf("%w (%w)", err, first)
}

// Relaunch starts the process of an unfinished job again, which goes on with its record. It does not
// take the lock of the record: the caller holds it, so that the record is still the right one.
func (l Launcher) Relaunch(ctx context.Context, r Record) error {
	id := r.LaunchID // the runner finds the record by it, also after a stop took the job over
	if id == "" {
		id = r.ID
	}
	if !validID(id) {
		return fmt.Errorf("jobs: invalid job id %q", id)
	}
	err := l.run(ctx, r.Instance, id)
	if err == nil {
		return nil
	}
	if busy, berr := l.Busy(ctx, r.Instance); berr == nil && busy != nil {
		return busy
	}
	return err
}

// Cancel asks the running job to end, if its id is the given one; "" means whichever runs. It returns
// the record of that job, and does not wait until it has ended.
//
// It takes the lock of the record; do not hold it.
func (l Launcher) Cancel(ctx context.Context, name, id, by string) (Record, error) {
	unlock, err := l.Store.LockContext(ctx, name)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	busy, err := l.Busy(ctx, name)
	if err != nil {
		return Record{}, err
	}
	if busy == nil {
		return Record{}, ErrNoJob
	}
	r := busy.Record
	// A job that is just beginning looks for a control at its start.
	begins := r.Phase == "" && r.Kind != ""
	switch {
	case id != "" && id != r.ID:
		return Record{}, ErrStaleJob
	case l.pendingStop(r) != nil:
		return Record{}, fmt.Errorf("%w: a stop is taking over", ErrStaleJob)
	case begins && r.Kind == KindStart && !r.Check:
		return Record{}, ErrTooLate // it has no countdown
	case !begins && !r.live() && (id == "" || !r.Final()):
		return Record{}, busy
	case !begins && !r.CountingDown():
		return Record{}, ErrTooLate
	}
	if err := l.Store.PutControl(name, Control{JobID: r.ID, Cancel: true, By: by}); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Busy returns the running job of a server, or nil if there is none. If systemd does not tell, that is
// an error.
func (l Launcher) Busy(ctx context.Context, name string) (*BusyError, error) {
	up, id, err := l.unit(ctx, name)
	if err != nil || !up {
		return nil, err
	}
	r, err := l.recordOf(name, id)
	if err != nil {
		return nil, err
	}
	return &BusyError{Record: r}, nil
}

// unit asks systemd whether the unit of the job of a server is up, and which job it was launched for.
func (l Launcher) unit(ctx context.Context, name string) (up bool, id string, err error) {
	if err := checkName(name); err != nil {
		return false, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout())
	defer cancel()
	state, command, err := l.LC.UnitCommand(ctx, UnitName(name))
	if err != nil {
		return false, "", fmt.Errorf("jobs: it is not known whether a job of %s runs: %w", name, err)
	}
	if instance.Down(state) {
		return false, "", nil
	}
	_, rest, _ := strings.Cut(command, " instance job "+name+" ") // see run
	id, _, _ = strings.Cut(rest, " ")
	return true, id, nil
}

// recordOf returns the record of the job that was launched with an id. Until that job has saved it, the
// record of the server is that of an older job, which may have died in any phase; then the result has no
// phase, and only what the request says.
func (l Launcher) recordOf(name, id string) (Record, error) {
	r, _, err := l.Store.Load(name)
	if err != nil {
		return Record{}, err
	}
	if id == "" || id != r.LaunchID && id != r.ID {
		req, err := l.Store.PeekRequest(id)
		if err != nil || req.Instance != name {
			req = Request{ID: id}
		}
		r = Record{Request: req}
	}
	r.Instance = name
	return r, nil
}

// await waits, after systemd refused a second unit, until there is no job any more, or until the running
// one is the stop r. begun tells the two apart.
func (l Launcher) await(ctx context.Context, r Request) (begun bool, err error) {
	for since := l.now(); ; {
		up, id, err := l.unit(ctx, r.Instance)
		if err != nil {
			return false, err
		}
		if !up {
			return l.begun(r), nil // a short stop may have taken over and ended since the last look
		}
		rec, begun, err := l.offer(ctx, r, id)
		if begun || err != nil {
			return begun, err
		}
		waited := l.now().Sub(since)
		switch {
		case rec.live() && waited >= takeOverWait:
			return false, fmt.Errorf("the stop was not taken over within %s: %w", takeOverWait, &BusyError{Record: rec})
		case rec.live() || waited < settleWait:
		case r.Kind == KindStop:
			return false, nil // the last job may still send its notifications
		default:
			return false, &BusyError{Record: rec}
		}
		if l.Waiting != nil {
			l.Waiting(rec)
		}
		l.sleep(ctx, takeOverPoll)
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
}

// offer hands a stop to the job that was launched with an id, and refuses any other request. It returns
// the record of that job; nothing is done until that is live. begun means that the job is r already.
//
// All controls are written under the lock of the record, by a launcher that has looked at the one that
// is there: the file has room for one, and a stop that nobody took yet must not be replaced. It is
// waited for, and then this stop takes over from that one.
func (l Launcher) offer(ctx context.Context, r Request, id string) (rec Record, begun bool, err error) {
	unlock, err := l.Store.LockContext(ctx, r.Instance)
	if err != nil {
		return Record{}, false, err
	}
	defer unlock()
	if l.begun(r) {
		return Record{}, true, nil
	}
	rec, err = l.recordOf(r.Instance, id)
	if err != nil || !rec.live() {
		return rec, false, err
	}
	if r.Kind != KindStop || rec.Kind == KindStop && !rec.CountingDown() {
		return rec, false, &BusyError{Record: rec}
	}
	if l.pendingStop(rec) != nil { // this one, or another
		return rec, false, nil
	}
	return rec, false, l.Store.PutControl(r.Instance, Control{JobID: rec.ID, By: r.Actor, Stop: &r})
}

// pendingStop is the stop that was handed to a job and that it did not take yet. The lock of the record
// is held.
func (l Launcher) pendingStop(r Record) *Request {
	c, ok := l.Store.lookControl(r.Instance)
	if !ok || c.JobID != r.ID || c.Stop == nil || c.Stop.ID == r.ID { // the control of a takeover stays until the job ends
		return nil
	}
	return c.Stop
}

// begun reports whether a job has taken the request: it is the last one, or yet another stop has taken
// over from it.
func (l Launcher) begun(r Request) bool {
	if rec, _, err := l.Store.Load(r.Instance); err == nil && rec.ID == r.ID {
		return true
	}
	h, _ := l.Store.History(r.Instance, 0) // an unreadable one says nothing
	return slices.ContainsFunc(h, func(e Entry) bool { return e.ID == r.ID })
}

// withdraw takes a request back that could not be launched, so that nothing does it later. It reports
// that this came too late. The error says that this is not known: another process, which can be the job, kept
// the lock of the record. It goes on when ctx has ended.
func (l Launcher) withdraw(ctx context.Context, r Request) (begun bool, err error) {
	// Longer than a job asks systemd below that lock.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*l.timeout())
	defer cancel()
	unlock, err := l.Store.LockContext(ctx, r.Instance) // the runner reads the request under it
	if err == nil {
		defer unlock()
	}
	begun = l.begun(r)
	if c, ok := l.Store.lookControl(r.Instance); ok && !begun && c.Stop != nil && c.Stop.ID == r.ID {
		_, _ = l.Store.TakeControl(r.Instance, r.ID)
	}
	_, _ = l.Store.TakeRequest(r.ID) // the watchdog removes one that is left
	return begun, err
}

// run starts the unit of a job. Of the request only the id is on the command line, which everybody on the
// host can read.
func (l Launcher) run(ctx context.Context, name, id string) error {
	if err := checkName(name); err != nil {
		return err
	}
	err := l.StartUnit(ctx, UnitName(name), []string{
		"Restart=on-failure", "RestartPreventExitStatus=1", "RestartSec=2", "StartLimitIntervalSec=600",
		"StartLimitBurst=5", "KillMode=mixed", "TimeoutStopSec=90",
	}, "instance", "job", name, id)
	if err != nil {
		return fmt.Errorf("jobs: the job of %s was not started: %w", name, err)
	}
	return nil
}

// StartUnit runs a command of dzo as a transient unit with the given properties, and returns when systemd has
// started its process. Everybody on the host can read args.
func (l Launcher) StartUnit(ctx context.Context, unit string, properties []string, args ...string) error {
	var line []string
	if l.LC.UserMode {
		line = append(line, "--user")
	}
	line = append(line, "--quiet", "--collect", "--expand-environment=no", "--unit="+unit, "-p", "Type=exec")
	for _, p := range properties {
		line = append(line, "-p", p)
	}
	line = append(append(line, "--setenv="+instance.ServicePathEnv, "--", l.Bin), args...)
	if l.ConfigPath != "" {
		// The unit has another working directory.
		config, err := filepath.Abs(l.ConfigPath)
		if err != nil {
			return err
		}
		if config != defaultConfig {
			line = append(line, "--config", config)
		}
	}
	command := l.SystemdRun
	if command == "" {
		command = "systemd-run"
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout())
	defer cancel()
	cmd := exec.CommandContext(ctx, command, line...) //nolint:gosec // the command and the paths are the operator's, the callers check the rest
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if cerr := ctx.Err(); cerr != nil {
		err = cerr // it says more than "killed"
	}
	return fmt.Errorf("systemd-run: %w: %s", err, strings.TrimSpace(string(out)))
}

func (l Launcher) timeout() time.Duration {
	if l.Timeout > 0 {
		return l.Timeout
	}
	return defaultTimeout
}

func (l Launcher) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l Launcher) sleep(ctx context.Context, d time.Duration) {
	if l.Sleep != nil {
		l.Sleep(ctx, d)
		return
	}
	sleep(ctx, d)
}
