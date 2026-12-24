// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/resolve"
)

// unreadFile is there while systemd may not have read the unit of an instance. It holds the generations
// of every earlier unit that systemd may still have loaded instead.
func unreadFile(runtimeDir string) string { return filepath.Join(runtimeDir, "unread.json") }

func (o Options) runtime(name string) string {
	return filepath.Join(o.Cfg.Paths.Instances, name, "runtime")
}

// readUnread returns the content of the mark. there is true for one that cannot be read, too.
func readUnread(file string) (old []Gens, there bool, err error) {
	b, err := os.ReadFile(file) //nolint:gosec // dzo's own runtime dir
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &old)
	}
	if err != nil {
		return nil, true, fmt.Errorf("units: %s: %w", file, err)
	}
	return old, true, nil
}

// mayHold returns the generations of every unit of an instance that systemd may have loaded: those of the
// mark, and those on disk, of either mode. The error says that there may be others.
func mayHold(o Options, name string) ([]Gens, error) {
	out, _, err := readUnread(unreadFile(o.runtime(name)))
	if err != nil {
		return nil, err
	}
	for _, path := range []string{o.quadletFile(name), o.serviceFile(name)} {
		b, err := os.ReadFile(path) //nolint:gosec // dzo's own unit dir
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("units: %w", err)
		}
		g, ok := resolve.UnitGens(string(b))
		if !ok { // written by an older dzo, which only recorded them
			if g, ok, err = readGens(gensFile(o.runtime(name))); err != nil {
				return nil, err
			}
		}
		if ok {
			out = addGens(out, g)
		}
	}
	return out, nil
}

// addGens appends g, unless it is there already.
func addGens(list []Gens, g Gens) []Gens {
	if slices.ContainsFunc(list, func(h Gens) bool { return h.Build == g.Build && maps.Equal(h.Mods, g.Mods) }) {
		return list
	}
	return append(list, g)
}

// markUnread notes that systemd has to read the unit of an instance. It comes before the change of the
// unit, and goes with clearUnread. also are generations that systemd may have too, although no unit on disk
// names them.
func markUnread(o Options, name string, also ...Gens) error {
	runtime := o.runtime(name)
	if err := ensureRuntime(filepath.Dir(runtime), runtime); err != nil {
		return err
	}
	old, err := mayHold(o, name)
	if err != nil {
		// Not known what systemd has: a mark that says so, which no reader can take for "nothing".
		return writeAtomic(unreadFile(runtime), []byte("unknown\n"), 0o640)
	}
	for _, g := range also {
		old = addGens(old, g)
	}
	b, err := json.Marshal(old)
	if err != nil {
		return err
	}
	return writeAtomic(unreadFile(runtime), append(b, '\n'), 0o640)
}

// unread lists the marks of all instances.
func unread(o Options) (files []string) {
	dirs, _ := os.ReadDir(o.Cfg.Paths.Instances) // no directory, no instance
	for _, d := range dirs {
		file := unreadFile(o.runtime(d.Name()))
		if _, err := os.Lstat(file); err == nil {
			files = append(files, file)
		}
	}
	return files
}

// clearUnread removes the marks after a daemon-reload, which reads the units of all instances. The caller
// holds the lock since before that reload. A mark that stays only costs another reload.
func clearUnread(o Options) (warnings []string) {
	for _, file := range unread(o) {
		if err := os.Remove(file); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	return warnings
}

// ensureRuntime makes the runtime directory of an instance. The instance directory may not exist yet
// (units are written before the first render): create it as the subvolume a backup needs, not as the plain
// directory MkdirAll would leave.
func ensureRuntime(root, runtime string) error {
	if _, err := backup.EnsureInstanceDir(root); err != nil {
		return err
	}
	return os.MkdirAll(runtime, 0o750)
}
