// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// reloadTry bounds the first of the two reloads of PutBack.
const reloadTry = 20 * time.Second

// PutBack makes sure that the next start of a server brings no mod in another generation than the server
// ran last. A unit that names one already, because of `dzo instance apply`, is written again. The mod list
// of the unit stays as it was applied: a mod that was added or removed is no update. build is the build for
// the unit, "" the one that it names.
//
// It needs the site only if there is something to write, and writes nothing but this unit. After an error,
// the unit that systemd starts may bring the update.
func PutBack(ctx context.Context, o Options, lc instance.Lifecycle, name, build string) (Result, error) {
	var res Result
	unlock, lockErr := lock(ctx, o.Cfg)
	if lockErr == nil {
		defer unlock()
	}
	runtime := o.runtime(name)
	applied, ok, err := readGens(gensFile(runtime))
	if err != nil {
		return res, err
	}
	ran, started, err := readGens(runningFile(runtime))
	if err != nil {
		return res, err
	}
	if !started {
		ran = applied
	}
	if !ok && !started {
		return res, nil // never deployed, there is nothing to go back to
	}
	inUnit := applied
	if g, ok := unitGens(o, name); ok { // a sync that died has written the unit and not the record
		inUnit = g
	}
	want := Gens{Build: build, Mods: maps.Clone(inUnit.Mods)}
	if build == "" {
		want.Build = inUnit.Build
	}
	for mod := range want.Mods {
		if gen, had := ran.Mods[mod]; had {
			want.Mods[mod] = gen
		}
	}
	// What a start brings if systemd does not read the unit.
	loaded, err := mayHold(o, name)
	// A record that names the update says that a sync may have given it to systemd.
	harmless := err == nil && !brings(applied, ran, build) && !slices.ContainsFunc(loaded, func(g Gens) bool {
		// Without a build to go back to, both the one of the unit and the one that ran are no update.
		return brings(g, ran, build) || build == "" && g.Build != want.Build && g.Build != ran.Build
	})
	write := brings(inUnit, ran, build) || brings(applied, ran, build)
	if lockErr != nil {
		if write || !harmless {
			return res, lockErr
		}
		res.Warnings = append(res.Warnings, lockErr.Error())
		return res, nil
	}
	if write {
		// The record comes before the reload: as long as it names the update, nothing is pending, and the
		// next sync writes the update again. A failed write of the mark or of the record keeps no server
		// down whose unit is right and read.
		var before []Gens
		if ok { // the next call cannot read them in the record any more
			before = append(before, applied)
		}
		path, notes, err := writeUnitAt(o, name, &want, before...)
		if err != nil {
			return res, err
		}
		res.Written = append(res.Written, path)
		res.Warnings = append(res.Warnings, notes...)
		if err := writeGens(gensFile(runtime), want); err != nil {
			res.Warnings = append(res.Warnings, "the record of the generations: "+err.Error())
		}
	}
	if err := reloadTwice(ctx, lc); err != nil {
		if !harmless {
			return res, err
		}
		res.Warnings = append(res.Warnings, err.Error())
		return res, nil
	}
	res.Warnings = append(res.Warnings, clearUnread(o)...)
	return res, nil
}

// brings reports whether a unit with the generations g brings a mod in another generation than ran, or
// another build than build, if that is given.
func brings(g, ran Gens, build string) bool {
	if build != "" && g.Build != build {
		return true
	}
	for mod, gen := range g.Mods {
		if old, had := ran.Mods[mod]; had && old != gen {
			return true
		}
	}
	return false
}

func reloadTwice(ctx context.Context, lc instance.Lifecycle) error {
	first, cancel := context.WithTimeout(ctx, reloadTry)
	defer cancel()
	if lc.DaemonReload(first) == nil {
		return nil
	}
	return lc.DaemonReload(ctx)
}

// unitGens returns the generations that the unit of an instance on disk names.
func unitGens(o Options, name string) (Gens, bool) {
	path := o.quadletFile(name)
	if o.Cfg.Remote() {
		path = o.serviceFile(name)
	}
	b, err := os.ReadFile(path) //nolint:gosec // dzo's own unit dir
	if err != nil {
		return Gens{}, false
	}
	return resolve.UnitGens(string(b))
}

// writeUnitAt writes the unit of an instance with the generations of g, and returns its path. Mods that
// are not in the list of the site any more are left out, also of g. A mark that cannot be written is a warning;
// also is for it, see markUnread.
func writeUnitAt(o Options, name string, g *Gens, also ...Gens) (path string, warnings []string, err error) {
	tree, err := site.LoadTree(o.Cfg.Paths.Site)
	if err != nil {
		return "", nil, err
	}
	inst, err := resolve.Resolve(o.Cfg, tree, name)
	if err != nil {
		return "", nil, err
	}
	if inst, err = inst.At(o.Cfg, *g); err != nil {
		return "", nil, err
	}
	*g = inst.Gens()
	f, err := instanceFile(o, inst)
	if err != nil {
		return "", nil, err
	}
	path = filepath.Join(o.dir(f.Dir), f.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", nil, err
	}
	if err := markUnread(o, name, also...); err != nil {
		warnings = append(warnings, "the mark for daemon-reload: "+err.Error())
	}
	if err := writeAtomic(path, []byte(f.Content), 0o644); err != nil { //nolint:gosec // unit files are read by systemd
		return "", nil, fmt.Errorf("units: %w", err)
	}
	return path, warnings, nil
}
