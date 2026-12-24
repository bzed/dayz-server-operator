// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// gate holds the next request whose path ends in suffix, once it is armed, until the test lets it go.
type gate struct {
	suffix  string
	armed   atomic.Bool
	held    chan struct{}
	release chan struct{}
}

func newGate(suffix string) *gate {
	return &gate{suffix: suffix, held: make(chan struct{}), release: make(chan struct{})}
}

func (g *gate) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, g.suffix) && g.armed.CompareAndSwap(true, false) {
			close(g.held)
			select {
			case <-g.release:
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (g *gate) waitHeld(t *testing.T) {
	t.Helper()
	select {
	case <-g.held:
	case <-time.After(15 * time.Second):
		require.Fail(t, "the request did not arrive", "no request for %s", g.suffix)
	}
}

// A poll of the player table that is already on its way cannot be stopped. Its answer must not take away a
// panel, neither one that is open nor one that is still loading.
func TestE2EPollOnItsWayKeepsThePanel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		pollFirst bool
	}{
		{name: "the panel is open"},
		{name: "the panel is loading", pollFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, api.RoleAdmin)
			useRealAssets(t, e.assets)
			poll, panel := newGate("/players"), newGate("/panel")
			e.web.Config.Handler = poll.wrap(panel.wrap(e.web.Config.Handler))
			b := newBrowser(t)
			b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")), chromedp.WaitVisible(`button[data-rowpanel]`),
				chromedp.Evaluate(`document.addEventListener('htmx:afterRequest', function (ev) {
					if (ev.detail.elt.matches('[data-poll][hx-get$="/players"]')) { window.polled = true; }
				});void 0`, nil))

			poll.armed.Store(true)
			poll.waitHeld(t)
			// what the held poll answers with, so that a swap of it shows
			e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{
				{SteamID: "7656", Name: "<b>alice</b>", Alive: true, X: 1, Z: 2},
				{SteamID: "7657", Name: "bob", Alive: true, X: 3, Z: 4},
			}})
			panel.armed.Store(true)
			b.run(t, chromedp.Click(`button[data-rowpanel]`, chromedp.ByQuery))
			panel.waitHeld(t)
			answerPoll := func() {
				close(poll.release)
				require.Eventually(t, func() bool {
					var done bool
					_ = chromedp.Run(b.ctx, chromedp.Evaluate(`window.polled === true`, &done))
					return done
				}, 10*time.Second, 50*time.Millisecond, "the poll is answered")
			}
			if tc.pollFirst {
				answerPoll()
				close(panel.release)
			} else {
				close(panel.release)
				require.Eventually(t, func() bool { return b.count("tr.rowpanel") == 1 }, 10*time.Second, 50*time.Millisecond)
				answerPoll()
			}
			require.Eventually(t, func() bool { return b.count("tr.rowpanel") == 1 }, 10*time.Second, 50*time.Millisecond, "the panel is there")
			require.Equal(t, 1, b.count("td.who"), "the table was not replaced under the panel")
		})
	}
}
