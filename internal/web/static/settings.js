// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// The Settings tab of a server: the mods of its list. The state of the page is the form itself, so this script
// only moves the rows, writes the field of a row, counts the changes against what the page rendered, and asks
// before the page goes. Nothing here fetches the list again: nothing may replace the form while somebody edits.
// A title comes from Steam, from anybody: it is set as text, never as markup.
(function () {
  'use strict';

  var form = document.querySelector('.setform');
  if (!form) { return; }
  form.classList.add('live'); // the controls of a row are shown for the script

  var list = form.querySelector('.mods');
  var bar = form.querySelector('.setbar');
  var count = bar && bar.querySelector('.setcount');
  var status = form.querySelector('.sr');
  var dialog = document.getElementById('addmod');
  var found = dialog && dialog.querySelector('.found');
  var tpl = document.getElementById('newmod');
  var backend = form.getAttribute('action').split('/b/')[1].split('/')[0];
  var fetchBtn = document.querySelector('[data-fetch]'); // the save of the changes that the servers lack
  var saveState = document.getElementById('savestate');
  var discarding = false; // a reload that the person asked for asks nothing
  var saving = false; // a save that was sent is not a change that the page would lose: it is the commit

  function rows() {
    return list ? Array.prototype.slice.call(list.children) : [];
  }

  // newList is the list of rows of a server that has no mod yet: the page says so instead of an empty list.
  function newList() {
    if (list) { return list; }
    list = document.createElement('ol');
    list.className = 'mods edit';
    list.setAttribute('role', 'list');
    var empty = form.querySelector('.empty');
    if (empty) { form.replaceChild(list, empty); } else { form.appendChild(list); }
    return list;
  }

  function moving() { // the rows that a move passes over: those that are not going away
    return rows().filter(function (r) { return !r.classList.contains('going'); });
  }

  // state is what the form says about a row: the place in the list of the page, and whether it is on. A row
  // that the page added carries the JSON of its edit instead.
  function state(row) {
    var field = row.querySelector('input[name=mod]');
    var value = field ? field.value : '';
    var m = /^(\d+):([01])$/.exec(value);
    if (m) { return {from: parseInt(m[1], 10), on: m[2] === '1', add: null, field: field}; }
    var add = null;
    try { add = JSON.parse(value); } catch (e) { add = null; }
    return {from: -1, on: !add || add.on !== false, add: add, field: field};
  }

  function setState(row, on) {
    var st = state(row);
    if (!st.field) { return; }
    if (!st.add) {
      st.field.value = st.from + ':' + (on ? '1' : '0');
      return;
    }
    st.add.on = on;
    st.field.value = JSON.stringify(st.add);
  }

  // was is the row as the page rendered it, and null for a row that was added.
  function was(row) {
    var m = /^(\d+):([01])$/.exec(row.getAttribute('data-was') || '');
    return m ? {from: parseInt(m[1], 10), on: m[2] === '1'} : null;
  }

  // nameOf is the name of a row as the page shows it, and for a mod whose name is its ID the ID itself.
  function nameOf(row) {
    var title = row.querySelector('.title');
    var name = title ? title.textContent.trim() : '';
    if (name) { return name; }
    var link = row.querySelector('.wid');
    return link && link.textContent.trim() || row.getAttribute('data-key') || '';
  }

  function say(text) {
    if (status) { status.textContent = text; }
  }

  // kept is the length of the longest part of the order that the page still has: those rows need no move.
  function kept(order) {
    var best = [], out = 0;
    order.forEach(function (v, i) {
      best[i] = 1;
      for (var j = 0; j < i; j++) {
        if (order[j] < v && best[j] + 1 > best[i]) { best[i] = best[j] + 1; }
      }
      if (best[i] > out) { out = best[i]; }
    });
    return out;
  }

  // changes is how many changes the form has against what the page rendered: the rows that are added, switched
  // off or on, or removed, and those outside the longest part of the order that is still in it.
  function changes() {
    var n = 0, order = [];
    rows().forEach(function (row) {
      if (row.classList.contains('going')) { n++; return; }
      var st = state(row), before = was(row);
      if (!before) { n++; return; }
      if (st.on !== before.on) { n++; }
      order.push(before.from);
    });
    return n + order.length - kept(order);
  }

  // draw writes what follows from the form: how many mods are on and off, the places in the load order count again, the switches show their
  // state, the ends of the list have their button disabled, and the bar says how many changes wait.
  function draw() {
    var place = 0, off = 0;
    rows().forEach(function (row) {
      var st = state(row), going = row.classList.contains('going'), before = was(row);
      var at = row.querySelector('.place');
      if (at) { at.textContent = st.on && !going ? String(++place) : ''; }
      if (!st.on && !going) { off++; }
      row.classList.toggle('on', st.on && !going);
      row.classList.toggle('off', !st.on && !going);
      row.classList.toggle('changed', going || !before || before.on !== st.on);
      var box = row.querySelector('input[role=switch]'), word = row.querySelector('.onoff');
      if (box) { box.checked = st.on; }
      if (word) { word.textContent = st.on ? 'On' : 'Off'; }
    });
    var move = moving();
    move.forEach(function (row, i) {
      var up = row.querySelector('.up'), down = row.querySelector('.down');
      if (up) { up.disabled = i === 0; }
      if (down) { down.disabled = i === move.length - 1; }
    });
    var total = form.querySelector('.modcount');
    if (total && list) { total.textContent = place + ' on' + (off ? ', ' + off + ' off' : ''); }
    var n = countChanges();
    // A save that brings the changes of the repository would bring these changes along: it waits.
    if (fetchBtn) {
      fetchBtn.disabled = n > 0;
      var brings = fetchBtn.parentNode.querySelector('[data-brings]');
      if (brings) { brings.hidden = n === 0; }
    }
  }

  // ---- the rows ----

  function move(row, by) {
    var all = moving(), i = all.indexOf(row) + by;
    if (i < 0 || i >= all.length) { return; }
    list.insertBefore(row, by < 0 ? all[i] : all[i].nextSibling);
    draw();
    keepFocus(row, by);
    said(row);
  }

  // said tells a screen reader where the row is now: the places count again after a move.
  function said(row) {
    var on = rows().filter(function (r) { return !r.classList.contains('going') && state(r).on; });
    var at = on.indexOf(row);
    if (at < 0) { return; }
    say(nameOf(row) + ' is number ' + (at + 1) + ' of ' + on.length);
  }

  // keepFocus stays on the button that was used, or on the other one when that is disabled at the end now.
  function keepFocus(row, by) {
    var b = row.querySelector(by < 0 ? '.up' : '.down');
    if (b && b.disabled) { b = row.querySelector(by < 0 ? '.down' : '.up'); }
    if (b && !b.disabled) { b.focus({preventScroll: true}); }
  }

  function remove(row) {
    if (!was(row)) { // a mod that was added goes at once
      row.parentNode.removeChild(row);
      draw();
      var add = form.querySelector('[data-dialog=addmod]');
      if (add) { add.focus(); }
      say('');
      return;
    }
    row.classList.add('going');
    var field = row.querySelector('input[name=mod]');
    if (field) { field.disabled = true; }
    var gone = document.createElement('span');
    gone.className = 'gone';
    var text = document.createElement('span');
    text.textContent = nameOf(row) + ' will be removed';
    var undo = document.createElement('button');
    undo.type = 'button';
    undo.className = 'quiet';
    undo.setAttribute('data-undo', '');
    undo.textContent = 'Undo';
    gone.appendChild(text);
    gone.appendChild(undo);
    row.appendChild(gone);
    draw();
    undo.focus();
    say(text.textContent);
  }

  function undo(row) {
    row.classList.remove('going');
    var gone = row.querySelector('.gone');
    if (gone) { row.removeChild(gone); }
    var field = row.querySelector('input[name=mod]');
    if (field) { field.disabled = false; }
    draw();
    var bin = row.querySelector('.rm');
    if (bin) { bin.focus({preventScroll: true}); }
    say('');
  }

  form.addEventListener('click', function (e) {
    var b = e.target.closest ? e.target.closest('button') : null;
    if (b && b.hasAttribute('data-undo')) { undo(b.closest('.mod')); return; }
    if (!b || !list || !list.contains(b)) { return; }
    var row = b.closest('.mod');
    if (!row) { return; }
    if (b.classList.contains('up')) { move(row, -1); return; }
    if (b.classList.contains('down')) { move(row, 1); return; }
    if (b.classList.contains('rm')) { remove(row); }
  });

  form.addEventListener('change', function (e) {
    var box = e.target;
    if (!box || box.getAttribute('role') !== 'switch') { return; }
    var row = box.closest('.mod');
    setState(row, box.checked);
    draw();
    say(nameOf(row) + ' is ' + (box.checked ? 'on' : 'off'));
  });

  // The browser never sends this form by itself: the button of the review does, through htmx.
  form.addEventListener('submit', function (e) { e.preventDefault(); });

  // fresh loads the page of the address without its query: the address may name the changes of a save or
  // the save that began, and both are gone with a reload of it.
  function fresh() {
    discarding = true;
    if (window.location.search) {
      window.location.replace(window.location.pathname);
      return;
    }
    window.location.reload();
  }

  var discard = bar && bar.querySelector('.discard');
  if (discard) {
    discard.addEventListener('click', function () { fresh(); });
  }

  window.addEventListener('beforeunload', function (e) {
    if (discarding || saving || changes() + setChanges() === 0) { return; }
    e.preventDefault();
    e.returnValue = '';
  });

  // ---- dragging a row by its grip ----

  var drag = null;
  function motionless() {
    return window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  }

  // place puts the row where the pointer is: before or after the row at this height, and at the end of the list
  // when the pointer is above or below all of them. A row that is going to be removed is passed over.
  function place(y) {
    var row = drag.row, before = null, found = false;
    var others = moving().filter(function (r) { return r !== row; });
    others.some(function (r, i) {
      var b = r.getBoundingClientRect();
      if (y < b.top && i > 0) { return true; } // a row that is going, or the own place
      if (y > b.bottom && i < others.length - 1) { return false; }
      found = true;
      before = y > b.top + b.height / 2 ? r.nextElementSibling : r;
      return true;
    });
    if (!found || before === row || before === row.nextElementSibling) { return; }
    var top = row.getBoundingClientRect().top;
    list.insertBefore(row, before);
    // the row stays under the pointer: what the move did to it is no part of the way of the hand
    drag.y += row.getBoundingClientRect().top - top;
    draw();
  }

  // follow is one frame of a drag. It runs without a move of the pointer too: a hand that rests at the edge of the
  // window goes on scrolling.
  var edge = 40, step = 12;
  function follow() {
    if (!drag) { return; }
    var bottom = bar && !bar.hidden ? bar.getBoundingClientRect().top : window.innerHeight;
    var by = drag.now < edge ? -step : drag.now > bottom - edge ? step : 0;
    if (by && Math.abs(drag.now - drag.from) > 8) {
      var from = window.scrollY;
      window.scrollBy(0, by);
      drag.y -= window.scrollY - from;
    }
    place(drag.now);
    var dy = drag.now - drag.y;
    drag.row.style.transform = dy && !motionless() ? 'translateY(' + dy + 'px)' : '';
    window.requestAnimationFrame(follow);
  }

  function putBack() {
    if (!drag) { return; }
    if (drag.at) { list.insertBefore(drag.row, drag.at); } else { list.appendChild(drag.row); }
  }

  function endDrag() {
    if (!drag) { return; }
    drag.row.classList.remove('dragging');
    drag.row.style.transform = '';
    drag = null;
    draw();
  }

  form.addEventListener('pointerdown', function (e) {
    if (!list) { return; }
    var grip = e.target.closest ? e.target.closest('.grip') : null;
    if (!grip || e.button !== 0 || e.isPrimary === false) { return; }
    var row = grip.closest('.mod');
    if (!row || row.classList.contains('going')) { return; }
    e.preventDefault();
    drag = {row: row, at: row.nextElementSibling, y: e.clientY, from: e.clientY, now: e.clientY, id: e.pointerId};
    row.classList.add('dragging');
    // the list takes the pointer, not the row: a row that is moved in the page would lose it, and the end of a
    // drag outside of the list would be missed
    list.setPointerCapture(e.pointerId);
    window.requestAnimationFrame(follow);
  });

  form.addEventListener('pointermove', function (e) {
    if (drag && e.pointerId === drag.id) { drag.now = e.clientY; }
  });

  form.addEventListener('pointerup', function (e) {
    if (!drag || e.pointerId !== drag.id) { return; }
    var row = drag.row;
    place(e.clientY);
    endDrag();
    said(row);
  });

  form.addEventListener('pointercancel', function (e) {
    if (!drag || e.pointerId !== drag.id) { return; }
    putBack();
    endDrag();
  });

  document.addEventListener('keydown', function (e) {
    if (!drag || e.key !== 'Escape') { return; }
    putBack();
    endDrag();
    e.preventDefault();
  });

  // ---- the state of a save ----

  // A save that ended brings no timer any more. When nothing on the page is unsaved, the page loads itself
  // again, which is where the new list is; with unsaved changes it stays and says what to do.
  document.addEventListener('htmx:afterSwap', function (e) {
    if (!saveState || e.detail.target !== saveState) { return; }
    var end = saveState.querySelector('[data-save-end]');
    if (!end) { return; }
    if (changes() + setChanges() === 0) {
      fresh();
      return;
    }
    end.hidden = false;
  });

  // ---- the review of the changes ----

  // The dialog of a review is filled by htmx, as the form of a restart is: the page behind it keeps the edits,
  // so closing it is no loss. Every text of an answer comes from dzo serve, from git or from Steam, so it is
  // text in the page too.
  var review = document.getElementById('review');
  var ask = bar && bar.querySelector('.review');
  var asked = null; // what opened the dialog, for the focus when it closes

  function nowhere() { return !document.activeElement || document.activeElement === document.body; }

  if (review) {
    // back is the element that the focus goes to when the dialog closes: the button of the form that asked,
    // because a form itself cannot hold it.
    function back(elt) {
      if (!elt) { return null; }
      if (elt.tagName !== 'FORM') { return elt; }
      return elt.querySelector('button:not([disabled])') || null;
    }

    document.addEventListener('htmx:afterSettle', function (e) {
      if (e.detail.target !== review) { return; }
      if (!review.open) {
        asked = back(e.detail.requestConfig.elt);
        review.showModal();
      }
      var field = review.querySelector('.rvform [name=message]');
      var to = field || review.querySelector('[data-dialog-close]') || review;
      to.focus({preventScroll: true});
    });

    review.addEventListener('close', function () {
      review.textContent = '';
      saving = false;
      // A refusal at the field of a setting sends the person there: the dialog said what is wrong with
      // it, and the field is where it is corrected.
      if (marked) { focusField(marked); return; }
      var back = asked && asked.isConnected && !asked.disabled ? asked : ask;
      if (back && back.isConnected && !back.disabled) { back.focus({preventScroll: true}); }
    });

    // htmx sends the forms of the dialog. It has a new answer under control only a moment after the page
    // shows it, and a browser that sends the form by itself meanwhile would leave the page.
    review.addEventListener('submit', function (e) { e.preventDefault(); });

    // A link of a review leads to a page of its own, and the text beside it says what that costs: the page
    // that it loads asks nothing more.
    review.addEventListener('click', function (e) {
      if (e.target.closest && e.target.closest('a[href]')) { discarding = true; }
    });

    // The name of a row in an answer leads to it: the dialog closes and the row has the focus.
    review.addEventListener('click', function (e) {
      var go = e.target.closest ? e.target.closest('[data-goto]') : null;
      if (!go) { return; }
      var row = rowOf(go.getAttribute('data-goto'));
      review.close();
      if (row) { showRow(row); }
    });
  }

  // The button that asks for the review is disabled until the answer: it says what it does meanwhile, and the
  // focus goes back to it, because a disabled button has none.
  if (ask) {
    document.addEventListener('htmx:afterRequest', function (e) {
      if (e.detail.elt === ask && nowhere() && !(review && review.open)) { ask.focus({preventScroll: true}); }
    });
  }

  // A save that began loads the page that the form came from, which says what came of it. Nothing is lost
  // there, so nothing asks before the page goes. A save that was refused is not that: the dialog with its
  // reason stays, and the changes with it, so a leave asks again.
  function aSave(e) {
    var el = e.detail.elt; // the form, or the button that sent it; not the boxes that ask for a review
    if (!el || !el.closest || !el.closest('.rvform')) { return false; }
    return el.tagName === 'FORM' || el.type === 'submit';
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    if (aSave(e)) { saving = true; }
  });
  document.addEventListener('htmx:afterRequest', function (e) {
    if (aSave(e) && !e.detail.successful) { saving = false; }
  });

  // An answer that is an error reaches neither the dialog nor the page: say it where the person looks.
  // asks reports whether a request came from the review, from a save, or from Fetch and apply.
  function asks(el) {
    if (!el || !el.closest) { return false; }
    return el === ask || !!(review && review.contains(el)) || !!el.closest('.fetch');
  }
  document.addEventListener('htmx:responseError', function (e) {
    var el = e.detail.elt;
    if (!asks(el)) { return; }
    var status = e.detail.xhr.status;
    var text = status >= 400 && status < 500 ? 'It was refused. Load the page again.' : 'The configuration cannot be read.';
    var box = review && review.open ? review.querySelector('#re-err') : document.getElementById('flash');
    if (!box) { return; }
    box.textContent = '';
    var p = document.createElement('p');
    p.className = 'flash err';
    p.setAttribute('role', 'alert');
    p.textContent = text;
    box.appendChild(p);
  });

  // ---- the dialog that adds a mod ----

  function reason(text) {
    var box = dialog.querySelector('#add-err');
    if (!box) { return; }
    box.textContent = text || '';
    box.hidden = !text;
  }

  // workshopID is the number in what somebody typed: the ID itself, or a link of the workshop.
  function workshopID(v) {
    var s = (v || '').replace(/\s+/g, '');
    if (/^\d+$/.test(s)) { return s; }
    if (!/^https?:\/\/(www\.)?steamcommunity\.com\//.test(s)) { return ''; }
    var m = /[?&]id=(\d+)/.exec(s);
    return m ? m[1] : '';
  }

  // rowOf is the row of the mod with this key, whether the page rendered it or somebody added it.
  function rowOf(key) {
    var out = null;
    rows().forEach(function (row) {
      var st = state(row);
      if (row.getAttribute('data-key') === key || (st.add && st.add.mod === key)) { out = row; }
    });
    return out;
  }

  // showRow puts the row of a mod that is in the list already before the person: no second entry for it.
  function showRow(row) {
    if (dialog.open) { dialog.close(); }
    row.classList.add('hl');
    row.scrollIntoView({block: 'center'});
    window.setTimeout(function () { row.classList.remove('hl'); }, 5000);
    var name = nameOf(row);
    if (row.classList.contains('going')) {
      var undoButton = row.querySelector('[data-undo]');
      if (undoButton) { undoButton.focus({preventScroll: true}); }
      say(name + ' is in the list already, and will be removed');
      return;
    }
    var box = row.querySelector('input[role=switch]');
    if (box) { box.focus({preventScroll: true}); }
    say(name + ' is in the list already');
  }

  var looking = 0;
  function lookUp(id) {
    var n = ++looking;
    window.fetch('/b/' + backend + '/config/mods/' + encodeURIComponent(id), {headers: {'Accept': 'text/html'}})
      .then(function (r) {
        // a session that is over leads to the login page, which is no answer about a mod
        if (r.redirected) { return {ok: false, text: 'You are logged out. Log in again in another tab, then look the mod up again.'}; }
        return r.text().then(function (text) { return {ok: r.ok, text: text}; });
      })
      .then(function (answer) {
        // an answer of a dialog that was closed, or of a lookup that another one replaced, is dropped
        if (n !== looking || !dialog.open) { return; }
        if (!answer.ok) {
          found.textContent = '';
          reason(answer.text.trim() || 'The item cannot be read.');
          return;
        }
        var doc = new window.DOMParser().parseFromString(answer.text, 'text/html');
        found.textContent = '';
        Array.prototype.forEach.call(doc.body.childNodes, function (node) {
          found.appendChild(document.importNode(node, true));
        });
        reason('');
      })
      .catch(function () {
        if (n !== looking || !dialog.open) { return; }
        found.textContent = '';
        reason('There was no answer, so the item cannot be read.');
      });
  }

  // add is the row of a mod that somebody adds: built from the template, with text only.
  function add(m) {
    if (!tpl) { return; }
    var row = document.importNode(tpl.content.firstElementChild, true);
    var name = m.title || m.mod;
    row.querySelector('input[name=mod]').value = JSON.stringify({mod: m.mod, local: m.local,
      server: m.server, title: m.title, on: true});
    row.setAttribute('data-key', m.mod);
    row.querySelector('.title').textContent = name;
    var link = row.querySelector('.wid');
    if (m.local) {
      link.hidden = true;
      row.querySelector('.widrepos').hidden = false;
    } else {
      link.textContent = m.mod;
      link.setAttribute('href', 'https://steamcommunity.com/sharedfiles/filedetails/?id=' + encodeURIComponent(m.mod));
      link.setAttribute('aria-label', name + ' in the workshop, opens in a new tab');
    }
    row.querySelector('.words').textContent = m.server ? 'server only' : '';
    row.querySelector('.up').setAttribute('aria-label', 'Move ' + name + ' up');
    row.querySelector('.down').setAttribute('aria-label', 'Move ' + name + ' down');
    row.querySelector('.rm').setAttribute('aria-label', 'Remove ' + name);
    row.querySelector('input[role=switch]').setAttribute('aria-label', name);
    // behind the last mod that is on, as the file gets it
    var at = null;
    rows().forEach(function (r) {
      if (!r.classList.contains('going') && state(r).on) { at = r; }
    });
    var into = newList();
    into.insertBefore(row, at ? at.nextSibling : into.firstChild);
    if (dialog.open) { dialog.close(); }
    draw();
    var box = row.querySelector('input[role=switch]');
    if (box) { box.focus({preventScroll: true}); }
    row.scrollIntoView({block: 'nearest'});
    say(name + ' added');
  }

  if (dialog) {
    // the button that opens it is outside of it
    document.addEventListener('click', function (e) {
      var open = e.target.closest ? e.target.closest('[data-dialog=addmod]') : null;
      if (!open) { return; }
      reason('');
      found.textContent = '';
      var field = dialog.querySelector('input[name=q]');
      if (field) { field.value = ''; }
    });
    dialog.addEventListener('close', function () {
      looking++; // an answer that comes now is of no dialog any more
      reason('');
    });
    dialog.addEventListener('submit', function (e) {
      var f = e.target;
      if (f.hasAttribute('data-lookup')) {
        e.preventDefault();
        var id = workshopID(f.querySelector('input[name=q]').value);
        if (!id) { reason('That is no workshop link and no ID.'); return; }
        var row = rowOf(id);
        if (row) { showRow(row); return; }
        reason('');
        found.textContent = 'Asking Steam…';
        lookUp(id);
        return;
      }
      if (f.hasAttribute('data-add')) {
        e.preventDefault();
        var item = f.closest('.item');
        var title = item.getAttribute('data-title') || '';
        var name = item.querySelector('input[name=title]');
        if (name && name.value.trim()) { title = name.value.trim(); }
        var server = f.querySelector('input[name=server]:checked');
        add({mod: item.getAttribute('data-id'), local: false, server: !!server && server.value === '1', title: title});
        return;
      }
      if (f.hasAttribute('data-local')) {
        e.preventDefault();
        var pick = f.querySelector('select[name=local]');
        if (!pick || !pick.value) { return; }
        add({mod: pick.value, local: true, server: true, title: ''});
      }
    });
  }

  // ---- the times of a server ----

  // The part is in the same form, so its settings are counted with the rows, and the fields of
  // the settings are what the review sends. The script never fetches them again: a page that
  // somebody edits stays.
  var part = form.querySelector('.setpart');

  // blocks is every setting of the part, a countdown as one of them.
  function blocks() {
    return part ? Array.prototype.slice.call(part.querySelectorAll('.set')) : [];
  }

  // units is what a setting is made of: the three numbers of a countdown, or itself. Every unit
  // carries the way and the value that the page showed, so that a setting that nobody touched
  // is no change, also when the file changed in the meantime.
  function units(block) {
    var nums = block.querySelectorAll('.setnum');
    return nums.length ? Array.prototype.slice.call(nums) : [block];
  }

  // useOf is the way of a unit: its own value, the default, or no quiet hours.
  function useOf(unit) {
    var on = unit.querySelector('input[type=radio][name^="use."]:checked');
    if (on) { return on.value; }
    var box = unit.querySelector('input[type=hidden][name^="use."]');
    return box ? box.value : '';
  }

  function setUse(unit, use) {
    var box = unit.querySelector('input[type=hidden][name^="use."]');
    if (box) { box.value = use; }
    var radio = unit.querySelector('input[type=radio][name^="use."][value="' + use + '"]');
    if (radio) { radio.checked = true; }
  }

  // fieldsOf are the fields of a unit, in the order that the form sends them.
  function fieldsOf(unit) {
    var path = unit.getAttribute('data-path');
    return Array.prototype.slice.call(unit.querySelectorAll('input[name="set.' + path + '"]'));
  }

  // valuesOf is what those fields say: a box says true or false, and of several choices the picked one counts.
  function valuesOf(unit) {
    return fieldsOf(unit).filter(function (i) { return i.type !== 'radio' || i.checked; }).map(function (i) {
      return i.type === 'checkbox' ? String(i.checked) : i.value;
    });
  }

  // values is what the form sends for a unit, without the empty fields.
  function values(unit) {
    return valuesOf(unit).map(function (v) { return v.trim(); }).filter(function (v) { return v !== ''; });
  }

  // wasOf is what the page showed of a unit before anybody touched it.
  function wasOf(unit) {
    var vals = [];
    try { vals = JSON.parse(unit.getAttribute('data-was') || '[]') || []; } catch (e) { vals = []; }
    return {use: unit.getAttribute('data-was-use') || '', values: vals.map(function (v) { return String(v).trim(); })};
  }

  // showsNothing says whether the fields cannot show the value of the file: no radio stands for it, or it is no
  // number. Nobody can have changed it then.
  function showsNothing(unit) {
    var fields = fieldsOf(unit);
    return fields.length > 0 && fields.every(function (i) {
      return i.type === 'radio' ? !i.checked : i.type === 'number' && i.value === '' && isNaN(i.defaultValue);
    });
  }

  // unitChanged says whether one unit differs from what the page showed: its way, or its value.
  function unitChanged(unit) {
    var was = wasOf(unit), use = useOf(unit);
    if (use !== was.use) { return true; }
    if (use !== 'own' || showsNothing(unit)) { return false; }
    return values(unit).join('\u0000') !== was.values.join('\u0000');
  }

  // blockChanged counts a countdown once, whatever of its numbers changed.
  function blockChanged(block) {
    return units(block).some(unitChanged);
  }

  function setChanges() {
    return blocks().filter(blockChanged).length;
  }

  // countChanges writes the number of changes in the bar, and answers it.
  function countChanges() {
    var n = changes() + setChanges();
    if (bar) { bar.hidden = n === 0; }
    if (count) { count.textContent = n === 1 ? '1 change, not saved' : n + ' changes, not saved'; }
    return n;
  }

  // open shows the fields of a setting, and takes the text of the value away: the fields say
  // the same, and the text would be wrong as soon as somebody types.
  function open(block) { block.setAttribute('data-open', ''); }
  function close(block) { block.removeAttribute('data-open'); }

  // shown puts a setting into the state that its ways say. The choices of quiet hours stand
  // there always; the ranges of the server show while they are its value.
  function shown(block) {
    var quiet = block.getAttribute('data-field') === 'quiet';
    var use = 'own';
    if (quiet) {
      use = useOf(block);
    } else if (!units(block).some(function (u) { return useOf(u) === 'own'; })) {
      use = 'default';
    }
    block.setAttribute('data-use', use);
    if (quiet && use === 'own') { open(block); } else if (quiet) { close(block); }
    var off = block.querySelector('.setswitched');
    if (off) { off.hidden = use !== 'off'; }
  }

  // rowsOf are the entries of a list, without the button that adds one.
  function rowsOf(list) {
    return Array.prototype.slice.call(list.children).filter(function (c) { return c.classList.contains('setone'); });
  }

  // entry is one field of a list, with the button that takes it away.
  function entry(list, value) {
    var row = document.createElement('span');
    row.className = 'setone';
    var field = document.createElement('input');
    field.type = 'text';
    field.name = 'set.' + list.getAttribute('data-path');
    field.value = value;
    field.autocomplete = 'off';
    field.spellcheck = false;
    field.maxLength = 40;
    field.inputMode = 'numeric';
    field.setAttribute('aria-label', list.getAttribute('data-label') || 'A time');
    var rm = document.createElement('button');
    rm.type = 'button';
    rm.className = 'quiet setrm';
    rm.setAttribute('aria-label', value ? 'Remove ' + value : 'Remove the empty entry');
    var icon = document.createElement('i');
    icon.className = 'fa fa-times';
    icon.setAttribute('aria-hidden', 'true');
    rm.appendChild(icon);
    row.appendChild(field);
    row.appendChild(rm);
    list.insertBefore(row, list.querySelector('.setadd'));
    return row;
  }

  // filled puts these values into the fields of a unit: a list gets one field per entry, and a
  // box or a choice takes them as they are.
  function filled(unit, want) {
    var fields = fieldsOf(unit);
    if (fields.length && fields[0].type !== 'text' && fields[0].type !== 'number') {
      fields.forEach(function (i) {
        i.checked = i.type === 'checkbox' ? want.indexOf('true') >= 0 : want.indexOf(i.value) >= 0;
      });
      return;
    }
    var list = unit.querySelector('.setlist');
    if (!list) {
      if (fields[0]) { fields[0].value = want.length ? want[0] : ''; }
      return;
    }
    var rows = rowsOf(list);
    while (rows.length > want.length) { list.removeChild(rows.pop()); }
    while (rows.length < want.length) { rows.push(entry(list, '')); }
    rows.forEach(function (row, i) {
      var field = row.querySelector('input'), rm = row.querySelector('button');
      if (field) { field.value = want[i]; }
      if (rm) { rm.setAttribute('aria-label', want[i] ? 'Remove ' + want[i] : 'Remove the empty entry'); }
    });
  }

  // focusField puts the focus where the person writes the value of a setting.
  function focusField(block) {
    var field = fieldsOf(units(block)[0])[0];
    var then = [field, block.querySelector('.setadd'), block.querySelector('.setchange'),
      block.querySelector('input[type=radio]:checked')].filter(function (e) { return e && e.offsetParent; })[0];
    if (then) { then.focus({preventScroll: false}); }
  }

  function labelOf(block) {
    var label = block.querySelector('.setlabel');
    return label ? label.textContent.trim() : '';
  }

  // on is Change (true), and the way back to the default (false). The fields keep what the person had: Change
  // brings it back. A countdown keeps the way of each of its numbers, and a number that nobody typed stays the
  // default. The text of the value says what counts without the fields.
  function on(block, own) {
    var many = units(block).length > 1;
    units(block).forEach(function (unit) {
      if (own && many) { typed(unit); } else { setUse(unit, own ? 'own' : 'default'); }
    });
    if (own) {
      var list = block.querySelector('.setlist');
      if (list && !fieldsOf(block).length) { entry(list, ''); } // a list without an entry needs a field to write in
      open(block);
    } else {
      units(block).forEach(unmarkUnit);
      var val = block.querySelector('.setval');
      if (val) { val.textContent = block.getAttribute('data-rest'); }
      close(block);
    }
    shown(block);
    countChanges();
    focusField(block);
    say(own ? labelOf(block) + ' can be changed now' : labelOf(block) + ' follows the default again');
  }

  // addTime is one more field of a list, with the focus in it.
  function addTime(block) {
    var list = block.querySelector('.setlist');
    if (!list) { return; }
    var unit = units(block)[0];
    var row = entry(list, '');
    setUse(unit, 'own');
    open(block);
    shown(block);
    countChanges();
    var field = row.querySelector('input');
    if (field) { field.focus({preventScroll: false}); }
    say('One more field for ' + labelOf(block));
  }

  // removeTime takes one field of a list away, and the focus goes where the next entry is.
  function removeTime(button) {
    var row = button.closest('.setone');
    if (!row || !row.parentNode) { return; }
    var list = row.parentNode, next = row.nextElementSibling;
    var block = button.closest('.set');
    list.removeChild(row);
    countChanges();
    var rows = rowsOf(list);
    var field = next && next.classList.contains('setone') ? next.querySelector('input')
      : rows.length ? rows[rows.length - 1].querySelector('input') : null;
    if (field) { field.focus({preventScroll: true}); return; }
    var then = list.querySelector('.setadd') || (block && block.querySelector('.setchange'));
    if (then) { then.focus({preventScroll: true}); }
  }

  // switchOn takes the ranges of the switched-off line back in, as they were.
  function switchOn(block, line) {
    var want = [];
    try { want = JSON.parse(line.getAttribute('data-off') || '[]') || []; } catch (e) { want = []; }
    setUse(block, 'own');
    filled(block, want);
    shown(block);
    countChanges();
    focusField(block);
    say(labelOf(block) + ' has these ranges again');
  }

  // typed keeps the way of a unit right: a number that a person changed is a value of the
  // server, and one that is back at what the page showed is the way that the page showed.
  function typed(unit) {
    var was = wasOf(unit);
    if (units(unit.parentNode).length > 1) {
      var same = values(unit).join('\u0000') === was.values.join('\u0000');
      setUse(unit, same ? (was.use || 'default') : 'own');
    }
  }

  if (part) {
    part.addEventListener('click', function (e) {
      var b = e.target.closest ? e.target.closest('button') : null;
      if (!b || !part.contains(b)) { return; }
      var block = b.closest('.set');
      if (!block) { return; }
      if (b.classList.contains('setchange')) { on(block, true); return; }
      if (b.classList.contains('setreset')) { on(block, false); return; }
      if (b.classList.contains('setadd')) { addTime(block); return; }
      if (b.classList.contains('setrm')) { removeTime(b); return; }
      if (b.classList.contains('setswitchon')) { switchOn(block, b.closest('.setswitched')); }
    });
    part.addEventListener('change', function (e) {
      var t = e.target;
      if (!t || !t.name) { return; }
      var block = t.closest('.set');
      if (!block) { return; }
      if (t.name.indexOf('use.') === 0) { shown(block); countChanges(); return; }
      if (t.name.indexOf('set.') === 0) { countChanges(); }
    });
    part.addEventListener('input', function (e) {
      var t = e.target;
      if (!t || !t.name || t.name.indexOf('set.') !== 0) { return; }
      var unit = t.closest('.setnum') || t.closest('.set');
      if (!unit) { return; }
      unmarkUnit(unit);
      typed(unit);
      countChanges();
    });
  }

  // ---- a fault at the field of a setting ----

  // marked is the first setting that a refusal of the API is about, for the focus when the
  // dialog closes. Every answer takes the marks away first: a corrected value is no error.
  var marked = null;

  function unmarkUnit(unit) {
    fieldsOf(unit).forEach(function (i) { i.removeAttribute('aria-invalid'); });
    var box = unit.querySelector('.seterr');
    if (box) { box.textContent = ''; box.hidden = true; }
  }

  function unmark() {
    if (!part) { return; }
    blocks().forEach(function (block) {
      units(block).forEach(unmarkUnit);
      var box = block.querySelector('.seterr');
      if (box && !box.closest('.setnum')) { box.textContent = ''; box.hidden = true; }
    });
    marked = null;
  }

  function markField(path, text) {
    if (!path || !part) { return; }
    var unit = null;
    blocks().some(function (block) {
      return units(block).some(function (u) {
        if (u.getAttribute('data-path') !== path) { return false; }
        unit = u;
        return true;
      });
    });
    if (!unit) { return; }
    var block = unit.closest('.set');
    fieldsOf(unit).forEach(function (i) { i.setAttribute('aria-invalid', 'true'); });
    var box = unit.querySelector('.seterr') || (block && block.querySelector('.seterr'));
    if (box && text) { box.textContent = text; box.hidden = false; }
    if (block) { open(block); }
    var more = block && block.closest('details');
    if (more) { more.open = true; }
    if (!marked) { marked = block; }
  }

  document.addEventListener('htmx:afterSettle', function (e) {
    if (!review || e.detail.target !== review || !review.open) { return; }
    // Whatever the answer is, the errors of the answer before are gone.
    unmark();
    var box = review.querySelector('#re-err');
    var path = box && box.getAttribute('data-field');
    if (!path) { return; }
    var text = box.querySelector('.flash.err');
    markField(path, text ? text.textContent.trim() : '');
  });

  if (review) {
    review.addEventListener('click', function (e) {
      var go = e.target.closest ? e.target.closest('[data-goto-field]') : null;
      if (!go) { return; }
      review.close();
      var block = marked;
      if (block) { open(block); focusField(block); }
    });
  }

  draw();
})();
