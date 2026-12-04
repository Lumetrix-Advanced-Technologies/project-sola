# sola brand

The s●la family: one parent mark and nine product lockups that share a single shape, the dot.

![Contact sheet: every lockup on cream and on ink](logos/contact-sheet.png)

| Path | What it is |
|---|---|
| `source/sola-brand-family.png` | Master identity reference (flat s●la family). Everything is measured from this. |
| `source/sola-gradient-logo.png` | The older gradient sun logo. Retired as a logo; its sunrise lives on as the login/empty-state motif. |
| `logos/svg/` | Production SVGs, letterforms as outlined paths (no fonts needed). |
| `logos/png/` | PNG exports: lockups at 256 px tall, favicons 16/32, app icons 180/512 (light and dark). |
| `logos/wordmark-paths.json` | Raw outline data (font units) used to generate the SVGs and the React `<Wordmark/>`. |
| `tokens.json` | Design tokens (W3C draft format): colour, type scale, radii, spacing, shadows, motion, layout, logo geometry. |
| `scripts/build_logos.py` | Reproducible generator for all of the above. |

## The marks

| Product | Colour | Light file (ink letters, for cream) | Dark file (cream letters, for ink) |
|---|---|---|---|
| sola (parent) | dot `#F26B0F` | `sola-light.svg` | `sola-dark.svg` |
| sola books | `#0E8C7E` | `sola-books-light.svg` | `sola-books-dark.svg` |
| sola stock | `#4D7C0F` | `sola-stock-light.svg` | `sola-stock-dark.svg` |
| sola closer | `#F26B0F` | `sola-closer-light.svg` | `sola-closer-dark.svg` |
| sola shield | `#2563EB` | `sola-shield-light.svg` | `sola-shield-dark.svg` |
| sola live | `#D9363E` | `sola-live-light.svg` | `sola-live-dark.svg` |
| sola pulse | `#BE185D` | `sola-pulse-light.svg` | `sola-pulse-dark.svg` |
| sola try | `#6E56CF` | `sola-try-light.svg` | `sola-try-dark.svg` |
| sola play | `#CA8A04` | `sola-play-light.svg` | `sola-play-dark.svg` |
| sola ops (platform) | ink word, orange dot | `sola-ops-light.svg` | `sola-ops-dark.svg` |

Standalone dot: `sola-dot.svg` (favicon source). App icon: `app-icon-light.svg` (cream tile) and
`app-icon-dark.svg` (ink tile), exported to PNG at 180 and 512.

### Construction

- "sola" is Poppins SemiBold (600), tracked −44/1000 em.
- The "o" is a perfect circle sitting on the baseline. Its diameter is midway between the x-height and
  the o's overshoot: (554 + 563) / 2 = 558.5 units. It sits 24 units after the ink of the "s".
- The product word is Poppins Regular (400) at the same size, tracked −20/1000 em, one normal word space
  after "sola", in the product colour. For sola ops (the platform) the word stays ink/cream and only the
  dot is orange.
- Clear space: one dot diameter on every side. Minimum height: 16 px for "sola", 18 px for a product
  lockup, 8 px for the dot alone.

### Rules

- Always use the files or `<Wordmark/>`; never retype the wordmark in a font. The dot is not a letter.
- Light files on cream (`#FBF8F2`) or white, dark files on ink (`#1C1917`). Do not place lockups on photos
  or product colours.
- Do not recolour the dot outside its product colour, add gradients or shadows, outline, stretch, or
  rearrange the lockup. The gradient sun is retired as a logo.
- Inside product UI the product colour belongs to the dot and the product word. Text stays ink; colour is
  never the only carrier of meaning (status pills always have an icon and a label).

## In code

`@sola/ui` renders the same outlines, so the apps need no logo files:

```tsx
import { Wordmark, SolaDot, ProductBadge } from '@sola/ui'

<Wordmark />                          // s●la, letters in currentColor (theme aware)
<Wordmark product="books" size="lg" /> // s●la books
<Wordmark product="shield" dotOnly />  // s●la with the shield-blue dot
<SolaDot pulse />                      // loading / live beacon
```

Tokens reach the apps as CSS variables wired into Tailwind v4 `@theme`
(`packages/ui/src/styles/tokens.css`): `bg-bg`, `bg-surface`, `text-fg`, `text-fg-muted`, `border-line`,
`bg-accent`, and `text-product` / `bg-product-soft` for whichever product colour is set as `--product` on
an ancestor. Light (cream) is the default; `data-theme="dark"` on `<html>` switches to ink.
`packages/ui/src/tokens.test.ts` fails if `tokens.css` drifts from `tokens.json`.

Typefaces: Poppins for the wordmark and headings, Inter for UI body text, Hind Siliguri for Bengali,
all from Google Fonts (OFL). The checkout page loads Bengali only there.

## Regenerating

```sh
python3 -m venv "$HOME/.cache/sola-brand-venv"
"$HOME/.cache/sola-brand-venv/bin/pip" install fonttools uharfbuzz cairosvg pillow
"$HOME/.cache/sola-brand-venv/bin/python" brand/scripts/build_logos.py          # add --no-png to skip PNGs
```

The script downloads Poppins (SIL OFL 1.1) from the google/fonts repository into
`~/.cache/sola-brand/fonts` when missing. Fonts and the venv are never committed; only the outlines are.
It rewrites `logos/`, `packages/ui/src/brand/wordmark.generated.ts` and the favicons in
`apps/*/public/`. Output is byte-identical for the same font files.
