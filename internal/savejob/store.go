// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/bzed/dayz-server-operator/internal/safefs"
)

// The files of a save below Store.Dir.
const (
	saveDir     = "save"
	requestName = "save/request.json"
	recordName  = "save/record.json"
	cancelName  = "save/cancel.json"
)

const (
	fileMode = 0o600
	dirMode  = 0o750
	// maxFile is the largest file that a Store reads. It is far above a full record.
	maxFile = 1 << 20
)

// ErrBroken marks a file that was read but holds no usable record: the file is there, and what it holds
// cannot be used.
var ErrBroken = errors.New("broken file")

// Store reads and writes the files of a save below Dir, which is paths.db. It writes
// nothing before the first write, and nothing outside Dir.
type Store struct{ Dir string }

// cancel is the file that asks a running save to end.
type cancel struct {
	ID string `json:"id"`
}

// checkID refuses an id that is not one visible word. The id comes from the web interface.
func checkID(id string) error {
	if id == "" || len(id) > 64 {
		return fmt.Errorf("savejob: invalid save id %q", id)
	}
	if strings.ContainsFunc(id, func(r rune) bool { return !unicode.IsPrint(r) || r == '/' || r == '\\' }) {
		return fmt.Errorf("savejob: invalid save id %q", id)
	}
	return nil
}

// read returns a file of the save; found is false, without an error, when it is not there.
func (s Store) read(rel string) (data []byte, found bool, err error) {
	root, err := os.OpenRoot(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("savejob: %w", err)
	}
	defer func() { _ = root.Close() }() // only read from
	data, err = safefs.ReadFile(root, rel, maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("savejob: %w", err)
	}
	return data, true, nil
}

// readJSON reads one file of the save into v. A file without a usable content is an error
// wrapping ErrBroken.
func (s Store) readJSON(rel string, v any) (found bool, err error) {
	data, found, err := s.read(rel)
	if err != nil || !found {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("savejob: %s: %w: %w", rel, ErrBroken, err)
	}
	return true, nil
}

// write replaces a file of the save atomically and durably, mode 0600.
func (s Store) writeJSON(rel string, v any) error {
	if s.Dir == "" {
		return errors.New("savejob: no directory")
	}
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("savejob: %s: %w", rel, err)
	}
	if err := os.MkdirAll(s.Dir, dirMode); err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	defer func() { _ = root.Close() }() // the write reports its own errors
	if err := root.MkdirAll(saveDir, dirMode); err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	if err := safefs.WriteFileSync(root, rel, append(data, '\n'), fileMode); err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	return nil
}

// remove deletes a file of the save durably; a file that is not there is an error wrapping
// fs.ErrNotExist.
func (s Store) remove(rel string) error {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	defer func() { _ = root.Close() }() // the removal reports its own errors
	if err := safefs.RemoveSync(root, rel); err != nil {
		return fmt.Errorf("savejob: %w", err)
	}
	return nil
}

// PutRequest writes the request of a save that is about to be launched.
func (s Store) PutRequest(r Request) error {
	if err := checkID(r.ID); err != nil {
		return err
	}
	return s.writeJSON(requestName, r)
}

// TakeRequest reads the request of a save and removes it. Of two callers only one gets it,
// and a request for another save stays where it is.
func (s Store) TakeRequest(id string) (Request, error) {
	if err := checkID(id); err != nil {
		return Request{}, err
	}
	var r Request
	found, err := s.readJSON(requestName, &r)
	if err != nil {
		return Request{}, err
	}
	if !found {
		return Request{}, fmt.Errorf("savejob: request %s: %w", id, fs.ErrNotExist)
	}
	if r.ID != id {
		return Request{}, fmt.Errorf("savejob: request %s: %w", id, fs.ErrNotExist)
	}
	if err := s.remove(requestName); err != nil {
		return Request{}, err
	}
	return r, nil
}

// RecordPath is the file of the record of the last save, which says whether a save runs.
func (s Store) RecordPath() string { return filepath.Join(s.Dir, filepath.FromSlash(recordName)) }

// Load returns the record of the last save; found is false when there is none.
func (s Store) Load() (r Record, found bool, err error) {
	found, err = s.readJSON(recordName, &r)
	if !found {
		return Record{}, false, err
	}
	return r, true, nil
}

// Save writes the record of a save.
func (s Store) Save(r Record) error {
	return s.writeJSON(recordName, r.written())
}

// PutCancel asks the save with this id to end. A save without edits needs no cancel, and a
// save whose push has begun counts none.
func (s Store) PutCancel(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	return s.writeJSON(cancelName, cancel{ID: id})
}

// Cancelled reports whether the save with this id is asked to end. The file stays: the
// question is asked again when a record of a save without a commit is read.
func (s Store) Cancelled(id string) bool {
	var c cancel
	found, err := s.readJSON(cancelName, &c)
	return err == nil && found && c.ID == id
}
