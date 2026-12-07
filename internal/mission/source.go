// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package mission

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// maxIdentityFile caps the size of a source identity file.
const maxIdentityFile = 64 << 10

// binarySniff is the number of leading bytes searched for a NUL byte.
const binarySniff = 8 << 10

// Identity records where a pristine mission came from.
type Identity struct {
	Git     string    `json:"git,omitempty"`
	Ref     string    `json:"ref,omitempty"`
	Commit  string    `json:"commit,omitempty"`
	Install bool      `json:"install,omitempty"`
	Build   string    `json:"build,omitempty"`
	Path    string    `json:"path"`
	Fetched time.Time `json:"fetched"`
}

// String describes the source in one line.
func (i Identity) String() string {
	if i.Install {
		return fmt.Sprintf("install %s %s", i.Build, i.Path)
	}
	commit := i.Commit
	if len(commit) > 8 {
		commit = commit[:8]
	}
	return fmt.Sprintf("%s %s %s", i.Git, i.Ref, commit)
}

// IdentityPath returns the path of the identity file of a pristine mission.
func IdentityPath(pristine string) string { return pristine + ".source.json" }

// ReadIdentity reads the identity of a pristine mission. It returns nil, nil
// when there is none.
func ReadIdentity(pristine string) (*Identity, error) {
	data, err := readFileSafe(IdentityPath(pristine), maxIdentityFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("mission: read source identity: %w", err)
	}
	var id Identity
	if err := json.Unmarshal(data, &id); err != nil {
		return nil, fmt.Errorf("mission: parse source identity: %w", err)
	}
	return &id, nil
}

func writeIdentity(pristine string, id Identity) error {
	data, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return fmt.Errorf("mission: encode source identity: %w", err)
	}
	if err := writeFileAtomic(IdentityPath(pristine), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("mission: write source identity: %w", err)
	}
	return nil
}

// FileChange is one difference between two mission trees.
type FileChange struct {
	Path             string // slash-separated, relative
	Kind             string // "added", "removed", "changed"
	Binary           bool
	Added, Removed   int   // lines, text files only
	OldSize, NewSize int64 // binary files only
}

// DiffTrees compares two trees. A missing oldDir counts as empty. It returns
// the changes sorted by path and the number of identical files.
func DiffTrees(oldDir, newDir string) (changes []FileChange, unchanged int, err error) {
	oldFiles, err := listFiles(oldDir)
	if err != nil {
		return nil, 0, err
	}
	newFiles, err := listFiles(newDir)
	if err != nil {
		return nil, 0, err
	}
	seen := map[string]bool{}
	for rel := range oldFiles {
		seen[rel] = true
	}
	for rel := range newFiles {
		seen[rel] = true
	}
	for rel := range seen {
		var oldData, newData []byte
		_, inOld := oldFiles[rel]
		_, inNew := newFiles[rel]
		if inOld {
			if oldData, err = readFileSafe(oldFiles[rel], maxMissionFile); err != nil {
				return nil, 0, fmt.Errorf("mission: read %s: %w", oldFiles[rel], err)
			}
		}
		if inNew {
			if newData, err = readFileSafe(newFiles[rel], maxMissionFile); err != nil {
				return nil, 0, fmt.Errorf("mission: read %s: %w", newFiles[rel], err)
			}
		}
		if inOld && inNew && bytes.Equal(oldData, newData) {
			unchanged++
			continue
		}
		c := FileChange{Path: rel, Binary: isBinary(oldData) || isBinary(newData)}
		switch {
		case !inOld:
			c.Kind = "added"
		case !inNew:
			c.Kind = "removed"
		default:
			c.Kind = "changed"
		}
		if c.Binary {
			c.OldSize, c.NewSize = int64(len(oldData)), int64(len(newData))
		} else {
			c.Added, c.Removed = lineDiff(string(oldData), string(newData))
		}
		changes = append(changes, c)
	}
	sort.Slice(changes, func(a, b int) bool { return changes[a].Path < changes[b].Path })
	return changes, unchanged, nil
}

// listFiles maps the slash-separated relative path of every regular file below
// dir to its full path. A missing root dir yields an empty map.
func listFiles(dir string) (map[string]string, error) {
	files := map[string]string{}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return files, nil
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = p
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("mission: walk %s: %w", dir, err)
	}
	return files, nil
}

func isBinary(data []byte) bool {
	if len(data) > binarySniff {
		data = data[:binarySniff]
	}
	return bytes.IndexByte(data, 0) >= 0
}

// lineDiff counts the lines added and removed, as a multiset difference.
func lineDiff(oldText, newText string) (added, removed int) {
	count := map[string]int{}
	for _, l := range strings.SplitAfter(oldText, "\n") {
		if l != "" {
			count[l]++
		}
	}
	for _, l := range strings.SplitAfter(newText, "\n") {
		switch {
		case l == "":
		case count[l] > 0:
			count[l]--
		default:
			added++
		}
	}
	for _, n := range count {
		removed += n
	}
	return added, removed
}
