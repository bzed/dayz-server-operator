// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Wanted is one row of the mods list as a page wants it: an entry that the list had
// (From, the index in was) with the state it should have, or a new entry (Add, then
// From is -1).
type Wanted struct {
	From int
	On   bool
	Add  *Edit
}

// maxMessage is how long a proposed commit message may be, and maxPart how long one
// value or one name in it may be: a longer one would take the room of the other
// changes.
const (
	maxMessage = 200
	maxPart    = 80
)

// Plan is the edits that make the wanted list out of the list was, in the smallest
// number of moves: the rows that are still in their old order keep their place, and
// every other row moves. New rows come in behind the last entry that is on, as
// mod_add writes them, and a move brings them to their place.
func Plan(instance string, was []Entry, want []Wanted) []Edit {
	cur := slices.Clone(was)
	row := make([]int, len(cur)) // the wanted row that an entry of cur is, -1 for none
	for i := range row {
		row[i] = -1
	}
	for k, w := range want {
		if w.From >= 0 && w.From < len(cur) {
			row[w.From] = k
		}
	}
	var edits []Edit

	// The entries that no row keeps go, from the end: N of the others stays right.
	for i := len(cur) - 1; i >= 0; i-- {
		if row[i] >= 0 {
			continue
		}
		edits = append(edits, Edit{Instance: instance, Action: ModRemove, Mod: cur[i].Ref.Key(), N: cur[i].N})
		cur = slices.Delete(cur, i, i+1)
		row = slices.Delete(row, i, i+1)
		renumber(cur)
	}

	// The entries that are switched off, before one is switched on: a mod may not be
	// on in two entries, also not for an instant.
	for pass := 0; pass < 2; pass++ {
		on := pass == 1
		for i := range cur {
			if cur[i].On == want[row[i]].On || want[row[i]].On != on {
				continue
			}
			action := ModOff
			if want[row[i]].On {
				action = ModOn
			}
			edits = append(edits, Edit{Instance: instance, Action: action, Mod: cur[i].Ref.Key(), N: cur[i].N})
			cur[i].On = want[row[i]].On
		}
	}

	// The new rows, behind the last entry that is on.
	for k, w := range want {
		if w.From >= 0 || w.Add == nil {
			continue
		}
		ref, err := addRef(*w.Add)
		if err != nil {
			continue // Plan cannot refuse; the edit it would write is not one
		}
		add := *w.Add
		add.Instance, add.Action, add.N, add.To = instance, ModAdd, 0, 0
		edits = append(edits, add)
		at := 0
		for i := range cur {
			if cur[i].On {
				at = i + 1
			}
		}
		cur = slices.Insert(cur, at, Entry{Ref: ref, On: true, Note: title(w.Add.Title)})
		row = slices.Insert(row, at, k)
		renumber(cur)
		if !w.On {
			// mod_add writes an entry that is on: the row goes off behind it.
			edits = append(edits, Edit{Instance: instance, Action: ModOff, Mod: ref.Key(), N: cur[at].N})
			cur[at].On = false
		}
	}

	// The rows outside the longest run that is still in order move into their place.
	pos := make([]int, len(want))
	for i := range want {
		pos[i] = indexOfRow(row, i)
	}
	stays := longestRun(pos)
	for k := range want {
		if stays[k] {
			continue
		}
		i := indexOfRow(row, k)
		if i < 0 {
			continue
		}
		to := 0
		if k > 0 {
			p := indexOfRow(row, k-1)
			if p < 0 {
				continue
			}
			to = p + 1
			if i < p {
				// The deletion of the row moves its neighbour up by one.
				to = p
			}
		}
		moved, movedRow := cur[i], row[i]
		cur = slices.Delete(cur, i, i+1)
		row = slices.Delete(row, i, i+1)
		cur = slices.Insert(cur, to, moved)
		row = slices.Insert(row, to, movedRow)
		renumber(cur)
		if i != to {
			edits = append(edits, Edit{Instance: instance, Action: ModMove, Mod: moved.Ref.Key(), N: moved.N, To: to})
		}
	}
	return edits
}

// indexOfRow is the place in cur of the entry of wanted row k, -1 without one.
func indexOfRow(row []int, k int) int {
	for i, r := range row {
		if r == k {
			return i
		}
	}
	return -1
}

// longestRun marks the rows of a longest run of pos that is in increasing order: the
// rows that need no move.
func longestRun(pos []int) []bool {
	n := len(pos)
	best := make([]int, n) // the length of the longest run that ends at this row
	from := make([]int, n) // the row before it in that run
	out := make([]bool, n)
	for i := range pos {
		if pos[i] < 0 {
			continue // a row that the list does not have cannot stay
		}
		best[i], from[i] = 1, -1
		for j := 0; j < i; j++ {
			if pos[j] >= 0 && pos[j] < pos[i] && best[j]+1 > best[i] {
				best[i], from[i] = best[j]+1, j
			}
		}
	}
	end := -1
	for i := range pos {
		if best[i] > 0 && (end < 0 || best[i] > best[end]) {
			end = i
		}
	}
	for i := end; i >= 0; i = from[i] {
		out[i] = true
		if from[i] < 0 {
			break
		}
	}
	return out
}

// Message is one line for the commit message of a save: what changed on which
// server, at most 200 characters, the rest counted. title names a mod; a name that
// it does not know is the key of the mod.
func Message(edits []Edit, title func(instance, mod string) string) string {
	type group struct {
		name    string
		phrases []string
	}
	var groups []*group
	byName := map[string]*group{}
	for _, e := range edits {
		g, ok := byName[e.Instance]
		if !ok {
			g = &group{name: e.Instance}
			byName[e.Instance] = g
			groups = append(groups, g)
		}
		g.phrases = append(g.phrases, phraseOf(e, title))
	}
	type item struct {
		group  int
		phrase string
	}
	var flat []item
	for gi, g := range groups {
		for _, p := range g.phrases {
			flat = append(flat, item{group: gi, phrase: p})
		}
	}
	render := func(n int) string {
		var b strings.Builder
		used := make([]bool, len(groups))
		for _, it := range flat[:n] {
			g := groups[it.group]
			if !used[it.group] {
				if b.Len() > 0 {
					b.WriteString("; ")
				}
				name := g.name
				if name == "" {
					name = "site defaults"
				}
				b.WriteString(clean(name) + ": ")
				used[it.group] = true
			} else {
				b.WriteString(", ")
			}
			b.WriteString(it.phrase)
		}
		return b.String()
	}
	out := render(len(flat))
	if len(out) <= maxMessage {
		return out
	}
	for n := len(flat) - 1; n > 0; n-- {
		more := len(flat) - n
		s := render(n) + " … and " + strconv.Itoa(more) + moreWord(more)
		if len(s) <= maxMessage {
			return s
		}
	}
	return "… and " + strconv.Itoa(len(flat)) + moreWord(len(flat))
}

// moreWord is the word behind a count of changes.
func moreWord(n int) string {
	if n == 1 {
		return " more change"
	}
	return " more changes"
}

// phraseOf is one change as a commit message says it.
func phraseOf(e Edit, title func(instance, mod string) string) string {
	if e.isSetting() {
		name := e.Setting
		if name == "" {
			name = quietHours
		}
		name = settingName(name)
		switch e.Action {
		case QuietOff:
			return name + " off"
		case QuietOn:
			return name + " on"
		case Reset:
			return name + " to the default"
		}
		f, ok := fieldOf(e.Setting)
		if !ok {
			return "set " + e.Setting
		}
		return "set " + name + " to " + cut(messageValue(f, e.Value), maxPart)
	}
	name := title(e.Instance, e.Mod)
	if name == "" {
		name = e.Mod
	}
	name = cut(clean(name), maxPart)
	switch e.Action {
	case ModAdd:
		return "add " + name
	case ModRemove:
		return "remove " + name
	case ModOff:
		return "switch off " + name
	case ModOn:
		return "switch on " + name
	case ModMove:
		return "move " + name
	}
	return clean(string(e.Action)) + " " + name
}

// messageValue is a value as a commit message shows it.
func messageValue(f Field, raw json.RawMessage) string {
	v, err := parseValue(f, raw)
	if err != nil {
		return clean(string(raw))
	}
	switch f.Kind {
	case KindTimes, KindRanges:
		ls, _ := v.([]string)
		if len(ls) == 0 {
			return "none"
		}
		return strings.Join(ls, ", ")
	case KindBool:
		if v == true {
			return "on"
		}
		return "off"
	case KindText:
		s, _ := v.(string)
		if s == "" {
			return `""`
		}
		return clean(s)
	case KindDuration:
		d, _ := v.(time.Duration)
		return durationText(d)
	}
	return fmt.Sprintf("%v", v)
}

// cut keeps a value or a name that a commit message shows short enough: the first
// max-1 characters and an ellipsis.
func cut(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// clean drops what a commit message cannot show, so that it stays one line.
func clean(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// DiffLine is one line of a review: Op "-" for a line that the change takes away,
// "+" for one that it writes.
type DiffLine struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

// maxDiffCells bounds the table of the line comparison: the files of a site are a few
// thousand lines long, and a change that large is shown as a whole.
const maxDiffCells = 4 << 20

// Lines is the lines that old and new do not share, in the order of the file. The
// common beginning and end are cut first, so a small change in a long file stays
// cheap.
func Lines(old, new []byte) []DiffLine {
	_, ao := splitLines(old)
	_, an := splitLines(new)
	a, b := textsOf(ao), textsOf(an)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	ea, eb := len(a), len(b)
	for ea > p && eb > p && a[ea-1] == b[eb-1] {
		ea--
		eb--
	}
	return diffMiddle(a[p:ea], b[p:eb])
}

// textsOf is the text of every line.
func textsOf(ls []line) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.text
	}
	return out
}

// diffMiddle is the difference of two runs of lines by their longest common
// subsequence: the lines that old has and new not, then the ones that new has.
func diffMiddle(a, b []string) []DiffLine {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	if len(a)*len(b) > maxDiffCells {
		out := make([]DiffLine, 0, len(a)+len(b))
		for _, s := range a {
			out = append(out, DiffLine{Op: "-", Text: s})
		}
		for _, s := range b {
			out = append(out, DiffLine{Op: "+", Text: s})
		}
		return out
	}
	w := len(b) + 1
	lcs := make([]int32, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				continue
			}
			lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
		}
	}
	var out []DiffLine
	var gone, come []string
	flush := func() {
		for _, s := range gone {
			out = append(out, DiffLine{Op: "-", Text: s})
		}
		for _, s := range come {
			out = append(out, DiffLine{Op: "+", Text: s})
		}
		gone, come = nil, nil
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			flush()
			i++
			j++
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			gone = append(gone, a[i])
			i++
		default:
			come = append(come, b[j])
			j++
		}
	}
	gone = append(gone, a[i:]...)
	come = append(come, b[j:]...)
	flush()
	return out
}
