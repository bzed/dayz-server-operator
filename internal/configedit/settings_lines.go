// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"errors"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// setValue writes a new value for one setting.
func (d *doc) setValue(full []string, text string) ([]line, error) {
	c := d.chain(full)
	if len(c) != len(full) {
		return d.addValue(full, text)
	}
	s := c[len(c)-1]
	ls := slices.Clone(d.lines)
	ln := s.key.Line - 1
	switch {
	case s.value.Kind == yaml.MappingNode:
		return nil, unsafe("the setting holds a block of keys, not one value")
	case s.parent.Style&yaml.FlowStyle != 0:
		start := s.value.Column - 1
		ls[ln].text = putValue(ls[ln].text, start, valueEnd(ls[ln].text, s.value.Column, true), text)
	case s.value.Kind == yaml.SequenceNode && s.value.Style&yaml.FlowStyle == 0:
		// A list in block style becomes one line, with the comment of its key line.
		for k := ln + 1; k < lastLine(s.value); k++ {
			if isComment(ls[k].text) {
				return nil, unsafe("the list has a comment in it")
			}
		}
		at := emptyValueAt(ls[ln].text)
		ls[ln].text = putValue(ls[ln].text, at, at, text)
		ls = slices.Delete(ls, ln+1, lastLine(s.value))
	default:
		start := s.value.Column - 1
		if start > len(ls[ln].text) {
			start = len(ls[ln].text)
		}
		ls[ln].text = putValue(ls[ln].text, start, valueEnd(ls[ln].text, s.value.Column, false), text)
	}
	return ls, nil
}

// addValue puts a setting into the file: into the block of its deepest parent, or
// as a new chain of keys where nothing of it is there yet.

// addValue puts a setting into the file: into the block of its deepest parent, or
// as a new chain of keys where nothing of it is there yet.
func (d *doc) addValue(full []string, text string) ([]line, error) {
	c := d.chain(full)
	rest := full[len(c):]
	if len(rest) == 0 {
		return nil, errors.New("configedit: the setting is in the file already")
	}
	if len(c) == 0 {
		return d.appendChain(rest, text)
	}
	last := c[len(c)-1]
	switch {
	case last.value.Kind == yaml.MappingNode && last.value.Style&yaml.FlowStyle != 0:
		if len(rest) > 1 {
			return nil, unsafe("the setting needs a block of keys, and the file writes it in one line")
		}
		return d.addToFlow(last, rest[0], text)
	case last.value.Kind == yaml.MappingNode:
		block := last.value
		indent := indentOf(d.lines[block.Content[0].Line-1].text)
		return d.insertChain(lastLine(block.Content[len(block.Content)-1]), indent, rest, text)
	case last.value.Tag == "!!null":
		indent := indentOf(d.lines[last.key.Line-1].text) + 2
		return d.insertChain(last.key.Line, indent, rest, text)
	}
	return nil, unsafe("the setting " + strings.Join(full, ".") + " holds a value that no key fits into")
}

// addToFlow puts one key into a mapping that the file writes in one line.

// addToFlow puts one key into a mapping that the file writes in one line.
func (d *doc) addToFlow(s step, name, text string) ([]line, error) {
	ln := s.key.Line - 1
	ls := slices.Clone(d.lines)
	t := ls[ln].text
	brace := s.value.Column - 1
	close := flowEnd(t, brace) - 1
	if close <= brace {
		return nil, unsafe("the flow mapping of " + name + " cannot be read")
	}
	if blank(t[brace+1 : close]) {
		ls[ln].text = t[:brace+1] + name + ": " + text + t[close:]
		return ls, nil
	}
	ls[ln].text = t[:close] + ", " + name + ": " + text + t[close:]
	return ls, nil
}

// insertChain writes a chain of new keys below a block, one key per line.

// insertChain writes a chain of new keys below a block, one key per line.
func (d *doc) insertChain(at, indent int, names []string, text string) ([]line, error) {
	ls := slices.Clone(d.lines)
	return slices.Insert(ls, at, chainLines(names, text, indent, d.eol())...), nil
}

// appendChain puts a new block at the end of the file, behind a blank line where
// the file needs one.

// appendChain puts a new block at the end of the file, behind a blank line where
// the file needs one.
func (d *doc) appendChain(names []string, text string) ([]line, error) {
	ls := slices.Clone(d.lines)
	at := len(ls)
	if at > 0 && !blank(ls[at-1].text) {
		ls = slices.Insert(ls, at, line{eol: d.eol()})
		at++
	}
	return slices.Insert(ls, at, chainLines(names, text, 0, d.eol())...), nil
}

// chainLines is a new chain of keys, indented by two spaces per level, the last one
// with the value.

// chainLines is a new chain of keys, indented by two spaces per level, the last one
// with the value.
func chainLines(names []string, text string, indent int, eol string) []line {
	out := make([]line, len(names))
	for i, name := range names {
		t := strings.Repeat(" ", indent) + name + ":"
		if i == len(names)-1 {
			t += " " + text
		}
		out[i] = line{text: t, eol: eol}
		indent += 2
	}
	return out
}

// resetValue deletes the lines of a setting, and of every parent key that nothing
// but blank lines is left below.

// resetValue deletes the lines of a setting, and of every parent key that nothing
// but blank lines is left below.
func (d *doc) resetValue(full []string) ([]line, error) {
	c := d.chain(full)
	if len(c) != len(full) {
		return slices.Clone(d.lines), nil // the setting is not in the file
	}
	ls := slices.Clone(d.lines)
	del := make([]bool, len(ls))
	s := c[len(c)-1]
	from := len(c) - 2
	if s.parent.Style&yaml.FlowStyle != 0 {
		// The key is one of a mapping in one line: it goes out of the braces.
		var empty bool
		ls, empty = d.removeFromFlow(ls, s)
		if !empty {
			return ls, nil
		}
		if from < 0 {
			return ls, nil
		}
		if c[from].key.LineComment != "" || c[from].value.LineComment != "" {
			return ls, nil // the line stays with its {} and its comment
		}
		del[c[from].key.Line-1] = true
		from--
	} else {
		for k := s.key.Line - 1; k < lastLine(s.value); k++ {
			if k > s.key.Line-1 && isComment(ls[k].text) {
				return nil, unsafe("the list has a comment in it")
			}
			del[k] = true
		}
	}
	for i := from; i >= 0; i-- {
		if c[i].value.Kind != yaml.MappingNode || c[i].value.Style&yaml.FlowStyle != 0 {
			break
		}
		if d.anyLeft(c, i, del, ls) {
			break
		}
		del[c[i].key.Line-1] = true
		for k := c[i].key.Line; k < d.end(c, i); k++ {
			del[k] = true
		}
	}
	out := make([]line, 0, len(ls))
	for k, l := range ls {
		if !del[k] {
			out = append(out, l)
		}
	}
	return out, nil
}

// anyLeft says whether the block below the key of c[i] holds a line that stays: a
// key or a comment.

// anyLeft says whether the block below the key of c[i] holds a line that stays: a
// key or a comment.
func (d *doc) anyLeft(c []step, i int, del []bool, ls []line) bool {
	for k := c[i].key.Line; k < d.end(c, i) && k < len(ls); k++ {
		if del[k] || blank(ls[k].text) {
			continue
		}
		return true
	}
	return false
}

// removeFromFlow takes a key out of a mapping that the file writes in one line, and
// says whether no key is left in it.

// removeFromFlow takes a key out of a mapping that the file writes in one line, and
// says whether no key is left in it.
func (d *doc) removeFromFlow(ls []line, s step) ([]line, bool) {
	ln := s.key.Line - 1
	t := ls[ln].text
	brace := s.parent.Column - 1
	close := flowEnd(t, brace) - 1
	keyAt := s.key.Column - 1
	end := valueEnd(t, s.value.Column, true)
	if end < keyAt {
		end = keyAt
	}
	empty := len(s.parent.Content) <= 2
	switch rest := t[end:close]; {
	case empty:
		t = t[:brace] + "{}" + t[close+1:]
	case strings.HasPrefix(rest, ","):
		t = t[:keyAt] + strings.TrimLeft(rest[1:], " \t") + t[close:]
	case strings.HasSuffix(strings.TrimRight(t[:keyAt], " \t"), ","):
		head := strings.TrimSuffix(strings.TrimRight(t[:keyAt], " \t"), ",")
		t = head + t[end:]
	default:
		t = t[:keyAt] + t[end:]
	}
	ls[ln].text = t
	return ls, empty
}

// quietOff comments the line of the quiet hours out where it is. A server that the
// defaults give quiet hours gets quiet_hours: [] below it, because without that line
// the default would count.

// quietOff comments the line of the quiet hours out where it is. A server that the
// defaults give quiet hours gets quiet_hours: [] below it, because without that line
// the default would count.
func (d *doc) quietOff(instance bool, def map[string]Value) ([]line, error) {
	full := append(basePath(instance), "updates", "quiet_hours")
	s, ok := d.at(full)
	if !ok {
		return nil, &GoneError{Setting: quietHours}
	}
	if s.value.Kind == yaml.SequenceNode && s.value.Style&yaml.FlowStyle == 0 {
		return nil, unsafe("quiet_hours is a list in block style, and a # in front of its key line does not switch it off")
	}
	ls := slices.Clone(d.lines)
	ln := s.key.Line - 1
	indent := indentOf(ls[ln].text)
	ls[ln].text = ls[ln].text[:indent] + "#" + ls[ln].text[indent:]
	if instance && quietHoursSet(def) {
		ls = slices.Insert(ls, ln+1, line{text: strings.Repeat(" ", indent) + "quiet_hours: []", eol: d.eol()})
	}
	return ls, nil
}

// quietOn takes the quiet hours line back in and removes the quiet_hours: [] that a
// switched-off server keeps.

// quietOn takes the quiet hours line back in and removes the quiet_hours: [] that a
// switched-off server keeps.
func (d *doc) quietOn(instance bool, at, idx int) ([]line, error) {
	ls := slices.Clone(d.lines)
	full := append(basePath(instance), "updates", "quiet_hours")
	if s, ok := d.at(full); ok {
		if !isEmptyList(s.value) {
			return nil, &FieldError{Index: idx, Field: quietHours, Text: "quiet hours are set already, switch them off first"}
		}
		from, to := s.key.Line-1, lastLine(s.value)
		ls = slices.Delete(ls, from, to)
		if at >= to {
			at -= to - from
		}
	}
	// The commented line goes back to the indentation of the keys of its block.
	c := d.chain(append(basePath(instance), "updates"))
	indent := 0
	if len(c) > 0 {
		indent = d.childIndent(c, len(c)-1)
	}
	body := strings.TrimLeft(strings.TrimLeft(ls[at].text, " "), "#")
	ls[at].text = strings.Repeat(" ", indent) + strings.TrimLeft(body, " ")
	return ls, nil
}

// isEmptyList says whether a value is a list without entries, or nothing at all.

// valueEnd is the index just behind the value that starts at col (1-based). In a
// flow mapping the value ends at the comma or the brace that follows it.
func valueEnd(text string, col int, inFlow bool) int {
	i := col - 1
	if i < 0 || i >= len(text) {
		return len(text)
	}
	switch text[i] {
	case '"', '\'':
		return quotedEnd(text, i)
	case '[', '{':
		return flowEnd(text, i)
	}
	end := len(text)
	for j := i; j < len(text); j++ {
		stop := inFlow && (text[j] == ',' || text[j] == '}' || text[j] == ']')
		comment := j > i && text[j] == '#' && (text[j-1] == ' ' || text[j-1] == '\t')
		if stop || comment {
			end = j
			break
		}
	}
	for end > i && (text[end-1] == ' ' || text[end-1] == '\t') {
		end--
	}
	return end
}

// quotedEnd is the index just behind the quoted scalar that starts at i.

// quotedEnd is the index just behind the quoted scalar that starts at i.
func quotedEnd(text string, i int) int {
	q := text[i]
	for j := i + 1; j < len(text); j++ {
		switch text[j] {
		case '\\':
			if q == '"' {
				j++
			}
		case q:
			if q == '\'' && j+1 < len(text) && text[j+1] == '\'' {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(text)
}

// flowEnd is the index just behind the flow value that starts at i.

// flowEnd is the index just behind the flow value that starts at i.
func flowEnd(text string, i int) int {
	depth := 0
	for j := i; j < len(text); j++ {
		switch text[j] {
		case '"', '\'':
			j = quotedEnd(text, j) - 1
		case '[', '{':
			depth++
		case ']', '}':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(text)
}

// putValue puts a value where start:end is, with a space behind the colon of a key
// that held none.

// putValue puts a value where start:end is, with a space behind the colon of a key
// that held none.
func putValue(text string, start, end int, v string) string {
	if start == end && (start == 0 || text[start-1] == ':') {
		v = " " + v
	}
	return text[:start] + v + text[end:]
}

// emptyValueAt is where a value goes on a key line that has none: behind the colon,
// with the spaces and the comment of the line where they are.

// emptyValueAt is where a value goes on a key line that has none: behind the colon,
// with the spaces and the comment of the line where they are.
func emptyValueAt(text string) int {
	end := len(text)
	for i := 1; i < len(text); i++ {
		if text[i] == '#' && (text[i-1] == ' ' || text[i-1] == '\t') {
			end = i
			break
		}
	}
	for end > 0 && (text[end-1] == ' ' || text[end-1] == '\t') {
		end--
	}
	return end
}
