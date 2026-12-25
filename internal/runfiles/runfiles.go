// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package runfiles renders the files an instance needs to start besides its
// mission: the signature keys, serverDZ.cfg with what dzo owns enforced, and
// the BattlEye seed config with the RCon port and password (§C6 steps 2, 6
// and 7). `dzo instance render` writes them into the instance, and the boot
// test writes the same into a disposable server tree.
package runfiles

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/servercfg"
)

// Keys returns the .bikey files a start needs: those of the server build and
// of every mod the clients load. Servermods contribute none, nothing verifies
// their signatures. The directory may be called keys, Keys or key.
func Keys(productDir string, clientModDirs []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, dir := range append([]string{productDir}, clientModDirs...) {
		for _, sub := range []string{"keys", "Keys", "key", "Key"} {
			files, err := filepath.Glob(filepath.Join(dir, sub, "*.bikey"))
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if name := strings.ToLower(filepath.Base(f)); !seen[name] {
					seen[name] = true
					out = append(out, f)
				}
			}
		}
	}
	return out, nil
}

// ServerCfg parses the site's serverDZ.cfg and sets what dzo owns: the mission
// template (Missions/DayZ/template, it must match the mission dir) and the Steam query port (the
// health probe and the monitoring ask it). Everything else stays as written.
func ServerCfg(src []byte, template string, queryPort int) (*servercfg.File, error) {
	f, err := servercfg.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("serverDZ.cfg: %w", err)
	}
	f.SetPathScalar([]string{"Missions", "DayZ"}, "template", template, true)
	if queryPort != 0 {
		f.SetScalar("steamQueryPort", strconv.Itoa(queryPort), false)
	}
	return f, nil
}

// StdinAnswer is what the server reads from its stdin: "Ignore" to an assertion prompt.
const StdinAnswer = "i\n"

// CustomKeys returns the extra .bikey files the site provides for an instance, which are not
// part of the server build or a mod: keys/ of the site, instances/<name>/keys/, and every *.bikey
// at the top of the instance's overlays (instances/<name>/overlays/<o>/ before overlays/<o>/).
// A later directory cannot replace a key of an earlier one with the same file name.
func CustomKeys(siteDir, instance string, overlays []string) ([]string, error) {
	dirs := []string{filepath.Join(siteDir, "keys"), filepath.Join(siteDir, "instances", instance, "keys")}
	for _, o := range overlays {
		if fi, err := os.Stat(filepath.Join(siteDir, "instances", instance, "overlays", o)); err == nil && fi.IsDir() {
			dirs = append(dirs, filepath.Join(siteDir, "instances", instance, "overlays", o))
		} else {
			dirs = append(dirs, filepath.Join(siteDir, "overlays", o))
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		files, err := filepath.Glob(filepath.Join(d, "*.bikey"))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if name := strings.ToLower(filepath.Base(f)); !seen[name] {
				seen[name] = true
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// BattlEyeCfg is the seed for profiles/battleye/beserver_x64.cfg. The server
// reads it once and keeps working in a beserver_x64_active_<hex>.cfg beside it.
// ip is the address RCon listens on; "" leaves it to BattlEye (every interface).
func BattlEyeCfg(password string, port int, ip string) string {
	s := fmt.Sprintf("RConPassword %s\nRestrictRCon 0\nRConPort %d\n", password, port)
	if ip != "" {
		s += "RConIP " + ip + "\n"
	}
	return s
}

// RandomPassword returns n random letters and digits.
func RandomPassword(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// RConPassword returns the instance's RCon password from secretsDir/rcon/<name>,
// creating it on first use.
func RConPassword(secretsDir, name string) (string, error) {
	path := filepath.Join(secretsDir, "rcon", name)
	if b, err := os.ReadFile(path); err == nil { //nolint:gosec // dzo's own secrets directory
		if pw := strings.TrimSpace(string(b)); pw != "" {
			return pw, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	pw, err := RandomPassword(24)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return pw, os.WriteFile(path, []byte(pw+"\n"), 0o600)
}

// Input is everything Write needs for one instance.
type Input struct {
	RuntimeDir  string   // the instance's runtime/
	ProfilesDir string   // the instance's profiles/
	StorageDir  string   // the instance's storage/<map>, created if missing; empty skips it
	ServerCfg   []byte   // the site's serverDZ.cfg
	Priority    []string // Steam64 IDs for priority.txt
	Template    string
	QueryPort   int
	RConPort    int
	RConIP      string // address RCon listens on, "" for every interface
	RConPass    string
	Keys        []string
	KeepKeys    bool // the keys that are there stay as they are, Keys only adds others
}

// Write renders runtime/keys, runtime/serverDZ.cfg, runtime/priority.txt and the BattlEye seed
// config. The keys are copied, not linked: they are mounted into the
// container, where a link into the cache would not resolve. Stale BattlEye
// working copies are removed so that the seed's port takes effect.
func Write(in Input) error {
	cfg, err := ServerCfg(in.ServerCfg, in.Template, in.QueryPort)
	if err != nil {
		return err
	}
	keys := filepath.Join(in.RuntimeDir, "keys")
	if !in.KeepKeys {
		if err := os.RemoveAll(keys); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(keys, 0o750); err != nil {
		return err
	}
	for _, k := range in.Keys {
		if _, err := os.Stat(filepath.Join(keys, filepath.Base(k))); in.KeepKeys && err == nil {
			continue
		}
		b, err := os.ReadFile(k) //nolint:gosec // a key found by Keys
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(keys, filepath.Base(k)), b, 0o640); err != nil { //nolint:gosec // public keys
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(in.RuntimeDir, "serverDZ.cfg"), cfg.Bytes(), 0o600); err != nil {
		return err
	}
	// priority.txt (queue priority) is mounted into the server root; an empty list gives an empty
	// file so that the mount source always exists.
	if err := os.WriteFile(filepath.Join(in.RuntimeDir, "priority.txt"), PriorityFile(in.Priority), 0o640); err != nil { //nolint:gosec // read by the container's root
		return err
	}
	// The server's stdin (mounted at /stdin): the answer "Ignore" to the assertion prompt that
	// the experimental builds show at shutdown ("Script is leaking!", (A)bort (R)etry (I)gnore).
	if err := os.WriteFile(filepath.Join(in.RuntimeDir, "stdin"), []byte(StdinAnswer), 0o640); err != nil { //nolint:gosec // read by the container's root
		return err
	}
	if in.StorageDir != "" {
		if err := os.MkdirAll(in.StorageDir, 0o750); err != nil {
			return err
		}
	}
	// profiles/ is writable by the game container, which can plant symlinks. Write through an
	// os.Root so that no link leads out of the tree.
	if err := os.MkdirAll(in.ProfilesDir, 0o750); err != nil {
		return err
	}
	root, err := os.OpenRoot(in.ProfilesDir)
	if err != nil {
		return fmt.Errorf("runfiles: %w", err)
	}
	defer func() { _ = root.Close() }() // handle only
	if err := root.MkdirAll("battleye", 0o750); err != nil {
		return fmt.Errorf("runfiles: %w", err)
	}
	if be, err := root.OpenRoot("battleye"); err == nil {
		if d, err := be.Open("."); err == nil {
			names, _ := d.Readdirnames(-1)
			_ = d.Close()
			for _, n := range names {
				if ok, _ := filepath.Match("beserver_x64_active_*.cfg", n); ok {
					_ = be.Remove(n) // stale; best effort
				}
			}
		}
		_ = be.Close()
	}
	if err := safefs.WriteFile(root, "battleye/beserver_x64.cfg", []byte(BattlEyeCfg(in.RConPass, in.RConPort, in.RConIP)), 0o600); err != nil {
		return fmt.Errorf("runfiles: %w", err)
	}
	return nil
}

// Hex is a short random identifier.
func Hex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// PriorityFile renders priority.txt: every Steam64 ID followed by a semicolon ("id1;id2;"). No IDs
// give an empty file.
func PriorityFile(ids []string) []byte {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(id + ";")
	}
	return []byte(b.String())
}
