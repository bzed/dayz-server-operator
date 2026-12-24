// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
)

// pick chooses the option of a select the way a person does: the value changes and the page gets a change event.
func (b *browser) pick(t *testing.T, sel, value string) {
	t.Helper()
	b.run(t, chromedp.Evaluate(`(function(){var s=document.querySelector(`+jsString(sel)+`);s.value=`+jsString(value)+`;
		s.dispatchEvent(new Event('change',{bubbles:true}));})()`, nil))
}

// attr is the attribute of the first element that matches sel.
func (b *browser) attr(sel, name string) string {
	var v string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(document.querySelector(`+jsString(sel)+`)||document.body).getAttribute(`+jsString(name)+`)||""`, &v))
	return v
}

// look is the opacity and the cursor of the first element that matches sel, which tell a disabled button apart.
func (b *browser) look(sel string) string {
	var v string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(function(){var s=getComputedStyle(document.querySelector(`+jsString(sel)+`));return s.opacity+' '+s.cursor;})()`, &v))
	return v
}

// The group button stays disabled until another option is picked; its confirm names the old and the new group;
// picking the original option again disables it.
func TestE2EGroupFormDisabledUntilChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleOperator)
	useRealAssets(t, e.assets)
	defer e.answerCommands(true, "moved")()
	affSync(t, e, allAffFeatures)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")), chromedp.WaitVisible(`#player-`+affAlice+` button[data-rowpanel]`))
	b.clickUntil(t, `#player-`+affAlice+` button[data-rowpanel]`, func() bool { return b.count("tr.rowpanel") == 1 })

	form := `.playerpanel form[hx-post$="/group"]`
	sel, btn := form+` select[name=group_id]`, form+` button[data-affil-submit]`
	require.True(t, b.disabled(btn), "disabled when the panel opens")
	require.Equal(t, "0.5 not-allowed", b.look(btn), "a disabled button looks disabled")

	b.pick(t, sel, "-1")
	require.False(t, b.disabled(btn), "another option enables it")
	require.Equal(t, "1 pointer", b.look(btn), "an enabled button looks like one")
	require.Equal(t, "Move Alice from Wolves to No group?", b.attr(form, "hx-confirm"))

	b.pick(t, sel, "7")
	require.True(t, b.disabled(btn), "the original option disables it again")

	// A dismissed confirm sends nothing; an accepted one sends the choice with the expect of the render.
	b.pick(t, sel, "-1")
	b.dialogs <- false
	b.clickUntil(t, btn, func() bool { return len(b.dialogs) == 0 })
	require.Never(t, func() bool { return e.commandsOf(admin.KindPlayerGroupSet) > 0 }, 300*time.Millisecond, 20*time.Millisecond)
	b.dialogs <- true
	b.clickUntil(t, btn, func() bool { return len(b.dialogs) == 0 })
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindPlayerGroupSet) == 1 }, 10*time.Second, 50*time.Millisecond)
	cmd := e.commands()[0]
	require.Equal(t, -1, cmd.GroupID)
	require.Equal(t, "7", cmd.Expect)
}

// The Join select of the panel posts to the member endpoint of the territory it names, and not before one is
// chosen.
func TestE2EJoinTerritoryPicksTheEndpoint(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleOperator)
	useRealAssets(t, e.assets)
	defer e.answerCommands(true, "added")()
	affSync(t, e, append([]string{"base_actions"}, allAffFeatures...))
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")), chromedp.WaitVisible(`#player-`+affAlice+` button[data-rowpanel]`))
	b.clickUntil(t, `#player-`+affAlice+` button[data-rowpanel]`, func() bool { return b.count("tr.rowpanel") == 1 })

	form := `.playerpanel form[data-flagpick]`
	btn := form + ` button[data-flagpick-submit]`
	require.True(t, b.disabled(btn))
	b.pick(t, form+` select`, affHome)
	require.False(t, b.disabled(btn))
	require.Equal(t, "Add Alice as a member of Home?", b.attr(form, "hx-confirm"))
	b.dialogs <- true
	b.clickUntil(t, btn, func() bool { return len(b.dialogs) == 0 })
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindTerritoryMemberAdd) == 1 }, 10*time.Second, 50*time.Millisecond)
	require.Equal(t, affHome, e.commands()[0].Flag)
}
