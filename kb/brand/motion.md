# owletly motion

> **Status:** Accepted · **Owner:** Brand with the frontend lead · **Date:** 2026-12-03 · **Decision:** D-661 ("cute and nice
> loading animations and interactions in the entire system")
> **Sources of truth:** `motion` in [`brand/tokens.json`](../../brand/tokens.json); the CSS in
> [`packages/ui/src/styles/motion.css`](../../packages/ui/src/styles/motion.css); the components in `packages/ui/src/brand/OwlMark.tsx`
> and `packages/ui/src/motion/`. `packages/ui/src/tokens.test.ts` fails if the CSS and the tokens drift or a budget below is broken.
> **Related:** [brand guidelines](brand-guidelines.md) (§2 mascot, §9 shopper pages).

---

## 1. The idea

The owl is the motion. Instead of generic spinners and bouncing dots, the product's waiting, thinking, empty and celebrating
moments are the owl's moods: it blinks while idle, glances around while data loads, looks up and tilts its head while the AI
writes, hops once when something good happens and droops its lids on an empty page without ever falling asleep.

Everything else moves very little: buttons dip when pressed, switches spring, tabs glide, pages fade up a few pixels.

Five rules, enforced by tests and review:

1. **Purposeful and quick.** Micro-interactions take 120–250 ms. Nothing on an interaction path (anything a person waits for
   before they can act) takes longer than 400 ms. Loops are calm: at least 1.6 s per cycle, and no owl loop blinks more than
   once every few seconds.
2. **GPU-friendly.** Only `transform` (including the `translate` and `scale` properties) and `opacity` animate. Never
   `width`, `height`, `top`, `left`, `margin` or `padding`; nothing shifts layout. (`tokens.test.ts` greps the keyframes.)
3. **Reduced motion is respected everywhere.** Under `prefers-reduced-motion: reduce` every owl is still (`OwlMark`, `Wordmark` and
   `OwlDot` render the `static` state, the last two since 2026-12-13 (BUG-0619), and CSS stops every loop), particles and page slides are gone, and only opacity feedback survives
   (the button spinner dims instead of circling; pages cross-fade in 120 ms).
4. **Accessible.** Loaders are `role="status"` with `aria-busy` and a label in words; success bursts announce a sentence;
   the owl is decorative (`aria-hidden`) unless titled. No meaning is carried by motion or by the owl's mood alone.
5. **Within budget.** CSS and SVG only — no animation library — so the checkout route stays under 100 KB gzipped JS
   (measured 2026-12-03: 98.1 KB on the critical path: vendor 79.0, entry 18.5, runtime 0.4, owl geometry 0.2).

And two from the craft: **never animate keyboard-initiated actions** (tabs switched with arrow keys move instantly), and
**rare moments get the delight** (the happy hop is for a first order, not for every save).

## 2. The owl's states

`<OwlMark state="…" />` (and `<Wordmark owl="…" />`, which uses the same drawing for its "o"). The state is written as
`data-owl` on the SVG; `motion.css` animates these parts of the drawing:

| Part | Class | What moves | Transform origin |
|---|---|---|---|
| Whole head | `.owl-body` | hop, tilt, sway | bottom centre |
| Ear tufts | `.owl-ear-l`, `.owl-ear-r` | twitch, flatten | ear base |
| Pupils (both) | `.owl-look` | glance, look up, follow the pointer | centre |
| Upper lids | `.owl-lid` | blink, droop, close (`translateY(100%)` = closed) | — |
| Lower lids | `.owl-lid-low` | the smiling ◡ eyes (`translateY(-50%)`) | — |
| Closed-eye line | `.owl-closed` | fades in when shy | — |
| Wings | `.owl-wing` | pop out and flap (happy hop only) | shoulder |

| State | What the owl does | Timing | Where it is used |
|---|---|---|---|
| `idle-blink` (default) | Holds still, blinks once per cycle (lid down and up in 150 ms). Each owl's cycle is phase-shifted from its id, so a page of owls never blinks in unison. | 5.2 s loop, blink 150 ms | Brand slot in the sidebar (`SidebarBrand`), toasts, any mascot at rest |
| `look-around` | Glances left, then right, then back; the head tilts ±4° with the gaze; it blinks at each change of gaze, like a real saccade; the right ear twitches once. | 6.4 s loop, glances eased in-out | `OwlLoader` (waiting for data) |
| `follow-pointer` | Pupils follow the pointer with a critically damped chase (22 % of the remaining distance per frame, settles in about 200 ms, no overshoot), at most 6 owl units from centre; it still blinks. | continuous, transform written straight to the pupils | `AuthLayout` brand panel |
| `thinking` | Pupils look up and drift side to side; the head tilts slowly −5° to +4°. | 2.4 s loop | The AI is composing a reply (`OwlLoader mood="thinking"`, owner's inbox) |
| `happy-hop` | Crouch, hop 16 % of its height, land with a squash; the eyes become smiling crescents; two small wings pop out and flap twice. Once. | hop 520 ms, smile 1.1 s, wings 720 ms | `SuccessBurst`, toasts with `celebrate: true` (rare wins only) |
| `sleepy-awake` | The lids droop slowly to half-closed… nearly shut… then snap open with a tiny head shake. It never falls asleep. | 5.6 s loop, snap 110 ms | `EmptyState` |
| `wink` | The right eye closes and opens once with a small tilt. Also on hover of a brand mark (`.owl-hover-wink`, fine pointers only). | 420 ms, once | Playful confirmations, brand marks on hover |
| `shy` | Both eyes close to soft ‿ lines, the head turns 5°, ear tufts flatten. Transitions, not keyframes, so it reopens from wherever it is. | 150 ms lids | `AuthLayout` while a password field has focus |
| `static` | No motion. | — | Logos, print, reduced motion |

Reduced motion: `static` for every state (the `shy` state still closes its eyes, without a transition, where a component
passes it directly).

## 3. Components

| Component | Motion | Accessibility |
|---|---|---|
| `OwlMark` | The states above. Sizes `xs` 16 · `sm` 24 · `md` 32 · `lg` 48 · `xl` 72 · `2xl` 112 · `3xl` 160 px, or a number. `playKey` replays one-shot states. | Decorative unless `title` is given. |
| `OwlDot` / `ProductMark` | The owl face as a product dot; `pulse` breathes (scale 0.88 ↔ 1, opacity 0.6 ↔ 1, 1.8 s); `blink` optional. `OwletlyDot` is a deprecated alias. | `ProductMark` names the product. |
| `Wordmark` | Static by default; `owl="idle-blink"` in headers. | `role="img"` with the mark's name. |
| `OwlLoader` | `page` (fills the viewport), `block`, `inline`. The owl looks around and bobs 8 % over a soft shadow that shrinks as it rises (1.8 s alternate). Fades in after `delay` (150 ms default) so fast loads never flash. `mood="thinking"` for the AI. | `role="status"`, `aria-live="polite"`, `aria-busy="true"`, a visible or screen-reader label. |
| `OwlSpinner` (and `Spinner`, same API) | One-colour owl face in `currentColor` with eye holes; the pupils circle inside the eyes (0.9 s linear). Works at 14–20 px inside buttons; safe on the checkout. | Decorative unless labelled; the busy control carries `aria-busy`. Reduced motion: still pupils, the face dims in opacity. |
| `Button` | Loading shows `OwlSpinner`. `owl-press`: scale 0.97 on press (120 ms ease-out), colours 160 ms. | Unchanged API; `aria-busy` while loading. |
| `Skeleton` | A soft owl-teal sheen slides across (a painted gradient moved by `transform`, 1.6 s). | `aria-hidden`; `SkeletonText` is a busy `status`. Reduced motion: a still block. |
| `EmptyState` | The `sleepy-awake` owl perched on a branch (`mood` can change it). | Heading and text unchanged. |
| `SuccessBurst` | `happy-hop` plus six particles (three beak-gold sparkles, three feathers in the owl colour) that puff out and fade (620 ms, staggered 0–90 ms). `particlesOnly` around a button or tick. | Announces `label` once. Reduced motion: still smiling owl, no particles, `onDone` at once. |
| Toasts (`useToast`) | Enter with `@starting-style` transitions (opacity 200 ms, rise 12 px on the `pop` spring, scale 0.97 → 1) and leave the same way down in 160 ms before unmounting. `ok` toasts show the owl blinking next to a small success tick (it hops only with `celebrate: true`, for rare wins such as a first order; never for routine saves or money moments), `neutral` the owl blinking; `down`, `degraded` and `info` keep their icon. | `role="status"` (errors `alert`); timers pause on hover. |
| `Switch` | The thumb springs across (`spring-soft`, 280 ms) and squishes to 1.18× wide while pressed. | Unchanged. |
| `Checkbox` | The box dips to 0.9 on press; the tick pops in on the `pop` spring (360 ms). | Unchanged. |
| `Tabs` | One indicator glides to the selected tab (`translateX` + `scaleX`, `spring-soft`). First placement, resizes and keyboard changes are instant. Tabs dip on press. | Unchanged roving focus. |
| `Card interactive` | Lifts 1 px on hover (fine pointers only), dips to 0.995 on press. | — |
| `PageTransition` | Keyed wrapper: the new page fades up 4 px in 200 ms (ease-out, `fill-mode: backwards` so nothing stays transformed). No exit: the old page never lingers. | Reduced motion: 120 ms cross-fade. |
| `startViewTransition(fn)` | Uses the browser's View Transitions API where supported (cross-fade 200 ms); otherwise just runs the update. | Skipped under reduced motion. |
| `SidebarBrand` | The wordmark's owl blinks; it winks on hover; in the collapsed rail the owl head alone. | A link named "owletly home". |
| `AuthLayout` | A 148 px owl on a branch follows the pointer and goes `shy` while a password field has focus. | The owl is `aria-hidden`. |
| `usePrefersReducedMotion()` / `prefersReducedMotion()` | — | Live hook (and a plain function) for JS-driven motion. |

## 4. Tokens

| Token | Value | Use |
|---|---|---|
| `--dur-instant` | 80 ms | Tooltips after the first |
| `--dur-press` | 120 ms | Press feedback |
| `--dur-fast` | 160 ms | Colour and hover transitions, toast exit |
| `--dur-base` | 200 ms | Page entrance, toast fade, small popovers |
| `--dur-slow` | 250 ms | Dialogs, drawers |
| `--dur-deliberate` | 400 ms | The ceiling for anything on an interaction path |
| `--ease-standard` | `ease` | Hover and colour |
| `--ease-enter`, `--ease-out` | `cubic-bezier(0.23, 1, 0.32, 1)` | Anything entering or responding |
| `--ease-exit`, `--ease-drawer` | `cubic-bezier(0.32, 0.72, 0, 1)` | Drawers, leaving |
| `--ease-in-out` | `cubic-bezier(0.77, 0, 0.175, 1)` | On-screen movement (glances, tilts, bob) |
| `--ease-spring-soft` | `linear(…)`, 280 ms, ζ 0.7, 4.6 % overshoot | Switch thumb, tab indicator |
| `--ease-spring-pop` | `linear(…)`, 360 ms, ζ 0.55, 12.6 % overshoot | Checkbox tick, toast rise |
| `--ease-spring-hop` | `linear(…)`, 400 ms, ζ 0.45, 20.5 % overshoot | Reserved for celebratory motion |
| `--owl-blink` | 150 ms | Lid transitions |
| `--owl-idle-cycle` / `--owl-look-cycle` / `--owl-think-cycle` / `--owl-sleepy-cycle` | 5.2 / 6.4 / 2.4 / 5.6 s | Owl loops |
| `--owl-loader-bob` / `--owl-spinner` | 1.8 s / 0.9 s | Loader bob, spinner orbit |

Springs are damped-spring curves sampled at 20 points into CSS `linear()`, so they need no JavaScript (Chrome 113, Safari 17.2,
Firefox 112; older browsers fall back to `ease`). Never use `ease-in` on UI.

## 5. Where motion is not allowed

- Anything triggered 100+ times a day by keyboard: the command palette, shortcuts, table keyboard navigation. Instant.
- Data people are reading: tables, numbers, charts never slide or bounce for style.
- Shopper pages beyond the minimum: the checkout uses the neutral `OwlSpinner` and skeletons only; no mascot, no burst
  (brand guidelines §9, D-587).
- Money, risk and error moments: no hop, no wink. The owl is still or absent there.
- Loops outside the owl components: no decorative marquees, pulsing badges or animated gradients.

## 6. How to check

- `npm test -w @owletly/ui`: states render, reduced motion yields `static`, the pointer chase writes transforms, toasts leave
  before unmounting, the tab indicator is instant from the keyboard, the token and budget checks hold.
- Play a new animation at 2–5× duration (DevTools Animations panel) and look for colours or parts out of sync; look again the
  next day. Check reduced motion with DevTools' rendering emulation.
- Re-measure the checkout budget after any change to `@owletly/ui` that the checkout imports:
  `npm run build -w @owletly/checkout`, then gzip the entry, vendor, runtime and preloaded chunks.
