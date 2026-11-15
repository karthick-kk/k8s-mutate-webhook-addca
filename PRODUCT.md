# Product

<!-- impeccable:product-schema 1 -->

<!-- Capture note (impeccable init, autonomous session): no live interview was
available, so every fact below is inferred from two explicit authorities — the
phase-3 dashboard-UI task brief and the admin dashboard design spec
(docs/superpowers/specs/2026-11-08-admin-dashboard-design.md) — rather than a
user interview. Facts not derivable from those documents are omitted, not
invented. -->

## Platform

web

## Stack

Existing codebase answers this (no user choice needed): Go webhook binary
(module `github.com/karthick-kk/k8s-mutate-webhook-addca`), server-rendered
`html/template` pages embedded via `go:embed`, htmx + SSE extension + uPlot
vendored and embedded, hand-rolled CSS driven by one token file. No CSS
framework, no CDN requests — offline clusters are a real deployment target.

## Users

Platform / Kubernetes operators administering the kubetrust trust-bundle
injection engine. They reach the dashboard through `kubectl port-forward` or
`kubectl proxy` against a ClusterIP service, frequently on air-gapped or
network-restricted clusters, and already know Portainer-style admin consoles.

## Product Purpose

The dashboard is the operator console for kubetrust: it shows which namespaces
receive the injected trust bundle, which workloads are protected / missing /
excluded, trust-bundle health and expiry, live admission events, and the UI
action audit log; it enables/disables namespaces, edits exclusions and mount
paths, restarts rollouts, and excludes workloads. Success is an operator
answering "is every enabled namespace's workload actually receiving the
current trust bundle?" and fixing drift in seconds, without kubectl.

## Positioning

It is not a generic k8s dashboard: it is the control surface for one opinionated
mechanism — sidecar-less trust-bundle injection driven by namespace annotations
— with drift classification (Protected / Missing / Excluded) and remediation
(restart, exclude, enable) built around that mechanism.

## Operating Context

- Deployed by Helm chart alongside the webhook; dashboard defaults to
  ClusterIP plain HTTP, accessed via port-forward/proxy; Ingress/Contour
  exposure is opt-in with user-supplied TLS and auth.
- Two engine modes: `webhook` (default) and `map` (k8s >= 1.36); UI shows an
  engine badge and degrades admission widgets in MAP mode.
- Read-only mode (`dashboard.readOnly: true`) hides write affordances and 403s
  writes; audit records source IP only (no user identity — network-secured
  access is the identity boundary).
- SSE streams live admission events; htmx swaps partials; all requests are
  same-origin (writes additionally require `Content-Type: application/json`).

## Capabilities and Constraints

- Seven pages: Overview, Namespaces, Workloads, Trust Bundle, Events, Audit,
  Settings (spec §10.2); single API surface at :8680 (spec §11).
- Write endpoints validate server-side and return 400 with field-level
  messages; invalid query filter values answer with empty result sets.
- Constraints: no CDN requests (embedded assets only), no CSS frameworks, no
  `alert()`/`confirm()`, WCAG AA contrast in both themes, 8px spacing grid,
  content column ~1280px, one vendored stroke-icon SVG set (no emoji icons).
- Explicitly undecided: multi-user identity/authN (out of scope this phase;
  network security is the boundary).

## Brand Commitments

- Name: "kubetrust" (lowercase logo text in the sidebar).
- Design language mimics Portainer (spec §10.1): dark navy sidebar + light
  content by default, full dark mode via theme toggle; operator density
  (compact tables, chips, drawers). This is a binding visual reference chosen
  by the spec.

## Evidence on Hand

- Authoritative spec: `docs/superpowers/specs/2026-11-08-admin-dashboard-design.md`
  (§10 UI, §10.3 guardrails, §11 API, §14 chart).
- Phase-2 backend implemented under `build/pkg/dashboard/` (API + SSE +
  metrics + audit); phase-3 plan under
  `docs/superpowers/plans/2026-11-15-phase3-dashboard-ui.md`.
- No testimonials, screenshots, or marketing assets exist — none may be
  fabricated.

## Product Principles

1. Operator speed over expressiveness: scanability, consistent density, and
   predictable patterns outrank novelty (Operate mode).
2. Truthful status: every status pairs a color with a text label; live data
   updates in place without layout shift; stale/degraded states are shown
   honestly (fail-open engine, honest audit limitations).
3. Offline-first: every asset embedded; the UI must fully function with no
   external network.
4. Safety on writes: destructive actions confirm with affected-object counts;
   read-only mode removes the affordances, not just the permission.

## Accessibility & Inclusion

- WCAG AA contrast for text and status chips in both themes (spec §10.3).
- Visible focus rings; keyboard-navigable tables/drawers/dialogs (Esc closes,
  focus traps in dialogs); icon buttons carry aria-labels; live regions use
  `aria-live="polite"`; `prefers-reduced-motion` collapses transitions.
