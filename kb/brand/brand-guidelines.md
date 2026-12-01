# Sola brand guidelines

> **Status:** Accepted · **Owner:** Brand (product strategy) · **Date:** 2026-11-18 · **Decision record:** [ADR-0017](../adr/0017-brand-system-flat-family.md)
> **Sources of truth:** colours, type and logo geometry in [`brand/tokens.json`](../../brand/tokens.json); generated logos in
> [`brand/logos/`](../../brand/logos/) (built by [`brand/scripts/build_logos.py`](../../brand/scripts/build_logos.py)); brand references in
> [`brand/source/`](../../brand/source/). If this document and the tokens disagree, the tokens win, and this document is corrected
> in the same change.
> **Related:** [evaluation of v1](../product/evaluation-v1.md) §9 and §12 · [PRD v2](../product/prd-v2.md) · [glossary](../product/glossary.md)
> **Measurement:** every contrast ratio here was computed on 2026-11-18 with the WCAG 2.x relative-luminance formula (§4.7). Recompute whenever a token changes.

---

## 1. Summary

- **One identity: the flat s●la family.** Lowercase geometric `sola` in ink, where the `o` is a solid dot in the product colour.
  The product name follows in that colour, one weight lighter. One rule covers every product we have and every product we will add.
- **The gradient sun logo is retired as a logo.** It is kept only as marketing hero art: large, emotional placements such as a website
  hero, a launch film or a deck cover. It never appears in product UI, favicons, invoices, receipts or courier labels (§2.5).
- **Ten names, eight colours.** sola · books · stock · closer · shield · live · pulse · try · play · ops (§3).
- **Product colour is an accent, never body text below AA.** Each colour has measured, hue-preserving text-safe variants for light
  and dark surfaces (§4.3).
- **Five token defects must be fixed before Genesis exits**, including the light focus ring (2.88:1) and `accent-strong` (4.34:1) (§4.4).
- **Bilingual voice.** Plain, warm and honest about money. We never call a shopper a fraud (§10).

## 2. Logo directions: evaluation and decision

### 2.1 Direction A: the flat s●la family (`brand/source/sola-brand-family.png`)

![sola brand family reference](../../brand/source/sola-brand-family.png)

**What it is.** Poppins SemiBold `sola` in ink on cream, with the `o` replaced by a filled circle. The original reference shows four
lock-ups: closer (orange), books (teal), live (red) and try (violet), each with a short descriptor ("AI sales agent", "ERP and
accounts", "Live selling", "AR try-on").

| Strengths | Weaknesses (honest) |
|---|---|
| **The dot alone is a complete mark.** It survives at 16 px, in a chat avatar and on a thermal printer. | **Low typographic ownability.** Poppins is a free Google Font used by thousands of brands, and a coloured dot standing in for an `o` is a known device. Distinctiveness comes from the *system* (dot plus colour plus product name), not from the letters. |
| **Systematic.** One rule extends to any number of products, with no new drawing. | Two of the original four colours fail contrast as text on cream (orange 2.88:1, teal 3.91:1). The wordmark is exempt, but UI text is not (§4). |
| **Code-native.** Pure SVG and CSS; themeable; dark mode is a fill swap. | Cooler and more corporate than the sun on its own. Warmth has to come from voice, illustration and photography. |
| **Consistent with the UI typeface**, so wordmark, headings and product names share one geometry. | The parent and sola closer share orange (§3.3). |

### 2.2 Direction B: the gradient sun (`brand/source/sola-gradient-logo.png`)

![gradient sun reference](../../brand/source/sola-gradient-logo.png)

**What it is.** A custom rounded-square `s`, `l` and `a` with an orange-to-yellow gradient, a glowing sun inside the `o`, and a swoosh
or lens flare cutting through it.

| Strengths | Weaknesses (honest) |
|---|---|
| Warm and optimistic. It literalises *sol* (sun). | **2010s gloss:** a gradient, a glow, a flare and a swoosh are the visual vocabulary of the energy and telecom logos of that era. |
| Recognisable at large hero sizes. | **Fails at small sizes.** At 16–32 px the flare and gradient collapse into an orange smudge, so the favicon and chat-avatar cases fail. |
| | **Cannot reproduce in one colour.** The flare is defined by the gradient, so a stamp, thermal receipt or courier-label print loses the `o`. |
| | **No product rule.** There is no way to make "sola shield" from it without inventing new art per product. |
| | **Letterforms clash with Poppins.** A custom `s` and `a` beside Poppins UI text look like two companies. |
| | Raster source; a faithful SVG needs gradient meshes and blur filters. |

### 2.3 Scored comparison and recommendation

Scores run from 1 (poor) to 5 (excellent). Weights reflect where a Sola logo actually appears: phones, chat avatars, receipts,
courier labels and the console sidebar.

| Criterion | Weight | A: flat family | B: gradient sun |
|---|:-:|:-:|:-:|
| Legibility at 16–32 px (favicon, avatar, tab) | 20% | 5 | 1 |
| Systemisation (extends to 10+ products by rule) | 20% | 5 | 1 |
| One-colour reproduction (thermal, stamp, label) | 15% | 5 | 1 |
| Distinctiveness and ownability | 15% | 3 | 3 |
| Code-native (SVG/CSS, theming, dark mode) | 10% | 5 | 2 |
| Consistency with the UI typeface | 10% | 5 | 1 |
| Warmth and emotional resonance | 10% | 3 | 4 |
| **Weighted score** | 100% | **4.50** | **1.70** |

**Decision (ADR-0017): Direction A is the master identity.** Direction B is demoted to marketing hero art.

**To raise A's weakest score (ownability)** without breaking the system, we will commission a **custom-drawn wordmark in Horizon 1**.
The geometry (dot size, gap, baseline) stays identical. Optical kerning and small, ownable refinements to `s`, `l` and `a` are drawn
as outlines, so the mark no longer *is* Poppins. Product names stay in Poppins. This is the "grandiose but credible" move: a mark
we own outright, at negligible risk to recognition.

### 2.4 Name clearance and fallback naming plan

**Known conflicts and associations:**

- **"Sola" in payments.** Fidelity Payment Services and Cardknox rebranded as **Sola** in October 2024 (US; [Business Wire](https://www.businesswire.com/news/home/20241023615823/en/);
  solapayments.com). Sola handles wallet advance fees, so Nice class 36 (financial services) is a real overlap risk. Classes 9, 35
  and 42 need a search too.
- **Language.** *Sola* means "alone" (feminine) in Spanish and Italian, which matters for future LatAm markets, not for the beachhead.
  In South Asia it can evoke the colonial *sola topi* (pith helmet).
- **A positive local resonance.** Bengali speakers will often say *shola*, which is শোলা: the pith used in Bengal's traditional shola
  craft (festival decoration, wedding crowns). It is a warm, craft-and-celebration association worth using in Bengali storytelling.

**Plan:**

1. **Clearance before H1 GA.** Run searches at Bangladesh's DPDT and in the candidate country-pack markets for classes 9, 35, 36 and 42.
   File in Bangladesh for 9, 35 and 42 first.
2. **Descriptor lock-ups** wherever a conflict exists or the market is new: `sola` + "business OS" (English) or "ব্যবসার অপারেটিং
   সিস্টেম" (Bengali), set in muted text under the wordmark, like the "PARENT COMPANY" line in the reference.
3. **Never use "Sola Pay"** or any payments-led naming. Payment features are named by function ("advance delivery charge"), inside sola shield.
4. **Handles and domains.** Secure the `.com.bd` and `.bd` domains and the social handles (*verify availability*).
5. **Fallback if a blocking mark exists in class 42 or 35 in Bangladesh:** keep the s●la system and change the spoken and legal name
   to a compound that preserves the wordmark, such as "Sola OS" or "getsola", before considering a full rename. A rename is a
   founders' decision that needs a new ADR superseding ADR-0017.

### 2.5 Where the gradient sun may still appear

| Allowed (hero art, ≥ 480 px wide, never as a signature) | Never |
|---|---|
| Website hero; launch film; pitch-deck cover; event backdrops; social banners; merch | Product UI; favicons and app icons; the console or ops header; invoices, Mushak 6.3 and receipts; courier labels; email signatures; next to a product lock-up; as a replacement for the dot |

When the sun appears, the flat `sola` wordmark still signs the piece (bottom-left or bottom-right, clear space respected).

## 3. The product family

### 3.1 Names, colours and roles

| Wordmark | Master colour | Role (descriptor) | Bengali descriptor | Modules (contract §1) | Logo files (`brand/logos/svg/`) |
|---|---|---|---|---|---|
| **sola** | ink `#1C1917`, dot `#F26B0F` | Business operating system (parent, platform) | ব্যবসার অপারেটিং সিস্টেম | `identity`, `ops` | `sola-light.svg`, `sola-dark.svg`, `sola-dot.svg`, `app-icon-light.svg`, `app-icon-dark.svg` |
| **sola books** | teal `#0E8C7E` | ERP and accounts | হিসাব ও অ্যাকাউন্টস | `books` | `sola-books-light.svg`, `sola-books-dark.svg` |
| **sola stock** | olive `#4D7C0F` | Inventory and purchasing | স্টক ও ক্রয় | `stock` | `sola-stock-light.svg`, `sola-stock-dark.svg` |
| **sola closer** | orange `#F26B0F` | AI sales agent | এআই সেলস এজেন্ট | `crm`, `sales`, `closer`, `checkout` | `sola-closer-light.svg`, `sola-closer-dark.svg` |
| **sola shield** | blue `#2563EB` | COD protection | ক্যাশ অন ডেলিভারি সুরক্ষা | `shield` | `sola-shield-light.svg`, `sola-shield-dark.svg` |
| **sola live** | red `#D9363E` | Live selling | লাইভ সেলিং | `live` | `sola-live-light.svg`, `sola-live-dark.svg` |
| **sola pulse** | magenta `#BE185D` | Ads and profit | বিজ্ঞাপন ও প্রকৃত লাভ | `pulse` | `sola-pulse-light.svg`, `sola-pulse-dark.svg` |
| **sola try** | violet `#6E56CF` | AR try-on | এআর ট্রাই-অন | `try` | `sola-try-light.svg`, `sola-try-dark.svg` |
| **sola play** | gold `#CA8A04` | In-chat games | চ্যাটে গেম ও ভাউচার | `play` | `sola-play-light.svg`, `sola-play-dark.svg` |
| **sola ops** | ink word, orange dot | Operations control plane (internal) | (English only; internal) | `ops` | `sola-ops-light.svg`, `sola-ops-dark.svg` |

The English descriptors match `brand/tokens.json` (`color.product.*.tagline`). The Bengali descriptors use the everyday loanwords
merchants use (§10.3). PNG renders at 256 px height (`brand/logos/png/sola-*-{light,dark}@256h.png`) and a contact sheet
(`brand/logos/contact-sheet.png`) are generated alongside. Future-suite products (procure, pos, desk, people, make, projects, flow,
studio) receive a colour only when they enter build (§3.4).

### 3.2 Naming grammar

The original four names mixed grammar: *closer* is an agent noun, *books* a plural noun, *live* an adjective and *try* a verb. We keep
them (they are short and already loved) and adopt one rule for every new name:

1. **One short, lowercase English word** (≤ 6 letters preferred) naming the *outcome or object* the merchant cares about: shield
   (protection), stock (goods), pulse (signal), play (engagement), ops (operations).
2. **Pronounceable by Bangla speakers** with no consonant clusters that Bengali phonology breaks up (shield, stock and pulse all pass
   in conversation) and no meaning clash in Bengali.
3. **No acronyms, no "AI" in the name, no "Pay".** AI is in everything, and payments carry a trademark and regulatory burden (§2.4).
4. Written lowercase in the wordmark and in UI navigation ("sola books"). In running prose, the company and platform is **Sola**, and
   product names stay lowercase ("Run returns through sola stock."). Avoid starting a sentence with a product name.

### 3.3 The shared orange

The parent dot, sola closer and sola ops all use orange `#F26B0F`. This is deliberate. closer is the flagship and the brand's most
visible face, and ops is internal. It creates one ambiguity, which we resolve by rule:

- A **dot-only mark always means the parent** (Sola). Product identity at small sizes is carried by the dot **plus the product name**,
  never by the dot alone.
- `apps/console` uses `app-icon-light.svg` (cream tile) and `apps/ops` uses `app-icon-dark.svg` (ink tile), so operators can tell
  browser tabs apart.
- Never place a "sola" parent lock-up and a "sola closer" lock-up side by side without the descriptor line.

### 3.4 Adding a product colour

A new product colour must pass all four checks before it is added to `brand/tokens.json`:

1. **Distinct from every master:** OKLab ΔE ≥ 8 (×100 scale) from every existing master colour. Today's closest pair is live and pulse at ΔE 9.1.
2. **Distinct under colour-vision deficiency:** it passes the dataviz validator used for `color.chart` in the tokens.
3. **Text-safe variants derived** by the method in §4.7 for light and dark surfaces, with hue drift ≤ 1°.
4. **Not a status colour.** It must not be confusable with `status.down` (red) or `status.ok` (green), and must not reuse the success green.

## 4. Colour and contrast

### 4.1 Base palette

| Token | Hex | Use | Contrast (computed) |
|---|---|---|---|
| cream | `#FBF8F2` | Default light background | ink on cream **16.50:1** |
| ink | `#1C1917` | Primary text; default dark background | cream on ink **16.50:1** |
| muted | `#57534E` | Secondary text on light surfaces | **7.20:1** on cream; 6.48:1 on `sunken` |
| hairline | `#E5E2DC` | 1 px dividers on light surfaces | 1.22:1 (decorative only, never a sole boundary for an input) |
| dot | `#F26B0F` | The sola dot | 2.88:1 on cream (logo, exempt); 5.73:1 on ink |

Light theme surfaces: `bg #FBF8F2`, `surface #FFFDF9`, `surface-2 #F6F2EA`, `sunken #F1ECE3`. Dark theme surfaces: `bg #1C1917`,
`surface #221F1C`, `surface-2 #292522`, `sunken #171412`. "Every light surface" in this document means all four light surfaces
(the binding case is `sunken`), and "every dark surface" means all four dark ones (the binding case is `surface-2`).

### 4.2 Measured contrast of product colours

WCAG 2.2 thresholds: **4.5:1** for normal text (AA), **3:1** for large text (≥ 24 px, or ≥ 18.66 px bold) and for meaningful
non-text graphics (SC 1.4.11). Logotypes are exempt from contrast requirements, but we hold the product name in a lock-up to ≥ 3:1 anyway.

| Product | Master | On cream | Worst light surface | On ink | Worst dark surface | Verdict as text (light / dark) |
|---|---|:-:|:-:|:-:|:-:|---|
| sola dot / closer | `#F26B0F` | **2.88** | 2.59 | 5.73 | 4.98 | ✗ fails even 3:1 / ✓ AA |
| books | `#0E8C7E` | 3.91 | 3.52 | 4.22 | 3.67 | large only / large only |
| stock | `#4D7C0F` | 4.71 | 4.24 | 3.50 | 3.04 | ✓ AA on cream (not on tinted) / large only |
| shield | `#2563EB` | 4.88 | 4.39 | 3.38 | 2.94 | ✓ AA on cream (not on `sunken`) / large only |
| live | `#D9363E` | 4.36 | 3.92 | 3.79 | 3.29 | large only / large only |
| pulse | `#BE185D` | 5.70 | 5.13 | **2.90** | 2.52 | ✓ AA / ✗ fails even 3:1 |
| try | `#6E56CF` | 5.09 | 4.58 | 3.24 | 2.82 | ✓ AA / large only |
| play | `#CA8A04` | **2.77** | 2.50 | 5.95 | 5.17 | ✗ fails even 3:1 / ✓ AA |

These reproduce the values quoted in ADR-0017 exactly (orange 2.88, gold 2.77, teal 3.91, red 4.36, olive 4.71, blue 4.88, violet 5.09,
magenta 5.70). The new information here is the dark column: **pulse is 2.90:1 on ink**, and shield, try, stock, live and books are
large-text-only on dark surfaces.

### 4.3 Accessible variants (text-safe and on-dark)

**Method.** Keep the master's OKLCH hue. To make a light-surface variant, lower the lightness (scaling chroma with it, which avoids
gamut clipping and hue drift) until the colour reaches **≥ 4.6:1 on every light surface**. To make an on-dark variant, raise the
lightness (reducing chroma only if it leaves the sRGB gamut) until it reaches **≥ 4.6:1 on every dark surface**. The 0.1 margin above
4.5 protects against rounding. Measured hue drift is ≤ 0.5° for all sixteen variants.

| Product | Master | **Text on light** (`-text`) | Ratios: cream · sunken · white label | **On dark** (`-on-dark`) | Ratios: ink · surface-2 |
|---|---|---|---|---|---|
| closer / sola accent | `#F26B0F` | **`#AF4B08`** | 5.17 · 4.66 · 5.48 | `#F26B0F` (master passes) | 5.73 · 4.98 |
| books | `#0E8C7E` | **`#0A776B`** | 5.13 · 4.62 · 5.43 | **`#2E9E8F`** | 5.33 · 4.63 |
| stock | `#4D7C0F` | **`#49750E`** | 5.17 · 4.65 · 5.48 | **`#6A9B38`** | 5.30 · 4.60 |
| shield | `#2563EB` | **`#2460E5`** | 5.11 · 4.60 · 5.41 | **`#5089FF`** | 5.30 · 4.60 |
| live | `#D9363E` | **`#C53038`** | 5.14 · 4.63 · 5.45 | **`#F75456`** | 5.29 · 4.60 |
| pulse | `#BE185D` | `#BE185D` (master passes) | 5.70 · 5.13 · 6.04 | **`#F35388`** | 5.33 · 4.63 |
| try | `#6E56CF` | **`#6D56CE`** | 5.12 · 4.61 · 5.42 | **`#907BF8`** | 5.31 · 4.61 |
| play | `#CA8A04` | **`#8F6102`** | 5.11 · 4.60 · 5.41 | `#CA8A04` (master passes) | 5.95 · 5.17 |

Notes:

- shield and try pass AA on cream at master strength. Their `-text` variants differ by one or two hex steps only: shield's so that it
  also passes on `sunken` (master 4.39:1), and try's so that it clears the 4.6 safety margin there (master 4.58:1). Visually they are the master.
- live and pulse are the closest pair (ΔE 6.9 between their text variants). **Never rely on colour alone to tell them apart**: always show the name.
- `-on-dark` is also the colour of the **dot and product name in `-dark` lock-ups** (§7.2), so a dark lock-up reads as clearly as a light one.

### 4.4 Required token amendments (blocking for the Genesis exit, criterion G10)

These were found by re-measuring the current `brand/tokens.json` ([evaluation §12](../product/evaluation-v1.md)). The tokens file belongs
to the frontend owner. The fixes are specified here so that the change is mechanical.

| ID | Token (theme) | Current | Problem (computed) | Change to |
|---|---|---|---|---|
| A-01 | `accent-strong` (light) | `#C2540A` | 4.34:1 on cream, 3.91:1 on `sunken`: fails AA as text and links | `#AF4B08` (same as closer `-text`) |
| A-02 | `focus` (light) | `#F26B0F` | 2.88:1 on cream: below the 3:1 focus-indicator minimum | `#AF4B08`, 2 px, offset 2 px |
| A-03 | Labels on product fills | white or cream | White on orange 3.05:1; on gold 2.94:1; on teal 4.14:1; cream is worse | Apply the fill rule in §4.5 |
| A-04 | `-dark` lock-ups | product master | pulse word 2.90:1 on ink | `-on-dark` colours (§4.3) for dot and word |
| A-05 | `text-subtle` (light) | `#78716C` | 4.30:1 on `surface-2`, 4.08:1 on `sunken` | `#6F6863`, or restrict it to `bg` and `surface` |

Add per product: `color.product.<id>.text` and `color.product.<id>.onDark` with the values in §4.3, plus `color.onAccent: #FFFFFF`.
Dark-theme `accent-strong` `#FF8A3D` (7.46:1 on ink) and every dark status colour already pass.

### 4.5 Fills, labels and buttons

- **A filled button or badge in a product colour uses the light `-text` variant as its fill and pure white `#FFFFFF` as its label.**
  Every `-text` variant gives ≥ 5.41:1 against white. Cream labels are not allowed on fills: against the same fill, cream scores 0.17–0.34 lower than white, enough to push live (4.62 → 4.36) below AA.
- Where the **master** colour must be the fill (marketing, for example), use **ink labels** on orange (5.73:1) and gold (5.95:1), and
  white labels on stock (4.99), shield (5.17), live (4.62), pulse (6.04) and try (5.39). **Teal at master strength passes with neither
  white (4.14) nor ink (4.22)**, so a teal fill always uses `#0A776B`.
- The **default primary button** in neutral screens is ink fill with cream label (16.50:1). Product-coloured primary buttons are used
  only inside that product's own screens.

### 4.6 Non-text graphics and charts

- Meaningful graphics (an icon without a text label, a chart line, a status dot, a progress ring) need ≥ 3:1 against the surface.
  On light surfaces, **orange and gold masters fail this**, so use their `-text` variants or add a text label.
- Charts use the categorical order and the light and dark palettes in `brand/tokens.json` (`color.chart`). Gold (light theme) and
  magenta (dark theme) are below 3:1, so any chart using them ships direct labels or a table view. A ninth series folds into "Other".
- **Status colours are separate from product colours.** `status.info` (`#2563EB`) happens to equal shield blue, and `status.down`
  (`#C2333B`) sits next to live red. Status is therefore **always** paired with an icon and a word ("Failed", "Delivered"), never
  colour alone. Inside shield screens, informational notices use the neutral style to avoid "everything is blue".

### 4.7 How to recompute

```python
def lum(hex_):
    c = [int(hex_[i:i+2], 16) / 255 for i in (1, 3, 5)]
    c = [x / 12.92 if x <= 0.04045 else ((x + 0.055) / 1.055) ** 2.4 for x in c]
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2]

def contrast(a, b):
    hi, lo = sorted((lum(a), lum(b)), reverse=True)
    return (hi + 0.05) / (lo + 0.05)

assert round(contrast("#F26B0F", "#FBF8F2"), 2) == 2.88   # closer orange on cream
assert round(contrast("#BE185D", "#1C1917"), 2) == 2.90   # pulse on ink
```

Variants are found by stepping OKLCH lightness by 0.001 (Björn Ottosson's OKLab matrices), using the targets in §4.3. Any change to
a master colour must regenerate §4.2–4.4 in the same change.

## 5. Typography

| Role | Family | Weights | Notes |
|---|---|---|---|
| Wordmark | **Poppins** (outlined in the SVGs; a custom-drawn mark is planned for H1, §2.3) | `sola` SemiBold **600**; product name Regular **400** | Tracking: `sola` −44/1000 em, product name −20/1000 em (`tokens.font.wordmark`) |
| Display and headings (UI) | Poppins | 600 for page titles, 500 for section titles | Never 700+ beside the wordmark. Light 300 only at ≥ 48 px |
| Body and data (UI) | **Inter** | 400 body, 500 labels, 600 emphasis | `font-variant-numeric: tabular-nums` for every figure, money and table column |
| Bengali | **Hind Siliguri** (ITF, the foundry behind Poppins), fallback Noto Sans Bengali | 400, 500, 600 | Poppins has no Bengali glyphs |
| Code, IDs, JSON | JetBrains Mono | 400 | Tracking IDs and SKUs in tables |

**Type scale** (from `tokens.typeScale`, px size/line-height): 2xs 11/16 · xs 12/16 · sm 13/20 · **base 14/20** · md 16/24 · lg 18/26 ·
xl 21/28 · 2xl 24/32 · 3xl 30/36 · 4xl 36/42 · 5xl 48/52.

**Bengali rules:**

- Minimum **14 px** for Bengali UI text. Conjuncts (যুক্তাক্ষর) and vowel signs become illegible at 12–13 px.
- Line height **≥ 1.6** for Bengali paragraphs. The matra line and the stacked vowel signs above and below need room.
- **No letter-spacing** on Bengali, which breaks the matra line. No faux italics or obliques: Bengali has no italic tradition, so
  emphasise with weight.
- In mixed Bengali-English strings, let each script use its own font through the font stack. Don't force Bengali into Poppins or Inter.

**Case.** The wordmark is always lowercase. UI uses sentence case for titles, buttons and menu items ("Create order", not "Create Order").
Never use all caps, except the small spaced descriptor line in a formal lock-up ("PARENT COMPANY" style, 0.2 em tracking).

## 6. Wordmark construction

### 6.1 Anatomy

Geometry is measured from the reference image and encoded in [`build_logos.py`](../../brand/scripts/build_logos.py) and `tokens.logo`
(font units, units-per-em 1000):

```
  s ● l a   p r o d u c t
  │ │       └─ Poppins Regular, product colour, tracking −20, word space measured after "a"
  │ └─ dot: diameter D = (x-height + o.yMax) / 2 of Poppins SemiBold = 558.5 units;
  │         sits on the baseline (bottom of the dot = baseline; top = D, a hair above x-height, like an "o" overshoot)
  └─ Poppins SemiBold, ink (cream on dark), tracking −44; gap from the right edge of the "s" ink to the dot = 24 units
```

- **Dot = the unit of measure.** Clear space, minimum sizes and the app-icon proportion are all expressed in dot diameters (D).
- The dot is a **perfect circle**: never an ellipse, never stroked, never containing a highlight or gradient.
- The `s`, `l` and `a` are always ink (light) or cream (dark). Only the dot and the product name carry colour.

### 6.2 Clear space

Keep **1 D** of clear space on every side of the wordmark or lock-up, measured from the ink box (descenders included). Nothing
(text, image edge, other logos) enters it. Partner lock-ups ("sola × bKash") use a 1 D gap plus a 1 px hairline divider at x-height.

### 6.3 Minimum sizes

| Asset | Screen minimum | Print minimum *(our rule)* | Below the minimum, use |
|---|---|---|---|
| `sola` wordmark | 16 px tall | 4 mm tall | the dot |
| Product lock-up (`sola books`) | 18 px tall | 5 mm tall | the `sola` wordmark plus the product name set as UI text |
| Dot | 8 px | 2 mm | — |
| Thermal receipt (203 dpi) | — | wordmark ≥ 120 px wide, mono-ink | — |

### 6.4 Variants

| Variant | Files | When |
|---|---|---|
| Light (ink letters, colour dot and name) | `sola-light.svg`, `sola-<product>-light.svg` | On cream, white and light photos with a calm area |
| Dark (cream letters, colour dot and name) | `sola-dark.svg`, `sola-<product>-dark.svg` | On ink and dark surfaces. Product colours must be the `-on-dark` set (§4.3; fix A-04 pending) |
| Dot only | `sola-dot.svg`; `favicon-16.png`, `favicon-32.png` | Favicons, avatars, loaders, the 8–16 px range |
| App icon | `app-icon-light.svg` (cream tile), `app-icon-dark.svg` (ink tile); `apple-touch-icon-180.png`, `icon-512.png`, `icon-dark-180.png`, `icon-dark-512.png` | Home-screen, PWA and store icons. Rounded square (22.5% radius) with the dot at 46% of the tile |
| **Mono ink** *(to be generated, A-06)* | `sola-mono-ink.svg`, `sola-<product>-mono-ink.svg` | Thermal receipts, courier labels, stamps, fax, one-colour print: everything ink, including the dot and product name |
| **Mono white** *(to be generated, A-06)* | `sola-mono-white.svg`, `sola-<product>-mono-white.svg` | Knock-out on photos or on a single brand colour |

The mono variants are trivially derived (every fill set to one colour) and must be added by `build_logos.py`. Until then, recolour the
light SVG with every fill set to `#1C1917`.

### 6.5 Asset inventory (generated 2026-11-17)

- `brand/logos/svg/`: `sola-{light,dark}.svg`; `sola-{books,stock,closer,shield,live,pulse,try,play,ops}-{light,dark}.svg`;
  `sola-dot.svg`; `app-icon-{light,dark}.svg`. SVGs include `<title>` and `aria-label` (for example "sola pulse").
- `brand/logos/png/`: `sola-*-{light,dark}@256h.png`, favicons, touch and app icons.
- `brand/logos/contact-sheet.{png,svg}`: every lock-up on both themes, for review.
- `brand/logos/wordmark-paths.json`: outline paths and boxes consumed by the `@sola/ui` `Wordmark` component.

### 6.6 Misuse

Don't stretch, skew, rotate or outline the wordmark. Don't recolour `s`, `l` or `a` with a product colour. Don't put two dots in one
lock-up. Don't put the dot back inside a normal `o`. Don't add a gradient, glow, shadow or sun flare to the flat mark. Don't typeset
"sola" in another font and call it the logo. Don't place a light lock-up on a busy photo. Don't combine the gradient sun with a product lock-up.

## 7. Light and dark usage

### 7.1 Backgrounds

| Background | Lock-up | Note |
|---|---|---|
| Cream `#FBF8F2` (default), white, `surface` | Light | The reference look |
| Ink `#1C1917`, dark surfaces | Dark | Use `-on-dark` product colours |
| Photography | Light or dark on a calm area, or mono-white on a ≥ 40% ink scrim | Never on faces, products or text |
| A product colour field | Mono-white (or mono-ink on orange and gold) | Marketing only, never in product UI |

### 7.2 Dark lock-up rule

In dark lock-ups, `s`, `l` and `a` are cream. The **dot and the product name use the product's `-on-dark` colour** (§4.3). For orange
(closer, the parent dot, the ops dot) and gold (play), that equals the master. This removes the 2.90:1 pulse case and the dim shield
and try words visible on today's contact sheet.

### 7.3 Theme follows the viewer

The console, ops and checkout follow `prefers-color-scheme` and support a manual override. Logos swap with the theme (`-light` ↔
`-dark`). Never show a light lock-up on a dark surface or the reverse.

## 8. UI application rules

1. **Product colour is an accent, not a paint bucket.** Inside a product's screens, its colour may mark: the dot in the sidebar and
   header, the active navigation indicator, the primary button (§4.5 fill rule), selected tabs, focus rings (via `-text`), key chart
   series and empty-state illustrations. Everything else is ink, muted and hairline on cream.
2. **Never body text below AA.** Text in a product colour uses the `-text` (light) or `-on-dark` (dark) variant, and only for short
   emphasis such as links, the active tab label or a KPI delta. Never for paragraphs.
3. **One product accent per screen.** Cross-product widgets (for example a shield badge inside a closer conversation) use the *owning*
   product's dot plus its name, at small size, never a second large accent.
4. **Platform screens** (settings, users, billing, ops) use the parent orange as the accent through `accent` and `accent-strong` tokens.
5. **Meaning never depends on colour alone.** Every status carries an icon and a word. Risk decisions use words ("Auto-approve", "Voice
   confirm", "Advance fee") plus reason codes.
6. **Tokens only.** Apps never hard-code hex values (ADR-0017 confirmation rule). Use `packages/ui` tokens and the `Wordmark` component.
7. **Focus is always visible:** 2 px ring, 2 px offset, ≥ 3:1 against the surface (fix A-02). Never `outline: none` without a replacement.
8. **Touch targets** are at least 44 × 44 px on the checkout page and in mobile views of the console. Shoppers use one thumb on budget phones.
9. **Figures** use tabular numerals, right-aligned in tables, with lakh and crore grouping in the bn-BD locale (§10.5).
10. **Motion** uses the token durations and easings. The loading indicator is the dot pulsing (scale 0.9 → 1.0, 800 ms). Respect
    `prefers-reduced-motion` with a static dot.

## 9. Iconography and illustration

- **Icons: lucide** (`lucide-react`, per the contract). Sizes 16, 20 and 24 px. Stroke 1.75 at 16–20 px and 2 at 24 px. Icons inherit
  the text colour (ink or muted). Only the active product's navigation icon may use its accent colour.
- An icon without a visible label needs an `aria-label` and a ≥ 3:1 colour. Don't use filled product-colour icons as the only carrier of meaning.
- **Product marks in navigation** are an 8 px dot in the product colour plus the product name in Inter 500. There are no separate
  pictogram logos per product. The dot *is* the icon system.
- **Illustration:** flat and geometric, built from circles (the dot) and Poppins-like strokes, ink on cream with **one** accent colour.
  Scenes show real Bangladeshi commerce: a phone with a chat, a parcel, a rider, a bKash screen, a live session. The gradient sun is
  allowed only in hero art (§2.5).
- **Photography:** real merchants, their staff and their products. Natural light and real homes, shops and warehouses. No
  stock-photo handshakes, no headset-wearing call-centre clichés for the AI agent.
- **Emoji:** never in product UI chrome. In shopper-facing chat, the merchant's persona setting controls them (default: at most one
  per message, never in money or risk messages).

## 10. Voice and tone

### 10.1 Principles

| We are | So we… | We are not |
|---|---|---|
| **Clear** | Lead with the answer: price, date, next step. One idea per sentence. | Jargon-heavy ("leverage synergies"), vague ("soon") |
| **Warm** | Write the way a good shopkeeper talks: polite forms (আপনি), thanks, no lecturing. | Over-familiar, slangy, emoji-heavy |
| **Honest about money** | Show totals, fees and refund rules up front. Say what happens if something fails. | Hiding the delivery charge, surprising the buyer at the door |
| **Respectful about risk** | Ask for confirmation or an advance as a normal step, and explain why. | Accusing ("fraud", "fake", "blacklisted") anyone in shopper-facing copy |
| **Transparent about automation** | Say when a call or reply is automated, and offer a human. | Pretending a bot is a person |

### 10.2 Audiences and register

| Audience | Surface | Register | Language |
|---|---|---|---|
| Shopper | Chat replies, checkout page, voice call, SMS | Warm, short, polite (আপনি) | Matches the shopper: bn, en or Banglish *in* → bn or en *out* (we reply in Bengali script to Banglish unless the merchant sets otherwise) |
| Merchant (owner, agent, accountant) | Console | Direct, practical, numbers first | bn or en per user preference |
| Platform operator | sola ops | Precise, technical, consequences stated | English |

### 10.3 Words we use and words we avoid

| Say (en) | Say (bn) | Avoid | Why |
|---|---|---|---|
| confirm your order | অর্ডার কনফার্ম করুন | verify you, security check | The shopper is not a suspect. |
| advance delivery charge | অগ্রিম ডেলিভারি চার্জ | deposit, security money, fraud fee | Names the money for what it is. |
| automated call | স্বয়ংক্রিয় কল | "our representative" (for a bot) | Disclosure is mandatory. |
| (to merchants) risk, reason, reported by other shops | ঝুঁকি, কারণ, অন্য দোকানের রিপোর্ট | fraudster, fake customer | Decisions about people need dignity, even internally. |
| refusal, return | রিফিউজাল, রিটার্ন | "fake order" in UI labels | Describes the outcome, not the motive. |
| delivered profit, net profit | প্রকৃত লাভ | "revenue" for placed orders | Placed is not collected. |

Bengali register: write as merchants chat. Use everyday চলিত Bengali, with the common English loanwords merchants already use written
in Bengali script (অর্ডার, ডেলিভারি, কনফার্ম, স্টক). Avoid the formal সাধু style and coined Sanskritised terms nobody types
(say "কনফার্ম", not "নিশ্চিতকরণ").

### 10.4 Microcopy library (English and Bengali)

Examples use a fictional merchant, "Rina's Closet". `[link]` is a signed checkout or payment link.

| Moment | English | বাংলা | Rule |
|---|---|---|---|
| Greeting (closer) | Hi! Thanks for messaging Rina's Closet. How can I help you today? | হ্যালো! রিনা'স ক্লোজেটে মেসেজ করার জন্য ধন্যবাদ। আজ কীভাবে সাহায্য করতে পারি? | Merchants may choose another greeting, such as আসসালামু আলাইকুম. |
| Price quote with an event overlay | The blue kurti in size L is ৳1,450 (Eid price until 9 April). It's in stock. Delivery is ৳70 inside Dhaka and ৳130 outside Dhaka. | নীল কুর্তি, L সাইজ: ৳১,৪৫০ (ঈদ অফার, ৯ এপ্রিল পর্যন্ত)। স্টকে আছে। ডেলিভারি চার্জ ঢাকার ভেতরে ৳৭০, ঢাকার বাইরে ৳১৩০। | Prices and stock come only from `facts`. |
| Off-season, pre-order | This jacket comes back in November. Would you like to pre-order it? You pay on delivery. | এই জ্যাকেটটি নভেম্বরে আবার আসবে। এখনই প্রি-অর্ডার করবেন? টাকা দেবেন ডেলিভারির সময়। | Say when, and how payment works. |
| Asking for details | To send it, I need your name, mobile number and full address (house, road, area, district). | পাঠানোর জন্য আপনার নাম, মোবাইল নম্বর আর পুরো ঠিকানা (বাসা, রোড, এলাকা, জেলা) দিন। | Ask once, in one message. |
| **Advance delivery charge** | To confirm your order, please pay the ৳120 delivery charge in advance with bKash or Nagad: [link]. We'll deduct it from your bill. If we can't ship within 48 hours, it comes back to you automatically. | অর্ডার কনফার্ম করতে বিকাশ বা নগদে ৳১২০ ডেলিভারি চার্জ আগে দিন: [লিংক]। এটি আপনার বিল থেকে বাদ যাবে। ৪৮ ঘণ্টার মধ্যে পাঠাতে না পারলে টাকা নিজে থেকেই ফেরত যাবে। | Never mention risk, scores or reports to the shopper. |
| **Voice call opening** | Hello, this is an automated call from Rina's Closet about your order: one blue kurti, ৳1,450, to Mirpur 10, Dhaka. To confirm, say "yes" or press 1. To change the address, press 2. To cancel, press 3. | হ্যালো, এটি রিনা'স ক্লোজেট থেকে একটি স্বয়ংক্রিয় কল। আপনার অর্ডার: একটি নীল কুর্তি, ৳১,৪৫০, ঠিকানা মিরপুর ১০, ঢাকা। কনফার্ম করতে "হ্যাঁ" বলুন বা ১ চাপুন। ঠিকানা বদলাতে ২ চাপুন। বাতিল করতে ৩ চাপুন। | The disclosure comes first, with the merchant's name. Calls only 09:00–21:00. |
| Order confirmed | Your order is confirmed. Tracking number: SF-48213. It should arrive in 2–3 days. | আপনার অর্ডার কনফার্ম হয়েছে। ট্র্যাকিং নম্বর: SF-48213। ২–৩ দিনের মধ্যে পৌঁছে যাবে। | IDs stay in Latin digits so they can be copied. |
| Human handoff | I'm passing you to Mitu from our team. She'll reply shortly. | আমাদের টিমের মিতু কিছুক্ষণের মধ্যে আপনাকে উত্তর দেবেন। | Name the human. |
| Guardrail: not in `facts` | Let me check that with the shop and get back to you. | বিষয়টি দোকান থেকে জেনে আপনাকে জানাচ্ছি। | Never guess a price, stock level or discount. |
| Console: shield decision | Voice confirm · score 42 · 5 orders from this number at different shops in 24 h (+24) | ভয়েস কনফার্ম · স্কোর ৪২ · ২৪ ঘণ্টায় বিভিন্ন দোকানে এই নম্বর থেকে ৫টি অর্ডার (+২৪) | Show the decision, score and every reason with its points. |
| Console: empty state | No orders yet. Connect a page or share your checkout link to get your first one. | এখনো কোনো অর্ডার নেই। প্রথম অর্ডার পেতে একটি পেজ যুক্ত করুন বা চেকআউট লিংক শেয়ার করুন। | Point to the next action. |
| Console: integration error | Steadfast isn't responding. Your parcel is queued and we'll retry in 5 minutes. Nothing is lost. | স্টেডফাস্ট এখন সাড়া দিচ্ছে না। পার্সেলটি সারিতে আছে, ৫ মিনিট পর আবার চেষ্টা করব। কিছুই হারায়নি। | Say what failed, what we're doing and what is safe. |
| pulse insight | Profit fell 12% this week: returns from Chattogram doubled, and 18 of 31 refusals came from one campaign. | এই সপ্তাহে লাভ ১২% কমেছে: চট্টগ্রাম থেকে রিটার্ন দ্বিগুণ হয়েছে, আর ৩১টি রিফিউজালের ১৮টি এসেছে একটি ক্যাম্পেইন থেকে। | Give the number, then the cause. |
| ops: dangerous action | Stop sola live for every tenant? Live comments will be ignored until you resume it. This action is audited. Button: **Stop sola live** | (English only) | Buttons name the action, never "OK". |

### 10.5 Numbers, money, dates and names

- **Money:** `৳` before the amount with no space. English: `৳1,450` and `৳1,25,000` (lakh grouping in the bn-BD and en-BD locales).
  Bengali: `৳১,৪৫০`. Show paisa only where they are non-zero (books always shows two decimals).
- **Digits in Bengali copy:** use Bengali digits for amounts, quantities, dates and durations. Keep **Latin digits for IDs, tracking
  numbers, SKUs, comment codes and phone numbers** (they get copied into courier and wallet apps).
- **Dates:** `9 April 2027` / `৯ এপ্রিল ২০২৭`. Times in 12-hour form with সকাল, দুপুর, বিকেল or রাত in Bengali. Always Asia/Dhaka unless the tenant's country pack says otherwise.
- **Names:** the company is **Sola** in prose (never "SOLA", "Sola ERP" or "Project SOLA"). Products are lowercase (sola books).
  In Bengali running text, the brand may be written সোলা. The logo is always the Latin wordmark.

## 11. Do and don't

| Do | Don't |
|---|---|
| Use the flat s●la wordmark on every product surface | Use the gradient sun as a logo, favicon or app icon |
| Keep 1 dot diameter of clear space | Crowd the wordmark with text or other logos |
| Use `-text` and `-on-dark` variants for any coloured text | Set body text in a product master colour |
| Put white labels on `-text` fills, and ink labels on orange or gold masters | Put cream or white text on orange, gold or master teal |
| Pair every status and risk colour with an icon and a word | Rely on red versus magenta, or blue versus blue, to carry meaning |
| Write "advance delivery charge" and explain the refund rule | Say "fraud", "fake" or "blacklist" to a shopper |
| Disclose automated calls and replies, and offer a human | Let the agent pretend to be a person |
| Use Hind Siliguri for Bengali, at ≥ 14 px and line height ≥ 1.6 | Letter-space Bengali or set it in Poppins |
| Use tokens and the `Wordmark` component | Hard-code hex values or retype the logo in a font |
| Use mono-ink for receipts and courier labels | Print the colour logo on a thermal printer |

## 12. Governance

- **Owner:** brand (product strategy) with the frontend lead. Changes to the identity, family or colours need an ADR that supersedes
  ADR-0017. Smaller changes (copy, variants, rules) are a decision-log entry.
- **One change, everything in sync:** `brand/tokens.json`, regenerated `brand/logos/`, `packages/ui` tokens (`tokens.test.ts` keeps
  them in sync), and this document.
- **Accessibility gate:** contrast checks per §4.7 run in review. Console, ops and checkout pass WCAG 2.2 AA before every horizon gate
  ([roadmap](../product/roadmap.md) G10).
- **Open items:** fixes A-01 to A-06 (§4.4, §6.4); the custom-drawn wordmark (H1); trademark clearance (§2.4).
