// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Defaults are the instance settings site.yaml can pre-fill (§C3): any
// field an instance leaves unset is taken from here.
type Defaults struct {
	// AdminMap.Watch rules are merged with the instance's by layer name, see MergeWatch.
	AdminMap     AdminMap        `yaml:"admin_map,omitempty"`
	RConBind     string          `yaml:"rcon_bind,omitempty"`
	Params       Params          `yaml:"params,omitempty"`
	Updates      UpdatesConfig   `yaml:"updates,omitempty"`
	Restarts     RestartsConfig  `yaml:"restarts,omitempty"`
	Health       HealthConfig    `yaml:"health,omitempty"`
	RestartLimit RestartLimit    `yaml:"restart_limit,omitempty"`
	Stop         StopConfig      `yaml:"stop,omitempty"`
	Notify       NotifyConfig    `yaml:"notify,omitempty"`
	Container    ContainerConfig `yaml:"container,omitempty"`
	Backup       BackupConfig    `yaml:"backup,omitempty"`
	Logs         LogsConfig      `yaml:"logs,omitempty"`
	// Welcome and Messages are the server messages of an instance that sets none.
	Welcome  *string   `yaml:"welcome,omitempty"`
	Messages []Message `yaml:"messages,omitempty"`
}

// LocalModSource is one site.yaml `local_mods` entry (§C7): a release
// archive pinned by sha256, or an absolute host directory. A local mod with
// no entry is read from the site repo's localmods/<name>/.
type LocalModSource struct {
	URL    string `yaml:"url,omitempty"`
	SHA256 string `yaml:"sha256,omitempty"`
	Path   string `yaml:"path,omitempty"`
}

// Validate checks that exactly one of url (with sha256) or an absolute path is set.
func (l LocalModSource) Validate(name string) error {
	switch {
	case (l.URL == "") == (l.Path == ""):
		return fmt.Errorf("local_mods.%s: exactly one of url or path must be set", name)
	case l.URL != "" && l.SHA256 == "":
		return fmt.Errorf("local_mods.%s: sha256 is required with url", name)
	case l.Path != "" && !filepath.IsAbs(l.Path):
		return fmt.Errorf("local_mods.%s: path must be absolute", name)
	}
	return nil
}

// Site is site.yaml: defaults shared by all instances.
type Site struct {
	// Image is the runtime container image, e.g. "localhost/dzo-runtime:latest".
	Image     string                    `yaml:"image,omitempty"`
	Defaults  Defaults                  `yaml:"defaults,omitempty"`
	LocalMods map[string]LocalModSource `yaml:"local_mods,omitempty"`
}

// LoadedIntegration is an integrations/mods/<id>/integration.yaml with the directory it was
// read from, which its local file sources and hooks are relative to.
type LoadedIntegration struct {
	Integration
	Dir string
}

// Tree is a loaded site checkout: site.yaml, every instance, every map preset and the mod
// integrations. Integrations holds the shared ones by mod id (aliases included),
// InstanceIntegrations the per-instance overrides (instances/<name>/integrations/<id>/), which
// replace the shared one of the same mod for that instance.
type Tree struct {
	Dir                  string
	Site                 Site
	Instances            map[string]Instance
	Maps                 map[string]MapPreset
	Integrations         map[uint64]LoadedIntegration
	InstanceIntegrations map[string]map[uint64]LoadedIntegration
}

// LoadTree reads and validates the site checkout at dir. site.yaml is
// optional; unknown YAML keys are errors, so a typo does not silently
// fall back to a default. Each error is a *ScopeError, joined with the others.
func LoadTree(dir string) (*Tree, error) {
	t := &Tree{
		Dir: dir, Instances: map[string]Instance{}, Maps: map[string]MapPreset{},
		Integrations: map[uint64]LoadedIntegration{}, InstanceIntegrations: map[string]map[uint64]LoadedIntegration{},
	}
	var errs []error
	// wrong notes an error of an instance, or with "" of what all of them share.
	wrong := func(instance string, err error) { errs = append(errs, &ScopeError{Instance: instance, Err: err}) }
	if _, err := readStrict(filepath.Join(dir, "site.yaml"), &t.Site, true); err != nil {
		wrong("", err)
	}
	for _, err := range checkSite(t.Site) {
		wrong("", err)
	}

	maps, _ := filepath.Glob(filepath.Join(dir, "integrations", "maps", "*.yaml"))
	for _, path := range maps {
		var m MapPreset
		if _, err := readStrict(path, &m, false); err != nil {
			wrong("", err)
			continue
		}
		if err := m.Validate(); err != nil {
			wrong("", fmt.Errorf("%s: %w", path, err))
			continue
		}
		t.Maps[strings.TrimSuffix(filepath.Base(path), ".yaml")] = m
	}

	loadIntegrations(filepath.Join(dir, "integrations", "mods"), t.Integrations, func(err error) { wrong("", err) })

	files, _ := filepath.Glob(filepath.Join(dir, "instances", "*", "instance.yaml"))
	for _, path := range files {
		dirName := filepath.Base(filepath.Dir(path))
		data, err := os.ReadFile(path) //nolint:gosec // path is inside the operator's site checkout
		if err != nil {
			wrong(dirName, fmt.Errorf("site: read %s: %w", path, err))
			continue
		}
		inst, err := oneInstance(dirName, path, data)
		if err != nil {
			wrong(dirName, err)
			continue
		}
		t.Instances[inst.Name] = inst
		mine := map[uint64]LoadedIntegration{}
		loadIntegrations(filepath.Join(filepath.Dir(path), "integrations"), mine, func(err error) { wrong(dirName, err) })
		if len(mine) > 0 {
			t.InstanceIntegrations[inst.Name] = mine
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return t, nil
}

// loadIntegrations reads <root>/<id>/integration.yaml for every directory below root into out,
// keyed by the mod id and by each alias. A directory without an integration.yaml is skipped. wrong gets the errors.
func loadIntegrations(root string, out map[uint64]LoadedIntegration, wrong func(error)) {
	files, _ := filepath.Glob(filepath.Join(root, "*", "integration.yaml"))
	sort.Strings(files)
	for _, path := range files {
		var in Integration
		if _, err := readStrict(path, &in, false); err != nil {
			wrong(err)
			continue
		}
		if err := in.Validate(); err != nil {
			wrong(fmt.Errorf("%s: %w", path, err))
			continue
		}
		li := LoadedIntegration{Integration: in, Dir: filepath.Dir(path)}
		for _, id := range append([]uint64{in.Mod}, in.Aliases...) {
			out[id] = li
		}
	}
}

// IntegrationFor returns the integration an instance uses for a workshop mod: its own override,
// else the shared one.
func (t *Tree) IntegrationFor(instance string, mod uint64) (LoadedIntegration, bool) {
	if li, ok := t.InstanceIntegrations[instance][mod]; ok {
		return li, true
	}
	li, ok := t.Integrations[mod]
	return li, ok
}

// OverlayDir finds an overlay folder for an instance: instances/<name>/overlays/<overlay>/, else
// overlays/<overlay>/.
func (t *Tree) OverlayDir(instance, overlay string) (string, bool) {
	for _, d := range []string{filepath.Join(t.Dir, "instances", instance, "overlays", overlay), filepath.Join(t.Dir, "overlays", overlay)} {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d, true
		}
	}
	return "", false
}

func readStrict(path string, v any, optional bool) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is inside the operator's site checkout
	if err != nil {
		if optional && os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("site: read %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) { // empty file = all defaults
		return false, fmt.Errorf("site: parse %s: %w", path, err)
	}
	return true, nil
}

// checkSite checks what the site defaults and the local mod sources of site.yaml say.
func checkSite(s Site) []error {
	var errs []error
	for _, w := range s.Defaults.AdminMap.Watch {
		if err := w.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("site.yaml defaults.admin_map: %w", err))
		}
	}
	if err := ValidateMessages(s.Defaults.Messages); err != nil {
		errs = append(errs, fmt.Errorf("site.yaml defaults.%w", err))
	}
	if err := ValidateWelcome(s.Defaults.Welcome); err != nil {
		errs = append(errs, fmt.Errorf("site.yaml defaults.%w", err))
	}
	for name, l := range s.LocalMods {
		if err := l.Validate(name); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// oneInstance reads the file of the server in dirName from data. path says where the content
// comes from, for the messages; the file does not have to be there.
func oneInstance(dirName, path string, data []byte) (Instance, error) {
	var inst Instance
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&inst); err != nil && !errors.Is(err, io.EOF) {
		return Instance{}, fmt.Errorf("site: parse %s: %w", path, err)
	}
	if inst.Name != dirName {
		return Instance{}, fmt.Errorf("%s: name %q does not match directory %q", path, inst.Name, dirName)
	}
	// The unit of the first would be dzo-job@<name>.service, the job of another server, and that of the
	// second dzo-apply@site.service, which applies the configuration. Commands read the third as a flag.
	if strings.HasPrefix(inst.Name, "job@") || strings.HasPrefix(inst.Name, "apply@") || strings.HasPrefix(inst.Name, "-") {
		return Instance{}, fmt.Errorf("%s: name %q must not start with \"job@\", \"apply@\" or \"-\"", path, inst.Name)
	}
	// Its unit would be dzo-watchdog.service, the watchdog of the restart jobs.
	if inst.Name == "watchdog" {
		return Instance{}, fmt.Errorf("%s: name %q must not be \"watchdog\"", path, inst.Name)
	}
	if err := inst.Validate(); err != nil {
		return Instance{}, err
	}
	return inst, nil
}

// With returns a copy of the tree in which these files have this content: paths below the
// site as the editor writes them, site.yaml and instances/<name>/instance.yaml. It parses and
// checks them as LoadTree does, with the same errors, and t itself is not changed.
func (t *Tree) With(files map[string][]byte) (*Tree, error) {
	out := &Tree{
		Dir:                  t.Dir,
		Site:                 t.Site,
		Instances:            maps.Clone(t.Instances),
		Maps:                 t.Maps,
		Integrations:         t.Integrations,
		InstanceIntegrations: maps.Clone(t.InstanceIntegrations),
	}
	if out.Instances == nil {
		out.Instances = map[string]Instance{}
	}
	var errs []error
	wrong := func(instance string, err error) { errs = append(errs, &ScopeError{Instance: instance, Err: err}) }
	rest := make([]string, 0, len(files))
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if path == "site.yaml" {
			var s Site
			dec := yaml.NewDecoder(bytes.NewReader(files[path]))
			dec.KnownFields(true)
			if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) {
				wrong("", fmt.Errorf("site: parse %s: %w", filepath.Join(t.Dir, path), err))
				continue
			}
			for _, err := range checkSite(s) {
				wrong("", err)
			}
			out.Site = s
			continue
		}
		rest = append(rest, path)
	}
	slices.Sort(rest) // the servers in the order of their names
	for _, path := range rest {
		name, ok := instanceFile(path)
		if !ok {
			wrong("", fmt.Errorf("site: %s is not a file of the site that an edit changes", path))
			continue
		}
		inst, err := oneInstance(name, filepath.Join(t.Dir, filepath.FromSlash(path)), files[path])
		if err != nil {
			wrong(name, err)
			continue
		}
		out.Instances[inst.Name] = inst
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// instanceFile is the name of the server whose file path is, false for any other path.
func instanceFile(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "instances/")
	if !ok {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, "/instance.yaml")
	if !ok || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return name, true
}

// Instance returns the named instance or an error listing what exists.
func (t *Tree) Instance(name string) (Instance, error) {
	inst, ok := t.Instances[name]
	if !ok {
		return Instance{}, fmt.Errorf("site: no instance %q in %s", name, t.Dir)
	}
	return inst, nil
}

// InstanceNames returns the instance names, sorted.
func (t *Tree) InstanceNames() []string {
	names := make([]string, 0, len(t.Instances))
	for n := range t.Instances {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// AddMod appends ref to the mods list of the instance file at path, keeping
// the rest of the file (comments included) as it is. It is an error if the
// mod is listed already.
func AddMod(path string, ref ModRef) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	data, err := os.ReadFile(path) //nolint:gosec // path is inside the operator's site checkout
	if err != nil {
		return fmt.Errorf("site: read %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("site: parse %s: %w", path, err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("site: %s: not a YAML mapping", path)
	}
	var entry yaml.Node
	if err := entry.Encode(ref); err != nil {
		return err
	}
	entry.Style = yaml.FlowStyle

	m := doc.Content[0]
	var list *yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "mods" {
			list = m.Content[i+1]
		}
	}
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "mods"}, list)
	}
	for _, n := range list.Content {
		var have ModRef
		if err := n.Decode(&have); err == nil && have.Key() == ref.Key() {
			return fmt.Errorf("site: %s already lists mod %s", path, ref.Key())
		}
	}
	list.Content = append(list.Content, &entry)

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o600)
}

// editMods runs fn on the mods list of the instance file at path and writes the file back,
// keeping the rest of it (comments included). It is an error if the file has no mods list.
func editMods(path string, fn func(list *yaml.Node) error) error {
	data, err := os.ReadFile(path) //nolint:gosec // path is inside the operator's site checkout
	if err != nil {
		return fmt.Errorf("site: read %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("site: parse %s: %w", path, err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("site: %s: not a YAML mapping", path)
	}
	var list *yaml.Node
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "mods" {
			list = m.Content[i+1]
		}
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return fmt.Errorf("site: %s has no mods list", path)
	}
	if err := fn(list); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o600)
}

func modIndex(list *yaml.Node, key string) int {
	for i, n := range list.Content {
		var ref ModRef
		if err := n.Decode(&ref); err == nil && ref.Key() == key {
			return i
		}
	}
	return -1
}

// RemoveMod deletes the mod with the given key (a workshop id or a local name) from the mods list
// of the instance file at path.
func RemoveMod(path, key string) error {
	return editMods(path, func(list *yaml.Node) error {
		i := modIndex(list, key)
		if i < 0 {
			return fmt.Errorf("site: %s does not list mod %s", path, key)
		}
		list.Content = append(list.Content[:i], list.Content[i+1:]...)
		return nil
	})
}

// MoveMod moves the mod key right before (or, with after, right behind) the mod other in the mods
// list of the instance file at path. The list order is the merge precedence and the order of the
// -mod= and -servermod= arguments.
func MoveMod(path, key, other string, after bool) error {
	if key == other {
		return fmt.Errorf("site: cannot move mod %s relative to itself", key)
	}
	return editMods(path, func(list *yaml.Node) error {
		i := modIndex(list, key)
		if i < 0 {
			return fmt.Errorf("site: %s does not list mod %s", path, key)
		}
		if modIndex(list, other) < 0 {
			return fmt.Errorf("site: %s does not list mod %s", path, other)
		}
		node := list.Content[i]
		list.Content = append(list.Content[:i], list.Content[i+1:]...)
		j := modIndex(list, other)
		if after {
			j++
		}
		list.Content = append(list.Content[:j], append([]*yaml.Node{node}, list.Content[j:]...)...)
		return nil
	})
}
