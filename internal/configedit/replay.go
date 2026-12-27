// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import "slices"

// Replay follows the edits of a save on the list that a page showed: the rows that the page shows
// after them, and the edits that do not fit the list any more. An edit whose entry is gone, that
// would do nothing, or that is no edit of this server goes to left, and the others go on.
func Replay(instance string, was []Entry, edits []Edit) (want []Wanted, left []Edit) {
	cur := slices.Clone(was)
	want = make([]Wanted, len(cur))
	for i, e := range cur {
		want[i] = Wanted{From: i, On: e.On}
	}
	for _, e := range edits {
		if e.Instance != instance {
			left = append(left, e)
			continue
		}
		i, err := target(cur, e)
		if err != nil {
			left = append(left, e)
			continue
		}
		next, err := modelEdit(cur, e)
		if err != nil || slices.Equal(next, cur) {
			left = append(left, e)
			continue
		}
		switch e.Action {
		case ModAdd:
			add := e
			want = slices.Insert(want, i, Wanted{From: -1, On: true, Add: &add})
		case ModRemove:
			want = slices.Delete(want, i, i+1)
		case ModOff, ModOn:
			want[i].On = e.Action == ModOn
		case ModMove:
			moved := want[i]
			want = slices.Delete(want, i, i+1)
			want = slices.Insert(want, e.To, moved)
		}
		cur = next
	}
	return want, left
}
