// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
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
	// Zone is the time zone of the host as a person reads it: "Europe/Berlin (CET)". Every
	// time of a setting counts in it.
	Zone string `json:"zone,omitempty"`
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

// Editor is what the routes of the configuration need of dzo serve (internal/control). Nil answers them 503.
type Editor interface {
	// InstanceConfig is the mods and times of one server.
	InstanceConfig(ctx context.Context, name string) (ConfigView, error)
	// DefaultsConfig is the same for the site defaults.
	DefaultsConfig(ctx context.Context) (ConfigView, error)
	// WorkshopItem is one workshop item, as the page of an added mod shows it.
	WorkshopItem(ctx context.Context, id uint64) (WorkshopItem, error)
	// Preview is what a save would do, before anything is written.
	Preview(ctx context.Context, b SaveBody) (Preview, error)
	// Save starts a save and answers its id. Another one that runs is an EditError with its record.
	Save(ctx context.Context, b SaveBody, actor, author string) (id string, err error)
	// SaveState is the record of the current or the last save.
	SaveState(ctx context.Context) (SaveState, error)
	// CancelSave asks the save with this id to end.
	CancelSave(ctx context.Context, id string) error
}

// SaveState is the record of the save of the web interface, and whether its service runs.
type SaveState struct {
	savejob.Record
	// Running is true while the service of the save runs. When nobody can tell it is true as well: a save
	// that may run must not be reported as over.
	Running bool `json:"running"`
}

// EditError is an error of the routes of the configuration. The server answers it as it is, and
// internal/apiclient gives it back with the same fields.
type EditError struct {
	// Status is the status of the answer. The file has no field for it: the status is the one of the answer.
	Status int `json:"-"`
	// Text says what went wrong, for the person.
	Text string `json:"error"`
	// Field is the value of the body that is wrong, and Index the edit that it is in.
	Field string `json:"field,omitempty"`
	Index *int   `json:"index,omitempty"`
	// Blocked and Why are why the site cannot be saved from here.
	Blocked string   `json:"blocked,omitempty"`
	Why     []string `json:"why,omitempty"`
	// Conflicts are the edits that somebody else changed in the meantime.
	Conflicts []savejob.Conflict `json:"conflicts,omitempty"`
	// Save is the record of the save that is in the way.
	Save *savejob.Record `json:"save,omitempty"`
}

func (e *EditError) Error() string { return e.Text }

const (
	// maxEditBody bounds the body of a review or a save: the changes of the files, not the files.
	maxEditBody = 256 << 10
	// NoEditor is the answer of the routes of the configuration without an editor. It tells this 503 from
	// that of a dzo serve that ends.
	NoEditor = "the settings cannot be changed here: this dzo serve does not offer them"
	// editErrorText is what a caller sees in place of an error that the editor did not shape. The log of dzo
	// serve has the error.
	editErrorText = "the settings could not be changed"
	// generalWhy is what a caller without config.edit learns about why the site cannot be edited: files and
	// commits can be about other servers.
	generalWhy = "the settings cannot be changed here at the moment"
)

// edited is a route that needs an Editor.
func (s *Server) edited(h func(w http.ResponseWriter, r *http.Request, c *call, ed Editor)) handler {
	return func(w http.ResponseWriter, r *http.Request, c *call) {
		if s.Editor == nil {
			fail(w, http.StatusServiceUnavailable, NoEditor)
			return
		}
		h(w, r, c, s.Editor)
	}
}

// instanceConfig is GET /instances/{instance}/config: the mods and the times of a server. The lists are for
// the rank of an operator up; the controls of the page need config.edit.
func (s *Server) instanceConfig(w http.ResponseWriter, r *http.Request, c *call, ed Editor) {
	if c.role().Rank() < RoleOperator.Rank() {
		forbidden(w, c.role(), "the rank of an operator")
		return
	}
	view, err := ed.InstanceConfig(r.Context(), c.hub.Name)
	if err != nil {
		s.editFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, configViewAs(view, c.who))
}

// defaultsConfig is GET /config/defaults: the same page for the site defaults.
func (s *Server) defaultsConfig(w http.ResponseWriter, r *http.Request, _ *call, ed Editor) {
	view, err := ed.DefaultsConfig(r.Context())
	if err != nil {
		s.editFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// workshopItem is GET /config/mods/{id}: title, size and time of a workshop item, before it is added.
func (s *Server) workshopItem(w http.ResponseWriter, r *http.Request, c *call, ed Editor) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		fail(w, http.StatusBadRequest, "invalid workshop id %q", r.PathValue("id"))
		return
	}
	if err := s.limited(c, "*config"); err != nil { // a lookup of Steam is not for a client without end
		code, text := controlError(err, RoleAdmin)
		fail(w, code, "%s", text)
		return
	}
	item, err := ed.WorkshopItem(r.Context(), id)
	if err != nil {
		s.editFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// reviewConfig is POST /config/preview: what a save would do, before anything is written. A refusal is noted
// in the audit log; a host that fails is not, so that a broken remote does not fill it.
func (s *Server) reviewConfig(w http.ResponseWriter, r *http.Request, c *call, ed Editor) {
	var b SaveBody
	if !decodeEdit(w, r, &b) {
		return
	}
	entry := s.editEntry(c, "config.preview", b.Edits)
	if err := s.readLimit(c); err != nil {
		s.deny(w, r, entry, RoleAdmin, err)
		return
	}
	preview, err := ed.Preview(r.Context(), b)
	if err != nil {
		var e *EditError
		if errors.As(err, &e) && e.Status < http.StatusInternalServerError {
			entry.Result = e.Text
			_ = s.Audit.Log(entry) // a refusal is noted, and there is nothing to do when that fails
		}
		s.editFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

// saveConfig is POST /config/save: it starts a save and answers its id.
func (s *Server) saveConfig(w http.ResponseWriter, r *http.Request, c *call, ed Editor) {
	var b SaveBody
	if !decodeEdit(w, r, &b) {
		return
	}
	entry := s.editEntry(c, "config.save", b.Edits)
	if err := s.limited(c, "*config"); err != nil {
		s.deny(w, r, entry, RoleAdmin, err)
		return
	}
	// The save goes on when the client goes: its record and its service are the truth, not this request.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), launchLimit)
	defer cancel()
	id, err := ed.Save(ctx, b, c.actor, s.author(r.Context(), c))
	if err != nil {
		var e *EditError
		if errors.As(err, &e) {
			entry.Result = e.Text
		} else {
			entry.Result = editErrorText
		}
		_ = s.Audit.Log(entry) // it did not happen, and why
		s.editFail(w, r, err)
		return
	}
	entry.OK, entry.Result = true, "save "+id
	_ = s.Audit.Log(entry)
	writeJSON(w, http.StatusAccepted, struct {
		ID string `json:"id"`
	}{id})
}

// saveState is GET /config/save: the record of the current or the last save.
func (s *Server) saveStateRoute(w http.ResponseWriter, r *http.Request, _ *call, ed Editor) {
	st, err := ed.SaveState(r.Context())
	if err != nil {
		s.editFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// cancelSave is POST /config/save/cancel: it ends the save with the id in the body.
func (s *Server) cancelSave(w http.ResponseWriter, r *http.Request, c *call, ed Editor) {
	var b CancelBody
	if !decodeEdit(w, r, &b) {
		return
	}
	// What the save is about is in its record, which the error or the state brings.
	entry := admin.AuditEntry{Actor: c.actor, Source: c.src, Client: c.client, Action: "config.save_cancel"}
	if err := s.limited(c, "*config"); err != nil {
		s.deny(w, r, entry, RoleAdmin, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), launchLimit)
	defer cancel()
	err := ed.CancelSave(ctx, b.ID)
	if err != nil {
		var e *EditError
		if errors.As(err, &e) {
			entry.Result = e.Text
			if e.Save != nil {
				entry.Instance = ServersOf(e.Save.Edits)
			}
		} else {
			entry.Result = editErrorText
		}
		_ = s.Audit.Log(entry)
		s.editFail(w, r, err)
		return
	}
	st, serr := ed.SaveState(ctx)
	entry.Instance = ServersOf(st.Edits)
	entry.OK, entry.Result = true, string(st.Phase)
	_ = s.Audit.Log(entry)
	if serr != nil {
		writeJSON(w, http.StatusOK, struct {
			ID string `json:"id"`
		}{b.ID})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// editEntry is the audit entry of a route of the configuration, with the servers that the edits are about.
func (s *Server) editEntry(c *call, action string, edits []configedit.Edit) admin.AuditEntry {
	return admin.AuditEntry{Actor: c.actor, Source: c.src, Client: c.client, Action: action, Instance: ServersOf(edits)}
}

// editFail answers a route of the configuration with the error of its editor. An error that the editor did not
// shape is a 500 with a general text, because it can name paths and values of the site: the log has it.
func (s *Server) editFail(w http.ResponseWriter, r *http.Request, err error) {
	var e *EditError
	if errors.As(err, &e) {
		code := e.Status
		if code < http.StatusBadRequest || code > 599 {
			code = http.StatusInternalServerError
		}
		text := *e
		text.Text = s.namesIn(r.Context()).text(e.Text)
		writeJSON(w, code, text)
		return
	}
	if r.Context().Err() == nil {
		s.logf("the settings: %v", err)
	}
	fail(w, http.StatusInternalServerError, editErrorText)
}

// author is the name that the commit of a save says: the name of the person in dzo, else that of the token.
// Never the Steam ID.
func (s *Server) author(ctx context.Context, c *call) string {
	if m := webActor.FindStringSubmatch(c.actor); m != nil {
		// A person of the web interface: their name, or the name of the token when dzo has none.
		if s.Accounts != nil {
			if name := s.nameOf(ctx, m[1]); name != "" {
				return name
			}
		}
		return c.who.Token.Name
	}
	if _, name, ok := strings.Cut(c.actor, ":"); ok && name != "" {
		return name // a delegate token names the person that it acts for
	}
	return c.actor
}

// readLimit bounds the routes that can make dzo ask Steam or the branch. A page asks for a review at every
// change, so this is the general limit of the actions, not the one of a target.
func (s *Server) readLimit(c *call) error {
	if !s.actions.Allow(c.who.Key()) {
		return refuse(http.StatusTooManyRequests, "rate limit reached, try again in a minute")
	}
	return nil
}

// decodeEdit reads the body of a review or a save: 256 KiB, and no field that the API does not know.
func decodeEdit(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEditBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "bad request body: %v", err)
		return false
	}
	return true
}

// configViewAs is a page as somebody who may not edit the site sees it: the lists and the times, and one
// general sentence in place of the reasons.
func configViewAs(view ConfigView, who Principal) ConfigView {
	if who.CanAll(PermConfigEdit) {
		return view
	}
	view.Editable, view.Behind = false, nil
	if view.Blocked != "" || len(view.Why) > 0 {
		view.Why = []string{generalWhy}
	}
	return view
}

// ServersOf names the servers that edits are about, for the audit log: the site defaults have a name of their
// own, and a save without edits is about the whole site.
func ServersOf(edits []configedit.Edit) string {
	var names []string
	for _, e := range edits {
		name := e.Instance
		if name == "" {
			name = "site defaults"
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}
