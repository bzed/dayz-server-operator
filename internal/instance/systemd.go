// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// maxLeadMinutes bounds the countdown a restart timer may announce (a day).
const maxLeadMinutes = 1440

// show asks systemd about units in one call. It answers with one property map per unit, by Id.
// The times must not depend on a time zone. systemd 262 prints epoch seconds with --timestamp=unix.
// systemd 257 (Debian trixie) ignores that option for NextElapseUSecRealtime and prints a date in
// the local zone, so the call also asks for UTC and the C locale (day names). See parseElapse.
func (l Lifecycle) show(ctx context.Context, units ...string) ([]map[string]string, error) {
	args := []string{"show", "--timestamp=unix", "-p", "Id,LoadState,ActiveState,Job,NextElapseUSecRealtime,ExecStart"}
	if l.UserMode {
		args = append([]string{"--user"}, args...)
	}
	args = append(args, units...)
	cmd := exec.CommandContext(ctx, l.command(), args...) //nolint:gosec // command/args are operator-configured or built from a validated instance name, not external input
	// Added to the environment, not replacing it: --user needs XDG_RUNTIME_DIR.
	cmd.Env = append(cmd.Environ(), "TZ=UTC", "LC_ALL=C")
	// Output, not CombinedOutput: a warning on stderr is not a property.
	out, err := cmd.Output()
	if err != nil {
		msg := string(out)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			msg += string(exit.Stderr)
		}
		return nil, fmt.Errorf("instance: systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(msg))
	}
	var blocks []map[string]string
	for _, text := range strings.Split(string(out), "\n\n") {
		block := map[string]string{}
		for _, line := range strings.Split(text, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				block[key] = value
			}
		}
		if len(block) > 0 {
			blocks = append(blocks, block)
		}
	}
	return blocks, nil
}

// StateQueued stands for a unit that is inactive or failed, and for which systemd has a job in its queue:
// after a boot, a start that waits for the network. It may run at any moment, so it is not Down.
const StateQueued = "queued"

// UnitState returns the ActiveState of unit (active, activating, inactive, failed, ...), or StateQueued. A
// unit systemd does not know is inactive. No answer is an error, never a state.
func (l Lifecycle) UnitState(ctx context.Context, unit string) (string, error) {
	state, _, err := l.UnitCommand(ctx, unit)
	return state, err
}

// UnitCommand is UnitState together with the command line of the unit, its arguments separated by
// spaces; "" if the unit has none.
func (l Lifecycle) UnitCommand(ctx context.Context, unit string) (state, command string, err error) {
	blocks, err := l.show(ctx, unit)
	if err != nil {
		return "", "", err
	}
	if len(blocks) == 0 || blocks[0]["ActiveState"] == "" {
		return "", "", fmt.Errorf("instance: systemd gave no state for %s", unit)
	}
	command, _ = execCommand(blocks[0]["ExecStart"])
	state = blocks[0]["ActiveState"]
	if job := blocks[0]["Job"]; Down(state) && job != "" && job != "0" {
		state = StateQueued
	}
	return state, command, nil
}

// execCommand is the command line in an ExecStart property.
func execCommand(execStart string) (string, bool) {
	_, argv, ok := strings.Cut(execStart, "argv[]=")
	argv, _, _ = strings.Cut(argv, " ; ")
	return argv, ok
}

// State is UnitState of dzo-<name>.service.
func (l Lifecycle) State(ctx context.Context, name string) (string, error) {
	return l.UnitState(ctx, unitName(name))
}

// Down reports whether a unit in this ActiveState is down. A unit that is still starting, stopping
// or reloading has a process and is not down.
func Down(state string) bool { return state == "inactive" || state == "failed" }

// IsRunning reports whether the server of the instance has a process (not Down).
func (l Lifecycle) IsRunning(ctx context.Context, name string) (bool, error) {
	state, err := l.State(ctx, name)
	if err != nil {
		return false, err
	}
	return !Down(state), nil
}

// Schedule is the next scheduled restart of an instance. A zero Next with Known set means there is
// no schedule; without Known the time is not known.
type Schedule struct {
	Next  time.Time
	Known bool
}

// NextRestart asks systemd when dzo-restart-<name>.timer fires next, and adds the countdown its
// service was generated with (--minutes): the restart happens at the end of the countdown.
func (l Lifecycle) NextRestart(ctx context.Context, name string) (Schedule, error) {
	timer, service := "dzo-restart-"+name+".timer", "dzo-restart-"+name+".service"
	blocks, err := l.show(ctx, timer, service)
	if err != nil {
		return Schedule{}, err
	}
	units := map[string]map[string]string{}
	for _, b := range blocks {
		units[b["Id"]] = b
	}
	t, ok := units[timer]
	if !ok {
		return Schedule{}, fmt.Errorf("instance: systemd gave no answer for %s", timer)
	}
	switch t["LoadState"] {
	case "not-found":
		return Schedule{Known: true}, nil
	case "loaded":
	default:
		return Schedule{}, nil
	}
	next, ok := parseElapse(t["NextElapseUSecRealtime"])
	if !ok {
		return Schedule{}, nil
	}
	lead, ok := countdownLead(units[service]["ExecStart"])
	if !ok {
		return Schedule{}, nil
	}
	return Schedule{Next: next.Add(lead), Known: true}, nil
}

// parseElapse reads a time of systemd: "@<seconds>" (systemd 262), or the date systemd 257 prints
// whatever --timestamp says, "Mon 2006-01-02 15:04:05 UTC". Only UTC is accepted: a zone name alone
// does not say the offset.
func parseElapse(value string) (time.Time, bool) {
	if epoch, ok := strings.CutPrefix(value, "@"); ok {
		sec, err := strconv.ParseInt(epoch, 10, 64)
		return time.Unix(sec, 0), err == nil
	}
	t, err := time.ParseInLocation("Mon 2006-01-02 15:04:05 UTC", value, time.UTC)
	return t, err == nil
}

// countdownLead reads --minutes from the argv of an ExecStart property. A service without it
// (generated by an older dzo) has an unknown countdown.
func countdownLead(execStart string) (time.Duration, bool) {
	argv, ok := execCommand(execStart)
	if !ok {
		return 0, false
	}
	args := strings.Fields(argv)
	for i, arg := range args {
		value, ok := strings.CutPrefix(arg, "--minutes=")
		if !ok {
			if arg != "--minutes" || i+1 >= len(args) {
				continue
			}
			value = args[i+1]
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > maxLeadMinutes {
			return 0, false
		}
		return time.Duration(n) * time.Minute, true
	}
	return 0, false
}
