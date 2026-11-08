---
format: 1920x1080
duration: 61s
message: "Rotate your cluster's CA certificates without a single rebuild or reboot"
arc: Hook → Problem → Product intro → Architecture → Demo (install → label → verify) → Zero-downtime benefit → CTA → Brand
audience: platform engineers, SREs, and DevOps teams running Kubernetes
mode: autonomous
music: confident minimal tech underscore
---

## Frame 1 — Hook

- scene: A CA badge rotates and a wave of red "rebuild" alerts ripples across a pod grid
- voiceover: "Your CA just rotated. Now rebuild every image — and restart every pod."
- duration: 5.7s
- poster: 2.5s
- transition_in: cut
- status: animated
- src: compositions/frames/01-hook.html
- type: hook
- persuasion: Pain agitation
- beat: anxiety → urgency
- blueprint: kinetic-type-beats (Adapt)
- focal: the headline beat block (no raster asset in this frame)
- roles: pod-grid = background (drawn, dim behind type) · CA badge = supporting (drawn, gold)
- sfx: impact-bass-1, riser

Cold open on the pain. A gold CA certificate chip spins; behind it a grid of pods
flashes red "REBUILD REQUIRED". The line lands phrase by phrase.


Adapt: multi-beat statement build; beats 2–3 carry non-text payloads (the red pod-grid ripple, the tipping rows). Signature move kept: each beat lands ALONE center-stage and clears before the next.
Scene 1 (0.0–2.0s): cream ground; "Your CA just rotated." arrives dead-center via hard-cut
flash-in (no fade) while a gold CA badge snap-rotates 90°→rest above the line — centered hero
template, type ≥ 3× the badge, 2 depth layers. VO: "Your CA just rotated."
Scene 2 (2.0–3.8s): beat 2 "Now rebuild every image" slam-swaps in place (hard cut, slight
scale-drop settle) as the pod grid behind flips tile-by-tile to red REBUILD REQUIRED — the
ripple expands outward from center (stagger by ring index); grid dimmed to ~35% so type
dominates. VO: "Now rebuild every image —"
Scene 3 (3.8–5.2s): beat 3 "and restart every pod." hard-cuts in; the pod rows tip flat like
dominoes (rotateX stagger, left→right) under the line. VO: "and restart every pod."
Scene 4 (5.2–5.7s): hold — red grid dim, line holds still; at most subtle jitter on the badge.

## Frame 2 — Problem

- scene: A single clock/downtime counter ticks up over a cluster going dark
- voiceover: "CA rotation shouldn't mean downtime. But today, it does."
- duration: 5.0s
- poster: 3s
- transition_in: blur-crossfade
- status: animated
- src: compositions/frames/02-problem.html
- type: pain_point
- persuasion: Negative contrast
- beat: frustration
- blueprint: kinetic-type-beats (Adapt)
- focal: the "downtime" hero word + the counter (both drawn; no raster asset)
- roles: cluster-node ring = background (drawn, dims) · counter = supporting (drawn)
- sfx: riser, click-soft

Establish the cost. "shouldn't mean downtime" resolves, then "But today, it
does" drops the counter and the dark cluster.


Adapt: two-statement relay, slow tempo; beat 2 carries the non-text payload (live downtime counter + dimming cluster ring). Signature move kept: each statement lands alone on a bare canvas.
Scene 1 (0.0–2.2s): "CA rotation shouldn't mean downtime." builds word-by-word centered
(per-word staggered reveal, smooth long-tail settle); as the VO hits it, "downtime" snaps to
negative red with a drawn underline sweep. Centered template, generous silence (~55%).
Scene 2 (2.2–3.9s): statement 2 "But today, it does." hard-cuts in larger beneath/after the
first line recedes; a downtime counter starts ticking 0:00 upward in negative red tabular
numerals (count-up) while a ring of small cluster nodes around the frame dims node-by-node
(staggered opacity → 0.15). VO: "But today, it does."
Scene 3 (3.9–5.0s): hold — counter keeps its climb, everything else still; the pain reads
on screen (a deliberate held beat).

## Frame 3 — Product intro

- scene: kubetrust wordmark + logo seal assemble center-frame over a calm cobalt field
- voiceover: "Introducing kubetrust. A Kubernetes webhook that injects your CA bundle — automatically."
- duration: 6.6s
- poster: 3s
- transition_in: zoom-through
- status: animated
- src: compositions/frames/03-intro.html
- type: product_intro
- persuasion: Show-don't-tell proof (reveal mechanism in the name)
- beat: clarity → control
- blueprint: kinetic-type-beats (Adapt)
- focal: assets/logo.svg — the kubetrust certificate+helm seal
- roles: logo.svg = cutout (hero lockup element) · sub-line = supporting (type)
- sfx: sparkle

The turn. The seal draws in, the wordmark completes. "automatically" is the
promise word — it glows.


Adapt: Product_Intro name-drop variant; the final beat resolves on the logo lockup instead of a bare wordmark. Signature move kept: hard-cut name-drop resolving on the brand.
Scene 1 (0.0–2.0s): cream ground with the cover atmosphere (3×3 cobalt dot grid, faint);
"Introducing" enters with a per-word staggered reveal, then the "kubetrust" wordmark lands as
the payoff word (smooth spring settle, no overshoot bounce) while the logo seal slides in from
the right of the name to complete the lockup — centered hero, lockup ≥ 45% width. VO:
"Introducing kubetrust."
Scene 2 (2.0–4.6s): the sub-line "A Kubernetes webhook that injects your CA bundle" reveals
word-by-word beneath the lockup (Inter muted body, per-word stagger timed to the VO).
Scene 3 (4.6–6.0s): "automatically." lands as its own beat — keyword glow blooms on the word
with a left→right underline draw; the seal gives one soft glow pulse in answer. VO:
"automatically."
Scene 4 (6.0–6.6s): hold — lockup + glowing word read clean and still.

## Frame 4 — Architecture

- scene: Store → Bundle → Inject flow diagram; a CA "packet" travels the path
- voiceover: "Store your CAs in a Secret. trust-manager bundles them. kubetrust injects them into every labeled pod."
- duration: 7.9s
- poster: 4s
- transition_in: crossfade
- status: animated
- src: compositions/frames/04-architecture.html
- type: feature_showcase
- persuasion: Friction reduction (make the mechanism legible)
- beat: curiosity → clarity
- blueprint: camera-journey (Adapt)
- focal: the traveling CA packet (gold certificate chip, drawn from the architecture's flow)
- roles: architecture.svg = supporting (base plate for node geometry — redraw as clean cream/cobalt nodes per frame.md, do not paste the raw SVG full-bleed)
- sfx: whoosh, ping

Three stations light up in sequence as the VO names them. A gold certificate
packet travels Secret → trust-manager → webhook → pod.


Adapt, sub-shape B cursorless flight: one oversized flow world, a single virtual camera travels station to station as the VO names them. Signature move kept: the travel itself carries the narrative; every leg is motivated by the reveal it lands on.
Scene 1 (0.0–2.4s): camera opens TIGHT on station 1 — the Secret (a gold CA document chip on
a tinted card) at the left third of an oversized world; the connecting path stub draws out
rightward (svg-path-draw). The gold CA packet ignites on the chip (glow bloom). Layered-depth,
3 layers. VO: "Store your CAs in a Secret."
Scene 2 (2.4–4.6s): camera pans right and settles on station 2 — trust-manager Bundle node;
the packet rides the drawn path to it; the Bundle node lights cobalt and its ConfigMap chip
composes from two merging parts (system CAs + custom CA). VO: "trust-manager bundles them."
Scene 3 (4.6–7.4s): camera travels the last legs — station 3 (kubetrust webhook, the one
solid cobalt node) where the packet pulses through, then station 4 (a pod tile inside a
namespace frame whose `kubetrust=enabled` label chip glows cobalt); the packet lands inside
the pod and a small `/etc/ssl/certs` mount badge snaps in beneath it. VO: "kubetrust injects
them into every labeled pod."
Scene 4 (7.4–7.9s): camera at rest on the completed flow; hold.

## Frame 5 — Demo: install

- scene: A terminal window; `helm install kubetrust` types and returns "deployment complete"
- voiceover: "helm install kubetrust — and you're live."
- duration: 7.0s
- poster: 4s
- transition_in: push-slide LEFT
- status: animated
- src: compositions/frames/05-install.html
- type: feature_showcase
- persuasion: Show-don't-tell proof (the actual command, run)
- beat: ease
- blueprint: prompt-type-submit-generate (Adapt)
- focal: the terminal window (drawn, mono type)
- roles: terminal = supporting (hero surface) · resource rows = background (inside terminal)
- sfx: typing, chime
- handoff_out: terminal window stays at center — window center (960, 500)px, scale 1.0, opacity 1.0, camera locked; scroll settled at the bottom of the install output; command prompt line empty with caret blinking at rest.

The sample deployment, step one. The helm line types character by character,
then the resource rows stream in and a check lands.


Override of the drafted cursor-ui-demo: this is the keyboard driving a terminal, no cursor clicks — full generate loop compressed (command types → status theater → green receipt). Terminal world frame 1 of 3.
Scene 1 (0.0–0.6s): the terminal window (tinted card, JetBrains Mono chrome) springs in
centered — one short smooth settle; prompt line ready, caret blinks. Centered template,
terminal ≥ 40% of canvas.
Scene 2 (0.6–2.6s): `helm install kubetrust` types character-by-character behind the blinking
caret; the VO overlaps the typing. VO: "helm install kubetrust —"
Scene 3 (2.6–4.6s): submit fires (enter flick on the caret): resource rows cascade in
(NAME/READY/STATUS — webhook, trust-manager), each row popping in sequentially; the status
column flips to green "deployed" as the rows land.
Scene 4 (4.6–5.6s): a green "deployment complete" check lands under the output (check stamp +
soft glow) as the session settles. VO: "and you're live."
Scene 5 (5.6–7.0s): hold — terminal session persists for reading; only the caret blinks.

## Frame 6 — Demo: label

- scene: `kubectl label namespace production kubetrust=enabled`; a namespace chip lights up with a webhook link
- voiceover: "Label your namespaces. kubetrust=enabled."
- duration: 6.0s
- poster: 3.5s
- transition_in: crossfade
- status: animated
- src: compositions/frames/06-label.html
- type: feature_showcase
- persuasion: Feature-to-benefit translation (label = scope)
- beat: control
- blueprint: prompt-type-submit-generate (Adapt)
- focal: the `production` namespace chip flipping to enabled (drawn)
- roles: terminal = supporting (same session window) · namespace chips = supporting (docked panel) · webhook node = background (small, right)
- sfx: pop, click-soft
- handoff_in: terminal window EXACTLY as frame 5 left it — window center (960, 500)px, scale 1.0, opacity 1.0, camera locked; bottom of scroll shows the install receipt; caret blinking.
- handoff_out: terminal window unchanged — center (960, 500)px, scale 1.0, opacity 1.0; the docked namespace panel holds open at right (center ≈ (1560, 480)px, opacity 1.0).

Step two. The label command types; the `production` namespace badge flips from
grey to cobalt "enabled", a connector line draws to the kubetrust webhook.


Override: instant-result variant — the command types, the machine answers by flipping the namespace chip. Terminal world frame 2 of 3.
Scene 1 (0.0–0.7s): the SAME terminal session (no re-entrance animation — the window simply
persists at the handoff pose); prompt clears to a fresh line, caret blinking.
Scene 2 (0.7–2.6s): `kubectl label namespace production kubetrust=enabled` types
character-by-character. VO: "Label your namespaces."
Scene 3 (2.6–4.2s): a namespace panel is docked at the terminal's right (default · production
· staging chips, grey): the `production` chip flips grey→cobalt "enabled" (in-place scale-swap
flip) exactly as the VO says "kubetrust=enabled"; a thin connector line draws from the chip to
a small kubetrust webhook node (svg-path-draw).
Scene 4 (4.2–6.0s): hold — panel and chip read; the connector gives ONE bounded pulse.

## Frame 7 — Demo: verify

- scene: A pod deploys; `kubectl exec test-nginx -- ls /etc/ssl/certs` reveals the injected bundle
- voiceover: "Deploy a pod. ls /etc/ssl/certs — the new bundle is already there."
- duration: 7.2s
- poster: 4.5s
- transition_in: crossfade
- status: animated
- src: compositions/frames/07-verify.html
- type: benefit_highlight
- persuasion: Show-don't-tell proof (the receipt)
- beat: relief + trust
- blueprint: prompt-type-submit-generate (Adapt)
- focal: the highlighted `trust-bundle.pem` output row
- roles: terminal = supporting (same session window) · pod tile = supporting (docked panel)
- sfx: typing, ping
- handoff_in: terminal window EXACTLY as frame 6 left it — center (960, 500)px, scale 1.0, opacity 1.0, camera locked; namespace panel still docked right at (1560, 480)px, opacity 1.0.

Step three — the proof. The exec command types, output streams, and
`trust-bundle.pem` highlights as the money shot.


Override: streaming-output variant — the exec command runs, output streams, and the frame pivots to the receipt row. Terminal world frame 3 of 3.
Scene 1 (0.0–1.2s): same terminal session; `kubectl run test-nginx --image=nginx` types fast
and a small pod tile pops in docked beside the terminal (spring settle). VO: "Deploy a pod."
Scene 2 (1.2–3.2s): `kubectl exec test-nginx -- ls /etc/ssl/certs` types; output streams line
by line (ca-certificates.crt, system pem rows…) with a gentle in-card scroll following the
newest line. VO: "ls /etc/ssl/certs"
Scene 3 (3.2–5.6s): `trust-bundle.pem` lands as the highlighted row — cobalt split-highlight
left rule + one soft glow — exactly as the VO says "the new bundle is already there"; the pod
tile's volumeMount badge draws its check.
Scene 4 (5.6–7.2s): hold on the receipt; subtle jitter at most.

## Frame 8 — Zero-downtime

- scene: An old CA badge morphs into a new one while running pods keep serving; a "0 downtime" stat holds
- voiceover: "Rotate your CA. No rebuild. No restart. Zero downtime."
- duration: 6.0s
- poster: 4s
- transition_in: blur-crossfade
- status: animated
- src: compositions/frames/08-zero-downtime.html
- type: benefit_highlight
- persuasion: Risk reversal (removes the fear from the opening hook)
- beat: peace of mind → power
- blueprint: grid-card-assemble (Adapt)
- focal: the "Zero downtime" hero card (with the 0-stat count-up)
- roles: CA badge old/new = supporting (drawn, left anchor) · pod row = background (drawn, stays green) · value cards = focal (right 2×2 grid)
- sfx: pop, sparkle

The payoff that directly answers the hook. The CA badge crossfades old→new;
pods stay green the whole time; "Zero downtime" lands big.


Adapt: four value phrases as tinted cards self-assembling into a 2×2 grid, final card hero-lit; the CA badge morph + green pod row play as the left anchor. Signature move kept: staggered cascade into slots, then hold.
Scene 1 (0.0–1.1s): asymmetric 60/40 — left anchor: a gold CA badge (dated "old") scale-swaps
to a cobalt "new" badge in place while a row of small pod dots beneath it stays green
(live pulse); right side: empty 2×2 slot grid. VO: "Rotate your CA."
Scene 2 (1.1–2.0s): "No rebuild" card slides a short distance into slot 1 (staggered
assemble, low drama). VO: "No rebuild."
Scene 3 (2.0–2.9s): "No restart" card lands slot 2. VO: "No restart."
Scene 4 (2.9–4.5s): "Zero downtime" card pops into the hero slot — larger, cobalt numeral
"0" counting up beside the words, one soft glow bloom behind it. VO: "Zero downtime."
Scene 5 (4.5–6.0s): hold — badge, green pods, and all four cards read clean and STILL.

## Frame 9 — CTA

- scene: The architecture collapses into the logo; the install command re-types as the call
- voiceover: "Add kubetrust to your cluster today."
- duration: 6.0s
- poster: 4s
- transition_in: crossfade
- status: animated
- src: compositions/frames/09-cta.html
- type: cta
- persuasion: Friction reduction (one command to start)
- beat: motivation → urgency-to-act
- blueprint: prompt-type-submit-generate (Reproduce)
- focal: the terminal pill with the typed install command
- roles: logo.svg = supporting (anchors beside the pill) · headline = supporting (demotes)
- sfx: whoosh-short, click-soft

The ask. Logo anchors the frame, the install command types under it.


Reproduce: the CTA install-command end card — headline demotes, a terminal pill springs in and stretches wide, the install command types and holds with a blinking caret.
Scene 1 (0.0–1.6s): "Add kubetrust to your cluster today." reveals word-by-word, centered,
near-black h2 on cream (closing atmosphere: faint concentric rings). VO lands across it.
Scene 2 (1.6–2.6s): the headline DEMOTES — scales ~50%, desaturates to muted, lifts upward —
while a terminal pill springs in below and stretches horizontally to a wide card; the logo
seal parks at its left end.
Scene 3 (2.6–4.2s): `helm install kubetrust` types inside the pill character-by-character,
caret blinking; quiet low-contrast metadata fades in beneath ("k8s 1.19+ · helm 3.0+ ·
trust-manager bundled" — README-derived facts only).
Scene 4 (4.2–6.0s): hold — only the caret blinks; the end card reads.

## Frame 10 — Brand outro

- scene: kubetrust seal + wordmark lockup, held on the calm cobalt field
- voiceover: "kubetrust."
- duration: 4.0s
- poster: 2.5s
- transition_in: crossfade
- status: animated
- src: compositions/frames/10-outro.html
- type: branding
- persuasion: Authority by association
- beat: confidence
- blueprint: logo-assemble-lockup (Adapt)
- focal: assets/logo.svg — the kubetrust wordmark/seal lockup
- roles: logo.svg = cutout (hero) · underline = supporting (accent)
- sfx: sparkle

Clean close. The lockup resolves and holds; a single breath of music.


Adapt: parts-assembly × settled-reveal — the mark draws itself on stroke-by-stroke, the wordmark completes the lockup, then a long still hold carries the final ~40% of the frame. Signature move kept: the mark comes to exist on screen and resolves into a centered lockup.
Scene 1 (0.0–1.2s): cream + closing atmosphere (concentric closing rings, faint); the logo
seal draws on stroke-by-stroke (svg-path-draw) center-left of the lockup position as the VO
says "kubetrust."
Scene 2 (1.2–2.4s): the wordmark "kubetrust" completes the lockup beside the mark
(letters slide-in left→right), and a cobalt accent underline sweeps beneath it.
Scene 3 (2.4–4.0s): hold — the centered lockup holds dead static to the final frame.


> Durations note: sync-durations ran (mechanical, VO-exact) and was then restored to
> `max(story estimate, VO + 0.2s)` per frame — every frame keeps ≥0.2s of tail after its
> narration (VO always fits) and the demo/blueprint frames keep the room their typing and
> hold beats need (F5/F9/F10 would be 2.9/2.4/1.1s VO-exact, below their blueprints' viable
> minimums). Final cut ≈ 61s against the 60s brief.

## Video direction

A confident, engineered tech-launch on the **blue-professional** system
(`frame.md` is the palette/type truth — use its tokens by role, verbatim):

- **Palette system** — warm cream `{colors.bg}` ground on EVERY frame (never a dark
  flip); cobalt `{colors.primary}` is the single accent (eyebrows, numerals, node
  fills, the packet's destination glow, the one solid webhook node); gold #F4B400 is
  the certificate "voltage" and appears ONLY on CA badges and the traveling packet;
  negative red `{colors.negative}` inline only (rebuild alerts, "downtime", the
  counter); positive green `{colors.positive}` inline only (deployed states, checks,
  green pods). No second accent, no shadows — tinted cards do the lift.
- **Type** — Space Grotesk display/numerals/chrome, Inter body, JetBrains Mono for
  terminal/command text only (the storyboard's one extension of frame.md, for the
  terminal world). Headlines near-black −0.02em; eyebrows cobalt uppercase 0.08em.
- **Motion grammar + reveal model** — long-tail `power3` settles everywhere (no
  bouncy/overshoot defaults); every reveal is paced to the voiceover — nothing
  appears before the VO reaches it, and when a frame's VO is shorter than the frame
  (frames 5, 6, 9), the demo theater continues the started story across the full
  frame instead of front-loading then freezing. Aliveness during a hold is subtle
  jitter or a live SVG internal at most — no lazy breathing, no back-half pans.
- **Rhythm / held frames** — frames 1 and 4 carry the most energy (ripple grid;
  camera journey). Frames 5–7 are one continuous terminal world whose receipts
  hold as breathers; frame 10 is the full still hold. The demo frames deliberately
  alternate busy typing with held reads.
- **The terminal world (frames 5–7)** — one persistent terminal session at a fixed
  pose (handoff blocks pin the exact numbers); crossframe cuts must read as the
  same session: no re-entrance animation after frame 5, caret state continuous.
- **Caption band** — the bottom ~17% is reserved for the caption pill; plan all
  content into the top ~83%.
- **Negative list** — no slideshow (front-load then freeze), no screensaver
  (everything floating independently), no bouncy eases, no stock-photo aesthetics,
  no dark backgrounds, no square corners on content, no fabricated figures — every
  command, flag, and version traces to the repo README; code + diagram + kinetic
  type only.
