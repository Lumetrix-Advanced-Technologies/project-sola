# Embedded fonts

The PDF renderer (`internal/platform/pdf`) embeds these two font programs, subset per document, into every PDF it
produces. Both are released under the **SIL Open Font License, Version 1.1** (`OFL.txt`), which permits embedding the
fonts in documents and redistributing them with software, provided the licence travels with the font files and the
fonts are not sold on their own. No Reserved Font Name is used in the product.

| File | Family | Version | Source | Copyright |
|---|---|---|---|---|
| `NotoSans-Regular.ttf` | Noto Sans (Latin, Greek, Cyrillic) | 2.004 (Debian `fonts-noto-core`) | https://github.com/notofonts/latin-greek-cyrillic | 2012–2020 Google Inc. |
| `NotoSansBengali-Regular.ttf` | Noto Sans Bengali | 2.001 (Debian `fonts-noto-core`) | https://github.com/notofonts/bengali | 2012–2020 Google Inc. |

Noto Sans Bengali has no Latin letters (digits and punctuation only), so the Latin face carries every non-Bengali run
and the Bengali face the Bengali script; `shaping.SplitByFontGlyphs` splits a string between the two. Bengali needs
OpenType shaping (pre-base vowel reordering, conjunct ligatures, mark positioning), which `github.com/go-text/typesetting`
(a pure-Go HarfBuzz port, BSD-3) provides; the renderer places the shaped glyph ids in a CIDFontType2 with Identity-H
encoding, so no Go PDF library's rune-to-glyph text showing is involved.

Replacing a file: keep the same family (the goldens of `platform/pdf/mushak` extract text, not glyph shapes, so a
version bump does not break them), update the version here and keep `OFL.txt` as shipped with the new version.
