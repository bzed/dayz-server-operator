// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Action panels of the player and vehicle tables open as a row under the one they belong to. The
// tables reload by polling, which would throw an open panel away, so the polling waits while one is open
// or on its way.
(function () {
  'use strict';
  function panelBusy() {
    return document.querySelector('.rowpanel, td.who.open, [data-rowpanel].htmx-request');
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var el = e.detail.elt;
    if (el.hasAttribute('data-poll') && panelBusy()) {
      e.preventDefault();
    } else if (el.hasAttribute('data-rowpanel')) {
      document.querySelectorAll('.rowpanel').forEach(function (r) { r.remove(); });
    }
  });
  // A poll that was already on its way when a panel was asked for cannot be stopped any more; its answer
  // would replace the table and take the panel, or the row it is going to open under, with it. The answer is
  // dropped instead, and the next poll brings the table up to date once the panel is closed.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var el = e.detail.target;
    if (el.hasAttribute && el.hasAttribute('data-poll') && panelBusy()) {
      e.detail.shouldSwap = false;
    }
  });
  // An action took the row away that its panel belongs to (the cover of an uncovered vehicle): the panel closes, so
  // that it does not hold the poll back, and the list is asked for at once.
  document.addEventListener('dzo:gone', function (e) {
    var host = e.target.closest && e.target.closest('[data-poll]');
    var row = e.target.closest && e.target.closest('.rowpanel');
    if (row) { row.remove(); }
    if (host) { htmx.trigger(host, 'dzo:refresh'); }
  });
  // Forms that reset (data-reset) or close their dialog (data-close-dialog) once the request went through. The
  // CSP has no 'unsafe-eval', which htmx's hx-on needs to compile its handler, so the page says it with attributes.
  document.addEventListener('htmx:afterRequest', function (e) {
    var form = e.detail.elt;
    if (!e.detail.successful || !form.matches || !form.matches('form')) { return; }
    if (form.hasAttribute('data-reset')) { form.reset(); }
    if (form.hasAttribute('data-close-dialog')) { form.closest('dialog').close(); }
  });
  // The instance switcher in the header closes on a click outside of it and on Escape.
  document.addEventListener('click', function (e) {
    document.querySelectorAll('details.switch[open]').forEach(function (d) { if (!d.contains(e.target)) { d.open = false; } });
  });
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') { return; }
    document.querySelectorAll('details.switch[open]').forEach(function (d) { d.open = false; d.querySelector('summary').focus(); });
  });
  // The Expansion notification type is asked for only with the Expansion way.
  document.addEventListener('change', function (e) {
    if (!e.target.hasAttribute('data-msgstyle')) { return; }
    var type = e.target.parentNode.querySelector('[data-msgtype]');
    if (type) { type.hidden = e.target.value !== 'expansion'; }
  });
  // The connection info over a name shows on hover and focus, and on a tap of its i button (touch
  // screens have no hover). It is placed under the name with fixed positioning, so that the scrolling
  // table does not clip it.
  function placePop(cell) {
    var pop = cell.querySelector('.pop');
    if (!pop) return;
    var r = cell.getBoundingClientRect();
    pop.style.left = Math.max(8, Math.min(r.left, window.innerWidth - pop.offsetWidth - 8)) + 'px';
    pop.style.top = (r.bottom + 2) + 'px';
  }
  document.addEventListener('mouseover', function (e) {
    var c = e.target.closest && e.target.closest('td.who');
    if (c) placePop(c);
  });
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-info]');
    var open = document.querySelector('td.who.open');
    if (open && (!b || b.closest('td.who') !== open)) {
      open.classList.remove('open');
      open.querySelector('[data-info]').setAttribute('aria-expanded', 'false');
    }
    if (!b) return;
    var cell = b.closest('td.who');
    var on = cell.classList.toggle('open');
    b.setAttribute('aria-expanded', on ? 'true' : 'false');
    if (on) {
      if (!cell.querySelector('.pop').childElementCount) htmx.trigger(cell, 'focusin');
      placePop(cell);
    }
  });
  document.addEventListener('keydown', function (e) {
    var open = e.key === 'Escape' && document.querySelector('td.who.open');
    if (open) open.classList.remove('open');
  });
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-close]');
    if (b) {
      var row = b.closest('.rowpanel');
      if (row) row.remove();
    }
  });

  // The arm step of unlock and unregister key: "Keep locked" / "Keep the key" closes the box again and puts
  // the focus back on its summary, so the keyboard stays where the hand left it.
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-disarm]');
    if (!b) return;
    var d = b.closest('details');
    if (d) {
      d.open = false;
      var s = d.querySelector('summary');
      if (s) s.focus();
    }
  });

  // Buttons that open or close a <dialog> (data-dialog="<id>", data-dialog-close). The dialog is modal,
  // so the page behind it cannot be used and Esc closes it.
  document.addEventListener('click', function (e) {
    var open = e.target.closest('[data-dialog]');
    if (open) {
      var d = document.getElementById(open.getAttribute('data-dialog'));
      if (d && d.showModal) d.showModal();
      return;
    }
    var close = e.target.closest('[data-dialog-close]');
    if (close) close.closest('dialog').close();
  });

  // The destroy of a base is confirmed by typing the name of the base (or the id of a flag without a
  // territory) exactly: the submit of the dialog (data-confirm-submit) stays disabled until the field
  // (data-confirm-name) matches it. The API and the mod check the same text again.
  function confirmMatch(el) {
    var form = el.closest('form');
    var submit = form && form.querySelector('[data-confirm-submit]');
    if (submit) submit.disabled = el.value !== el.getAttribute('data-confirm-name');
  }
  document.addEventListener('input', function (e) {
    var el = e.target;
    if (el.hasAttribute && el.hasAttribute('data-confirm-name')) confirmMatch(el);
  });

  // Affiliation forms (data-affil) change a group, a faction or a territory owner. Nothing may change by
  // accident: the submit (data-affil-submit) stays disabled until the select (data-affil-select) differs from
  // the option the page rendered (the one marked selected), and the confirm of the form says "from X to Y"
  // with the label of that option and of the chosen one. The hidden expect field keeps the value of the
  // render, which the server and the game check again.
  function affilState(form) {
    var sel = form.querySelector('[data-affil-select]');
    var submit = form.querySelector('[data-affil-submit]');
    if (!sel || !submit) { return; }
    var orig = null;
    for (var i = 0; i < sel.options.length; i++) { if (sel.options[i].defaultSelected) { orig = sel.options[i]; } }
    var now = sel.options[sel.selectedIndex];
    var changed = !!now && !!orig && now.value !== orig.value && now.value !== '';
    submit.disabled = !changed;
    if (changed) {
      form.setAttribute('hx-confirm', form.getAttribute('data-affil-what') + ' from ' + orig.textContent + ' to ' + now.textContent + '?');
    }
  }
  document.addEventListener('change', function (e) {
    var form = e.target.closest && e.target.closest('form[data-affil]');
    if (form && e.target.hasAttribute('data-affil-select')) { affilState(form); }
  });
  // The Add select of the territories of a player: each option names the member endpoint of its territory,
  // which the request takes as its path. With no territory chosen the request does not go out.
  document.addEventListener('htmx:configRequest', function (e) {
    var form = e.detail.elt;
    if (!form.matches || !form.matches('form[data-flagpick]')) { return; }
    var sel = form.querySelector('[data-flagpick-select]');
    var opt = sel && sel.options[sel.selectedIndex];
    if (!opt || !opt.getAttribute('data-action')) { e.preventDefault(); return; }
    e.detail.path = opt.getAttribute('data-action');
  });
  document.addEventListener('change', function (e) {
    var form = e.target.closest && e.target.closest('form[data-flagpick]');
    if (!form || !e.target.hasAttribute('data-flagpick-select')) { return; }
    var opt = e.target.options[e.target.selectedIndex];
    var submit = form.querySelector('[data-flagpick-submit]');
    if (submit) { submit.disabled = !opt || !opt.getAttribute('data-action'); }
    if (opt && opt.getAttribute('data-action')) {
      form.setAttribute('hx-confirm', form.getAttribute('data-flagpick-what') + ' ' + opt.textContent + '?');
    }
  });

  // A preset button (data-set="max" data-for="quantity") fills the form field of that name.
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-set]');
    var f = b && b.closest('form');
    var inp = f && f.elements[b.getAttribute('data-for')];
    if (inp) inp.value = b.getAttribute('data-set');
  });

  // A link to #player-<steamid> (from the events page) or #vehicle-<id> (from the map) lands on that
  // row: once the table has loaded, the row is scrolled into view and highlighted for a few seconds (or
  // until a click); for a player who is not online, and for a vehicle the list no longer reports, a note
  // says so. A vehicle link also opens the actions of its row, as a click on its Actions button would.
  // The tables are replaced on every poll, so this runs once per hash, not per poll.
  var jumpKinds = [
    { prefix: '#player-', host: '[data-poll][hx-get$="/players"]', note: 'player-note', missing: 'This player is not online.', open: false },
    { prefix: '#vehicle-', host: '[data-poll][hx-get$="/vehicles"]', note: 'vehicle-note', missing: 'This vehicle is no longer reported.', open: true }
  ];
  var jumped = null;
  function jumpToRow() {
    var h = location.hash;
    if (h === jumped) { return; }
    var kind = null;
    for (var i = 0; i < jumpKinds.length; i++) {
      if (h.indexOf(jumpKinds[i].prefix) === 0) { kind = jumpKinds[i]; break; }
    }
    if (!kind) { return; }
    var note = document.getElementById(kind.note);
    if (!note || !document.querySelector(kind.host + ' > *')) { return; }
    jumped = h;
    // The id goes through getElementById, not a selector: ids hold dots, which a selector reads as a
    // class. A hash that does not decode names no row, like an id that is not in the list.
    var id = null;
    try { id = decodeURIComponent(h.slice(1)); } catch (e) { id = null; }
    var row = id && document.getElementById(id);
    note.hidden = !!row;
    note.textContent = row ? '' : kind.missing;
    if (!row || row.tagName !== 'TR') { return; }
    row.scrollIntoView({block: 'center'});
    if (kind.open) {
      // The click opens the panel; it comes before the highlight, because any click clears the highlight.
      var btn = row.querySelector('[data-rowpanel]');
      if (btn) { btn.click(); }
    }
    row.classList.add('hl');
    setTimeout(function () { row.classList.remove('hl'); }, 5000);
  }
  document.addEventListener('click', function () {
    document.querySelectorAll('tr.hl').forEach(function (r) { r.classList.remove('hl'); });
  });
  document.addEventListener('htmx:afterSettle', jumpToRow);
  window.addEventListener('hashchange', jumpToRow);

  // Clicking a header sorts the table by that column. The tables are replaced on every poll, so the
  // chosen column and direction are kept per table and applied again after each swap.
  var sorts = {};
  // The key names a table within its poll: the hx-get of the polling element, the table's
  // data-sort-key behind it. One poll can hold more than one table (the live and the stored vehicle
  // tables), and they sort apart. Not the index of the table: the live table is missing when no
  // vehicle is in the world.
  function key(table) {
    var host = table.closest('[data-poll]');
    return host ? host.getAttribute('hx-get') + '|' + (table.getAttribute('data-sort-key') || '') : '';
  }
  // The sort key of a cell is its data-sort attribute when it has one (a timestamp, a bare name), else its
  // trimmed text. A column sorts as numbers (parseFloat, no number sorts first) when its header says
  // data-sort="num", else as text. Columns without data-sort on the header cannot be sorted.
  // Until a header is clicked a table is sorted by the columns in its data-sort-default (column
  // indexes, most significant first); without one, by the first column, the name. A clicked column
  // goes first and the defaults break its ties.
  function defaults(table) {
    var d = table.getAttribute('data-sort-default');
    return d ? d.split(',').map(Number) : [0];
  }
  function current(table) {
    return sorts[key(table)] || {cols: defaults(table), dir: 1};
  }
  function cell(row, i) {
    var c = row.cells[i];
    if (!c) return '';
    return c.hasAttribute('data-sort') ? c.getAttribute('data-sort') : c.textContent.trim();
  }
  function compare(a, b, col, num) {
    var x = cell(a, col), y = cell(b, col);
    if (!num) return x.localeCompare(y, undefined, {sensitivity: 'base', numeric: true});
    var nx = parseFloat(x), ny = parseFloat(y);
    if (isNaN(nx)) nx = -Infinity;
    if (isNaN(ny)) ny = -Infinity;
    return nx === ny ? 0 : (nx < ny ? -1 : 1);
  }
  function applySort(table) {
    var st = current(table);
    var ths = table.querySelectorAll('thead th');
    ths.forEach(function (th, i) {
      th.setAttribute('aria-sort', st.cols[0] === i ? (st.dir > 0 ? 'ascending' : 'descending') : 'none');
    });
    var body = table.tBodies[0];
    var rows = Array.prototype.slice.call(body.rows).filter(function (r) { return !r.classList.contains('rowpanel'); });
    rows.sort(function (a, b) {
      for (var i = 0; i < st.cols.length; i++) {
        var col = st.cols[i];
        var r = compare(a, b, col, ths[col].getAttribute('data-sort') === 'num');
        if (r !== 0) return r * (i === 0 ? st.dir : 1);
      }
      return 0;
    });
    rows.forEach(function (r) { body.appendChild(r); });
  }
  document.addEventListener('click', function (e) {
    var th = e.target.closest('th[data-sort]');
    if (!th) return;
    var table = th.closest('table');
    var col = th.cellIndex, cur = current(table);
    sorts[key(table)] = {
      cols: [col].concat(defaults(table).filter(function (c) { return c !== col; })),
      dir: cur.cols[0] === col ? -cur.dir : 1
    };
    document.querySelectorAll('.rowpanel').forEach(function (r) { r.remove(); });
    applySort(table);
  });
  document.addEventListener('htmx:afterSettle', function (e) {
    var tables = e.target.querySelectorAll && e.target.querySelectorAll('table');
    if (tables) tables.forEach(applySort);
  });
})();
