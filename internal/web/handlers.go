// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/geoip"
)

type backendView struct {
	Name              string
	Info              *api.Info
	Instances         []serverRow
	Err               string
	StopAll, StartAll bool // the person can do it, and it makes sense now
	// Settings is true when dzo serve offers the settings of the site and the person may
	// change them: the dashboard then links the page of the site defaults.
	Settings bool
}

// serverRow is a server on the dashboard.
type serverRow struct {
	admin.Status
	Line restartView // what the status says about the restarts
}

// serversView is the part of the dashboard that is refreshed.
type serversView struct {
	Backends []backendView
	Now      time.Time
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	s.render(w, "dashboard", s.page(r, "Dashboard", "", "", "dashboard", s.serversOf(r)))
}

// servers answers with the part of the dashboard that is refreshed. A page keeps what it shows when the API
// does not answer, so that is an error here.
func (s *Server) servers(w http.ResponseWriter, r *http.Request) {
	v, code := s.serversOf(r), http.StatusOK
	for _, b := range v.Backends {
		if b.Err != "" {
			code = http.StatusBadGateway
		}
	}
	s.renderCode(w, code, "servers", v)
}

func (s *Server) serversOf(r *http.Request) serversView {
	var views []backendView
	for _, b := range s.backends {
		v := backendView{Name: b.Name}
		c := s.client(b, r)
		if info, err := c.Info(r.Context()); err != nil {
			v.Err = err.Error()
		} else {
			v.Info = &info
			v.Settings = info.Settings && holds(r, api.PermConfigEdit)
			servers, err := c.Instances(r.Context())
			if err != nil {
				v.Err = err.Error()
			}
			all := holds(r, api.PermServerControlAll)
			for _, st := range servers {
				callMe(infoOf(r), st.Restart)
				row := serverRow{st, s.lineFor(r, b.Name, st)}
				v.Instances = append(v.Instances, row)
				v.StopAll = v.StopAll || all && st.Restart != nil
				v.StartAll = v.StartAll || all && row.Line.Controls != nil && row.Line.Controls.Maintenance
			}
		}
		views = append(views, v)
	}
	return serversView{Backends: views, Now: s.now()}
}

// target resolves the backend and instance of a request, or answers 404.
func (s *Server) target(w http.ResponseWriter, r *http.Request) (b *Backend, c *apiclient.Client, inst string, ok bool) {
	b = s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return nil, nil, "", false
	}
	return b, s.client(b, r), r.PathValue("instance"), true
}

type instView struct {
	Backend, Instance string
	Status            admin.Status
	Role              api.Role
	Can               can
	Err               string
	Expansion         bool // the mod reports Expansion: its notification types are offered
	Rcon              bool // the broadcast form may use RCon say
	Bases             bool // the role sees the operator markers: the page shows the base list
	Restarts          restartsView
}

func (s *Server) instance(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := instView{Backend: b.Name, Instance: inst}
	var err error
	if v.Status, err = c.Status(r.Context(), inst); err != nil {
		v.Err = err.Error()
	} else {
		callMe(infoOf(r), v.Status.Restart)
		v.Restarts = s.restartsOf(r, c, b.Name, v.Status)
	}
	v.Role, v.Can = roleOn(infoOf(r), inst), canOn(r, inst)
	v.Expansion, v.Rcon = v.Status.Hello.Has("expansion"), true
	v.Bases = v.Role.Rank() >= api.RoleOperator.Rank()
	pg := s.page(r, inst, b.Name, inst, "overview", v)
	s.setFacts(&pg, r, v.Status, err)
	s.render(w, "instance", pg)
}

type listView[T any] struct {
	Backend, Instance string
	Items             []T
	Err               string
	Flagged           map[string]string // Steam ID -> why the player is flagged, for the player list
	Now               time.Time         // for "3 d ago"
}

// playersView is the player table: the list and the Expansion columns the mod of the instance reports.
type playersView struct {
	listView[admin.Player]
	affilFeatures
	Cols int // the columns of the table, for the colspan of a panel under a row
}

func (s *Server) playersFragment(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := playersView{listView: listView[admin.Player]{Backend: b.Name, Instance: inst}}
	if st, err := c.Status(r.Context(), inst); err == nil {
		v.affilFeatures = affilOf(st, canOn(r, inst))
	}
	v.Cols = v.affilFeatures.Cols()
	var err error
	if v.Items, err = c.Players(r.Context(), inst); err != nil {
		v.Err = err.Error()
	}
	v.Flagged = s.flagged(r, c, inst)
	s.render(w, "players", v)
}

// mapLink is the link that opens the map on a vehicle: whole metres and a label of the class and the owner.
// The query is built here so that every value is escaped. For a stored vehicle it carries sv=<id>, so the
// map draws the one vehicle of the garage (they are not on the map by default), and the label names the
// garage instead of the owner and the last driver.
func mapLink(backend, instance string, v admin.Vehicle) string {
	// Owner (the Expansion keychain) and last driver are different things, even when they are the same person.
	var who []string
	if v.Stored {
		switch {
		case v.StoredByName != "":
			who = append(who, "stored by "+v.StoredByName)
		case v.StoredBy != "":
			who = append(who, "stored by "+v.StoredBy)
		}
	} else {
		if v.Owner != "" {
			who = append(who, "owner "+v.Owner)
		}
		switch {
		case v.LastDriverName != "":
			who = append(who, "last driver "+v.LastDriverName)
		case v.LastDriver != "":
			who = append(who, "last driver "+v.LastDriver)
		}
	}
	label := v.Type
	if len(who) > 0 {
		label += " (" + strings.Join(who, ", ") + ")"
	}
	q := mapQuery(v.X, v.Z)
	q.Set("label", label)
	if v.Stored {
		q.Set("sv", v.ID)
	}
	return mapHref(backend, instance, q)
}

// mapQuery is the position of a map link: whole metres.
func mapQuery(x, z float64) url.Values {
	return url.Values{"x": {strconv.Itoa(int(math.Round(x)))}, "z": {strconv.Itoa(int(math.Round(z)))}}
}

// mapHref is the map page of an instance, opened on the place the query marks.
func mapHref(backend, instance string, q url.Values) string {
	return "/b/" + url.PathEscape(backend) + "/i/" + url.PathEscape(instance) + "/map?" + q.Encode()
}

// playerMapLink is the link that opens the map on a player: the Steam ID the map follows and the name it
// shows in its note. The query is built here so that every value is escaped, and a name with markup arrives
// on the map as text. The map takes a Steam ID of 1 to 20 digits and ignores any other value.
func playerMapLink(backend, instance, steamID, name string) string {
	q := url.Values{"player": {steamID}, "name": {name}}
	return "/b/" + url.PathEscape(backend) + "/i/" + url.PathEscape(instance) + "/map?" + q.Encode()
}

// vehiclesView is the vehicle list: the vehicles in the world, and the ones the Expansion mod keeps
// in its virtual garage (they are not in the world, so they are listed apart).
type vehiclesView struct {
	listView[admin.Vehicle]
	Stored      []admin.Vehicle
	Underground []admin.Vehicle // the vehicles under the map, named in a warning above the table
	Keys        bool            // the mod reports the Expansion locks and keys (feature vehicle_keys): a locked vehicle is marked
	Can         can             // the warning offers Flip upright to those who may repair vehicles
}

func (s *Server) vehiclesFragment(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := vehiclesView{listView: listView[admin.Vehicle]{Backend: b.Name, Instance: inst, Now: s.now()}, Can: canOn(r, inst)}
	if st, err := c.Status(r.Context(), inst); err == nil {
		v.Keys = st.Hello.Has(admin.FeatureVehicleKeys)
	}
	all, err := c.Vehicles(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	}
	for _, x := range all {
		if x.Stored {
			v.Stored = append(v.Stored, x)
			continue
		}
		v.Items = append(v.Items, x)
		// A vehicle under the map is named in the warning above the table as well. A covered one is where
		// Expansion put it, not under the map.
		if x.Underground && !x.Covered {
			v.Underground = append(v.Underground, x)
		}
	}
	s.render(w, "vehicles", v)
}

type panelView struct {
	Backend, Instance string
	Player            admin.Player
	Others            []admin.Player // the other online players, as teleport targets
	Err               string
	Can               can
	Expansion         bool          // the mod reports Expansion
	Rcon              bool          // always false: RCon says to everyone only
	Cells             []verdictCell // the verdicts of the player, for those who may read the player database
	affilFeatures
	Cols int // the columns of the player table, for the colspan of the panel

	// The affiliation forms: each is set only when the person may edit and the mod reports the feature.
	GroupForm, FactionForm bool
	Groups                 []api.Group // the groups to move the player to
	GroupExpect            string      // the group of the render: its id, -1 for none
	FactionList            []string
	GUID                   string     // the BI GUID of the player, the key of a territory member
	Flags                  []api.Base // the territories the player could join
}

// playerPanel is the action form block for one player; it is loaded on
// demand so the polled player table does not reset open forms.
func (s *Server) playerPanel(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := panelView{Backend: b.Name, Instance: inst, Can: canOn(r, inst)}
	if st, err := c.Status(r.Context(), inst); err == nil {
		v.Expansion = st.Hello.Has("expansion")
		v.affilFeatures = affilOf(st, v.Can)
	}
	v.Cols = v.affilFeatures.Cols()
	players, err := c.Players(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	}
	for _, p := range players {
		if p.SteamID == r.PathValue("steamid") {
			v.Player = p
		}
	}
	for _, p := range players {
		if p.SteamID != v.Player.SteamID {
			v.Others = append(v.Others, p)
		}
	}
	if v.Player.SteamID == "" && v.Err == "" {
		v.Err = "player is not online"
	}
	if v.Player.SteamID != "" {
		s.affiliationForms(r, c, inst, &v)
		if d, err := c.PlayerDetail(r.Context(), v.Player.SteamID); err == nil { // without player.history or a history there is nothing to show
			v.Cells = verdicts(d, b.Name, time.Now())
		}
	}
	s.render(w, "panel", v)
}

type playerInfoView struct {
	Name, SteamID string
	Ping          int
	IP            string // the address of the current connection, for those who may see it
	Geo           geoip.Info
	Err           string
}

// playerInfo is the connection info shown over a player's name: the Steam ID, the ping, where the player is
// (the country; with the player.ip permission also the city, location and provider) and, with the same
// permission, the address the player is connected from. It is loaded on demand. The history of
// addresses is not shown here.
func (s *Server) playerInfo(w http.ResponseWriter, r *http.Request) {
	_, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	id := r.PathValue("steamid")
	v := playerInfoView{Name: id, SteamID: id}
	players, err := c.Players(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	}
	for _, p := range players {
		if p.SteamID == id {
			v.Name, v.Ping = p.Name, p.Ping
		}
	}
	if v.Err == "" {
		v.Geo, _ = c.Geo(r.Context(), inst, id)                           // without a GeoIP database there is nothing to show
		if conn, err := c.Connection(r.Context(), inst, id); err == nil { // without player.ip there is no address
			v.IP = conn.IP
		}
	}
	s.render(w, "playerinfo", v)
}

type vpanelView struct {
	Backend, Instance string
	Vehicle           admin.Vehicle
	Can               can
	Keys              bool // the mod reports the Expansion locks and keys (feature vehicle_keys)
	Err               string
}

// vehiclePanel is the action block for one vehicle, shown under its row.
func (s *Server) vehiclePanel(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := vpanelView{Backend: b.Name, Instance: inst, Can: canOn(r, inst)}
	if st, err := c.Status(r.Context(), inst); err == nil {
		v.Keys = st.Hello.Has(admin.FeatureVehicleKeys)
	}
	vehicles, err := c.Vehicles(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	}
	for _, x := range vehicles {
		if x.ID == r.PathValue("id") {
			v.Vehicle = x
		}
	}
	if v.Vehicle.ID == "" && v.Err == "" {
		v.Err = "vehicle not found"
	}
	s.render(w, "vpanel", v)
}

// typesFragment answers the item picker's search with <option>s for a datalist.
func (s *Server) typesFragment(w http.ResponseWriter, r *http.Request) {
	_, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	q := r.URL.Query().Get("type")
	names, _ := c.Types(r.Context(), inst, q, 30)
	s.render(w, "types", names)
}

// vehicleTypesFragment is typesFragment for the vehicle picker.
func (s *Server) vehicleTypesFragment(w http.ResponseWriter, r *http.Request) {
	_, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	names, _ := c.VehicleTypes(r.Context(), inst, r.URL.Query().Get("type"), 30)
	s.render(w, "types", names)
}

// mapSizes are the world sizes in metres of the vanilla maps. Unverified for
// maps other than chernarusplus and enoch; unknown worlds use the default.
var mapSizes = map[string]int{"chernarusplus": 15360, "enoch": 12800, "sakhal": 15360}

const defaultMapSize = 15360

func mapSize(world string) int {
	if n, ok := mapSizes[strings.ToLower(world)]; ok {
		return n
	}
	return defaultMapSize
}

type mapView struct {
	Backend, Instance string
	Size              int
	World             string
	Role              api.Role
	TileMap           string // the map's name in the tile route, when it has tiles
	NoTiles           string // the tile set the map would use if it were built (the lower-case world name)
	Meta              string // the tile set's metadata.json
	Err               string
}

// tiles relays map tiles from a backend, so the browser never holds an API token.
func (s *Server) tiles(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil || !api.ValidTilePath(r.PathValue("map"), r.PathValue("rest")) {
		http.NotFound(w, r)
		return
	}
	resp, err := s.client(b, r).Tile(r.Context(), r.PathValue("map"), r.PathValue("rest"))
	if err != nil {
		http.Error(w, "map tiles are not available", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, h := range []string{"Content-Type", "Cache-Control", "ETag", "Last-Modified", "Content-Length"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// tileMeta returns the metadata of a map's tile set, or "" if it has none.
func (s *Server) tileMeta(r *http.Request, c *apiclient.Client, name string) string {
	resp, err := c.Tile(r.Context(), name, "metadata.json")
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil || resp.StatusCode != http.StatusOK || !json.Valid(b) {
		return ""
	}
	return string(b)
}

func (s *Server) mapPage(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := mapView{Backend: b.Name, Instance: inst, Size: defaultMapSize}
	st, err := c.Status(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	} else if st.Hello != nil {
		v.World, v.Size = st.Hello.World, mapSize(st.Hello.World)
		if name := strings.ToLower(st.Hello.World); api.ValidTilePath(name, "metadata.json") {
			if v.Meta = s.tileMeta(r, c, name); v.Meta != "" {
				v.TileMap = name
			} else {
				v.NoTiles = name
			}
		}
	}
	v.Role = roleOn(infoOf(r), inst)
	pg := s.page(r, inst+" map", b.Name, inst, "map", v)
	s.setFacts(&pg, r, st, err)
	pg.Class = "map"
	s.render(w, "map", pg)
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	b := s.backend(r.PathValue("backend"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	v := struct {
		Backend string
		Entries []admin.AuditEntry
		Err     string
	}{Backend: b.Name}
	var err error
	if v.Entries, err = s.client(b, r).Audit(r.Context(), r.URL.Query().Get("instance"), 200); err != nil {
		v.Err = err.Error()
	}
	s.render(w, "audit", s.page(r, "Audit log", b.Name, "", "audit", v))
}

// stream relays an instance's event stream to the browser, so the browser
// never holds an API token.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	_, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	only := r.URL.Query().Get("only")
	kinds, err := api.StreamKinds(only)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	started := false
	relay := func(only string) error {
		if only == "feed" {
			// A feed stream has no snapshot to start with: open it now, so the browser knows it is connected.
			started = true
			w.WriteHeader(http.StatusOK)
			fl.Flush()
		}
		return c.StreamOnly(r.Context(), inst, only, func(kind string, data json.RawMessage) {
			started = true
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data)
			fl.Flush()
		})
	}
	err = relay(only)
	var refused *apiclient.Error
	if errors.As(err, &refused) && refused.Status == http.StatusBadRequest && slices.Contains(kinds, "feed") && !started {
		err = relay("feed") // an older dzo serve has no status beside the feed
	}
	if err != nil && !started {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// ---- actions ----

// flash is the answer to an action. It is an error unless it is OK or Open.
type flash struct {
	OK   bool
	Open bool // it is not known what came of it
	Text string
}

type actFn func(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error)

// act wraps an action: CSRF check, call the API, answer with a flash box.
func (s *Server) act(f actFn) http.HandlerFunc { return s.actThen(f, nil) }

// actGone is act for an action after which the row it was started from is gone, as the cover of an uncovered
// vehicle is. Once it went through, the flash goes to that of the page, and dzo:gone closes the panel and
// reloads the list (rows.js): an open panel would hold the next poll back. A failure stays in the panel.
func (s *Server) actGone(f actFn) http.HandlerFunc {
	return s.actThen(f, func(h http.Header) {
		h.Set("HX-Retarget", "#flash")
		h.Set("HX-Trigger-After-Swap", "dzo:gone")
	})
}

// actThen is act with a last word on the headers of the answer to an action that went through.
func (s *Server) actThen(f actFn, done func(http.Header)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.csrfOK(r) {
			http.Error(w, "bad CSRF token", http.StatusForbidden)
			return
		}
		_, c, inst, ok := s.target(w, r)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			s.render(w, "flash", flash{Text: err.Error()})
			return
		}
		res, err := f(r, c, inst)
		switch {
		case err != nil:
			s.render(w, "flash", flash{Text: err.Error()})
		case res.Pending:
			s.render(w, "flash", flash{OK: true, Text: "queued"})
		case !res.OK:
			s.render(w, "flash", flash{Text: "the game server refused: " + res.Message})
		default:
			text := res.Message // the mod says what it did (uncover names the new id of the vehicle); else the plain "done"
			if text == "" {
				text = "done"
			}
			if done != nil {
				done(w.Header())
			}
			s.render(w, "flash", flash{OK: true, Text: text})
		}
	}
}

func num(r *http.Request, key string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue(key)), 64)
	return f
}

// quantity reads the quantity of a spawn form: a number, "default" or "max"; an empty field means max.
func quantity(r *http.Request) (float64, error) {
	s := strings.TrimSpace(r.PostFormValue("quantity"))
	if s == "" {
		s = "max"
	}
	return admin.ParseQuantity(s)
}

func actMessage(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	seconds, _ := strconv.Atoi(strings.TrimSpace(r.PostFormValue("seconds"))) // empty or bad: 0, the default of the mod
	return c.Message(r.Context(), inst, r.PathValue("steamid"), api.MessageBody{
		Text: r.PostFormValue("text"), Style: r.PostFormValue("style"), NotifyType: r.PostFormValue("notify_type"),
		Title: strings.TrimSpace(r.PostFormValue("title")), Seconds: seconds})
}

func actTeleport(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Teleport(r.Context(), inst, r.PathValue("steamid"), num(r, "x"), num(r, "z"), strings.TrimSpace(r.PostFormValue("to")))
}

func actGive(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	q, err := quantity(r)
	if err != nil {
		return api.ActionResult{}, err
	}
	return c.Give(r.Context(), inst, r.PathValue("steamid"), strings.TrimSpace(r.PostFormValue("type")), q, num(r, "health"), r.PostFormValue("target"), r.PostFormValue("attachments") != "")
}

func actSpawn(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	q, err := quantity(r)
	if err != nil {
		return api.ActionResult{}, err
	}
	return c.Spawn(r.Context(), inst, strings.TrimSpace(r.PostFormValue("type")), q, num(r, "health"), num(r, "x"), num(r, "z"), r.PostFormValue("attachments") != "")
}

func actSpawnVehicle(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.SpawnVehicle(r.Context(), inst, strings.TrimSpace(r.PostFormValue("type")), num(r, "x"), num(r, "z"))
}

func actKick(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Kick(r.Context(), inst, r.PathValue("steamid"), strings.TrimSpace(r.PostFormValue("reason")))
}

func actHeal(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Heal(r.Context(), inst, r.PathValue("steamid"))
}

func actFixGear(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.FixGear(r.Context(), inst, r.PathValue("steamid"))
}

func actKill(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Kill(r.Context(), inst, r.PathValue("steamid"))
}

func actRepair(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Repair(r.Context(), inst, r.PathValue("id"), r.PostFormValue("scope"))
}

func actFlip(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Flip(r.Context(), inst, r.PathValue("id"))
}

// The three actions of an Expansion vehicle with a lock, a key or a cover (feature vehicle_keys): uncover
// takes the cover off (the vehicle gets a new id), unlock opens it for everyone, unregister-key unpairs the
// key and removes the lock.
func actUncover(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Uncover(r.Context(), inst, r.PathValue("id"))
}

func actUnlock(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Unlock(r.Context(), inst, r.PathValue("id"))
}

func actUnregisterKey(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.UnregisterKey(r.Context(), inst, r.PathValue("id"))
}

func actMoveVehicle(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.MoveVehicle(r.Context(), inst, r.PathValue("id"), num(r, "x"), num(r, "z"))
}

// The garage actions of a stored vehicle: the panel forms and the map menu post to both.
func actRetrieveStored(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.Retrieve(r.Context(), inst, r.PathValue("id"), num(r, "x"), num(r, "z"))
}

func actSpawnMoveStored(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.SpawnMove(r.Context(), inst, r.PathValue("id"), num(r, "x"), num(r, "z"))
}

func actRaise(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.RaiseFlag(r.Context(), inst, r.PathValue("id"))
}

// The actions of a territory flag: charge its codelocks, edit its members and destroy the base around it.
func actCharge(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.ChargeFlag(r.Context(), inst, r.PathValue("id"))
}

func actMemberAdd(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.AddTerritoryMember(r.Context(), inst, r.PathValue("id"), strings.TrimSpace(r.PostFormValue("steam_id")))
}

func actMemberRemove(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.RemoveTerritoryMember(r.Context(), inst, r.PathValue("id"), r.PathValue("guid"))
}

// actDestroy sends the typed confirmation as it is: the API trims it and compares it with the name of the
// territory (or the id of the flag), so a form that would trim it too could confirm what a person did not type.
func actDestroy(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.DestroyBase(r.Context(), inst, r.PathValue("id"), r.PostFormValue("confirm"))
}

func actDelete(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	return c.DeleteVehicle(r.Context(), inst, r.PathValue("id"))
}

// flag serves the flag of a country, <code>.svg from the built-in flags or the configured directory.
// Only a two-letter code is looked up.
func (s *Server) flag(w http.ResponseWriter, r *http.Request) {
	code := strings.ToLower(strings.TrimSuffix(r.PathValue("code"), ".svg"))
	if len(code) != 2 || code[0] < 'a' || code[0] > 'z' || code[1] < 'a' || code[1] > 'z' {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, flagsFS(s.opts.FlagsDir), code+".svg") //nolint:gosec // G703: code is two ASCII letters (checked above) and the file system is the flags tree
}

// setFacts fills the instance bar from an instance's status; without one (the request failed) the bar has the
// name and the tabs only.
func (s *Server) setFacts(p *page, r *http.Request, st admin.Status, err error) {
	if err != nil {
		return
	}
	callMe(infoOf(r), st.Restart)
	f, v := factsOf(st, p.Now), s.lineFor(r, p.Backend, st)
	p.Facts, p.Restart = &f, &v
}
