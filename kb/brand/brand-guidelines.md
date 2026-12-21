# Owletly brand guidelines

> **Status:** Accepted · **Owner:** Brand (product strategy) with the frontend lead · **Date:** 2026-12-03 ·
> **Decisions:** D-661 (rebrand), D-662 (product map), D-663 (owlEDU), D-664 (rename depth), D-587 (Owletly never takes
> buyer payments) · [ADR-0023](../adr/0023-rebrand-to-owletly.md) (accepted 2026-12-03; supersedes
> [ADR-0017](../adr/0017-brand-system-flat-family.md), the Owletly identity; its rename depth amended by
> [ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738).
> **Sources of truth:** colours, contrast variants, type, motion and logo geometry in [`brand/tokens.json`](../../brand/tokens.json);
> generated logos in [`brand/logos/`](../../brand/logos/) (built by [`brand/scripts/build_logos.py`](../../brand/scripts/build_logos.py));
> the founders' samples in [`brand/source/`](../../brand/source/). If this document and the tokens disagree, the tokens win and this
> document is corrected in the same change. Motion has its own document: [motion.md](motion.md).
> **Measurement:** every contrast ratio here was computed on 2026-12-03 with the WCAG 2.x relative-luminance formula by
> `python3 brand/scripts/palette.py` (§4.6). `palette.py --check` fails if a token breaks a rule.

> **Founders' answers of 2026-12-07** (alpha questionnaire; decision log D-1019 onwards, [alpha-plan §4.12](../product/alpha-plan.md)):
> **B-01** "Owletly everywhere": in running text, page titles, metadata, legal pages and invoices the name is written
> **Owletly**; the public company line is **"Lumetrix · Owletly team"** and no other entity is named in public. The logo
> wordmark stays the lower-case `owletly` drawn in §6 until the founders answer CF-16. Product names keep their grammar
> (owlERP, owlKEEPER, …); the parent and the control plane read "Owletly" and "Owletly ops" in text. Applied to the apps,
> the design system and owletly.com on 2026-12-07 (`apps/**`, `packages/ui/**`, the `name` of `brand/tokens.json`).
> **B-06** owlXR moves from indigo `#5048E0` to **violet `#7A3EDB`** (on dark `#B193FE`), so it no longer reads as
> owlLIVE's blue: OKLab ΔE to owlLIVE 5.3 → **11.9** (§3.1, §4.3). **B-08** "Powered by Owletly" shows on every plan and
> only a paid plan can turn it off (§9).
> Sections below that still say "always lowercase" describe the logo only.

---

## 1. Summary

- **One name, one mascot.** The company and the product are **Owletly** (owletly.com). The wordmark is lowercase
  `owletly` in heavy geometric Poppins, and its "o" is an owl face: a teal circle, two big white eyes, ink pupils and a small
  golden beak.
- **Five products, one owl.** owlERP, owlKEEPER, owlLIVE, owlEDU and owlXR each write "owl" in ink and their suffix in the
  product colour, and each product's owl wears that colour (§3).
- **A calm, cool palette.** Ink `#0E2E32` on mist `#F3F8F7`, owl teal `#239588` and beak gold `#FCBF5A`. Every colour used as
  text has a measured text-safe variant (§4).
- **The owl moves.** It blinks, looks around, thinks while the AI writes, hops when something good happens and never quite
  falls asleep. Motion is quick, quiet and off when the viewer asks for reduced motion ([motion.md](motion.md)).
- **Owletly is the shop owner's dashboard, never the seller.** Shoppers see the merchant's brand. Owletly appears to them at
  most as a small "Powered by Owletly" line, which a merchant on a paid plan can turn off (§9, D-587, B-08).

## 2. Story and mascot

### 2.1 Why an owl

Shop owners in Bangladesh sell through chat at all hours: an order comes in on Messenger at 1 a.m., a customer asks about
a size during Friday prayers, a parcel needs a rider before the shop opens. Owletly is the colleague who keeps watch while
the owner rests. An owl is the animal that is awake when everyone else is asleep, sees in the dark and notices everything.
The name says it softly: *owlet*, a young owl, plus the friendly *-ly*.

The owlKEEPER line says the promise out loud: **"Your AI shopkeeper that never sleeps."** (আপনার এআই দোকানদার, যে কখনো
ঘুমায় না।)

### 2.2 Personality

| The owl is | So it… | It is never |
|---|---|---|
| **Warm** | Greets, thanks and explains in plain words. Its round face and big eyes are meant to be liked. | Cutesy in serious moments (money, errors, risk) |
| **Watchful** | Notices: a stock level, a late parcel, a risky order. Says so early, with the number. | Nosy or alarmist; it never shames a shopper |
| **Helpful** | Points to the next step. Every empty screen and error says what to do. | Clever at the expense of clarity |
| **Tireless** | Works through the night, answers in seconds, keeps going when the owner logs off. "Never sleeps." | Pushy. It does not nag the owner with alerts it could have batched. |

The mascot is the owl head with ear tufts (`brand/logos/svg/owl-head.svg`). It has no body, no clothes and no props; its
eyes, lids, ear tufts and a pair of small wings (only when it celebrates) carry all of its expression. Its moods are a fixed
set ([motion.md §2](motion.md)): idle blink, look around, follow the pointer, thinking, happy hop, sleepy but awake, wink,
shy. Do not draw new owl characters, accessories or poses outside this set without a brand review.

## 3. The product family

### 3.1 Names, colours and roles

| Mark | Master colour | Role | বাংলা | Modules (D-662) | Logo files (`brand/logos/svg/`) |
|---|---|---|---|---|---|
| **Owletly** (parent) | owl teal `#239588` | Business dashboard for shop owners | দোকান মালিকদের ব্যবসার ড্যাশবোর্ড | `identity`, `payments`, `billing` | `owletly-{light,dark}.svg`, `owletly-parent-{light,dark}.svg` |
| **Owletly ops** | owl teal, "ops" in the letter colour | Operations control plane (internal) | (English only; internal) | `ops` | `owletly-ops-{light,dark}.svg` |
| **owlERP** | green `#228041` | Business, stock and accounts | ব্যবসা, স্টক ও হিসাব | `books`, `stock`, `shield` (delivery and COD gate), `pulse` (profit) | `owlERP-{light,dark}.svg`, `owl-erp.svg` |
| **owlKEEPER** | owl teal `#239588` | AI sales agent · "Your AI shopkeeper that never sleeps." | এআই সেলস এজেন্ট | `crm`, `sales`, `closer` (AI agent and inbox), `checkout`, `play` (vouchers) | `owlKEEPER-{light,dark}.svg`, `owl-keeper.svg`, `owlkeeper-by-owletly-{light,dark}.svg` |
| **owlLIVE** | blue `#2450D3` | Live selling | লাইভ সেলিং | `live` | `owlLIVE-{light,dark}.svg`, `owl-live.svg` |
| **owlEDU** | sky `#1D85C4` | Learning: the merchant academy (D-663) | শেখা | `edu` (new) | `owlEDU-{light,dark}.svg`, `owl-edu.svg` |
| **owlXR** | violet `#7A3EDB` (B-06; was indigo `#5048E0`) | AR try-on and 3D | এআর ট্রাই-অন ও থ্রিডি | `try` | `owlXR-{light,dark}.svg`, `owl-xr.svg` |

The descriptors match `brand/tokens.json` (`color.product.*.tagline` / `taglineBn`) and `PRODUCTS` in `@owletly/ui`. Module ids,
schemas, the `OWLETLY_` settings prefix, npm names and service names stay as they are (D-664); only what people see changes.
In code, Sola-era product ids (`books`, `closer`, `shield`, `try`, …) still resolve to their Owletly product so nothing breaks
while the apps move over.

### 3.2 Naming grammar

1. A product is written **`owl` + SUFFIX**, the suffix in capitals: owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR. In the logo the
   "owl" part is ink and the suffix is the product colour; in running text it is plain text, same spelling.
2. The **logo** is always the lower-case wordmark **owletly** (CF-16 open). In **text** the name is **Owletly** (founders B-01,
   2026-12-07), also in titles ("Owletly ops", "Powered by Owletly"). Never "OWLETLY" or "Owlet.ly". The public company line
   is "Lumetrix · Owletly team". Identifiers (owletly.com, `owletly-core`, `OWLETLY_*`, the `owletly` CLI) do not change.
3. Inside a product, features keep their plain names: Books, Stock, Order risk, Profit, Inbox, CRM, Sales, Checkout links,
   Games, Live sessions, Try-on, Lessons. Say "Order risk in owlERP", not "owlERP Shield".
4. A new product joins the family only through a founders' decision. It follows the same pattern (`owl` + a short English
   suffix, 2–6 capitals, pronounceable by Bangla speakers) and its colour must pass §4.4.
5. In Bangla running text the company may be written ওলেটলি, but the logo is always the Latin wordmark.

### 3.3 The owlKEEPER lockup

`owlkeeper-by-owletly-{light,dark}.svg` reproduces the founders' app-store lockup (`brand/source/owletly-owlkeeper-appicon.png`):
the app icon, a lowercase **owlkeeper** wordmark, "by owletly" in muted Regular and the slogan in Medium. Use it for the
app-store listing, the WhatsApp/Messenger profile of the agent product and launch material. Inside the product UI use the
standard **owlKEEPER** mark.

## 4. Colour and contrast

### 4.1 Base palette

| Token | Hex | Use | Contrast (computed) |
|---|---|---|---|
| ink | `#0E2E32` | Wordmark letters, primary text, the app-icon tile, the dark background | ink on mist **13.45:1** |
| mist | `#F3F8F7` | Default light background; letters of dark marks | mist on ink **13.45:1** |
| owl teal | `#239588` | The owl face, owlKEEPER, the accent fill in graphics | 3.42:1 on mist (graphics and large text only); 3.93:1 on ink |
| beak gold | `#FCBF5A` | The beak; sparkles in success bursts | decorative only, never text (8.75:1 as a fill under ink text) |
| eye white | `#FFFFFF` | Eye whites, glints, surfaces | |
| secondary | `#26474B` | Secondary text | 9.39:1 on mist |
| muted | `#415F62` | Muted text, descriptors, "by owletly" | 6.45:1 on mist |

Light surfaces: `bg #F3F8F7`, `surface #FFFFFF`, `surface-2 #EAF2F1`, `sunken #E2EDEB`; hairlines `#D6E3E1` and `#BDD0CD`.
Dark surfaces: `bg #0E2E32`, `surface #12363A`, `surface-2 #183F43`, `sunken #0A2629`; hairlines `#24494E` and `#365C61`.
"Worst light surface" below means the lowest ratio across the four light surfaces (usually `sunken`), and likewise for dark.

### 4.2 Text and accent tokens

| Token | Light | on bg | worst light | Dark | on bg | worst dark |
|---|---|--:|--:|---|--:|--:|
| text | `#0E2E32` | 13.45 | 12.06 | `#F3F8F7` | 13.45 | 10.69 |
| text-muted | `#26474B` | 9.39 | 8.41 | `#B9CDCE` | 8.72 | 6.93 |
| text-subtle | `#415F62` | 6.45 | 5.78 | `#93ABAD` | 5.96 | 4.73 |
| text-faint (placeholders, disabled; never sole meaning) | `#6B8486` | 3.72 | 3.33 | `#6E8B8D` | 3.94 | 3.14 |
| accent (graphics, owl teal) | `#239588` | 3.42 | 3.06 | `#239588` | 3.93 | 3.13 |
| accent-strong (links, teal text) | `#19756B` | 5.16 | 4.62 | `#4BB5A7` | 5.82 | 4.62 |
| focus ring | `#19756B` | 5.16 | 4.62 | `#4BB5A7` | 5.82 | 4.62 |

The accent button fills with `accent-fill` and labels with `on-accent`: white on `#19756B` is **5.53:1** (light); ink on
`#4BB5A7` is **5.82:1** (dark). Master teal fails both labels (white 3.67, ink 3.93), so it never carries a button label.

### 4.3 Product colours: measured contrast and accessible variants

WCAG 2.2: **4.5:1** for text (AA), **3:1** for large text (≥ 24 px, or ≥ 18.66 px bold) and meaningful graphics (SC 1.4.11).
Wordmarks are logotypes and exempt, but we hold every product suffix to ≥ 3:1 on the light background anyway.

| Product | Master | on mist | worst light | on ink | worst dark | **Text on light** (`-text`) | worst light | **On dark** (`-on-dark`) | worst dark |
|---|---|--:|--:|--:|--:|---|--:|---|--:|
| Owletly / owlKEEPER / ops | `#239588` | 3.42 | 3.06 | 3.93 | 3.13 | `#19756B` | 4.62 | `#4BB5A7` | 4.62 |
| owlERP | `#228041` | 4.63 | 4.15 | 2.91 | 2.31 | `#1F783D` | 4.60 | `#5EB774` | 4.64 |
| owlLIVE | `#2450D3` | 6.19 | 5.55 | 2.17 | 1.73 | `#2450D3` (master passes) | 5.55 | `#79A2FF` | 4.60 |
| owlEDU | `#1D85C4` | 3.76 | 3.37 | 3.58 | 2.84 | `#166EA4` | 4.62 | `#4DACED` | 4.61 |
| owlXR (B-06) | `#7A3EDB` | 5.53 | 4.96 | 2.43 | 1.93 | `#7A3EDB` (master passes) | 4.96 | `#B193FE` | 4.63 |

**Method.** Keep the master's OKLCH hue. For `-text`, lower lightness (scaling chroma with it) until the colour reaches
**≥ 4.6:1 on every light surface**; for `-on-dark`, raise lightness (reducing chroma only to stay in sRGB) until it reaches
≥ 4.6:1 on every dark surface. The 0.1 margin over 4.5 protects against rounding. `palette.py --derive` reproduces the table.

Rules that follow:

- **Teal and sky are never small text at master strength** (3.42 and 3.76 on mist). Use `#19756B` / `#166EA4`.
- **Dark marks** (`*-dark.svg`, and `<Wordmark/>` under `data-theme="dark"`) paint the product owl and suffix in the
  `-on-dark` colour; owlERP, owlLIVE and owlXR masters would fall below 3:1 on ink. The Owletly owl stays master teal on
  ink (3.93:1, as in the app icon).
- **Fills with labels** use the `-text` colour and a white label: owlERP 5.51, owlKEEPER 5.53, owlLIVE 6.64, owlEDU 5.53,
  owlXR 5.93. In dark mode use the `-on-dark` colour and an ink label.
- **owlLIVE and owlXR were close** (OKLab ΔE 5.3 with the old indigo `#5048E0`); B-06 moved owlXR to violet `#7A3EDB`, now
  ΔE 11.9 from owlLIVE (every other pair ≥ 14.3). Still, colour never carries meaning on its own: show the product name next
  to its colour. The chart palette keeps its validated violet slot `#5048E0` (§4.4); it is a chart hue, not owlXR's.

### 4.4 Status, charts and new colours

| Status | Light (worst surface) | Dark (worst surface) |
|---|---|---|
| ok | `#2B764B` (4.62) | `#5CC08A` (5.11) |
| degraded | `#A1540B` (4.63) | `#F0A44B` (5.53) |
| down | `#C1333B` (4.61) | `#FA7F84` (4.61) |
| info | `#235FE2` (4.61) | `#7FA8FA` (4.85) |
| neutral | `#566D6F` (4.60) | `#93ABAD` (4.73) |

- Status is separate from product colour and **always** pairs with an icon and a word ("Delivered", "Failed"). ok green sits
  near owlERP green and info blue near owlLIVE blue, so the icon and the word carry the meaning, never the hue.
- **Charts** use `color.chart` in the tokens: eight categorical hues in a fixed order (teal, amber, blue, green, violet,
  orange, sky, plum) validated with the dataviz six-checks validator on `#FFFFFF`, `#F3F8F7`, `#12363A` and `#0E2E32`
  (worst adjacent CVD ΔE 9.6, every mark ≥ 3:1). A ninth series folds into "Other". Never cycle.
- **A new product colour** needs: OKLab ΔE ≥ 8 from every master; a pass in the dataviz validator next to its neighbours;
  derived `-text` and `-on-dark` variants; and no confusion with a status colour.

### 4.5 Where the colours go in the UI

1. **Teal is an accent, not a paint bucket.** Inside a product's screens its colour marks the owl, the active navigation item,
   the one primary action, selected states and key chart series. Everything else is ink, muted and hairline on mist.
2. **One product accent per screen.** A widget from another product (an owlERP order-risk badge inside an owlKEEPER
   conversation) shows that product's small owl dot plus its name, never a second large accent.
3. **Tokens only.** Apps never hard-code hex values: use the `@owletly/ui` CSS variables (`bg-accent-fill`, `text-accent-strong`,
   `--color-p-<id>-text`, `--color-p-<id>-mark`) and the brand components.
4. **Meaning never rides on colour alone**, nor on the owl's mood alone. A happy owl in a toast sits next to the words
   "Order confirmed"; an error keeps its icon and its sentence.

### 4.6 How to recompute

```sh
python3 brand/scripts/palette.py            # all tables in this section
python3 brand/scripts/palette.py --derive   # -text and -on-dark variants from the masters
python3 brand/scripts/palette.py --check    # non-zero exit if a token breaks a rule (run in review)
```

Any change to a master colour regenerates §4.2–4.4 in the same change.

## 5. Typography

| Role | Family | Weights | Notes |
|---|---|---|---|
| Wordmark | **Poppins**, outlined in the SVGs and in `<Wordmark/>` | `owletly` SemiBold **600**, tracked −40/1000 em; product suffix Bold **700** caps; "ops" Regular 400 | Chosen by fit (§6.2), not by taste |
| Headings, slogans | Poppins | 600 page titles, 500 section titles and slogans | Never set a heading heavier than the wordmark beside it |
| Body and data | **Inter** | 400 body, 500 labels, 600 emphasis | `font-variant-numeric: tabular-nums` for every figure, money and table column |
| Bengali | **Hind Siliguri** (ITF, Poppins' foundry), fallback Noto Sans Bengali | 400, 500, 600 | Poppins and Inter have no Bengali glyphs |
| Code, IDs, JSON | JetBrains Mono | 400 | Tracking numbers and SKUs in tables |

**Type scale** (`tokens.typeScale`, px size/line height): 2xs 11/16 · xs 12/16 · sm 13/20 · **base 14/20** · md 16/24 ·
lg 18/26 · xl 21/28 · 2xl 24/32 · 3xl 30/36 · 4xl 36/42 · 5xl 48/52.

**Bengali:** at least 14 px; line height ≥ 1.6; no letter-spacing (it breaks the মাত্রা line); no faux italics, emphasise with
weight; let each script use its own font through the font stack.

**Case:** the wordmark is lowercase (CF-16 open) and the company name in text is **Owletly** (B-01); product names follow
§3.2; the UI uses sentence case ("Create order"). No all-caps labels, except the small spaced descriptor in a formal lockup.

## 6. Logo construction

### 6.1 Anatomy

```
   ◜◝    ear tufts (parent mark and mascot only): tip (−44.3, −72), bases (−39.5, −30.8) and (−15.9, −47.1), mirrored
  (◉◉)   eyes: white circles r 18 at (±18.5, −2.9) — they almost touch
   ▾     pupils: ink r 8.5, nudged 2 toward the beak and 3 down (a friendly, slightly cross-eyed gaze), glint r 2.3 up-right
         beak: gold triangle 12.4 wide, 10.5 tall, top edge 15 below centre, meeting the eyes
  owl units: the face is a circle of radius 50 centred on (0, 0), y down  (tokens.json → logo.owl)

  ●wletly
  │└─ Poppins SemiBold, ink (mist on dark), tracking −40; the "w" starts 59 units after the face
  └── the owl face = the "o": diameter (x-height + o overshoot) / 2 = 558.5 units, sitting on the baseline
```

The geometry was **measured from the founders' samples** with a sub-pixel circle fit (`brand/source/owletly-wordmark.png`:
a 73.7 px face against a 73 px x-height, its bottom on the baseline) and pixel profiles of the app icon (ears, eyes, beak).
`brand/logos/contact-sheet.png` shows every mark; side-by-side renders against the samples overlap within a pixel.

- **The owl face is the unit of measure (D).** Clear space, minimum sizes and the icon proportions are expressed in D.
- The face is always a **perfect circle** in a flat colour. Eyes are always white, pupils ink, the beak gold, whatever the
  product colour.
- Only the owl and the product suffix carry colour. The letters are ink on light and mist on dark.

### 6.2 Why Poppins SemiBold

`brand/scripts/fit_font.py` rendered "wletly" in 13 OFL grotesques from the official google/fonts repository (Poppins, Inter,
Plus Jakarta Sans, Manrope, Figtree, DM Sans, Outfit, Urbanist, Onest, Hanken Grotesk, Schibsted Grotesk, Instrument Sans,
Red Hat Display, Public Sans) at weights 600–900, matched the sample's x-height and baseline, searched the tracking and scored
the overlap of anti-aliased ink. **Poppins SemiBold at −40/1000 em scored 0.968**; the runners-up were Instrument Sans 600
(0.879), Inter 600 (0.868) and DM Sans 600 (0.866). The owlkeeper lockup sample gives the same answer (0.906). Poppins is SIL OFL
1.1; the fonts are downloaded at build time and never committed.

### 6.3 Clear space and minimum sizes

Keep **1 D** of clear space on every side of any mark, measured from its ink box (ear tips and descenders included).

| Asset | Screen minimum | Print minimum | Below the minimum, use |
|---|---|---|---|
| `owletly` wordmark | 16 px tall | 4 mm | the owl face |
| Product mark (owlERP …) | 18 px tall | 5 mm | the Owletly wordmark + the product name as text |
| Owl face / product owl dot | 12 px | 3 mm | `owl-face-small.svg` at 12–16 px |
| Owl head with ear tufts | 16 px | 4 mm | the face without ears |

At 16 px the favicon drops the ear tufts and uses the small cut (eyes and pupils 10–15 % larger, no glints) so the eyes stay
readable on the pixel grid (`favicon-16.png`). At 32 px and above the full head with ears is used.

### 6.4 Variants and files

| Variant | Files | When |
|---|---|---|
| Light (ink letters) | `owletly-light.svg`, `owl<SUFFIX>-light.svg`, `owletly-ops-light.svg` | On mist, white and light photos with a calm area |
| Dark (mist letters, `-on-dark` product colours) | `*-dark.svg` | On ink and dark surfaces |
| Parent mark (ear tufts) | `owletly-parent-{light,dark}.svg` | Company-level: website header, investor and legal documents, the "owletly" group lockup above the product family |
| Owl glyphs | `owl-face.svg`, `owl-head.svg`, `owl-face-small.svg`, `owl-head-small.svg`, `owl-<product>.svg`, `owl-<product>-dark.svg` | Avatars, bullets, the agent's chat avatar, loaders |
| App icon | `app-icon.svg` (rounded ink tile, radius 21.5 %), `app-icon-maskable.svg` (full bleed, owl inside the 80 % safe circle); `png/app-icon-1024.png` | Home screen, PWA, stores |
| Favicons | `logos/favicon/`: `favicon.svg`, `favicon-16.png`, `favicon-32.png`, `favicon-48.png`, `apple-touch-icon.png` (180), `icon-192.png`, `icon-512.png`, `icon-maskable-192.png`, `icon-maskable-512.png`, `site.webmanifest` | Browsers and PWA |
| owlKEEPER lockup | `owlkeeper-by-owletly-{light,dark}.svg` | App-store listing, agent profile pictures, launch material |
| PNGs | `brand/logos/png/*@256h.png` (marks), `owl-*@256.png` (glyphs) | Slides, documents, partners |

**Mono variants** (one ink colour for thermal receipts, courier labels and stamps) are not generated yet: until they are,
recolour a light SVG with every fill set to `#0E2E32` and the eye whites left white.

### 6.5 Misuse

Don't stretch, skew, rotate or outline the marks. Don't recolour the letters with a product colour, or the eyes, pupils or beak
at all. Don't put the owl back inside a normal "o" or add a second owl. Don't add gradients, glows or shadows. Don't typeset
"owletly" in a font and call it the logo. Don't add ears to a product mark: ear tufts belong to the parent mark and the mascot.
Don't place a light mark on a busy photo. Don't animate the logo files themselves; motion lives in the components.

## 7. Light and dark

| Background | Mark | Note |
|---|---|---|
| Mist `#F3F8F7` (default), white, `surface` | Light | The reference look |
| Ink `#0E2E32`, dark surfaces | Dark | `-on-dark` product colours |
| Photography | Light or dark on a calm area | Never on faces, products or text |
| A product colour field | — | Marketing only, and only with the white wordmark recolour; never in product UI |

The console, ops and checkout follow `prefers-color-scheme` with a manual override (`data-theme`). `<Wordmark/>` follows the
theme by itself: letters use `currentColor`, the owl and suffix use `--color-p-<id>-mark`.

## 8. Voice and tone

### 8.1 Principles

| We are | So we… | We are not |
|---|---|---|
| **Clear** | Lead with the answer: the price, the date, the next step. One idea per sentence. | Vague ("soon"), jargon-heavy |
| **Warm** | Write the way a good shopkeeper talks: polite forms (আপনি), thanks, no lecturing. | Over-familiar, emoji-heavy |
| **Watchful** | Notice early and say it with the number and the cause. | Alarmist, or silent until it is too late |
| **Honest about money** | Show totals, fees and refund rules up front; say what happens if something fails. | Hiding a charge until the door |
| **Respectful about risk** | Ask for confirmation or an advance as a normal step, and explain why. | Calling anyone a fraud, fake or blacklisted in shopper copy |
| **Transparent about automation** | Say when a reply or call is automated, and offer a person. | Pretending the AI is a human |

The owl's personality shows in the product's own voice to **owners** (console) — never in what shoppers read, which is the
merchant's voice (§9).

### 8.2 Audiences and register

| Audience | Surface | Register | Language |
|---|---|---|---|
| Shopper | Chat replies, checkout page, voice call, SMS | The merchant's voice: warm, short, polite (আপনি) | Matches the shopper (bn, en or Banglish in → bn or en out) |
| Business owner and staff | Console, owlEDU, email | Direct, practical, numbers first; a little of the owl's warmth in empty states and success | bn or en per user preference |
| Platform operator | Owletly ops | Precise, technical, consequences stated | English |

### 8.3 Microcopy (English and Bangla)

Examples use a fictional merchant, "Rina's Closet". `[link]` is a signed checkout or payment link.

| Moment | English | বাংলা | Rule |
|---|---|---|---|
| Console: sign-in | Welcome back. Your shop kept going while you were away. | আবার স্বাগতম। আপনি না থাকলেও দোকান চলেছে। | Warm, one line. |
| Console: overnight summary | While you slept: 14 chats answered, 6 orders confirmed, 2 need you. | আপনি ঘুমানোর সময়: ১৪টি চ্যাটের উত্তর, ৬টি অর্ডার কনফার্ম, ২টিতে আপনাকে লাগবে। | The "never sleeps" promise, with numbers. |
| Console: empty state | No orders yet. Share your checkout link to get your first one. | এখনো কোনো অর্ডার নেই। প্রথম অর্ডার পেতে চেকআউট লিংক শেয়ার করুন। | Point to the next action. |
| Console: loading | Loading orders… | অর্ডার লোড হচ্ছে… | Name what is loading. |
| Console: AI composing | owlKEEPER is writing a reply… | owlKEEPER উত্তর লিখছে… | Only in the owner's inbox, never to shoppers. |
| Console: success (rare) | Your first order is in. Nice work! | প্রথম অর্ডার চলে এসেছে। দারুণ! | The happy-hop moment: first order, first payout, setup done. Not for routine saves ("Saved"). |
| Console: integration error | Steadfast isn't responding. Your parcel is queued and we'll retry in 5 minutes. Nothing is lost. | স্টেডফাস্ট এখন সাড়া দিচ্ছে না। পার্সেলটি সারিতে আছে, ৫ মিনিট পর আবার চেষ্টা করব। কিছুই হারায়নি। | What failed, what we're doing, what is safe. No apology, no owl joke. |
| Console: order risk (owlERP) | Voice confirm · score 42 · 5 orders from this number at different shops in 24 h (+24) | ভয়েস কনফার্ম · স্কোর ৪২ · ২৪ ঘণ্টায় বিভিন্ন দোকানে এই নম্বর থেকে ৫টি অর্ডার (+২৪) | Decision, score and every reason. |
| Console: profit insight | Profit fell 12% this week: returns from Chattogram doubled. | এই সপ্তাহে লাভ ১২% কমেছে: চট্টগ্রাম থেকে রিটার্ন দ্বিগুণ হয়েছে। | Number first, then the cause. |
| owlEDU: lesson done | Lesson done. Next: set your delivery charges (4 min). | পাঠ শেষ। এরপর: ডেলিভারি চার্জ ঠিক করুন (৪ মিনিট)। | Always offer the next lesson with its length. |
| Shopper: greeting (merchant's voice) | Hi! Thanks for messaging Rina's Closet. How can I help? | হ্যালো! রিনা'স ক্লোজেটে মেসেজ করার জন্য ধন্যবাদ। কীভাবে সাহায্য করতে পারি? | The agent speaks as the shop's assistant, never as Owletly. |
| Shopper: advance delivery charge | To confirm your order, please pay the ৳120 delivery charge in advance with bKash or Nagad: [link]. If we can't ship within 48 hours, it comes back to you automatically. | অর্ডার কনফার্ম করতে বিকাশ বা নগদে ৳১২০ ডেলিভারি চার্জ আগে দিন: [লিংক]। ৪৮ ঘণ্টার মধ্যে পাঠাতে না পারলে টাকা নিজে থেকেই ফেরত যাবে। | The money goes to the merchant's own account (D-587). Never mention risk scores to the shopper. |
| Shopper: automated call | Hello, this is an automated call from Rina's Closet about your order… | হ্যালো, এটি রিনা'স ক্লোজেট থেকে একটি স্বয়ংক্রিয় কল… | Disclosure first, merchant's name, never "owletly". |
| Shopper: not in facts | Let me check that with the shop and get back to you. | বিষয়টি দোকান থেকে জেনে আপনাকে জানাচ্ছি। | Never guess a price, stock or discount. |
| ops: dangerous action | Stop owlLIVE for every tenant? Live comments will be ignored until you resume it. This action is audited. Button: **Stop owlLIVE** | (English only) | Buttons name the action, never "OK". |

Bangla register: everyday চলিত Bangla with the loanwords merchants already type, written in Bangla script (অর্ডার,
ডেলিভারি, কনফার্ম, স্টক). Avoid the formal সাধু style and coined terms nobody uses.

### 8.4 Numbers, money, dates

Money: `৳1,450`, `৳1,25,000` (lakh grouping); Bangla `৳১,৪৫০`. Bengali digits for amounts, quantities, dates and durations in
Bangla copy; Latin digits for IDs, tracking numbers, SKUs, comment codes and phone numbers (they get copied). Dates `9 April
2027` / `৯ এপ্রিল ২০২৭`; Asia/Dhaka unless the tenant's country pack says otherwise. Times `3:04 pm` / `৩:০৪ দুপুর`,
`5:04 pm` / `৫:০৪ বিকেল`: Bangla names the time of day, never AM/PM, by CLDR's hours in চলিত spelling: ভোর 04:00–06:00,
সকাল 06:00–12:00, দুপুর 12:00–16:00, বিকেল 16:00–18:00, সন্ধ্যা 18:00–20:00, রাত 20:00–04:00 (`formatDateTime` in
`@owletly/ui` does this, and its tests hold it to these examples and hours).

## 9. Shopper-facing pages (D-587)

Owletly is a dashboard for business owners. It never takes, holds or forwards buyer payments, and it is never the seller.

- **Checkout pages, payment pages, order-status pages, receipts, SMS and chat replies present the merchant as the seller**:
  the merchant's name and logo lead; payments go to the merchant's own provider account.
- Owletly appears to shoppers **at most** as a small "Powered by Owletly" line in the footer (the Owletly wordmark at its
  minimum size, muted). It is a **merchant setting, on by default; only a paid plan can turn it off** (founders B-08, 2026-12-07: on the free plan, a trial and the alpha plan it always shows, whatever was saved). With it off, no Owletly
  name, logo, colour or owl appears to the shopper.
- The AI agent (owlKEEPER) speaks **as the shop's assistant** in the merchant's voice and persona. It never introduces itself
  as Owletly or owlKEEPER, and the owl mascot never appears in shopper chats.
- Shopper pages take the merchant's brand colour where configured; otherwise they use neutral ink and mist, not owl teal, so
  the merchant's brand is the one that is remembered. Loading states there use the neutral `OwlSpinner` in `currentColor`
  (it reads as a pair of eyes, not as our logo) or a plain skeleton.
- Error and problem titles a shopper can see are written in the merchant's voice ("We couldn't load your order"), never with
  an internal name.

## 10. Iconography, illustration, photography

- **Icons: lucide** (`lucide-react`), 16/20/24 px, stroke 1.75 (2 at 24 px), inheriting text colour. Only the active product's
  navigation icon may use its colour.
- **The owl is the only character.** Product identity at small sizes is the product's owl dot plus its name
  (`<ProductMark/>`, `<ProductBadge/>`). There are no separate pictogram logos per product.
- **Illustration:** flat, geometric, built from circles and the owl's shapes; ink on mist with one accent colour. Scenes show
  real Bangladeshi commerce: a phone with a chat, a parcel, a rider, a bKash screen, a live session — with the owl watching
  from a corner, never in the shopper's place.
- **Photography:** real merchants, their staff and their products in natural light. No stock handshakes, no headset call-centre
  clichés for the AI.
- **Emoji:** never in product chrome. In shopper chat the merchant's persona setting controls them.

## 11. Do and don't

| Do | Don't |
|---|---|
| Use the generated SVGs or `<Wordmark/>` / `<OwlMark/>` | Retype the wordmark or redraw the owl |
| Keep 1 owl-face diameter of clear space | Crowd the mark with text or other logos |
| Use `-text` and `-on-dark` variants for coloured text | Set body text in master teal or sky |
| White labels on `-text` fills; ink labels on `-on-dark` fills | Put any label on master teal |
| Show the product name next to its colour (owlLIVE vs owlXR) | Rely on blue versus indigo to tell products apart |
| Let shoppers see the merchant; keep "Powered by Owletly" small (paid plans may hide it) | Put Owletly branding, the owl or owl teal on a merchant's checkout by default |
| Let the agent speak as the shop | Let the agent say "I'm Owletly" |
| Save the happy hop for rare wins | Celebrate every save |
| Respect reduced motion (the components do) | Add looping motion outside the owl components |
| Use mono-ink for receipts and labels | Print the colour logo on a thermal printer |

## 12. Governance

- Changes to the identity, the family or colours need an ADR (ADR-0023 records this rebrand and supersedes ADR-0017); smaller
  changes (copy, variants, rules) are a decision-log entry.
- **One change, everything in sync:** `brand/tokens.json`, regenerated `brand/logos/` and `wordmark.generated.ts`,
  `packages/ui/src/styles/tokens.css` (`tokens.test.ts` keeps them in sync), `palette.py --check`, and this document.
- **Accessibility gate:** console, ops and checkout pass WCAG 2.2 AA before every horizon gate.
- **Open items:** mono-ink and mono-white variants; trademark clearance for "owletly" and the five product names in
  Bangladesh (classes 9, 35, 42); the Bangla spelling of the company name (§3.2); a custom-drawn wordmark (the letters are
  Poppins today).
- The retired Sola identity is archived in `brand/legacy-sola/` for history. Never use it.
