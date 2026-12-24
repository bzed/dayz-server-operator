// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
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
	runtime := filepath.Join(o.Cfg.Paths.Instances, name, "runtime")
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
	// The record too: it follows the unit only after a reload, so it shows one that failed.
	write := brings(inUnit, ran, build) || brings(applied, ran, build)
	if write {
		path, err := writeUnitAt(o, name, &want)
		if err != nil {
			return res, err
		}
		res.Written = append(res.Written, path)
	}
	if err := reloadTwice(ctx, lc); err != nil {
		if write {
			return res, err
		}
		res.Warnings = append(res.Warnings, err.Error()) // systemd has nothing new to read
		return res, nil
	}
	if write {
		return res, writeGens(gensFile(runtime), want)
	}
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
	path := filepath.Join(o.dir(Quadlet), "dzo-"+name+".container")
	if o.Cfg.Remote() {
		path = filepath.Join(o.dir(Systemd), "dzo-"+name+".service")
	}
	b, err := os.ReadFile(path) //nolint:gosec // dzo's own unit dir
	if err != nil {
		return Gens{}, false
	}
	return resolve.UnitGens(string(b))
}

// writeUnitAt writes the unit of an instance with the generations of g, and returns its path. Mods that
// are not in the list of the site any more are left out, also of g.
func writeUnitAt(o Options, name string, g *Gens) (string, error) {
	tree, err := site.LoadTree(o.Cfg.Paths.Site)
	if err != nil {
		return "", err
	}
	inst, err := resolve.Resolve(o.Cfg, tree, name)
	if err != nil {
		return "", err
	}
	if inst, err = inst.At(o.Cfg, *g); err != nil {
		return "", err
	}
	*g = inst.Gens()
	f, err := instanceFile(o, inst)
	if err != nil {
		return "", err
	}
	path := filepath.Join(o.dir(f.Dir), f.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	if err := writeAtomic(path, []byte(f.Content), 0o644); err != nil { //nolint:gosec // unit files are read by systemd
		return "", fmt.Errorf("units: %w", err)
	}
	return path, nil
}
