/*
 * kubetrust namespaces page behaviors (task 4): the table states around the
 * rows fragment (error retry, refresh), the row-toggle confirm dialog and
 * feedback toasts, and the per-namespace drawer (open/close/focus trap) with
 * its two editors (exclusions, mount paths) and dirty-tracked save.
 * Shared toasts/drawer/confirm helpers live in dash.js (task 5). Trivial by
 * design, same style as overview.js: read DOM/fetch state, write text
 * content and classes — el() + textContent, never innerHTML.
 */
(function () {
  'use strict';

  // Client-side entry validation — mirrors the server parser's acceptance
  // (canonical kind, non-empty name, optional trailing-* prefix glob). Bare
  // "*" is rejected here by design (the pinned UI regex requires a name).
  var ENTRY_RE = /^(Pod|Job|CronJob|Deployment|StatefulSet|DaemonSet)\/[A-Za-z0-9][A-Za-z0-9-]*(\*)?$/;

  // Saved editor state for the open drawer (dirty tracking for the Save
  // button) — reset every time a drawer opens.
  var savedEntries = [];
  var savedPaths = [];
  var saving = false;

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

  /* ---------- Editors: exclusions + mount paths ---------- */

  function currentEntries(d) {
    var out = [];
    var lis = d.querySelectorAll('li[data-ns-entry]');
    for (var i = 0; i < lis.length; i++) {
      out.push(lis[i].getAttribute('data-ns-entry'));
    }
    return out;
  }

  function currentPaths(d) {
    var out = [];
    var rows = d.querySelectorAll('li[data-ns-mount-row]');
    for (var i = 0; i < rows.length; i++) {
      var mp = rows[i].querySelector('[data-ns-mount-path]');
      var sp = rows[i].querySelector('[data-ns-sub-path]');
      out.push({
        mountPath: mp ? mp.value.trim() : '',
        subPath: sp ? sp.value.trim() : ''
      });
    }
    return out;
  }

  function captureSavedState(d) {
    savedEntries = currentEntries(d);
    savedPaths = currentPaths(d);
    updateSaveState(d);
  }

  // Save stays disabled until an editor diverges from the saved state —
  // honest affordance: no click can be a no-op.
  function updateSaveState(d) {
    if (!d || saving) {
      return;
    }
    var save = d.querySelector('[data-ns-drawer-save]');
    if (!save) {
      return; // read-only viewer has no save
    }
    var dirty =
      JSON.stringify(currentEntries(d)) !== JSON.stringify(savedEntries) ||
      JSON.stringify(currentPaths(d)) !== JSON.stringify(savedPaths);
    save.disabled = !dirty;
  }

  function showError(node, msg) {
    if (!node) {
      return;
    }
    node.textContent = msg;
    node.hidden = false;
  }

  function clearError(node) {
    if (!node) {
      return;
    }
    node.textContent = '';
    node.hidden = true;
  }

  function removeEntryButton(entry) {
    var b = dash.el('button', 'icon-btn');
    b.type = 'button';
    b.setAttribute('aria-label', 'Remove ' + entry);
    b.setAttribute('data-ns-remove-entry', '');
    b.appendChild(dash.iconUse('i-close'));
    return b;
  }

  function addEntry(d) {
    var err = d.querySelector('[data-ns-excl-error]');
    var nameIn = d.querySelector('[data-ns-excl-name]');
    var kindSel = d.querySelector('#ns-excl-kind');
    if (!nameIn || !kindSel) {
      return;
    }
    clearError(err);
    nameIn.removeAttribute('aria-invalid');
    var name = (nameIn.value || '').trim();
    if (!name) {
      nameIn.setAttribute('aria-invalid', 'true');
      showError(err, 'Enter a workload name — e.g. web or web-*.');
      return;
    }
    var entry = kindSel.value + '/' + name;
    if (!ENTRY_RE.test(entry)) {
      nameIn.setAttribute('aria-invalid', 'true');
      showError(err, 'Use a workload name (letters, digits, dashes) with an optional trailing * — e.g. web or web-*.');
      return;
    }
    var lis = d.querySelectorAll('li[data-ns-entry]');
    for (var i = 0; i < lis.length; i++) {
      if (lis[i].getAttribute('data-ns-entry') === entry) {
        nameIn.setAttribute('aria-invalid', 'true');
        showError(err, entry + ' is already in the list.');
        return;
      }
    }
    var li = dash.el('li', 'ns-entry-item');
    li.setAttribute('data-ns-entry', entry);
    li.appendChild(dash.el('span', 'mono', entry));
    li.appendChild(removeEntryButton(entry));
    var list = d.querySelector('.ns-entry-list[aria-label="Configured exclusions"]');
    if (!list) {
      return;
    }
    list.appendChild(li);
    nameIn.value = '';
    nameIn.focus();
    updateSaveState(d);
  }

  function mountRowEl(path, subPath) {
    var li = dash.el('li', 'ns-mount-row');
    li.setAttribute('data-ns-mount-row', '');
    var mp = dash.el('input', 'input ns-mount-path');
    mp.type = 'text';
    mp.setAttribute('data-ns-mount-path', '');
    mp.setAttribute('aria-label', 'Mount path');
    mp.setAttribute('spellcheck', 'false');
    mp.setAttribute('autocomplete', 'off');
    mp.value = path;
    var sp = dash.el('input', 'input ns-mount-sub');
    sp.type = 'text';
    sp.setAttribute('data-ns-sub-path', '');
    sp.setAttribute('aria-label', 'SubPath (optional)');
    sp.setAttribute('placeholder', 'optional');
    sp.setAttribute('spellcheck', 'false');
    sp.setAttribute('autocomplete', 'off');
    sp.value = subPath;
    var b = dash.el('button', 'icon-btn');
    b.type = 'button';
    b.setAttribute('aria-label', 'Remove ' + (path || 'mount path'));
    b.setAttribute('data-ns-remove-mount', '');
    b.appendChild(dash.iconUse('i-close'));
    li.appendChild(mp);
    li.appendChild(sp);
    li.appendChild(b);
    return li;
  }

  function addMountRow(d) {
    var list = d.querySelector('[data-ns-mount-list]');
    if (!list) {
      return;
    }
    var row = mountRowEl('', '');
    list.appendChild(row);
    var mp = row.querySelector('[data-ns-mount-path]');
    if (mp) {
      mp.focus();
    }
    updateSaveState(d);
  }

  function putJSON(url, body) {
    return new Promise(function (resolve, reject) {
      fetch(url, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      }).then(function (resp) {
        if (resp.ok) {
          resolve();
          return;
        }
        resp.json().then(
          function (out) { reject(new Error((out && out.error) || 'request failed with status ' + resp.status)); },
          function () { reject(new Error('request failed with status ' + resp.status)); }
        );
      }, function () {
        reject(new Error('request failed — the dashboard could not reach the cluster API'));
      });
    });
  }

  function setSaving(d, on) {
    saving = on;
    var save = d.querySelector('[data-ns-drawer-save]');
    if (save) {
      save.disabled = on || !dirtyState(d);
      save.setAttribute('aria-busy', on ? 'true' : 'false');
      save.classList.toggle('htmx-request', on); // shows the spinner indicator
    }
  }

  function dirtyState(d) {
    return JSON.stringify(currentEntries(d)) !== JSON.stringify(savedEntries) ||
      JSON.stringify(currentPaths(d)) !== JSON.stringify(savedPaths);
  }

  // Save validates client-side first (the server's 400 messages stay the
  // backstop), then PUTs only the editors that changed, in sequence, and
  // surfaces any 400 {"error"} inline in its section plus as an error toast.
  function saveDrawer(d) {
    if (saving) {
      return;
    }
    var name = d.getAttribute('data-ns-name');
    var entries = currentEntries(d);
    var paths = currentPaths(d);
    var exclErr = d.querySelector('[data-ns-excl-error]');
    var mountErr = d.querySelector('[data-ns-mount-error]');
    clearError(exclErr);
    clearError(mountErr);
    for (var i = 0; i < paths.length; i++) {
      var mp = d.querySelectorAll('li[data-ns-mount-row] [data-ns-mount-path]')[i];
      if (mp) {
        mp.removeAttribute('aria-invalid');
      }
    }
    for (var j = 0; j < paths.length; j++) {
      if (!paths[j].mountPath) {
        var bad = d.querySelectorAll('li[data-ns-mount-row] [data-ns-mount-path]')[j];
        if (bad) {
          bad.setAttribute('aria-invalid', 'true');
          bad.focus();
        }
        showError(mountErr, 'Every row needs a mount path — an empty override is not allowed.');
        return;
      }
    }
    var seen = {};
    for (var k = 0; k < paths.length; k++) {
      if (seen[paths[k].mountPath]) {
        showError(mountErr, 'Duplicate mount path "' + paths[k].mountPath + '".');
        return;
      }
      seen[paths[k].mountPath] = true;
    }

    var steps = [];
    if (JSON.stringify(entries) !== JSON.stringify(savedEntries)) {
      steps.push({
        label: 'exclusions',
        err: exclErr,
        url: '/api/namespaces/' + encodeURIComponent(name) + '/exclusions',
        body: { entries: entries }
      });
    }
    if (JSON.stringify(paths) !== JSON.stringify(savedPaths)) {
      steps.push({
        label: 'mount paths',
        err: mountErr,
        url: '/api/namespaces/' + encodeURIComponent(name) + '/mount-paths',
        body: { paths: paths }
      });
    }
    if (!steps.length) {
      return; // save is disabled until dirty; unreachable guard
    }
    setSaving(d, true);
    var idx = 0;
    (function next() {
      if (idx >= steps.length) {
        savedEntries = entries;
        savedPaths = paths;
        setSaving(d, false);
        dash.toast('success', 'Settings saved for ' + name + '.');
        refreshRows(); // counts + override indicator on the row behind
        return;
      }
      var step = steps[idx++];
      putJSON(step.url, step.body).then(next, function (err) {
        setSaving(d, false);
        showError(step.err, err.message);
        dash.toast('error', 'Could not save ' + step.label + ' for ' + name + ' — ' + err.message);
      });
    })();
  }

  /* ---------- htmx wiring: swaps + errors ---------- */

  function initHtmxWiring() {
    if (!window.htmx) {
      return;
    }
    document.addEventListener('htmx:afterSwap', function (e) {
      // Drawer fragment landed: slide it in, then snapshot the editors.
      if (e.target && e.target.id === 'drawer-root') {
        dash.drawer.slideIn(function (d) {
          captureSavedState(d);
          d.focus();
        });
        return;
      }
      // Row toggle landed: the fresh row is in the DOM — read its (new)
      // state for the toast and put focus back on the swapped-in switch.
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

  /* ---------- Delegated clicks (drawer content swaps dynamically) ---------- */

  function initClicks() {
    document.addEventListener('click', function (e) {
      var t;
      if ((t = e.target.closest('[data-ns-drawer-open]'))) {
        dash.drawer.opener(t); // htmx fetches the fragment via its hx-get
        return;
      }
      if (e.target.closest('[data-ns-drawer-close]') ||
          e.target.closest('[data-ns-drawer-backdrop]')) {
        dash.drawer.close();
        return;
      }
      if ((t = e.target.closest('[data-ns-remove-entry]'))) {
        var li = t.closest('li');
        var d = t.closest('.drawer');
        if (li) {
          li.parentNode.removeChild(li);
        }
        if (d) {
          clearError(d.querySelector('[data-ns-excl-error]'));
          updateSaveState(d);
        }
        return;
      }
      if ((t = e.target.closest('[data-ns-remove-mount]'))) {
        var li2 = t.closest('li');
        var d2 = t.closest('.drawer');
        if (li2) {
          li2.parentNode.removeChild(li2);
        }
        if (d2) {
          clearError(d2.querySelector('[data-ns-mount-error]'));
          updateSaveState(d2);
        }
        return;
      }
      if ((t = e.target.closest('[data-ns-add-entry]'))) {
        var d3 = t.closest('.drawer');
        if (d3) {
          addEntry(d3);
        }
        return;
      }
      if ((t = e.target.closest('[data-ns-add-mount]'))) {
        var d4 = t.closest('.drawer');
        if (d4) {
          addMountRow(d4);
        }
        return;
      }
      if ((t = e.target.closest('[data-ns-drawer-save]'))) {
        var d5 = t.closest('.drawer');
        if (d5) {
          saveDrawer(d5);
        }
        return;
      }
      if (e.target.closest('#ns-refresh')) {
        refreshRows();
      }
    });
    document.addEventListener('input', function (e) {
      var d = e.target.closest ? e.target.closest('.drawer') : null;
      if (d) {
        updateSaveState(d);
      }
    });
  }

  function init() {
    dash.initConfirmDialog();
    initClicks();
    initHtmxWiring();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
