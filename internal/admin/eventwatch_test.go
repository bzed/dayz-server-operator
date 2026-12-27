// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVanillaEventWatch(t *testing.T) {
	// An airdrop brings the best loot of the map and its plane marks where the crate comes down, so operators
	// see the airdrop layers. Every other event is not secret: everyone who sees the map sees it.
	operators := map[string]bool{"Airdrop planes": true, "Airdrop targets": true, "Airdrop crates": true}
	seen := map[string]bool{}
	for _, r := range VanillaEventWatch() {
		require.NoError(t, r.Validate(), "layer %q", r.Layer)
		assert.NotEmpty(t, r.Icon, "layer %q: icon, colour and label are needed", r.Layer)
		assert.NotEmpty(t, r.Color, "layer %q: icon, colour and label are needed", r.Layer)
		assert.NotEmpty(t, r.Label, "layer %q: icon, colour and label are needed", r.Layer)
		assert.False(t, seen[r.Layer], "layer %q: a layer once", r.Layer)
		want := "viewer"
		if operators[r.Layer] {
			want = "operator"
		}
		assert.Equal(t, want, r.Visibility, "layer %q", r.Layer)
		seen[r.Layer] = true
	}
	for layer := range operators {
		assert.True(t, seen[layer], "the airdrop layer %q is missing", layer)
	}
}

// The airdrops of two mods: a real plane, a flare that marks the coming crate (Deer Isle) and the crates
// themselves. A watch rule names only class names, so a server without the mods is not affected.
func TestVanillaEventWatchAirdrops(t *testing.T) {
	for class, layer := range map[string]string{
		// Deer Isle: the flare of the next drop, the plane, the falling and the landed crate.
		"jmc_airdrop_target":    "Airdrop targets",
		"jmc_plane":             "Airdrop planes",
		"jmc_airdrop_crate":     "Airdrop crates",
		"jmc_airdrop_crate_inv": "Airdrop crates",
		// DayZ Expansion: the planes (the base of them too) and the containers.
		"ExpansionAirdropPlane":           "Airdrop planes",
		"ExpansionAirdropPlaneBasic":      "Airdrop planes",
		"ExpansionAirdropPlaneBase":       "Airdrop planes",
		"ExpansionAirdropStarDestroyer":   "Airdrop planes",
		"ExpansionAirdropContainer":       "Airdrop crates",
		"ExpansionAirdropContainer_Large": "Airdrop crates",
		// The layer of the static event wrecks stays what it is.
		"StaticObj_Misc_SupplyBox2_DE": "Airplane crates",
	} {
		got, visibility := "", ""
		for _, r := range VanillaEventWatch() {
			if MatchGlobs(r.Classes, class) {
				got, visibility = r.Layer, r.Visibility
				break
			}
		}
		assert.Equal(t, layer, got, class)
		// The airdrops are for operators; the layer of the static event wrecks stays public.
		want := "operator"
		if layer == "Airplane crates" {
			want = "viewer"
		}
		assert.Equal(t, want, visibility, class)
	}
}

func TestEventStyles(t *testing.T) {
	s := StyleOfEvent("effect_area")
	assert.Equal(t, "exclamation-triangle", s.Icon)
	s = StyleOfEvent("SomeModEvent")
	require.Equal(t, "flag", s.Icon)
	assert.Equal(t, "SomeModEvent", s.Label)
	for name, s := range eventStyles {
		assert.True(t, IconNameOK(s.Icon), "%s: bad style %+v", name, s)
		assert.True(t, ColorOK(s.Color), "%s: bad style %+v", name, s)
	}
}

// The classes the Deer Isle 6.1 mission (db/events.xml, cfgeventgroups.xml) places for its events: the
// first rule that matches a class names its layer.
func TestVanillaEventWatchDeerIsle(t *testing.T) {
	for class, layer := range map[string]string{
		"Land_jmc_ce_oven":              "Survivor camps",
		"Land_STAG_Submarine_Dark":      "Submarines",
		"Land_jmc_van_pinkies":          "Pinkies van",
		"Land_jmc_van_ambulance":        "Ambulances",
		"Land_jmc_skeleton_gnawed_4":    "Skeletons",
		"Land_Wreck_Uaz":                "Military wrecks",
		"StaticObj_Misc_SupplyBox2_DE":  "Airplane crates", // the airdrop crates, also in the convoy groups
		"Wreck_Mi8_Crashed":             "Helicopter crashes",
		"Land_Wreck_sed01_aban1_police": "Police cars",
	} {
		got := ""
		for _, r := range VanillaEventWatch() {
			if MatchGlobs(r.Classes, class) {
				got = r.Layer
				break
			}
		}
		assert.Equal(t, layer, got)
	}
}
