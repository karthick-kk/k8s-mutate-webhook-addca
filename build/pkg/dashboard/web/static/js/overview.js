/*
 * kubetrust overview page behaviors (task 3): the uPlot sparkline fed by the
 * polled summary fragment, the trust-bundle health chip (client fetch) and
 * the mini live event feed (htmx SSE ext, newest top, last 10). Loaded
 * deferred from the overview content template; DOMContentLoaded fires after
 * the deferred htmx/uPlot scripts, so their globals exist by init time.
 * Trivial by design: read DOM/fetch state, write text content and classes —
 * no templating, no framework.
 */
(function () {
  'use strict';

  var WINDOW_MS = 60000; // sparkline window: workloads-protected-over-time, 60s
  var FEED_MAX = 10;     // mini feed keeps the newest 10 rows
  var SPARK_H = 96;      // must match --spark-h in tokens.css

  var samples = [];      // { t: epoch ms, v: protected workloads }
  var uplot = null;
  var feedOpen = false;

  function $(id) {
    return document.getElementById(id);
  }

  function cssVar(name) {
    return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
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

  /* ---------- Sparkline: client-accumulated summary snapshots ---------- */

  // One snapshot per summary-fragment swap (the 5s htmx poll): the server
  // renders the numbers into data-stat nodes, we read them — no extra JSON
  // hop. Seeded from the initial server render, so the chart starts at the
  // first paint.
  function recordSample() {
    var node = document.querySelector('[data-stat="workloads-protected"]');
    if (!node) {
      return;
    }
    var v = parseInt(node.textContent, 10);
    if (isNaN(v)) {
      return;
    }
    var now = Date.now();
    samples.push({ t: now, v: v });
    while (samples.length && samples[0].t < now - WINDOW_MS) {
      samples.shift();
    }
    if (samples.length > 100) {
      samples = samples.slice(-100);
    }
    drawSpark();
    updateSparkTable();
  }

  function drawSpark() {
    var box = $('sparkline');
    if (!box || samples.length < 2) {
      return; // placeholder stays until two points define a line
    }
    var xs = [];
    var ys = [];
    samples.forEach(function (s) {
      xs.push(Math.round(s.t / 1000));
      ys.push(s.v);
    });
    if (!uplot) {
      var placeholder = box.querySelector('.spark-placeholder');
      if (placeholder) {
        placeholder.remove();
      }
      uplot = new uPlot(sparkOpts(box), [xs, ys], box);
      var canvas = box.querySelector('canvas');
      if (canvas) {
        canvas.setAttribute('aria-hidden', 'true'); // sr fallback is #spark-data
      }
    } else {
      uplot.setData([xs, ys]);
    }
  }

  // Axes hidden except the x baseline (task brief step 3); units live in the
  // series legend value, the panel heading and the screen-reader data table.
  function sparkOpts(box) {
    return {
      width: box.clientWidth,
      height: SPARK_H,
      scales: { x: { time: true } },
      series: [
        {},
        {
          label: 'protected',
          stroke: cssVar('--color-primary'),
          width: parseFloat(cssVar('--stroke-w')) || 2,
          fill: cssVar('--color-primary-soft'),
          points: { show: false },
          value: function (u, v) { return v == null ? '--' : v + ' workloads'; }
        }
      ],
      axes: [
        {
          stroke: cssVar('--color-border-strong'),
          grid: { show: false },
          ticks: { show: false },
          values: function () { return []; }
        },
        { show: false }
      ],
      legend: { show: true }
    };
  }

  // Re-read the design tokens so the stroke follows theme flips (the toggle
  // click handler runs before this document-level listener).
  function redrawSpark() {
    var box = $('sparkline');
    if (!box) {
      return;
    }
    if (uplot) {
      uplot.destroy();
      uplot = null;
    }
    drawSpark();
  }

  // Data-table fallback (DESIGN.md guardrail 13): the sampled values, kept
  // in sync with the chart for screen readers.
  function updateSparkTable() {
    var body = $('spark-data-rows');
    if (!body) {
      return;
    }
    body.textContent = '';
    samples.forEach(function (s) {
      var tr = document.createElement('tr');
      tr.appendChild(el('td', null, new Date(s.t).toTimeString().slice(0, 8)));
      tr.appendChild(el('td', null, String(s.v)));
      body.appendChild(tr);
    });
  }

  /* ---------- Trust bundle health chip (client fetch) ---------- */

  function initBundleChip() {
    var chip = $('bundle-chip');
    if (!chip) {
      return;
    }
    fetch('/api/bundle', { headers: { Accept: 'application/json' } })
      .then(function (resp) {
        if (resp.ok) {
          resp.json().then(
            function (info) { renderBundleChip(chip, info); },
            function () { setChip(chip, 'chip-danger', 'bundle unreadable'); }
          );
          return;
        }
        if (resp.status === 404 || resp.status === 503) {
          setChip(chip, 'chip-neutral', resp.status === 404 ?
            'bundle not provisioned' : 'bundle reader not configured');
        } else {
          setChip(chip, 'chip-danger', 'bundle unavailable (' + resp.status + ')');
        }
      })
      .catch(function () { setChip(chip, 'chip-danger', 'bundle unavailable'); });
  }

  // Nearest expiry drives the severity: red < 7d or expired, amber < 30d or
  // parse warnings, green ok (DESIGN.md semantic rules).
  function renderBundleChip(chip, info) {
    var worst = 'ok';
    var days = Infinity;
    var subject = '';
    (info.certs || []).forEach(function (c) {
      if (c.expirySeverity === 'critical') {
        worst = 'critical';
      } else if (c.expirySeverity === 'warning' && worst !== 'critical') {
        worst = 'warning';
      }
      if (c.daysToExpiry < days) {
        days = c.daysToExpiry;
        subject = c.subject;
      }
    });
    if (info.warnings && info.warnings.length && worst === 'ok') {
      worst = 'warning';
    }
    var text = (info.certCount || 0) + ' certs';
    if (isFinite(days)) {
      text += ' · ' + (days < 0 ? 'expired' : days + 'd');
    }
    setChip(chip, chipClass(worst), text);
    if (subject) {
      chip.title = 'soonest expiry: ' + subject;
    }
  }

  function chipClass(sev) {
    return { ok: 'chip-success', warning: 'chip-warning', critical: 'chip-danger' }[sev] || 'chip-neutral';
  }

  function setChip(chip, cls, text) {
    chip.className = 'chip ' + cls;
    chip.textContent = text;
    chip.removeAttribute('aria-busy');
    // Drop the loading placeholder's name too, or the accessible name would
    // stay "Loading trust bundle status" after the real text lands.
    chip.removeAttribute('aria-label');
  }

  /* ---------- Mini live event feed (htmx SSE ext) ---------- */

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

  function feedRow(ev) {
    var li = el('li', 'feed-row');
    li.appendChild(el('span', 'feed-time num', fmtTime(ev.time)));
    li.appendChild(el('span', 'feed-what', (ev.kind ? ev.kind + '/' : '') + (ev.name || '(unknown)')));
    li.appendChild(el('span', 'feed-ns', ev.namespace || ''));
    li.appendChild(el('span', 'chip ' + decisionChipClass(ev.decision), ev.decision || 'unknown'));
    if (ev.engine && ev.engine !== 'webhook') {
      li.appendChild(el('span', 'chip chip-neutral', ev.engine));
    }
    li.appendChild(el('span', 'feed-dur num', ev.durationMs > 0 ? ev.durationMs + 'ms' : ''));
    return li;
  }

  function addFeedRow(ev) {
    var feed = $('event-feed');
    if (!feed) {
      return;
    }
    var placeholder = feed.querySelector('.feed-empty');
    feed.insertBefore(feedRow(ev), feed.firstChild); // newest top
    if (placeholder) {
      placeholder.remove();
    }
    var rows = feed.querySelectorAll('.feed-row');
    for (var i = rows.length - 1; i >= FEED_MAX; i--) {
      feed.removeChild(rows[i]);
    }
  }

  function syncFeedStatus() {
    var chip = $('feed-status');
    if (!chip) {
      return;
    }
    if (document.hidden) {
      setChip(chip, 'chip-neutral', 'paused');
    } else if (feedOpen) {
      setChip(chip, 'chip-success', 'live');
    } else {
      setChip(chip, 'chip-neutral', 'connecting…');
    }
  }

  function initFeed() {
    // The sink <li hx-trigger="sse:admission"> turns SSE frames into
    // htmx:sseMessage events; nothing is ever swapped into the DOM by the
    // extension — rows are built here with textContent only.
    document.addEventListener('htmx:sseMessage', function (e) {
      var data = e.detail && e.detail.data;
      if (!data || document.hidden) {
        return; // pause while the tab is hidden
      }
      var ev;
      try {
        ev = JSON.parse(data);
      } catch (err) {
        return;
      }
      addFeedRow(ev);
    });
    document.addEventListener('htmx:sseOpen', function () {
      feedOpen = true;
      syncFeedStatus();
    });
    document.addEventListener('htmx:sseError', function () {
      feedOpen = false;
      syncFeedStatus();
    });
    document.addEventListener('visibilitychange', syncFeedStatus);
  }

  /* ---------- Wiring ---------- */

  // Focus preservation: the polled region swaps the drift link every 5s; if
  // it holds keyboard focus at swap time, restore it on the fresh DOM
  // (guardrail 10: keyboard-navigable).
  var pendingFocusStat = null;

  function watchPolledRegion() {
    document.addEventListener('htmx:beforeSwap', function (e) {
      if (!e.target || e.target.id !== 'summary-region') {
        return;
      }
      pendingFocusStat = null;
      var focused = document.activeElement;
      if (focused && e.target.contains(focused)) {
        var stat = focused.closest('[data-stat]');
        if (stat) {
          pendingFocusStat = stat.getAttribute('data-stat');
        }
      }
    });
    document.addEventListener('htmx:afterSwap', function (e) {
      if (!e.target || e.target.id !== 'summary-region') {
        return;
      }
      recordSample();
      if (pendingFocusStat) {
        var stat = e.target.querySelector('[data-stat="' + pendingFocusStat + '"]');
        var link = stat && stat.querySelector('a');
        if (link) {
          link.focus({ preventScroll: true });
        }
        pendingFocusStat = null;
      }
    });
  }

  function init() {
    watchPolledRegion();
    recordSample(); // seed from the server-rendered fragment
    initBundleChip();
    initFeed();
    window.addEventListener('resize', function () {
      if (uplot) {
        uplot.setSize({ width: $('sparkline').clientWidth, height: SPARK_H });
      }
    });
    document.addEventListener('click', function (e) {
      if (e.target.closest && e.target.closest('#theme-toggle')) {
        redrawSpark();
      }
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
