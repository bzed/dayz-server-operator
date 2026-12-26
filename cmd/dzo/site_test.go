// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// siteConfig writes a config.yaml whose site checkout is the synthetic site
// repo used by internal/resolve's golden tests.
func siteConfig(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	site, err := filepath.Abs("../../internal/resolve/testdata/site")
	require.NoError(t, err)
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("paths:\n  data: "+dir+"\n  site: "+site+"\n"), 0o600))
	return path
}

func TestInstanceShow(t *testing.T) {
	out, err := runCmd(t, "instance", "show", "alpha", "--config", siteConfig(t))
	require.NoError(t, err, "instance show: %s", out)
	for _, want := range []string{"name: alpha", "app_id: 223350", "missing:", "mod 1559212036: not downloaded"} {
		assert.Contains(t, out, want, "output missing %q", want)
	}
}

func TestInstanceShowQuadletNeedsInstall(t *testing.T) {
	_, err := runCmd(t, "instance", "show", "alpha", "--quadlet", "--config", siteConfig(t))
	require.Error(t, err, "expected an error for --quadlet on an instance that is not installed")
}

func TestInstanceShowQuadlet(t *testing.T) {
	cfg := siteConfig(t)
	// "install" everything alpha needs
	data := filepath.Dir(cfg)
	for _, p := range []string{"products/dayz-stable", "workshop/221100/1559212036", "workshop/221100/1828439124"} {
		root := filepath.Join(data, "cache", p)
		require.NoError(t, os.MkdirAll(filepath.Join(root, "1"), 0o750))
		require.NoError(t, os.Symlink("1", filepath.Join(root, "current")))
	}
	out, err := runCmd(t, "instance", "show", "alpha", "--quadlet", "--config", cfg)
	require.NoError(t, err, "instance show --quadlet: %s", out)
	assert.Contains(t, out, "ContainerName=dzo-alpha")
}

func TestInstanceShowUnknown(t *testing.T) {
	_, err := runCmd(t, "instance", "show", "nope", "--config", siteConfig(t))
	require.Error(t, err, "expected an error for an unknown instance")
}

func TestConfigValidateResolvesSite(t *testing.T) {
	out, err := runCmd(t, "config", "validate", "--config", siteConfig(t))
	require.NoError(t, err, "config validate: %s", out)
	assert.Contains(t, out, "2 instances resolve")
	assert.Contains(t, out, "note: alpha:")
}

func TestConfigValidateReportsBrokenSite(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "site", "instances", "x")
	require.NoError(t, os.MkdirAll(bad, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(bad, "instance.yaml"), []byte("name: x\nbogus: 1\n"), 0o600))
	cfg := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("paths:\n  data: "+dir+"\n"), 0o600))
	_, err := runCmd(t, "config", "validate", "--config", cfg)
	require.Error(t, err, "expected an error for an unknown key in instance.yaml")
}

func TestConfigValidateUnresolvableSite(t *testing.T) {
	dir := t.TempDir()
	inst := filepath.Join(dir, "site", "instances", "x")
	require.NoError(t, os.MkdirAll(inst, 0o750))
	y := "name: x\nproduct: ghost\nmap: m\nmission_source: {git: g, ref: r, path: p}\nports: {game: 1}\nnetwork: host\n"
	require.NoError(t, os.WriteFile(filepath.Join(inst, "instance.yaml"), []byte(y), 0o600))
	cfg := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("paths:\n  data: "+dir+"\n"), 0o600))
	_, err := runCmd(t, "config", "validate", "--config", cfg)
	require.ErrorContains(t, err, "unknown product")
}

// runCmdWithContext runs a command with ctx, like runCmd, and returns stdout and stderr apart.
func runCmdWithContext(t testing.TB, ctx context.Context, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newRootCmd()
	var out, errs syncBuf
	cmd.SetOut(&out)
	cmd.SetErr(&errs)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(ctx)
	return out.String(), errs.String(), err
}

// siteCheckout is a site checkout with a remote, and the config.yaml that names it.
type siteCheckout struct {
	t                      testing.TB
	cfg, dir, remote, data string
	commit                 int
}

func newSiteCheckout(t testing.TB) *siteCheckout {
	t.Helper()
	s := &siteCheckout{t: t, data: t.TempDir()}
	s.dir = filepath.Join(s.data, "site")
	s.remote = filepath.Join(t.TempDir(), "remote.git")
	s.git(t.TempDir(), "init", "--bare", "--initial-branch=main", s.remote)
	seed := t.TempDir()
	s.git(seed, "init", "--initial-branch=main", ".")
	writeFile(t, filepath.Join(seed, "site.yaml"), "defaults: {}\n")
	s.git(seed, "add", "-A")
	s.git(seed, "commit", "-m", "initial")
	s.git(seed, "remote", "add", "origin", s.remote)
	s.git(seed, "push", "origin", "main")
	s.git(s.data, "clone", s.remote, s.dir)
	// dzo site commit commits as the user of the checkout.
	s.git(s.dir, "config", "user.name", "dzo")
	s.git(s.dir, "config", "user.email", "dzo@example.invalid")
	s.cfg = filepath.Join(s.data, "config.yaml")
	writeFile(t, s.cfg, "paths:\n  data: "+s.data+"\nsite:\n  remote: "+s.remote+"\n  branch: main\n")
	return s
}

func (s *siteCheckout) git(dir string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=dzo", "-c", "user.email=dzo@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(s.t, err, "git %v: %s", args, out)
	return string(out)
}

// write puts a file into the checkout, without a commit.
func (s *siteCheckout) write(name string) {
	s.t.Helper()
	s.commit++
	writeFile(s.t, filepath.Join(s.dir, name), "x: "+strconv.Itoa(s.commit)+"\n")
}

// writeAndCommit puts a file into the checkout and commits it there.
func (s *siteCheckout) writeAndCommit(name string) {
	s.t.Helper()
	s.write(name)
	s.git(s.dir, "add", "-A")
	s.git(s.dir, "commit", "-m", "local change")
}

// rejectPushes makes the remote refuse every push, or allow them again.
func (s *siteCheckout) rejectPushes(reject bool) {
	s.t.Helper()
	hook := filepath.Join(s.remote, "hooks", "pre-receive")
	if !reject {
		require.NoError(s.t, os.Remove(hook))
		return
	}
	writeFile(s.t, hook, "#!/bin/sh\necho 'the branch is protected'\nexit 1\n")
	require.NoError(s.t, os.Chmod(hook, 0o755)) //nolint:gosec // a git hook of a test remote
}

func TestSiteCommitPushesExistingCommits(t *testing.T) {
	s := newSiteCheckout(t)
	s.writeAndCommit("local.yaml")

	out, _, err := runCmdWithContext(t, t.Context(), "site", "commit", "-m", "x", "--config", s.cfg)
	require.NoError(t, err, "commit without --push: %s", out)
	assert.Contains(t, out, "nothing to commit", "without --push the commit stays where it is")

	out, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "x", "--push", "--config", s.cfg)
	require.NoError(t, err, "commit --push: %s", out)
	assert.Contains(t, out, "pushed 1 commit\n", "the commit that exists goes out")

	out, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "x", "--push", "--config", s.cfg)
	require.NoError(t, err, "nothing left to push: %s", out)
	assert.Contains(t, out, "nothing to commit")

	for i := range 3 {
		s.writeAndCommit("more" + strconv.Itoa(i) + ".yaml")
	}
	out, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "x", "--push", "--config", s.cfg)
	require.NoError(t, err, "three commits ahead: %s", out)
	assert.Contains(t, out, "pushed 3 commits\n")

	// A commit of the command itself still says so.
	s.write("new.yaml")
	out, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "x", "--push", "--config", s.cfg)
	require.NoError(t, err, "a commit of its own: %s", out)
	assert.Contains(t, out, "committed")

	// A push that the remote refuses is an error, and the next --push sends the commit.
	s.rejectPushes(true)
	s.write("refused.yaml")
	_, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "y", "--push", "--config", s.cfg)
	require.ErrorContains(t, err, "protected", "the answer of the remote is in the error")
	s.rejectPushes(false)
	out, _, err = runCmdWithContext(t, t.Context(), "site", "commit", "-m", "z", "--push", "--config", s.cfg)
	require.NoError(t, err, "the next --push: %s", out)
	assert.Contains(t, out, "pushed 1 commit\n", "the commit of the refused push goes out")
}

func TestValidateWarnsAboutRanges(t *testing.T) {
	data := t.TempDir()
	instance := func(name string, port int, updates string) {
		dir := filepath.Join(data, "site", "instances", name)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		y := "name: " + name + "\nproduct: dayz-stable\nmap: m\n" +
			"mission_source: {git: g, ref: r, path: p}\nports: {game: " + strconv.Itoa(port) + "}\nnetwork: host\n"
		writeFile(t, filepath.Join(dir, "instance.yaml"), y+updates)
	}
	instance("livonia", 2302, "updates:\n  quiet_hours: [\"18-24\"]\n  window: [\"06:00\"]\n")
	instance("inherits", 2303, "")
	instance("ok", 2304, "updates:\n  quiet_hours: [\"20:00-23:00\"]\n")
	writeFile(t, filepath.Join(data, "site", "site.yaml"), "defaults:\n  updates:\n    quiet_hours: [\"18-24\"]\n")
	cfg := filepath.Join(data, "config.yaml")
	writeFile(t, cfg, "paths:\n  data: "+data+"\n")

	out, errOut, err := runCmdWithContext(t, t.Context(), "site", "validate", "--config", cfg)
	require.NoError(t, err, "a range that dzo cannot read is a warning, not an error: %s", out+errOut)
	assert.Contains(t, out, "livonia", "every instance still resolves")
	for _, want := range []string{
		`warning: livonia: updates.quiet_hours: invalid range "18-24": invalid time "18", want "HH:MM"`,
		`warning: livonia: updates.window: invalid range "06:00", want "HH:MM-HH:MM"`,
		`warning: site.yaml: defaults.updates.quiet_hours: invalid range "18-24": invalid time "18", want "HH:MM"`,
	} {
		assert.Contains(t, errOut, want, "the warning on stderr")
	}
	assert.NotContains(t, errOut, "inherits: updates", "an instance is not warned about a value of the site defaults")
	assert.NotContains(t, errOut, "ok: updates", "a range that dzo reads is no warning")
}
