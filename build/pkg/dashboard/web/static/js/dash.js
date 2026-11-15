/*
 * kubetrust dashboard shared page helpers (tasks 4-5): the pieces every
 * page's script needs — DOM/icon builders, toasts, the right-side drawer
 * (open/close/focus trap/Esc) with the per-namespace drawer's editors
 * (exclusions, mount paths, dirty-tracked save), and the native confirm
 * dialog behind hx-confirm. The drawer fragment is opened from both the
 * namespaces page (task 4) and the workloads page's Exclude action (task 5),
 * so its wiring lives here exactly once — loading it per page would
 * double-register the confirm dialog and slide-in handlers.
 * Loaded deferred before each page's script.
 * Trivial by design: el() + textContent, never innerHTML.
 */
(function () {
  'use strict';

  var TOAST_SUCCESS_MS = 5000; // DESIGN.md toast: success auto-dismisses…
  var TOAST_CLOSE_MS = 200;    // …matching --dur-base for the closing fade
  var DRAWER_CLOSE_MS = 220;   // just over --dur-base: slide-out, then unmount

  // Client-side entry validation — mirrors the server parser's acceptance
  // (canonical kind, non-empty name, optional trailing-* prefix glob). Bare
  // "*" is rejected here by design (the pinned UI regex requires a name).
  var ENTRY_RE = /^(Pod|Job|CronJob|Deployment|StatefulSet|DaemonSet)\/[A-Za-z0-9][A-Za-z0-9-]*(\*)?$/;

  // Saved editor state for the open drawer (dirty tracking for the Save
  // button) — re-snapshotted every time a drawer slides in.
  var savedEntries = [];
  var savedPaths = [];
  var saving = false;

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

  // Sprite icons are SVG — needs the SVG namespace when built client-side.
  function iconUse(id) {
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('class', 'icon');
    svg.setAttribute('aria-hidden', 'true');
    var use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    use.setAttribute('href', '/static/icons/icons.svg#' + id);
    svg.appendChild(use);
    return svg;
  }

  /* ---------- Toasts (terminal async feedback, DESIGN.md component 6) ---------- */

  // Success auto-dismisses after 5s; errors stay until dismissed and carry
  // the actionable server message. Announced via the stack's polite live
  // region plus role=status/alert on the toast itself.
  function toast(kind, msg) {
    var stack = $('toast-stack');
    if (!stack) {
      return;
    }
    var t = el('div', 'toast toast-' + kind);
    t.setAttribute('role', kind === 'error' ? 'alert' : 'status');
    t.appendChild(iconUse(kind === 'error' ? 'i-error' : 'i-check'));
    t.appendChild(el('span', 'toast-msg', msg));
    if (kind === 'error') {
      var b = el('button', 'icon-btn');
      b.type = 'button';
      b.setAttribute('aria-label', 'Dismiss');
      b.appendChild(iconUse('i-close'));
      b.addEventListener('click', function () {
        removeToast(t);
      });
      t.appendChild(b);
    } else {
      setTimeout(function () {
        removeToast(t);
      }, TOAST_SUCCESS_MS);
    }
    stack.appendChild(t);
  }

  function removeToast(t) {
    if (!t || !t.parentNode) {
      return;
    }
    t.classList.add('closing');
    setTimeout(function () {
      if (t.parentNode) {
        t.parentNode.removeChild(t);
      }
    }, TOAST_CLOSE_MS);
  }

  // {"error":"…"} is the dashboard's error contract (API + fragments alike).
  function serverMessage(xhr) {
    if (!xhr) {
      return 'request failed';
    }
    try {
      var out = JSON.parse(xhr.responseText);
      if (out && out.error) {
        return out.error;
      }
    } catch (e) { /* non-JSON body: fall through to the status */ }
    return 'request failed with status ' + xhr.status;
  }

  /* ---------- Drawer (right-side, Esc/backdrop close, focus trap) ---------- */

  var drawerOpener = null;   // element to restore focus to on close
  var drawerCloseTimer = null;
  var pendingFocus = null;   // one-shot selector: what the next slide-in focuses

  function drawerEl() {
    var root = $('drawer-root');
    return root ? root.querySelector('.drawer') : null;
  }

  // Request a focus target for the next drawer slide-in (e.g. the workloads
  // page's Exclude action lands on #ns-exclusions-editor). null clears a
  // stale request.
  function focusOn(selector) {
    pendingFocus = selector || null;
  }

  // Slides the fetched drawer fragment in: snapshot the editors (dirty
  // tracking baseline; drawers without editors snapshot empty), then focus
  // the requested target or the drawer itself.
  function slideInDrawer() {
    if (drawerCloseTimer) {
      clearTimeout(drawerCloseTimer);
      drawerCloseTimer = null;
    }
    var d = drawerEl();
    if (!d) {
      return null;
    }
    var backdrop = d.parentNode.querySelector('.drawer-backdrop');
    d.classList.add('open');
    if (backdrop) {
      backdrop.classList.add('open');
    }
    document.body.style.overflow = 'hidden'; // no page scroll behind the drawer
    captureSavedState(d);
    var target = null;
    if (pendingFocus) {
      target = d.querySelector(pendingFocus);
      pendingFocus = null;
    }
    if (target) {
      target.setAttribute('tabindex', '-1'); // focusable, announced by its heading
      target.focus();
    } else {
      d.focus(); // aside carries tabindex="-1"; labelledby announces the title
    }
    return d;
  }

  function closeDrawer() {
    var d = drawerEl();
    if (!d) {
      return;
    }
    var backdrop = d.parentNode.querySelector('.drawer-backdrop');
    d.classList.remove('open');
    if (backdrop) {
      backdrop.classList.remove('open');
    }
    document.body.style.overflow = '';
    pendingFocus = null; // a stale focus request must not survive the close
    var opener = drawerOpener;
    drawerOpener = null;
    drawerCloseTimer = setTimeout(function () {
      // Unmount only if nothing re-opened during the slide-out.
      var root = $('drawer-root');
      var cur = root && root.querySelector('.drawer');
      if (cur && !cur.classList.contains('open') && root) {
        root.textContent = '';
      }
    }, DRAWER_CLOSE_MS);
    if (opener && document.contains(opener)) {
      opener.focus({ preventScroll: true });
    }
  }

  function trapFocus(e, d) {
    if (e.key !== 'Tab') {
      return;
    }
    var focusables = d.querySelectorAll(
      'button:not(:disabled), input:not(:disabled), select:not(:disabled), [href]');
    if (!focusables.length) {
      return;
    }
    var first = focusables[0];
    var last = focusables[focusables.length - 1];
    if (e.shiftKey && document.activeElement === first) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault();
      first.focus();
    }
  }

  // Installed once: Esc closes the open drawer; Tab is trapped inside it
  // (the confirm dialog traps focus itself while open).
  document.addEventListener('keydown', function (e) {
    var d = drawerEl();
    if (!d || !d.classList.contains('open')) {
      return;
    }
    var dlg = $('confirm-dialog');
    if (dlg && dlg.open) {
      return;
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      closeDrawer();
      return;
    }
    trapFocus(e, d);
  });

  // Close/backdrop clicks, delegated once — the drawer chrome carries the
  // same attributes whichever page opened it.
  document.addEventListener('click', function (e) {
    if (!e.target.closest) {
      return;
    }
    if (e.target.closest('[data-ns-drawer-close]') ||
        e.target.closest('[data-wl-drawer-close]') ||
        e.target.closest('[data-ns-drawer-backdrop]') ||
        e.target.closest('[data-wl-drawer-backdrop]')) {
      closeDrawer();
    }
  });

  // The drawer fragment landed in #drawer-root (the only swap target that
  // mounts a drawer): slide it in.
  document.addEventListener('htmx:afterSwap', function (e) {
    if (e.target && e.target.id === 'drawer-root') {
      slideInDrawer();
    }
  });

  /* ---------- Namespace drawer editors: exclusions + mount paths ---------- */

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
    syncEmptyHint(d);
    updateSaveState(d);
  }

  // The server-rendered "No exclusions" hint is only honest while the list
  // really is empty: hide it the moment any entry chip (pending or existing)
  // is present, restore it when the last one goes. The hint element itself
  // exists only when the server saw no exclusions; with server-side entries
  // it was never rendered, so a no-op there is correct.
  function syncEmptyHint(d) {
    var hint = d.querySelector('[data-ns-empty-hint]');
    if (!hint) {
      return;
    }
    hint.hidden = d.querySelectorAll('li[data-ns-entry]').length > 0;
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
    var b = el('button', 'icon-btn');
    b.type = 'button';
    b.setAttribute('aria-label', 'Remove ' + entry);
    b.setAttribute('data-ns-remove-entry', '');
    b.appendChild(iconUse('i-close'));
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
    var li = el('li', 'ns-entry-item');
    li.setAttribute('data-ns-entry', entry);
    li.appendChild(el('span', 'mono', entry));
    li.appendChild(removeEntryButton(entry));
    var list = d.querySelector('.ns-entry-list[aria-label="Configured exclusions"]');
    if (!list) {
      return;
    }
    list.appendChild(li);
    nameIn.value = '';
    nameIn.focus();
    syncEmptyHint(d);
    updateSaveState(d);
  }

  function mountRowEl(path, subPath) {
    var li = el('li', 'ns-mount-row');
    li.setAttribute('data-ns-mount-row', '');
    var mp = el('input', 'input ns-mount-path');
    mp.type = 'text';
    mp.setAttribute('data-ns-mount-path', '');
    mp.setAttribute('aria-label', 'Mount path');
    mp.setAttribute('spellcheck', 'false');
    mp.setAttribute('autocomplete', 'off');
    mp.value = path;
    var sp = el('input', 'input ns-mount-sub');
    sp.type = 'text';
    sp.setAttribute('data-ns-sub-path', '');
    sp.setAttribute('aria-label', 'SubPath (optional)');
    sp.setAttribute('placeholder', 'optional');
    sp.setAttribute('spellcheck', 'false');
    sp.setAttribute('autocomplete', 'off');
    sp.value = subPath;
    var b = el('button', 'icon-btn');
    b.type = 'button';
    b.setAttribute('aria-label', 'Remove ' + (path || 'mount path'));
    b.setAttribute('data-ns-remove-mount', '');
    b.appendChild(iconUse('i-close'));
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
  // Success announces dash:drawer-saved so each page refreshes its own table
  // (the drawer is shared; the tables behind it are not).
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
        toast('success', 'Settings saved for ' + name + '.');
        document.dispatchEvent(new CustomEvent('dash:drawer-saved', { detail: { name: name } }));
        return;
      }
      var step = steps[idx++];
      putJSON(step.url, step.body).then(next, function (err) {
        setSaving(d, false);
        showError(step.err, err.message);
        toast('error', 'Could not save ' + step.label + ' for ' + name + ' — ' + err.message);
      });
    })();
  }

  // Editor clicks, delegated (drawer content swaps dynamically): add/remove
  // exclusion entries and mount rows, save.
  document.addEventListener('click', function (e) {
    var t;
    if ((t = e.target.closest('[data-ns-remove-entry]'))) {
      var li = t.closest('li');
      var d = t.closest('.drawer');
      if (li) {
        li.parentNode.removeChild(li);
      }
      if (d) {
        clearError(d.querySelector('[data-ns-excl-error]'));
        syncEmptyHint(d);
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
    }
  });

  // Editor input drives the dirty-tracked Save button.
  document.addEventListener('input', function (e) {
    var d = e.target.closest ? e.target.closest('.drawer') : null;
    if (d) {
      updateSaveState(d);
    }
  });

  /* ---------- Confirm dialog (htmx:confirm → native <dialog>) ---------- */

  // hx-confirm is routed here (guardrail 12 bans window.confirm): the
  // question — which names the affected objects — is shown verbatim, and
  // confirming issues the original request. The element's
  // data-confirm-label names the destructive action on the button.
  var pendingIssue = null;
  var confirmInitialized = false;

  function initConfirmDialog() {
    if (confirmInitialized) {
      return; // idempotent: page scripts share this module
    }
    var dlg = $('confirm-dialog');
    if (!dlg) {
      return;
    }
    confirmInitialized = true;
    $('confirm-accept').addEventListener('click', function () {
      var issue = pendingIssue;
      pendingIssue = null;
      dlg.close();
      if (issue) {
        issue(true);
      }
    });
    $('confirm-cancel').addEventListener('click', function () {
      dlg.close(); // close event drops pendingIssue: the request never fires
    });
    dlg.addEventListener('close', function () {
      pendingIssue = null;
    });
    document.addEventListener('htmx:confirm', function (e) {
      var elt = e.detail && e.detail.elt;
      if (!elt || !elt.hasAttribute('hx-confirm')) {
        return;
      }
      e.preventDefault();
      var issue = e.detail.issueRequest;
      if (!dlg.open) {
        $('confirm-question').textContent = e.detail.question || 'Are you sure?';
        $('confirm-accept').textContent =
          (elt.getAttribute('data-confirm-label') || 'Confirm');
        pendingIssue = issue;
        dlg.showModal();
        // Focus the safe action: Enter must never fire the destructive one.
        $('confirm-cancel').focus();
      }
    });
  }

  /* ---------- Exports ---------- */

  window.dash = {
    el: el,
    iconUse: iconUse,
    toast: toast,
    serverMessage: serverMessage,
    initConfirmDialog: initConfirmDialog,
    drawer: {
      el: drawerEl,
      slideIn: slideInDrawer,
      close: closeDrawer,
      // opener(el) records the element to restore focus to on close (and
      // drops any stale focus request the previous open left behind);
      // opener() reads it back. Pages call focusOn after opener when the
      // next drawer should land somewhere specific.
      opener: function (o) {
        if (o === undefined) {
          return drawerOpener;
        }
        drawerOpener = o;
        pendingFocus = null;
        return o;
      },
      focusOn: focusOn
    }
  };
})();
