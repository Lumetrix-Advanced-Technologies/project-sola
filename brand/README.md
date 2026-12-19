# Owletly brand

The Owletly family (D-661): a lowercase wordmark whose "o" is an owl face, and five products that each wear the
owl in their own colour. Guidelines: [kb/brand/brand-guidelines.md](../kb/brand/brand-guidelines.md). Motion:
[kb/brand/motion.md](../kb/brand/motion.md).

![Contact sheet: every mark on mist and on ink](logos/contact-sheet.png)

| Path | What it is |
|---|---|
| `source/owletly-wordmark.png` | Founders' wordmark sample. The owl geometry and the font fit are measured from it. |
| `source/owletly-owlkeeper-appicon.png` | Founders' app icon + "owlkeeper by owletly" lockup sample (ear tufts, tile, slogan). |
| `source/owletly-family.png` | Founders' parent mark (ear tufts) + product family sample. |
| `logos/svg/` | Production SVGs. Letters are outlined Poppins paths, the owl is circles and paths: no fonts needed. |
| `logos/png/` | PNG exports: marks at 256 px tall, owl glyphs at 256 px, app icon at 1024. |
| `logos/favicon/` | `favicon.svg`, `favicon-16/32/48.png`, `apple-touch-icon.png` (180), `icon-192/512.png`, `icon-maskable-192/512.png`, `site.webmanifest`. |
| `logos/contact-sheet.{png,svg}` | Every mark on mist and on ink, for review. |
| `logos/wordmark-paths.json` | Raw outline data (font units) behind the SVGs and the React `<Wordmark/>`. |
| `tokens.json` | Design tokens (W3C draft format): colour, contrast variants, type, radii, shadows, motion, owl geometry. |
| `scripts/build_logos.py` | Reproducible generator for everything in `logos/` and `packages/ui/src/brand/wordmark.generated.ts`. |
| `scripts/palette.py` | Contrast tables, OKLCH text-safe variants, `--check` gate for `tokens.json`. |
| `scripts/fit_font.py` | Re-runs the typeface fit against the wordmark sample (why Poppins SemiBold). |
| `legacy-sola/` | The retired Sola identity (logos, tokens, generator, references). Kept for history; never use. |

## The marks

| Mark | Colour (light / on ink) | Light file | Dark file |
|---|---|---|---|
| owletly | owl `#239588` | `owletly-light.svg` | `owletly-dark.svg` |
| owletly, parent mark (ear tufts) | owl `#239588` | `owletly-parent-light.svg` | `owletly-parent-dark.svg` |
| owletly ops | owl `#239588`, "ops" in the letter colour | `owletly-ops-light.svg` | `owletly-ops-dark.svg` |
| owlERP | `#228041` / `#5EB774` | `owlERP-light.svg` | `owlERP-dark.svg` |
| owlKEEPER | `#239588` / `#4BB5A7` | `owlKEEPER-light.svg` | `owlKEEPER-dark.svg` |
| owlLIVE | `#2450D3` / `#79A2FF` | `owlLIVE-light.svg` | `owlLIVE-dark.svg` |
| owlEDU | `#1D85C4` / `#4DACED` | `owlEDU-light.svg` | `owlEDU-dark.svg` |
| owlXR | `#7A3EDB` / `#B193FE` (B-06, 2026-12-07: shifted from indigo `#5048E0` toward violet) | `owlXR-light.svg` | `owlXR-dark.svg` |
| owlkeeper by owletly (app icon + slogan) | | `owlkeeper-by-owletly-light.svg` | `owlkeeper-by-owletly-dark.svg` |

Owl glyphs: `owl-face.svg` (the wordmark's "o"), `owl-head.svg` (with ear tufts = `favicon.svg`),
`owl-face-small.svg` / `owl-head-small.svg` (16–32 px cuts), `owl-<product>.svg` and `owl-<product>-dark.svg`
(product owl dots). App icons: `app-icon.svg` (rounded ink tile) and `app-icon-maskable.svg` (full bleed, owl inside
the 80 % safe circle).

## Construction (numbers live in `tokens.json` → `logo`)

- **Typeface.** Poppins SemiBold (600), tracked −40/1000 em. `scripts/fit_font.py` rendered 13 OFL grotesques at
  600–900 against the sample; Poppins SemiBold scored soft-IoU 0.968 (next: Instrument Sans 0.879, Inter 0.868).
  Product suffixes are Poppins Bold caps; "ops" is Poppins Regular.
- **The owl "o".** A circle of diameter (x-height + o overshoot) / 2 = 558.5 units sitting on the baseline, 59 units
  before the "w" — measured on the sample with a sub-pixel circle fit (73.7 px face against a 73 px x-height).
- **The owl** (owl units, face radius 50): eyes r 18 at ±18.5, −2.9 (they almost touch); pupils r 8.5 nudged 2 toward
  the beak and 3 down; glints r 2.3 up-right; beak a downward triangle 12.4 × 10.5 whose top edge meets the eyes.
  Ear tufts: tip (−44.3, −72), bases (−39.5, −30.8) and (−15.9, −47.1), mirrored.
- **App icon.** Ink tile, corner radius 21.5 % of the side; owl face 61.5 % of the side, centred at (49.7 %, 57.4 %).
- Clear space: one owl-face diameter on every side. Minimum heights: wordmark 16 px, product mark 18 px, owl 12 px.

## In code

`@owletly/ui` (npm name unchanged, D-664) renders the same outlines and the same owl, so the apps need no logo files:

```tsx
import { Wordmark, OwlMark, OwlDot, ProductMark } from '@owletly/ui'

<Wordmark />                              // owletly, letters in currentColor (theme aware)
<Wordmark product="keeper" size="lg" />   // owlKEEPER
<Wordmark ears />                         // the parent mark
<Wordmark owl="idle-blink" />             // the owl blinks now and then (headers)
<OwlMark state="thinking" size="sm" />    // the mascot; states in kb/brand/motion.md
<ProductMark product="erp" />             // owlERP's green owl dot
```

Sola-era product ids (`books`, `closer`, `shield`, …) still work everywhere and resolve to their Owletly product
(D-662). Tokens reach the apps as CSS variables wired into Tailwind v4 `@theme` (`packages/ui/src/styles/tokens.css`);
`packages/ui/src/tokens.test.ts` fails if `tokens.css` or the generated data drift from `tokens.json`.

## Regenerating

```sh
python3 -m venv "$HOME/.cache/owletly-brand-venv"
"$HOME/.cache/owletly-brand-venv/bin/pip" install fonttools uharfbuzz cairosvg pillow numpy
"$HOME/.cache/owletly-brand-venv/bin/python" brand/scripts/build_logos.py          # --no-png skips PNGs
"$HOME/.cache/owletly-brand-venv/bin/python" brand/scripts/build_logos.py --apps   # also copy favicons into apps/*/public
python3 brand/scripts/palette.py --check                                        # contrast gate for tokens.json
```

The script downloads Poppins (SIL OFL 1.1) from the official google/fonts repository into
`~/.cache/owletly-brand/fonts` when missing. Fonts and the venv are never committed; only the outlines are. Output is
byte-identical for the same font files.
