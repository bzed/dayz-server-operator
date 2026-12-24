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
  // The header Date has full seconds: a small difference is no other clock, and would move the minutes to and fro.
  function setClock(at) { if (Math.abs(Date.now() - at - ahead) > 2000) { ahead = Date.now() - at; } }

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
  // A page that asks by itself says so: that is no use of the session. It does not wait long either.
  document.addEventListener('htmx:configRequest', function (e) {
    if (!live(e) && !e.detail.elt.hasAttribute('data-poll')) { return; }
    e.detail.headers['X-Dzo-Poll'] = '1';
    e.detail.timeout = 15000; // dzo web itself waits for 10 s
  });

  // patch makes the children of el those of want and touches only what differs. So the focus, a selected text, an
  // open list and the text in a form survive a refresh. It reports whether it changed anything.
  function patch(el, want) {
    var at = el.firstChild, did = false;
    function drop() { var next = at.nextSibling; at.remove(); at = next; did = true; }
    Array.prototype.forEach.call(want.childNodes, function (n) {
      var same = null;
      if (n.id) { // what stands before it is gone
        for (same = at; same && same.id !== n.id; same = same.nextSibling) { }
        while (same && at !== same) { drop(); }
      }
      if (at && at.nodeName === n.nodeName && (at.id || '') === (n.id || '')) {
        did = update(at, n) || did;
        at = at.nextSibling;
        return;
      }
      n = document.importNode(n, true);
      el.insertBefore(n, at);
      if (n.nodeType === Node.ELEMENT_NODE) { htmx.process(n); }
      did = true;
    });
    while (at) { drop(); }
    return did;
  }
  function update(el, want) {
    var did = false;
    if (el.nodeType !== Node.ELEMENT_NODE) {
      if (el.nodeValue === want.nodeValue) { return false; }
      el.nodeValue = want.nodeValue;
      return true;
    }
    Array.prototype.forEach.call(want.attributes, function (a) {
      if (el.getAttribute(a.name) !== a.value && !own(el, a.name)) { el.setAttribute(a.name, a.value); did = true; }
    });
    Array.prototype.slice.call(el.attributes).forEach(function (a) {
      if (!want.hasAttribute(a.name) && !own(el, a.name)) { el.removeAttribute(a.name); did = true; }
    });
    // draw writes the minutes
    return el.hasAttribute('data-until') || el.hasAttribute('data-since') ? did : patch(el, want) || did;
  }
  // own reports whether an attribute is set by this script or by the reader, and not by the server.
  function own(el, name) {
    return name === 'open' || (name === 'title' && el.hasAttribute('datetime')) || (name === 'style' && el.classList.contains('cd-done'));
  }

  // After an error the page keeps what it shows, marked as not current.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var el = live(e);
    if (!el || e.detail.target !== el || e.detail.xhr.status !== 200) { return; }
    e.detail.shouldSwap = false;
    setClock(Date.parse(e.detail.xhr.getResponseHeader('Date')));
    var t = document.createElement('template');
    t.innerHTML = e.detail.serverResponse;
    var did = patch(el, t.content);
    draw();
    titles();
    if (did && el !== bar) { changed(); } // the bar of the same page says the same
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
  // restarts or after the end of the session. Then this does it, after a while that gets longer, and only while
  // somebody looks.
  var first = 5000, wait = first;
  function whenShown(run) {
    if (!document.hidden) { run(); return; }
    document.addEventListener('visibilitychange', function shown() {
      if (document.hidden) { return; }
      document.removeEventListener('visibilitychange', shown);
      run();
    });
  }
  window.dzoStream = function (url, on) {
    var src = new EventSource(url);
    src.addEventListener('status', status);
    src.addEventListener('open', function () { wait = first; streamIs(false); });
    src.addEventListener('error', function () {
      streamIs(true);
      if (src.readyState !== EventSource.CLOSED) { return; }
      setTimeout(whenShown, wait, function () { window.dzoStream(url, on); });
      wait = Math.min(2 * wait, 60000);
    });
    Object.keys(on).forEach(function (kind) { src.addEventListener(kind, on[kind]); });
  };

  setClock(Date.parse(document.body.getAttribute('data-now')));
  draw();
  titles();
  setInterval(draw, 1000);
})();
