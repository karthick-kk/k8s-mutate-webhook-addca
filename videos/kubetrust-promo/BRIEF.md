---
workflow: product-launch-video
flow: automation
storyboard: no
message: "Rotate your cluster's CA certificates without a single rebuild or reboot"
destination: youtube
aspect: 1920x1080
language: en
audience: platform engineers, SREs, and DevOps teams running Kubernetes
length: 60s
angle: demo
narration: yes
---

## Intent

A one-minute product demo that explains what kubetrust is and how it works,
anchored by a **sample deployment** — the flagship beat. kubetrust is a
Kubernetes mutating admission webhook that automatically injects a CA trust
bundle into pods in labeled namespaces, integrated with cert-manager
trust-manager. The user wants **fluid motions and animated graphics** to
explain the features: this is a motion-first technical explainer, not a
website tour. Confident, engineered, a little sleek — closer to a product
launch keynote than a blog post.

## Assets

- `../images/logo.svg` — the kubetrust wordmark/logo; closes the video and anchors the open.
- `../ARCHITECTURE.md` — source for the Store → Bundle → Inject flow and the
  trust-manager integration detail shown in the architecture beat.
- `../full_demo_presentation.html` — existing deck; reference for how the
  deployment is described (helm install, namespace label, verify) only.

## Customizations

- **Sample deployment is a first-class beat** (not a footnote): show the real
  `helm install`, `kubectl label namespace`, and `kubectl exec … ls /etc/ssl/certs/`
  verify — typed/animated, not static text.
- **Animated architecture diagram**: CA Secret → trust-manager Bundle CRD →
  ConfigMap trust bundle → webhook injects into a pod in a labeled namespace.
  A certificate "packet" travels the path with a fluid motion.
- **Zero-downtime emphasis**: a CA rotates and existing pods pick up the new
  bundle with no image rebuild and no restart.
- Feature callouts as kinetic type, paced to the voiceover.

## Notes

- Developer audience; keep terminology accurate (mutating webhook, admission
  controller, trust-manager, Bundle CRD, ConfigMap).
- No stock-photo aesthetics. Code + diagram + kinetic type.
- Signed out of HeyGen → local engines (Kokoro voice, MusicGen bed).
