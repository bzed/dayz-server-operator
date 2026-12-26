// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// jsonOf is v as JSON, with the keys sorted.
func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// roundTrip marshals v and reads it back into a new value of the same type.
func roundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(b, &out), string(b))
	return out
}

func TestConfigEntryJSON(t *testing.T) {
	e := ConfigEntry{
		Mod: "3808737783", ID: 3808737783, Server: true, DebugClient: true, On: true, N: 2,
		Name: "HASHIMA AGG Halloween", Running: "starts",
	}
	assert.JSONEq(t, `{"mod":"3808737783","id":3808737783,"server":true,"debug_client":true,"on":true,"n":2,`+
		`"name":"HASHIMA AGG Halloween","running":"starts"}`, jsonOf(t, e))
	assert.Equal(t, e, roundTrip(t, e))

	off := ConfigEntry{Mod: "dzo-admin", Name: "dzo-admin"}
	assert.JSONEq(t, `{"mod":"dzo-admin","id":0,"on":false,"n":0,"name":"dzo-admin"}`, jsonOf(t, off),
		"a local mod has no id, and an empty running says nothing")
	assert.Equal(t, off, roundTrip(t, off))
}

func TestConfigSettingJSON(t *testing.T) {
	s := ConfigSetting{
		Field:       configedit.Field{Path: "updates.quiet_hours", Kind: configedit.KindRanges},
		Own:         json.RawMessage(`["18:00-24:00"]`),
		Off:         json.RawMessage(`["20:00-23:00"]`),
		Default:     json.RawMessage(`["06:00-10:00"]`),
		DefaultFrom: "site",
	}
	assert.JSONEq(t, `{"field":{"path":"updates.quiet_hours","kind":"ranges"},`+
		`"own":["18:00-24:00"],"off":["20:00-23:00"],"default":["06:00-10:00"],"default_from":"site"}`,
		jsonOf(t, s))
	assert.Equal(t, s, roundTrip(t, s))

	bare := ConfigSetting{
		Field:   configedit.Field{Path: "updates.window", Kind: configedit.KindRanges, Advanced: true},
		Default: json.RawMessage("null"),
	}
	assert.JSONEq(t, `{"field":{"path":"updates.window","kind":"ranges","advanced":true},"default":null}`, jsonOf(t, bare),
		"a setting without any value has no own, no off and no default of a place")
	assert.Equal(t, bare, roundTrip(t, bare))
}

func TestConfigViewJSON(t *testing.T) {
	v := ConfigView{
		Commit:   "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
		Editable: true,
		Why:      []string{"site.auto_push is false"},
		Blocked:  "auto_push",
		Mods:     []ConfigEntry{{Mod: "1", ID: 1, On: true, Name: "One"}},
		Settings: []ConfigSetting{{Field: configedit.Field{Path: "updates.policy", Kind: configedit.KindPolicy},
			Own: json.RawMessage(`"notify"`), Default: json.RawMessage(`"auto"`), DefaultFrom: "dzo"}},
		Ways:    []string{"rcon", "chat"},
		Locals:  []string{"dzo-admin"},
		Behind:  []site.Commit{{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"}},
		Servers: []string{"alpha", "beta"},
	}
	assert.JSONEq(t, `{"commit":"1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d","editable":true,`+
		`"why":["site.auto_push is false"],"blocked":"auto_push",`+
		`"mods":[{"mod":"1","id":1,"on":true,"n":0,"name":"One"}],`+
		`"settings":[{"field":{"path":"updates.policy","kind":"policy"},"own":"notify","default":"auto","default_from":"dzo"}],`+
		`"ways":["rcon","chat"],"locals":["dzo-admin"],`+
		`"behind":[{"id":"ffeeddccbbaa99887766554433221100ffeeddcc","author":"Ann","subject":"fix"}],`+
		`"servers":["alpha","beta"]}`, jsonOf(t, v))
	assert.Equal(t, v, roundTrip(t, v))

	empty := ConfigView{Mods: []ConfigEntry{}, Settings: []ConfigSetting{}}
	assert.JSONEq(t, `{"commit":"","editable":false,"mods":[],"settings":[]}`, jsonOf(t, empty),
		"the lists of the page are never null")
}

func TestSaveBodyJSON(t *testing.T) {
	b := SaveBody{
		Base: "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
		Edits: []configedit.Edit{
			{Instance: "alpha", Action: configedit.ModOff, Mod: "3808737783", N: 1},
			{Action: configedit.Set, Setting: "updates.policy", Value: json.RawMessage(`"manual"`)},
		},
		Message: "alpha: switch off HASHIMA",
	}
	assert.JSONEq(t, `{"base":"1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d","edits":[`+
		`{"instance":"alpha","action":"mod_off","mod":"3808737783","n":1},`+
		`{"action":"set","setting":"updates.policy","value":"manual"}],`+
		`"message":"alpha: switch off HASHIMA"}`, jsonOf(t, b))
	assert.Equal(t, b, roundTrip(t, b))
}

func TestPreviewJSON(t *testing.T) {
	p := Preview{
		Files: []FileDiff{{
			Path: "instances/alpha/instance.yaml", Instance: "alpha",
			Lines: []configedit.DiffLine{{Op: "-", Text: "#  - {id: 1}"}, {Op: "+", Text: "  - {id: 1}"}},
		}},
		Effects:  []Scoped{{Instance: "alpha", Text: "at the next start"}, {Text: "downloads 3 mods first"}},
		Warnings: []Scoped{{Instance: "alpha", Text: "dzo-admin goes away"}},
		AlsoIn: []AlsoIn{{Instance: "beta", Title: "HASHIMA", Edit: configedit.Edit{
			Instance: "beta", Action: configedit.ModOff, Mod: "1"}}},
		Along:   []site.Commit{{ID: "ffeeddccbbaa99887766554433221100ffeeddcc", Author: "Ann", Subject: "fix"}},
		Message: "alpha: switch off HASHIMA",
	}
	assert.JSONEq(t, `{"files":[{"path":"instances/alpha/instance.yaml","instance":"alpha",`+
		`"lines":[{"op":"-","text":"#  - {id: 1}"},{"op":"+","text":"  - {id: 1}"}]}],`+
		`"effects":[{"instance":"alpha","text":"at the next start"},{"text":"downloads 3 mods first"}],`+
		`"warnings":[{"instance":"alpha","text":"dzo-admin goes away"}],`+
		`"also_in":[{"instance":"beta","title":"HASHIMA","edit":{"instance":"beta","action":"mod_off","mod":"1"}}],`+
		`"along":[{"id":"ffeeddccbbaa99887766554433221100ffeeddcc","author":"Ann","subject":"fix"}],`+
		`"message":"alpha: switch off HASHIMA"}`, jsonOf(t, p))
	assert.Equal(t, p, roundTrip(t, p))

	none := Preview{Message: ""}
	assert.JSONEq(t, `{"message":""}`, jsonOf(t, none), "a preview without any part")
}

func TestWorkshopItemJSON(t *testing.T) {
	w := WorkshopItem{
		ID: 3808737783, Title: "HASHIMA AGG Halloween", Size: 123456789,
		Updated: time.Unix(1e9, 0).UTC(), Listed: true,
	}
	assert.JSONEq(t, `{"id":3808737783,"title":"HASHIMA AGG Halloween","size":123456789,`+
		`"updated":"2001-09-09T01:46:40Z","listed":true}`, jsonOf(t, w))
	assert.Equal(t, w, roundTrip(t, w))

	bare := WorkshopItem{ID: 5}
	assert.JSONEq(t, `{"id":5,"listed":false}`, jsonOf(t, bare))
	assert.Equal(t, bare, roundTrip(t, bare))
}
