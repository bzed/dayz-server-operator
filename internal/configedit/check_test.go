// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// TestCheck feeds the net a result that is wrong in every way that matters: it
// must refuse each of them, and it must accept the right one.
func TestCheck(t *testing.T) {
	t.Parallel()

	const in = "name: livonia\n" + modsFile
	want := []Entry{
		{Ref: site.ModRef{ID: 1559212036}, Note: "Community Framework"},
		{Ref: site.ModRef{ID: 3346291656}, Note: "Early Winter"},
		{Ref: site.ModRef{ID: 3846711709, Server: true}, On: true, Note: "LivoniaWinterOverhaul"},
	}
	const good = "name: livonia\n" +
		"mods:\n" +
		"#  - {id: 1559212036}  # Community Framework\n" +
		"#  - {id: 3346291656}  # Early Winter\n" +
		"  # winter maps, only one of them\n" +
		"  - {id: 3846711709, server: true}  # LivoniaWinterOverhaul\n\nupdates:\n"

	t.Run("the wanted result passes", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, check([]byte(in), []byte(good), want))
	})

	for _, c := range []struct {
		name string
		next string
	}{{
		name: "another key changed",
		next: strings.Replace(good, "name: livonia", "name: chernarus", 1),
	}, {
		name: "another key lost",
		next: strings.Replace(good, "name: livonia\n", "", 1),
	}, {
		name: "the entry not switched off, as wanted",
		next: strings.Replace(good, "#  - {id: 1559212036}", "  - {id: 1559212036}", 1),
	}, {
		name: "a switched off entry switched on",
		next: strings.Replace(good, "#  - {id: 3346291656}", "  - {id: 3346291656}", 1),
	}, {
		name: "the comment that is no entry lost",
		next: strings.Replace(good, "  # winter maps, only one of them\n", "", 1),
	}, {
		name: "a blank line added",
		next: strings.Replace(good, "\nupdates:", "\n\nupdates:", 1),
	}, {
		name: "a blank line lost",
		next: strings.Replace(good, "\n\nupdates:", "\nupdates:", 1),
	}, {
		name: "the note of an entry changed",
		next: strings.Replace(good, "# Community Framework", "# Community", 1),
	}, {
		name: "the key line with another space, without a list on it",
		next: strings.Replace(good, "mods:", "mods: ", 1),
	}, {
		name: "the mods key renamed",
		next: strings.Replace(good, "mods:", "modz:", 1),
	}, {
		name: "not YAML at all",
		next: "mods: [\n",
	}, {
		name: "a key added at the end",
		next: good + "restarts:\n",
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			var unsafeErr *UnsafeError
			require.ErrorAs(t, check([]byte(in), []byte(c.next), want), &unsafeErr)
		})
	}
}
