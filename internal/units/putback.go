// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// PutBack makes sure that the next start of a server brings the mods that it ran last, and no others. A
// unit that names others already, because of `dzo instance apply`, is written again. build is the build
// for it, "" the one that the unit names. It reports whether it wrote the unit. After an error, the unit
// that systemd starts may be the wrong one.
//
// It needs the site only if there is something to write, and writes nothing but this unit.
func PutBack(ctx context.Context, o Options, lc instance.Lifecycle, name, build string) (wrote bool, err error) {
	runtime := filepath.Join(o.Cfg.Paths.Instances, name, "runtime")
	applied, ok, err := readGens(gensFile(runtime))
	if err != nil {
		return false, err
	}
	want, ran, err := readGens(runningFile(runtime))
	if err != nil {
		return false, err
	}
	if !ran {
		want = applied
	}
	if !ok && !ran {
		return false, nil // never deployed, there is nothing to go back to
	}
	inUnit := applied
	if g, ok := unitGens(o, name); ok { // a sync that died has written the unit and not the record
		inUnit = g
	}
	want.Build = build
	if build == "" {
		want.Build = inUnit.Build
	}
	if !sameGens(applied, want) || !sameGens(inUnit, want) {
		if err := writeUnitAt(o, name, want); err != nil {
			return false, err
		}
		wrote = true
	}
	// Always: an earlier reload may have failed, and then systemd still has another unit.
	return wrote, lc.DaemonReload(ctx)
}

func sameGens(a, b Gens) bool { return a.Build == b.Build && maps.Equal(a.Mods, b.Mods) }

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

// writeUnitAt writes the unit of an instance with the given generations, and the record of it.
func writeUnitAt(o Options, name string, g Gens) error {
	tree, err := site.LoadTree(o.Cfg.Paths.Site)
	if err != nil {
		return err
	}
	inst, err := resolve.Resolve(o.Cfg, tree, name)
	if err != nil {
		return err
	}
	if inst, err = inst.At(o.Cfg, g); err != nil {
		return err
	}
	f, err := instanceFile(o, inst)
	if err != nil {
		return err
	}
	dir := o.dir(f.Dir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, f.Name), []byte(f.Content), 0o644); err != nil { //nolint:gosec // unit files are read by systemd
		return fmt.Errorf("units: %w", err)
	}
	return writeGens(gensFile(inst.Paths.Runtime), g)
}
