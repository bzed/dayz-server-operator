// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// note is what a sync leaves in a file below paths.db, from before its first change until systemd has done
// everything that belongs to it. The unit files alone do not tell that: they are right after the write. A later
// sync takes the note over with its content, and then the older one does not touch it any more.
type note struct {
	ID string `json:"id"`
	// Files are the paths of the units that were written or removed, or that systemd did not enable.
	Files []string `json:"files,omitempty"`
	// Disable names the units to disable. Their files are gone, so nothing else knows them.
	Disable []string `json:"disable,omitempty"`
}

func notePath(o Options) string { return filepath.Join(o.Cfg.Paths.DB, "units.unapplied.json") }

// readNote returns the note. there is true for one that cannot be read, too.
func readNote(o Options) (n note, there bool, err error) {
	b, err := os.ReadFile(notePath(o))
	if errors.Is(err, fs.ErrNotExist) {
		return note{}, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &n)
	}
	if err != nil {
		return note{}, true, fmt.Errorf("units: %s: %w", notePath(o), err)
	}
	return n, true, nil
}

func (n note) write(o Options) error {
	slices.Sort(n.Files)
	n.Files = slices.Compact(n.Files)
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return writeAtomic(notePath(o), append(b, '\n'), 0o600)
}

// takeNote begins the note of a sync that changes files, and disables the units of gone. wanted are the paths of
// all units that stay, and instances the servers of the site by the paths of their units: a server that is back
// may run, whether or not its unit is written as it was. left says that an earlier sync did not finish. The
// caller holds the lock.
func takeNote(o Options, files, gone []string, wanted map[string]bool, instances map[string]string) (n note, left bool, err error) {
	old, left, _ := readNote(o) // one that cannot be read only says that something is left
	n = note{ID: jobs.NewID(), Files: slices.Concat(old.Files, files), Disable: slices.Clone(gone)}
	for _, unit := range old.Disable {
		path := filepath.Join(o.dir(Systemd), unit)
		if !wanted[path] && instances[path] == "" && !slices.Contains(gone, unit) {
			n.Disable = append(n.Disable, unit)
		}
	}
	return n, left, n.write(o)
}

// closeNote ends the note of a sync: it goes, or it stays with the files that systemd did not take either. The
// caller does not hold the lock.
func closeNote(ctx context.Context, o Options, n note, done bool, files []string) error {
	unlock, err := lock(context.WithoutCancel(ctx), o.Cfg) // a sync that was ended has to say so, too
	if err != nil {
		return err
	}
	defer unlock()
	switch now, there, err := readNote(o); {
	case err == nil && (!there || now.ID != n.ID): // a later sync decides
		return nil
	case done:
		return os.Remove(notePath(o))
	}
	n.Files = append(n.Files, files...)
	return n.write(o)
}

// Unapplied lists the paths of the unit files that systemd does not know as they are, or has not enabled or
// disabled: a sync that wrote them was cut off, is under way, or systemd refused a step. The next good sync ends
// that. It takes no lock.
func Unapplied(o Options) []string {
	files := map[string]bool{}
	n, _, err := readNote(o)
	if err != nil {
		files[notePath(o)] = true
	}
	for _, f := range n.Files {
		files[f] = true
	}
	for _, mark := range unread(o) {
		name := filepath.Base(filepath.Dir(filepath.Dir(mark))) // <instances>/<name>/runtime/unread.json
		if o.Cfg.Remote() {
			files[o.serviceFile(name)] = true
		} else {
			files[o.quadletFile(name)] = true
		}
	}
	return slices.Sorted(maps.Keys(files))
}
