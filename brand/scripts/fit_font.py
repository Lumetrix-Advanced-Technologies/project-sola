#!/usr/bin/env python3
"""Which OFL typeface is the owletly wordmark? Fit candidates against the founders' sample.

    "$HOME/.cache/owletly-brand-venv/bin/python" brand/scripts/fit_font.py

Renders "wletly" in each candidate (google/fonts, SIL OFL) at weights 600-900, scaled to the sample's
73 px x-height and aligned to its "w" and baseline in brand/source/owletly-wordmark.png, searches the
tracking, and scores the overlap of anti-aliased ink coverage (soft IoU = sum(min) / sum(max)).

Result recorded 2026-12-03 (brand/tokens.json font.wordmark):
    0.968  Poppins SemiBold, tracking -0.040 em   <- chosen
    0.879  Instrument Sans 600 · 0.868 Inter 600 · 0.866 DM Sans 600 · 0.842 Poppins Bold
The owlkeeper lockup sample ("wlkeeper") gives the same answer (Poppins SemiBold -0.040, 0.906).
"""
from __future__ import annotations

import io
import urllib.parse
import urllib.request
from pathlib import Path

import cairosvg
import numpy as np
import uharfbuzz as hb
from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont
from PIL import Image

ROOT = Path(__file__).resolve().parents[2]
FONTS = Path.home() / ".cache" / "owletly-brand" / "fonts"
GF = "https://raw.githubusercontent.com/google/fonts/main/ofl/"
CANDIDATES = {
    "Poppins-SemiBold.ttf": "poppins", "Poppins-Bold.ttf": "poppins", "Poppins-ExtraBold.ttf": "poppins",
    "Poppins-Black.ttf": "poppins", "Inter[opsz,wght].ttf": "inter", "PlusJakartaSans[wght].ttf": "plusjakartasans",
    "Manrope[wght].ttf": "manrope", "Figtree[wght].ttf": "figtree", "DMSans[opsz,wght].ttf": "dmsans",
    "Outfit[wght].ttf": "outfit", "Urbanist[wght].ttf": "urbanist", "Onest[wght].ttf": "onest",
    "HankenGrotesk[wght].ttf": "hankengrotesk", "SchibstedGrotesk[wght].ttf": "schibstedgrotesk",
    "InstrumentSans[wdth,wght].ttf": "instrumentsans", "RedHatDisplay[wght].ttf": "redhatdisplay",
    "PublicSans[wght].ttf": "publicsans",
}
# Sample geometry (pixels in owletly-wordmark.png): crop, "w" ink left, baseline, x-height.
X0, X1, Y0, Y1 = 250, 700, 150, 330
LEFT, BASE, XH = 256 - X0, 280 - Y0, 73.0


def fetch(name: str, family: str) -> Path:
    FONTS.mkdir(parents=True, exist_ok=True)
    p = FONTS / name
    if not p.exists():
        urllib.request.urlretrieve(GF + family + "/" + urllib.parse.quote(name), p)
    return p


def target() -> np.ndarray:
    a = np.array(Image.open(ROOT / "brand/source/owletly-wordmark.png").convert("RGB")).astype(float)
    lum = a @ [0.2126, 0.7152, 0.0722]
    bg, ink = np.median(lum[5:40, 5:200]), lum[260:300, 300:340].min()
    return np.clip((bg - lum) / (bg - ink), 0, 1)[Y0:Y1, X0:X1]


def render(tt: TTFont, data: bytes, text: str, track: float) -> np.ndarray:
    gs, order = tt.getGlyphSet(), tt.getGlyphOrder()
    font = hb.Font(hb.Face(data))
    buf = hb.Buffer()
    buf.add_str(text)
    buf.guess_segment_properties()
    hb.shape(font, buf, {"kern": True, "liga": False})
    bp = BoundsPen(gs)
    gs[tt.getBestCmap()[ord("x")]].draw(bp)
    s = XH / bp.bounds[3]
    bp = BoundsPen(gs)
    gs[order[buf.glyph_infos[0].codepoint]].draw(bp)
    lsb, x, d = bp.bounds[0], 0.0, ""
    for inf, pos in zip(buf.glyph_infos, buf.glyph_positions):
        pen = SVGPathPen(gs)
        gs[order[inf.codepoint]].draw(TransformPen(pen, (s, 0, 0, -s, LEFT + (x - lsb) * s, BASE)))
        d += pen.getCommands()
        x += pos.x_advance + track
    W, H = X1 - X0, Y1 - Y0
    svg = f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}"><rect width="{W}" height="{H}" fill="white"/><path d="{d}"/></svg>'
    im = np.array(Image.open(io.BytesIO(cairosvg.svg2png(bytestring=svg.encode()))).convert("L")).astype(float) / 255
    return 1 - im


def main() -> int:
    t = target()
    results = []
    for name, family in CANDIDATES.items():
        path = fetch(name, family)
        base = TTFont(path)
        weights = [None]
        if "fvar" in base:
            lo, hi = next((a.minValue, a.maxValue) for a in base["fvar"].axes if a.axisTag == "wght")
            weights = sorted({min(max(w, lo), hi) for w in (600, 700, 800, 900)})
        for w in weights:
            tt = base
            if w is not None:
                pins = {"wght": w}
                for a in base["fvar"].axes:
                    if a.axisTag == "opsz":
                        pins["opsz"] = min(max(32, a.minValue), a.maxValue)
                    if a.axisTag == "wdth":
                        pins["wdth"] = 100
                tt = instantiateVariableFont(TTFont(path), pins)
            buf = io.BytesIO()
            tt.save(buf)
            data = buf.getvalue()
            tt = TTFont(io.BytesIO(data))
            upm = tt["head"].unitsPerEm
            best = (0.0, 0.0)
            for tr in np.arange(-0.09, 0.0301, 0.0025):
                r = render(tt, data, "wletly", tr * upm)
                sc = float(np.minimum(r, t).sum() / np.maximum(r, t).sum())
                best = max(best, (sc, float(tr)))
            results.append((best[0], name, w, best[1]))
            print(f"{best[0]:.3f}  {name} wght={w} tracking={best[1]:+.4f}em", flush=True)
    results.sort(reverse=True)
    print("\nbest:", results[0])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
