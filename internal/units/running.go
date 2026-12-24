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

	"github.com/bzed/dayz-server-operator/internal/resolve"
)

func runningFile(runtimeDir string) string { return filepath.Join(runtimeDir, "running.json") }

// RecordRunning notes what the server that starts now runs: the generations its unit was last written
// with. Only the render of a starting unit calls it. The unit may be rewritten later while the server
// runs, that changes Applied and not Running.
func RecordRunning(inst *resolve.Instance) error {
	file := runningFile(inst.Paths.Runtime)
	g, ok := Applied(inst)
	if !ok { // an older record would be wrong now
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("units: %w", err)
		}
		return nil
	}
	return writeGens(file, g)
}

// Running returns the generations that the server runs, or ran last if it is down. A server that has
// not started since dzo records this has none, then it is what Applied says.
func Running(inst *resolve.Instance) (Gens, bool) {
	if g, ok := readGens(runningFile(inst.Paths.Runtime)); ok {
		return g, true
	}
	return Applied(inst)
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
