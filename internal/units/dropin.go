// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const dropInName = "10-dzo-maintenance.conf"

// MaintenanceDropIn is the drop-in of the unit of a server that keeps systemd from starting it while it is
// in maintenance (jobs.Store.Mark). It is in the unit directory of systemd also for a quadlet.
func MaintenanceDropIn(unitDir, name string) string {
	return filepath.Join(unitDir, "dzo-"+name+".service.d", dropInName)
}

// maintenanceDropIn is the content of that drop-in. ok is false for a name that can have no mark.
func maintenanceDropIn(o Options, name string) (f File, ok bool) {
	mark := jobs.Store{Dir: o.Cfg.Paths.DB}.MarkPath(name)
	if mark == "" {
		return File{}, false
	}
	return File{Dir: Systemd, Name: MaintenanceDropIn("", name), Content: generated(
		"[Unit]\nConditionPathExists=!" + strings.ReplaceAll(mark, "%", "%%") + "\n")}, true // "%" starts a specifier
}

// removeDropIns removes the generated files of the drop-in directories that are not wanted, and the
// directories that are empty after that. It returns the files, also those of a dry run. With Options.Only there are
// none: the one of a server of the site is always wanted.
func removeDropIns(o Options, want map[string]bool, dryRun bool) (removed []string, err error) {
	if o.Only != "" {
		return nil, nil
	}
	dirs, _ := filepath.Glob(filepath.Join(o.UnitDir, "dzo-*.service.d")) // the pattern is fine
	for _, dir := range dirs {
		es, _ := os.ReadDir(dir) // not a directory: nothing in it
		n := len(removed)
		for _, e := range es {
			p := filepath.Join(dir, e.Name())
			if want[p] || e.IsDir() {
				continue
			}
			if b, err := os.ReadFile(p); err != nil || !strings.HasPrefix(string(b), Header) { //nolint:gosec // dzo's own unit dir
				continue // not ours
			}
			removed = append(removed, p)
			if !dryRun {
				if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return removed, err
				}
			}
		}
		if len(removed) > n && !dryRun {
			_ = os.Remove(dir) // fails, and stays, with a file of the admin
		}
	}
	return removed, nil
}
