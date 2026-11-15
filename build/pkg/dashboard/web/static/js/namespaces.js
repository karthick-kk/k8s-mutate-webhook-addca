/*
 * kubetrust namespaces page behaviors (task 4): the table states around the
 * rows fragment (error retry, refresh), the row-toggle confirm dialog and
 * feedback toasts, and focus restoration after a toggle lands. The drawer
 * (open/close/focus trap), its editors (exclusions, mount paths, save) and
 * the confirm dialog live in dash.js — the drawer is shared with the
 * workloads page's Exclude action (task 5). Trivial by design, same style as
 * overview.js: read DOM/fetch state, write text content and classes —
 * el() + textContent, never innerHTML.
 */
(function () {
  'use strict';

  function $(id) {
    return document.getElementById(id);
  }

  /* ---------- Table states: refresh + error retry ---------- */

  function refreshRows() {
    if (window.htmx) {
      window.htmx.trigger(document.body, 'ns-refresh');
    }
  }

  // Rows fragment fetch failed (network/5xx): swap the tbody for the error
  // state with the action that fixes it. The fragment GET is a read of
  // in-process state, so this only triggers on transport failure.
  function renderRowsError() {
    var tbody = $('ns-rows');
    if (!tbody) {
      return;
    }
    tbody.textContent = '';
    var tr = document.createElement('tr');
    var td = dash.el('td');
    td.colSpan = 6;
    var box = dash.el('div', 'table-error');
    box.appendChild(dash.el('p', null, 'Could not load namespaces — the dashboard could not reach the cluster API.'));
    var btn = dash.el('button', 'btn btn-secondary', 'Retry');
    btn.type = 'button';
    btn.setAttribute('aria-label', 'Retry loading namespaces');
    btn.addEventListener('click', refreshRows);
    box.appendChild(btn);
    td.appendChild(box);
    tr.appendChild(td);
    tbody.appendChild(tr);
  }

  function rowByName(name) {
    var rows = document.querySelectorAll('tr.ns-row');
    for (var i = 0; i < rows.length; i++) {
      if (rows[i].getAttribute('data-ns-name') === name) {
        return rows[i];
      }
    }
    return null;
  }

  /* ---------- Delegated clicks (drawer content swaps dynamically) ---------- */

  function initClicks() {
    document.addEventListener('click', function (e) {
      var t;
      if ((t = e.target.closest('[data-ns-drawer-open]'))) {
        dash.drawer.opener(t); // htmx fetches the fragment via its hx-get
        return;
      }
      if (e.target.closest('#ns-refresh')) {
        refreshRows();
      }
    });
  }

  /* ---------- htmx wiring: swaps + errors ---------- */

  function initHtmxWiring() {
    if (!window.htmx) {
      return;
    }
    document.addEventListener('htmx:afterSwap', function (e) {
      // Row toggle landed: the fresh row is in the DOM — read its (new)
      // state for the toast and put focus back on the swapped-in switch.
      // (Drawer swaps are handled by dash.js.)
      var cfg = e.detail && e.detail.requestConfig;
      var path = cfg && cfg.path ? String(cfg.path) : '';
      if (path.indexOf('/ui/fragments/namespaces/') === 0 && path.slice(-7) === '/toggle') {
        var segs = path.split('/');
        var name = decodeURIComponent(segs[segs.length - 2]);
        var tr = rowByName(name);
        if (tr) {
          var enabled = tr.getAttribute('data-ns-enabled') === 'true';
          dash.toast('success', 'Injection ' + (enabled ? 'enabled' : 'disabled') + ' for ' + name + '.');
          var tog = tr.querySelector('.toggle');
          if (tog) {
            tog.focus({ preventScroll: true });
          }
        }
      }
    });
    document.addEventListener('htmx:responseError', function (e) {
      var detail = e.detail || {};
      var cfg = detail.requestConfig || {};
      if (cfg.elt && cfg.elt.id === 'ns-rows') {
        renderRowsError();
        return;
      }
      dash.toast('error', 'Request failed — ' + dash.serverMessage(detail.xhr));
    });
  }

  function init() {
    dash.initConfirmDialog();
    initClicks();
    initHtmxWiring();
    // The shared drawer saved settings: the row behind it shows new counts.
    document.addEventListener('dash:drawer-saved', refreshRows);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
