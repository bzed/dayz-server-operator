// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Keeps what the pages say about the restarts of the servers up to date. The server renders the texts; the parts
// of a page with data-live are fetched again on a timer, and the line of the instance bar also when the stream
// of the page says that the state of the restarts changed. This script counts the minutes in between.
(function () {
  'use strict';

  // ---- the minutes ----
  //
  // The clock is that of the host of dzo web, so that a wrong clock of the browser does not change the minutes.
  // minutes, until and since write as those of restarts.go, and short as span of facts.go.
  var ahead = 0;
  function now() { return Date.now() - ahead; }
  function setClock(at) { if (!isNaN(at)) { ahead = Date.now() - at; } }

  function minutes(n) {
    var h = Math.floor(n / 60), m = n % 60;
    return h ? h + ' h' + (m ? ' ' + m + ' min' : '') : m + ' min';
  }
  function short(ms) {
    var s = Math.floor(ms / 1000), m = Math.floor(s / 60) % 60, h = Math.floor(s / 3600) % 24, d = Math.floor(s / 86400);
    return s < 60 ? '<1m' : d ? d + 'd ' + h + 'h' : h ? h + 'h ' + m + 'm' : m + 'm';
  }
  function until(ms, el) {
    if (ms <= 0) { return 'now'; }
    return 'in ' + (el.hasAttribute('data-short') ? short(ms) : minutes(Math.ceil(ms / 60000)));
  }
  function write(el, text) { if (el.textContent !== text) { el.textContent = text; } }

  function draw() {
    var at = now();
    document.querySelectorAll('[data-until]').forEach(function (el) {
      write(el, until(Date.parse(el.getAttribute('data-until')) - at, el));
    });
    document.querySelectorAll('[data-since]').forEach(function (el) {
      var n = Math.floor((at - Date.parse(el.getAttribute('data-since'))) / 60000);
      write(el, n < 1 ? '' : ', since ' + minutes(n));
    });
    document.querySelectorAll('.cd').forEach(function (el) {
      var begin = Date.parse(el.getAttribute('data-begin')), down = Date.parse(el.getAttribute('data-down'));
      var part = Math.min(1, Math.max(0, (at - begin) / (down - begin)));
      el.querySelector('.cd-done').style.width = (100 * part).toFixed(1) + '%';
    });
  }

  // The times are those of the host of the server; the tooltip has the time of the browser.
  function titles() {
    document.querySelectorAll('.rtext[datetime], .rhist time').forEach(function (el) {
      var d = new Date(el.getAttribute('datetime'));
      if (!isNaN(d)) { el.title = 'Your time: ' + d.toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }); }
    });
  }

  // ---- the parts that are fetched again ----

  var bar = document.getElementById('restartbar');
  var streamDown = false;
  function live(e) {
    var el = e.detail.elt;
    return el && el.hasAttribute && el.hasAttribute('data-live') ? el : null;
  }
  function mark(el) { el.classList.toggle('stale', !!el.dzoFailed || (el === bar && streamDown)); }
  function changed() { htmx.trigger(document.body, 'dzo:restart'); }

  // Nobody looks at a hidden page. It is fetched at once when it shows again.
  document.addEventListener('htmx:beforeRequest', function (e) {
    if (live(e) && document.hidden) { e.preventDefault(); }
  });
  // An answer that is the same as the last one changes nothing on the page. After an error the page keeps what it
  // shows, marked as not current.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var el = live(e);
    if (!el || e.detail.target !== el || e.detail.xhr.status !== 200) { return; }
    setClock(Date.parse(e.detail.xhr.getResponseHeader('Date')));
    var same = el.dzoShown === e.detail.serverResponse;
    el.dzoShown = e.detail.serverResponse;
    if (same) { e.detail.shouldSwap = false; return; }
    el.dzoOpen = Array.prototype.map.call(el.querySelectorAll('details[open][id]'), function (d) { return d.id; });
  });
  document.addEventListener('htmx:afterSwap', function (e) {
    var el = live(e);
    if (!el) { return; }
    (el.dzoOpen || []).forEach(function (id) {
      var d = document.getElementById(id);
      if (d) { d.open = true; }
    });
    draw();
    titles();
    if (el !== bar) { changed(); } // the bar of the same page says the same
  });
  document.addEventListener('htmx:afterRequest', function (e) {
    var el = live(e);
    if (el) { el.dzoFailed = !e.detail.successful; mark(el); }
  });

  // ---- the stream of a page ----

  var last = null;
  function status(e) {
    var s = JSON.parse(e.data) || {};
    var seen = JSON.stringify([s.restart || null, s.next_restart || null]);
    if (seen !== last) { last = seen; changed(); }
  }
  function streamIs(down) {
    streamDown = down;
    if (bar) { mark(bar); }
  }

  // dzoStream opens the event stream of a page and calls on[kind] for its events, and on.open and on.error. The
  // browser connects again by itself after a break, but not after an answer that is an error, as while dzo serve
  // restarts.
  window.dzoStream = function (url, on) {
    var src = new EventSource(url);
    src.addEventListener('status', status);
    src.addEventListener('open', function () { streamIs(false); });
    src.addEventListener('error', function () {
      streamIs(true);
      if (src.readyState === EventSource.CLOSED) { setTimeout(function () { window.dzoStream(url, on); }, 5000); }
    });
    Object.keys(on).forEach(function (kind) { src.addEventListener(kind, on[kind]); });
  };

  setClock(Date.parse(document.body.getAttribute('data-now')));
  draw();
  titles();
  setInterval(draw, 1000);
})();
