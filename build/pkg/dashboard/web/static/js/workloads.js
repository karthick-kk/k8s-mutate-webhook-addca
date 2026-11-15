/*
 * kubetrust workloads page behaviors (task 5): the filter bar (kind dropdown,
 * namespace dropdown, single-select status chips, 300ms-debounced text
 * search) drives the rows fragment GETs, and the row actions — restart
 * rollout via the pinned API endpoint (confirm dialog, success toast + rows
 * refresh, error toast with the server message), exclude via the shared
 * task-4 namespace drawer (its editors live in dash.js) pre-focused on the
 * exclusions editor, and the YAML viewer drawer; plus the table's
 * error-retry state. Trivial by design: el() + textContent, never innerHTML.
 */
(function () {
  'use strict';

  var SEARCH_DEBOUNCE_MS = 300; // DESIGN.md filter-bar contract

  var searchTimer = null;

  function $(id) {
    return document.getElementById(id);
  }

  /* ---------- Filter bar → rows fragment ---------- */

  // Builds the rows query from the controls — the same params the
  // /api/workloads endpoint takes, proxied by the fragment endpoint.
  function currentQuery() {
    var params = new URLSearchParams();
    var kind = $('wl-kind');
    var ns = $('wl-ns');
    var search = $('wl-search');
    var chip = document.querySelector('[data-wl-status][aria-pressed="true"]');
    if (kind && kind.value) {
      params.set('kind', kind.value);
    }
    if (ns && ns.value) {
      params.set('namespace', ns.value);
    }
    if (chip) {
      params.set('status', chip.getAttribute('data-wl-status'));
    }
    if (search && search.value.trim()) {
      params.set('q', search.value.trim());
    }
    return params.toString();
  }

  // Re-points the tbody's hx-get at the filtered rows URL and refetches.
  // htmx reads hx-get at request time, so updating the attribute is enough.
  function refreshRows() {
    var tbody = $('wl-rows');
    if (!tbody || !window.htmx) {
      return;
    }
    var qs = currentQuery();
    tbody.setAttribute('hx-get', '/ui/fragments/workloads' + (qs ? '?' + qs : ''));
    window.htmx.trigger(document.body, 'wl-refresh');
    try {
      // Keep the deep-link shape current (shareable, back-button friendly).
      window.history.replaceState(null, '', '/?page=workloads' + (qs ? '&' + qs : ''));
    } catch (e) { /* sandboxed contexts: keep the session-only URL */ }
  }

  // Status chips are single-select including All: clicking a chip selects it,
  // clicking it again clears back to All (no chip pressed).
  function initFilters() {
    var kind = $('wl-kind');
    var ns = $('wl-ns');
    var search = $('wl-search');
    if (kind) {
      kind.addEventListener('change', refreshRows);
    }
    if (ns) {
      ns.addEventListener('change', refreshRows);
    }
    if (search) {
      search.addEventListener('input', function () {
        if (searchTimer) {
          clearTimeout(searchTimer);
        }
        searchTimer = setTimeout(refreshRows, SEARCH_DEBOUNCE_MS);
      });
    }
    document.addEventListener('click', function (e) {
      var chip = e.target.closest ? e.target.closest('[data-wl-status]') : null;
      if (!chip) {
        return;
      }
      var pressed = chip.getAttribute('aria-pressed') === 'true';
      var chips = document.querySelectorAll('[data-wl-status]');
      for (var i = 0; i < chips.length; i++) {
        chips[i].setAttribute('aria-pressed', 'false');
      }
      chip.setAttribute('aria-pressed', pressed ? 'false' : 'true');
      refreshRows();
    });
    var refresh = $('wl-refresh');
    if (refresh) {
      refresh.addEventListener('click', refreshRows);
    }
  }

  /* ---------- Table states: rows fetch error retry ---------- */

  // Rows fragment fetch failed (network/5xx): swap the tbody for the error
  // state with the action that fixes it. The fragment GET is a read of
  // in-process state, so this only triggers on transport failure.
  function renderRowsError() {
    var tbody = $('wl-rows');
    if (!tbody) {
      return;
    }
    tbody.textContent = '';
    var tr = document.createElement('tr');
    var td = dash.el('td');
    td.colSpan = 6;
    var box = dash.el('div', 'table-error');
    box.appendChild(dash.el('p', null, 'Could not load workloads — the dashboard could not reach the cluster API.'));
    var btn = dash.el('button', 'btn btn-secondary', 'Retry');
    btn.type = 'button';
    btn.setAttribute('aria-label', 'Retry loading workloads');
    btn.addEventListener('click', refreshRows);
    box.appendChild(btn);
    td.appendChild(box);
    tr.appendChild(td);
    tbody.appendChild(tr);
  }

  /* ---------- Row actions (delegated: rows swap dynamically) ---------- */

  function initClicks() {
    document.addEventListener('click', function (e) {
      var t;
      if ((t = e.target.closest('[data-wl-exclude]'))) {
        // htmx fetches the namespace drawer via hx-get; dash.js slides it in
        // with focus landing on the exclusions editor — the action's purpose.
        dash.drawer.opener(t);
        dash.drawer.focusOn('#ns-exclusions-editor');
        return;
      }
      if ((t = e.target.closest('[data-wl-yaml]'))) {
        dash.drawer.opener(t);
        dash.drawer.focusOn(null); // default: the drawer itself
      }
    });
  }

  /* ---------- htmx wiring: restart feedback + errors ---------- */

  function initHtmxWiring() {
    if (!window.htmx) {
      return;
    }
    document.addEventListener('htmx:afterRequest', function (e) {
      var detail = e.detail || {};
      var elt = detail.elt;
      if (!detail.successful || !elt || !elt.hasAttribute ||
          !elt.hasAttribute('data-wl-restart')) {
        return;
      }
      // Identity lives on the row the button belongs to.
      var row = elt.closest('tr');
      dash.toast('success', 'Rollout restart started for ' +
        (row ? row.getAttribute('data-wl-kind') + ' ' + row.getAttribute('data-wl-name') : 'workload') + '.');
      refreshRows(); // bring the table back to the post-restart state
    });
    document.addEventListener('htmx:responseError', function (e) {
      var detail = e.detail || {};
      var cfg = detail.requestConfig || {};
      if (cfg.elt && cfg.elt.id === 'wl-rows') {
        renderRowsError();
        return;
      }
      if (cfg.elt && cfg.elt.hasAttribute && cfg.elt.hasAttribute('data-wl-restart')) {
        dash.toast('error', 'Restart failed — ' + dash.serverMessage(detail.xhr));
        return;
      }
      dash.toast('error', 'Request failed — ' + dash.serverMessage(detail.xhr));
    });
  }

  function init() {
    initFilters();
    initClicks();
    initHtmxWiring();
    dash.initConfirmDialog();
    // The shared drawer saved exclusions for a namespace: re-fetch the rows
    // so statuses (Excluded counts) reflect it.
    document.addEventListener('dash:drawer-saved', refreshRows);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
