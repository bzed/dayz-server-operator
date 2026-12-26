// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	lf   = "\n"
	crlf = "\r\n"
	// bom is what some editors put in front of a file; it stays where it is.
	bomPrefix = "\xef\xbb\xbf"
)

// maxEntryLines bounds the lines that one entry may cover.
const maxEntryLines = 16

// line is one line of a file with the terminator it had. The last line of a file
// that ends without one has "".
type line struct {
	text string
	eol  string
}

// span is one entry of the mods list and the lines of the file it covers.
type span struct {
	first, last int
	entry       Entry
}

// parsed is a file as lines, with the mods list that it holds, on and off.
type parsed struct {
	bom       string
	lines     []line
	key       int // the line of the mods key, -1 without one
	indent    int // its indentation
	from, to  int // the lines below the key line that belong to the list: [from, to)
	spans     []span
	blockInd  int  // the indentation of a new mods key, at the end of the file
	blockOpen bool // the last value of the file is a block scalar
}

// Entries reads the mods list of an instance file or of a site file: the entries
// that are on and the switched-off ones, in the order of the file. N tells the
// entries of the same mod apart.
func Entries(file []byte) ([]Entry, error) {
	p, err := parse(file)
	if err != nil {
		return nil, err
	}
	return p.entries(), nil
}

// parse reads a file and the mods list in it. It refuses a file whose lines it
// cannot keep: one that no YAML reads, one where the lines of the list are not the
// lines of its entries (a list in flow style, an anchor, a key twice, a line
// separator that yaml counts and this splitter does not), and one that its own
// values make ambiguous. A refusal is an UnsafeError, never a wrong file.
func parse(file []byte) (*parsed, error) {
	bom, lines, err := plainLines(file)
	if err != nil {
		return nil, err
	}
	p := &parsed{bom: bom, lines: lines, key: -1}
	p.from, p.to = len(lines), len(lines)

	root, err := document(file)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return p, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, unsafe("the file is not a mapping of settings")
	}
	if root.Style&yaml.FlowStyle != 0 {
		return nil, unsafe("the file is written in flow style")
	}
	if !scalarKeys(root) {
		// site cannot read such a file either, and no line says which key it is.
		return nil, unsafe("the file has a key that is not a name")
	}
	if dup, ok := dupKey(root); ok {
		// site refuses such a file as well, and no line can say which key it means.
		return nil, unsafe("the file has more than one " + strconv.Quote(dup) + " key")
	}
	key, value, n := mappingKey(root, "mods")
	if n > 1 {
		return nil, unsafe("the file has more than one mods key")
	}
	if key != nil {
		p.key = key.Line - 1
		if p.key < 0 || p.key >= len(lines) {
			return nil, unsafe("the mods key is on a line that the file does not have")
		}
		p.indent = indentOf(lines[p.key].text)
		// The list reaches to the next key of the same mapping, or to the end of
		// the file: comment lines below the last entry belong to it.
		p.from, p.to = p.key+1, len(lines)
		if next := nextKey(root, key); next >= 0 {
			p.to = next
		}
	} else if len(root.Content) > 0 {
		// At the end of the file, as a key beside the ones that it has.
		p.blockInd = indentOf(lines[root.Content[0].Line-1].text)
		// A blank line in front of the new key would become part of a block scalar
		// that ends the file.
		last := root.Content[len(root.Content)-1]
		p.blockOpen = last.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0
	}
	p.spans, err = p.listSpans(value)
	if err != nil {
		return nil, err
	}
	if !p.areaIsEntries() {
		return nil, unsafe("the mods list has a line that is no entry of it")
	}
	return p, nil
}

// areaIsEntries says whether every line of the list area is blank, a comment, or a
// line of one of its entries: a line that the parse puts nowhere else cannot be
// kept in place by an edit.
func (p *parsed) areaIsEntries() bool {
	inEntry := make([]bool, len(p.lines))
	for _, s := range p.spans {
		for i := max(s.first, 0); i <= s.last && i < len(inEntry); i++ {
			inEntry[i] = true
		}
	}
	for i := p.from; i < p.to && i < len(p.lines); i++ {
		t := p.lines[i].text
		if blank(t) || isComment(t) || inEntry[i] {
			continue
		}
		return false
	}
	return true
}

// plainLines refuses a file whose lines an edit cannot keep: not UTF-8, a byte order
// mark or a line separator that yaml counts and this splitter does not, and a
// document that ends in the middle of the file. It returns the lines of the file.
func plainLines(file []byte) (string, []line, error) {
	if utf16BOM(file) {
		// Not a text file that an edit can work on line by line.
		return "", nil, unsafe("the file is not UTF-8")
	}
	// yaml drops one byte order mark at the start and counts a later one as text,
	// which would shift the lines of the file under the parser's.
	body := file
	if bytes.HasPrefix(body, []byte(bomPrefix)) {
		body = body[len(bomPrefix):]
	}
	if bytes.Contains(body, []byte(bomPrefix)) {
		return "", nil, unsafe("the file has a byte order mark in the middle")
	}
	// yaml counts NEL, LS and PS as line breaks as well, so a line of this file would
	// not be a line of yaml's.
	for _, sep := range []string{"\u0085", "\u2028", "\u2029"} {
		if strings.Contains(string(file), sep) {
			return "", nil, unsafe("the file has a line separator that is no line break")
		}
	}
	bom, lines := splitLines(file)
	for _, l := range lines {
		if strings.HasPrefix(l.text, "...") && (l.text == "..." || strings.HasPrefix(l.text[3:], " ") || strings.HasPrefix(l.text[3:], "\t")) {
			// A key below the end of the document would be in no document at all.
			return "", nil, unsafe("the file ends its document in the middle of the file")
		}
	}
	return bom, lines, nil
}

// utf16BOM says whether a file starts with the byte order mark of UTF-16 or
// UTF-32, which yaml would read but no line of it can be edited.
func utf16BOM(file []byte) bool {
	for _, b := range [][]byte{{0xfe, 0xff}, {0xff, 0xfe}, {0x00, 0x00, 0xfe, 0xff}, {0xff, 0xfe, 0x00, 0x00}} {
		if bytes.HasPrefix(file, b) {
			return true
		}
	}
	return false
}

// document parses the one YAML document of a file; the root is nil for a file
// without content.
func document(file []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(file))
	var doc yaml.Node
	switch err := dec.Decode(&doc); {
	case errors.Is(err, io.EOF):
		return nil, nil
	case err != nil:
		return nil, unsafe("the file is not valid YAML (" + err.Error() + ")")
	}
	var second yaml.Node
	switch err := dec.Decode(&second); {
	case err == nil && second.Kind != 0:
		return nil, unsafe("the file holds more than one YAML document")
	case err != nil && !errors.Is(err, io.EOF):
		return nil, unsafe("the file is not valid YAML (" + err.Error() + ")")
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return doc.Content[0], nil
}

// scalarKeys says whether every key of every mapping in the document is a name.
func scalarKeys(n *yaml.Node) bool {
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Kind != yaml.ScalarNode {
				return false
			}
		}
	}
	for _, c := range n.Content {
		if !scalarKeys(c) {
			return false
		}
	}
	return true
}

// dupKey is the first key that a mapping of the document has twice.
func dupKey(n *yaml.Node) (string, bool) {
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				continue
			}
			if seen[k.Value] {
				return k.Value, true
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if dup, ok := dupKey(c); ok {
			return dup, true
		}
	}
	return "", false
}

// nextKey is the line of the key that follows key in the mapping m, -1 if key is
// the last one.
func nextKey(m, key *yaml.Node) int {
	if m == nil {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i] == key && i+3 < len(m.Content) {
			return m.Content[i+2].Line - 1
		}
	}
	return -1
}

// listSpans is every entry of the list, on and off, in the order of the file: the
// ones that YAML reads, and the comment lines in the list area that are an entry
// once their # is gone.
func (p *parsed) listSpans(value *yaml.Node) ([]span, error) {
	var spans []span
	if value != nil {
		if err := noAnchor(value); err != nil {
			return nil, err
		}
		switch {
		case value.Kind == yaml.ScalarNode && value.Tag == "!!null":
			// A list may go below a key that holds nothing but a comment.
			if value.Line != p.key+1 || !bareKey(p.lines[p.key].text) {
				return nil, unsafe("the mods key holds a value that is no list")
			}
		case value.Kind == yaml.SequenceNode:
			if value.Style&yaml.FlowStyle != 0 {
				if len(value.Content) > 0 {
					return nil, unsafe("the mods list is written in one line")
				}
				// An empty list is fine where the whole of it is on the key line.
				if _, ok := cutEmptyFlow(keyRest(p.lines[p.key].text)); !ok {
					return nil, unsafe("the mods list is written in flow style over several lines")
				}
			}
			for k, n := range value.Content {
				// An entry ends where the next one starts.
				limit := p.to
				if k+1 < len(value.Content) {
					limit = value.Content[k+1].Line - 1
				}
				e, last, ok := p.entryRun(n.Line-1, limit, false, nil)
				// The lines of the entry have to be all of it: a key that the parse
				// puts on a line the run does not take would stay behind on its own.
				if !ok || lastLine(n)-1 > last {
					return nil, unsafe("an entry of the mods list cannot be read")
				}
				e.On = true
				spans = append(spans, span{first: n.Line - 1, last: last, entry: e})
			}
		default:
			return nil, unsafe("mods is neither a list nor empty")
		}
	}
	spans = append(spans, p.commentSpans(spans)...)
	slices.SortFunc(spans, func(a, b span) int { return a.first - b.first })
	return spans, nil
}

// commentSpans reads the switched-off entries: a run of comment lines in the list
// area that is one entry once its # is gone. A comment line inside an entry that is
// on belongs to that entry, and a comment line that is no part of an entry stays a
// comment of its own.
func (p *parsed) commentSpans(active []span) []span {
	inEntry := make([]bool, len(p.lines))
	for _, s := range active {
		for i := max(s.first, 0); i <= s.last && i < len(inEntry); i++ {
			inEntry[i] = true
		}
	}
	var off []span
	for i := p.from; i < p.to; i++ {
		if inEntry[i] || !isComment(p.lines[i].text) {
			continue
		}
		e, last, ok := p.entryRun(i, p.to, true, inEntry)
		if !ok {
			continue
		}
		off = append(off, span{first: i, last: last, entry: e})
		i = last
	}
	return off
}

// entryRun finds the lines from from on that one entry covers: as many as its
// syntax needs, and a line that the parse puts into the entry, but never the line
// of the entry below it. off says that the run is comment lines; inEntry marks the
// lines that an entry that is on covers.
func (p *parsed) entryRun(from, limit int, off bool, inEntry []bool) (Entry, int, bool) {
	var entry Entry
	last := -1
	for j := from; j < limit && j < from+maxEntryLines; j++ {
		if inEntry != nil && inEntry[j] {
			break
		}
		e, n, ok := readEntry(p.lines[from:j+1], off)
		if !ok {
			continue
		}
		// The run is the entry when the parse ends on its last line. A longer run
		// that the parse only takes as a whole is the entry too (a flow mapping over
		// several lines); a longer run that reads as this entry alone ends at it.
		if n == j-from+1 || last < 0 {
			entry, last = e, j
		}
	}
	return entry, last, last >= 0
}

// readEntry reads a run of lines as one entry and the line its content ends on; with
// off, the # of every line of a switched-off entry is taken away first.
func readEntry(ls []line, off bool) (Entry, int, bool) {
	first, last := ls[0].text, ls[len(ls)-1].text
	if off {
		first, last = stripHash(first), stripHash(last)
	}
	if blank(first) || blank(last) {
		// A line that is nothing but its # is a comment of its own: it is neither the
		// first nor the last line of an entry.
		return Entry{}, 0, false
	}
	var b strings.Builder
	for _, l := range ls {
		t := l.text
		if off {
			t = stripHash(t)
		}
		b.WriteString(t)
		b.WriteString(lf)
	}
	root, err := document([]byte(b.String()))
	if err != nil || root == nil || root.Kind != yaml.SequenceNode || len(root.Content) != 1 {
		return Entry{}, 0, false
	}
	n := root.Content[0]
	if n.Line != 1 {
		return Entry{}, 0, false
	}
	e, err := nodeEntry(n)
	if err != nil {
		return Entry{}, 0, false
	}
	return e, lastLine(n), true
}

// nodeEntry reads one entry of the list and the comment at its end.
func nodeEntry(n *yaml.Node) (Entry, error) {
	if n.Kind != yaml.MappingNode {
		return Entry{}, unsafe("an entry of the mods list is not a mapping")
	}
	// An entry holds the keys that site reads, each with a single value. Anything
	// else could also be a key that swallows the line of another entry.
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || !slices.Contains(modKeys, k.Value) {
			return Entry{}, unsafe("an entry of the mods list has a key that site does not read")
		}
		if v.Kind != yaml.ScalarNode {
			return Entry{}, unsafe("an entry of the mods list has a value that is not one value")
		}
	}
	var ref site.ModRef
	if err := n.Decode(&ref); err != nil {
		return Entry{}, unsafe("an entry of the mods list cannot be read (" + err.Error() + ")")
	}
	if ref.ID == 0 && ref.Local == "" {
		return Entry{}, unsafe("an entry of the mods list has neither id nor local")
	}
	return Entry{Ref: ref, Note: noteAt(n, lastLine(n))}, nil
}

// modKeys are the keys of an entry, as site.ModRef reads them.
var modKeys = []string{"id", "local", "server", "debug_client"}

// noAnchor refuses anchors and aliases: an edit cannot move them safely.
func noAnchor(n *yaml.Node) error {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return unsafe("the mods list has an anchor or an alias")
	}
	for _, c := range n.Content {
		if err := noAnchor(c); err != nil {
			return err
		}
	}
	return nil
}

// lastLine is the last line of a node and of everything below it.
func lastLine(n *yaml.Node) int {
	last := n.Line
	for _, c := range n.Content {
		last = max(last, lastLine(c))
	}
	return last
}

// noteAt is the comment at the end of the entry on the line last, without its #.
func noteAt(n *yaml.Node, last int) string {
	var note string
	var walk func(*yaml.Node)
	walk = func(n *yaml.Node) {
		if note == "" && n.Line == last && n.LineComment != "" {
			note = n.LineComment
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(strings.TrimPrefix(note, "#"))
}

// entries is the list as the file shows it, with N assigned.
func (p *parsed) entries() []Entry {
	if len(p.spans) == 0 {
		return nil
	}
	es := make([]Entry, 0, len(p.spans))
	for _, s := range p.spans {
		es = append(es, s.entry)
	}
	renumber(es)
	return es
}

// renumber sets N: which entry of its own mod this is, in the order of the file.
func renumber(es []Entry) {
	seen := make(map[string]int, len(es))
	for i := range es {
		k := es[i].Ref.Key()
		es[i].N = seen[k]
		seen[k]++
	}
}

// editLines writes one edit as lines. It returns the files to take in the order
// they are wanted: switching an entry on without an active entry to line up with
// can land in two columns, and the check says which one the file takes.
func editLines(file []byte, e Edit) ([][]byte, error) {
	p, err := parse(file)
	if err != nil {
		return nil, err
	}
	es := p.entries()
	i, err := target(es, e)
	if err != nil {
		return nil, err
	}
	switch e.Action {
	case ModAdd:
		ref, err := addRef(e)
		if err != nil {
			return nil, err
		}
		return p.add(ref, title(e.Title), i)
	case ModRemove:
		return p.remove(es, i), nil
	case ModOff, ModOn:
		return p.toggle(es, i, e.Action == ModOn), nil
	default: // mod_move, its place is checked by target
		return p.move(i, e.To), nil
	}
}

// add writes the new entry behind the last entry that is on, in front of the
// switched-off ones below it, or makes a list where the file has none.
func (p *parsed) add(ref site.ModRef, note string, at int) ([][]byte, error) {
	ls := slices.Clone(p.lines)
	if p.key < 0 {
		if p.blockOpen {
			// A key behind a block scalar would join the string or chomp its end.
			return nil, unsafe("the file ends with a block scalar, so no key fits behind it")
		}
		return [][]byte{p.finish(p.appendBlock(ls, ref, note))}, nil
	}
	pos := p.from
	if at > 0 {
		pos = p.spans[at-1].last + 1
	}
	entry := line{text: strings.Repeat(" ", p.dashColumn()) + flowEntry(ref, note), eol: p.eol()}
	ls = slices.Insert(ls, pos, entry)
	ls[p.key].text = keyLineText(ls[p.key].text, false)
	return [][]byte{p.finish(ls)}, nil
}

// appendBlock puts a new mods block at the end of the file, with a blank line in
// front of it where the file takes one.
func (p *parsed) appendBlock(ls []line, ref site.ModRef, note string) []line {
	pos, indent := len(ls), p.blockInd
	if pos > 0 && !blank(ls[pos-1].text) {
		ls = slices.Insert(ls, pos, line{eol: p.eol()})
		pos++
	}
	return slices.Insert(ls, pos,
		line{text: strings.Repeat(" ", indent) + "mods:", eol: p.eol()},
		line{text: strings.Repeat(" ", indent+2) + flowEntry(ref, note), eol: p.eol()})
}

// remove deletes the lines of the entry.
func (p *parsed) remove(es []Entry, i int) [][]byte {
	before := activeCount(es)
	s := p.spans[i]
	ls := slices.Delete(slices.Clone(p.lines), s.first, s.last+1)
	after := before
	if s.entry.On {
		after--
	}
	return [][]byte{p.finish(p.fixKey(ls, before, after))}
}

// toggle switches the entry off with a # in column 0 on each of its lines, or on
// again with the dash in the column of the active entries.
func (p *parsed) toggle(es []Entry, i int, on bool) [][]byte {
	s := p.spans[i]
	before := activeCount(es)
	ls := slices.Clone(p.lines)
	if !on {
		for k := s.first; k <= s.last; k++ {
			ls[k].text = "#" + ls[k].text
		}
		return [][]byte{p.finish(p.fixKey(ls, before, before-1))}
	}
	for k := s.first; k <= s.last; k++ {
		ls[k].text = stripHash(ls[k].text)
	}
	ls = p.fixKey(ls, before, before+1)
	cur := indentOf(ls[s.first].text)
	if col := p.activeDashColumn(i); col >= 0 {
		return [][]byte{p.finish(shifted(ls, s, col))}
	}
	// Without an active entry the dash keeps the column it has now, if the file
	// takes that, and gets two spaces if not; the check picks the one that holds.
	out := [][]byte{p.finish(ls)}
	if cur != 2 {
		out = append(out, p.finish(shifted(ls, s, 2)))
	}
	return out
}

// move puts the lines of the entry in front of the entry at place to, or behind
// it. The comment lines between entries stay where they are.
func (p *parsed) move(i, to int) [][]byte {
	if to == i {
		return [][]byte{p.finish(slices.Clone(p.lines))}
	}
	s, t := p.spans[i], p.spans[to]
	block := slices.Clone(p.lines[s.first : s.last+1])
	ls := slices.Delete(slices.Clone(p.lines), s.first, s.last+1)
	pos := t.first
	if to > i {
		pos = t.last + 1 - len(block)
	}
	return [][]byte{p.finish(slices.Insert(ls, pos, block...))}
}

// fixKey keeps the mods key line right: a list with active entries stands under a
// bare key, and an empty list that lost its last active entry is [] where nothing
// is left below it.
func (p *parsed) fixKey(ls []line, before, after int) []line {
	if p.key < 0 {
		return ls
	}
	switch {
	case after > 0:
		ls[p.key].text = keyLineText(ls[p.key].text, false)
	case before > 0:
		ls[p.key].text = keyLineText(ls[p.key].text, !p.listLeft(ls))
	}
	return ls
}

// listLeft says whether the list area still holds a line that is more than blank.
func (p *parsed) listLeft(ls []line) bool {
	end := p.to + len(ls) - len(p.lines)
	for i := p.key + 1; i < end && i < len(ls); i++ {
		if !blank(ls[i].text) {
			return true
		}
	}
	return false
}

// activeDashColumn is the column of the first entry that is on, other than i; -1
// without one.
func (p *parsed) activeDashColumn(i int) int {
	for k, s := range p.spans {
		if k != i && s.entry.On {
			return indentOf(p.lines[s.first].text)
		}
	}
	return -1
}

// dashColumn is the column where a new entry goes: that of the first active entry,
// or, without one, the column a switched-off entry takes once its # is gone, but
// never above the key, where the list still holds.
func (p *parsed) dashColumn() int {
	for _, s := range p.spans {
		if s.entry.On {
			return indentOf(p.lines[s.first].text)
		}
	}
	if len(p.spans) > 0 {
		return max(indentOf(stripHash(p.lines[p.spans[0].first].text)), p.indent)
	}
	return p.indent + 2
}

// activeCount is how many entries of the list are on.
func activeCount(es []Entry) int {
	n := 0
	for _, e := range es {
		if e.On {
			n++
		}
	}
	return n
}

// shifted moves the lines of a span so that its dash stands in column col.
func shifted(ls []line, s span, col int) []line {
	out := slices.Clone(ls)
	delta := col - indentOf(out[s.first].text)
	for k := s.first; k <= s.last; k++ {
		switch {
		case delta > 0:
			out[k].text = strings.Repeat(" ", delta) + out[k].text
		case delta < 0:
			out[k].text = trimLeadingSpaces(out[k].text, -delta)
		}
	}
	return out
}

// finish keeps the endings of the file: the last line has a terminator exactly when
// the file had one, and it is the one the file uses.
func (p *parsed) finish(ls []line) []byte {
	if len(ls) > 0 {
		// A line that was the last one and got a neighbour needs a terminator now.
		for i := 0; i < len(ls)-1; i++ {
			if ls[i].eol == "" {
				ls[i].eol = p.eol()
			}
		}
		switch last := len(ls) - 1; {
		case !p.trailingNL() && ls[last].text != "":
			// An empty last line is nothing but its break, so it keeps it.
			ls[last].eol = ""
		case ls[last].eol == "":
			ls[last].eol = p.eol()
		}
	}
	return joinLines(p.bom, ls)
}

// trailingNL says whether the file ends with a line terminator; a new file does.
func (p *parsed) trailingNL() bool {
	if len(p.lines) == 0 {
		return true
	}
	return p.lines[len(p.lines)-1].eol != ""
}

// eol is the line terminator that the file uses.
func (p *parsed) eol() string {
	for _, l := range p.lines {
		if l.eol != "" {
			return l.eol
		}
	}
	return lf
}

// splitLines splits a file into its lines and the byte order mark in front of it.
// A break is \r\n, \r or \n, as in YAML, and each line keeps its own.
func splitLines(file []byte) (string, []line) {
	bom := ""
	if b := string(file); strings.HasPrefix(b, bomPrefix) {
		bom, file = bomPrefix, file[len(bomPrefix):]
	}
	var ls []line
	for len(file) > 0 {
		i := bytes.IndexAny(file, "\r\n")
		if i < 0 {
			ls = append(ls, line{text: string(file)})
			break
		}
		switch {
		case file[i] == '\n':
			ls, file = append(ls, line{text: string(file[:i]), eol: lf}), file[i+1:]
		case i+1 < len(file) && file[i+1] == '\n':
			ls, file = append(ls, line{text: string(file[:i]), eol: crlf}), file[i+2:]
		default:
			ls, file = append(ls, line{text: string(file[:i]), eol: "\r"}), file[i+1:]
		}
	}
	return bom, ls
}

// joinLines is the file again, with the byte order mark in front of it.
func joinLines(bom string, ls []line) []byte {
	var b bytes.Buffer
	b.WriteString(bom)
	for _, l := range ls {
		b.WriteString(l.text)
		b.WriteString(l.eol)
	}
	return b.Bytes()
}

// indentOf is the column of the first character that is not a space.
func indentOf(s string) int {
	i := 0
	for i < len(s) && s[i] == ' ' {
		i++
	}
	return i
}

// blank says whether a line holds nothing but space.
func blank(s string) bool {
	return strings.TrimSpace(s) == ""
}

// isComment says whether a line is a comment, indented or not.
func isComment(s string) bool {
	return strings.HasPrefix(strings.TrimLeft(s, " "), "#")
}

// separator says whether a line holds nothing that belongs to a key: no key, no value.
func separator(s string) bool {
	return blank(s) || isComment(s)
}

// stripHash takes the first # of a comment line away; the rest of the line stays.
func stripHash(s string) string {
	i := strings.IndexByte(s, '#')
	if i < 0 {
		return s
	}
	return s[:i] + s[i+1:]
}

// trimLeadingSpaces takes at most n spaces from the front of a line.
func trimLeadingSpaces(s string, n int) string {
	i := 0
	for i < n && i < len(s) && s[i] == ' ' {
		i++
	}
	return s[i:]
}

// bareKey says whether a key line holds nothing but a comment.
func bareKey(text string) bool {
	rest := keyRest(text)
	return rest == "" || strings.HasPrefix(rest, "#")
}

// keyRest is what a key line holds behind its colon.
func keyRest(text string) string {
	i := strings.IndexByte(text, ':')
	if i < 0 {
		return ""
	}
	return strings.TrimLeft(text[i+1:], " ")
}

// cutEmptyFlow cuts an empty list in one line, [] or [ ], from the front of s.
func cutEmptyFlow(s string) (string, bool) {
	if !strings.HasPrefix(s, "[") {
		return s, false
	}
	j := strings.IndexByte(s, ']')
	if j < 0 || !blank(s[1:j]) {
		return s, false
	}
	return s[j+1:], true
}

// keyLineText gives the mods key line the empty list or takes it away, and changes
// nothing else of the line: the comment and the spaces around it stay as the owner
// wrote them.
func keyLineText(text string, flow bool) string {
	i := strings.IndexByte(text, ':')
	if i < 0 {
		return text
	}
	rest := keyRest(text)
	_, has := cutEmptyFlow(rest)
	switch {
	case flow && has:
		return text
	case flow:
		return text[:i+1] + " []" + text[i+1:]
	case !has:
		return text
	}
	// Take the [] away with one space behind it, and no other part of the line.
	at := len(text) - len(rest)
	end := at + strings.IndexByte(rest, ']') + 1
	if end < len(text) && text[end] == ' ' {
		end++
	}
	return strings.TrimRight(text[:at]+text[end:], " ")
}

// keyHead is the key of a key line with its colon, without the spaces before them.
func keyHead(text string) string {
	i := strings.IndexByte(text, ':')
	if i < 0 {
		return ""
	}
	return strings.TrimRight(text[:i+1], " ")
}

// flowEntry writes an entry as one line with the comment at its end.
func flowEntry(ref site.ModRef, note string) string {
	var b strings.Builder
	b.WriteString("- {")
	if ref.Local != "" {
		b.WriteString("local: " + ref.Local)
	} else {
		b.WriteString("id: " + strconv.FormatUint(ref.ID, 10))
	}
	if ref.Server {
		b.WriteString(", server: true")
	}
	b.WriteString("}")
	if note != "" {
		b.WriteString("  # " + note)
	}
	return b.String()
}

// mappingKey is the key and the value of name in the mapping m, and how often the
// key is there.
func mappingKey(m *yaml.Node, name string) (*yaml.Node, *yaml.Node, int) {
	var key, value *yaml.Node
	n := 0
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil, 0
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Kind == yaml.ScalarNode && m.Content[i].Value == name {
			key, value = m.Content[i], m.Content[i+1]
			n++
		}
	}
	return key, value, n
}
