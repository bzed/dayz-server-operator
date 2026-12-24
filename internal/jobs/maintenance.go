// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const bootIDFile = "/proc/sys/kernel/random/boot_id"

// Mark says that a server was stopped on purpose and is in maintenance. While its file exists
// (MarkPath), systemd does not start the server.
type Mark struct {
	Since   time.Time `json:"since,omitzero"`
	By      string    `json:"by,omitempty"`
	Message string    `json:"message,omitempty"`
	// BootID is the boot of the host when the server was stopped.
	BootID           string `json:"boot_id,omitempty"`
	StartAfterReboot bool   `json:"start_after_reboot"`
}

// MarkPath is the file of the maintenance mark of a server, "" for an invalid name.
func (s Store) MarkPath(name string) string {
	rel, err := serverFile(maintenanceDir, name, recordSuffix)
	if err != nil {
		return ""
	}
	return s.path(rel)
}

// Mark returns the maintenance mark of a server; found is false if it has none.
func (s Store) Mark(name string) (m Mark, found bool, err error) {
	rel, err := serverFile(maintenanceDir, name, recordSuffix)
	if err != nil {
		return Mark{}, false, err
	}
	found, err = s.readJSON(rel, &m)
	if !found {
		return Mark{}, false, err
	}
	return m, true, nil
}

// SetMark puts a server into maintenance.
func (s Store) SetMark(name string, m Mark) error {
	rel, err := serverFile(maintenanceDir, name, recordSuffix)
	if err != nil {
		return err
	}
	return s.writeJSON(rel, m)
}

// ClearMark ends the maintenance of a server; a server without a mark is not an error.
func (s Store) ClearMark(name string) error {
	rel, err := serverFile(maintenanceDir, name, recordSuffix)
	if err != nil {
		return err
	}
	return s.remove(rel)
}

// BootID identifies the running boot of the host.
func BootID() (string, error) {
	b, err := os.ReadFile(bootIDFile)
	if err != nil {
		return "", fmt.Errorf("jobs: boot id: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
