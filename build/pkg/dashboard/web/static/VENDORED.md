# Vendored assets

All third-party UI assets are vendored here and embedded in the binary
(`go:embed` in `pkg/dashboard/web`). No CDN requests — offline clusters are a
real deployment target (spec §10.3 ban: no external asset loads).

| File | Project | Version | Source URL | SHA-256 |
|---|---|---|---|---|
| `htmx.min.js` | htmx.org | 1.9.12 | `https://unpkg.com/htmx.org@1.9.12/dist/htmx.min.js` | `449317ade7881e949510db614991e195c3a099c4c791c24dacec55f9f4a2a452` |
| `ext/sse.js` | htmx-ext-sse | 2.2.2 | `https://unpkg.com/htmx-ext-sse@2.2.2/sse.js` | `83eca6fa0611fe2b0bf1700b424b88b5eced38ef448ef9760a2ea08fbc875611` |
| `uplot.iife.min.js` | uPlot | 1.6.32 | `https://unpkg.com/uplot@1.6.32/dist/uplot.iife.min.js` | `19c8d4c6ad88929a79f4ae49d6f7161566dfd0ba3d15cc495e974f787eb78f1f` |
| `uplot.min.css` | uPlot | 1.6.32 | `https://unpkg.com/uplot@1.6.32/dist/uPlot.min.css` | `df630c6a8d6f8eeaff264b50f73ce5b114f646ffd9a0bb74f049b0a00135fa04` |

Upgrade policy: bump the version, re-download from the pinned URL, update the
SHA-256 and this table in the same commit.

Not vendored:

- `icons/icons.svg` — hand-drawn sprite (24px grid, 2px stroke) inspired by
  the Material Symbols style, maintained in-repo under `DESIGN.md`'s icon
  guardrails.
- Inter is NOT bundled: the font stack is `Inter, system-ui, …` — Inter is
  used only when the operator's machine has it locally; the system fallback
  is the designed default. No webfont download occurs.
