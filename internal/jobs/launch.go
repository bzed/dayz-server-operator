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
)

const (
	// defaultConfig is where dzo looks for its configuration without --config.
	defaultConfig = "/etc/dzo/config.yaml"
	// maxLaunches is how often a launch tries again after a job that was in its way.
	maxLaunches = 3
	// takeOverWait is how long a stop waits until the running job is that stop, and any launch for a job
	// that is just ending.
	takeOverWait = 10 * time.Second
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

// BusyError says that a job runs for the server already. Its record is the last one that was saved: a
// final or an empty one means that the job is just beginning or ending.
type BusyError struct{ Record Record }

func (e *BusyError) Error() string {
	r := e.Record
	if r.ID == "" || r.Final() {
		return fmt.Sprintf("a job of %s is just beginning or ending", r.Instance)
	}
	why := string(r.Reason)
	if r.Actor != "" {
		why += " by " + r.Actor
	}
	return fmt.Sprintf("a %s of %s is running (%s, %s)", r.Kind, r.Instance, r.Phase, why)
}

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
}

// UnitName is the unit of the job of a server. There is one name per server, so that systemd refuses a
// second job.
func UnitName(name string) string { return "dzo-job@" + name + ".service" }

// Launch starts a job under a new id, which it returns. If a job runs already, that is a *BusyError,
// but a stop takes the running job over unless the server is stopping for good already. No error means
// that systemd started the process of the job, or that the running job became the stop.
//
// It takes the lock of the record; do not hold it.
func (l Launcher) Launch(ctx context.Context, r Request) (id string, err error) {
	r.ID, r.Created = NewID(), l.now()
	if err := r.validate(r.Instance); err != nil {
		return "", err
	}
	if err := l.Store.PutRequest(r); err != nil {
		return "", err
	}
	if err := l.launch(ctx, r); err != nil && !l.withdraw(r) {
		return "", err
	}
	return r.ID, nil
}

func (l Launcher) launch(ctx context.Context, r Request) error {
	for try := 1; ; try++ {
		err := l.run(ctx, r.Instance, r.ID)
		if err == nil || ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		begun, werr := l.await(ctx, r)
		var busy *BusyError
		switch {
		case errors.As(werr, &busy):
			return werr
		case werr != nil:
			return errors.Join(err, werr)
		case begun:
			// A job that was taken over does not read the request.
			_, _ = l.Store.TakeRequest(r.ID)
			return nil
		case try == maxLaunches:
			return err
		}
	}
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
	unlock, err := l.Store.Lock(name)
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
	if l.pendingStop(r) != nil {
		return Record{}, fmt.Errorf("%w: a stop is taking over", ErrStaleJob)
	}
	switch {
	case id != "" && id != r.ID:
		// A job that has just been launched has no record yet. It looks for a control at its start.
		req, err := l.Store.PeekRequest(id)
		if err != nil || req.Instance != name {
			return Record{}, ErrStaleJob
		}
		r = Record{Request: req}
	case id == "" && (r.ID == "" || r.Final()):
		return Record{}, busy
	case !r.CountingDown():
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
	if err := checkName(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout())
	defer cancel()
	state, err := l.LC.UnitState(ctx, UnitName(name))
	if err != nil {
		return nil, fmt.Errorf("jobs: it is not known whether a job of %s runs: %w", name, err)
	}
	if instance.Down(state) {
		return nil, nil
	}
	r, _, err := l.Store.Load(name)
	if err != nil {
		return nil, err
	}
	r.Instance = name
	return &BusyError{Record: r}, nil
}

// await waits, after systemd refused a second unit, until there is no job any more, or until the running
// one is the stop r. begun tells the two apart.
func (l Launcher) await(ctx context.Context, r Request) (begun bool, err error) {
	for end := l.now().Add(takeOverWait); ; {
		busy, err := l.Busy(ctx, r.Instance)
		if err != nil {
			return false, err
		}
		if busy == nil {
			return l.begun(r), nil // a short stop may have taken over and ended since the last look
		}
		running, begun, err := l.offer(r)
		if begun || err != nil {
			return begun, err
		}
		if !l.now().Before(end) {
			switch {
			case r.Kind != KindStop:
				return false, busy
			case running:
				return false, fmt.Errorf("the stop was not taken over within %s: %w", takeOverWait, busy)
			}
			return false, nil // the last job still sends its notifications
		}
		l.sleep(ctx, takeOverPoll)
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
}

// offer hands a stop to the running job, and refuses any other request. begun means that the job is r
// already. running is false while there is only the record of an ended job.
//
// All controls are written under the lock of the record, by a launcher that has looked at the one that
// is there: the file has room for one, and a stop that nobody took yet must not be replaced. It is
// waited for, and then this stop takes over from that one.
func (l Launcher) offer(r Request) (running, begun bool, err error) {
	unlock, err := l.Store.Lock(r.Instance)
	if err != nil {
		return false, false, err
	}
	defer unlock()
	if l.begun(r) {
		return true, true, nil
	}
	rec, found, err := l.Store.Load(r.Instance)
	if err != nil {
		return false, false, err
	}
	if !found || rec.Final() {
		return false, false, nil
	}
	if r.Kind != KindStop || rec.Kind == KindStop && !rec.CountingDown() {
		return true, false, &BusyError{Record: rec}
	}
	if l.pendingStop(rec) != nil { // this one, or another
		return true, false, nil
	}
	return true, false, l.Store.PutControl(r.Instance, Control{JobID: rec.ID, By: r.Actor, Stop: &r})
}

// pendingStop is the stop that was handed to a job and that it did not take yet. The lock of the record
// is held.
func (l Launcher) pendingStop(r Record) *Request {
	c, ok := l.Store.PeekControl(r.Instance, r.ID)
	if !ok || c.Stop == nil || c.Stop.ID == r.ID { // the control of a takeover stays until the job ends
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
// that this came too late.
func (l Launcher) withdraw(r Request) (begun bool) {
	if unlock, err := l.Store.Lock(r.Instance); err == nil { // the runner reads the request under it
		defer unlock()
	}
	if rec, found, err := l.Store.Load(r.Instance); err == nil && found {
		if stop := l.pendingStop(rec); stop != nil && stop.ID == r.ID {
			_, _ = l.Store.TakeControl(r.Instance, rec.ID)
		}
	}
	begun = l.begun(r)
	_, _ = l.Store.TakeRequest(r.ID) // the watchdog removes one that is left
	return begun
}

// run starts the unit of a job. Of the request only the id is on the command line: systemd expands
// variables there.
func (l Launcher) run(ctx context.Context, name, id string) error {
	if err := checkName(name); err != nil {
		return err
	}
	var args []string
	if l.LC.UserMode {
		args = append(args, "--user")
	}
	args = append(args, "--quiet", "--collect", "--unit="+UnitName(name))
	for _, p := range []string{
		"Type=exec", "Restart=on-failure", "RestartPreventExitStatus=1", "RestartSec=2", "StartLimitIntervalSec=600",
		"StartLimitBurst=5", "KillMode=mixed", "TimeoutStopSec=90",
	} {
		args = append(args, "-p", p)
	}
	args = append(args, "--setenv="+instance.ServicePathEnv, "--", l.Bin, "instance", "job", name, id)
	if l.ConfigPath != "" {
		// The unit has another working directory.
		config, err := filepath.Abs(l.ConfigPath)
		if err != nil {
			return fmt.Errorf("jobs: %w", err)
		}
		if config != defaultConfig {
			args = append(args, "--config", config)
		}
	}
	command := l.SystemdRun
	if command == "" {
		command = "systemd-run"
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout())
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...) //nolint:gosec // the command and the paths are the operator's, the name and the id are checked
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if cerr := ctx.Err(); cerr != nil {
		err = cerr // it says more than "killed"
	}
	return fmt.Errorf("jobs: the job of %s was not started: systemd-run: %w: %s", name, err, strings.TrimSpace(string(out)))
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
