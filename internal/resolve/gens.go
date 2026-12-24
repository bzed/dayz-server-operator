// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package resolve

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/cache"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/product"
)

// Gens are the generations of a server: its build, and its mods by name.
type Gens struct {
	Build string            `json:"build"`
	Mods  map[string]string `json:"mods"`
}

// Gens returns the generations that the unit of the instance names.
func (i *Instance) Gens() Gens {
	g := Gens{Build: i.Product.Build, Mods: map[string]string{}}
	for _, m := range i.Mods {
		g.Mods[m.Name] = m.Generation
	}
	return g
}

// gensFlag is the hidden flag of `dzo instance render` in the unit: what the server that starts runs.
// The render cannot see that otherwise, the unit on disk may be newer than the one that systemd loaded.
const gensFlag = "--generations="

// arg is the argument for ParseGens. It has only letters, digits, "-" and "_": nothing in it is special
// for systemd, neither a quote nor a specifier.
func (g Gens) arg() string {
	b, _ := json.Marshal(g) // strings only, it cannot fail
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseGens reads the value of the flag --generations.
func ParseGens(arg string) (Gens, error) {
	var g Gens
	b, err := base64.RawURLEncoding.DecodeString(arg)
	if err == nil {
		err = json.Unmarshal(b, &g)
	}
	if err != nil {
		return Gens{}, fmt.Errorf("--generations is not from a unit of dzo: %w", err)
	}
	return g, nil
}

// UnitGens returns the generations that the content of a unit names. ok is false for a unit of an older
// dzo, which names none.
func UnitGens(unit string) (g Gens, ok bool) {
	for line := range strings.Lines(unit) {
		if !strings.HasPrefix(line, "ExecStartPre=") {
			continue
		}
		if _, arg, found := strings.Cut(strings.TrimSpace(line), " "+gensFlag); found {
			g, err := ParseGens(arg)
			return g, err == nil
		}
	}
	return Gens{}, false
}

// At returns the instance with other generations, for a unit that runs what a server ran before. A mod that
// is not in g is left out: that server did not have it. A mod of g that is not in the list any more, or a
// generation that is not installed, is an error.
func (i *Instance) At(cfg *config.Config, g Gens) (*Instance, error) {
	dir := func(s *cache.Store, what, gen string) (string, error) {
		d := filepath.Join(s.Root, gen)
		if gen == "" || gen != filepath.Base(gen) || !isDir(d) {
			return "", fmt.Errorf("%s of %s is not installed any more: %q", what, i.Name, gen)
		}
		return d, nil
	}
	out := *i
	out.Mods, out.Missing = nil, nil
	var err error
	out.Product.Build = g.Build
	if out.Product.Dir, err = dir(product.ProductStore(cfg.Paths.Cache, i.Product.Name), "the build", g.Build); err != nil {
		return nil, err
	}
	left := maps.Clone(g.Mods)
	for _, m := range i.Mods {
		gen, ran := left[m.Name]
		if !ran {
			continue
		}
		delete(left, m.Name)
		m.Generation = gen
		if m.Dir, err = dir(modStore(cfg, i.Product.WorkshopAppID, m.ID, m.Local), "the mod "+m.Name, gen); err != nil {
			return nil, err
		}
		out.Mods = append(out.Mods, m)
	}
	if len(left) > 0 {
		return nil, fmt.Errorf("the mod list of %s has lost %s", i.Name, strings.Join(slices.Sorted(maps.Keys(left)), ", "))
	}
	out.Quadlet = buildQuadlet(&out)
	return &out, nil
}

// modStore is where the generations of a mod are: of a local one, or of the workshop.
func modStore(cfg *config.Config, workshopAppID uint32, id uint64, local string) *cache.Store {
	if local != "" {
		return product.LocalModStore(cfg.Paths.Cache, local)
	}
	return product.ModStore(cfg.Paths.Cache, workshopAppID, id)
}

// PinBuild pins an instance to a server build (`dzo instance upgrade` does this). A kill or a full disk
// leaves the old pin.
func PinBuild(runtimeDir, build string) error {
	if err := os.MkdirAll(runtimeDir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(runtimeDir, ".build-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	_, err = tmp.WriteString(build + "\n")
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), BuildPinFile(runtimeDir))
}
