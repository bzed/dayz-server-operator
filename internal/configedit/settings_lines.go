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
	case lastLine(s.value) != s.key.Line:
		// A list that the file writes over several lines, in block style or in a flow
		// list that it wraps, becomes one line on the line of its key. The comment of
		// the key line stays. A comment on another line of the list would be lost.
		for k := ln + 1; k < lastLine(s.value); k++ {
			if hasComment(ls[k].text) {
				return nil, unsafe("the list has a comment in it")
			}
		}
		end := emptyValueAt(ls[ln].text)
		start := end
		if s.value.Line == s.key.Line {
			// A flow list that the file wraps starts on the key line: the rest of it is
			// on the lines below.
			start = s.value.Column - 1
		}
		ls[ln].text = putValue(ls[ln].text, start, end, text)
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
		return d.insertChain(d.blockEnd(block, indent), indent, rest, text)
	case last.value.Tag == "!!null":
		indent := indentOf(d.lines[last.key.Line-1].text) + 2
		return d.insertChain(last.key.Line, indent, rest, text)
	}
	return nil, unsafe("the setting " + strings.Join(full, ".") + " holds a value that no key fits into")
}

// blockEnd is the line below the last value of a block whose keys have this indentation. A node
// says where it starts and not where it ends, and a text can go on over several lines: every line
// that is indented deeper than the keys belongs to the value above it. A comment there is a part of
// it only in a text block (| or >), or with more of the value below.
func (d *doc) blockEnd(block *yaml.Node, indent int) int {
	last := block.Content[len(block.Content)-1]
	at := lastLine(last)
	for len(last.Content) > 0 {
		last = last.Content[len(last.Content)-1]
	}
	text := last.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0
	for k := at; k < len(d.lines); k++ {
		t := d.lines[k].text
		if blank(t) {
			continue
		}
		if indentOf(t) <= indent {
			break
		}
		if text || !isComment(t) {
			at = k + 1
		}
	}
	return at
}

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
func (d *doc) insertChain(at, indent int, names []string, text string) ([]line, error) {
	ls := slices.Clone(d.lines)
	return slices.Insert(ls, at, chainLines(names, text, indent, d.eol())...), nil
}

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
		if c[from].parent.Style&yaml.FlowStyle != 0 {
			// The line of the parent is a mapping inside a mapping in one line: the
			// line stays with its {} and the keys around it.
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

// quietOff comments the line of the quiet hours out. It goes below the commented-out
// lines that an older edit left, so that quiet_on takes the newest one back. A server
// that the defaults give quiet hours says with quiet_hours: [] that it keeps none,
// because without that line the default would count. quietOff says whether it
// commented a line out.
func (d *doc) quietOff(instance bool, def map[string]Value) ([]line, bool, error) {
	full := append(basePath(instance), "updates", "quiet_hours")
	needEmpty := instance && quietHoursSet(def)
	s, ok := d.at(full)
	if !ok {
		if !needEmpty {
			return nil, false, &GoneError{Setting: quietHours}
		}
		ls, err := d.addValue(full, "[]")
		return ls, false, err
	}
	if instance && isEmptyList(s.value) {
		return slices.Clone(d.lines), false, nil // the server keeps no quiet hours already
	}
	if lastLine(s.value) != s.key.Line {
		return nil, false, unsafe("quiet_hours goes over several lines, and a # in front of its key line does not switch them all off")
	}
	ls := slices.Clone(d.lines)
	ln := s.key.Line - 1
	indent := indentOf(ls[ln].text)
	ls[ln].text = ls[ln].text[:indent] + "#" + ls[ln].text[indent:]
	_, offs, err := d.offQuietHours(instance)
	if err != nil {
		return nil, false, err
	}
	if last := len(offs) - 1; last >= 0 && offs[last] > ln {
		moved := ls[ln]
		ls = slices.Delete(ls, ln, ln+1)
		ls = slices.Insert(ls, offs[last], moved)
		ln = offs[last]
	}
	if needEmpty {
		ls = slices.Insert(ls, ln+1, line{text: strings.Repeat(" ", indent) + "quiet_hours: []", eol: d.eol()})
	}
	return ls, true, nil
}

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
func putValue(text string, start, end int, v string) string {
	if start == end && (start == 0 || text[start-1] == ':') {
		v = " " + v
	}
	return text[:start] + v + text[end:]
}

// hasComment says whether a line of a list has a comment, on its own or behind an
// entry.
func hasComment(text string) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '"', '\'':
			i = quotedEnd(text, i) - 1
		case '#':
			if i == 0 || text[i-1] == ' ' || text[i-1] == '\t' {
				return true
			}
		}
	}
	return false
}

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
