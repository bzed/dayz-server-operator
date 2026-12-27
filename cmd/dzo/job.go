// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/runfiles"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	// exitUnfinished is the exit code of a job that a signal ended while the server is down. It is not 1,
	// which systemd takes for the end of the job (RestartPreventExitStatus): if it was not systemd that
	// stopped the unit, the job is started again and goes on.
	exitUnfinished = 75
	// stopMargin is how much longer than systemd a job waits for a server that is stopping: the
	// ExecStopPost commands come after the stop.
	stopMargin = 2 * time.Minute
	// rconTry bounds one try of an RCon command in a countdown. The countdown gives a command ten
	// seconds, so a lost packet is sent again in that time.
	rconTry = 4 * time.Second
	// switchTimeout bounds the switch to another unit, which a shutdown does not cut off. The unit of the
	// job has 90 seconds to end.
	switchTimeout = time.Minute
)

// newInstanceJobCmd is what the unit dzo-job@<name>.service runs, see jobs.Launcher.
func newInstanceJobCmd() *cobra.Command {
	var configPath string
	c := &cobra.Command{
		Use:    "job <name> <id>",
		Short:  "Run a requested restart, stop or start to its end, or go on with it (the job unit runs this)",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = runJob(ctx, cmd, cfg, configPath, args[0], args[1])
			var code *exitCodeErr
			cmd.SilenceErrors = errors.As(err, &code) // the log says it already
			return err
		},
	}
	configFlag(c, &configPath)
	return c
}

// runJob runs a job and turns its result into the exit code: 0 for done and cancelled, 1 for failed.
func runJob(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, name, id string) error {
	log := &jobLog{out: cmd.OutOrStdout(), scrub: scrubber(cfg, name)}
	defer log.Close()
	if err := log.open(jobs.Store{Dir: cfg.Paths.DB}, name, id); err != nil {
		_, _ = fmt.Fprintf(log, "there is no log file: %v\n", err)
	}
	jobCmd := &cobra.Command{}
	jobCmd.SetContext(ctx)
	jobCmd.SetOut(log)
	jobCmd.SetErr(log)
	rec, err := jobRunner(jobCmd, cfg, configPath, name).Run(ctx, name, id)
	switch {
	case err != nil && ctx.Err() != nil && rec.ID != "":
		_, _ = fmt.Fprintf(log, "ended by a signal in the phase %s, the job is not finished\n", rec.Phase)
		return &exitCodeErr{code: exitUnfinished}
	case err != nil:
		return err
	case rec.Phase == jobs.PhaseDone, rec.Phase == jobs.PhaseCancelled:
		return nil
	}
	return &exitCodeErr{code: 1}
}

// jobRunner is the runner of the jobs of a server, with what it needs from the configuration as it is now.
func jobRunner(cmd *cobra.Command, cfg *config.Config, configPath, name string) jobs.Runner {
	logf := func(f string, a ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...) }
	r := jobs.Runner{
		Store: jobs.Store{Dir: cfg.Paths.DB}, Server: instance.Lifecycle{UserMode: true},
		Steps: jobSteps(cmd, cfg, configPath, name), Log: logf,
	}
	var err error
	if r.BootID, err = jobs.BootID(); err != nil {
		logf("%v", err)
	}
	inst, err := siteInstance(cfg, name)
	if err != nil {
		logf("the configuration of %s does not load, its players cannot be told anything: %v", name, err)
		r.CheckRestart = true
	} else {
		r.StopWait = inst.StopLimit() + stopMargin
	}
	if send := newNotifier(cfg); send != nil {
		r.Event = func(ctx context.Context, ev notify.Event) {
			if inst != nil {
				ev.Targets = inst.Notify.Discord
			}
			if err := send(ctx, ev); err != nil {
				logf("notification failed: %v", err)
			}
		}
	}
	return r
}

// jobSteps are the parts of a job that need the site. What the countdown needs is resolved now and kept,
// so that a site that breaks later does not end it. Check, Ready and Down read the site when they run.
func jobSteps(cmd *cobra.Command, cfg *config.Config, configPath, name string) jobs.Steps {
	lc := instance.Lifecycle{UserMode: true}
	shown := recordError(cfg, name, "the log of the job", func(f string, a ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...) })
	runtime := filepath.Join(cfg.Paths.Instances, name, "runtime")
	var ran string // what the Down step of this run says, see jobs.Steps.Note
	deploy, upgrade := deployFunc(cmd, cfg, configPath, name, lc, func(text string) { ran = text }), upgradeFunc(cmd, cfg, configPath, name, lc)
	s := jobs.Steps{
		Check: func(ctx context.Context) error { return shown(checkRender(ctx, cmd, cfg, name)) },
		Ready: func(context.Context) error { return shown(deployable(configPath, name)) },
		Got:   func(r jobs.Record) []string { return broughtMods(runtime, r.Points) },
		Down: func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
			ran = "" // a run that says nothing about itself leaves no note behind
			step := deploy
			if r.Build != "" {
				step = upgrade
			}
			installed, err := step(ctx, r, done, finish)
			return installed, shown(err)
		},
		Note: func() string { return ran },
	}
	inst, err := siteInstance(cfg, name)
	if err == nil {
		s.Dial, err = jobDialer(cfg, inst, func(f string, a ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", a...) })
	}
	if err != nil {
		s.Dial = func(context.Context) (instance.Commander, error) { return nil, err }
		return s
	}
	s.Notify = lazyNotifier(cfg, name)
	s.Rules = func(r jobs.Record) []instance.AnnounceRule {
		a := inst.Restarts.Announce
		if r.Reason == jobs.ReasonUpdate {
			a = inst.Updates.RestartAnnounce
		}
		return resolve.AnnouncementOf(a, "").Rules
	}
	return s
}

// jobDialer connects to the RCon of a server for a countdown, or to unlock it.
func jobDialer(cfg *config.Config, inst *resolve.Instance, logf func(string, ...any)) (func(context.Context) (instance.Commander, error), error) {
	password, err := runfiles.RConPassword(cfg.Paths.Secrets, inst.Name)
	if err != nil {
		return nil, err
	}
	return rconDialer(inst.RConAddr(), password, rconTry, logf), nil
}

// siteInstance resolves a server from the site as it is now.
func siteInstance(cfg *config.Config, name string) (*resolve.Instance, error) {
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return nil, err
	}
	return resolve.Resolve(cfg, tree, name)
}

// deployable looks whether the server could be deployed and started again, with everything read anew. It
// runs no scripts; what they do wrong is only found by checkRender.
func deployable(configPath, name string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return &site.ScopeError{Err: err}
	}
	inst, err := siteInstance(cfg, name)
	if err != nil {
		return err
	}
	return installedCompletely(inst)
}

// checkRender is a dry run of the render that the start would do.
func checkRender(ctx context.Context, cmd *cobra.Command, cfg *config.Config, name string) error {
	inst, err := siteInstance(cfg, name)
	if err != nil {
		return err
	}
	if err := installedCompletely(inst); err != nil {
		return err
	}
	c := &cobra.Command{} // the render runs with the context of its command
	c.SetContext(ctx)
	c.SetOut(cmd.OutOrStdout())
	c.SetErr(cmd.ErrOrStderr())
	return renderInstance(c, cfg, inst, true, false)
}

func installedCompletely(inst *resolve.Instance) error {
	if len(inst.Missing) > 0 {
		return fmt.Errorf("instance %s is not installed completely: %s", inst.Name, strings.Join(inst.Missing, "; "))
	}
	return nil
}

// The points of the work on a server that is down, in their order. A finished one is not done again
// after a crash; one that a crash cut off is, so each can be repeated.
const (
	pointPreUpdate   = "pre_update"
	pointSnapshot    = "snapshot"
	pointDestructive = "destructive"
	pointWipe        = "wipe"
	pointUnits       = jobs.PointUnits
	pointPostUpdate  = "post_update"
	// pointMods is a note, made before the snapshot: the mods that wait, each with the generation that the
	// server ran ("mods:@a=1,@b=7"). After the switch the unit has the new ones, and without a running
	// record nothing else tells which are new.
	pointMods = "mods:"
	// maxReloads bounds how often a job takes the site again when somebody changes it while the job runs. A
	// site that is changed all the time must not keep the server down.
	maxReloads = 5
)

// downFunc is jobs.Steps.Down.
type downFunc = func(ctx context.Context, r jobs.Record, done func(point string) bool, finish func(point string) error) (installed []string, err error)

// broughtMods lists the mods that waited before the server started, and of which it runs another
// generation now.
func broughtMods(runtime string, points []string) []string {
	before := notedMods(points)
	now, _ := units.Running(&resolve.Instance{Paths: resolve.Paths{Runtime: runtime}})
	maps.DeleteFunc(before, func(mod, gen string) bool { return now.Mods[mod] == "" || now.Mods[mod] == gen })
	return slices.Sorted(maps.Keys(before))
}

// notedMods reads the pointMods notes. The first note about a mod counts.
func notedMods(points []string) map[string]string {
	mods := map[string]string{}
	for _, p := range points {
		list, ok := strings.CutPrefix(p, pointMods)
		if !ok {
			continue
		}
		for _, m := range strings.Split(list, ",") {
			name, gen, _ := strings.Cut(m, "=")
			if _, have := mods[name]; !have {
				mods[name] = gen
			}
		}
	}
	return mods
}

// unchanged says in an error what was not done, for a job that may have begun in another process.
func unchanged(done func(string) bool) string {
	switch {
	case done(pointUnits):
		return "the update is installed already"
	case done(pointWipe):
		return "the world is wiped already, but the update is not installed"
	case done(pointDestructive):
		return "the wipe may have begun, the update is not installed"
	}
	return "nothing was changed"
}

// holdBack is the end of a downtime that failed with err before the units were switched. The update did
// not get its hook and its snapshot, but `dzo instance apply` may have written it to the unit. So the unit
// gets its mods again in the generations that the server ran, and the build, if that is given. If that
// fails, the server must not start.
func holdBack(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, name, build string, lc instance.Lifecycle, err error) error {
	if perr := putBack(ctx, cmd, cfg, configPath, name, build, lc); perr != nil {
		return fmt.Errorf("%w; %w, because its unit may bring the update and could not be put back: %w", err, instance.ErrKeepDown, perr)
	}
	return err
}

// putBack is units.PutBack. It goes on when ctx ends.
func putBack(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, name, build string, lc instance.Lifecycle) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), switchTimeout)
	defer cancel()
	res, err := units.PutBack(ctx, unitOptions(cfg, configPath, "", ""), lc, name, build)
	if err != nil {
		return err
	}
	printWarnings(cmd.ErrOrStderr(), res.Warnings)
	if len(res.Written) > 0 {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the unit of %s has its mods again in the generations that the server ran\n", name)
	}
	return nil
}

// downtime is the work on one server while it is down.
type downtime struct {
	cmd     *cobra.Command
	cfg     *config.Config
	opts    units.Options
	lc      instance.Lifecycle
	tree    *site.Tree
	inst    *resolve.Instance
	noted   map[string]string // see pointMods
	done    func(string) bool
	finish  func(string) error
	reloads int  // how often the site was loaded again, see reload
	told    bool // why it is not used was said already, see sayNotUsed
	// snapshotTold is set once the failed snapshot of a changed list was said, see snapshotFailed.
	snapshotTold bool
}

// newDowntime loads the site. An instance with something missing is refused: a sync removes its unit, and
// then not even the old state can start.
func newDowntime(cmd *cobra.Command, cfg *config.Config, configPath, name string, lc instance.Lifecycle, r jobs.Record, done func(string) bool, finish func(string) error) (*downtime, error) {
	tree, err := site.LoadTree(cfg.Paths.Site)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", unchanged(done), err)
	}
	o := unitOptions(cfg, configPath, "", "")
	o.Deploy, o.Only = []string{name}, name
	d := &downtime{cmd: cmd, cfg: cfg, opts: o, lc: lc, tree: tree, noted: notedMods(r.Points), done: done, finish: finish}
	return d, d.look(name)
}

// look resolves the instance with what is installed now.
func (d *downtime) look(name string) error {
	inst, err := resolve.Resolve(d.cfg, d.tree, name)
	if err == nil {
		err = installedCompletely(inst)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", unchanged(d.done), err)
	}
	d.inst = inst
	return nil
}

// point does the work of a point, unless it is finished.
func (d *downtime) point(name string, work func() error) error {
	if d.done(name) {
		return nil
	}
	if err := work(); err != nil {
		return err
	}
	return d.finish(name)
}

// waiting lists the mods that this job brings, sorted: what waits now, unless the units are switched
// already, and what it has noted.
func (d *downtime) waiting() []string {
	mods := slices.Collect(maps.Keys(d.noted))
	if !d.done(pointUnits) {
		mods = append(mods, units.Waiting(d.inst)...)
	}
	slices.Sort(mods)
	return slices.Compact(mods)
}

// lookAgain is waiting with the mods that the update check has installed meanwhile: a hook takes its time.
// They come along with the switch.
func (d *downtime) lookAgain() ([]string, error) {
	if !d.done(pointUnits) {
		if err := d.look(d.inst.Name); err != nil {
			return nil, err
		}
	}
	return d.waiting(), nil
}

// errSiteChanged says that the configuration is not the one that the job read. Nothing was written.
var errSiteChanged = errors.New("the configuration was changed meanwhile")

// siteChanged says whether the site is not the one that the job read, and says when it cannot be read at
// all. Only what the unit of the server is made of is compared: the site and the instance in it.
func (d *downtime) siteChanged() (bool, error) {
	tree, err := site.LoadTree(d.cfg.Paths.Site)
	if err != nil {
		return false, err
	}
	now, there := tree.Instances[d.inst.Name]
	if !there {
		return false, fmt.Errorf("%s is not in the site any more", d.inst.Name)
	}
	was := d.tree.Instances[d.inst.Name]
	return !reflect.DeepEqual(now, was) || !reflect.DeepEqual(tree.Site, d.tree.Site), nil
}

// reload loads the site again, after a step found that somebody changed it while the job ran, and looks at
// the server in it. It returns an error when the site cannot be used, and then the tree and the instance
// that the job works with stay as they were. A try that fails counts too: the job gives up after maxReloads.
func (d *downtime) reload() error {
	d.reloads++
	tree, err := site.LoadTree(d.cfg.Paths.Site)
	if err != nil {
		return err
	}
	wasTree, wasInst := d.tree, d.inst
	d.tree = tree
	if err := d.look(wasInst.Name); err != nil {
		d.tree, d.inst = wasTree, wasInst
		return err
	}
	return nil
}

// sayNotUsed says why the configuration that somebody changed meanwhile is not used. A job says it once:
// the server has to start, whatever the site says.
func (d *downtime) sayNotUsed(err error) {
	if d.told {
		return
	}
	d.told = true
	_, _ = fmt.Fprintf(d.cmd.ErrOrStderr(), "warning: the configuration changed while the job ran, and it is not used: %v\n", err)
}

// note records mods that wait, see pointMods.
func (d *downtime) note(mods []string) error {
	running, _ := units.Running(d.inst)
	var list []string
	for _, m := range mods {
		if _, have := d.noted[m]; !have {
			d.noted[m] = running.Mods[m]
			list = append(list, m+"="+running.Mods[m])
		}
	}
	if len(list) == 0 {
		return nil
	}
	return d.finish(pointMods + strings.Join(list, ","))
}

func (d *downtime) preUpdate(ctx context.Context, extra map[string]any) error {
	return d.point(pointPreUpdate, func() error {
		if err := instanceHooks(ctx, d.cmd.OutOrStdout(), d.cfg, d.inst, hookPreUpdate, nil, extra); err != nil {
			return fmt.Errorf("%w, %s", err, unchanged(d.done))
		}
		return nil
	})
}

func (d *downtime) postUpdate(ctx context.Context, extra map[string]any) error {
	return d.point(pointPostUpdate, func() error {
		if err := instanceHooks(ctx, d.cmd.OutOrStdout(), d.cfg, d.inst, hookPostUpdate, nil, extra); err != nil {
			return err
		}
		return ctx.Err() // a hook that a shutdown killed is only printed, and has not run
	})
}

// snapshot takes one snapshot, for the first of the reasons that the backup policy asks for. Without
// btrfs there is none, and the job goes on. then is what a failure means for the job, which its caller
// knows.
func (d *downtime) snapshot(ctx context.Context, then string, reasons ...backup.Reason) error {
	if err := backup.Check(d.cfg, d.inst); err != nil {
		_, _ = fmt.Fprintf(d.cmd.ErrOrStderr(), "warning: no snapshot before the update: %v\n", err)
		return nil
	}
	for _, reason := range reasons {
		res, took, err := backup.Before(ctx, backup.For(d.cfg, d.inst), d.inst.Backup, reason)
		if err != nil {
			return fmt.Errorf("the %s snapshot failed, %s: %w", reason, then, err)
		}
		printWarnings(d.cmd.ErrOrStderr(), res.Warnings)
		if took {
			_, _ = fmt.Fprintf(d.cmd.OutOrStdout(), "snapshot %s\n", res.Snapshot.ID)
			return nil
		}
	}
	return nil
}

// listSnapshot takes the mod_update snapshot before a mod list that the server did not run. DayZ deletes the
// items of a mod that is gone from the list at the next start, so the world before that is worth a snapshot.
// No hook runs for it: nothing is installed, the person edited the list.
func (d *downtime) listSnapshot(ctx context.Context, r jobs.Record, note func(string)) error {
	if d.done(pointSnapshot) {
		return nil
	}
	if added, removed := units.ListChanged(d.inst); len(added) == 0 && len(removed) == 0 {
		return nil
	}
	err := d.point(pointSnapshot, func() error {
		return d.snapshot(ctx, "the server starts with the new list", backup.ModUpdate)
	})
	if ctx.Err() != nil { // a shutdown: the job goes on after the boot, and the snapshot is taken then
		return err
	}
	if err != nil {
		d.snapshotFailed(ctx, r, err, note) // the point stays open, and the job goes on
	}
	return nil
}

// snapshotFailed says once that the snapshot before a changed list failed. The person changed the list, and a
// full disk at night must not keep the server down: a warning, an alert and a note.
func (d *downtime) snapshotFailed(ctx context.Context, r jobs.Record, err error, note func(string)) {
	if d.snapshotTold {
		return
	}
	d.snapshotTold = true
	logf := func(f string, a ...any) { _, _ = fmt.Fprintf(d.cmd.ErrOrStderr(), f+"\n", a...) }
	text := "no snapshot before the changed mod list: " + recordError(d.cfg, d.inst.Name, "the log of the job", logf)(err).Error()
	logf("warning: %s", text)
	note(text)
	send := newNotifier(d.cfg)
	if send == nil {
		return
	}
	what := string(r.Kind)
	if r.Reason == jobs.ReasonUpdate {
		what = "mod update"
	}
	ev := notify.Event{Kind: notify.KindJobFailed, Instance: d.inst.Name, Targets: d.inst.Notify.Discord,
		Data: map[string]any{"Job": what + " of " + d.inst.Name, "Error": text}}
	if nerr := send(ctx, ev); nerr != nil {
		logf("notification failed: %v", nerr)
	}
}

// errMoreMods says that other mods wait than the units step was begun with. Nothing was written.
var errMoreMods = errors.New("another mod update was installed meanwhile")

// syncUnits writes the units, that of the server with the current generations, which brings the mods. It
// returns no error only if systemd knows them. It takes a moment and goes
// on when ctx ends: half a switch would start the server with another build than its pin says. mods are
// those that the job knows of: with others, installed while it waited for the units, it is errMoreMods. With
// a site that somebody changed meanwhile it is errSiteChanged.
func (d *downtime) syncUnits(ctx context.Context, mods []string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), switchTimeout)
	defer cancel()
	o := d.opts
	o.Reload = true
	o.Check = func() error {
		changed, err := d.siteChanged()
		switch {
		case err != nil: // nothing is known about the change: the unit is written as the site was read
			d.sayNotUsed(err)
		case changed && d.reloads < maxReloads:
			return errSiteChanged
		}
		now, err := d.lookAgain()
		if err == nil && !slices.Equal(now, mods) {
			err = errMoreMods
		}
		return err
	}
	reload := serveReload(ctx, d.lc)
	res, err := units.Sync(ctx, o, d.tree, d.lc, false)
	printWarnings(d.cmd.ErrOrStderr(), res.Warnings)
	if err != nil {
		return err
	}
	for _, err := range res.Failed { // the timers can wait, the server cannot
		printWarnings(d.cmd.ErrOrStderr(), []string{err.Error()})
	}
	if err := reload(ctx); err != nil {
		printWarnings(d.cmd.ErrOrStderr(), []string{err.Error()})
	}
	return nil
}

// jobLog is where everything goes that a job prints: to the journal, and to the log file of the server.
// A write never fails, so that a full disk does not end a job.
type jobLog struct {
	mu    sync.Mutex
	out   io.Writer
	file  *os.File // nil without a file
	scrub func(string) string
}

// open opens the log file. A new job begins a new one, a job that goes on appends. Without such a job the
// file stays as it is.
func (l *jobLog) open(s jobs.Store, name, id string) error {
	path := s.LogPath(name)
	if path == "" {
		return nil // the runner refuses the name
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if rec, found, _ := s.Load(name); !found || rec.ID != id && rec.LaunchID != id {
		if _, err := s.PeekRequest(id); err != nil {
			return nil // the runner says so
		}
		flags |= os.O_TRUNC
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, flags, 0o600) //nolint:gosec // paths.db and a checked name
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.file = f
	return nil
}

func (l *jobLog) Write(b []byte) (int, error) {
	text := l.scrub(string(b))
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = io.WriteString(l.out, text) // see jobLog
	if l.file != nil {
		_, _ = l.file.WriteString(text)
	}
	return len(b), nil
}

// Close closes the file. A step that was left behind may still write.
func (l *jobLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close() // every line was written already
		l.file = nil
	}
}

// urlUser is the user part of a URL, which may have a password or a token in it. It ends at the last "@"
// before the path: a password may have one in it.
var urlUser = regexp.MustCompile(`(\w+://)[^/\s]*@`)

// scrubber hides the secrets that an error or a hook of a server may print: the password of its RCon, the URLs of
// the webhooks, and the user in any URL (a git remote). The password may be made or changed while the job runs,
// so it is read every time, and the old ones stay hidden.
func scrubber(cfg *config.Config, name string) func(string) string {
	return scrubberOf(cfg, func() []string {
		if filepath.Base(name) != name {
			return nil
		}
		return []string{name}
	}, nil)
}

// scrubberOfAll is scrubber for the output of a command that works on every server, and it hides the
// values of container.env of the site too: they are secrets of the servers, and a command that works
// on the whole site shows its files.
func scrubberOfAll(cfg *config.Config) func(string) string {
	return scrubberOf(cfg, func() (names []string) {
		es, _ := os.ReadDir(filepath.Join(cfg.Paths.Secrets, "rcon")) // no directory, no password
		for _, e := range es {
			names = append(names, e.Name())
		}
		return names
	}, func(add func(string)) { addEnvValues(cfg, add) })
}

// envEvery is how often the values of container.env are read again: a log line must not read files.
const envEvery = time.Second

// scrubberOf is the scrubber of the secrets of one server or of all of them. site != nil adds the
// values of container.env of the site to what is hidden.
func scrubberOf(cfg *config.Config, servers func() []string, site func(add func(string))) func(string) string {
	var mu sync.Mutex
	var hide []string  // guarded by mu
	var read time.Time // guarded by mu: when the values of the site were read last
	// add hides a value; the longer values are replaced first, so that one that holds another goes.
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(hide, s) {
			hide = append(hide, s)
			slices.SortStableFunc(hide, func(a, b string) int { return len(b) - len(a) })
		}
	}
	readPasswords := func() {
		for _, name := range servers() {
			if b, err := os.ReadFile(filepath.Join(cfg.Paths.Secrets, "rcon", name)); err == nil { //nolint:gosec // dzo's own secrets directory
				add(string(b))
			}
		}
	}
	for _, w := range cfg.Notify.Discord {
		add(w.URL)
	}
	readPasswords()
	return func(s string) string {
		mu.Lock()
		defer mu.Unlock()
		readPasswords()
		if site != nil && time.Since(read) >= envEvery {
			read = time.Now()
			site(add)
		}
		for _, secret := range hide {
			s = strings.ReplaceAll(s, secret, "***")
		}
		return urlUser.ReplaceAllString(s, "$1***@")
	}
}

// addEnvValues tells add the values of container.env of the site: of every server, of the defaults, of
// the clone that the web interface edits and of the trees that it reads. A secret can be in the newest
// commit only, and a tree of the mirror holds that commit.
func addEnvValues(cfg *config.Config, add func(string)) {
	dirs := []string{cfg.Paths.Site, saveCloneDir(cfg)}
	trees, err := filepath.Glob(filepath.Join(cfg.Paths.Cache, "web", "tree-*"))
	if err == nil {
		dirs = append(dirs, trees...)
	}
	for _, dir := range dirs {
		for _, pattern := range []string{"site.yaml", filepath.Join("instances", "*", "instance.yaml")} {
			paths, err := filepath.Glob(filepath.Join(dir, pattern))
			if err != nil {
				continue
			}
			for _, path := range paths {
				b, err := os.ReadFile(path) //nolint:gosec // dzo's own site checkout and clone
				if err != nil {
					continue
				}
				envValues(b, add)
			}
		}
	}
}

// envValues tells add the values of container.env of one file of the site. It walks the YAML tree and
// not the settings of dzo, so that a field that dzo refuses elsewhere in the file does not keep the
// values out of the log. A file that no YAML parses gives nothing: the check of a save reports it.
func envValues(file []byte, add func(string)) {
	var doc yaml.Node
	_ = yaml.Unmarshal(file, &doc)
	walkEnv(&doc, add)
}

// walkEnv takes the values of every `container: {env: {...}}` of a YAML tree.
func walkEnv(n *yaml.Node, add func(string)) {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			if key.Value == "container" {
				takeEnv(value, add)
			}
			walkEnv(value, add)
		}
		return
	}
	for _, c := range n.Content {
		walkEnv(c, add)
	}
}

// takeEnv takes the values of the env map of a container. A short value and a switch (true, false) are no
// secrets, and hiding them would spoil every other text.
func takeEnv(n *yaml.Node, add func(string)) {
	if n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		value := n.Content[i+1]
		if n.Content[i].Value != "env" || value.Kind != yaml.MappingNode {
			continue
		}
		for j := 1; j < len(value.Content); j += 2 {
			v := value.Content[j].Value
			if _, err := strconv.ParseBool(v); err != nil && utf8.RuneCountInString(v) >= 4 {
				add(v)
			}
		}
	}
}

// recordError makes of an error the one that the record and the history of a job of a server show. Who reads
// them may only know about that server: what is about the site or another server is not in it. Then the
// whole error goes to logf, which is that log, and has to hide the secrets.
func recordError(cfg *config.Config, name, log string, logf func(format string, a ...any)) func(error) error {
	scrub := scrubber(cfg, name)
	return func(err error) error {
		if err == nil {
			return nil
		}
		text, all := site.TextFor(name, err, "the site has an error that is not about this server, ask an admin ("+log+" has the details)")
		if !all {
			logf("%v", err)
		}
		return &scrubbed{scrub(text), err}
	}
}

// scrubbed is an error whose text hides the secrets. What it is, is still known.
type scrubbed struct {
	text string
	err  error
}

func (e *scrubbed) Error() string { return e.text }
func (e *scrubbed) Unwrap() error { return e.err }
