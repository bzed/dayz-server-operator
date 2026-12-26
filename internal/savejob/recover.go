// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob

import (
	"context"
	"errors"
)

// errNoClone is the error of a Recover without a clone to ask the branch with.
var errNoClone = errors.New("savejob: Recover needs the clone of the save")

// Recover closes the record of a save whose service is gone. It asks the branch about the
// commit that the record notes, so that a save that was killed during its push is not lost.
func (r Runner) Recover(ctx context.Context) (Record, error) {
	rec, found, err := r.Store.Load()
	if err != nil || !found {
		return Record{}, err
	}
	if rec.Final() {
		return rec, nil // the caller knows that the service is gone
	}
	if rec.Commit == "" {
		rec.Phase, rec.Error = PhaseFailed, "the job ended before the change was in git"
		if r.Store.Cancelled(rec.ID) {
			rec.Phase, rec.Error = PhaseCancelled, ""
		}
		return rec, r.close(rec)
	}
	if !rec.Pushed {
		in, err := r.arrived(ctx, rec.Commit)
		if err != nil {
			return rec, err // the record stays as it is, and the question is asked again later
		}
		if !in {
			rec.Phase, rec.Error = PhaseFailed, "the job ended before the change was in git"
			return rec, r.close(rec)
		}
		rec.Pushed = true
	}
	rec.Phase = PhaseFailed
	rec.Error = "the change is in git, but the job ended before the servers had it"
	return rec, r.close(rec)
}

// arrived reports whether the branch has the commit.
func (r Runner) arrived(ctx context.Context, commit string) (bool, error) {
	if r.Clone == nil {
		return false, errNoClone
	}
	if err := r.Clone.Ensure(ctx, false); err != nil {
		return false, err
	}
	tip, err := r.Clone.Fetch(ctx)
	if err != nil {
		return false, err
	}
	return r.Clone.Contains(ctx, commit, tip)
}

// close writes the record that Recover gives back.
func (r Runner) close(rec Record) error {
	rec.Ended = r.now()
	rec.Updated = rec.Ended
	return r.Store.Save(rec)
}
