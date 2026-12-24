// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import "context"

// Units is what systemd says about several units, all asked in one call: their properties, by the name of the
// unit. The zero value is that of a systemd that gave no answer.
type Units map[string]map[string]string

// ServerUnits are the units of an instance that Units has to be asked for, so that it knows the state of its
// server and its next restart.
func ServerUnits(name string) []string {
	timer, service := restartUnits(name)
	return []string{unitName(name), timer, service}
}

// ServerUnit is the unit of the server of an instance.
func ServerUnit(name string) string { return unitName(name) }

func restartUnits(name string) (timer, service string) {
	return "dzo-restart-" + name + ".timer", "dzo-restart-" + name + ".service"
}

// Units asks systemd about units.
func (l Lifecycle) Units(ctx context.Context, names ...string) (Units, error) {
	blocks, err := l.show(ctx, names...)
	if err != nil {
		return nil, err
	}
	u := Units{}
	for _, b := range blocks {
		u[b["Id"]] = b
	}
	return u, nil
}

// State is Lifecycle.UnitState of a unit; known is false if systemd did not say it.
func (u Units) State(unit string) (state string, known bool) {
	state = stateOf(u[unit])
	return state, state != ""
}

// stateOf reads the state from the properties of a unit, "" if they do not have it.
func stateOf(unit map[string]string) string {
	state := unit["ActiveState"]
	if job := unit["Job"]; Down(state) && job != "" && job != "0" {
		return StateQueued
	}
	return state
}

// NextRestart is Lifecycle.NextRestart of an instance.
func (u Units) NextRestart(name string) Schedule {
	timer, service := restartUnits(name)
	switch u[timer]["LoadState"] {
	case "not-found":
		return Schedule{Known: true}
	case "loaded":
	default:
		return Schedule{}
	}
	next, ok := parseElapse(u[timer]["NextElapseUSecRealtime"])
	if !ok {
		return Schedule{}
	}
	lead, ok := countdownLead(u[service]["ExecStart"])
	if !ok {
		return Schedule{}
	}
	return Schedule{Next: next.Add(lead), Known: true}
}
