// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// TestMain makes the test binary the program of the job units of TestJobsWithRealSystemd too: the launcher
// starts it as "<binary> instance job <name> <id> --config <file>".
func TestMain(m *testing.M) {
	if len(os.Args) == 7 && os.Args[1] == "instance" && os.Args[2] == "job" {
		os.Exit(jobProcess(os.Args[3], os.Args[4], os.Args[6]))
	}
	os.Exit(m.Run())
}

// clockScale is how much faster the clock of these jobs runs: a minute of a countdown takes two seconds.
const clockScale = 30

// What Steps.Down of a job process does.
const (
	downHangs   = "hang"  // it finishes pointHook and hangs, but only the first process of a job
	downCrashes = "crash" // it finishes pointHook and kills its process, every time

	pointHook = "hook"

	// downLimit ends the hanging, if the test was killed.
	downLimit = 2 * time.Minute
)

// What a job process writes to its log beside the lines of the runner.
const (
	logDown  = "works on the server"
	logStart = "starts the server"
	logState = "the server is " // each time that it has changed
)

// jobConfig is the configuration file of a job process.
type jobConfig struct {
	DB    string    // of the jobs.Store
	Out   string    // the directory of the files below
	Epoch time.Time // when the scaled clock showed the right time
	Down  string
}

func (c jobConfig) logFile(name string) string  { return filepath.Join(c.Out, name+".log") }
func (c jobConfig) rconFile(name string) string { return filepath.Join(c.Out, name+".rcon") }

func (c jobConfig) now() time.Time { return c.Epoch.Add(time.Since(c.Epoch) * clockScale) }

// jobProcess does what `dzo instance job` does, with the same exit codes, for a server without a site.
func jobProcess(name, id, config string) int {
	var c jobConfig
	b, err := os.ReadFile(config) //nolint:gosec // written by the test
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	logf := func(f string, a ...any) { appendLine(c.logFile(name), fmt.Sprintf(f, a...)) }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	boot, err := jobs.BootID()
	if err != nil {
		logf("%v", err)
	}
	rec, err := jobs.Runner{
		Store: jobs.Store{Dir: c.DB}, Server: &loggedServer{Lifecycle: instance.Lifecycle{UserMode: true}, log: logf}, BootID: boot, Now: c.now, Log: logf,
		Sleep: func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d / clockScale)
			defer t.Stop()
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		},
		Steps: jobs.Steps{
			Dial: func(context.Context) (instance.Commander, error) { return rconLog(c.rconFile(name)), nil },
			Down: func(ctx context.Context, _ jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
				logf(logDown)
				first := !done(pointHook)
				if c.Down != "" {
					_ = finish(pointHook) // never fails
				}
				switch {
				case c.Down == downCrashes:
					_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				case c.Down == downHangs && first:
					ctx, cancel := context.WithTimeout(ctx, downLimit)
					defer cancel()
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, nil
			},
		},
	}.Run(ctx, name, id)
	switch {
	case err != nil:
		logf("ended with %v", err)
		if ctx.Err() != nil && rec.ID != "" {
			return 75
		}
		return 1
	case slices.Contains([]jobs.Phase{jobs.PhaseDone, jobs.PhaseCancelled}, rec.Phase):
		return 0
	}
	return 1
}

// loggedServer logs what the runner sees of the server and does to it, so that a test knows when a job has
// come to a point.
type loggedServer struct {
	instance.Lifecycle
	log func(string, ...any)

	mu   sync.Mutex
	last string
}

func (s *loggedServer) State(ctx context.Context, name string) (string, error) {
	state, err := s.Lifecycle.State(ctx, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && state != s.last {
		s.log(logState + state)
		s.last = state
	}
	return state, err
}

func (s *loggedServer) Start(ctx context.Context, name string) error {
	s.log(logStart)
	return s.Lifecycle.Start(ctx, name)
}

// rconLog is an RCon that writes the commands to a file.
type rconLog string

func (f rconLog) Command(_ context.Context, cmd string) (string, error) {
	appendLine(string(f), cmd)
	return "", nil
}

func appendLine(file, line string) {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // in the directory of the test
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	_, _ = fmt.Fprintln(f, line) // a missing line fails the test
	_ = f.Close()
}
