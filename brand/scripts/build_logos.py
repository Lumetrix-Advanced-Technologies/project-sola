#!/usr/bin/env python3
"""Build Sola production logos from real Poppins outlines.

Reproducible: given the same Poppins TTFs this script produces byte-identical output.

Outputs
  brand/logos/svg/<id>-light.svg      ink letters, for cream/light backgrounds (transparent)
  brand/logos/svg/<id>-dark.svg       cream letters, for ink/dark backgrounds (transparent)
  brand/logos/svg/sola-dot.svg        standalone dot (favicon source)
  brand/logos/svg/app-icon-{light,dark}.svg   rounded-square app icon with the dot
  brand/logos/png/...                 PNG exports (needs cairosvg; skipped otherwise)
  brand/logos/wordmark-paths.json     raw outline data (font units, y-down, baseline at y=0)
  packages/ui/src/brand/wordmark.generated.ts   same data for the React <Wordmark/>
  apps/*/public/                      favicon copies (if the app dir exists)

Usage
  python3 -m venv /tmp/sola-brand-venv
  /tmp/sola-brand-venv/bin/pip install fonttools uharfbuzz cairosvg pillow
  /tmp/sola-brand-venv/bin/python brand/scripts/build_logos.py [--fonts DIR] [--no-png]

Fonts: Poppins (SIL OFL 1.1) from https://github.com/google/fonts/tree/main/ofl/poppins.
If --fonts DIR lacks the TTFs they are downloaded there (default: ~/.cache/sola-brand/fonts).
The fonts are NOT committed; only the outlines they produce are.

Geometry (measured from brand/source/sola-brand-family.png with sub-pixel edge detection,
see brand/README.md for the numbers):
  * "sola" is Poppins SemiBold (600) tracked -44/1000 em.
  * The "o" is replaced by a perfect circle sitting on the baseline whose diameter is
    midway between the x-height and the o's overshoot ((554 + 563) / 2 = 558.5 units),
    placed 24 units after the ink of the "s".
  * The product word is Poppins Regular (400) at the same size, separated by a normal
    word space, in the product colour.
"""
from __future__ import annotations

import argparse
import json
import shutil
import sys
import urllib.request
from dataclasses import dataclass, field
from pathlib import Path

from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont

try:  # real kerning / shaping
    import uharfbuzz as hb  # type: ignore
except Exception:  # pragma: no cover - fallback path
    hb = None

ROOT = Path(__file__).resolve().parents[2]
TOKENS = json.loads((ROOT / "brand" / "tokens.json").read_text())
FONT_URL = "https://raw.githubusercontent.com/google/fonts/main/ofl/poppins/{name}"
WEIGHTS = {"semibold": "Poppins-SemiBold.ttf", "regular": "Poppins-Regular.ttf"}

SOLA_TRACKING = -44  # units (upm 1000)
DOT_GAP_AFTER_S = 24  # units between s ink and dot
PRODUCT_TRACKING = -20  # units; fitted against the reference lockups (closer, live)

CREAM = TOKENS["color"]["brand"]["cream"]["$value"]
INK = TOKENS["color"]["brand"]["ink"]["$value"]
DOT = TOKENS["color"]["brand"]["dot"]["$value"]

# (logo id, product word or None, colour token key)
PRODUCTS: list[tuple[str, str | None, str]] = [
    ("sola", None, "platform"),
    ("sola-books", "books", "books"),
    ("sola-stock", "stock", "stock"),
    ("sola-closer", "closer", "closer"),
    ("sola-shield", "shield", "shield"),
    ("sola-live", "live", "live"),
    ("sola-pulse", "pulse", "pulse"),
    ("sola-try", "try", "try"),
    ("sola-play", "play", "play"),
    ("sola-ops", "ops", "ops"),
]


def ntos(v: float) -> str:
    r = round(v, 1)
    return str(int(r)) if r == int(r) else f"{r:.1f}"


@dataclass
class Face:
    path: Path
    tt: TTFont = field(init=False)
    data: bytes = field(init=False)

    def __post_init__(self) -> None:
        self.tt = TTFont(str(self.path))
        self.data = self.path.read_bytes()
        self.gs = self.tt.getGlyphSet()
        self.cmap = self.tt.getBestCmap()
        self.order = self.tt.getGlyphOrder()
        self.hmtx = self.tt["hmtx"]

    def bounds(self, glyph: str):
        p = BoundsPen(self.gs)
        self.gs[glyph].draw(p)
        return p.bounds

    def shape(self, text: str) -> list[tuple[str, int]]:
        """Return [(glyph name, advance)] using HarfBuzz kerning when available."""
        if hb is not None:
            face = hb.Face(self.data)
            font = hb.Font(face)
            buf = hb.Buffer()
            buf.add_str(text)
            buf.guess_segment_properties()
            hb.shape(font, buf, {"kern": True, "liga": False})
            return [
                (self.order[i.codepoint], p.x_advance)
                for i, p in zip(buf.glyph_infos, buf.glyph_positions)
            ]
        return [(self.cmap[ord(c)], self.hmtx[self.cmap[ord(c)]][0]) for c in text]

    def path_d(self, glyph: str, dx: float) -> str:
        """SVG path data for glyph at x offset dx, baseline y=0, y pointing down."""
        pen = SVGPathPen(self.gs, ntos=ntos)
        self.gs[glyph].draw(TransformPen(pen, (1, 0, 0, -1, dx, 0)))
        return pen.getCommands()


def ensure_fonts(font_dir: Path) -> dict[str, Path]:
    font_dir.mkdir(parents=True, exist_ok=True)
    out = {}
    for key, name in WEIGHTS.items():
        p = font_dir / name
        if not p.exists():
            print(f"downloading {name} -> {p}")
            urllib.request.urlretrieve(FONT_URL.format(name=name), p)
        out[key] = p
    return out


@dataclass
class Lockup:
    """Outline geometry of one logo; units = font units, baseline y=0, y down."""

    sola_d: str  # "s" + "la" outlines
    dot: tuple[float, float, float]  # cx, cy, r
    word_d: str | None
    xmin: float
    xmax: float
    ymin: float  # top (negative)
    ymax: float  # bottom (positive = below baseline)
    word_x: float | None = None


def build_lockup(semi: Face, reg: Face, word: str | None) -> Lockup:
    glyphs = semi.shape("sola")
    pens: list[str] = []
    x = 0.0
    dot = (0.0, 0.0, 0.0)
    s_ink_right = 0.0
    xmin, xmax = 1e9, -1e9
    ymin, ymax = 0.0, 0.0
    xh = semi.tt["OS/2"].sxHeight
    o_top = semi.bounds(semi.cmap[ord("o")])[3]
    diameter = (xh + o_top) / 2
    for idx, (g, adv) in enumerate(glyphs):
        b = semi.bounds(g)
        if idx == 1:  # the "o" -> circle
            left = s_ink_right + DOT_GAP_AFTER_S
            r = diameter / 2
            dot = (left + r, -r, r)
            xmin, xmax = min(xmin, left), max(xmax, left + diameter)
            ymin = min(ymin, -diameter)
        else:
            pens.append(semi.path_d(g, x))
            if b:
                xmin, xmax = min(xmin, x + b[0]), max(xmax, x + b[2])
                ymin, ymax = min(ymin, -b[3]), max(ymax, -b[1])
            if idx == 0:
                s_ink_right = x + b[2]
        x += adv + (SOLA_TRACKING if idx < len(glyphs) - 1 else 0)
    word_d = None
    word_x = None
    if word:
        # a normal word space measured from the end of "a" (after tracking, like the reference)
        x += SOLA_TRACKING + reg.shape(" ")[0][1]
        word_x = x
        parts = []
        for idx, (g, adv) in enumerate(reg.shape(word)):
            b = reg.bounds(g)
            parts.append(reg.path_d(g, x))
            if b:
                xmin, xmax = min(xmin, x + b[0]), max(xmax, x + b[2])
                ymin, ymax = min(ymin, -b[3]), max(ymax, -b[1])
            x += adv + PRODUCT_TRACKING
        word_d = "".join(parts)
    return Lockup("".join(pens), dot, word_d, xmin, xmax, ymin, ymax, word_x)


def svg_for(lk: Lockup, title: str, letter: str, dot: str, word: str, pad: float = 0) -> str:
    x0 = lk.xmin - pad
    y0 = lk.ymin - pad
    w = lk.xmax - lk.xmin + 2 * pad
    h = lk.ymax - lk.ymin + 2 * pad
    cx, cy, r = lk.dot
    body = [
        f'<path fill="{letter}" d="{lk.sola_d}"/>',
        f'<circle fill="{dot}" cx="{ntos(cx)}" cy="{ntos(cy)}" r="{ntos(r)}"/>',
    ]
    if lk.word_d:
        body.append(f'<path fill="{word}" d="{lk.word_d}"/>')
    # width/height give a sensible intrinsic size (48px tall) while staying fully scalable
    hpx = 48
    wpx = round(w / h * hpx, 2)
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{ntos(x0)} {ntos(y0)} {ntos(w)} {ntos(h)}" '
        f'width="{wpx}" height="{hpx}" role="img" aria-label="{title}">'
        f"<title>{title}</title>" + "".join(body) + "</svg>\n"
    )


def dot_svg(color: str) -> str:
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64" '
        f'role="img" aria-label="sola"><title>sola</title><circle cx="32" cy="32" r="30" fill="{color}"/></svg>\n'
    )


def app_icon_svg(bg: str, color: str) -> str:
    # Squircle-ish rounded square (radius 22.5% like iOS), dot = 46% of the tile.
    return (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" width="512" height="512" '
        'role="img" aria-label="sola"><title>sola</title>'
        f'<rect width="512" height="512" rx="115" fill="{bg}"/>'
        f'<circle cx="256" cy="256" r="118" fill="{color}"/></svg>\n'
    )


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--fonts", type=Path, default=Path.home() / ".cache" / "sola-brand" / "fonts")
    ap.add_argument("--no-png", action="store_true", help="skip PNG exports")
    args = ap.parse_args()

    if hb is None:
        print("warning: uharfbuzz not installed; kerning disabled", file=sys.stderr)

    fonts = ensure_fonts(args.fonts)
    semi = Face(fonts["semibold"])
    reg = Face(fonts["regular"])

    out = ROOT / "brand" / "logos"
    svg_dir = out / "svg"
    png_dir = out / "png"
    svg_dir.mkdir(parents=True, exist_ok=True)

    products = TOKENS["color"]["product"]
    data: dict[str, dict] = {}
    written: list[Path] = []
    for logo_id, word, key in PRODUCTS:
        lk = build_lockup(semi, reg, word)
        colour = products[key]["$value"]
        title = products[key]["name"]
        word_on_light = INK if products[key].get("wordColor") == "ink" else colour
        word_on_dark = CREAM if products[key].get("wordColor") == "ink" else colour
        for variant, letter, wc in (("light", INK, word_on_light), ("dark", CREAM, word_on_dark)):
            p = svg_dir / f"{logo_id}-{variant}.svg"
            p.write_text(svg_for(lk, title, letter, colour, wc))
            written.append(p)
        data[key] = {
            "id": logo_id,
            "name": title,
            "color": colour,
            "wordColor": products[key].get("wordColor", "product"),
            "sola": lk.sola_d,
            "dot": [round(v, 2) for v in lk.dot],
            "word": lk.word_d,
            "box": [round(lk.xmin, 1), round(lk.ymin, 1), round(lk.xmax, 1), round(lk.ymax, 1)],
        }

    (svg_dir / "sola-dot.svg").write_text(dot_svg(DOT))
    (svg_dir / "app-icon-light.svg").write_text(app_icon_svg(CREAM, DOT))
    (svg_dir / "app-icon-dark.svg").write_text(app_icon_svg(INK, DOT))
    written += [svg_dir / "sola-dot.svg", svg_dir / "app-icon-light.svg", svg_dir / "app-icon-dark.svg"]

    # The "sola" part is identical across lockups; the sizing box used by the UI is the
    # wordmark's cap box: from the top of "l" (740) to the o/s overshoot below baseline.
    meta = {
        "unitsPerEm": semi.tt["head"].unitsPerEm,
        "capTop": -740,
        "baselineBottom": 9,
        "products": data,
    }
    (out / "wordmark-paths.json").write_text(json.dumps(meta, indent=1) + "\n")

    ts = ROOT / "packages" / "ui" / "src" / "brand" / "wordmark.generated.ts"
    ts.parent.mkdir(parents=True, exist_ok=True)
    lines = [
        "// GENERATED by brand/scripts/build_logos.py — do not edit by hand.",
        "// Outlines: Poppins (SIL OFL 1.1). Units: font units (upm 1000), baseline y=0, y down.",
        "/* eslint-disable */",
        "export interface WordmarkGlyphs {",
        "  name: string",
        "  color: string",
        "  /** 'product' = product word uses the product colour; 'ink' = word uses the letter colour */",
        "  wordColor: 'product' | 'ink'",
        "  dot: readonly [number, number, number]",
        "  word: string | null",
        "  /** [xmin, ymin, xmax, ymax] ink box including descenders */",
        "  box: readonly [number, number, number, number]",
        "}",
        f"export const SOLA_PATH = {json.dumps(data['platform']['sola'])}",
        "export const CAP_TOP = -740",
        "export const BASELINE_BOTTOM = 9",
        "/** Shared line box across the family (i-dots above, descenders below) so lockups share a baseline. */",
        f"export const LINE_TOP = {int(min(d['box'][1] for d in data.values())) - 9}",
        f"export const LINE_BOTTOM = {int(max(d['box'][3] for d in data.values())) + 2}",
        "export const WORDMARKS = {",
    ]
    for key, d in data.items():
        lines.append(
            f"  {json.dumps(key)}: {{ name: {json.dumps(d['name'])}, color: {json.dumps(d['color'])}, "
            f"wordColor: {json.dumps(d['wordColor'])}, dot: {json.dumps(d['dot'])}, "
            f"word: {json.dumps(d['word'])}, box: {json.dumps(d['box'])} }},"
        )
    lines.append("} as const satisfies Record<string, WordmarkGlyphs>")
    lines.append("export type WordmarkProduct = keyof typeof WORDMARKS")
    ts.write_text("\n".join(lines) + "\n")
    written.append(ts)

    if not args.no_png:
        try:
            import cairosvg  # type: ignore
        except Exception:
            print("cairosvg not available; skipping PNG export", file=sys.stderr)
        else:
            png_dir.mkdir(parents=True, exist_ok=True)
            dot_src = (svg_dir / "sola-dot.svg").read_text()
            light_icon = (svg_dir / "app-icon-light.svg").read_text()
            dark_icon = (svg_dir / "app-icon-dark.svg").read_text()
            exports = [
                (dot_src, "favicon-32.png", 32),
                (dot_src, "favicon-16.png", 16),
                (light_icon, "apple-touch-icon-180.png", 180),
                (light_icon, "icon-512.png", 512),
                (dark_icon, "icon-dark-180.png", 180),
                (dark_icon, "icon-dark-512.png", 512),
            ]
            for src, name, size in exports:
                cairosvg.svg2png(bytestring=src.encode(), write_to=str(png_dir / name), output_width=size, output_height=size)
                written.append(png_dir / name)
            for logo_id, _w, _k in PRODUCTS:
                for variant in ("light", "dark"):
                    src = (svg_dir / f"{logo_id}-{variant}.svg").read_text()
                    p = png_dir / f"{logo_id}-{variant}@256h.png"
                    cairosvg.svg2png(bytestring=src.encode(), write_to=str(p), output_height=256)
                    written.append(p)
            # contact sheet for the README
            sheet = contact_sheet(data)
            (out / "contact-sheet.svg").write_text(sheet)
            cairosvg.svg2png(bytestring=sheet.encode(), write_to=str(out / "contact-sheet.png"), output_width=1600)
            written += [out / "contact-sheet.svg", out / "contact-sheet.png"]

    # favicons for the apps (only into apps that exist)
    for app, icon in (("console", "sola-dot.svg"), ("checkout", "sola-dot.svg"), ("ops", "app-icon-dark.svg")):
        pub = ROOT / "apps" / app / "public"
        if (ROOT / "apps" / app).exists():
            pub.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(svg_dir / icon, pub / "favicon.svg")
            if (png_dir / "apple-touch-icon-180.png").exists():
                shutil.copyfile(
                    png_dir / ("icon-dark-180.png" if app == "ops" else "apple-touch-icon-180.png"),
                    pub / "apple-touch-icon.png",
                )

    for p in written:
        print("wrote", p.relative_to(ROOT))
    return 0


def contact_sheet(data: dict[str, dict]) -> str:
    """Two-column sheet: light lockups on cream, dark lockups on ink."""
    row_h = 1400
    col_w = 7200
    rows = []
    keys = list(data.keys())
    for i, key in enumerate(keys):
        d = data[key]
        y = 900 + i * row_h
        for col, (letter, bg) in enumerate(((INK, CREAM), (CREAM, INK))):
            x = 700 + col * col_w
            wc = d["color"] if d["wordColor"] == "product" else letter
            cx, cy, r = d["dot"]
            g = (
                f'<g transform="translate({x - d["box"][0]} {y})">'
                f'<path fill="{letter}" d="{d["sola"]}"/>'
                f'<circle fill="{d["color"]}" cx="{cx}" cy="{cy}" r="{r}"/>'
            )
            if d["word"]:
                g += f'<path fill="{wc}" d="{d["word"]}"/>'
            rows.append(g + "</g>")
    h = 900 + len(keys) * row_h
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {2 * col_w} {h}">'
        f'<rect width="{col_w}" height="{h}" fill="{CREAM}"/>'
        f'<rect x="{col_w}" width="{col_w}" height="{h}" fill="{INK}"/>' + "".join(rows) + "</svg>\n"
    )


if __name__ == "__main__":
    raise SystemExit(main())
