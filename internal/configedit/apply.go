// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// sitePath is the file of the site defaults below the site.
const sitePath = "site.yaml"

// instancePath is the file of one server below the site.
func instancePath(name string) string { return "instances/" + name + "/instance.yaml" }

// fileEdits is the edits of one file, with its place in the order the files are
// written.
type fileEdits struct {
	path     string
	instance bool // an instance file, not site.yaml
	idx      []int
}

// group is the files that the edits change, site.yaml first: the defaults count for
// the checks of every server, so they are written before them.
func group(edits []Edit) []fileEdits {
	var out []fileEdits
	at := map[string]int{}
	add := func(e Edit, i int) {
		path, instance := sitePath, false
		if e.Instance != "" {
			path, instance = instancePath(e.Instance), true
		}
		k, ok := at[path]
		if !ok {
			k = len(out)
			at[path] = k
			out = append(out, fileEdits{path: path, instance: instance})
		}
		out[k].idx = append(out[k].idx, i)
	}
	for i, e := range edits {
		if e.Instance == "" && !e.isSetting() {
			continue
		}
		add(e, i)
	}
	// site.yaml goes first, also when its edits come later in the list.
	slices.SortStableFunc(out, func(a, b fileEdits) int {
		switch {
		case a.path == b.path:
			return 0
		case a.path == sitePath:
			return -1
		case b.path == sitePath:
			return 1
		}
		return 0
	})
	return out
}

// readFile reads one file of the site. A file that is not there is a *MissingError,
// a file that is a symbolic link an *UnsafeError.
func readFile(read func(path string) ([]byte, error), path string) ([]byte, error) {
	b, err := read(path)
	switch {
	case err == nil:
		return b, nil
	case errors.Is(err, fs.ErrNotExist):
		name := strings.TrimSuffix(strings.TrimPrefix(path, "instances/"), "/instance.yaml")
		return nil, &MissingError{Name: name}
	case errors.Is(err, site.ErrLink):
		return nil, &UnsafeError{Path: path, Why: "the file is a symbolic link, so this change has to be made in git"}
	}
	return nil, err
}

// readSite reads site.yaml. A site without one has no defaults; a file that is a
// symbolic link is an *UnsafeError.
func readSite(read func(path string) ([]byte, error)) ([]byte, error) {
	b, err := read(sitePath)
	switch {
	case err == nil:
		return b, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, site.ErrLink):
		return nil, &UnsafeError{Path: sitePath, Why: "the file is a symbolic link, so this change has to be made in git"}
	}
	return nil, err
}

// readOf is the reader for one file of the site: readSite for site.yaml, which a site
// may not have, and readFile for the file of a server.
func readOf(path string) func(func(string) ([]byte, error), string) ([]byte, error) {
	if path == sitePath {
		return func(read func(string) ([]byte, error), _ string) ([]byte, error) { return readSite(read) }
	}
	return readFile
}

// withPath names the file in an error that the editor raised without one.
func withPath(err error, path string) error {
	var unsafeErr *UnsafeError
	if errors.As(err, &unsafeErr) && unsafeErr.Path == "" {
		return &UnsafeError{Path: path, Why: unsafeErr.Why}
	}
	return err
}

// ApplyAll applies the edits to the files of the site and returns the new content of
// the files that the edits change, by path below the site. read gives the content of
// one file; it returns site.ErrLink for a symbolic link.
func ApplyAll(read func(path string) ([]byte, error), edits []Edit) (map[string][]byte, error) {
	if err := Validate(edits); err != nil {
		return nil, err
	}
	vals, err := parseEdits(edits)
	if err != nil {
		return nil, err
	}
	files := group(edits)
	out := map[string][]byte{}

	// The defaults of the site: site.yaml is written first, and every server is
	// checked against what it holds after this save.
	def := map[string]Value{}
	readDefault := false
	for _, g := range files {
		if g.path == sitePath || slices.ContainsFunc(g.idx, func(i int) bool { return edits[i].isSetting() }) {
			readDefault = true
		}
	}
	if readDefault {
		siteOld, err := readSite(read)
		if err != nil {
			return nil, err
		}
		siteNext := siteOld
		for _, g := range files {
			if g.path != sitePath {
				continue
			}
			if siteNext, err = editFile(siteOld, false, g.idx, edits, vals, nil); err != nil {
				return nil, withPath(err, sitePath)
			}
		}
		if def, err = Values(siteNext, false); err != nil {
			return nil, withPath(err, sitePath)
		}
		if !bytes.Equal(siteOld, siteNext) {
			out[sitePath] = siteNext
		}
	}

	for _, g := range files {
		if g.path == sitePath {
			continue
		}
		old, err := readFile(read, g.path)
		if err != nil {
			return nil, err
		}
		next, err := editFile(old, true, g.idx, edits, vals, def)
		if err != nil {
			return nil, withPath(err, g.path)
		}
		if !bytes.Equal(old, next) {
			out[g.path] = next
		}
	}
	return out, nil
}

// editFile applies the edits of one file one after the other, each of them behind
// the net of its own kind of change.
func editFile(old []byte, instance bool, idx []int, edits []Edit, vals []*setting, def map[string]Value) ([]byte, error) {
	cur := old
	for _, i := range idx {
		var err error
		if edits[i].isSetting() {
			// One setting edit at a time, each checked against the file as the edit
			// before it leaves it.
			cur, err = editSetting(cur, instance, i, edits[i], vals[i], def)
		} else {
			cur, err = editModLine(cur, edits[i])
		}
		if err != nil {
			return nil, err
		}
	}
	if err := checkCountdowns(edits, idx, cur, instance, def); err != nil {
		return nil, err
	}
	return cur, nil
}

// countdowns are the two countdowns, each with the settings that have to hold
// minutes >= lock >= kick >= 0.
var countdowns = [][]string{
	{"restarts.announce.minutes", "restarts.announce.lock", "restarts.announce.kick"},
	{"updates.restart_announce.minutes", "updates.restart_announce.lock", "updates.restart_announce.kick"},
}

// checkCountdowns refuses a countdown that an edit of this file changed and that
// does not hold with the values that the file and the defaults give.
func checkCountdowns(edits []Edit, idx []int, file []byte, instance bool, def map[string]Value) error {
	own, err := Values(file, instance)
	if err != nil {
		return err
	}
	for _, chain := range countdowns {
		changed := -1
		for _, i := range idx {
			if slices.Contains(chain, edits[i].Setting) {
				changed = i
			}
		}
		if changed < 0 {
			continue
		}
		var got [3]int
		for k, path := range chain {
			got[k] = effectiveMinutes(path, own, def)
		}
		if got[0] >= got[1] && got[1] >= got[2] && got[2] >= 0 {
			continue
		}
		return &FieldError{Index: changed, Field: edits[changed].Setting, Text: fmt.Sprintf(
			"want minutes >= lock >= kick >= 0, got %d, %d, %d", got[0], got[1], got[2])}
	}
	return nil
}

// effectiveMinutes is the value of a countdown setting that counts: its own value,
// else the one of the site defaults, else 0. An own 0 counts as "not set", as it does
// for site, so the default wins.
func effectiveMinutes(path string, own, def map[string]Value) int {
	if n := minutesOf(own[path].Own); n != 0 {
		return n
	}
	return minutesOf(def[path].Own)
}

// minutesOf is the value of a countdown setting in a file, 0 for a setting that the
// file does not hold.
func minutesOf(raw json.RawMessage) int {
	var n int
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &n)
	}
	return n
}

// Conflicts returns the edits whose mod list or setting is not the same in base and
// now: those the person has to make again on top of the newer commit.
func Conflicts(base, now func(path string) ([]byte, error), edits []Edit) ([]Edit, error) {
	if err := Validate(edits); err != nil {
		return nil, err
	}
	var same = map[int]bool{}
	for _, g := range group(edits) {
		read := readOf(g.path)
		before, err := read(base, g.path)
		if err != nil {
			return nil, err
		}
		after, err := read(now, g.path)
		if err != nil {
			var missing *MissingError
			if !errors.As(err, &missing) {
				return nil, err
			}
			continue // the server is gone: every edit of it is a conflict
		}
		for _, i := range g.idx {
			ok, err := sameContent(before, after, g.instance, edits[i])
			if err != nil {
				return nil, withPath(err, g.path)
			}
			same[i] = ok
		}
	}
	var out []Edit
	for i, e := range edits {
		if !same[i] {
			out = append(out, e)
		}
	}
	return out, nil
}

// sameContent says whether the part of the file that an edit changes is the same in
// both files: the mods list, or the setting with its switched-off line.
func sameContent(before, after []byte, instance bool, e Edit) (bool, error) {
	if e.isSetting() {
		bv, err := Values(before, instance)
		if err != nil {
			return false, err
		}
		av, err := Values(after, instance)
		if err != nil {
			return false, err
		}
		path := e.Setting
		if path == "" {
			path = quietHours
		}
		return bytes.Equal(bv[path].Own, av[path].Own) && bytes.Equal(bv[path].Off, av[path].Off), nil
	}
	be, err := Entries(before)
	if err != nil {
		return false, err
	}
	ae, err := Entries(after)
	if err != nil {
		return false, err
	}
	return slices.EqualFunc(be, ae, func(a, b Entry) bool {
		return a.Ref == b.Ref && a.On == b.On && a.N == b.N && a.Note == b.Note
	}), nil
}
