// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Asks before a form with data-confirm is sent (the content security policy forbids onsubmit=""), or before a button
// of a form with it sends the form. It listens before htmx does, which sends a form also when somebody prevented that.
document.addEventListener('submit', function (ev) {
  var msg = (ev.submitter && ev.submitter.dataset.confirm) || ev.target.dataset.confirm;
  if (msg && !window.confirm(msg)) {
    ev.preventDefault();
    ev.stopImmediatePropagation();
  }
}, true);
