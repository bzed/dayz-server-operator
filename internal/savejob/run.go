// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// pollCancel is how often a save looks for a cancel when Runner.Poll is nil.
	pollCancel = 200 * time.Millisecond
	// tellEvery is how often a download of Steam tells its progress.
	tellEvery = 500 * time.Millisecond
	// pushLimit and askLimit keep a save from waiting for a connection that died.
	pushLimit = 60 * time.Second
	askLimit  = 30 * time.Second
	// maxRounds is how often a save tries again on a branch that gets commits under it.
	maxRounds = 3
	// maxBlame is how many commits of others a save looks at to say which one broke the site.
	maxBlame = 20
	// shortID is how many characters of a commit id a text shows.
	shortID = 7
	// savedNote is the second paragraph of every commit of a save.
	savedNote = "Saved in the web interface of dzo."
)

// Steps are the parts of a save that touch Steam, the checks and the servers.
type Steps struct {
	// Download installs what the site in dir lists and the host lacks, and the newest version of refresh.
	Download func(ctx context.Context, dir string, refresh []string, say func(Download)) (warnings []string, err error)
	// Check looks at the whole site in dir; changed are the servers whose mod list changes.
	Check func(ctx context.Context, dir string, changed []string) error
	// Load is the part of Check that only loads and resolves.
	Load  func(ctx context.Context, dir string) error
	Apply func(ctx context.Context) error // on the servers' checkout
	Scrub func(string) string             // nil: the text stays as it is
}

// Runner makes one save. The clone is the one that the save writes and commits in, the
// servers' checkout is the one that dzo and its jobs read.
type Runner struct {
	Store          Store
	Clone, Servers *site.Repo
	Lock           func(context.Context) (func(), error)
	Steps          Steps
	Now            func() time.Time
	Poll           <-chan time.Time // looks for a cancel; nil: every 200 ms
}

// The refusals of a save about the checkout of the servers. A page that says why it
// cannot be edited here uses the same words as the job that refuses to save.
const (
	missingText = "the checkout of the servers is not there: run `dzo site pull`"
	splitText   = "the checkout of the servers and the branch have parted: only git by hand helps"
)

// ErrRewritten is why a save on top of a commit that the branch does not have any more
// cannot run: the page was made from a history that is gone.
var ErrRewritten = errors.New("the history of the repository was rewritten, load the current state")

// MissingText is why a save cannot run without a checkout of the servers.
func MissingText() string { return missingText }

// SplitText is why only git by hand helps for a checkout that parted from the branch.
func SplitText() string { return splitText }

// DirtyText is why a checkout with changed files cannot be saved over, with the command
// that solves it.
func DirtyText(files []string) string {
	return fmt.Sprintf("the checkout of the servers has changed files: %s; commit them with `dzo site commit -m \"...\" --push`",
		namesInList(files))
}

// AheadText is why a checkout with commits of its own cannot be saved over, with the
// command that solves it.
func AheadText(commits []site.Commit) string {
	return fmt.Sprintf("the checkout of the servers has commits that the branch does not have: %s; push them with `dzo site commit --push -m x`",
		commitsInList(commits))
}

// Explain is one Conflict for each edit whose lines somebody else changed: the newest commit
// of others that changed the file, and the lines of both sides. read gives the content of a
// file of the site in a commit, and an error for a file that cannot be read.
func Explain(read func(commit, path string) ([]byte, error), base, now string, along []site.Commit, all, changed []configedit.Edit) ([]Conflict, error) {
	conflicting := map[string][]configedit.Edit{}
	for _, e := range changed {
		conflicting[fileOf(e)] = append(conflicting[fileOf(e)], e)
	}
	every := map[string][]configedit.Edit{}
	for _, e := range all {
		every[fileOf(e)] = append(every[fileOf(e)], e)
	}
	var out []Conflict
	for _, path := range slices.Sorted(maps.Keys(conflicting)) {
		before, err := fileAt(read, base, path)
		if err != nil {
			return nil, err
		}
		theirs, err := fileAt(read, now, path)
		if err != nil {
			return nil, err
		}
		mine, err := editedFile(read, base, path, every[path])
		if err != nil {
			mine = before // no lines to show for a change that cannot be made on that commit
		}
		by := newestCommit(along, path)
		for _, e := range conflicting[path] {
			out = append(out, Conflict{
				Edit:   e,
				By:     by,
				Theirs: configedit.Lines(before, theirs),
				Yours:  configedit.Lines(before, mine),
			})
		}
	}
	return out, nil
}

// fileAt is a file of the site in a commit; a file that the commit does not have is empty.
func fileAt(read func(commit, path string) ([]byte, error), commit, path string) ([]byte, error) {
	b, err := read(commit, path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// editedFile is one file of the site with these edits applied at commit.
func editedFile(read func(commit, path string) ([]byte, error), commit, path string, edits []configedit.Edit) ([]byte, error) {
	files, err := configedit.ApplyAll(func(name string) ([]byte, error) { return fileAt(read, commit, name) }, edits)
	if err != nil {
		return nil, err
	}
	if next, ok := files[path]; ok {
		return next, nil
	}
	return fileAt(read, commit, path)
}

// errCancelled is how a save ends when the web interface asks for it.
var errCancelled = errors.New("the save was cancelled in the web interface")

// errStopped is how a save ends when the process is stopped before its push.
var errStopped = errors.New("the save was stopped")

// errAnotherRound means that the branch got a commit while the save worked on it: the save
// starts again on top of it.
var errAnotherRound = errors.New("savejob: the branch moved while the save worked on it")

// errAbandoned is the error of a save that cannot tell whether its push arrived: its record
// stays in pushing, and Recover asks the branch later.
type errAbandoned struct{ err error }

func (e errAbandoned) Error() string { return e.err.Error() }
func (e errAbandoned) Unwrap() error { return e.err }

// complete refuses a Runner that would fail halfway through a save.
func (r Runner) complete() error {
	var missing []string
	if r.Clone == nil {
		missing = append(missing, "Clone")
	}
	if r.Servers == nil {
		missing = append(missing, "Servers")
	}
	if r.Lock == nil {
		missing = append(missing, "Lock")
	}
	for _, step := range []struct {
		name    string
		missing bool
	}{
		{"Steps.Download", r.Steps.Download == nil},
		{"Steps.Check", r.Steps.Check == nil},
		{"Steps.Load", r.Steps.Load == nil},
		{"Steps.Apply", r.Steps.Apply == nil},
	} {
		if step.missing {
			missing = append(missing, step.name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("savejob: the save cannot run without %s", strings.Join(missing, ", "))
	}
	return nil
}

// now is the time of the record.
func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run makes one save: it fetches the branch, makes the edits, downloads what they need,
// checks the whole site, pushes one commit and applies it on the servers. It returns nil
// when the save is done or was cancelled, and the error that ended it otherwise.
func (r Runner) Run(ctx context.Context, id string) error {
	if err := r.complete(); err != nil {
		return err
	}
	req, err := r.Store.TakeRequest(id)
	if err != nil {
		return err
	}
	now := r.now()
	run, cancel := context.WithCancelCause(ctx)
	defer cancel(nil) // the context ends with the save
	j := &job{
		r: r, ctx: run, cancel: cancel, parent: ctx,
		rec: Record{Request: req, Phase: PhaseFetching, Began: now, Updated: now},
	}
	if err := j.save(); err != nil {
		return err
	}
	return j.end(j.work())
}

// watch looks for a cancel until the returned function is called, which waits for the look
// that is under way: after it, no cancel ends the context any more.
func (j *job) watch() (stop func()) {
	done, watching := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watching)
		j.r.lookCancel(done, j.ctx, j.cancel, j.rec.ID)
	}()
	return sync.OnceFunc(func() {
		close(done)
		<-watching
	})
}

// lookCancel ends a save when the web interface asks for it. It stops looking once the push
// of the save has begun.
func (r Runner) lookCancel(stop <-chan struct{}, run context.Context, cancel context.CancelCauseFunc, id string) {
	tick := r.Poll
	if tick == nil {
		timer := time.NewTicker(pollCancel)
		defer timer.Stop()
		tick = timer.C
	}
	for {
		select {
		case <-stop:
			return
		case <-run.Done():
			return
		case <-tick:
			if r.Store.Cancelled(id) {
				cancel(errCancelled)
				return
			}
		}
	}
}

// job is one save while it runs.
type job struct {
	r      Runner
	ctx    context.Context // ends when the save is cancelled
	cancel context.CancelCauseFunc
	parent context.Context // the context of Run: ends when the process is stopped
	rec    Record
	edited map[string][]byte // the files of the edits, as they are written
	pushes bool              // whether the edits go to the branch
}

// work runs the save, and starts it again while the branch gets commits under it.
func (j *job) work() error {
	for j.rec.Round = 0; j.rec.Round < maxRounds; j.rec.Round++ {
		if j.rec.Round > 0 {
			j.rec.Phase, j.rec.Commit, j.rec.Download, j.rec.Warnings = PhaseFetching, "", nil, nil
			j.edited, j.pushes = nil, false
			if err := j.save(); err != nil {
				return err
			}
		}
		switch err := j.round(); {
		case err == nil:
			return nil
		case !errors.Is(err, errAnotherRound):
			return err
		}
	}
	return errors.New("the repository changes too fast")
}

// round is one try at the save: fetch, edit, download, check, push and apply.
func (j *job) round() error {
	unwatch := j.watch()
	defer unwatch()
	tip, err := j.atTheTip()
	if err != nil {
		return err
	}
	if err := j.checkout(); err != nil {
		return err
	}
	along, err := j.commitsWith(tip)
	if err != nil {
		return err
	}
	if err := j.gone(tip); err != nil {
		return err
	}
	if err := j.conflicts(tip, along); err != nil {
		return err
	}
	if j.edited, err = j.edits(tip); err != nil {
		return err
	}
	j.pushes = len(j.edited) > 0
	// The clone holds the site as the save makes it: the download and the check look at it.
	if err := j.write(); err != nil {
		return err
	}
	if err := j.download(); err != nil {
		return err
	}
	if err := j.check(tip, along); err != nil {
		return err
	}
	return j.push(tip, unwatch)
}

// atTheTip puts the clone on the tip of the branch and returns it. A clone that cannot be
// set although the fetch worked is broken, and is made anew: a save repairs nothing by hand.
func (j *job) atTheTip() (string, error) {
	c := j.r.Clone
	if err := c.Ensure(j.ctx, false); err != nil {
		return "", err
	}
	tip, err := c.Fetch(j.ctx)
	if err != nil {
		return "", err
	}
	if err := c.SetTo(j.ctx, tip); err == nil || j.ctx.Err() != nil {
		return tip, err
	}
	if err := os.RemoveAll(c.Dir); err != nil {
		return "", fmt.Errorf("savejob: %w", err)
	}
	if err := c.Ensure(j.ctx, false); err != nil {
		return "", err
	}
	if tip, err = c.Fetch(j.ctx); err != nil {
		return "", err
	}
	return tip, c.SetTo(j.ctx, tip)
}

// checkout looks that the checkout of the servers has nothing that a push would lose, and
// that a push would go through. It takes no lock: the save holds it before it pushes.
func (j *job) checkout() error {
	s := j.r.Servers
	if !s.Cloned() {
		return errors.New(MissingText())
	}
	tip, err := s.Fetch(j.ctx)
	if err != nil {
		return err
	}
	dirty, err := s.Dirty(j.ctx)
	if err != nil {
		return err
	}
	if len(dirty) > 0 {
		return errors.New(DirtyText(dirty))
	}
	ahead, err := s.Ahead(j.ctx, tip)
	if err != nil {
		return err
	}
	if len(ahead) > 0 {
		head, err := s.HeadCommit(j.ctx)
		if err != nil {
			return err
		}
		in, err := s.Contains(j.ctx, tip, head)
		if err != nil {
			return err
		}
		if !in {
			return errors.New(SplitText())
		}
		return errors.New(AheadText(ahead))
	}
	if len(j.rec.Edits) == 0 {
		return nil // a save that commits nothing tries no push
	}
	switch err := j.r.Clone.TryPush(j.ctx); {
	case errors.Is(err, site.ErrMoved):
		return errAnotherRound // the branch got a commit since this round fetched it
	case err != nil:
		return err
	}
	return nil
}

// commitsWith is the commits that came after the commit of the page, newest first. A commit
// of the page that the branch does not have any more means a rewritten history.
func (j *job) commitsWith(tip string) ([]site.Commit, error) {
	if j.rec.Base == "" {
		return nil, nil
	}
	in, err := j.r.Clone.Contains(j.ctx, j.rec.Base, tip)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrRewritten
	}
	along, err := j.r.Clone.Log(j.ctx, j.rec.Base, tip, 0)
	if err != nil {
		return nil, err
	}
	j.rec.Along = along
	return along, nil
}

// gone refuses a save of a server that the branch does not have any more: the page has to be
// loaded anew, it is no change that somebody made in the same lines.
func (j *job) gone(tip string) error {
	seen := map[string]bool{}
	for _, e := range j.rec.Edits {
		if e.Instance == "" || seen[e.Instance] {
			continue
		}
		seen[e.Instance] = true
		_, err := j.r.Clone.File(j.ctx, tip, instancePath(e.Instance))
		if errors.Is(err, fs.ErrNotExist) {
			return &configedit.MissingError{Name: e.Instance}
		}
		if err != nil && !errors.Is(err, site.ErrLink) { // conflicts says what to do about a link
			return err
		}
	}
	return nil
}

// conflicts refuses a save whose lines somebody else changed in the meantime, and says who
// and what both sides have.
func (j *job) conflicts(tip string, along []site.Commit) error {
	if len(j.rec.Edits) == 0 {
		return nil
	}
	if j.rec.Base == "" {
		return errors.New("the save does not say which commit the page was made from")
	}
	at := func(commit string) func(string) ([]byte, error) {
		return func(path string) ([]byte, error) { return j.r.Clone.File(j.ctx, commit, path) }
	}
	changed, err := configedit.Conflicts(at(j.rec.Base), at(tip), j.rec.Edits)
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		return nil
	}
	if j.rec.Conflict, err = j.explain(tip, along, changed); err != nil {
		return err
	}
	return fmt.Errorf("%d of the changes of this save cannot be made: somebody edited them in the meantime, load the current state and make them again",
		len(changed))
}

// explain is one Conflict for each edit that cannot be made.
func (j *job) explain(tip string, along []site.Commit, changed []configedit.Edit) ([]Conflict, error) {
	read := func(commit, path string) ([]byte, error) { return j.r.Clone.File(j.ctx, commit, path) }
	return Explain(read, j.rec.Base, tip, along, j.rec.Edits, changed)
}

// edits applies the edits to the files of the tip and returns them.
func (j *job) edits(tip string) (map[string][]byte, error) {
	if len(j.rec.Edits) == 0 {
		return nil, nil
	}
	return configedit.ApplyAll(func(path string) ([]byte, error) { return j.r.Clone.File(j.ctx, tip, path) }, j.rec.Edits)
}

// download installs the mods that the edits need, and keeps the record up to date while it
// waits for Steam.
func (j *job) download() error {
	j.rec.Phase, j.rec.Download = PhaseDownloading, nil
	if err := j.save(); err != nil {
		return err
	}
	warnings, err := j.r.Steps.Download(j.ctx, j.r.Clone.Dir, j.refresh(), j.teller())
	for _, w := range warnings {
		j.rec.Warnings = append(j.rec.Warnings, j.scrub(w))
	}
	return err
}

// refresh is the mods of this save that Steam has to look at: the ones that it adds or
// switches on, each once.
func (j *job) refresh() []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range j.rec.Edits {
		if e.Action != configedit.ModAdd && e.Action != configedit.ModOn {
			continue
		}
		if e.Mod == "" || seen[e.Mod] {
			continue
		}
		seen[e.Mod] = true
		out = append(out, e.Mod)
	}
	return out
}

// changed is the servers whose mod list this save changes.
func (j *job) changed() []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range j.rec.Edits {
		if e.Instance == "" || seen[e.Instance] {
			continue
		}
		switch e.Action {
		case configedit.ModAdd, configedit.ModRemove, configedit.ModOff, configedit.ModOn, configedit.ModMove:
			seen[e.Instance] = true
			out = append(out, e.Instance)
		}
	}
	return out
}

// teller is what a download reports its progress with: it writes the record when that says
// something new, and otherwise at most twice a second.
func (j *job) teller() func(Download) {
	var last time.Time
	var was *Download
	return func(d Download) {
		now := j.r.now()
		fresh := was == nil || was.Mod != d.Mod || was.Waiting != d.Waiting
		if !fresh && now.Sub(last) < tellEvery {
			return
		}
		j.rec.Download = &d
		if j.save() != nil {
			return // the next progress writes it
		}
		last, was = now, &d
	}
}

// check looks at the whole site in the clone. When it fails, the save looks whether the site
// was broken before, and which commit broke it.
func (j *job) check(tip string, along []site.Commit) error {
	j.rec.Phase = PhaseChecking
	if err := j.save(); err != nil {
		return err
	}
	failure := j.r.Steps.Check(j.ctx, j.r.Clone.Dir, j.changed())
	if failure == nil || j.ctx.Err() != nil {
		return failure
	}
	if err := j.r.Clone.SetTo(j.ctx, tip); err != nil {
		return err
	}
	load := j.r.Steps.Load(j.ctx, j.r.Clone.Dir)
	if load == nil {
		return failure // the edits broke the site
	}
	return j.blame(along, load)
}

// blame says which commit of the branch broke the site.
func (j *job) blame(along []site.Commit, failure error) error {
	oldest := along[max(0, len(along)-maxBlame):]
	for i := len(oldest) - 1; i >= 0; i-- {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		c := oldest[i]
		if err := j.r.Clone.SetTo(j.ctx, c.ID); err != nil {
			return err
		}
		if err := j.r.Steps.Load(j.ctx, j.r.Clone.Dir); err != nil {
			return fmt.Errorf("the site was broken before, by %s of %s (%s): %s",
				short(c.ID), c.Author, c.Subject, j.scrub(err.Error()))
		}
	}
	return fmt.Errorf("the site was broken before: %s", j.scrub(failure.Error()))
}

// push takes the lock of the servers' checkout, commits the edited files, pushes them and
// brings the checkout to what was pushed. unwatch ends the look for a cancel.
func (j *job) push(tip string, unwatch func()) error {
	unlock, err := j.lock()
	if err != nil {
		return err
	}
	// The last look at the cancel file: a save whose push has begun counts no cancel.
	unwatch()
	if j.r.Store.Cancelled(j.rec.ID) {
		unlock()
		return errCancelled
	}
	j.rec.Phase = PhasePushing
	if err := j.save(); err != nil {
		unlock()
		return err
	}
	if err := j.checkout(); err != nil {
		unlock()
		return err
	}
	if now, err := j.r.Clone.Fetch(j.ctx); err != nil {
		unlock()
		return err
	} else if now != tip {
		unlock()
		return errAnotherRound
	}
	commit := ""
	if j.pushes {
		if err := j.write(); err != nil {
			unlock()
			return err
		}
		commit, err = j.r.Clone.CommitFiles(j.ctx, slices.Sorted(maps.Keys(j.edited)), j.rec.Author, j.message())
		if err != nil {
			unlock()
			return err
		}
	}
	if commit != "" {
		j.rec.Commit = commit
		if err := j.save(); err != nil {
			unlock()
			return err // without the record of the commit there is no push
		}
		if err := j.send(commit); err != nil {
			unlock()
			return err
		}
	}
	if err := j.move(commit, tip); err != nil {
		unlock()
		return err
	}
	unlock()
	j.rec.Phase = PhaseApplying
	j.quietly()
	return j.r.Steps.Apply(j.ctx)
}

// write puts the edited files into the clone once more: a hook may have changed them while
// the downloads ran. Nothing but these files is staged.
func (j *job) write() error {
	root, err := os.OpenRoot(j.r.Clone.Dir)
	if err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	defer func() { _ = root.Close() }() // the writes report their own errors
	for _, path := range slices.Sorted(maps.Keys(j.edited)) {
		if err := safefs.WriteFileSync(root, path, j.edited[path], 0o644); err != nil {
			return fmt.Errorf("savejob: %w", err)
		}
	}
	return nil
}

// message is the message of the commit: what the person wrote, and where it was saved. The
// commit is made as the person, and dzo is only its committer.
func (j *job) message() string { return j.rec.Message + "\n\n" + savedNote }

// send pushes the commit and finds out whether the branch got it when the answer is lost. A
// push that is not answered keeps the record in pushing, and Recover asks again later.
func (j *job) send(commit string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(j.ctx), pushLimit)
	err := j.r.Clone.PushCommit(ctx, commit)
	cancel()
	switch {
	case err == nil:
		j.pushed()
		return nil
	case errors.Is(err, site.ErrMoved):
		return errAnotherRound
	}
	in, asked := j.reached(commit)
	switch {
	case asked != nil:
		return errAbandoned{asked}
	case !in:
		return err
	}
	j.pushed()
	return nil
}

// reached asks the branch whether it has the commit, with a context of its own.
func (j *job) reached(commit string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(j.ctx), askLimit)
	defer cancel()
	tip, err := j.r.Clone.Fetch(ctx)
	if err != nil {
		return false, err
	}
	return j.r.Clone.Contains(ctx, commit, tip)
}

// pushed records that the change is in git, whatever happens after this point.
func (j *job) pushed() {
	j.rec.Pushed = true
	j.quietly()
}

// move brings the checkout of the servers to what was checked: the pushed commit, or the
// branch itself for a save that commits nothing.
func (j *job) move(commit, tip string) error {
	target := tip
	if commit != "" {
		target = commit
	}
	if _, err := j.r.Servers.Fetch(j.ctx); err != nil {
		return err
	}
	return j.r.Servers.FastForward(j.ctx, target)
}

// end writes the phase that closes the save and returns the error for the caller.
func (j *job) end(err error) error {
	var abandoned errAbandoned
	if errors.As(err, &abandoned) {
		return err // the record stays in pushing; Recover asks the branch
	}
	phase, text := PhaseFailed, ""
	switch {
	case err == nil:
		phase = PhaseDone
	case errors.Is(err, errCancelled) || errors.Is(context.Cause(j.ctx), errCancelled):
		phase = PhaseCancelled
	case j.parent.Err() != nil:
		text = errStopped.Error()
	default:
		text = safefs.HostText(err, j.scrub(err.Error()))
	}
	if phase == PhaseCancelled && j.rec.Pushed {
		// The change is in git already: the save did not simply stop.
		phase, text = PhaseFailed, j.scrub(err.Error())
	}
	j.rec.Phase, j.rec.Ended, j.rec.Error = phase, j.r.now(), text
	if saveErr := j.save(); saveErr != nil {
		return saveErr // a record that cannot be written is what the caller has to know
	}
	if phase == PhaseDone || phase == PhaseCancelled {
		return nil
	}
	return err
}

// save writes the record with the time of the change.
func (j *job) save() error {
	j.rec.Updated = j.r.now()
	return j.r.Store.Save(j.rec)
}

// quietly writes the record and says so when it cannot: after the push a save goes on
// whatever its record does.
func (j *job) quietly() {
	if err := j.save(); err != nil {
		slog.Warn("savejob: the record of the save was not written", "error", err)
	}
}

// lock takes the lock of the servers' checkout.
func (j *job) lock() (func(), error) {
	unlock, err := j.r.Lock(j.ctx)
	if err != nil {
		return nil, err
	}
	if unlock == nil {
		return func() {}, nil
	}
	return unlock, nil
}

// scrub is a text for the record: the names and the values of the secrets of a site do not
// reach it, and a file of the clone has its name in the repository.
func (j *job) scrub(s string) string {
	s = strings.ReplaceAll(s, j.r.Clone.Dir+string(os.PathSeparator), "")
	if j.r.Steps.Scrub == nil {
		return s
	}
	return j.r.Steps.Scrub(s)
}

// instancePath is the file of one server below the site.
func instancePath(name string) string { return "instances/" + name + "/instance.yaml" }

// sitePath is the file of the site defaults below the site.
const sitePath = "site.yaml"

// fileOf is the file of the site that an edit changes.
func fileOf(e configedit.Edit) string {
	if e.Instance == "" {
		return sitePath
	}
	return instancePath(e.Instance)
}

// newestCommit is the newest commit of along that changed the file.
func newestCommit(along []site.Commit, path string) site.Commit {
	for _, c := range along {
		if slices.Contains(c.Files, path) {
			return c
		}
	}
	return site.Commit{}
}

// short is the beginning of a commit id, as a text shows it.
func short(id string) string { return id[:min(len(id), shortID)] }

// namesInList names at most five files, sorted, and counts the rest.
func namesInList(names []string) string {
	return inList(slices.Sorted(slices.Values(names)))
}

// commitsInList names at most five commits by their id and subject, newest first.
func commitsInList(commits []site.Commit) string {
	texts := make([]string, 0, len(commits))
	for _, c := range commits {
		texts = append(texts, short(c.ID)+" "+c.Subject)
	}
	return inList(texts)
}

// inList lists at most five of these and counts the rest.
func inList(items []string) string {
	const most = 5
	if len(items) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(items[:most], ", "), len(items)-most)
	}
	return strings.Join(items, ", ")
}
