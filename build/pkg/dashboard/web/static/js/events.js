/*
 * kubetrust events page behaviors (task 6): the full-height SSE admission
 * table fed by the htmx SSE extension (server frames: id: <seq> /
 * event: admission / data: <Event JSON>), the client-side filter chips
 * (decision, kind, engine), and the pause control that freezes DOM updates
 * while buffering arrivals behind an "N paused" badge — resume replays the
 * buffer newest-first. Reconnects are native: the extension's EventSource
 * re-sends Last-Event-ID, which /api/events replays from.
 * Trivial by design, same style as overview.js: el() + textContent, never
 * innerHTML.
 */
(function () {
  'use strict';

  var MAX_ROWS = 200;    // DOM cap: the oldest row drops as each new one lands
  var MAX_BUFFER = 500;  // paused cap: the oldest buffered event drops

  var paused = false;
  var connected = false; // last SSE state seen: open (true) or error (false)
  var buffer = []; // parsed events while paused, oldest first
  var filters = { decision: '', kind: '', engine: '' };

  function $(id) {
    return document.getElementById(id);
  }

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) {
      n.className = cls;
    }
    if (text != null) {
      n.textContent = text;
    }
    return n;
  }

  // Sprite icons are SVG — needs the SVG namespace when built client-side
  // (same helper as dash.js; this page is deliberately dash.js-free).
  function iconUse(id) {
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('class', 'icon');
    svg.setAttribute('aria-hidden', 'true');
    var use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    use.setAttribute('href', '/static/icons/icons.svg#' + id);
    svg.appendChild(use);
    return svg;
  }

  function pad(n) {
    return String(n).padStart(2, '0');
  }

  function fmtTime(iso) {
    var d = new Date(iso);
    if (isNaN(d.getTime())) {
      return '';
    }
    return pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds());
  }

  // Reserved semantics (DESIGN.md): green = injected, red = missing/error,
  // gray for everything else — same mapping as the overview feed.
  function decisionChipClass(decision) {
    switch (decision) {
      case 'injected':
        return 'chip-success';
      case 'missing':
      case 'error':
        return 'chip-danger';
      default: // excluded, noop, unknown
        return 'chip-neutral';
    }
  }

  function rowEl(ev) {
    var tr = el('tr', 'ev-row');
    // Filter hooks ride on attributes so applyFilters never re-parses JSON.
    tr.setAttribute('data-ev-decision', ev.decision || '');
    tr.setAttribute('data-ev-kind', ev.kind || '');
    tr.setAttribute('data-ev-engine', ev.engine || '');
    tr.appendChild(el('td', 'num', fmtTime(ev.time)));
    tr.appendChild(el('td', null, ev.kind || '—'));
    tr.appendChild(el('td', null, ev.name || '—'));
    tr.appendChild(el('td', null, ev.namespace || '—'));
    var chipTd = el('td');
    chipTd.appendChild(el('span', 'chip ' + decisionChipClass(ev.decision), ev.decision || 'unknown'));
    tr.appendChild(chipTd);
    tr.appendChild(el('td', null, ev.reason || '—'));
    var engineTd = el('td');
    engineTd.appendChild(el('span', 'chip chip-neutral', ev.engine || '—'));
    tr.appendChild(engineTd);
    return tr;
  }

  function matches(row) {
    return (!filters.decision || row.getAttribute('data-ev-decision') === filters.decision) &&
      (!filters.kind || row.getAttribute('data-ev-kind') === filters.kind) &&
      (!filters.engine || row.getAttribute('data-ev-engine') === filters.engine);
  }

  // Empty state: one row, swapped between "waiting for the first frames" and
  // "filters hid everything" — the state that fixes it is named either way
  // (guardrail 7).
  function syncEmpty() {
    var tbody = $('ev-rows');
    if (!tbody) {
      return;
    }
    var rows = tbody.querySelectorAll('tr.ev-row');
    var visible = 0;
    for (var i = 0; i < rows.length; i++) {
      if (!rows[i].hidden) {
        visible++;
      }
    }
    var empty = tbody.querySelector('tr.ev-empty');
    if (visible > 0) {
      if (empty) {
        empty.parentNode.removeChild(empty);
      }
      return;
    }
    if (!empty) {
      empty = el('tr', 'ev-empty');
      var td = el('td');
      td.colSpan = 7;
      var box = el('div', 'empty-state');
      box.appendChild(iconUse('i-pulse')); // same face as the server-rendered state
      box.appendChild(el('p', null, ''));
      td.appendChild(box);
      empty.appendChild(td);
      tbody.insertBefore(empty, tbody.firstChild);
    }
    empty.querySelector('p').textContent = rows.length > 0 ?
      'No events match the active filters — clear a filter chip to widen the view.' :
      'Waiting for admission events — events appear as pods are admitted in enabled namespaces.';
  }

  function addRow(ev) {
    var tbody = $('ev-rows');
    if (!tbody) {
      return;
    }
    var row = rowEl(ev);
    row.hidden = !matches(row);
    tbody.insertBefore(row, tbody.firstChild); // newest top, like the feed
    var rows = tbody.querySelectorAll('tr.ev-row');
    for (var i = rows.length - 1; i >= MAX_ROWS; i--) {
      tbody.removeChild(rows[i]);
    }
    syncEmpty();
  }

  function applyFilters() {
    var tbody = $('ev-rows');
    if (!tbody) {
      return;
    }
    var rows = tbody.querySelectorAll('tr.ev-row');
    for (var i = 0; i < rows.length; i++) {
      rows[i].hidden = !matches(rows[i]);
    }
    syncEmpty();
  }

  function setStatus(text, cls) {
    var chip = $('ev-status');
    if (!chip) {
      return;
    }
    chip.className = 'chip ' + cls;
    chip.textContent = text;
  }

  function setPaused(on) {
    paused = on;
    var btn = $('ev-pause');
    var badge = $('ev-paused-badge');
    if (btn) {
      btn.setAttribute('aria-pressed', on ? 'true' : 'false');
      btn.textContent = on ? 'Resume' : 'Pause';
      btn.setAttribute('aria-label', on ? 'Resume live event updates' : 'Pause live event updates');
    }
    if (on) {
      // The badge stays hidden until the first event actually buffers —
      // "0 paused" is noise.
      if (badge && buffer.length > 0) {
        badge.hidden = false;
        badge.textContent = buffer.length + ' paused';
      }
      setStatus('paused', 'chip-neutral');
      return;
    }
    if (badge) {
      badge.hidden = true;
      badge.textContent = '';
    }
    // Resume honestly: the connection may have dropped while frozen — show
    // the state we last saw, and the sseOpen handler corrects it on reconnect.
    if (connected) {
      setStatus('live', 'chip-success');
    } else {
      setStatus('connecting…', 'chip-neutral');
    }
    // Buffer is oldest-first; inserting at the top in order leaves the
    // newest event on top.
    for (var i = 0; i < buffer.length; i++) {
      addRow(buffer[i]);
    }
    buffer = [];
  }

  function bufferEvent(ev) {
    buffer.push(ev);
    if (buffer.length > MAX_BUFFER) {
      buffer.shift();
    }
    var badge = $('ev-paused-badge');
    if (badge) {
      badge.hidden = false;
      badge.textContent = buffer.length + ' paused';
    }
  }

  function initStream() {
    document.addEventListener('htmx:sseMessage', function (e) {
      var data = e.detail && e.detail.data;
      if (!data) {
        return;
      }
      var ev;
      try {
        ev = JSON.parse(data);
      } catch (err) {
        return;
      }
      if (paused) {
        bufferEvent(ev);
        return;
      }
      addRow(ev);
    });
    document.addEventListener('htmx:sseOpen', function () {
      connected = true;
      if (!paused) {
        setStatus('live', 'chip-success');
      }
    });
    document.addEventListener('htmx:sseError', function () {
      connected = false;
      if (!paused) {
        setStatus('connecting…', 'chip-neutral');
      }
    });
  }

  // Filter chips: single-select per group; clicking the active chip clears it.
  function initFilters() {
    document.addEventListener('click', function (e) {
      var chip = e.target.closest && e.target.closest('[data-ev-filter]');
      if (!chip) {
        return;
      }
      var group = chip.getAttribute('data-ev-filter');
      var wasActive = chip.getAttribute('aria-pressed') === 'true';
      var chips = document.querySelectorAll('[data-ev-filter="' + group + '"]');
      for (var i = 0; i < chips.length; i++) {
        chips[i].setAttribute('aria-pressed', 'false');
      }
      filters[group] = wasActive ? '' : chip.getAttribute('data-ev-value');
      if (!wasActive) {
        chip.setAttribute('aria-pressed', 'true');
      }
      applyFilters();
    });
  }

  function init() {
    var btn = $('ev-pause');
    if (btn) {
      btn.addEventListener('click', function () {
        setPaused(!paused);
      });
    }
    initStream();
    initFilters();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
