// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package setup is `dzo setup`: the first-time steps after installing the
// package, run as the service user. It checks the podman version, creates and
// checks the data directories, builds the two container images, tells the
// operator what is left to do for Steam, clones the site repo and installs the
// weekly image refresh timer. Every step is idempotent, so it can be run again
// after a package upgrade, and --dry-run only reports what it would do.
package setup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/bzed/dayz-server-operator/internal/btrfs"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/steam"
)

// DefaultImagesDir is where the package ships the Containerfiles.
const DefaultImagesDir = "/usr/share/dzo/images"

// SteamcmdWrapper runs steamcmd from the dzo-steamcmd image that setup builds.
// It is the default steamcmd on a host whose distribution packages none
// (Fedora, RHEL, Arch); the dzo binary and the package install it there.
const SteamcmdWrapper = "/usr/libexec/dzo/steamcmd-container"

// Images are the container images dzo builds: the directory below the images
// dir, and the tag the instance quadlets and the steamcmd jobs refer to.
var Images = []struct{ Dir, Tag string }{
	{"runtime", "localhost/dzo-runtime:latest"},
	{"steamcmd", "localhost/dzo-steamcmd:latest"},
}

const (
	minFreeGiB   = 10
	refreshTimer = "dzo-image-refresh"
)

// minPodmanMajor and minPodmanMinor are the oldest podman dzo works with.
// There is no upper bound: a newer major version is fine. The version is
// checked on the client, which is the podman that builds the images and writes
// the quadlets.
const (
	minPodmanMajor = 5
	minPodmanMinor = 4
)

// checkPodmanVersion checks a podman version (for example 5.4.2 or 5.8.6-dev:
// what `podman --version` prints after "podman version ", or a server's
// {{.Server.Version}}) against minPodman. It has no side effects and no access to the
// runner, so the remote check of a server's podman can reuse it.
func checkPodmanVersion(out string) error {
	v := strings.TrimSpace(out)
	major, minor, err := parsePodmanVersion(v)
	if err != nil {
		return err
	}
	if major < minPodmanMajor || (major == minPodmanMajor && minor < minPodmanMinor) {
		return fmt.Errorf("podman %s is too old: dzo needs podman %d.%d or newer", v, minPodmanMajor, minPodmanMinor)
	}
	return nil
}

// parsePodmanVersion takes the major and minor number from a version string.
// The patch number and a suffix such as -dev or -rc1 do not matter.
func parsePodmanVersion(s string) (major, minor int, err error) {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return 0, 0, fmt.Errorf("cannot parse podman version %q: want major.minor.patch", s)
	}
	if major, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, fmt.Errorf("cannot parse podman version %q: %w", s, err)
	}
	if minor, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, fmt.Errorf("cannot parse podman version %q: %w", s, err)
	}
	return major, minor, nil
}

// Exec runs a command and returns its combined output; tests replace it.
type Exec func(ctx context.Context, name string, args ...string) ([]byte, error)

// Options configure Run.
type Options struct {
	Cfg       *config.Config
	ImagesDir string // default DefaultImagesDir
	UnitDir   string // systemd user unit directory, default ~/.config/systemd/user
	DzoBinary string // what the refresh timer runs, default config.yaml binary
	// ConfigPath is the config.yaml given with --config when it is not the default; the refresh
	// timer then runs with it, as it does with a non-default ImagesDir.
	ConfigPath string
	DryRun     bool
	// ImagesOnly rebuilds the images (pulling the base image again, without the layer cache), prunes
	// the old ones, and does nothing else. The weekly timer runs it.
	ImagesOnly bool
	Out        io.Writer
	Exec       Exec
	Geteuid    func() int // default os.Geteuid
	// LookPath finds a program in PATH; default exec.LookPath.
	LookPath func(string) (string, error)
	// Groups returns the names of the groups of the current user; default: the process's groups.
	Groups func() []string
}

type runner struct {
	Options
	problems int
}

func (r *runner) say(level, format string, a ...any) {
	if level == "error" {
		r.problems++
	}
	_, _ = fmt.Fprintf(r.Out, "%-5s %s\n", level, fmt.Sprintf(format, a...))
}

// Run performs the setup steps and reports each one. It returns an error if
// anything that must work does not; warnings are not errors.
func Run(ctx context.Context, o Options) error {
	if o.ImagesDir == "" {
		o.ImagesDir = DefaultImagesDir
	}
	if o.Exec == nil {
		o.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput() //nolint:gosec // fixed tools (podman, systemctl) with arguments built here
		}
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Geteuid == nil {
		o.Geteuid = os.Geteuid
	}
	if o.LookPath == nil {
		o.LookPath = exec.LookPath
	}
	if o.Groups == nil {
		o.Groups = processGroups
	}
	r := &runner{Options: o}
	if r.Geteuid() == 0 {
		r.say("error", "run dzo setup as the service user, not as root (sudo -iu dayz dzo setup): rootless podman and the user's systemd need it")
		return errors.New("setup: must not run as root")
	}
	// The podman check comes first: everything below that runs podman needs it,
	// and with --images-only it is the only thing that can be checked before the
	// build. The check only reads a version, so a dry run does it too.
	podmanOK := r.podmanVersion(ctx)
	if o.ImagesOnly {
		if podmanOK {
			r.images(ctx, true)
		}
	} else {
		r.journal()
		r.paths()
		if podmanOK {
			r.images(ctx, false)
			if r.Cfg.Remote() {
				r.remote(ctx)
			}
		}
		r.steam()
		r.site(ctx)
		r.refreshTimer(ctx)
	}
	if r.problems > 0 {
		return fmt.Errorf("setup: %d problem(s), see above", r.problems)
	}
	return nil
}

// firstRegularUID is where systemd's regular users start (login.defs UID_MIN). Below it a user is
// a system user, for which journald keeps no journal of its own.
const firstRegularUID = 1000

func processGroups() []string {
	gids, _ := os.Getgroups()
	var names []string
	for _, g := range gids {
		if grp, err := user.LookupGroupId(strconv.Itoa(g)); err == nil {
			names = append(names, grp.Name)
		}
	}
	return names
}

// journal checks that `dzo logs` (journalctl --user) will show this user's services: journald only
// keeps a journal for a user of its own for a regular user (UID 1000 or higher); a system user's
// service logs go to the system journal, which it may only read as a member of one of the journal
// groups.
func (r *runner) journal() {
	uid := r.Geteuid()
	if uid >= firstRegularUID {
		r.say("ok", "UID %d is a regular user: its services have a journal of their own, dzo logs works", uid)
		return
	}
	for _, g := range r.Groups() {
		if g == "systemd-journal" || g == "adm" {
			r.say("ok", "UID %d is a system user, but a member of %s: it can read the system journal", uid, g)
			return
		}
	}
	r.say("warn", "UID %d is a system user: systemd keeps no journal for it, so dzo logs shows nothing. Either add the user to the systemd-journal group (usermod -aG systemd-journal <user>, then start a new session; it then reads the whole system journal), or use an account with a UID of %d or higher (docs: Installation)", uid, firstRegularUID)
}

func (r *runner) paths() {
	p := r.Cfg.Paths
	for _, d := range []struct {
		name, dir string
		mode      os.FileMode
	}{
		{"data", p.Data, 0o750}, {"instances", p.Instances, 0o750}, {"snapshots", p.Snapshots, 0o750}, {"logs", p.Logs, 0o750},
		{"cache", p.Cache, 0o750}, {"secrets", p.Secrets, 0o700}, {"db", p.DB, 0o750},
	} {
		switch fi, err := os.Stat(d.dir); {
		case err == nil && !fi.IsDir():
			r.say("error", "paths.%s %s is not a directory", d.name, d.dir)
		case err == nil:
			if err := writable(d.dir); err != nil {
				r.say("error", "paths.%s %s is not writable for this user: %v", d.name, d.dir, err)
				continue
			}
			r.say("ok", "paths.%s %s", d.name, d.dir)
		case r.DryRun:
			r.say("todo", "create paths.%s %s (%04o)", d.name, d.dir, d.mode)
		default:
			if err := os.MkdirAll(d.dir, d.mode); err != nil {
				r.say("error", "create paths.%s %s: %v", d.name, d.dir, err)
				continue
			}
			r.say("ok", "created paths.%s %s (%04o)", d.name, d.dir, d.mode)
		}
	}
	r.filesystems()
}

func writable(dir string) error {
	f, err := os.CreateTemp(dir, ".dzo-setup-*")
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// existing is dir, or its nearest ancestor that exists, so a directory that
// setup has not created yet (dry run) can still be checked.
func existing(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}

func device(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil //nolint:unconvert // Dev is uint32 on some platforms
}

func (r *runner) filesystems() {
	p := r.Cfg.Paths
	inst, snap := existing(p.Instances), existing(p.Snapshots)
	di, err1 := device(inst)
	ds, err2 := device(snap)
	if err1 == nil && err2 == nil && di != ds {
		r.say("error", "paths.snapshots (%s) is not on the same filesystem as paths.instances (%s): a snapshot cannot cross filesystems", p.Snapshots, p.Instances)
	}
	var st syscall.Statfs_t
	if on, err := btrfs.IsBtrfs(inst); err == nil && !on {
		r.say("warn", "paths.instances %s is not on btrfs; the btrfs snapshot backups (docs: Backups) need it", p.Instances)
	} else if err == nil && !btrfs.UserSubvolRmAllowed(snap) {
		r.say("info", "paths.snapshots %s is mounted without user_subvol_rm_allowed: deleting old snapshots works but takes time proportional to their size; the mount option makes it instant", p.Snapshots)
	}
	if err := syscall.Statfs(existing(p.Data), &st); err == nil {
		if free := st.Bavail * uint64(st.Bsize) >> 30; free < minFreeGiB { //nolint:gosec // block size is positive
			r.say("warn", "only %d GiB free below paths.data %s; a server build and a few mods need about %d GiB", free, p.Data, minFreeGiB)
		}
	}
}

// podmanVersion reports the client version and checks that it is new enough.
// It returns false when podman is missing, unreadable or too old, so the
// caller skips the steps that would only repeat the same failure.
//
// It asks `podman --version`, not `podman version`: rootless, the latter sets
// up the user namespace before it prints anything, and fails where that is
// not possible yet (no subuid range, an unprivileged container) with a
// newuidmap error that says nothing about the version.
func (r *runner) podmanVersion(ctx context.Context) bool {
	out, err := r.Exec(ctx, "podman", "--version")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		r.say("error", "podman is not installed")
		return false
	case err != nil:
		r.say("error", "podman --version: %v\n%s", err, strings.TrimSpace(string(out)))
		return false
	}
	v := strings.TrimSpace(string(out))
	v = strings.TrimPrefix(v, "podman version ") // "podman version 5.4.2"
	if err := checkPodmanVersion(v); err != nil {
		r.say("error", "%v", err)
		return false
	}
	r.say("ok", "podman %s", v)
	return true
}

// remote checks what podman.mode remote needs from the other side of
// CONTAINER_HOST, in the order of the output: the podman server is new enough,
// it sees paths.data at the same path (the game containers mount it), and it
// uses systemd cgroups (the instance health checks are systemd units there).
// The first and the last are read-only and run in a dry run too; the mount
// check starts a container, so a dry run only says that it cannot do it.
func (r *runner) remote(ctx context.Context) {
	r.remoteVersion(ctx)
	r.samePath(ctx)
	r.systemdCgroups(ctx)
}

// remoteVersion checks the host's podman, not the client dzo runs: the client
// can be new enough locally while the server builds the containers and runs the
// instances.
func (r *runner) remoteVersion(ctx context.Context) {
	out, err := r.Exec(ctx, "podman", "version", "--format", "{{.Server.Version}}")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		r.say("error", "podman is not installed")
		return
	case err != nil:
		r.say("error", "the host's podman server version: %v\n%s", err, strings.TrimSpace(string(out)))
		return
	}
	v := strings.TrimSpace(string(out))
	if _, _, err := parsePodmanVersion(v); err != nil {
		r.say("error", "the host's podman: %v", err)
		return
	}
	if err := checkPodmanVersion(v); err != nil {
		r.say("error", "the host's %v", err)
		return
	}
	r.say("ok", "podman server %s", v)
}

// samePath checks that the host's podman sees paths.data at the same path,
// which every container of an instance mounts: a file written here must be
// readable in the runtime image at exactly its path. The file is random, so a
// stale or shared directory cannot fake the answer, and private; it is removed
// again whether the check succeeds or fails.
func (r *runner) samePath(ctx context.Context) {
	data := r.Cfg.Paths.Data
	if r.DryRun {
		r.say("info", "a dry run cannot check whether paths.data %s is mounted at the same path on the host", data)
		return
	}
	img := Images[0].Tag // runtime; it has cat
	if out, err := r.Exec(ctx, "podman", "image", "exists", img); err != nil {
		r.say("error", "the runtime image %s is missing, cannot check whether paths.data %s is mounted at the same path on the host: %v %s", img, data, err, strings.TrimSpace(string(out)))
		return
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		r.say("error", "cannot make the test file for paths.data %s: %v", data, err)
		return
	}
	content := hex.EncodeToString(b)
	marker := filepath.Join(data, ".dzo-setup-"+hex.EncodeToString(b[:8]))
	if err := os.WriteFile(marker, []byte(content), 0o600); err != nil {
		r.say("error", "paths.data %s is not writable for this user: %v", data, err)
		return
	}
	defer os.Remove(marker) //nolint:errcheck // a scratch file, gone either way
	out, err := r.Exec(ctx, "podman", "run", "--rm", "-v", data+":"+data+":ro", img, "cat", marker)
	if err != nil {
		r.say("error", "paths.data %s is not mounted at the same path on the host: %v\n%s", data, err, strings.TrimSpace(string(out)))
		return
	}
	if got := strings.TrimSpace(string(out)); got != content {
		r.say("error", "paths.data %s is not mounted at the same path on the host: the container read %q, not what dzo wrote", data, got)
		return
	}
	r.say("ok", "paths.data %s is mounted at the same path on the host", data)
}

// systemdCgroups checks the host's cgroup manager. The supervisor runs the
// instance health checks as systemd units there; with the cgroupfs driver they
// never run, and since an instance only becomes ready when its health check
// passes, it would never become ready.
func (r *runner) systemdCgroups(ctx context.Context) {
	out, err := r.Exec(ctx, "podman", "info", "--format", "{{.Host.CgroupManager}}")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		r.say("error", "podman is not installed")
		return
	case err != nil:
		r.say("error", "the host's podman info: %v\n%s", err, strings.TrimSpace(string(out)))
		return
	}
	if mgr := strings.TrimSpace(string(out)); mgr != "systemd" {
		r.say("error", "the host's podman does not use systemd: container health checks never run there, and no instance would become ready")
		return
	}
	r.say("ok", "the host's podman uses systemd cgroups")
}

func (r *runner) images(ctx context.Context, rebuild bool) {
	for _, img := range Images {
		dir := filepath.Join(r.ImagesDir, img.Dir)
		file := filepath.Join(dir, "Containerfile")
		if _, err := os.Stat(file); err != nil {
			r.say("error", "%s is missing: the package is incomplete", file)
			continue
		}
		_, err := r.Exec(ctx, "podman", "image", "exists", img.Tag)
		if errors.Is(err, exec.ErrNotFound) {
			r.say("error", "podman is not installed")
			return
		}
		switch {
		case err == nil && !rebuild:
			r.say("ok", "image %s exists", img.Tag)
		case r.DryRun:
			r.say("todo", "build image %s from %s", img.Tag, file)
		default:
			// --pull=always, not newer: newer kept a stale base on podman 5.4.2 without a word.
			// --no-cache: a cached apt layer would keep the old packages when the base has not moved,
			// and the weekly refresh is there for Debian's security updates.
			if out, err := r.Exec(ctx, "podman", "build", "--pull=always", "--no-cache", "-t", img.Tag, "-f", file, dir); err != nil {
				r.say("error", "build image %s: %v\n%s", img.Tag, err, strings.TrimSpace(string(out)))
				continue
			}
			r.say("ok", "built image %s", img.Tag)
		}
	}
	if rebuild && !r.DryRun {
		// the previous builds are untagged now
		if out, err := r.Exec(ctx, "podman", "image", "prune", "-f"); err != nil {
			r.say("warn", "podman image prune: %v\n%s", err, strings.TrimSpace(string(out)))
		}
	}
}

func (r *runner) steam() {
	// Which steamcmd the downloads run decides whole host setups: a
	// distribution without a steamcmd package (Fedora, RHEL, Arch) uses the
	// image, and the operator should see that before the login prompt.
	if path, err := r.LookPath("steamcmd"); err == nil {
		r.say("info", "steamcmd: using %s", path)
	} else {
		r.say("info", "steamcmd: not installed, using %s (the dzo-steamcmd image)", SteamcmdWrapper)
	}
	acct := r.Cfg.Steam.Account
	if acct == "" {
		r.say("warn", "steam.account is not set in config.yaml; mod and server downloads need it")
		return
	}
	st, err := steam.LoadStatus(filepath.Join(r.Cfg.Paths.Secrets, "steam-status.json"))
	if err == nil && st.Account == acct && st.LastSuccessAt != nil && !st.AuthRequired {
		r.say("ok", "steam account %s is logged in", acct)
		return
	}
	r.say("todo", "log in to Steam (needs your password and Steam Guard code): dzo steam login --user %s", acct)
}

func (r *runner) site(ctx context.Context) {
	s := r.Cfg.Site
	if s.Remote == "" {
		r.say("warn", "site.remote is not set in config.yaml; there is no site config to read yet")
		return
	}
	branch := s.Branch
	if branch == "" {
		branch = "main"
	}
	repo := &site.Repo{Dir: r.Cfg.Paths.Site, RemoteURL: s.Remote, Branch: branch, DeployKeyPath: s.DeployKeyPath, AutoPush: s.AutoPush}
	switch {
	case repo.Cloned():
		r.say("ok", "site repo %s is checked out", repo.Dir)
	case r.DryRun:
		r.say("todo", "clone %s (%s) to %s", s.Remote, branch, repo.Dir)
	default:
		if err := repo.Clone(ctx); err != nil {
			r.say("error", "clone the site repo: %v", err)
			return
		}
		r.say("ok", "cloned the site repo to %s", repo.Dir)
	}
}

// refreshCommand is the timer's command line: the unit has no way to guess a non-default config or
// images directory, so they are written into it.
func (r *runner) refreshCommand(bin string) string {
	cmd := bin + " setup --images-only"
	if r.ConfigPath != "" {
		cmd += " --config " + unitArg(r.ConfigPath)
	}
	if r.ImagesDir != DefaultImagesDir {
		cmd += " --images-dir " + unitArg(r.ImagesDir)
	}
	return cmd
}

// unitArg quotes an argument for a systemd ExecStart line when it needs it.
func unitArg(s string) string {
	if strings.ContainsAny(s, " \t\"'\\;$%") {
		return strconv.Quote(strings.ReplaceAll(s, "%", "%%"))
	}
	return s
}

func (r *runner) refreshTimer(ctx context.Context) {
	dir := r.UnitDir
	if dir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			r.say("error", "cannot find the user's systemd directory: %v", err)
			return
		}
		dir = filepath.Join(cfg, "systemd", "user")
	}
	bin := r.DzoBinary
	if bin == "" {
		bin = r.Cfg.Binary
	}
	if bin == "" {
		bin = "/usr/bin/dzo"
	}
	t := instance.TimerUnit{
		Name: refreshTimer, Description: "Rebuild the dzo container images (security updates)",
		ExecStart: r.refreshCommand(bin), OnCalendar: []string{"weekly"}, Persistent: true,
	}
	if r.DryRun {
		r.say("todo", "install %s.timer in %s and enable it", refreshTimer, dir)
		return
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		r.say("error", "create %s: %v", dir, err)
		return
	}
	if _, _, err := instance.WriteTimerUnit(dir, t); err != nil {
		r.say("error", "write %s units: %v", refreshTimer, err)
		return
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "--now", refreshTimer + ".timer"}} {
		if out, err := r.Exec(ctx, "systemctl", args...); err != nil {
			r.say("warn", "wrote the %s units to %s, but systemctl %s failed (no user session? run: loginctl enable-linger): %v %s", refreshTimer, dir, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			return
		}
	}
	r.say("ok", "weekly image refresh timer %s.timer is enabled", refreshTimer)
}
