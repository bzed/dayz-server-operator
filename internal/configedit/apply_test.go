// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

func TestApplyAll(t *testing.T) {
	t.Parallel()

	swap := "mods:\n  - {id: 1}  # Community Framework\n#  - {id: 2}  # Early Winter\n  - {id: 3}  # LivoniaWinterOverhaul\n"
	read := func(files map[string]string) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			b, ok := files[p]
			if !ok {
				return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
			}
			return []byte(b), nil
		}
	}

	t.Run("a swap on one server and a mod_off on two others give three files", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{
			sitePath:                        "",
			"instances/a/instance.yaml":     swap,
			"instances/b/instance.yaml":     swap,
			"instances/c/instance.yaml":     swap,
			"instances/other/instance.yaml": swap,
		}
		out, err := ApplyAll(read(files), []Edit{
			{Instance: "a", Action: ModOff, Mod: "1"},
			{Instance: "a", Action: ModOn, Mod: "2"},
			{Instance: "b", Action: ModOff, Mod: "3"},
			{Instance: "c", Action: ModOff, Mod: "3"},
		})
		require.NoError(t, err)
		require.Len(t, out, 3)
		require.Contains(t, string(out["instances/a/instance.yaml"]), "#  - {id: 1}  # Community Framework")
		require.NotContains(t, out, "instances/other/instance.yaml")
	})

	t.Run("an unknown server is an error with its name", func(t *testing.T) {
		t.Parallel()

		out, err := ApplyAll(read(map[string]string{sitePath: ""}), []Edit{
			{Instance: "gone", Action: ModOff, Mod: "1"},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "gone")
		require.Contains(t, err.Error(), "not in the site any more")
		require.Nil(t, out)
		var missing *MissingError
		require.ErrorAs(t, err, &missing)
		require.Equal(t, "gone", missing.Name)
	})

	t.Run("one bad edit gives no files", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{sitePath: "", serverPath: swap}
		out, err := ApplyAll(read(files), []Edit{
			{Instance: "a", Action: ModOff, Mod: "1"},
			{Instance: "a", Action: ModOff, Mod: "99"},
		})
		require.Error(t, err)
		require.Nil(t, out)
	})

	t.Run("a file that is a symbolic link is unsafe, with its path", func(t *testing.T) {
		t.Parallel()

		out, err := ApplyAll(func(string) ([]byte, error) {
			return nil, site.ErrLink
		}, []Edit{{Instance: "a", Action: ModOff, Mod: "1"}})
		require.Error(t, err)
		require.Nil(t, out)
		var unsafeErr *UnsafeError
		require.ErrorAs(t, err, &unsafeErr)
		require.Equal(t, serverPath, unsafeErr.Path)
	})

	t.Run("every unsafe error names its file", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{sitePath: "", serverPath: "mods: [{id: 1}]\n"}
		_, err := ApplyAll(read(files), []Edit{{Instance: "a", Action: ModOff, Mod: "1"}})
		var unsafeErr *UnsafeError
		require.ErrorAs(t, err, &unsafeErr)
		require.Equal(t, serverPath, unsafeErr.Path)
	})

	t.Run("a setting of the defaults and one of a server in one save", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{sitePath: "image: x\n", serverPath: "name: a\n"}
		out, err := ApplyAll(read(files), []Edit{
			{Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)},
			{Instance: "a", Action: Set, Setting: "updates.check_interval", Value: []byte(`"2h"`)},
		})
		require.NoError(t, err)
		require.Equal(t, "image: x\n\ndefaults:\n  updates:\n    policy: notify\n", string(out[sitePath]))
		require.Equal(t, "name: a\n\nupdates:\n  check_interval: 2h\n", string(out[serverPath]))
	})

	t.Run("nothing changes, no file", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{sitePath: "", serverPath: "name: a\nupdates:\n  policy: auto\n"}
		out, err := ApplyAll(read(files), []Edit{
			{Instance: "a", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)},
			{Instance: "a", Action: Reset, Setting: "updates.max_delay"},
		})
		require.NoError(t, err)
		require.Empty(t, out)
	})
}

func TestConflicts(t *testing.T) {
	t.Parallel()

	base := map[string]string{
		sitePath:                    "defaults:\n  updates:\n    policy: auto\n",
		serverPath:                  modsFile,
		"instances/b/instance.yaml": "name: b\n",
	}
	read := func(files map[string]string) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			b, ok := files[p]
			if !ok {
				return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
			}
			return []byte(b), nil
		}
	}
	offEdit := []Edit{{Instance: "a", Action: ModOff, Mod: "1559212036"}}

	require.NoError(t, Validate(offEdit))

	t.Run("another server changed is none", func(t *testing.T) {
		t.Parallel()

		now := map[string]string{}
		for k, v := range base {
			now[k] = v
		}
		now["instances/b/instance.yaml"] = "name: b\nupdates:\n  policy: notify\n"
		got, err := Conflicts(read(base), read(now), offEdit)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("a comment of the same file changed is none", func(t *testing.T) {
		t.Parallel()

		now := map[string]string{}
		for k, v := range base {
			now[k] = v
		}
		now[serverPath] = strings.Replace(base[serverPath], "# winter maps", "# the winter maps", 1)
		got, err := Conflicts(read(base), read(now), offEdit)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("the edited list changed is one", func(t *testing.T) {
		t.Parallel()

		now := map[string]string{}
		for k, v := range base {
			now[k] = v
		}
		now[serverPath] = "mods:\n  - {id: 1559212036}  # Community Framework\n"
		got, err := Conflicts(read(base), read(now), offEdit)
		require.NoError(t, err)
		require.Equal(t, offEdit, got)
	})

	t.Run("only a switched-off entry changed is one", func(t *testing.T) {
		t.Parallel()

		now := map[string]string{}
		for k, v := range base {
			now[k] = v
		}
		now[serverPath] = strings.Replace(base[serverPath], "# Early Winter", "# Early Winter, newer", 1)
		got, err := Conflicts(read(base), read(now), offEdit)
		require.NoError(t, err)
		require.Equal(t, offEdit, got)
	})

	t.Run("the server is gone in now, every edit of it is one", func(t *testing.T) {
		t.Parallel()

		now := map[string]string{sitePath: base[sitePath], "instances/b/instance.yaml": base["instances/b/instance.yaml"]}
		got, err := Conflicts(read(base), read(now), append(offEdit, Edit{Instance: "a", Action: ModOn, Mod: "3346291656"}))
		require.NoError(t, err)
		require.Len(t, got, 2)
	})

	t.Run("the server is gone in base is an error", func(t *testing.T) {
		t.Parallel()

		edited := []Edit{{Instance: "gone", Action: ModOff, Mod: "1"}}
		_, err := Conflicts(read(base), read(base), edited)
		require.Error(t, err)
		var missing *MissingError
		require.ErrorAs(t, err, &missing)
		require.Equal(t, "gone", missing.Name)
	})

	t.Run("an edited setting that changed is one", func(t *testing.T) {
		t.Parallel()

		edited := []Edit{{Instance: "a", Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)}}
		now := map[string]string{}
		for k, v := range base {
			now[k] = v
		}
		now[serverPath] = modsFile
		got, err := Conflicts(read(base), read(now), edited)
		require.NoError(t, err)
		require.Empty(t, got)

		now[serverPath] = strings.Replace(modsFile, "updates:\n", "updates:\n  policy: auto\n", 1)
		got, err = Conflicts(read(base), read(now), edited)
		require.NoError(t, err)
		require.Equal(t, edited, got)
	})

	t.Run("another setting of the same file changed is none", func(t *testing.T) {
		t.Parallel()

		edited := []Edit{{Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)}}
		now := map[string]string{sitePath: base[sitePath], serverPath: base[serverPath],
			"instances/b/instance.yaml": base["instances/b/instance.yaml"]}
		now[sitePath] = "defaults:\n  updates:\n    policy: auto\n    quiet_hours: [\"18:00-24:00\"]\n"
		got, err := Conflicts(read(base), read(now), edited)
		require.NoError(t, err)
		require.Empty(t, got)
	})

	t.Run("a site without site.yaml is no missing file", func(t *testing.T) {
		t.Parallel()

		edited := []Edit{{Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)}}
		bare := map[string]string{serverPath: modsFile, "instances/b/instance.yaml": "name: b\n"}
		got, err := Conflicts(read(bare), read(bare), edited)
		require.NoError(t, err)
		require.Empty(t, got)

		now := map[string]string{serverPath: modsFile, "instances/b/instance.yaml": "name: b\n",
			sitePath: "defaults:\n  updates:\n    policy: notify\n"}
		got, err = Conflicts(read(bare), read(now), edited)
		require.NoError(t, err)
		require.Equal(t, edited, got)
	})

	t.Run("the edited setting of the defaults changed is one", func(t *testing.T) {
		t.Parallel()

		edited := []Edit{{Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)}}
		now := map[string]string{sitePath: base[sitePath], serverPath: base[serverPath],
			"instances/b/instance.yaml": base["instances/b/instance.yaml"]}
		now[sitePath] = "defaults:\n  updates:\n    policy: notify\n"
		got, err := Conflicts(read(base), read(now), edited)
		require.NoError(t, err)
		require.Equal(t, edited, got)
	})
}

func TestValues(t *testing.T) {
	t.Parallel()

	file := `updates:
  policy: auto
  check_interval: 1h
  quiet_hours: ["18:00-24:00", "00:00-02:00"]
  #quiet_hours: ["04:00-06:00"]
  restart_minute: 30
  apply_with_scheduled_restart: true
restarts:
  schedule:
    - "00:30"
  announce:
    minutes: 30
    text: "Restart"
`
	got, err := Values([]byte(file), true)
	require.NoError(t, err)
	require.Equal(t, `["18:00-24:00","00:00-02:00"]`, string(got["updates.quiet_hours"].Own))
	require.Equal(t, `["04:00-06:00"]`, string(got["updates.quiet_hours"].Off))
	require.Equal(t, `"auto"`, string(got["updates.policy"].Own))
	require.Equal(t, `"1h"`, string(got["updates.check_interval"].Own))
	require.Equal(t, `30`, string(got["updates.restart_minute"].Own))
	require.Equal(t, `true`, string(got["updates.apply_with_scheduled_restart"].Own))
	require.Equal(t, `["00:30"]`, string(got["restarts.schedule"].Own))
	require.Equal(t, `"Restart"`, string(got["restarts.announce.text"].Own))
	require.Empty(t, got["updates.max_delay"].Own)

	site, err := Values([]byte("defaults:\n  updates:\n    policy: notify\n"), false)
	require.NoError(t, err)
	require.Equal(t, `"notify"`, string(site["updates.policy"].Own))

	// site.yaml holds the settings below defaults:, an instance file at its top.
	site, err = Values([]byte("updates:\n  policy: notify\n"), false)
	require.NoError(t, err)
	require.Empty(t, site["updates.policy"].Own)

	_, err = Values([]byte("updates:\n  policy: [x]\n"), true)
	var unsafeErr *UnsafeError
	require.ErrorAs(t, err, &unsafeErr)
}

func TestErrorTextOfASetting(t *testing.T) {
	t.Parallel()

	err := error(&FieldError{Index: 2, Field: "updates.policy", Text: "unknown setting"})
	require.Contains(t, err.Error(), "updates.policy")
	require.Contains(t, err.Error(), "3")

	require.Equal(t, "livonia is not in the site any more", (&MissingError{Name: "livonia"}).Error())

	err = error(&GoneError{Setting: "updates.quiet_hours"})
	require.Equal(t, "updates.quiet_hours is not in the file", err.Error())
}
