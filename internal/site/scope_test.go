// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Who may know about one server only does not learn the names of the others from an error of the site.
func TestTextForLeavesOutOtherServers(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "site.yaml", "imagee: beta\n")
	write(t, dir, "integrations/maps/v.yaml", "gitt: beta\n")
	write(t, dir, "integrations/mods/1/integration.yaml", "beta: x\n")
	write(t, dir, "instances/alpha/instance.yaml", "bogus: x\n")
	write(t, dir, "instances/beta/instance.yaml", "name: [\n")
	write(t, dir, "instances/gamma/instance.yaml", strings.Replace(goodInstance, "name: a", "name: gamma", 1))
	write(t, dir, "instances/gamma/integrations/7/integration.yaml", "bogus: x\n")
	_, err := LoadTree(dir)
	require.Error(t, err)
	err = fmt.Errorf("nothing was changed: %w", err)

	text, all := TextFor("alpha", err, "ask an admin")
	assert.False(t, all)
	assert.True(t, strings.HasPrefix(text, "nothing was changed: "), text)
	assert.Contains(t, text, "alpha/instance.yaml")
	assert.Equal(t, 1, strings.Count(text, "ask an admin"), text)
	for _, other := range []string{"beta", "gamma", "site.yaml", "integrations"} {
		assert.NotContains(t, text, other)
	}
	text, _ = TextFor("gamma", err, "ask an admin")
	assert.Contains(t, text, filepath.Join("gamma", "integrations"))
	assert.NotContains(t, text, "alpha")
	assert.Contains(t, err.Error(), "beta/instance.yaml", "the error itself says everything")
}

func TestTextForKeepsTheRest(t *testing.T) {
	plain := errors.New("the disk is full")
	other := &ScopeError{Instance: "beta", Err: errors.New("beta is broken")}
	for _, c := range []struct {
		err  error
		want string
		all  bool
	}{
		{plain, "the disk is full", true},
		{fmt.Errorf("x: %w", &ScopeError{Instance: "alpha", Err: plain}), "x: the disk is full", true},
		{fmt.Errorf("x: %w", other), "x: N", false},
		{fmt.Errorf("%w; %w, because: %w", other, plain, other), "N; the disk is full, because: N", false},
		{fmt.Errorf("a: %w", fmt.Errorf("b: %w (%w)", plain, other)), "a: b: the disk is full (N)", false},
		{&ScopeError{Instance: "alpha", Err: fmt.Errorf("x: %w", other)}, "x: N", false},
		{&ScopeError{Err: plain}, "N", false},
		{reworded{other}, "N", false},
	} {
		text, all := TextFor("alpha", c.err, "N")
		assert.Equal(t, c.want, text, "%v", c.err)
		assert.Equal(t, c.all, all, "%v", c.err)
	}
	require.ErrorIs(t, other, other.Err)
}

// The administrator of one server cannot correct these, but has to know that no file of the site is wrong.
func TestTextForNamesAnErrorOfTheHost(t *testing.T) {
	for errno, want := range map[syscall.Errno]string{
		syscall.ENOSPC: "no space left on device", syscall.EDQUOT: "disk quota exceeded", syscall.EROFS: "read-only file system",
		syscall.EACCES: "permission denied", syscall.EIO: "input/output error",
	} {
		cause := &fs.PathError{Op: "write", Path: "/srv/beta/.unit-1.tmp", Err: errno}
		for _, err := range []error{&ScopeError{Err: fmt.Errorf("units: %w", cause)}, &ScopeError{Instance: "beta", Err: errors.Join(errors.New("beta is broken"), cause)}} {
			text, all := TextFor("alpha", fmt.Errorf("nothing was changed: %w", err), "N")
			assert.Equal(t, "nothing was changed: the host has an error: "+want, text)
			assert.False(t, all, "the log has the path")
		}
	}
	text, _ := TextFor("alpha", &ScopeError{Err: &fs.PathError{Op: "open", Path: "/srv/beta", Err: syscall.ENOENT}}, "N")
	assert.Equal(t, "N", text, "a file of the site is missing")
}

// reworded does not have the text of its cause in its own.
type reworded struct{ err error }

func (r reworded) Error() string { return "BETA IS BROKEN" }
func (r reworded) Unwrap() error { return r.err }
