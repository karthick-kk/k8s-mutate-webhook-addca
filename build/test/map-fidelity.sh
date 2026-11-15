#!/bin/bash
# Transcription fidelity guard: deep-compares the chart's rendered MAP
# policies/bindings against the YAML pinned in the CEL spike (run after any
# CEL or template edit).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SPIKE="$REPO_ROOT/docs/superpowers/spikes/2026-11-15-map-cel-spike.md"
CHART="$REPO_ROOT/chart"

command -v helm >/dev/null || { echo "helm not found" >&2; exit 1; }
command -v python3 >/dev/null || { echo "python3 not found" >&2; exit 1; }
python3 -c 'import yaml' 2>/dev/null || { echo "python3 PyYAML required" >&2; exit 1; }
[ -f "$SPIKE" ] || { echo "spike not found: $SPIKE" >&2; exit 1; }

RENDER="$(mktemp)"
trap 'rm -f "$RENDER"' EXIT
# Plain helm template never discovers APIs; --api-versions simulates the 1.36
# cluster so the capabilities guard renders the positive path.
helm template fidelity "$CHART" \
  --api-versions admissionregistration.k8s.io/v1/MutatingAdmissionPolicy \
  --set engine.mode=map > "$RENDER"

python3 - "$SPIKE" "$RENDER" <<'PYEOF'
"""Deep-compare the spike's pinned MAP YAML blocks with the helm render."""
import difflib
import re
import sys
import yaml

spike_path, render_path = sys.argv[1], sys.argv[2]
text = open(spike_path).read()

blocks = [m.group(1) for m in re.finditer(r"^```yaml\n(.*?)^```$", text, re.M | re.S)]
spike_docs = []
for body in blocks:
    for doc in yaml.safe_load_all(body):
        if doc is not None and str(doc.get("kind", "")).startswith("MutatingAdmissionPolicy"):
            spike_docs.append(doc)

render_docs = []
for raw in open(render_path).read().split("\n---\n"):
    raw = re.sub(r"^# Source:.*$\n?", "", raw.strip(), flags=re.M)
    if not raw:
        continue
    doc = yaml.safe_load(raw)
    if doc and str(doc.get("kind", "")).startswith("MutatingAdmissionPolicy"):
        doc.get("metadata", {}).pop("labels", None)   # chart-added metadata is
        doc.get("metadata", {}).pop("annotations", None)  # not part of the CEL
        render_docs.append(doc)

ok = len(spike_docs) == len(render_docs)
for i, want in enumerate(spike_docs):
    name = f"{want.get('kind')}/{want['metadata'].get('name')}"
    if i >= len(render_docs):
        print(f"MISSING in render: {name}")
        ok = False
        continue
    got = render_docs[i]
    if got == want:
        print(f"OK  {name}")
        continue
    ok = False
    print(f"DIFF {name}")
    a = yaml.safe_dump(want, sort_keys=False).splitlines()
    b = yaml.safe_dump(got, sort_keys=False).splitlines()
    print("\n".join("   " + l for l in difflib.unified_diff(a, b, "spike", "chart", lineterm="", n=1)))
for extra in render_docs[len(spike_docs):]:
    ok = False
    print(f"EXTRA in render: {extra.get('kind')}/{extra['metadata'].get('name')}")

print(f"spike docs: {len(spike_docs)}  render docs: {len(render_docs)}")
sys.exit(0 if ok else 1)
PYEOF
