// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/log"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// The browser tests run against the JavaScript a dzo installation serves: the htmx, Leaflet and Fork
// Awesome compiled into the binary, not the stubs of newEnv.
const (
	e2eChromeEnv = "DZO_E2E_CHROME"
	e2eAssetsEnv = "DZO_E2E_ASSETS"
)

// useRealAssets empties dst, the assets directory of a web server, so the built-in htmx and Leaflet are
// served. With $DZO_E2E_ASSETS set, its htmx, Leaflet and Fork Awesome are copied into dst instead and
// override the built-in files, for a run against another version.
func useRealAssets(t *testing.T, dst string) {
	t.Helper()
	src := os.Getenv(e2eAssetsEnv)
	if src == "" {
		require.NoError(t, os.RemoveAll(dst))
		require.NoError(t, os.MkdirAll(dst, 0o750))
		return
	}
	files := []string{"htmx/htmx.min.js", "leaflet/leaflet.js", "leaflet/leaflet.css", "fork-awesome/css/fork-awesome.css"}
	for _, glob := range []string{"leaflet/images/*", "fork-awesome/fonts/*"} {
		matches, err := filepath.Glob(filepath.Join(src, glob))
		require.NoError(t, err)
		for _, m := range matches {
			rel, err := filepath.Rel(src, m)
			require.NoError(t, err)
			files = append(files, rel)
		}
	}
	for _, f := range files {
		from := filepath.Join(src, f)
		require.FileExists(t, from, "%s lacks %s; point %s at a directory with it or unset it for the built-in files", src, f, e2eAssetsEnv)
		in, err := os.Open(from) //nolint:gosec // a path of the test environment
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dst, filepath.Dir(f)), 0o750))
		out, err := os.Create(filepath.Join(dst, f)) //nolint:gosec // under the test's temp directory
		require.NoError(t, err)
		_, err = io.Copy(out, in)
		require.NoError(t, err)
		require.NoError(t, in.Close())
		require.NoError(t, out.Close())
	}
}

// Every test has its own server and its own browser, so the tests run beside each other, as many as make e2e allows
// (-parallel). Most of their time goes to waiting for the polls of the pages.

// browser is one headless Chrome with its own profile directory. Everything that goes wrong in the page,
// a JavaScript exception, a console error or a CSP report, fails the test when it ends.
type browser struct {
	ctx     context.Context
	dialogs chan<- bool // the answer for the next window.confirm: true accepts
	pointer [2]float64  // where the pointer is between press and release, in viewport coordinates
	// expect makes a problem that contains text an expected one, for a test that breaks a connection on purpose.
	expect func(text string)
}

func newBrowser(t *testing.T) *browser {
	t.Helper()
	return newBrowserWithin(t, time.Minute) // others run beside it
}

// newBrowserWithin is newBrowser with another budget for the whole test: the live tier waits for a real
// server and for htmx polling.
func newBrowserWithin(t *testing.T, budget time.Duration) *browser {
	t.Helper()
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	profile := filepath.Join(t.TempDir(), "profile")
	opts = append(opts, chromedp.UserDataDir(profile))
	// Chrome's helper processes outlive the main one; their own process group lets the cleanup stop them all.
	opts = append(opts, chromedp.ModifyCmdFunc(func(cmd *exec.Cmd) {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Setpgid = true
	}))
	if p := os.Getenv(e2eChromeEnv); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	timeout, cancelTimeout := context.WithTimeout(t.Context(), budget)
	alloc, cancelAlloc := chromedp.NewExecAllocator(timeout, opts...)
	ctx, _ := chromedp.NewContext(alloc, chromedp.WithErrorf(t.Logf)) //nolint:govet // stopped by chromedp.Cancel below, which also waits for the browser
	// Cleanups run last in, first out: the problem report below runs before the browser is stopped.
	var pgid int
	t.Cleanup(func() {
		// Cancel waits for the main process; the helpers are stopped with their process group.
		_ = chromedp.Cancel(ctx)
		if pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		cancelAlloc()
		cancelTimeout()
		// Chrome's helper processes can still hold files for a moment; t.TempDir's own removal does not retry.
		require.Eventually(t, func() bool { return os.RemoveAll(profile) == nil }, 10*time.Second, 50*time.Millisecond)
	})

	var mu sync.Mutex
	var problems, expected []string
	report := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		msg := fmt.Sprintf(format, args...)
		for _, e := range expected {
			if strings.Contains(msg, e) {
				return
			}
		}
		problems = append(problems, msg)
	}
	answers := make(chan bool, 8)
	chromedp.ListenTarget(ctx, func(ev any) {
		switch ev := ev.(type) {
		case *runtime.EventExceptionThrown:
			report("exception: %s", ev.ExceptionDetails.Error())
		case *runtime.EventConsoleAPICalled:
			if ev.Type != runtime.APITypeError {
				return
			}
			var parts []string
			for _, a := range ev.Args {
				parts = append(parts, strings.Trim(string(a.Value), `"`))
			}
			report("console.error: %s", strings.Join(parts, " "))
		case *log.EventEntryAdded:
			if ev.Entry.Level == log.LevelError {
				report("%s: %s %s", ev.Entry.Source, ev.Entry.Text, ev.Entry.URL)
			}
		case *cdppage.EventJavascriptDialogOpening:
			accept := false
			select {
			case accept = <-answers:
			default:
				report("unexpected dialog: %s", ev.Message)
			}
			// The listener must not block the browser's event loop: answer from a goroutine.
			go func() {
				_ = chromedp.Run(ctx, cdppage.HandleJavaScriptDialog(accept))
			}()
		}
	})
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		require.Empty(t, problems, "the browser reported problems:\n%s", strings.Join(problems, "\n"))
	})

	if err := chromedp.Run(ctx, log.Enable(), runtime.Enable()); err != nil {
		require.NoError(t, err, "Chrome/Chromium did not start (is one installed, with its sandbox? set %s for another binary)", e2eChromeEnv)
	}
	if c := chromedp.FromContext(ctx); c != nil && c.Browser != nil && c.Browser.Process() != nil {
		pgid = c.Browser.Process().Pid
	}
	return &browser{ctx: ctx, dialogs: answers, expect: func(text string) {
		mu.Lock()
		defer mu.Unlock()
		expected = append(expected, text)
	}}
}

func (b *browser) run(t *testing.T, actions ...chromedp.Action) {
	t.Helper()
	require.NoError(t, chromedp.Run(b.ctx, actions...))
}

func (e *env) url(path string) string { return e.web.URL + path }

// clickAgain is how long a click has for its effect before it is repeated.
const clickAgain = 2 * time.Second

// clickNow clicks the first element that matches sel, if a user could: it is visible and nothing covers it. htmx
// binds the elements that it swaps in 20 ms later, and has the class htmx-added on them until then. A click before
// that submits a form without htmx, which loads the page again. The look-up and the click are one step in the page,
// because htmx also replaces the panels, and chromedp.Click waits for a node that is gone.
func (b *browser) clickNow(sel string) bool {
	var clicked bool
	// no b.run here: the conditions run in their own goroutine, which must not fail the test
	err := chromedp.Run(b.ctx, chromedp.Evaluate(`(function(){
		var e = document.querySelector(`+jsString(sel)+`);
		if (!e || !e.checkVisibility() || e.closest('.htmx-added')) return false;
		e.scrollIntoView({block: 'nearest', inline: 'nearest', behavior: 'instant'});
		var r = e.getBoundingClientRect(), hit = document.elementFromPoint(r.left+r.width/2, r.top+r.height/2);
		if (!hit || !e.contains(hit)) return false;
		e.focus({preventScroll: true}); // like the mouse
		e.click();
		return true;
	})()`, &clicked, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithUserGesture(true) // a dialog can only refuse the Escape key after one
	}))
	return err == nil && clicked
}

// click waits until sel can be clicked and clicks it once.
func (b *browser) click(t *testing.T, sel string) {
	t.Helper()
	require.Eventually(t, func() bool { return b.clickNow(sel) }, 15*time.Second, 50*time.Millisecond, "%s cannot be clicked", sel)
}

// clickUntil clicks sel until done reports the click's effect.
func (b *browser) clickUntil(t *testing.T, sel string, done func() bool) {
	t.Helper()
	repeatUntil(t, done, func() bool { return b.clickNow(sel) }, "clicking %s had no effect", sel)
}

// repeatUntil clicks until done reports the click's effect; click returns whether it did click. A click whose effect
// only takes its time must not be repeated soon: the second one closes the panel that the first one opens, or sends a
// command twice.
func repeatUntil(t *testing.T, done, click func() bool, msgAndArgs ...any) {
	t.Helper()
	var clicked time.Time
	require.Eventually(t, func() bool {
		if done() {
			return true
		}
		if time.Since(clicked) >= clickAgain && click() {
			clicked = time.Now()
		}
		return false
	}, 20*time.Second, 50*time.Millisecond, msgAndArgs...)
}

// drag presses the left button on the centre of the first element that matches sel, moves through path (pixel
// offsets from the start, in order) in steps interpolated moves per segment and releases. The 16 ms between the
// moves paces the input like a hand; nothing waits for a result with it.
func (b *browser) drag(t *testing.T, sel string, path [][2]float64, steps int) {
	t.Helper()
	b.press(t, sel)
	b.moveBy(t, path, steps)
	b.run(t, chromedp.Sleep(100*time.Millisecond)) // the hand rests a moment: the icon catches up with the pointer
	b.release(t)
}

func (b *browser) press(t *testing.T, sel string) {
	t.Helper()
	var r []float64
	b.run(t, chromedp.Evaluate(`(function(){var r=document.querySelector(`+jsString(sel)+`).getBoundingClientRect();return [r.left+r.width/2,r.top+r.height/2];})()`, &r))
	require.Len(t, r, 2)
	b.pointer = [2]float64{r[0], r[1]}
	b.run(t,
		input.DispatchMouseEvent(input.MouseMoved, r[0], r[1]),
		input.DispatchMouseEvent(input.MousePressed, r[0], r[1]).WithButton(input.Left).WithClickCount(1),
	)
}

func (b *browser) moveBy(t *testing.T, path [][2]float64, steps int) {
	t.Helper()
	for _, d := range path {
		from := b.pointer
		for i := 1; i <= steps; i++ {
			f := float64(i) / float64(steps)
			x, y := from[0]+d[0]*f, from[1]+d[1]*f
			b.run(t, input.DispatchMouseEvent(input.MouseMoved, x, y).WithButton(input.Left).WithButtons(1), chromedp.Sleep(16*time.Millisecond))
		}
		b.pointer = [2]float64{from[0] + d[0], from[1] + d[1]}
	}
}

func (b *browser) release(t *testing.T) {
	t.Helper()
	b.run(t, input.DispatchMouseEvent(input.MouseReleased, b.pointer[0], b.pointer[1]).WithButton(input.Left).WithClickCount(1))
}

// mapZoom sets the zoom of the map without animation and waits until the map is really there. A zoom that
// arrives while another one still animates is dropped (Leaflet returns at once then, before it looks at
// animate:false), so a position computed right after it would belong to the old zoom.
func (b *browser) mapZoom(t *testing.T, z float64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var there bool
		// no b.run here: the condition runs in its own goroutine, which must not fail the test
		err := chromedp.Run(b.ctx, chromedp.Evaluate(fmt.Sprintf(`(function(){
			var m = document.getElementById('map')._dzoMap;
			m.setZoom(%v, {animate: false});
			return m.getZoom() === %v && !document.querySelector('.leaflet-zoom-anim');
		})()`, z, z), &there))
		return err == nil && there
	}, 10*time.Second, 50*time.Millisecond, "the map reaches zoom %v", z)
}
