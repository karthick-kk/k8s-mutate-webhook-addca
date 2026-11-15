/*
 * kubetrust settings page behaviors (task 6): the trust-bundle card's refresh
 * affordance. Engine, access mode and version are fixed per replica, but the
 * bundle ConfigMap can be provisioned or rotated while the page is open —
 * refresh re-reads it through /api/bundle (the same payload the Trust Bundle
 * page renders) and updates the card in place. 404/503 degrade to the same
 * "not configured" state the server rendered. dash.js provides the toasts;
 * loaded deferred before this script.
 * Trivial by design: textContent + classes, never innerHTML.
 */
(function () {
  'use strict';

  function $(sel) {
    return document.querySelector(sel);
  }

  function setBusy(on) {
    var btn = $('set-refresh');
    if (!btn) {
      return;
    }
    btn.disabled = on;
    if (on) {
      btn.setAttribute('aria-busy', 'true');
    } else {
      btn.removeAttribute('aria-busy');
    }
  }

  function renderConfigured(info) {
    var name = $('[data-set-bundle-name]');
    var meta = $('[data-set-bundle-meta]');
    var rv = $('[data-set-bundle-rv]');
    var chip = $('[data-set-bundle-state]');
    var hint = $('[data-set-bundle-hint]');
    if (name) {
      name.textContent = info.configMapName || '—';
    }
    if (meta) {
      // Rebuilt node-by-node (textContent on each — never innerHTML) so the
      // key filename keeps its mono span after a refresh.
      meta.textContent = '';
      meta.appendChild(dash.el('span', null, 'namespace ' + (info.namespace || '—') + ' · key '));
      meta.appendChild(dash.el('span', 'mono', info.configMapKey || '—'));
      meta.appendChild(dash.el('span', null, ' · ' + (info.certCount || 0) + ' certs'));
    }
    if (rv) {
      rv.textContent = 'last changed: resourceVersion ' + (info.resourceVersion || '—');
    }
    if (chip) {
      chip.hidden = true;
    }
    if (hint) {
      hint.hidden = true;
    }
  }

  function renderNotConfigured(hintText) {
    var name = $('[data-set-bundle-name]');
    var meta = $('[data-set-bundle-meta]');
    var rv = $('[data-set-bundle-rv]');
    var chip = $('[data-set-bundle-state]');
    var hint = $('[data-set-bundle-hint]');
    if (name) {
      name.textContent = '—';
    }
    if (meta) {
      meta.textContent = '';
    }
    if (rv) {
      rv.textContent = '';
    }
    if (chip) {
      chip.hidden = false;
    }
    if (hint) {
      hint.hidden = false;
      hint.textContent = hintText;
    }
  }

  function fail(msg) {
    dash.toast('error', 'Could not refresh the trust bundle state — ' + msg + '.');
  }

  function refreshBundle() {
    setBusy(true);
    fetch('/api/bundle', { headers: { Accept: 'application/json' } }).then(function (resp) {
      if (resp.ok) {
        // Return the parse promise so the busy state clears only after the
        // card actually updated.
        return resp.json().then(function (info) {
          renderConfigured(info || {});
          dash.toast('success', 'Trust bundle state refreshed.');
        }, function () {
          fail('the bundle payload was unreadable');
        });
      }
      if (resp.status === 404) {
        renderNotConfigured('No trust bundle ConfigMap found — check CA_CONFIGMAP_NAMESPACE, ' +
          'CA_CONFIGMAP_NAME and CA_CONFIGMAP_KEY, or provision the bundle via the chart.');
        return;
      }
      if (resp.status === 503) {
        renderNotConfigured('The bundle reader is not configured — set CA_CONFIGMAP_NAMESPACE ' +
          '(with CA_CONFIGMAP_NAME / CA_CONFIGMAP_KEY), then restart.');
        return;
      }
      fail('request failed with status ' + resp.status);
    }, function () {
      fail('the dashboard could not reach the cluster API');
    }).then(function () {
      setBusy(false);
    });
  }

  function init() {
    if (!window.dash) {
      return; // dash.js always loads first; defensive only
    }
    var btn = $('set-refresh');
    if (btn) {
      btn.addEventListener('click', refreshBundle);
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
