#!/usr/bin/env python3
"""Build the Owletly logos from real Poppins outlines and the measured owl geometry.

Reproducible: the same Poppins TTFs and brand/tokens.json produce byte-identical output.

Outputs (brand/logos/)
  svg/owletly-{light,dark}.svg                the wordmark: owl-face "o" + "wletly"
  svg/owletly-parent-{light,dark}.svg         the parent mark: the owl face gains its ear tufts
  svg/owletly-ops-{light,dark}.svg            owletly ops (internal control plane)
  svg/owl<SUFFIX>-{light,dark}.svg            owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR
  svg/owl-face.svg                            the owl-face "o" glyph (teal)
  svg/owl-head.svg                            the owl head with ear tufts (teal) = favicon.svg
  svg/owl-<product>.svg                       product owl dots (face in the product colour)
  svg/app-icon.svg                            rounded ink tile with the teal owl (ears, big eyes, beak)
  svg/app-icon-maskable.svg                   full-bleed ink square, owl inside the 80% safe circle
  svg/owlkeeper-by-owletly-{light,dark}.svg   app icon + owlkeeper + "by owletly" + slogan
  png/...                                     PNG exports (lockups 256 px tall, favicon and icon sizes)
  favicon/                                    favicon.svg, favicon-16/32.png, apple-touch-icon.png (180),
                                              icon-192/512.png, icon-maskable-192/512.png, site.webmanifest
  contact-sheet.{svg,png}                     every mark on mist and on ink
  wordmark-paths.json                         raw outline data (font units, y down, baseline y = 0)
packages/ui/src/brand/wordmark.generated.ts   the same outlines for the React <Wordmark/>
apps/*/public/                                favicons, only with --apps (the apps are owned by their teams)

Usage
  python3 -m venv "$HOME/.cache/owletly-brand-venv"
  "$HOME/.cache/owletly-brand-venv/bin/pip" install fonttools uharfbuzz cairosvg pillow
  "$HOME/.cache/owletly-brand-venv/bin/python" brand/scripts/build_logos.py [--fonts DIR] [--no-png] [--apps]

Fonts: Poppins (SIL OFL 1.1) from https://github.com/google/fonts/tree/main/ofl/poppins, downloaded into
~/.cache/owletly-brand/fonts when missing. The fonts are never committed; only the outlines are.
Why Poppins: brand/scripts/fit_font.py renders 13 OFL grotesques at 600-900 against
brand/source/owletly-wordmark.png; Poppins SemiBold at -40/1000 em wins with soft IoU 0.968.

Geometry (brand/tokens.json `logo`, measured with a sub-pixel circle fit on the samples):
  * "owletly" is Poppins SemiBold (600) tracked -40/1000 em. The "o" is the owl face: a circle whose
    diameter is (x-height + o overshoot) / 2, sitting on the baseline, 59 units before the "w".
  * Owl units: face radius 50 at (0, 0). Eyes r 18 at (+-18.5, -2.9); pupils r 8.5 nudged 2 toward the
    nose and 3 down; glints r 2.3 up-right of each pupil; beak a downward triangle 12.4 wide, 10.5 tall,
    its top edge 15 below the centre (it touches the bottom of the eyes). Ear tufts: tip (-44.3, -72),
    bases (-39.5, -30.8) and (-15.9, -47.1), mirrored.
  * Products: owl face in the product colour + "wl" (SemiBold, ink) + the suffix in Poppins Bold caps,
    product colour. Dark files use the product's onDark colour for the face and the suffix.
"""
from __future__ import annotations

import argparse
import io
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
except Exception:  # pragma: no cover
    hb = None

ROOT = Path(__file__).resolve().parents[2]
TOKENS = json.loads((ROOT / "brand" / "tokens.json").read_text())
FONT_URL = "https://raw.githubusercontent.com/google/fonts/main/ofl/poppins/{name}"
WEIGHTS = {
    "regular": "Poppins-Regular.ttf",
    "medium": "Poppins-Medium.ttf",
    "semibold": "Poppins-SemiBold.ttf",
    "bold": "Poppins-Bold.ttf",
}

BRAND = {k: v["$value"] for k, v in TOKENS["color"]["brand"].items() if isinstance(v, dict)}
INK, MIST, TEAL, BEAK, EYE = BRAND["ink"], BRAND["mist"], BRAND["teal"], BRAND["beak"], BRAND["eye"]
MUTED, SECONDARY = BRAND["muted"], BRAND["secondary"]
PRODUCTS = TOKENS["color"]["product"]
OWL = TOKENS["logo"]["owl"]
WM = TOKENS["logo"]["wordmark"]
ICON = TOKENS["logo"]["appIcon"]
TRACK = WM["tracking"]  # -40
FACE_GAP = WM["faceGapToW"]  # 59
SUFFIX_TRACK = round(TOKENS["font"]["wordmark"]["productSuffix"]["tracking"] * 1000)
OPS_TRACK = round(TOKENS["font"]["wordmark"]["opsWord"]["tracking"] * 1000)
FAMILY = ["erp", "keeper", "live", "edu", "xr"]


def ntos(v: float) -> str:
    r = round(v, 1)
    if r == 0:
        return "0"
    return str(int(r)) if r == int(r) else f"{r:.1f}"


# ───────────────────────────── fonts ─────────────────────────────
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

    def glyph(self, ch: str) -> str:
        return self.cmap[ord(ch)]

    def shape(self, text: str) -> list[tuple[str, int]]:
        if hb is not None:
            font = hb.Font(hb.Face(self.data))
            buf = hb.Buffer()
            buf.add_str(text)
            buf.guess_segment_properties()
            hb.shape(font, buf, {"kern": True, "liga": False})
            return [(self.order[i.codepoint], p.x_advance) for i, p in zip(buf.glyph_infos, buf.glyph_positions)]
        return [(self.cmap[ord(c)], self.hmtx[self.cmap[ord(c)]][0]) for c in text]

    def path_d(self, glyph: str, dx: float, dy: float = 0, s: float = 1) -> str:
        pen = SVGPathPen(self.gs, ntos=ntos)
        self.gs[glyph].draw(TransformPen(pen, (s, 0, 0, -s, dx, dy)))
        return pen.getCommands()


@dataclass
class Run:
    d: str
    xmin: float
    xmax: float
    ymin: float
    ymax: float
    end: float  # pen position after the last glyph (tracking applied)


def set_text(face: Face, text: str, x: float, tracking: float, y: float = 0, scale: float = 1) -> Run:
    """Outline `text` with its pen starting at x; font units, y down, baseline at y."""
    parts, xmin, xmax, ymin, ymax = [], 1e9, -1e9, 1e9, -1e9
    glyphs = face.shape(text)
    for i, (g, adv) in enumerate(glyphs):
        b = face.bounds(g)
        parts.append(face.path_d(g, x, y, scale))
        if b:
            xmin, xmax = min(xmin, x + b[0] * scale), max(xmax, x + b[2] * scale)
            ymin, ymax = min(ymin, y - b[3] * scale), max(ymax, y - b[1] * scale)
        x += (adv + (tracking if i < len(glyphs) - 1 else 0)) * scale
    return Run("".join(parts), xmin, xmax, ymin, ymax, x)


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


# ───────────────────────────── the owl ─────────────────────────────
def owl_elements(cx: float, cy: float, R: float, face: str, *, ears: bool = False, glint: bool = True, small: bool = False) -> list[str]:
    """SVG elements for the owl head at centre (cx, cy) with face radius R (owl units scaled by R/50).

    small=True is the 16 px cut: eyes and pupils 10% larger, no glints, so the eyes survive the pixel grid.
    """
    k = R / OWL["faceR"]

    def P(x: float, y: float) -> str:
        return f"{ntos(cx + x * k)} {ntos(cy + y * k)}"

    out: list[str] = []
    if ears:
        tip, outer, inner = OWL["ear"]["tip"], OWL["ear"]["outerBase"], OWL["ear"]["innerBase"]
        for sx in (-1, 1):
            # tip → inner base → a point well inside the head → outer base: the head covers the seam
            pts = [(tip[0] * sx, tip[1]), (inner[0] * sx, inner[1]), (-20 * sx, -20), (outer[0] * sx, outer[1])]
            out.append(f'<path fill="{face}" d="M{"L".join(P(x, y) for x, y in pts)}Z"/>')
    out.append(f'<circle fill="{face}" cx="{ntos(cx)}" cy="{ntos(cy)}" r="{ntos(R)}"/>')
    e, p, g = OWL["eye"], OWL["pupil"], OWL["glint"]
    if small:
        e = {**e, "r": e["r"] * 1.1, "dx": e["dx"] * 1.08}
        p = {**p, "r": p["r"] * 1.15}
        glint = False
    for sx in (-1, 1):
        ex, ey = sx * e["dx"], e["dy"]
        out.append(f'<circle fill="{EYE}" cx="{ntos(cx + ex * k)}" cy="{ntos(cy + ey * k)}" r="{ntos(e["r"] * k)}"/>')
    for sx in (-1, 1):
        px, py = sx * (e["dx"] - p["dx"]), e["dy"] + p["dy"]
        out.append(f'<circle fill="{INK}" cx="{ntos(cx + px * k)}" cy="{ntos(cy + py * k)}" r="{ntos(p["r"] * k)}"/>')
        if glint:
            out.append(
                f'<circle fill="{EYE}" cx="{ntos(cx + (px + g["dx"]) * k)}" cy="{ntos(cy + (py + g["dy"]) * k)}" r="{ntos(g["r"] * k)}"/>'
            )
    b = OWL["beak"]
    out.append(f'<path fill="{BEAK}" d="M{P(-b["halfWidth"], b["top"])}L{P(b["halfWidth"], b["top"])}L{P(0, b["top"] + b["height"])}Z"/>')
    return out


def svg_doc(view: tuple[float, float, float, float], body: list[str], title: str, hpx: float = 48, bg: str | None = None) -> str:
    x0, y0, w, h = view
    wpx = round(w / h * hpx, 2)
    rect = f'<rect x="{ntos(x0)}" y="{ntos(y0)}" width="{ntos(w)}" height="{ntos(h)}" fill="{bg}"/>' if bg else ""
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{ntos(x0)} {ntos(y0)} {ntos(w)} {ntos(h)}" '
        f'width="{ntos(wpx)}" height="{ntos(hpx)}" role="img" aria-label="{title}">'
        f"<title>{title}</title>{rect}" + "".join(body) + "</svg>\n"
    )


# ───────────────────────────── lockups ─────────────────────────────
@dataclass
class Mark:
    """Outline geometry of one wordmark; font units, baseline y = 0, y down."""

    letters: str  # ink/mist letters ("wletly", or "wl" for product marks)
    face: tuple[float, float, float]  # cx, cy, r
    word: str | None  # product suffix / "ops" outlines
    xmin: float
    xmax: float
    ymin: float
    ymax: float
    ears: bool = False


class Builder:
    def __init__(self, fonts: dict[str, Path]):
        self.semi = Face(fonts["semibold"])
        self.bold = Face(fonts["bold"])
        self.reg = Face(fonts["regular"])
        self.med = Face(fonts["medium"])
        xh = self.semi.tt["OS/2"].sxHeight
        o_top = self.semi.bounds(self.semi.glyph("o"))[3]
        self.D = (xh + o_top) / 2
        self.R = self.D / 2
        self.xh = xh
        self.l_top = -self.semi.bounds(self.semi.glyph("l"))[3]

    def letters(self, text: str) -> Run:
        """Letters after the owl face: the first glyph's ink starts FACE_GAP after the face."""
        g0 = self.semi.shape(text[0])[0][0]
        x = self.D + FACE_GAP - self.semi.bounds(g0)[0]
        return set_text(self.semi, text, x, TRACK)

    def face(self) -> tuple[float, float, float]:
        return (self.R, -self.R, self.R)

    def mark(self, kind: str, ears: bool = False) -> Mark:
        cx, cy, r = self.face()
        if kind in ("owletly", "ops"):
            run = self.letters("wletly")
            word = None
            xmax = run.xmax
            ymax = run.ymax
            ymin = run.ymin
            if kind == "ops":
                # one normal word space (Regular), then "ops" one weight family lighter
                x = run.end + TRACK + self.reg.shape(" ")[0][1]
                w = set_text(self.reg, "ops", x, OPS_TRACK)
                word, xmax, ymax, ymin = w.d, w.xmax, max(ymax, w.ymax), min(ymin, w.ymin)
            top = min(ymin, cy - r)
            if ears:
                top = min(top, cy + OWL["ear"]["tip"][1] * r / OWL["faceR"])
            return Mark(run.d, (cx, cy, r), word, 0, xmax, top, max(ymax, 0), ears)
        if kind == "owlkeeper-lower":
            run = self.letters("wlkeeper")
            return Mark(run.d, (cx, cy, r), None, 0, run.xmax, min(run.ymin, cy - r), run.ymax)
        # product: "wl" + SUFFIX
        run = self.letters("wl")
        suffix = PRODUCTS[kind]["suffix"]
        x = run.end + TRACK
        w = set_text(self.bold, suffix, x, SUFFIX_TRACK)
        return Mark(run.d, (cx, cy, r), w.d, 0, w.xmax, min(run.ymin, w.ymin, cy - r), max(0, run.ymax, w.ymax))


def mark_body(m: Mark, letter: str, face: str, word: str | None, *, glint: bool = True) -> list[str]:
    cx, cy, r = m.face
    body = owl_elements(cx, cy, r, face, ears=m.ears, glint=glint)
    body.append(f'<path fill="{letter}" d="{m.letters}"/>')
    if m.word:
        body.append(f'<path fill="{word}" d="{m.word}"/>')
    return body


def view_of(m: Mark, pad: float = 0) -> tuple[float, float, float, float]:
    return (m.xmin - pad, m.ymin - pad, m.xmax - m.xmin + 2 * pad, m.ymax - m.ymin + 2 * pad)


def app_icon_body(size: float = 512, *, rounded: bool = True, maskable: bool = False, glint: bool = True, tile: str = INK) -> list[str]:
    rx = ICON["cornerRadius"] * size if rounded else 0
    body = [f'<rect width="{ntos(size)}" height="{ntos(size)}" rx="{ntos(rx)}" fill="{tile}"/>']
    if maskable:
        # Android masks to as little as a circle of radius 0.4 * size: the owl (ears included) fits inside it.
        R = 0.255 * size
        cx, cy = size / 2, size / 2 + 0.24 * R
    else:
        R = ICON["faceDiameter"] * size / 2
        cx, cy = size / 2, ICON["faceCentre"][1] * size
    return body + owl_elements(cx, cy, R, TEAL, ears=True, glint=glint)


def owl_only_svg(face: str, *, ears: bool, title: str, glint: bool = True, small: bool = False) -> str:
    R = 50
    top = OWL["ear"]["tip"][1] if ears else -R
    body = owl_elements(0, 0, R, face, ears=ears, glint=glint, small=small)
    pad = 1
    return svg_doc((-R - pad, top - pad, 2 * R + 2 * pad, R - top + 2 * pad), body, title, hpx=64)


# ───────────────────────────── main ─────────────────────────────
def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--fonts", type=Path, default=Path.home() / ".cache" / "owletly-brand" / "fonts")
    ap.add_argument("--no-png", action="store_true", help="skip PNG exports")
    ap.add_argument("--apps", action="store_true", help="also copy favicons into apps/*/public")
    args = ap.parse_args()
    if hb is None:
        print("warning: uharfbuzz not installed; kerning disabled", file=sys.stderr)

    b = Builder(ensure_fonts(args.fonts))
    out = ROOT / "brand" / "logos"
    svg_dir, png_dir, fav_dir = out / "svg", out / "png", out / "favicon"
    # start clean so renamed marks never leave stale files (PNG folders only when PNGs are rebuilt)
    for d in (svg_dir,) if args.no_png else (svg_dir, png_dir, fav_dir):
        if d.exists():
            shutil.rmtree(d)
    for d in (svg_dir, png_dir, fav_dir):
        d.mkdir(parents=True, exist_ok=True)
    written: list[Path] = []

    def write(p: Path, text: str) -> None:
        p.write_text(text)
        written.append(p)

    # wordmarks ------------------------------------------------------------
    marks: dict[str, Mark] = {
        "owletly": b.mark("owletly"),
        "owletly-parent": b.mark("owletly", ears=True),
        "owletly-ops": b.mark("ops"),
    }
    for pid in FAMILY:
        marks[f"owl{PRODUCTS[pid]['suffix']}"] = b.mark(pid)
    lockups: list[tuple[str, str, str, str]] = []  # (file id, title, light face/word, dark face/word)
    for fid, m in marks.items():
        if fid.startswith("owletly"):
            title = "owletly ops" if fid == "owletly-ops" else "owletly"
            variants = (("light", INK, TEAL, MUTED), ("dark", MIST, TEAL, BRAND["hairline"]))
        else:
            pid = next(p for p in FAMILY if f"owl{PRODUCTS[p]['suffix']}" == fid)
            title = PRODUCTS[pid]["name"]
            variants = (("light", INK, PRODUCTS[pid]["$value"], PRODUCTS[pid]["$value"]), ("dark", MIST, PRODUCTS[pid]["onDark"], PRODUCTS[pid]["onDark"]))
        for variant, letter, face, word in variants:
            if fid == "owletly-ops":
                word = letter  # "ops" stays in the letter colour, one weight lighter
            write(svg_dir / f"{fid}-{variant}.svg", svg_doc(view_of(m), mark_body(m, letter, face, word), title))
        lockups.append((fid, title, "", ""))

    # owl glyphs -------------------------------------------------------------
    write(svg_dir / "owl-face.svg", owl_only_svg(TEAL, ears=False, title="owletly owl"))
    write(svg_dir / "owl-head.svg", owl_only_svg(TEAL, ears=True, title="owletly"))
    write(svg_dir / "owl-head-small.svg", owl_only_svg(TEAL, ears=True, title="owletly", glint=False))
    write(svg_dir / "owl-face-small.svg", owl_only_svg(TEAL, ears=False, title="owletly", small=True))
    for pid in FAMILY:
        write(svg_dir / f"owl-{pid}.svg", owl_only_svg(PRODUCTS[pid]["$value"], ears=False, title=PRODUCTS[pid]["name"]))
        write(svg_dir / f"owl-{pid}-dark.svg", owl_only_svg(PRODUCTS[pid]["onDark"], ears=False, title=PRODUCTS[pid]["name"]))

    # app icons ---------------------------------------------------------------
    icon = svg_doc((0, 0, 512, 512), app_icon_body(), "owletly", hpx=512)
    write(svg_dir / "app-icon.svg", icon)
    write(svg_dir / "app-icon-maskable.svg", svg_doc((0, 0, 512, 512), app_icon_body(rounded=False, maskable=True), "owletly", hpx=512))
    square = svg_doc((0, 0, 512, 512), app_icon_body(rounded=False), "owletly", hpx=512)

    # owlkeeper by owletly lockup (brand/source/owletly-owlkeeper-appicon.png) -----------------
    # Measured on the sample in pixels and converted with its 43 px x-height: tile 169, gap 70, tile top
    # 63 above the baseline; "by owletly" Regular at a 15.5 px em, baseline 47.5 below; the slogan
    # Medium at a 25 px em, baseline 100.5 below. Left edges of the three lines align with the owl face.
    kl = b.mark("owlkeeper-lower")
    upx = b.xh / 43  # font units per sample pixel
    tile = 169 * upx
    gap = 70 * upx
    tile_top = -63 * upx
    word_x = tile + gap - kl.xmin
    by_run = set_text(b.reg, "by owletly", 0, 0, 47.5 * upx, 15.5 * upx / 1000)
    sl_run = set_text(b.med, PRODUCTS["keeper"]["slogan"], 0, -10, 100.5 * upx, 25 * upx / 1000)
    text_x = tile + gap

    def lockup_svg(dark: bool) -> str:
        letter, muted, slogan_fill = (MIST, "#93ABAD", "#B9CDCE") if dark else (INK, MUTED, SECONDARY)
        face = PRODUCTS["keeper"]["onDark"] if dark else TEAL
        s = 512 / tile
        # on ink the tile lifts to the dark surface-2 so its edge stays visible
        tile_fill = TOKENS["color"]["theme"]["dark"]["surface-2"] if dark else INK
        body = [f'<g transform="translate(0 {ntos(tile_top)}) scale({1 / s:.6f})">' + "".join(app_icon_body(tile=tile_fill)) + "</g>"]
        cx, cy, r = kl.face
        inner = owl_elements(cx, cy, r, face) + [f'<path fill="{letter}" d="{kl.letters}"/>']
        body.append(f'<g transform="translate({ntos(word_x)} 0)">' + "".join(inner) + "</g>")
        body.append(f'<g transform="translate({ntos(text_x - by_run.xmin)} 0)"><path fill="{muted}" d="{by_run.d}"/></g>')
        body.append(f'<g transform="translate({ntos(text_x - sl_run.xmin)} 0)"><path fill="{slogan_fill}" d="{sl_run.d}"/></g>')
        right = max(word_x + kl.xmax, text_x - sl_run.xmin + sl_run.xmax, text_x - by_run.xmin + by_run.xmax)
        bottom = max(tile_top + tile, sl_run.ymax)
        pad = 0
        return svg_doc((-pad, tile_top - pad, right + 2 * pad, bottom - tile_top + 2 * pad), body, "owlkeeper by owletly", hpx=120)

    write(svg_dir / "owlkeeper-by-owletly-light.svg", lockup_svg(False))
    write(svg_dir / "owlkeeper-by-owletly-dark.svg", lockup_svg(True))

    # data for the UI -----------------------------------------------------------
    wl = b.letters("wl")
    data = {
        "unitsPerEm": b.semi.tt["head"].unitsPerEm,
        "xHeight": b.xh,
        "lTop": round(b.l_top, 1),
        "face": [round(v, 2) for v in b.face()],
        "owletly": {"letters": marks["owletly"].letters, "box": box(marks["owletly"])},
        "ops": {"word": marks["owletly-ops"].word, "box": box(marks["owletly-ops"])},
        "wl": wl.d,
        "earTop": round(b.face()[1] + OWL["ear"]["tip"][1] * b.R / OWL["faceR"], 1),
        "products": {
            pid: {
                "name": PRODUCTS[pid]["name"],
                "suffix": PRODUCTS[pid]["suffix"],
                "color": PRODUCTS[pid]["$value"],
                "onDark": PRODUCTS[pid]["onDark"],
                "word": marks[f"owl{PRODUCTS[pid]['suffix']}"].word,
                "box": box(marks[f"owl{PRODUCTS[pid]['suffix']}"]),
            }
            for pid in FAMILY
        },
    }
    p = out / "wordmark-paths.json"
    p.write_text(json.dumps(data, indent=1, ensure_ascii=False) + "\n")
    written.append(p)
    written.append(write_ts(data))

    # PNGs ----------------------------------------------------------------------
    if not args.no_png:
        try:
            import cairosvg  # type: ignore
        except Exception:
            print("cairosvg not available; skipping PNG export", file=sys.stderr)
        else:
            def png(src: str, dest: Path, w: int | None = None, h: int | None = None) -> None:
                cairosvg.svg2png(bytestring=src.encode(), write_to=str(dest), output_width=w, output_height=h)
                written.append(dest)

            for f in sorted(svg_dir.glob("*.svg")):
                if f.stem.startswith(("owletly", "owl")) and not f.stem.startswith(("owl-",)):
                    png(f.read_text(), png_dir / f"{f.stem}@256h.png", h=256)
            for f in sorted(svg_dir.glob("owl-*.svg")):
                png(f.read_text(), png_dir / f"{f.stem}@256.png", h=256)
            png(icon, png_dir / "app-icon-1024.png", 1024, 1024)
            small = (svg_dir / "owl-head-small.svg").read_text()
            head = (svg_dir / "owl-head.svg").read_text()
            shutil.copyfile(svg_dir / "owl-head.svg", fav_dir / "favicon.svg")
            written.append(fav_dir / "favicon.svg")
            # 16 px drops the ear tufts: the face then fills the square and the eyes stay readable
            png(square_owl((svg_dir / "owl-face-small.svg").read_text(), 16), fav_dir / "favicon-16.png", 16, 16)
            png(square_owl(small, 32), fav_dir / "favicon-32.png", 32, 32)
            png(square_owl(head, 48), fav_dir / "favicon-48.png", 48, 48)
            png(square, fav_dir / "apple-touch-icon.png", 180, 180)
            png(icon, fav_dir / "icon-192.png", 192, 192)
            png(icon, fav_dir / "icon-512.png", 512, 512)
            mask = (svg_dir / "app-icon-maskable.svg").read_text()
            png(mask, fav_dir / "icon-maskable-192.png", 192, 192)
            png(mask, fav_dir / "icon-maskable-512.png", 512, 512)
            manifest = {
                "name": "owletly",
                "short_name": "owletly",
                "theme_color": INK,
                "background_color": MIST,
                "display": "standalone",
                "icons": [
                    {"src": "/icon-192.png", "sizes": "192x192", "type": "image/png"},
                    {"src": "/icon-512.png", "sizes": "512x512", "type": "image/png"},
                    {"src": "/icon-maskable-192.png", "sizes": "192x192", "type": "image/png", "purpose": "maskable"},
                    {"src": "/icon-maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
                ],
            }
            (fav_dir / "site.webmanifest").write_text(json.dumps(manifest, indent=2) + "\n")
            written.append(fav_dir / "site.webmanifest")
            sheet = contact_sheet(svg_dir)
            (out / "contact-sheet.svg").write_text(sheet)
            png(sheet, out / "contact-sheet.png", w=1800)
            written.append(out / "contact-sheet.svg")

    if args.apps:
        for app in ("console", "checkout", "ops"):
            if not (ROOT / "apps" / app).exists():
                continue
            pub = ROOT / "apps" / app / "public"
            pub.mkdir(parents=True, exist_ok=True)
            for name in ("favicon.svg", "favicon-32.png", "apple-touch-icon.png", "icon-192.png", "icon-512.png", "icon-maskable-512.png"):
                if (fav_dir / name).exists():
                    shutil.copyfile(fav_dir / name, pub / name)
                    written.append(pub / name)

    for p in written:
        print("wrote", p.relative_to(ROOT))
    return 0


def square_owl(svg: str, size: int) -> str:
    """Centre a (taller-than-wide) owl-head SVG in a square canvas for favicon PNGs."""
    import re

    m = re.search(r'viewBox="([-\d.]+) ([-\d.]+) ([-\d.]+) ([-\d.]+)"', svg)
    assert m
    x0, y0, w, h = (float(v) for v in m.groups())
    side = max(w, h)
    nx, ny = x0 - (side - w) / 2, y0 - (side - h) / 2
    svg = svg.replace(m.group(0), f'viewBox="{ntos(nx)} {ntos(ny)} {ntos(side)} {ntos(side)}"')
    return re.sub(r'width="[\d.]+" height="[\d.]+"', f'width="{size}" height="{size}"', svg, count=1)


def box(m: Mark) -> list[float]:
    return [round(m.xmin, 1), round(m.ymin, 1), round(m.xmax, 1), round(m.ymax, 1)]


def write_ts(data: dict) -> Path:
    ts = ROOT / "packages" / "ui" / "src" / "brand" / "wordmark.generated.ts"
    o = TOKENS["logo"]["owl"]
    owl = {
        "faceR": o["faceR"],
        "eye": [o["eye"]["dx"], o["eye"]["dy"], o["eye"]["r"]],
        "pupil": [o["pupil"]["dx"], o["pupil"]["dy"], o["pupil"]["r"]],
        "glint": [o["glint"]["dx"], o["glint"]["dy"], o["glint"]["r"]],
        "beak": [o["beak"]["top"], o["beak"]["halfWidth"], o["beak"]["height"]],
        "ear": [o["ear"]["tip"], o["ear"]["innerBase"], o["ear"]["outerBase"]],
    }
    # The owl geometry gets its own tiny module: the spinner and the mascot need it on the checkout's critical
    # path, the wordmark outlines (several KB) must stay out of it.
    owl_ts = ts.parent / "owl.generated.ts"
    owl_ts.write_text(
        "\n".join(
            [
                "// GENERATED by brand/scripts/build_logos.py — do not edit by hand.",
                "/* eslint-disable */",
                "/** Owl geometry (owl units: face radius 50 at 0,0; y down). From brand/tokens.json logo.owl. */",
                f"export const OWL = {json.dumps(owl)} as const",
            ]
        )
        + "\n"
    )
    lines = [
        "// GENERATED by brand/scripts/build_logos.py — do not edit by hand.",
        "// Outlines: Poppins (SIL OFL 1.1). Units: font units (upm 1000), baseline y=0, y down.",
        "/* eslint-disable */",
        "export { OWL } from './owl.generated.js'",
        "/** Owl face inside the wordmark: [cx, cy, r] in font units (it replaces the o and sits on the baseline). */",
        f"export const FACE = {json.dumps(data['face'])} as const",
        f"export const L_TOP = {data['lTop']}",
        f"export const X_HEIGHT = {data['xHeight']}",
        f"export const EAR_TOP = {data['earTop']}",
        "/** 'wletly' after the owl face. */",
        f"export const OWLETLY_LETTERS = {json.dumps(data['owletly']['letters'])}",
        f"export const OWLETLY_BOX = {json.dumps(data['owletly']['box'])} as const",
        "/** ' ops' after 'owletly' (Poppins Regular). */",
        f"export const OPS_WORD = {json.dumps(data['ops']['word'])}",
        f"export const OPS_BOX = {json.dumps(data['ops']['box'])} as const",
        "/** 'wl' shared by every product wordmark. */",
        f"export const WL_LETTERS = {json.dumps(data['wl'])}",
        "export interface ProductGlyphs {",
        "  name: string",
        "  suffix: string",
        "  color: string",
        "  onDark: string",
        "  /** suffix outlines (Poppins Bold caps) */",
        "  word: string",
        "  /** [xmin, ymin, xmax, ymax] ink box */",
        "  box: readonly [number, number, number, number]",
        "}",
        "export const PRODUCT_GLYPHS = {",
    ]
    for pid, d in data["products"].items():
        lines.append(
            f"  {pid}: {{ name: {json.dumps(d['name'])}, suffix: {json.dumps(d['suffix'])}, color: {json.dumps(d['color'])}, "
            f"onDark: {json.dumps(d['onDark'])}, word: {json.dumps(d['word'])}, box: {json.dumps(d['box'])} }},"
        )
    lines.append("} as const satisfies Record<string, ProductGlyphs>")
    lines.append("export type FamilyProduct = keyof typeof PRODUCT_GLYPHS")
    lines.append("/** Shared line box (ear tips and ascenders above, the y descender below) so marks share a baseline. */")
    tops = [data["owletly"]["box"][1], data["earTop"]] + [d["box"][1] for d in data["products"].values()]
    bottoms = [data["owletly"]["box"][3]] + [d["box"][3] for d in data["products"].values()]
    lines.append(f"export const LINE_TOP = {int(min(tops)) - 12}")
    lines.append(f"export const LINE_BOTTOM = {int(max(bottoms)) + 4}")
    ts.write_text("\n".join(lines) + "\n")
    return ts


def contact_sheet(svg_dir: Path) -> str:
    """Every mark on mist (left) and on ink (right), plus the owls and icons along the top."""
    import re

    def inner(name: str) -> tuple[str, tuple[float, float, float, float]]:
        s = (svg_dir / name).read_text()
        vb = tuple(float(v) for v in re.search(r'viewBox="([^"]+)"', s).group(1).split())  # type: ignore[union-attr]
        body = re.sub(r"^<svg[^>]*>|</svg>\s*$", "", s.strip())
        body = re.sub(r"<title>.*?</title>", "", body)
        return body, vb  # type: ignore[return-value]

    W, colw = 3600, 1800
    parts: list[str] = []

    def place(name: str, x: float, y: float, h: float) -> float:
        body, (vx, vy, vw, vh) = inner(name)
        s = h / vh
        parts.append(f'<g transform="translate({ntos(x)} {ntos(y)}) scale({s:.5f}) translate({ntos(-vx)} {ntos(-vy)})">{body}</g>')
        return vw * s

    # band 1 (mist, full width): icons, the owl head and face, the product owls (light and dark sets)
    band = 520
    parts.append(f'<rect width="{W}" height="{band}" fill="{MIST}"/>')
    x, y = 140, 110
    for name, h in (("app-icon.svg", 300), ("app-icon-maskable.svg", 300), ("owl-head.svg", 300), ("owl-face.svg", 200)):
        x += place(name, x, y + (300 - h), h) + 100
    for pid in FAMILY:
        x += place(f"owl-{pid}.svg", x, y + 180, 120) + 60
    parts.append(f'<rect x="{ntos(x)}" y="{y + 150}" width="{ntos(W - x - 60)}" height="180" rx="24" fill="{INK}"/>')
    x += 60
    for pid in FAMILY:
        x += place(f"owl-{pid}-dark.svg", x, y + 180, 120) + 60
    # band 2: every lockup, light on mist (left) and dark on ink (right)
    y = band + 120
    rows = [("owletly", 150), ("owletly-parent", 170), ("owletly-ops", 150)] + [(f"owl{TOKENS['color']['product'][p]['suffix']}", 120) for p in FAMILY]
    top = band
    for fid, h in rows:
        place(f"{fid}-light.svg", 160, y, h)
        place(f"{fid}-dark.svg", colw + 160, y, h)
        y += h + 110
    place("owlkeeper-by-owletly-light.svg", 160, y, 260)
    place("owlkeeper-by-owletly-dark.svg", colw + 160, y, 260)
    y += 260 + 140
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {y}">'
        f'<rect y="{top}" width="{colw}" height="{y - top}" fill="{MIST}"/><rect x="{colw}" y="{top}" width="{colw}" height="{y - top}" fill="{INK}"/>'
        + "".join(parts)
        + "</svg>\n"
    )


if __name__ == "__main__":
    raise SystemExit(main())
