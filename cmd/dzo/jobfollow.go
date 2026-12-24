// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// followPoll is how often a command that follows a job looks at its log and its record.
	followPoll = 250 * time.Millisecond
	// unitPolls is how many of these looks go by between two questions to systemd.
	unitPolls = 8
	// followPatience is how long a command goes on that gets no answer from systemd or from the record.
	followPatience = time.Minute
	// cancelPatience is how long a job may take to follow a cancel. A hanging RCon holds up the notice to
	// the players and the unlock.
	cancelPatience = 2 * time.Minute
	// endWait is how long a command waits for the unit of a job that has ended.
	endWait = 5 * time.Second

	exitInterrupted = 130 // as of a program that SIGINT ended

	maxActor        = 64       // bytes
	maxAnnounceText = 400      // bytes, see jobs.Timeline
	maxLogLine      = 64 << 10 // a longer one is printed in pieces
)

// launcherOf builds the launcher of the jobs from the flags of a command, see lifecycleOf.
func launcherOf(cmd *cobra.Command, cfg *config.Config, configPath string) jobs.Launcher {
	l := jobs.Launcher{Store: jobs.Store{Dir: cfg.Paths.DB}, LC: lifecycleOf(cmd), Bin: cfg.Binary, ConfigPath: configPath}
	if s, err := cmd.Flags().GetString("systemd-run"); err == nil {
		l.SystemdRun = s
	}
	return l
}

func systemdRunFlag(cmd *cobra.Command) {
	cmd.Flags().String("systemd-run", "", "systemd-run binary to run")
	_ = cmd.Flags().MarkHidden("systemd-run") // it fails only for an unknown flag
}

// countdownFlags are the flags of a countdown. What is not given comes from the configuration.
type countdownFlags struct {
	minutes, lock, kick int
	text                string
}

// add adds the flags; what names the end of the countdown.
func (f *countdownFlags) add(cmd *cobra.Command, what, defaultText string) {
	cmd.Flags().IntVar(&f.minutes, "minutes", 0, "start the countdown this many minutes before the "+what+" (default: restarts.announce.minutes)")
	cmd.Flags().IntVar(&f.lock, "lock", 0, "lock the server this many minutes before the "+what+" (default: restarts.announce.lock, lowered to fit)")
	cmd.Flags().IntVar(&f.kick, "kick", 0, "kick the players this many minutes before the "+what+" (default: restarts.announce.kick, lowered to fit)")
	cmd.Flags().StringVar(&f.text, "text", "", "announcement text (default: "+defaultText+")")
}

// given reports whether any of the flags was used.
func (f *countdownFlags) given(cmd *cobra.Command) bool {
	return slices.ContainsFunc([]string{"minutes", "lock", "kick"}, cmd.Flags().Changed) || f.text != ""
}

// timeline is the countdown of a job: a, with the given numbers in place of its own, and with text unless
// another one was given.
func (f *countdownFlags) timeline(cmd *cobra.Command, a site.Announce, text string) jobs.Timeline {
	minutes, lock, kick := cmd.Flags().Changed("minutes"), cmd.Flags().Changed("lock"), cmd.Flags().Changed("kick")
	t := configuredTimeline(a.Minutes, a.Lock, a.Kick, text)
	if minutes {
		t.Minutes = f.minutes
	}
	if lock {
		t.Lock = f.lock
	}
	if kick {
		t.Kick = f.kick
	}
	if f.text != "" {
		t.Text = f.text
	}
	return fitted(t, lock, kick)
}

// configuredTimeline is a countdown of the configuration, in the form that a job takes.
func configuredTimeline(minutes, lock, kick int, text string) jobs.Timeline {
	return fitted(jobs.Timeline{Minutes: minutes, Lock: lock, Kick: kick, Text: oneLine(text, maxAnnounceText)}, false, false)
}

// fitted lowers the lock and the kick to the other numbers, unless they were given. The lock is never
// later than the kick, which locks the server too.
func fitted(t jobs.Timeline, lockGiven, kickGiven bool) jobs.Timeline {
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

// oneLine is a text without control characters, cut to limit bytes. White space becomes one space.
func oneLine(s string, limit int) string {
	s = printable(strings.Join(strings.Fields(s), " "))
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	return s
}

// printable is a text that does nothing to a terminal but fill it. Tabs stay.
func printable(s string) string {
	return strings.Map(func(r rune) rune { // which also replaces invalid UTF-8
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// actor is the person who runs dzo, for the record of a job.
func actor() string {
	if name := oneLine(os.Getenv("USER"), maxActor); name != "" {
		return name
	}
	uid := strconv.Itoa(os.Getuid())
	if u, err := user.LookupId(uid); err == nil && oneLine(u.Username, maxActor) != "" {
		return oneLine(u.Username, maxActor)
	}
	return "uid " + uid
}

// byHand is a request of the person who runs dzo.
func byHand(name string, kind jobs.Kind) jobs.Request {
	return jobs.Request{Instance: name, Kind: kind, Reason: jobs.ReasonManual, Actor: actor(), Source: "cli"}
}

// launchJob starts a job and returns its id.
func launchJob(ctx context.Context, cfg *config.Config, l jobs.Launcher, r jobs.Request) (string, error) {
	id, err := l.Launch(ctx, r)
	if err != nil {
		return "", withHint(err)
	}
	// An older dzo cancelled a countdown with this file, and nothing removed it when none ran.
	_ = os.Remove(filepath.Join(cfg.Paths.Instances, r.Instance, "runtime", "restart-cancel"))
	return id, nil
}

// withHint adds to the error about a countdown in the way how to end it.
func withHint(err error) error {
	var busy *jobs.BusyError
	if errors.As(err, &busy) && busy.Record.CountingDown() {
		return fmt.Errorf("%w; %s ends it", err, cancelCommand(busy.Record))
	}
	return err
}

func cancelCommand(r jobs.Record) string {
	verb := "restart"
	if r.Kind == jobs.KindStop {
		verb = "stop"
	}
	return "dzo " + verb + " " + r.Instance + " --cancel"
}

// interruptible is the context of a command that follows a job: an interrupt ends the following, and the
// command says that the job goes on.
func interruptible(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
}

// silent keeps cobra from printing an error that is only an exit code.
func silent(cmd *cobra.Command, err error) error {
	var code *exitCodeErr
	cmd.SilenceErrors = errors.As(err, &code)
	return err
}

// launchAndFollow is a command that is one job.
func launchAndFollow(cmd *cobra.Command, cfg *config.Config, configPath string, r jobs.Request) error {
	ctx, stop := interruptible(cmd)
	defer stop()
	l := launcherOf(cmd, cfg, configPath)
	id, err := launchJob(ctx, cfg, l, r)
	if err != nil {
		return err
	}
	return silent(cmd, followJob(ctx, cmd, l, r.Instance, id))
}

// launchEvery launches a job for each server, and then follows all of them. A server that fails does not
// stop the others. With atOnce nobody waits for the launch of another.
func launchEvery(cmd *cobra.Command, cfg *config.Config, configPath string, names []string, atOnce bool, request func(name string) (jobs.Request, error)) error {
	ctx, stop := interruptible(cmd)
	defer stop()
	l := launcherOf(cmd, cfg, configPath)
	ids := make([]string, len(names))
	launch := func(i int) error {
		r, err := request(names[i])
		if err == nil {
			ids[i], err = launchJob(ctx, cfg, l, r)
		}
		return err
	}
	return everyServer(ctx, cmd, names, atOnce, launch, func(i int) error { return followJob(ctx, cmd, l, names[i], ids[i]) })
}

// everyServer does first, and then beside each other the rest, for each server. The error of one is
// printed when it happens.
func everyServer(ctx context.Context, cmd *cobra.Command, names []string, atOnce bool, first, rest func(i int) error) error {
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed int
	)
	do := func(i int, step func(i int) error) (ok bool) {
		err := step(i)
		if err == nil {
			return true
		}
		mu.Lock()
		defer mu.Unlock()
		failed++
		var code *exitCodeErr
		if !errors.As(err, &code) {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %v\n", names[i], err)
		}
		return false
	}
	for i := range names {
		if atOnce {
			wg.Go(func() { _ = do(i, first) && do(i, rest) })
		} else if do(i, first) {
			wg.Go(func() { do(i, rest) })
		}
	}
	wg.Wait()
	switch {
	case failed > 0 && ctx.Err() != nil:
		return silent(cmd, &exitCodeErr{code: exitInterrupted})
	case failed > 0:
		return fmt.Errorf("%d instance(s) failed", failed)
	}
	return nil
}

// followJob prints the log of a job until it has ended, and then what came of it. A cancelled job is no
// error. When ctx ends, it leaves the job alone and says how to end it.
func followJob(ctx context.Context, cmd *cobra.Command, l jobs.Launcher, name, id string) error {
	rec, err := awaitJob(ctx, cmd, l, name, id)
	if err != nil {
		return err
	}
	return reportJob(cmd, rec)
}

// awaitJob is followJob without the report. It returns the end of the job.
func awaitJob(ctx context.Context, cmd *cobra.Command, l jobs.Launcher, name, id string) (jobs.Record, error) {
	log := logTail{path: l.Store.LogPath(name), line: func(s string) { say(cmd.OutOrStdout(), name, "%s", s) }}
	var last jobs.Record
	last.Request, _ = l.Store.PeekRequest(id) // until there is a record
	last.Instance = name
	runs := id
	rec, err := watchJob(ctx, l, name, id, func(r jobs.Record) error {
		if r.ID != runs {
			say(cmd.ErrOrStderr(), name, "%s takes over", describe(r))
			runs = r.ID
		}
		last = r
		log.read(r.Final())
		return nil
	})
	if err != nil && ctx.Err() != nil {
		say(cmd.ErrOrStderr(), name, "%s", goesOn(last))
		return rec, &exitCodeErr{code: exitInterrupted}
	}
	return rec, err
}

// watchJob looks at a job until it has ended, and returns its end. see gets the record of every look, and
// ends the watch with an error. If a stop takes the job over, see gets that one's record, also to its end;
// then the job itself was not done, which is an error.
//
// It does not wait for a job that is gone: without a unit only the watchdog goes on with a record.
func watchJob(ctx context.Context, l jobs.Launcher, name, id string, see func(jobs.Record) error) (jobs.Record, error) {
	var (
		last    jobs.Record // no phase before the job began
		launch  = id        // of its process, see jobs.Record.LaunchID
		unitErr error
		silence time.Time // since then there is no answer
	)
	for n := 0; ; n++ {
		rec, past, err := lookAtJob(l.Store, name, id, launch)
		switch {
		case err != nil:
		case rec.Phase != "":
			last, launch = rec, rec.LaunchID
			if err := see(rec); err != nil {
				return rec, err
			}
			if rec.Final() && rec.ID != id {
				return rec, replacedBy(l.Store, name, id, rec)
			}
			if rec.Final() {
				return rec, nil
			}
		case last.Phase != "" && last.ID != id:
			return last, replacedBy(l.Store, name, id, last)
		case past.Final():
			return past, nil
		case last.Phase != "":
			return last, fmt.Errorf("the %s of %s was in the phase %s, and now there is another job; how it ended is not known", last.Kind, name, last.Phase)
		}
		if n%unitPolls == 0 {
			var gone bool
			if gone, unitErr = unitGone(ctx, l, name, id, launch); gone {
				// A job saves its end before its unit goes.
				if rec, past, err := lookAtJob(l.Store, name, id, launch); err == nil && (rec.Final() || past.Final()) {
					continue
				}
				return last, diedJob(name, last)
			}
		}
		switch err = errors.Join(err, unitErr); {
		case err == nil:
			silence = time.Time{}
		case silence.IsZero():
			silence = time.Now()
		case time.Since(silence) >= followPatience:
			return last, fmt.Errorf("it is not known whether the job of %s goes on: %w", name, err)
		}
		if err := pause(ctx, followPoll); err != nil {
			return last, err
		}
	}
}

// lookAtJob returns the record of a server while it is that of the job, or of a stop that took over its
// process. Otherwise past is what the history says about the job. Neither has a phase for a job that has not
// begun.
func lookAtJob(s jobs.Store, name, id, launch string) (rec, past jobs.Record, err error) {
	rec, _, err = s.Load(name)
	if err != nil || rec.ID == id || launch != "" && rec.LaunchID == launch {
		return rec, jobs.Record{}, err
	}
	h, err := s.History(name, 0)
	if i := slices.IndexFunc(h, func(e jobs.Entry) bool { return e.ID == id }); i >= 0 {
		e := h[i]
		past = jobs.Record{Phase: e.Result, Error: e.Error, EndedBy: e.EndedBy}
		past.ID, past.Instance, past.Kind, past.Reason, past.Actor = id, name, e.Kind, e.Reason, e.Actor
	}
	return jobs.Record{}, past, err
}

// unitGone reports whether systemd has no unit of the job any more.
func unitGone(ctx context.Context, l jobs.Launcher, name, id, launch string) (bool, error) {
	busy, err := l.Busy(ctx, name)
	if err != nil || busy == nil {
		return err == nil, err
	}
	r := busy.Record
	return r.ID != "" && r.ID != id && r.LaunchID != launch, nil
}

// diedJob is the error about a job that has no unit, and no end.
func diedJob(name string, last jobs.Record) error {
	if last.Phase == "" {
		return fmt.Errorf("the job of %s ended before it began, see journalctl --user -u %s", name, jobs.UnitName(name))
	}
	return fmt.Errorf("the %s of %s died in the phase %s; the watchdog goes on with it, see dzo status %s", last.Kind, name, last.Phase, name)
}

// replacedBy is the error about a job that a stop took over.
func replacedBy(s jobs.Store, name, id string, by jobs.Record) error {
	kind := "job"
	if _, past, _ := lookAtJob(s, name, id, ""); past.Kind != "" {
		kind = string(past.Kind)
	}
	err := fmt.Errorf("the %s of %s was replaced by %s", kind, name, describe(by))
	if by.Phase == jobs.PhaseFailed || by.Phase == jobs.PhaseInterrupted {
		return fmt.Errorf("%w, which failed: %s", err, printable(by.Error))
	}
	return err
}

// describe names a job and who wanted it.
func describe(r jobs.Record) string {
	why := string(r.Reason)
	if r.Actor != "" {
		why += " by " + printable(r.Actor)
	}
	return fmt.Sprintf("a %s (%s)", r.Kind, why)
}

// reportJob says how a job ended. Only one that was done or cancelled is no error.
func reportJob(cmd *cobra.Command, r jobs.Record) error {
	if r.Note != "" {
		say(cmd.OutOrStdout(), r.Instance, "note: %s", printable(r.Note))
	}
	switch r.Phase {
	case jobs.PhaseDone:
		if len(r.Installed) > 0 {
			say(cmd.OutOrStdout(), r.Instance, "installed %s", printable(strings.Join(r.Installed, ", ")))
		}
		say(cmd.OutOrStdout(), r.Instance, "the %s is done", r.Kind)
		return nil
	case jobs.PhaseCancelled:
		by := ""
		if r.EndedBy != "" {
			by = " by " + printable(r.EndedBy)
		}
		say(cmd.OutOrStdout(), r.Instance, "the %s was cancelled%s", r.Kind, by)
		if r.Error != "" { // the unlock failed
			say(cmd.ErrOrStderr(), r.Instance, "warning: %s; to let the players in: dzo rcon exec --instance %s '#unlock'", printable(r.Error), r.Instance)
		}
		return nil
	case jobs.PhaseInterrupted:
		return fmt.Errorf("the %s of %s was interrupted: %s", r.Kind, r.Instance, printable(r.Error))
	}
	return fmt.Errorf("the %s of %s failed: %s", r.Kind, r.Instance, printable(r.Error))
}

// say prints one line about a server.
func say(w io.Writer, name, format string, a ...any) {
	_, _ = fmt.Fprintf(w, "%s: %s\n", name, fmt.Sprintf(format, a...))
}

// goesOn says that nobody follows a job any more, and how to end it.
func goesOn(r jobs.Record) string {
	kind := string(r.Kind)
	if kind == "" {
		kind = "job"
	}
	text := "the " + kind + " goes on"
	switch {
	case r.Kind != jobs.KindStart && (r.Phase == "" || r.CountingDown()):
		return text + "; " + cancelCommand(r) + " ends it"
	case r.Kind != jobs.KindStop:
		return text + "; dzo stop " + r.Instance + " stops the server"
	}
	return text
}

// logTail prints the lines that come to a file. It begins at the start, and again if the file got shorter.
type logTail struct {
	path string
	line func(string)
	pos  int64
	rest string // of a line that has no end yet
}

// read prints the new lines. last also prints one without an end. What cannot be read is not worth an
// error: the record says how the job ended.
func (t *logTail) read(last bool) {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }() // only read from
	fi, err := f.Stat()
	if err != nil {
		return
	}
	if fi.Size() < t.pos {
		t.pos, t.rest = 0, ""
	}
	buf := make([]byte, maxLogLine)
	for t.pos < fi.Size() {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), fi.Size()-t.pos)], t.pos)
		t.pos += int64(n)
		t.print(string(buf[:n]))
		if err != nil {
			break
		}
	}
	if last && t.rest != "" {
		t.line(printable(t.rest))
		t.rest = ""
	}
}

func (t *logTail) print(text string) {
	lines := strings.Split(t.rest+text, "\n")
	t.rest = lines[len(lines)-1]
	for _, l := range lines[:len(lines)-1] {
		t.line(printable(l))
	}
	if len(t.rest) >= maxLogLine {
		t.line(printable(t.rest))
		t.rest = ""
	}
}

// pause waits for d, and returns the error of ctx if that ends.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
	return ctx.Err()
}

var errNoCountdown = errors.New("no countdown is running")

// cancelCountdown ends the countdown of a server, however it was started, and waits until the server is
// unlocked.
func cancelCountdown(ctx context.Context, cmd *cobra.Command, l jobs.Launcher, name string) error {
	r, err := l.Cancel(ctx, name, "", actor())
	switch {
	case errors.Is(err, jobs.ErrNoJob):
		return fmt.Errorf("%w for %s", errNoCountdown, name)
	case errors.Is(err, jobs.ErrTooLate):
		return tooLate(name)
	case err != nil:
		return err
	}
	since := time.Now()
	rec, err := watchJob(ctx, l, name, r.ID, func(r jobs.Record) error {
		switch {
		case !r.Final() && !r.CountingDown():
			return tooLate(name)
		case time.Since(since) > cancelPatience:
			return fmt.Errorf("the %s of %s has not followed the cancel yet, see %s", r.Kind, name, l.Store.LogPath(name))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if rec.Phase == jobs.PhaseDone {
		return tooLate(name)
	}
	return reportJob(cmd, rec)
}

func tooLate(name string) error {
	return fmt.Errorf("it is too late to cancel, the countdown of %s is over", name)
}

// cancelEvery ends every countdown. A server without one is no failure, unless no server has one.
func cancelEvery(cmd *cobra.Command, l jobs.Launcher, names []string) error {
	ctx, stop := interruptible(cmd)
	defer stop()
	without := make([]bool, len(names))
	err := everyServer(ctx, cmd, names, true, func(i int) error {
		err := cancelCountdown(ctx, cmd, l, names[i])
		if without[i] = errors.Is(err, errNoCountdown); without[i] {
			say(cmd.OutOrStdout(), names[i], "%v", errNoCountdown)
			return nil
		}
		return err
	}, func(int) error { return nil })
	if err == nil && len(names) > 0 && !slices.Contains(without, false) {
		return errNoCountdown
	}
	return err
}

// refuseWhileBusy is the error of a command that starts or stops a server itself while a job does. The
// unit of a job that has ended is there for another moment, which it waits for.
func refuseWhileBusy(ctx context.Context, l jobs.Launcher, name string) error {
	for since := time.Now(); ; {
		busy, err := l.Busy(ctx, name)
		if err != nil {
			return err
		}
		if busy == nil {
			return nil
		}
		if !busy.Record.Final() || time.Since(since) >= endWait {
			return withHint(busy)
		}
		if err := pause(ctx, followPoll); err != nil {
			return err
		}
	}
}

// directLauncher is launcherOf for a command that calls systemctl itself, and has done so without a
// configuration ever since. Then only systemd says whether a job runs.
func directLauncher(cmd *cobra.Command, configPath string) jobs.Launcher {
	cfg, err := config.Load(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
		cfg = &config.Config{}
	}
	return launcherOf(cmd, cfg, configPath)
}

// endMaintenance removes the maintenance mark of a server that a command is about to start itself: systemd
// skips the start of a server with a mark, and reports success.
func endMaintenance(cmd *cobra.Command, l jobs.Launcher, name string) error {
	if l.Store.Dir == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: if %s is in maintenance, systemd does not start it\n", name)
		return nil
	}
	return l.Store.ClearMark(name)
}
