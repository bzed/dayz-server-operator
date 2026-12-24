// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package jobs runs the restart, stop and start jobs of the servers (Runner) and holds their state:
// the record of a job, the requests and controls sent to it, the maintenance marks and the restart
// history. It is all kept in files below paths.db (Store).
//
// Several processes use these files at once (the job, the watchdog, dzo serve and the command line),
// so every file is replaced atomically, and a read-change-write is done under a file lock. A server
// name must be one path element that does not start with a dot.
//
// jobs imports neither units, serve nor api.
package jobs
