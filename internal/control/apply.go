// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	// applyUnit runs dzo units sync. dzo-apply.service would be the unit of a server with the name "apply".
	applyUnit = "dzo-apply@site.service"
	// applyFile is its result, below paths.db.
	applyFile = "apply.json"
	// applyMode is the mode of that file.
	applyMode = 0o600
	// maxOutput bounds the output in it, in bytes.
	maxOutput = 16 << 10
	// maxResult bounds the file when it is read: JSON makes six bytes of some.
	maxResult = 8 * maxOutput
	// maxProblem bounds the text of one error, in bytes.
	maxProblem = 4 << 10
	// compareEvery is how often the configuration is compared with what is applied, if nothing says that it is
	// another one.
	compareEvery = time.Minute
)

// applyLimits end a sync that hangs. It waits up to 30 seconds for the lock of the units and as long for dzo
// serve, and systemctl gives up after 90 seconds. The signal lets it write its result.
var applyLimits = []string{"RuntimeMaxSec=300", "TimeoutStopSec=30"}

// applied is what is known about the configuration.
type applied struct {
	// looking is taken by the one look at a time. It guards prints.
	looking chan struct{}
	prints  site.Fingerprinter

	mu       sync.Mutex // guards the rest
	loaded   map[string]string
	announce jobs.Timeline
	stale    bool // loaded is newer than found
	found    found
	at       time.Time // of the look that found it
	result   stamp     // of the result file then

	phase applyPhase
	turn  int // counts the applies
}

// applyPhase is what is known about the unit of an apply.
type applyPhase int

const (
	applyUnknown  applyPhase = iota // systemd knows
	applyStarting                   // Apply works on it
	applyIdle                       // it is down, and only Apply starts it
)

// found is what a look found.
type found struct{ files, errs []api.Scoped }

func (f found) text() string { return strings.Join(texts(f.errs), "\n") }

func texts(list []api.Scoped) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.Text
	}
	return out
}

func (a *applied) setAnnounce(tree *site.Tree) {
	d := tree.Site.Defaults.Restarts.Announce
	a.mu.Lock()
	defer a.mu.Unlock()
	a.announce = jobs.Configured(d.Minutes, d.Lock, d.Kick, d.Text)
}

// Loaded gives the fingerprint of the site that dzo serve works with now, taken before it was read: what has
// changed since then counts as changed. Nil means that there is none, then every file does.
func (c *Control) Loaded(fp map[string]string) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()
	c.config.loaded, c.config.stale = fp, true
}

// ConfigState compares the configuration with what is applied. It looks at most once a minute, and again after a
// reload of dzo serve and after an apply. An error means only that ctx has ended.
func (c *Control) ConfigState(ctx context.Context) (api.ConfigState, error) {
	var s api.ConfigState
	// In this order: once the service is down, its result is there.
	running, known := c.applying(ctx)
	rec := c.lastApply()
	s.Applying = running || !known && rec != nil && rec.Running
	switch {
	case rec == nil || rec.Running && s.Applying:
	case rec.Running:
		s.Last = &rec.ApplyResult
		s.Last.OK = false
		s.Last.Output = "it ended without a result, see journalctl --user -u " + strings.TrimSuffix(applyUnit, ".service")
	default:
		s.Last = &rec.ApplyResult
	}
	f, err := c.compare(ctx, false)
	if err != nil {
		return api.ConfigState{}, err
	}
	s.Files, s.Errors = f.files, f.errs
	s.Changed, s.Error = texts(f.files), f.text()
	c.config.mu.Lock()
	defer c.config.mu.Unlock()
	s.Announce = c.config.announce
	return s, nil
}

// compare returns what the last look found, or looks again if that is old, or if fresh is set.
func (c *Control) compare(ctx context.Context, fresh bool) (found, error) {
	a := &c.config
	select {
	case a.looking <- struct{}{}:
		defer func() { <-a.looking }()
	case <-ctx.Done():
		return found{}, fmt.Errorf("control: %w", ctx.Err())
	}
	result, now := stampsOf([]string{c.applyPath()})[0], c.now() // before the look, so that no change is lost
	a.mu.Lock()
	age := now.Sub(a.at)
	if !fresh && !a.stale && result == a.result && age >= 0 && age < compareEvery {
		defer a.mu.Unlock()
		return a.found, nil
	}
	loaded := a.loaded
	a.stale = false
	a.mu.Unlock()
	f := c.examine(ctx, loaded)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.found, a.at, a.result = f, now, result
	return f, nil
}

// examine compares the site and the units with what is applied. It does what dzo units sync and the reload of dzo
// serve do, as a dry run, so that everything that they would refuse is an error. It changes nothing and takes no
// lock.
func (c *Control) examine(ctx context.Context, loaded map[string]string) (f found) {
	wrong := func(err error) { f.errs = append(f.errs, c.scoped(err)...) }
	dir := c.o.Cfg.Paths.Site
	o, err := c.o.Units()
	if err != nil {
		wrong(err)
	} else {
		dir = o.Cfg.Paths.Site
	}
	now, ferr := c.config.prints.Fingerprint(dir)
	if ferr != nil { // for example no site at all, which would load as an empty one
		wrong(ferr)
		return f
	}
	for _, name := range site.Diff(loaded, now) {
		f.files = append(f.files, api.Scoped{Instance: siteOwner(name), Text: name})
	}
	if err == nil {
		files, err := changedUnits(ctx, o, c.o.Lifecycle)
		if err != nil {
			wrong(err)
		}
		f.files = append(f.files, files...)
	}
	slices.SortFunc(f.files, func(a, b api.Scoped) int { return cmp.Compare(a.Text, b.Text) })
	return f
}

// changedUnits lists the unit files that a sync would write or remove. The unit of a server that is held back
// because of a waiting update is not one of them.
func changedUnits(ctx context.Context, o units.Options, lc instance.Lifecycle) ([]api.Scoped, error) {
	tree, err := site.LoadTree(o.Cfg.Paths.Site)
	if err != nil {
		return nil, err
	}
	if _, err := resolve.ResolveAll(o.Cfg, tree); err != nil {
		return nil, err
	}
	res, err := units.Sync(ctx, o, tree, lc, true)
	if err != nil {
		return nil, err
	}
	var out []api.Scoped
	for _, path := range slices.Concat(res.Written, res.Removed) {
		name := filepath.Base(path)
		for _, dir := range []string{o.QuadletDir, o.UnitDir} { // without the paths of the host
			if rel, ok := strings.CutPrefix(path, dir+string(filepath.Separator)); ok {
				name = rel
			}
		}
		out = append(out, api.Scoped{Instance: res.Servers[path], Text: name})
	}
	return out, nil
}

// siteOwner is the server that a file of the site belongs to, "" for one of the whole site.
func siteOwner(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) == 3 && parts[0] == "instances" {
		return parts[1]
	}
	return ""
}

// scoped takes the errors of the site apart, each with the server that it is about.
func (c *Control) scoped(err error) []api.Scoped {
	if all, ok := err.(interface{ Unwrap() []error }); ok && err.Error() == errors.Join(all.Unwrap()...).Error() { //nolint:errorlint // only what LoadTree joined
		var out []api.Scoped
		for _, e := range all.Unwrap() {
			out = append(out, c.scoped(e)...)
		}
		return out
	}
	var instance string
	if s, ok := err.(*site.ScopeError); ok { //nolint:errorlint // one inside another error does not speak for all of it
		instance = s.Instance
	}
	return []api.Scoped{{Instance: instance, Text: tidy(c.scrub(err.Error()), maxProblem)}}
}

func (c *Control) scrub(s string) string {
	if c.o.Scrub == nil {
		return s
	}
	return c.o.Scrub(s)
}

// tidy is a text for a client: without control characters but the ends of its lines, and only its end if it is
// longer than limit bytes.
func tidy(s string, limit int) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = jobs.Printable(lines[i])
	}
	s = strings.Join(lines, "\n")
	if len(s) > limit {
		s = strings.ToValidUTF8(s[len(s)-limit:], "")
	}
	return s
}

// Apply starts dzo units sync as a service of its own, which outlives dzo serve and reloads it. It looks at the
// configuration first, whatever ConfigState said. No error means that the service has started.
func (c *Control) Apply(ctx context.Context, actor string) error {
	a := &c.config
	a.mu.Lock()
	if a.phase == applyStarting {
		a.mu.Unlock()
		return api.ErrApplying
	}
	a.phase = applyStarting
	a.turn++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.phase = applyUnknown
	}()

	switch up, err := c.applyRuns(ctx); {
	case err != nil:
		return fmt.Errorf("it is not known whether the configuration is being applied: %w", err)
	case up:
		return api.ErrApplying
	}
	f, err := c.compare(ctx, true)
	if err != nil {
		return err
	}
	if len(f.errs) > 0 {
		return &api.ConfigError{Text: f.text()}
	}
	// The service takes the actor from the file: its command line is for everybody on the host.
	began := applyRecord{ApplyResult: api.ApplyResult{Time: c.now(), Actor: actor}, Running: true}
	if err := began.write(c.applyPath()); err != nil {
		return err
	}
	// From here on it is not given up half way: nobody would know whether it runs.
	ctx = context.WithoutCancel(ctx)
	err = c.launcher.StartUnit(ctx, applyUnit, applyLimits, "units", "sync", "--result", c.applyPath())
	if err == nil {
		return nil
	}
	if up, uerr := c.applyRuns(ctx); uerr == nil && up {
		return nil
	}
	if rec := c.lastApply(); rec != nil && !rec.Running { // over already
		return nil
	}
	text := tidy(c.scrub(fmt.Sprintf("the configuration was not applied: %v", err)), maxProblem)
	began.Running, began.Output = false, text
	c.problem("result of the apply", began.write(c.applyPath()))
	return &startError{text, err}
}

// startError is an error with a text that hides the secrets.
type startError struct {
	text string
	err  error
}

func (e *startError) Error() string { return e.text }
func (e *startError) Unwrap() error { return e.err }

// applying reports whether the configuration is being applied. known is false if systemd does not say.
func (c *Control) applying(ctx context.Context) (running, known bool) {
	a := &c.config
	a.mu.Lock()
	phase, turn := a.phase, a.turn
	a.mu.Unlock()
	switch phase {
	case applyStarting:
		return true, true
	case applyIdle:
		return false, true
	}
	up, err := c.applyRuns(ctx)
	if ctx.Err() == nil { // else nobody waits any more
		c.problem("apply", err)
	}
	if err != nil {
		return false, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turn != turn { // another one began meanwhile
		return true, true
	}
	if !up && a.phase == applyUnknown {
		a.phase = applyIdle
	}
	return up, true
}

func (c *Control) applyRuns(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, systemdWait)
	defer cancel()
	state, err := c.o.Lifecycle.UnitState(ctx, applyUnit)
	return err == nil && !instance.Down(state), err
}

func (c *Control) applyPath() string { return filepath.Join(c.o.Cfg.Paths.DB, applyFile) }

// applyRecord is the content of the result file.
type applyRecord struct {
	api.ApplyResult
	// Running is there from the start until the service has a result.
	Running bool `json:"running,omitempty"`
}

// lastApply returns the content of the result file, nil without one.
func (c *Control) lastApply() *applyRecord {
	r, err := readApply(c.applyPath())
	c.problem(applyFile, err)
	return r
}

func readApply(path string) (*applyRecord, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // nothing was applied yet
	}
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	defer func() { _ = root.Close() }() // only read from
	b, err := safefs.ReadFile(root, filepath.Base(path), maxResult)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // as above
	}
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	var r applyRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("control: %s: %w", path, err)
	}
	return &r, nil
}

func (r applyRecord) write(path string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	defer func() { _ = root.Close() }() // the write reports its own errors
	if err := safefs.WriteFileSync(root, filepath.Base(path), append(b, '\n'), applyMode); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	return nil
}

// FinishApply writes the result of dzo units sync --result to the file that Apply has given it. The output is
// without secrets, and only its end is kept if it is long. failed is why the sync failed.
func FinishApply(path string, now time.Time, output string, failed error) error {
	r := applyRecord{ApplyResult: api.ApplyResult{Time: now, OK: failed == nil, Output: tidy(output, maxOutput)}}
	if began, err := readApply(path); err == nil && began != nil {
		r.Actor = began.Actor
	}
	return r.write(path)
}
