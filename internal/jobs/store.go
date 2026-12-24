// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/bzed/dayz-server-operator/internal/cache"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

// The directories below Store.Dir, and the suffixes of the files of a server. No suffix (with or
// without lockSuffix) ends in another one, so that no server name can make two of its files, or a
// file of another server, the same.
const (
	jobsDir        = "jobs"
	requestsDir    = "jobs/requests"
	maintenanceDir = "maintenance"
	restartsDir    = "restarts"

	recordSuffix  = ".json"
	logSuffix     = ".log"
	controlSuffix = ".control"
	historySuffix = ".jsonl"
	lockSuffix    = ".lock"

	startLock    = "jobs/.start.lock" // no server name starts with a dot
	watchdogLock = "jobs/.watchdog.lock"
)

const (
	fileMode = 0o600
	dirMode  = 0o750
	maxFile  = 16 << 20 // read limit, far above a full history
)

// Store reads and writes the files of the jobs. It creates nothing outside Dir, and nothing at all
// before the first write or lock.
type Store struct {
	Dir string // paths.db
}

// errNoDir is the error of a write with a Store without a Dir, which would go to the working directory.
var errNoDir = errors.New("jobs: no directory")

// errBroken marks a file that was read but has no usable content.
var errBroken = errors.New("broken file")

// checkName refuses a server name that is not one visible path element, or that a command would read as
// a flag.
func checkName(name string) error {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\\x00\n") {
		return fmt.Errorf("jobs: invalid server name %q", name)
	}
	return nil
}

// serverFile is the path, relative to Dir, of one file of a server.
func serverFile(dir, name, suffix string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	return path.Join(dir, name+suffix), nil
}

func (s Store) path(rel string) string { return filepath.Join(s.Dir, filepath.FromSlash(rel)) }

// read returns the content of a file; found is false, without an error, if it is not there.
func (s Store) read(rel string) (data []byte, found bool, err error) {
	root, err := os.OpenRoot(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("jobs: %w", err)
	}
	defer func() { _ = root.Close() }() // only read from
	data, err = safefs.ReadFile(root, rel, maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("jobs: %w", err)
	}
	return data, true, nil
}

func (s Store) readJSON(rel string, v any) (found bool, err error) {
	data, found, err := s.read(rel)
	if err != nil || !found {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("jobs: %s: %w: %w", rel, errBroken, err)
	}
	return true, nil
}

// write replaces a file atomically and durably, mode 0600; missing directories get mode 0750.
func (s Store) write(rel string, data []byte) error {
	if s.Dir == "" {
		return errNoDir
	}
	if err := os.MkdirAll(s.Dir, dirMode); err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	defer func() { _ = root.Close() }() // the write reports its own errors
	if err := safefs.WriteFileSync(root, rel, data, fileMode); err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	return nil
}

func (s Store) writeJSON(rel string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("jobs: %s: %w", rel, err)
	}
	return s.write(rel, append(data, '\n'))
}

// unlink deletes a file durably; one that is not there is an error wrapping fs.ErrNotExist.
func (s Store) unlink(rel string) error {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	defer func() { _ = root.Close() }() // the removal reports its own errors
	if err := safefs.RemoveSync(root, rel); err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	return nil
}

// remove is unlink for a file that may be missing.
func (s Store) remove(rel string) error {
	if err := s.unlink(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// flock locks the lock file of rel. Lock files are never removed: a waiter would then hold the lock
// of a file that is gone, beside the holder of the new one.
func (s Store) flock(rel string) (unlock func(), err error) {
	if s.Dir == "" {
		return nil, errNoDir
	}
	file := s.path(rel + lockSuffix)
	if err := os.MkdirAll(filepath.Dir(file), dirMode); err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	unlock, err = cache.Flock(file)
	if err != nil {
		return nil, fmt.Errorf("jobs: %s: %w", rel, err)
	}
	return unlock, nil
}

// Lock blocks until it holds the lock of the record of a server; take it to read, change and save
// the record. No method of the Store takes it, so all of them work while it is held. It is not
// reentrant.
func (s Store) Lock(name string) (unlock func(), err error) {
	rel, err := serverFile(jobsDir, name, recordSuffix)
	if err != nil {
		return nil, err
	}
	return s.flock(rel)
}

// lockPoll is how often LockContext tries.
const lockPoll = 50 * time.Millisecond

// LockContext is Lock for a caller that must not wait for ever: it gives up when ctx ends.
func (s Store) LockContext(ctx context.Context, name string) (unlock func(), err error) {
	rel, err := serverFile(jobsDir, name, recordSuffix)
	if err != nil {
		return nil, err
	}
	for {
		unlock, ok, err := s.tryLock(rel + lockSuffix)
		if ok || err != nil {
			return unlock, err
		}
		if sleep(ctx, lockPoll); ctx.Err() != nil {
			return nil, fmt.Errorf("jobs: another process holds the lock of the record of %s: %w", name, ctx.Err())
		}
	}
}

// Load returns the record of a server; found is false if it has none.
func (s Store) Load(name string) (r Record, found bool, err error) {
	rel, err := serverFile(jobsDir, name, recordSuffix)
	if err != nil {
		return Record{}, false, err
	}
	found, err = s.readJSON(rel, &r)
	if !found {
		return Record{}, false, err
	}
	return r, true, nil
}

// Save writes the record of the server r.Instance.
func (s Store) Save(r Record) error {
	rel, err := serverFile(jobsDir, r.Instance, recordSuffix)
	if err != nil {
		return err
	}
	return s.writeJSON(rel, r)
}

// LogPath is the log of the last job of a server, "" for an invalid name.
func (s Store) LogPath(name string) string {
	rel, err := serverFile(jobsDir, name, logSuffix)
	if err != nil {
		return ""
	}
	return s.path(rel)
}

func requestFile(id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("jobs: invalid job id %q", id)
	}
	return path.Join(requestsDir, id+recordSuffix), nil
}

// PutRequest writes the request of a job that is about to be launched.
func (s Store) PutRequest(r Request) error {
	if err := checkName(r.Instance); err != nil {
		return err
	}
	rel, err := requestFile(r.ID)
	if err != nil {
		return err
	}
	return s.writeJSON(rel, r)
}

// PeekRequest reads a request and leaves it there.
func (s Store) PeekRequest(id string) (Request, error) {
	rel, err := requestFile(id)
	if err != nil {
		return Request{}, err
	}
	var r Request
	found, err := s.readJSON(rel, &r)
	if err != nil {
		return Request{}, err
	}
	if !found {
		return Request{}, fmt.Errorf("jobs: request %s: %w", id, fs.ErrNotExist)
	}
	return r, nil
}

// TakeRequest reads and removes a request. Of two callers only one gets it.
func (s Store) TakeRequest(id string) (Request, error) {
	r, err := s.PeekRequest(id)
	if err != nil {
		return Request{}, err
	}
	rel, err := requestFile(id)
	if err != nil {
		return Request{}, err
	}
	// Not s.remove: a file that is already gone was taken by someone else.
	if err := s.unlink(rel); err != nil {
		return Request{}, err
	}
	return r, nil
}

// PutControl sends a control to the job of a server; it replaces one that was not taken yet.
func (s Store) PutControl(name string, c Control) error {
	rel, err := serverFile(jobsDir, name, controlSuffix)
	if err != nil {
		return err
	}
	unlock, err := s.flock(rel)
	if err != nil {
		return err
	}
	defer unlock()
	return s.writeJSON(rel, c)
}

// TakeControl removes the control of a server and returns it if it is meant for the job jobID. One
// for another job, or one with a broken content, is dropped. One that could not be read stays for
// the next call.
func (s Store) TakeControl(name, jobID string) (Control, bool) {
	return s.control(name, jobID, true)
}

// PeekControl is TakeControl, but the control of the job jobID stays. A job that saves what it was
// told before it takes the control does not lose it in a crash.
func (s Store) PeekControl(name, jobID string) (Control, bool) {
	return s.control(name, jobID, false)
}

// lookControl reads the control of a server, for whichever job it is, and leaves it there.
func (s Store) lookControl(name string) (c Control, found bool) {
	rel, err := serverFile(jobsDir, name, controlSuffix)
	if err != nil {
		return Control{}, false
	}
	found, err = s.readJSON(rel, &c)
	return c, err == nil && found
}

func (s Store) control(name, jobID string, take bool) (Control, bool) {
	rel, err := serverFile(jobsDir, name, controlSuffix)
	if err != nil {
		return Control{}, false
	}
	// Asked every second: without a control there is nothing to lock.
	if _, err := os.Lstat(s.path(rel)); err != nil {
		return Control{}, false
	}
	unlock, err := s.flock(rel)
	if err != nil {
		return Control{}, false // it stays for the next call
	}
	defer unlock()
	var c Control
	found, err := s.readJSON(rel, &c)
	if err != nil && !errors.Is(err, errBroken) && !errors.Is(err, safefs.ErrNotRegular) && !errors.Is(err, safefs.ErrTooLarge) {
		return Control{}, false
	}
	// A stop that has taken over is known by its own id as well.
	mine := err == nil && found && (c.JobID == jobID || c.Stop != nil && c.Stop.ID == jobID)
	if take || !mine {
		// A control that cannot be removed is still honoured: better twice than a lost cancel.
		_ = s.remove(rel)
	}
	if !mine {
		return Control{}, false
	}
	return c, true
}

// tryStart takes the lock that lets one staggered job at a time start its server; ok is false while
// another job has it. It goes with the process that holds it.
func (s Store) tryStart() (unlock func(), ok bool, err error) { return s.tryLock(startLock) }

// LockWatchdog takes the lock of the watchdog; ok is false while another one has it.
func (s Store) LockWatchdog() (unlock func(), ok bool, err error) { return s.tryLock(watchdogLock) }

// tryLock locks a lock file without waiting.
func (s Store) tryLock(rel string) (unlock func(), ok bool, err error) {
	if s.Dir == "" {
		return nil, false, errNoDir
	}
	file := s.path(rel)
	if err := os.MkdirAll(filepath.Dir(file), dirMode); err != nil {
		return nil, false, fmt.Errorf("jobs: %w", err)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, fileMode) //nolint:gosec // paths.db and a constant name
	if err != nil {
		return nil, false, fmt.Errorf("jobs: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close() // nothing was written
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("jobs: %s: %w", rel, err)
	}
	return func() { _ = f.Close() }, true, nil // closing it unlocks
}

// Forget removes everything of a removed server but the lock files. Nothing may run for the server.
func (s Store) Forget(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	var errs []error
	for _, rel := range []string{
		path.Join(jobsDir, name+recordSuffix),
		path.Join(jobsDir, name+logSuffix),
		path.Join(jobsDir, name+controlSuffix),
		path.Join(maintenanceDir, name+recordSuffix),
		path.Join(restartsDir, name+historySuffix),
	} {
		errs = append(errs, s.remove(rel))
	}
	return errors.Join(append(errs, s.forgetRequests(name))...)
}

func (s Store) forgetRequests(name string) error {
	return s.eachRequest(func(rel string, r Request, _ fs.DirEntry) error {
		if r.Instance != name {
			return nil
		}
		return s.remove(rel)
	})
}

// eachRequest calls f for every file of a request. One that cannot be read (a temporary file, one just
// taken) is a request of no server.
func (s Store) eachRequest(f func(rel string, r Request, e fs.DirEntry) error) error {
	entries, err := os.ReadDir(s.path(requestsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	var errs []error
	for _, e := range entries {
		rel := path.Join(requestsDir, e.Name())
		var r Request
		if found, err := s.readJSON(rel, &r); err != nil || !found {
			r = Request{}
		}
		errs = append(errs, f(rel, r, e))
	}
	return errors.Join(errs...)
}

// Names lists the servers that have a record, a request or a maintenance mark, sorted.
func (s Store) Names() ([]string, error) {
	var names []string
	add := func(name string) {
		if checkName(name) == nil {
			names = append(names, name)
		}
	}
	var errs []error
	for _, dir := range []string{jobsDir, maintenanceDir} {
		entries, err := os.ReadDir(s.path(dir))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("jobs: %w", err))
		}
		for _, e := range entries {
			if name, ok := strings.CutSuffix(e.Name(), recordSuffix); ok {
				add(name)
			}
		}
	}
	errs = append(errs, s.eachRequest(func(_ string, r Request, _ fs.DirEntry) error {
		add(r.Instance)
		return nil
	}))
	slices.Sort(names)
	return slices.Compact(names), errors.Join(errs...)
}
