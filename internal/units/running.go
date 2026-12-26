// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
)

func runningFile(runtimeDir string) string { return filepath.Join(runtimeDir, "running.json") }

// RecordRunning notes what the server that starts now runs. Only the render of a starting unit calls it,
// with the generations that the unit gives it. Neither the unit on disk nor its record say that: they may
// be newer than what systemd has loaded, and are rewritten while the server runs.
func RecordRunning(inst *resolve.Instance, g Gens) error {
	return writeGens(runningFile(inst.Paths.Runtime), g)
}

// Running returns the generations that the server runs, or ran last if it is down. For a server that has
// not started with a unit that names them it is what Applied says.
func Running(inst *resolve.Instance) (Gens, bool) {
	if g, ok, _ := readGens(runningFile(inst.Paths.Runtime)); ok {
		return g, true
	}
	return Applied(inst)
}

// ListChanged compares the mods of the instance with the ones that the server ran, by name: it says which
// the server has not run and which it ran but is not to run any more. Another order and another generation
// are no change. A server that never ran has no list to compare with, and nothing changed.
func ListChanged(inst *resolve.Instance) (added, removed []string) {
	ran, ok := Running(inst)
	if !ok {
		return nil, nil
	}
	now := GensOf(inst)
	for name := range now.Mods {
		if _, had := ran.Mods[name]; !had {
			added = append(added, name)
		}
	}
	for name := range ran.Mods {
		if _, have := now.Mods[name]; !have {
			removed = append(removed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

// InUse returns every set of generations that must stay installed for an instance: what its server runs,
// what its unit names, and what a sync would write now, which has the pinned build. A record that is there
// and cannot be read is an error.
func InUse(inst *resolve.Instance) ([]Gens, error) {
	out := []Gens{GensOf(inst)}
	for _, file := range []string{runningFile(inst.Paths.Runtime), gensFile(inst.Paths.Runtime)} {
		g, ok, err := readGens(file)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, g)
		}
	}
	pin := resolve.BuildPinFile(inst.Paths.Runtime)
	b, err := os.ReadFile(pin) //nolint:gosec // dzo's own runtime dir
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("units: %w", err)
	case strings.TrimSpace(string(b)) == "":
		return nil, fmt.Errorf("units: %s is empty, the build of %s is not known", pin, inst.Name)
	}
	return out, nil
}

// Waiting lists the mods (by name, sorted) with another generation installed than the server runs: what
// its next start brings. In contrast to Pending it does not depend on whether the unit has been
// rewritten already. A newer server build is not in it, that waits for `dzo instance upgrade`.
func Waiting(inst *resolve.Instance) []string {
	running, ok := Running(inst)
	if !ok {
		return nil // never deployed
	}
	var out []string
	for name, gen := range GensOf(inst).Mods {
		if old, had := running.Mods[name]; had && gen != "" && old != gen {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// WaitingFiles are the files that Waiting comes from, beside the site: the records of the server, and the
// link to the installed generation of each mod. Without a change of one of them its answer stays the same.
func WaitingFiles(cfg *config.Config, inst *resolve.Instance) []string {
	out := []string{runningFile(inst.Paths.Runtime), gensFile(inst.Paths.Runtime)}
	for _, m := range inst.Mods {
		s := product.ModStore(cfg.Paths.Cache, inst.Product.WorkshopAppID, m.ID)
		if m.Local != "" {
			s = product.LocalModStore(cfg.Paths.Cache, m.Local)
		}
		out = append(out, s.CurrentLink())
	}
	return out
}

// Started is when the server started last, zero if that is not known.
func Started(inst *resolve.Instance) time.Time {
	fi, err := os.Stat(runningFile(inst.Paths.Runtime))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}
