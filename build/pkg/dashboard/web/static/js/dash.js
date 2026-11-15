/*
 * kubetrust dashboard shared page helpers (task 5): the pieces every page's
 * script needs — DOM/icon builders, toasts, the right-side drawer (open/
 * close/focus trap/Esc) and the native confirm dialog behind hx-confirm —
 * extracted from the namespaces page (task 4) so the workloads page (task 5)
 * reuses them unchanged. Loaded deferred before each page's script.
 * Trivial by design: el() + textContent, never innerHTML.
 */
(function () {
  'use strict';

  var TOAST_SUCCESS_MS = 5000; // DESIGN.md toast: success auto-dismisses…
  var TOAST_CLOSE_MS = 200;    // …matching --dur-base for the closing fade
  var DRAWER_CLOSE_MS = 220;   // just over --dur-base: slide-out, then unmount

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

  function drawerEl() {
    var root = $('drawer-root');
    return root ? root.querySelector('.drawer') : null;
  }

  // Slides the fetched drawer fragment in; onOpen (optional) replaces the
  // default whole-drawer focus so pages can land focus where their drawer
  // content needs it (e.g. the exclusions editor).
  function slideInDrawer(onOpen) {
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
    if (typeof onOpen === 'function') {
      onOpen(d);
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

  // Installed once by dash.js: Esc closes the open drawer; Tab is trapped
  // inside it (the confirm dialog traps focus itself while open).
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

  /* ---------- Confirm dialog (htmx:confirm → native <dialog>) ---------- */

  // hx-confirm is routed here (guardrail 12 bans window.confirm): the
  // question — which names the affected objects — is shown verbatim, and
  // confirming issues the original request. The element's
  // data-confirm-label names the destructive action on the button.
  var pendingIssue = null;

  function initConfirmDialog() {
    var dlg = $('confirm-dialog');
    if (!dlg) {
      return;
    }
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
      // opener(el) records the element to restore focus to on close;
      // opener() reads it back.
      opener: function (o) {
        if (o === undefined) {
          return drawerOpener;
        }
        drawerOpener = o;
        return o;
      }
    }
  };
})();
