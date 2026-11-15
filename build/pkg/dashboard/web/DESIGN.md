# DESIGN.md — kubetrust admin dashboard

<!-- Design authority for phase-3 UI tasks (3–7). Captured via impeccable init
in an autonomous session: mode and tokens are binding from the admin dashboard
design spec (docs/superpowers/specs/2026-11-08-admin-dashboard-design.md §10,
§10.3) and the Portainer-style shell requirement. Guardrails at the bottom are
checkable rules — UI QA runs each as an assertion. -->

## Mode

**Operate.** The visitor (platform/k8s operator) completes tasks: check drift,
enable/disable namespaces, fix workloads, watch events. Scanability,
consistency, and operator expectations outrank expression. Brand lives in
precise details (tabular numerals, exact chips, steady 8px rhythm), not
decoration.

## Design language

Portainer-style admin shell (spec §10.1): fixed dark-navy sidebar + light
content by default; theme toggle flips the content column to full dark while
the sidebar stays navy. Dense operator tables (36–40px rows), status chips,
right-side drawers, stat cards. One accent blue; semantic colors strictly
reserved (see Usage rules).

## Tokens

Single source of truth is `tokens.css` (CSS custom properties). **No raw hex
outside `tokens.css`.** Both themes defined once: `:root` (light) +
`[data-theme="dark"]` overrides. The sidebar keeps its navy palette in both
themes via the `--sidebar-*` group.

### Color — light theme (`:root`, the toggle's secondary variant)

| Token | Value | Use |
|---|---|---|
| `--color-bg` | `#f2f2f3` | page background |
| `--color-surface` | `#ffffff` | cards, panels, table, header |
| `--color-surface-alt` | `#ececed` | table header row, hover fills |
| `--color-text` | `#222426` | primary text (AA 15.7:1 on surface) |
| `--color-text-muted` | `#5f6368` | secondary text, labels (AA 6.0:1 on surface, 5.4:1 on page bg) |
| `--color-border` | `#d5d6d7` | hairlines, table borders |
| `--color-border-strong` | `#8a8d90` | input borders, hovered hairlines |
| `--color-primary` | `#0e6b6b` | deep-teal action fills (AA 6.3:1 with white text) |
| `--color-primary-hover` | `#0a5656` | button hover |
| `--color-primary-soft` | `#dcf0f0` | selected chip/table row tint |
| `--color-on-primary` | `#ffffff` | text/icons on primary fills |
| `--color-link` | `#0b5c5c` | inline links (AA 7.8:1 on surface, 7.0:1 on page bg) |
| `--color-info-text` | `#0b5c5c` | info-chip text on primary-soft (AA 6.6:1) |

Semantic set (reserved — see Usage rules):

| Token | Text/icon | Chip bg | Chip border | Meaning |
|---|---|---|---|---|
| success | `--color-success` `#116933` | `#ddf3e4` | `#a3d9b7` | protected / ok |
| warning | `--color-warning` `#8a5a00` | `#fdf1d6` | `#ecd39a` | warning / expiry < 30 d |
| danger | `--color-danger` `#b3261e` | `#fbe5e3` | `#efb1ac` | error / missing / expiry < 7 d |
| neutral | `--color-neutral` `#5f6368` | `#ececee` | `#d5d6d7` | excluded / disabled |

### Color — dark theme (`[data-theme="dark"]`, the DEFAULT)

| Token | Value | Use |
|---|---|---|
| `--color-bg` | `#1e2124` | page background (neutral charcoal) |
| `--color-surface` | `#26292d` | cards, panels, table, header |
| `--color-surface-alt` | `#2d3034` | table header row, hover fills |
| `--color-text` | `#e9eaeb` | primary text (AA 11.9:1 on surface, 13.5:1 on bg) |
| `--color-text-muted` | `#a3a7ac` | secondary text (AA 6.0:1 on surface) |
| `--color-border` | `#383c41` | hairlines |
| `--color-border-strong` | `#4d5257` | input borders |
| `--color-primary` | `#1fa8a8` | bright-teal action fills (AA 5.8:1 with on-primary `#102020`) |
| `--color-primary-hover` | `#2bc0c0` | button hover |
| `--color-primary-soft` | `#10302f` | selected chip/row tint |
| `--color-on-primary` | `#102020` | near-black text/icons on the bright-teal fill |
| link accent | `#4fd1d1` (`--color-link`) | inline links (AA 7.8:1 on surface, 8.8:1 on page bg) |
| info chip text | `#4fd1d1` (`--color-info-text`) | info chip on primary-soft (AA 7.7:1) |

Semantic dark: success text `#56d364` on bg `#12351f` border `#1e5a30`;
warning text `#dbb457` on `#3a2d10` border `#6b5416`; danger text `#f2685f`
on `#3d1a18` border `#6e2c28`; neutral text `#a3a7ac` on `#2e3237` border
`#43474c`. Chips pair the color token with its `*-chip-bg` / `*-chip-border`
companions (`--color-success-chip-bg`, etc.) — never hand-mix.

### Danger action & backdrop (both themes)

Danger action is the destructive confirm-button fill; all values pass AA with
`--color-on-primary` (white) text. The dark theme keeps the light fill
(`#e5695e` failed AA at 3.22:1) and lightens on hover (dark-theme convention)
while staying AA.

| Token | Light | Dark | White-text AA |
|---|---|---|---|
| `--color-danger-action` | `#c93c37` | `#c93c37` | 5.02:1 both themes |
| `--color-danger-action-hover` | `#b02e26` | `#d0453d` | 6.43:1 light, 4.56:1 dark |

`--backdrop` (`rgb(16 24 32 / 0.45)` light, `rgb(0 0 0 / 0.55)` dark) dims the
page behind drawers/dialogs — a non-text overlay token with no AA text
requirement; text on top of it lives on the surface beneath.

### Color — sidebar (both themes, neutral dark charcoal)

| Token | Value | Use |
|---|---|---|
| `--sidebar-bg` | `#17191b` | sidebar fill (near-black charcoal, both themes) |
| `--sidebar-hover` | `#222528` | nav item hover |
| `--sidebar-active` | `#2e3237` | active nav item fill |
| `--sidebar-active-text` | `#ffffff` | active nav label (AA 13.0:1) |
| `--sidebar-text` | `#d3d5d8` | nav labels, logo text (AA 11.9:1) |
| `--sidebar-muted` | `#8f9398` | engine badge label (AA 5.7:1) |
| `--sidebar-border` | `#2c2f32` | separators, badge outline |

### Type

| Token | Value | Use |
|---|---|---|
| `--font-ui` | `"Inter", system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif` | everything except code |
| `--font-mono` | `ui-monospace, "SFMono-Regular", "Cascadia Mono", Menlo, Consolas, monospace` | YAML/PEM/glob/paths only |
| `--text-xs` | 12px / 16px, weight 500 | chips, meta, table footer |
| `--text-sm` | 13px / 18px | dense table cells, sidebar nav |
| `--text-md` | 14px / 20px | body, buttons, inputs, drawer labels |
| `--text-lg` | 16px / 24px, weight 600 | section headings, drawer titles |
| `--text-xl` | 20px / 28px, weight 600 | card titles, page sections |
| `--text-stat` | 28px / 34px, weight 600 | stat-card numbers |

- Counters, timestamps, ages, sizes: `font-variant-numeric: tabular-nums`
  (`.num` utility). Monospace only for YAML/PEM/glob entries.
- Weight ramp: 400 body, 500 labels/chips, 600 headings. Never below 400.

### Spacing (8px grid; 4px half-step only inside chips/icons/table cells)

| Token | Value |
|---|---|
| `--space-1` | 4px |
| `--space-2` | 8px |
| `--space-3` | 16px |
| `--space-4` | 24px |
| `--space-5` | 32px |
| `--space-6` | 48px |

Layout: `--sidebar-w: 224px` (collapses to `--sidebar-w-collapsed: 64px` under
1024px), `--header-h: 56px`, `--content-max: 1280px`, `--table-row-h: 40px`
(dense variant 36px).

### Radii, shadows, z-index, motion

| Token | Value |
|---|---|
| `--radius-sm` | 3px (chips, dots) |
| `--radius-md` | 4px (buttons, inputs, table corners) |
| `--radius-lg` | 8px (cards, drawers, toasts, dialogs) |
| `--radius-pill` | 999px (toggle track) |
| `--shadow-1` | `0 1px 2px rgb(16 24 32 / 0.08), 0 1px 3px rgb(16 24 32 / 0.10)` (cards) |
| `--shadow-2` | `0 4px 12px rgb(16 24 32 / 0.16)` (sticky header, popovers) |
| `--shadow-3` | `-8px 0 24px rgb(16 24 32 / 0.28)` (drawer over backdrop) |
| `--z-header` | 100 |
| `--z-backdrop` | 200 |
| `--z-drawer` | 210 |
| `--z-toast` | 300 |
| `--dur-fast` | 150ms |
| `--dur-base` | 200ms |
| `--ease-out` | `cubic-bezier(0.2, 0, 0, 1)` |

Component geometry tokens (all fixed dimensions; proportional units like %,
em, vw, ch and calc() of tokens are exempt): `--icon-size` 20px,
`--icon-size-sm` 16px, `--icon-size-lg` 32px, `--stroke-w` 2px,
`--chip-dot` 6px, `--drawer-w` 480px, `--toast-max-w` 360px,
`--toast-accent-w` 3px, `--dialog-max-w` 440px, `--measure` 40ch,
`--stat-card-min` 180px, `--toggle-w` 36px, `--toggle-h` 20px.

- All transitions 150–200ms ease-out (drawers, chips, htmx swaps, toggle,
  toast). Nothing in the UI animates longer than 250ms — the sole exemption
  is loading feedback (the spinner's rotation and the skeleton shimmer),
  which is state indication, not decorative motion, and both collapse under
  `prefers-reduced-motion`.
- Focus ring: `outline: 2px solid var(--color-primary); outline-offset: 2px`
  via `:focus-visible` only — never remove without replacement.
- `prefers-reduced-motion: reduce` → all transitions/animations 1ms, no
  shimmer.

## Usage rules

- Semantic colors are **reserved**: green = protected/ok, amber =
  warning/expiry < 30 d, red = error/missing/expiry < 7 d, gray =
  excluded/disabled. Nothing else may use them; primary blue is the only
  action color.
- Chips always pair color with a text label (never color-only status).
- WCAG AA contrast for all text and chips in both themes (values above chosen
  to pass; verify before adding new pairs).
- One accent (primary blue); no gradients or glow on functional controls.
- Icons: one vendored stroke set (`/static/icons/icons.svg` sprite), 24px
  grid, 2px stroke, `currentColor`. No emoji as UI icons, no icon mixing.
- Third-party surface is exactly: htmx, htmx SSE ext, uPlot (+ its css). No
  CSS frameworks, no CDN requests.

## Component inventory (build once, reuse everywhere)

Every component below is styled in `base.css` from tokens; no one-off
styling of these patterns elsewhere.

1. **stat-card** — icon + label + big tabular number + delta/trend line.
   States: populated, loading (skeleton shimmer), stale/error (muted value +
   stale dot).
2. **chip** — status pill: dot + text label; variants
   `chip-success|chip-warning|chip-danger|chip-neutral|chip-info`. States:
   static, filter-toggle (aria-pressed, primary-soft when active).
3. **table** — toolbar (search + filter-bar + actions), dense rows
   (`--table-row-h`), row hover, header checkbox column reserved for future
   bulk actions, row-action icon buttons (aria-label required). Four states
   mandatory: loading (skeleton rows), empty (with the action that fixes it),
   error (retry), populated.
4. **drawer** — right-side panel over backdrop; sticky footer (Cancel +
   primary); Esc + backdrop-click close; focus trapped while open; 200ms
   slide (`transform`, not `left`). Used for YAML/PEM viewers and editors.
5. **confirm-dialog** — native `<dialog>`; names the affected objects and
   their count; Cancel / destructive action; focus trap; Esc closes. Required
   for disable-namespace, exclude-workload, restart-rollout.
6. **toast** — bottom-right stack; success/error variants; error toasts carry
   an actionable message and stay until dismissed, success auto-dismiss 5s;
   announce via `role="status"` / `role="alert"`.
7. **toggle** — accessible switch (`role="switch"`, aria-checked, Enter/Space)
   for namespace enable/disable; hidden when readOnly; 150ms thumb motion.
8. **filter-bar** — kind dropdown, namespace dropdown, status chips, debounced
   (300ms) text search; drives htmx row-fragment GETs.
9. **empty-state** — icon + one-line cause + the action that fixes it (e.g.
   "no enabled namespaces — enable one").
10. **async feedback rule** — every async action gives feedback within 100ms
    (button spinner or optimistic row state) and a terminal toast.

## Layout contract (§10.1)

- Fixed sidebar (navy): "kubetrust" logo text, 7 nav items (sprite icon +
  label, active highlight), engine badge + version pinned at bottom; collapses
  to icons on narrow viewports.
- Header: page title (left), theme toggle (right, `aria-pressed`, persists
  `data-theme` in localStorage key `kubetrust-theme`).
- Content column: max-width 1280px, 8px-grid spacing; stat-card row, then
  panels with toolbars; drawers slide from the right.
- Default scheme: light content + dark sidebar; dark theme flips content only.

## Guardrails (checkable)

1. All colors/spacing/radii/shadows/font sizes come from `tokens.css`; grep
   finds no raw hex outside it. Exemptions: `tokens.css` itself, vendored
   third-party files (`uplot.min.css`), `icons.svg` (stroke-only sprite),
   `DESIGN.md` docs, and the `1024px` media-query breakpoint (CSS media
   conditions cannot consume `var()`).
2. 8px spacing grid; content column ≤1280px.
3. Tabular numerals on every counter/timestamp; monospace only on
   YAML/PEM/glob/path content.
4. One icon source: the sprite; no emoji icons; no mixed icon sets.
5. Semantic color usage table above is exhaustive — no other use of
   green/amber/red/gray semantics.
6. Chips: color + text always; AA contrast in both themes.
7. Tables implement loading/empty/error/populated states.
8. Async actions: feedback ≤100ms + terminal toast; errors actionable.
9. Destructive/state-changing actions confirm via confirm-dialog naming
   affected objects + count.
10. Focus-visible ring on all interactive elements; drawers/dialogs
    keyboard-navigable (Esc, focus trap); icon buttons have aria-labels;
    live regions `aria-live="polite"`.
11. Transitions 150–200ms ease-out; nothing >250ms; reduced-motion collapses
    them; SSE swaps in place with reserved row height (no layout shift).
12. No `alert()`/`confirm()`; no CSS frameworks; no gradients on functional
    controls; no CDN requests — assets vendored + embedded only.
13. uPlot for all time series (no second charting lib); every chart has axis
    labels/units and a data-table fallback.
14. No text in images.

## Amendment (2026-11-15, phase-3 final review)

The table component's reserved checkbox column (bulk-actions reservation) is **deliberately deferred** until a bulk-actions feature exists — shipping an empty checkbox column today is visual noise. When bulk actions land, reintroduce the column per the original spec (§10.1). This amendment is the deliberate decision, not an omission.
