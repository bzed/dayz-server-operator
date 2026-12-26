// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"time"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// The values of ConfigView.Blocked: why the page cannot be edited here.
const (
	BlockedAutoPush    = "auto_push"
	BlockedRemote      = "remote"
	BlockedDirty       = "dirty"
	BlockedAhead       = "ahead"
	BlockedSplit       = "split"
	BlockedUnreachable = "unreachable"
)

// The values of ConfigEntry.Running: what the server runs against what its list says.
const (
	RunningStarts = "starts" // in the list before the next start
	RunningStops  = "stops"  // still loaded until the next start
)

// ConfigEntry is one entry of a mods list as a page shows it, on or off.
type ConfigEntry struct {
	Mod         string `json:"mod"` // site.ModRef.Key()
	ID          uint64 `json:"id"`  // 0 for a local mod
	Server      bool   `json:"server,omitempty"`
	DebugClient bool   `json:"debug_client,omitempty"`
	On          bool   `json:"on"`
	N           int    `json:"n"` // which entry of this mod it is
	// Name is the note of the line, else the title from Steam, else the key.
	Name string `json:"name"`
	// Running is "" , "starts" or "stops": what the server itself runs.
	Running string `json:"running,omitempty"`
}

// ConfigSetting is one setting of a page: the value that the file gives it, the value of a
// switched-off line of it, and the value that counts when the file says nothing.
type ConfigSetting struct {
	Field       configedit.Field `json:"field"`
	Own         json.RawMessage  `json:"own,omitempty"`
	Off         json.RawMessage  `json:"off,omitempty"`
	Default     json.RawMessage  `json:"default"`
	DefaultFrom string           `json:"default_from,omitempty"` // site, dzo, or "" without a default
}

// ConfigView is the settings page of one server, or the one of the site defaults.
type ConfigView struct {
	Commit   string `json:"commit"`
	Editable bool   `json:"editable"`
	// Why says why not, or why only in part.
	Why     []string `json:"why,omitempty"`
	Blocked string   `json:"blocked,omitempty"`
	// Mods is the mods list of the file that the page shows, on and off.
	Mods []ConfigEntry `json:"mods"`
	// ModsWhy says why the list cannot be edited here, for example a list in one line.
	ModsWhy  string          `json:"mods_why,omitempty"`
	Settings []ConfigSetting `json:"settings"`
	// Ways are the ways that a countdown reaches the players: shown, not edited.
	Ways []string `json:"ways,omitempty"`
	// Locals are the local mods of the repository that the server does not list.
	Locals []string `json:"locals,omitempty"`
	// Behind are the commits that are in git and not on the servers yet.
	Behind []site.Commit `json:"behind,omitempty"`
	// Servers are the servers, for the page of the site defaults.
	Servers []string `json:"servers,omitempty"`
}

// SaveBody is what a page sends for a review or for a save.
type SaveBody struct {
	Base    string            `json:"base,omitempty"` // the commit that the page was made from
	Edits   []configedit.Edit `json:"edits,omitempty"`
	Message string            `json:"message,omitempty"`
}

// FileDiff is the changed lines of one file of the site.
type FileDiff struct {
	Path     string                `json:"path"`
	Instance string                `json:"instance,omitempty"` // "" for site.yaml
	Lines    []configedit.DiffLine `json:"lines,omitempty"`
}

// AlsoIn is the same change on another server, ready to add to the same save.
type AlsoIn struct {
	Instance string          `json:"instance"`
	Title    string          `json:"title"`
	Edit     configedit.Edit `json:"edit"`
}

// Preview is what a save would do, before anything is written.
type Preview struct {
	Files    []FileDiff    `json:"files,omitempty"`
	Effects  []Scoped      `json:"effects,omitempty"`
	Warnings []Scoped      `json:"warnings,omitempty"`
	AlsoIn   []AlsoIn      `json:"also_in,omitempty"`
	Along    []site.Commit `json:"along,omitempty"`
	Message  string        `json:"message"`
}

// WorkshopItem is a workshop item as an add field shows it.
type WorkshopItem struct {
	ID      uint64    `json:"id"`
	Title   string    `json:"title,omitempty"`
	Size    int64     `json:"size,omitempty"`
	Updated time.Time `json:"updated,omitzero"`
	// Listed is false for an item that Steam does not show: it can still be added, with a
	// warning.
	Listed bool `json:"listed"`
}
