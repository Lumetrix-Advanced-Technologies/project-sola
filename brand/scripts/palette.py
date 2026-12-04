#!/usr/bin/env python3
"""Owletly palette maths: WCAG contrast, OKLCH text-safe variants and a token check.

    python3 brand/scripts/palette.py            # print the contrast tables used in kb/brand/brand-guidelines.md §4
    python3 brand/scripts/palette.py --derive   # recompute the -text / -on-dark variants from the masters
    python3 brand/scripts/palette.py --check    # exit 1 if brand/tokens.json breaks a contrast rule

Standard library only. Contrast is WCAG 2.x relative luminance. Variants keep the master's OKLCH hue and
step lightness by 0.001 (chroma scaled with lightness when darkening, reduced only to stay in sRGB when
lightening) until the colour reaches TARGET on every surface of the theme. TARGET is 4.6:1, 0.1 above AA,
so rounding never drops a value under 4.5.
"""
from __future__ import annotations

import argparse
import json
import math
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
TARGET = 4.6


# ── WCAG ─────────────────────────────────────────────────────────────────────
def _lin(c: float) -> float:
    return c / 12.92 if c <= 0.04045 else ((c + 0.055) / 1.055) ** 2.4


def rgb(hex_: str) -> tuple[float, float, float]:
    h = hex_.lstrip("#")
    return tuple(int(h[i : i + 2], 16) / 255 for i in (0, 2, 4))  # type: ignore[return-value]


def lum(hex_: str) -> float:
    r, g, b = (_lin(c) for c in rgb(hex_))
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


def contrast(a: str, b: str) -> float:
    hi, lo = sorted((lum(a), lum(b)), reverse=True)
    return (hi + 0.05) / (lo + 0.05)


# ── OKLab / OKLCH (Björn Ottosson) ──────────────────────────────────────────
def to_oklch(hex_: str) -> tuple[float, float, float]:
    r, g, b = (_lin(c) for c in rgb(hex_))
    l_ = 0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b
    m_ = 0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b
    s_ = 0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b
    l_, m_, s_ = (math.copysign(abs(v) ** (1 / 3), v) for v in (l_, m_, s_))
    L = 0.2104542553 * l_ + 0.7936177850 * m_ - 0.0040720468 * s_
    a = 1.9779984951 * l_ - 2.4285922050 * m_ + 0.4505937099 * s_
    bb = 0.0259040371 * l_ + 0.7827717662 * m_ - 0.8086757660 * s_
    return L, math.hypot(a, bb), math.degrees(math.atan2(bb, a)) % 360


def from_oklch(L: float, C: float, H: float) -> tuple[float, float, float] | None:
    a, b = C * math.cos(math.radians(H)), C * math.sin(math.radians(H))
    l_ = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3
    m_ = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3
    s_ = (L - 0.0894841775 * a - 1.2914855480 * b) ** 3
    r = 4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_
    g = -1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_
    bl = -0.0041960863 * l_ - 0.7034186147 * m_ + 1.7076147010 * s_
    out = []
    for c in (r, g, bl):
        if c < -1e-4 or c > 1 + 1e-4:
            return None
        c = min(max(c, 0.0), 1.0)
        out.append(12.92 * c if c <= 0.0031308 else 1.055 * c ** (1 / 2.4) - 0.055)
    return out[0], out[1], out[2]


def hexof(c: tuple[float, float, float]) -> str:
    return "#" + "".join(f"{round(v * 255):02X}" for v in c)


def delta_e(a: str, b: str) -> float:
    """OKLab distance ×100."""
    La, Ca, Ha = to_oklch(a)
    Lb, Cb, Hb = to_oklch(b)
    aa, ab = Ca * math.cos(math.radians(Ha)), Ca * math.sin(math.radians(Ha))
    ba, bb = Cb * math.cos(math.radians(Hb)), Cb * math.sin(math.radians(Hb))
    return 100 * math.sqrt((La - Lb) ** 2 + (aa - ba) ** 2 + (ab - bb) ** 2)


def worst(color: str, surfaces: list[str]) -> float:
    return min(contrast(color, s) for s in surfaces)


def darken_until(master: str, surfaces: list[str], target: float = TARGET) -> str:
    if worst(master, surfaces) >= target:
        return master
    L0, C0, H = to_oklch(master)
    L = L0
    while L > 0.05:
        L -= 0.001
        c = from_oklch(L, C0 * L / L0, H)
        if c and worst(hexof(c), surfaces) >= target:
            return hexof(c)
    raise ValueError(master)


def lighten_until(master: str, surfaces: list[str], target: float = TARGET) -> str:
    if worst(master, surfaces) >= target:
        return master
    L, C0, H = to_oklch(master)
    while L < 0.99:
        L += 0.001
        C = C0
        c = from_oklch(L, C, H)
        while c is None and C > 0:
            C -= 0.002
            c = from_oklch(L, C, H)
        if c and worst(hexof(c), surfaces) >= target:
            return hexof(c)
    raise ValueError(master)


# ── tokens ───────────────────────────────────────────────────────────────────
def load_tokens() -> dict:
    return json.loads((ROOT / "brand" / "tokens.json").read_text())


SURFACE_KEYS = ("bg", "surface", "surface-2", "sunken")


def surfaces(tokens: dict, mode: str) -> list[str]:
    t = tokens["color"]["theme"][mode]
    return [t[k] for k in SURFACE_KEYS]


def derive(tokens: dict) -> dict[str, dict[str, str]]:
    light, dark = surfaces(tokens, "light"), surfaces(tokens, "dark")
    out = {}
    for pid, p in tokens["color"]["product"].items():
        out[pid] = {"text": darken_until(p["$value"], light), "onDark": lighten_until(p["$value"], dark)}
    return out


def report(tokens: dict) -> None:
    light, dark = surfaces(tokens, "light"), surfaces(tokens, "dark")
    tl, td = tokens["color"]["theme"]["light"], tokens["color"]["theme"]["dark"]
    print("## Text on surfaces (worst surface in brackets)\n")
    print("| token | light | on bg | worst light | dark | on bg | worst dark |")
    print("|---|---|--:|--:|---|--:|--:|")
    for k in ("text", "text-muted", "text-subtle", "text-faint", "accent", "accent-strong", "focus"):
        print(
            f"| {k} | `{tl[k]}` | {contrast(tl[k], tl['bg']):.2f} | {worst(tl[k], light):.2f} "
            f"| `{td[k]}` | {contrast(td[k], td['bg']):.2f} | {worst(td[k], dark):.2f} |"
        )
    print("\n## Product colours\n")
    print("| product | master | on light bg | worst light | on ink bg | worst dark | -text | worst light | -on-dark | worst dark |")
    print("|---|---|--:|--:|--:|--:|---|--:|---|--:|")
    for pid, p in tokens["color"]["product"].items():
        m = p["$value"]
        t, d = p.get("text", m), p.get("onDark", m)
        print(
            f"| {pid} | `{m}` | {contrast(m, tl['bg']):.2f} | {worst(m, light):.2f} | {contrast(m, td['bg']):.2f} | "
            f"{worst(m, dark):.2f} | `{t}` | {worst(t, light):.2f} | `{d}` | {worst(d, dark):.2f} |"
        )
    print("\n## Fills and labels\n")
    for mode, t in (("light", tl), ("dark", td)):
        print(f"- {mode}: on-accent `{t['on-accent']}` on accent-fill `{t['accent-fill']}` = {contrast(t['on-accent'], t['accent-fill']):.2f}")
    brand = tokens["color"]["brand"]
    print(f"- beak `{brand['beak']['$value']}` on teal `{brand['teal']['$value']}` = {contrast(brand['beak']['$value'], brand['teal']['$value']):.2f}")
    print(f"- teal face on ink tile = {contrast(brand['teal']['$value'], brand['ink']['$value']):.2f}")
    print("\n## Product master distances (OKLab ΔE ×100)\n")
    ids = list(tokens["color"]["product"].keys())
    for i, a in enumerate(ids):
        for b in ids[i + 1 :]:
            ca, cb = tokens["color"]["product"][a]["$value"], tokens["color"]["product"][b]["$value"]
            if ca != cb:
                print(f"- {a} / {b}: {delta_e(ca, cb):.1f}")


def check(tokens: dict) -> list[str]:
    errs: list[str] = []
    light, dark = surfaces(tokens, "light"), surfaces(tokens, "dark")
    for mode, surf in (("light", light), ("dark", dark)):
        t = tokens["color"]["theme"][mode]
        for k in ("text", "text-muted", "text-subtle", "accent-strong"):
            if worst(t[k], surf) < 4.5:
                errs.append(f"{mode} {k} {t[k]} is {worst(t[k], surf):.2f}:1 on its worst surface (needs 4.5)")
        if worst(t["focus"], surf) < 3:
            errs.append(f"{mode} focus {t['focus']} below 3:1")
        if contrast(t["on-accent"], t["accent-fill"]) < 4.5:
            errs.append(f"{mode} on-accent on accent-fill below 4.5")
        for k, v in tokens["color"]["status"][mode].items():
            if k != "neutral" and worst(v, surf) < 3:
                errs.append(f"{mode} status {k} {v} below 3:1")
    for pid, p in tokens["color"]["product"].items():
        if worst(p["text"], light) < 4.5:
            errs.append(f"{pid}.text {p['text']} below 4.5 on a light surface")
        if worst(p["onDark"], dark) < 4.5:
            errs.append(f"{pid}.onDark {p['onDark']} below 4.5 on a dark surface")
        # wordmarks are logotypes (exempt) but we hold them to large-text 3:1
        if contrast(p["$value"], tokens["color"]["theme"]["light"]["bg"]) < 3:
            errs.append(f"{pid} master below 3:1 on the light background (wordmark)")
    return errs


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--derive", action="store_true")
    ap.add_argument("--check", action="store_true")
    args = ap.parse_args()
    tokens = load_tokens()
    if args.derive:
        print(json.dumps(derive(tokens), indent=2))
        return 0
    if args.check:
        errs = check(tokens)
        for e in errs:
            print("FAIL", e)
        print("ok" if not errs else f"{len(errs)} problem(s)")
        return 1 if errs else 0
    report(tokens)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
