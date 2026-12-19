#!/usr/bin/env python3
"""Generate the Word edition of PRD v2, "owletly PRD v2.docx" at the repository root, from kb/product/prd-v2.md.

The Markdown is the source of truth: edit kb/product/prd-v2.md, never the Word file, then run this again
(BUG-0650: the earlier Word edition was a hand-made copy that drifted from the Markdown and kept the former name).

    python3 -m venv /tmp/prd-docx && /tmp/prd-docx/bin/pip install -r kb/product/tools/requirements.txt
    /tmp/prd-docx/bin/python kb/product/tools/prd_docx.py              # writes "owletly PRD v2.docx"
    /tmp/prd-docx/bin/python kb/product/tools/prd_docx.py --date 2026-12-05 --out /tmp/prd.docx

kb/product/tools/requirements.txt pins python-docx (1.2.0) and what it resolved to, so the Word edition is
reproducible. Both tools are ruff format clean under services/brain's ruleset (kb/product/tools/ruff.toml extends it):
services/brain/.venv/bin/ruff format --check kb/product/tools.

What it understands is the Markdown subset the PRD uses: ATX headings, paragraphs, block quotes, bullet and numbered
lists (two levels), pipe tables, horizontal rules, inline code, bold, italic and links. Mermaid blocks cannot be drawn
in Word, so the two diagram types the PRD uses are written out: a flowchart becomes a table (one row per subgraph and
what it hands on), a sequence diagram becomes numbered steps. Relative links keep their words (the KB paths do not
exist outside the repository); web links stay clickable. Brand: Poppins headings (Word falls back when it is not
installed), Arial body, ink #0E2E32 text, owl teal accents (brand/tokens.json), logos from brand/logos/png.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import re
import sys
from pathlib import Path

try:
    from docx import Document
    from docx.enum.section import WD_ORIENT
    from docx.enum.style import WD_STYLE_TYPE
    from docx.enum.table import WD_CELL_VERTICAL_ALIGNMENT, WD_TABLE_ALIGNMENT
    from docx.enum.text import WD_BREAK, WD_TAB_ALIGNMENT
    from docx.opc.constants import RELATIONSHIP_TYPE as RT
    from docx.oxml import OxmlElement
    from docx.oxml.ns import qn
    from docx.shared import Inches, Pt, RGBColor
except ImportError:  # pragma: no cover - explained to the person running it
    sys.exit(
        "python-docx is required: python3 -m venv /tmp/prd-docx && "
        "/tmp/prd-docx/bin/pip install -r kb/product/tools/requirements.txt"
    )

ROOT = Path(__file__).resolve().parents[3]
SRC = ROOT / "kb/product/prd-v2.md"
OUT = ROOT / "owletly PRD v2.docx"
TOKENS = ROOT / "brand/tokens.json"
LOGOS = ROOT / "brand/logos/png"

_tokens = json.loads(TOKENS.read_text(encoding="utf-8"))
_light = _tokens["color"]["theme"]["light"]


def _hex(v) -> str:
    v = v["$value"] if isinstance(v, dict) else v
    return v.lstrip("#").upper()


INK = _hex(_tokens["color"]["brand"]["ink"])  # 0E2E32: text, table headers
MIST = _hex(_tokens["color"]["brand"]["mist"])  # F3F8F7: zebra rows, call-outs
TEAL = _hex(_tokens["color"]["brand"]["teal"])  # 239588: rules and bars (not small text)
TEAL_TEXT = _hex(_light["accent-strong"])  # 19756B: links and second-level headings
MUTED = _hex(_light["text-subtle"])  # 415F62: secondary text
HAIR = _hex(_light["hairline"])  # D6E3E1: table borders
CODE_BG = _hex(_light["surface-2"])  # EAF2F1: inline code
DISPLAY, BODY, MONO, BENGALI = "Poppins", "Arial", "Consolas", "Nirmala UI"
TEXT_W = 6.77  # inches: A4 (8.27 in) minus 0.75 in side margins

# Cover grid: the parent and the five products, as the brand guidelines name them (§3.1).
FAMILY = [
    ("owletly", "owletly-light@256h.png"),
    ("owlERP", "owlERP-light@256h.png"),
    ("owlKEEPER", "owlKEEPER-light@256h.png"),
    ("owlLIVE", "owlLIVE-light@256h.png"),
    ("owlEDU", "owlEDU-light@256h.png"),
    ("owlXR", "owlXR-light@256h.png"),
]


# ---------------------------------------------------------------------------------------------- Markdown blocks
LIST_RE = re.compile(r"^(\s*)([-*]|\d+\.)\s+(.*)$")


def parse_blocks(lines: list[str]) -> list[tuple]:
    """Split Markdown into blocks: heading, hr, code, table, quote, list, para."""
    out, i, n = [], 0, len(lines)

    def starts_block(s: str) -> bool:
        return (
            not s.strip()
            or s.startswith(("#", "```", "|", ">"))
            or bool(LIST_RE.match(s))
            or bool(re.match(r"^-{3,}\s*$", s))
        )

    while i < n:
        line = lines[i].rstrip("\n")
        if not line.strip():
            i += 1
        elif line.startswith("```"):
            lang, body, i = line[3:].strip(), [], i + 1
            while i < n and not lines[i].startswith("```"):
                body.append(lines[i].rstrip("\n"))
                i += 1
            out.append(("code", lang, body))
            i += 1
        elif m := re.match(r"^(#{1,6})\s+(.*)$", line):
            out.append(("heading", len(m.group(1)), m.group(2).strip()))
            i += 1
        elif re.match(r"^-{3,}\s*$", line):
            out.append(("hr",))
            i += 1
        elif line.startswith("|"):
            rows = []
            while i < n and lines[i].startswith("|"):
                rows.append(split_row(lines[i].rstrip("\n")))
                i += 1
            rows = [r for r in rows if not all(re.fullmatch(r":?-+:?", c.strip()) for c in r)]
            out.append(("table", rows))
        elif line.startswith(">"):
            body = []
            while i < n and lines[i].startswith(">"):
                body.append(re.sub(r"^>\s?", "", lines[i].rstrip("\n")))
                i += 1
            out.append(("quote", body))
        elif LIST_RE.match(line):
            items = []
            while i < n:
                s = lines[i].rstrip("\n")
                m = LIST_RE.match(s)
                if m:
                    items.append(
                        [len(m.group(1).expandtabs(4)), m.group(2)[0].isdigit(), m.group(2), m.group(3)]
                    )
                    i += 1
                elif s.strip() and s.startswith(" ") and items:
                    items[-1][3] += " " + s.strip()  # wrapped line of the item above
                    i += 1
                elif not s.strip() and i + 1 < n and LIST_RE.match(lines[i + 1]):
                    i += 1  # a loose list continues after a blank line
                else:
                    break
            out.append(("list", items))
        else:
            body = [line.strip()]
            i += 1
            while i < n and not starts_block(lines[i]):
                body.append(lines[i].strip())
                i += 1
            out.append(("para", " ".join(body)))
    return out


def split_row(line: str) -> list[str]:
    s = line.strip()
    s = s[1:] if s.startswith("|") else s
    s = s[:-1] if s.endswith("|") and not s.endswith("\\|") else s
    cells, cur, i = [], "", 0
    while i < len(s):
        if s[i] == "\\" and i + 1 < len(s) and s[i + 1] == "|":
            cur += "|"
            i += 2
            continue
        if s[i] == "`":  # pipes inside code spans belong to the cell
            j = s.find("`", i + 1)
            if j > i:
                cur += s[i : j + 1]
                i = j + 1
                continue
        if s[i] == "|":
            cells.append(cur.strip())
            cur = ""
        else:
            cur += s[i]
        i += 1
    cells.append(cur.strip())
    return cells


# ---------------------------------------------------------------------------------------------- inline Markdown
INLINE = re.compile(
    r"(?P<code>`[^`]+`)"
    r"|(?P<link>\[(?P<label>(?:[^\[\]]|\[[^\]]*\])*)\]\((?P<url>[^)\s]+)(?:\s+\"[^\"]*\")?\))"
    r"|(?P<bi>\*\*\*(?=\S)(?P<bit>.+?)(?<=\S)\*\*\*)"
    r"|(?P<b>\*\*(?=\S)(?P<bt>.+?)(?<=\S)\*\*)"
    r"|(?P<i>\*(?=[^\s*])(?P<it>.+?)(?<=[^\s*])\*)"
    r"|(?P<esc>\\[\\`*_\[\]()#+\-.!|>])"
)
BENGALI_RE = re.compile(r"[ঀ-৿]")


def add_inline(par, md: str, *, bold=False, italic=False, color=None, size=None, link=None):
    """Write Markdown inline text into a paragraph as runs (and hyperlinks)."""
    pos = 0
    for m in INLINE.finditer(md):
        if m.start() > pos:
            _run(par, md[pos : m.start()], bold=bold, italic=italic, color=color, size=size, link=link)
        pos = m.end()
        if m.group("code"):
            code = m.group("code")[1:-1]
            if re.fullmatch(r"#[0-9A-Fa-f]{6}", code):  # a colour: show a swatch before the hex value
                _run(par, "■ ", color=code[1:].upper(), size=size, link=link)
            _run(
                par, code, bold=bold, italic=italic, color=color, size=(size or 10) - 1, link=link, code=True
            )
        elif m.group("link"):
            label, url = m.group("label"), m.group("url")
            if re.match(r"https?://", url):
                add_inline(par, label, bold=bold, italic=italic, color=TEAL_TEXT, size=size, link=url)
            else:  # KB-relative: keep the words
                add_inline(
                    par, repo_path(label, url), bold=bold, italic=italic, color=color, size=size, link=link
                )
        elif m.group("bi"):
            add_inline(par, m.group("bit"), bold=True, italic=True, color=color, size=size, link=link)
        elif m.group("b"):
            add_inline(par, m.group("bt"), bold=True, italic=italic, color=color, size=size, link=link)
        elif m.group("i"):
            add_inline(par, m.group("it"), bold=bold, italic=True, color=color, size=size, link=link)
        elif m.group("esc"):
            _run(par, m.group("esc")[1], bold=bold, italic=italic, color=color, size=size, link=link)
    if pos < len(md):
        _run(par, md[pos:], bold=bold, italic=italic, color=color, size=size, link=link)


def _run(par, text, *, bold=False, italic=False, color=None, size=None, link=None, code=False):
    if not text:
        return
    r = OxmlElement("w:r")
    rpr = OxmlElement("w:rPr")
    fonts = OxmlElement("w:rFonts")
    face = MONO if code else None
    if face:
        fonts.set(qn("w:ascii"), face)
        fonts.set(qn("w:hAnsi"), face)
    if BENGALI_RE.search(text):
        fonts.set(qn("w:cs"), BENGALI)
    if len(fonts.attrib):
        rpr.append(fonts)
    if bold:
        rpr.append(OxmlElement("w:b"))
        rpr.append(OxmlElement("w:bCs"))
    if italic:
        rpr.append(OxmlElement("w:i"))
        rpr.append(OxmlElement("w:iCs"))
    if color or link:
        c = OxmlElement("w:color")
        c.set(qn("w:val"), color or TEAL_TEXT)
        rpr.append(c)
    if size:
        for tag in ("w:sz", "w:szCs"):
            e = OxmlElement(tag)
            e.set(qn("w:val"), str(round(size * 2)))
            rpr.append(e)
    if link:
        u = OxmlElement("w:u")
        u.set(qn("w:val"), "single")
        rpr.append(u)
    if code:
        shd = OxmlElement("w:shd")
        shd.set(qn("w:val"), "clear")
        shd.set(qn("w:color"), "auto")
        shd.set(qn("w:fill"), CODE_BG)
        rpr.append(shd)
    r.append(rpr)
    t = OxmlElement("w:t")
    t.set(qn("xml:space"), "preserve")
    t.text = text
    r.append(t)
    if link:
        rid = par.part.relate_to(link, RT.HYPERLINK, is_external=True)
        h = OxmlElement("w:hyperlink")
        h.set(qn("r:id"), rid)
        h.set(qn("w:history"), "1")
        h.append(r)
        par._p.append(h)
    else:
        par._p.append(r)


def repo_path(label: str, url: str) -> str:
    """A link whose words are its own relative path ("../architecture/x.md") reads as the repository path instead."""
    bare = label.strip("`")
    target = url.split("#")[0]
    if target and (bare in (url, target)):
        try:
            full = (SRC.parent / target).resolve().relative_to(ROOT)
        except ValueError:
            return label
        return f"`{full.as_posix()}`"
    return label


def plain(md: str) -> str:
    s = re.sub(r"\[((?:[^\[\]]|\[[^\]]*\])*)\]\([^)]*\)", r"\1", md)
    s = re.sub(r"[*`]", "", s)
    return re.sub(r"\\(.)", r"\1", s)


# ---------------------------------------------------------------------------------------------- document helpers
# Child order that the OOXML schema requires (ECMA-376 Part 1), for the elements this script adds itself.
SEQ = {
    "pPr": [
        "pStyle",
        "keepNext",
        "keepLines",
        "pageBreakBefore",
        "framePr",
        "widowControl",
        "numPr",
        "suppressLineNumbers",
        "pBdr",
        "shd",
        "tabs",
        "suppressAutoHyphens",
        "kinsoku",
        "wordWrap",
        "overflowPunct",
        "topLinePunct",
        "autoSpaceDE",
        "autoSpaceDN",
        "bidi",
        "adjustRightInd",
        "snapToGrid",
        "spacing",
        "ind",
        "contextualSpacing",
        "mirrorIndents",
        "suppressOverlap",
        "jc",
        "textDirection",
        "textAlignment",
        "textboxTightWrap",
        "outlineLvl",
        "divId",
        "cnfStyle",
        "rPr",
        "sectPr",
        "pPrChange",
    ],
    "tcPr": [
        "cnfStyle",
        "tcW",
        "gridSpan",
        "hMerge",
        "vMerge",
        "tcBorders",
        "shd",
        "noWrap",
        "tcMar",
        "textDirection",
        "tcFitText",
        "vAlign",
        "hideMark",
        "headers",
        "cellIns",
        "cellDel",
        "cellMerge",
        "tcPrChange",
    ],
    "tblPr": [
        "tblStyle",
        "tblpPr",
        "tblOverlap",
        "bidiVisual",
        "tblStyleRowBandSize",
        "tblStyleColBandSize",
        "tblW",
        "jc",
        "tblCellSpacing",
        "tblInd",
        "tblBorders",
        "shd",
        "tblLayout",
        "tblCellMar",
        "tblLook",
        "tblCaption",
        "tblDescription",
        "tblPrChange",
    ],
}


def insert_ordered(parent, child):
    """Insert `child` into a pPr / tcPr / tblPr at the position the schema requires (replacing one of the same kind)."""
    local = lambda el: el.tag.split("}")[1]  # noqa: E731
    seq = SEQ[local(parent)]
    name = local(child)
    for old in parent.findall(child.tag):
        parent.remove(old)
    after = seq[seq.index(name) + 1 :]
    for el in parent:
        if local(el) in after:
            el.addprevious(child)
            return child
    parent.append(child)
    return child


class Builder:
    def __init__(self, date: str):
        self.date = date
        self.doc = Document()
        self.toc = []  # (level, text, bookmark)
        self._bm = 0
        self._setup()

    # -- page, styles, footer
    def _setup(self):
        d = self.doc
        sec = d.sections[0]
        sec.orientation = WD_ORIENT.PORTRAIT
        sec.page_width, sec.page_height = Inches(8.27), Inches(11.69)
        sec.left_margin = sec.right_margin = Inches(0.75)
        sec.top_margin, sec.bottom_margin = Inches(0.8), Inches(0.8)
        sec.different_first_page_header_footer = True
        st = d.styles
        normal = st["Normal"]
        normal.font.name, normal.font.size = BODY, Pt(10)
        normal.font.color.rgb = RGBColor.from_string(INK)
        rfonts = normal.element.get_or_add_rPr().get_or_add_rFonts()
        rfonts.set(qn("w:cs"), BENGALI)
        rfonts.set(qn("w:eastAsia"), BODY)
        normal.paragraph_format.space_after = Pt(6)
        normal.paragraph_format.line_spacing = 1.15
        for name, size, color, before, after in (
            ("Title", 26, INK, 0, 6),
            ("Subtitle", 15, TEAL_TEXT, 0, 18),
            ("Heading 1", 16, INK, 18, 6),
            ("Heading 2", 12.5, TEAL_TEXT, 12, 4),
            ("Heading 3", 11, INK, 10, 3),
        ):
            s = st[name]
            s.font.name, s.font.size, s.font.bold = DISPLAY, Pt(size), name != "Subtitle"
            s.font.italic = False
            s.font.color.rgb = RGBColor.from_string(color)
            f = s.element.get_or_add_rPr().get_or_add_rFonts()
            for k in ("w:ascii", "w:hAnsi", "w:cs", "w:eastAsia"):
                f.set(qn(k), DISPLAY)
            for k in ("w:asciiTheme", "w:hAnsiTheme", "w:eastAsiaTheme", "w:cstheme"):
                if f.get(qn(k)) is not None:
                    del f.attrib[qn(k)]
            pf = s.paragraph_format
            pf.space_before, pf.space_after, pf.keep_with_next = Pt(before), Pt(after), True
        # Title style of the default template draws a blue rule and uses a theme colour: keep it plain
        tppr = st["Title"].element.get_or_add_pPr()
        for b in tppr.findall(qn("w:pBdr")):
            tppr.remove(b)
        self._border(st["Heading 1"].element.get_or_add_pPr(), "bottom", TEAL, 6, space=2)
        for name in ("toc 1", "toc 2"):
            s = st.add_style(name, WD_STYLE_TYPE.PARAGRAPH)
            s.base_style = normal
            s.paragraph_format.space_after = Pt(1 if name == "toc 2" else 3)
            s.paragraph_format.left_indent = Inches(0 if name == "toc 1" else 0.25)
            s.font.size = Pt(10 if name == "toc 1" else 9.5)
            s.font.bold = name == "toc 1"
        cap = st["Caption"]
        cap.font.name, cap.font.size, cap.font.italic, cap.font.bold = BODY, Pt(8.5), True, False
        cap.font.color.rgb = RGBColor.from_string(MUTED)
        cap.paragraph_format.keep_with_next = True
        for name in ("List Bullet", "List Bullet 2", "List Number", "List Number 2"):
            st[name].paragraph_format.space_after = Pt(3)
        # footer: product, edition date, page number (cover page has none)
        fp = sec.footer.paragraphs[0]
        fp.paragraph_format.tab_stops.add_tab_stop(Inches(TEXT_W), WD_TAB_ALIGNMENT.RIGHT)
        _run(
            fp,
            f"Owletly · Product Requirements Document v2 · Word edition {self.date}\tPage ",
            color=MUTED,
            size=8,
        )
        self._field(fp, "PAGE", MUTED, 8)

    @staticmethod
    def _border(ppr, side, color, size, space=1):
        bdr = ppr.find(qn("w:pBdr"))
        if bdr is None:
            bdr = insert_ordered(ppr, OxmlElement("w:pBdr"))
        e = OxmlElement(f"w:{side}")
        e.set(qn("w:val"), "single")
        e.set(qn("w:sz"), str(size))
        e.set(qn("w:space"), str(space))
        e.set(qn("w:color"), color)
        bdr.append(e)

    @staticmethod
    def _field(par, instr, color=None, size=None):
        for kind, text in (
            ("begin", None),
            ("instr", instr),
            ("separate", None),
            ("text", "1"),
            ("end", None),
        ):
            r = OxmlElement("w:r")
            if color or size:
                rpr = OxmlElement("w:rPr")
                if color:
                    c = OxmlElement("w:color")
                    c.set(qn("w:val"), color)
                    rpr.append(c)
                if size:
                    e = OxmlElement("w:sz")
                    e.set(qn("w:val"), str(size * 2))
                    rpr.append(e)
                r.append(rpr)
            if kind == "instr":
                t = OxmlElement("w:instrText")
                t.set(qn("xml:space"), "preserve")
                t.text = f" {instr} "
            elif kind == "text":
                t = OxmlElement("w:t")
                t.text = text
            else:
                t = OxmlElement("w:fldChar")
                t.set(qn("w:fldCharType"), kind)
            r.append(t)
            par._p.append(r)

    @staticmethod
    def _shade(el, fill):
        pr = el.get_or_add_tcPr() if el.tag == qn("w:tc") else el.get_or_add_pPr()
        shd = OxmlElement("w:shd")
        shd.set(qn("w:val"), "clear")
        shd.set(qn("w:color"), "auto")
        shd.set(qn("w:fill"), fill)
        insert_ordered(pr, shd)

    # -- blocks
    def heading(self, level: int, text: str, toc: bool = True):
        text = text.replace("`", "")  # code spans read in the heading face
        p = self.doc.add_paragraph(style=f"Heading {min(level, 3)}")
        if toc and level <= 2:
            self._bm += 1
            name = f"_Toc_prd_{self._bm:03d}"
            start = OxmlElement("w:bookmarkStart")
            start.set(qn("w:id"), str(self._bm))
            start.set(qn("w:name"), name)
            p._p.append(start)
            add_inline(p, text)
            end = OxmlElement("w:bookmarkEnd")
            end.set(qn("w:id"), str(self._bm))
            p._p.append(end)
            self.toc.append((level, plain(text), name))
        else:
            add_inline(p, text)
        return p

    def para(self, md: str, style=None, **kw):
        p = self.doc.add_paragraph(style=style)
        add_inline(p, md, **kw)
        return p

    def quote(self, lines: list[str]):
        """A call-out: teal bar on the left, mist fill.

        Source lines are joined into one paragraph, except that a line starting with a bold label ("**Status:**") starts
        a new line, and so does every line when they all start in bold (the positioning statement, written line by line).
        """
        p = self.doc.add_paragraph()
        ppr = p._p.get_or_add_pPr()
        self._border(ppr, "left", TEAL, 18, space=6)
        self._shade(p._p, MIST)
        p.paragraph_format.left_indent = Inches(0.12)
        p.paragraph_format.space_after = Pt(8)
        rows = [ln.strip() for ln in lines if ln.strip()]
        all_bold = len(rows) > 1 and all(r.startswith("**") for r in rows)
        segments = []
        for ln in rows:
            if not segments or all_bold or re.match(r"^\*\*[^*]+:\*\*", ln):
                segments.append(ln)
            else:
                segments[-1] += " " + ln
        for i, seg in enumerate(segments):
            if i:
                br = OxmlElement("w:r")
                br.append(OxmlElement("w:br"))
                p._p.append(br)
            add_inline(p, seg, size=9.5)

    def hr(self):
        p = self.doc.add_paragraph()
        self._border(p._p.get_or_add_pPr(), "bottom", HAIR, 6)
        p.paragraph_format.space_after = Pt(6)

    def _new_num(self, style_name: str, start: int) -> int:
        numbering = self.doc.part.numbering_part.numbering_definitions._numbering
        num_id = self.doc.styles[style_name].element.pPr.numPr.numId.val
        abstract = numbering.num_having_numId(num_id).abstractNumId.val
        num = numbering.add_num(abstract)
        num.add_lvlOverride(ilvl=0).add_startOverride(start)
        return num.numId

    def _list_para(self, text: str, ordered: bool, level: int, num_id):
        style = ("List Number" if ordered else "List Bullet") + (" 2" if level else "")
        p = self.doc.add_paragraph(style=style)
        if num_id is not None:
            numpr = p._p.get_or_add_pPr().get_or_add_numPr()
            numpr.get_or_add_ilvl().val = 0
            numpr.get_or_add_numId().val = num_id
        add_inline(p, text)
        return p

    def lst(self, items: list):
        base = min(it[0] for it in items)
        nums = {}
        for k, (indent, ordered, marker, text) in enumerate(items):
            level = 1 if indent > base else 0
            if level == 0:
                nums = {k: v for k, v in nums.items() if k[0] == 0}  # a new parent restarts its sub-lists
            key = (level, ordered)
            if ordered and key not in nums:
                nums[key] = self._new_num("List Number" + (" 2" if level else ""), int(marker[:-1]))
            p = self._list_para(text, ordered, level, nums.get(key))
            if level == 0 and k + 1 < len(items) and items[k + 1][0] > base:
                p.paragraph_format.keep_with_next = True

    def table(self, rows: list[list[str]], header=True, font=8.5, widths=None):
        ncol = max(len(r) for r in rows)
        rows = [r + [""] * (ncol - len(r)) for r in rows]
        t = self.doc.add_table(rows=len(rows), cols=ncol)
        t.alignment = WD_TABLE_ALIGNMENT.LEFT
        t.autofit = False
        tblpr = t._tbl.tblPr
        borders = OxmlElement("w:tblBorders")
        for side in ("top", "left", "bottom", "right", "insideH", "insideV"):
            e = OxmlElement(f"w:{side}")
            e.set(qn("w:val"), "single")
            e.set(qn("w:sz"), "4")
            e.set(qn("w:space"), "0")
            e.set(qn("w:color"), HAIR)
            borders.append(e)
        insert_ordered(tblpr, borders)
        mar = OxmlElement("w:tblCellMar")
        for side, w in (("top", 50), ("left", 90), ("bottom", 50), ("right", 90)):
            e = OxmlElement(f"w:{side}")
            e.set(qn("w:w"), str(w))
            e.set(qn("w:type"), "dxa")
            mar.append(e)
        insert_ordered(tblpr, mar)
        widths = widths or col_widths(rows)
        for ri, row in enumerate(rows):
            tr = t.rows[ri]
            trpr = tr._tr.get_or_add_trPr()
            trpr.append(OxmlElement("w:cantSplit"))
            if header and ri == 0:
                trpr.append(OxmlElement("w:tblHeader"))
            for ci, text in enumerate(row):
                cell = tr.cells[ci]
                cell.width = Inches(widths[ci])
                cell.vertical_alignment = WD_CELL_VERTICAL_ALIGNMENT.TOP
                p = cell.paragraphs[0]
                p.paragraph_format.space_after = Pt(0)
                p.paragraph_format.line_spacing = 1.05
                if header and ri == 0:
                    self._shade(cell._tc, INK)
                    add_inline(p, text, bold=True, color="FFFFFF", size=font)
                else:
                    if ri % 2 == 0:
                        self._shade(cell._tc, MIST)
                    add_inline(p, text, size=font)
        for ci, w in enumerate(widths):
            t.columns[ci].width = Inches(w)
        after = self.doc.add_paragraph()
        after.paragraph_format.space_after = Pt(2)
        return t

    # -- Mermaid, written out
    def flowchart(self, body: list[str]):
        groups, order, nodes, edges, cur = {}, [], {}, [], None
        for raw in body:
            s = raw.strip()
            if m := re.match(r'^subgraph\s+(\w+)\["?(.*?)"?\]\s*$', s):
                cur = m.group(1)
                groups[cur] = {"title": m.group(2), "nodes": []}
                order.append(cur)
            elif s == "end":
                cur = None
            elif m := re.match(r"^(\w+)\[(.+)\]$", s):
                label = m.group(2).split("<br/>")
                nodes[m.group(1)] = (label[0].strip(), " · ".join(x.strip() for x in label[1:]))
                if cur:
                    groups[cur]["nodes"].append(m.group(1))
            elif m := re.match(r"^(\w+)\s+(?:--|-\.)\s+(.+?)\s+(?:-->|\.->)\s+(.+)$", s):
                edges.append((m.group(1), m.group(2).strip(), [x.strip() for x in m.group(3).split("&")]))
            elif m := re.match(r"^(\w+)\s+-->\s+(.+)$", s):
                edges.append((m.group(1), "", [x.strip() for x in m.group(2).split("&")]))

        def name(x):
            return nodes[x][0] if x in nodes else groups.get(x, {}).get("title", x)

        rows = [["Layer", "What sits there (module ids)", "What it hands on"]]
        for g in order:
            members = groups[g]["nodes"]
            what = "; ".join(
                f"**{nodes[n][0]}**" + (f" (`{nodes[n][1]}`)" if nodes[n][1] else "") for n in members
            )
            hands = [
                f"{lbl + ' ' if lbl else ''}→ {', '.join(name(x) for x in tg)}"
                for src, lbl, tg in edges
                if src in members
            ]
            rows.append([groups[g]["title"], what, "; ".join(hands) or "—"])
        self.para(
            "Diagram, written out as a table: each layer, what sits in it and what it hands on to the others.",
            style="Caption",
        )
        self.table(rows, widths=[1.55, 2.4, TEXT_W - 3.95], font=8.5)

    def sequence(self, body: list[str]):
        names, steps, branch = {}, [], None
        for raw in body:
            s = raw.strip()
            if m := re.match(r"^participant\s+(\w+)(?:\s+as\s+(.+))?$", s):
                names[m.group(1)] = (m.group(2) or m.group(1)).strip()
            elif m := re.match(r"^(alt|else)\s+(.*)$", s):
                if m.group(1) == "alt":
                    branch = {"paths": []}
                    steps.append(branch)
                branch["paths"].append([m.group(2).strip(), []])
            elif s == "end":
                branch = None
            elif m := re.match(r"^(\w+)\s*-{1,2}>>\s*(\w+)\s*:\s*(.+)$", s):
                a, b, msg = (
                    names.get(m.group(1), m.group(1)),
                    names.get(m.group(2), m.group(2)),
                    m.group(3).strip(),
                )
                text = f"**{a}:** {msg}" if a == b else f"**{a} → {b}:** {msg}"
                (branch["paths"][-1][1] if branch else steps).append(text)
        self.para("Diagram, written out as numbered steps.", style="Caption")
        num = self._new_num("List Number", 1)
        for st in steps:
            if isinstance(st, str):
                self._list_para(st, True, 0, num)
            else:
                self._list_para(f"One of {len(st['paths'])} paths:", True, 0, num)
                for cond, msgs in st["paths"]:
                    self._list_para(f"***{cond}:*** " + "; then ".join(msgs), False, 1, None)

    # -- front matter
    def cover(self, title: str, subtitle: str, meta: dict):
        d = self.doc
        p = d.add_paragraph()
        p.paragraph_format.space_before = Pt(36)
        p.paragraph_format.space_after = Pt(28)
        p.add_run().add_picture(str(LOGOS / "owletly-light@256h.png"), height=Inches(0.75))
        t = d.add_paragraph(style="Title")
        add_inline(t, title)
        s = d.add_paragraph(style="Subtitle")
        add_inline(s, subtitle)
        rows = [
            ["**Status**", meta.get("Status", "")],
            ["**Owner**", meta.get("Owner", "")],
            ["**Accepted**", meta.get("Date", "")],
            ["**Revised**", meta.get("Revised", "")],
            [
                "**Word edition**",
                f"{self.date}, generated from `kb/product/prd-v2.md` by `kb/product/tools/prd_docx.py`. "
                "The Markdown is the source of truth.",
            ],
        ]
        self.table(rows, header=False, font=9.5, widths=[1.45, TEXT_W - 1.45])
        cap = d.add_paragraph(style="Caption")
        cap.paragraph_format.space_before = Pt(18)
        add_inline(cap, "The owl family: the Owletly parent and its five products")
        grid = d.add_table(rows=2, cols=3)
        grid.autofit = False
        for i, (_label, png) in enumerate(FAMILY):
            cell = grid.rows[i // 3].cells[i % 3]
            cell.width = Inches(TEXT_W / 3)
            cp = cell.paragraphs[0]
            cp.paragraph_format.space_before, cp.paragraph_format.space_after = Pt(6), Pt(6)
            px_w, px_h = _png_size(LOGOS / png)
            height = min(0.36, (TEXT_W / 3 - 0.3) * px_h / px_w)  # owlKEEPER is the widest lockup
            cp.add_run().add_picture(str(LOGOS / png), height=Inches(height))
        note = d.add_paragraph()
        note.paragraph_format.space_before = Pt(30)
        _run(
            note,
            "Internal planning document. Sample data and development credentials in the Owletly repository are fake.",
            color=MUTED,
            size=8,
        )
        d.add_paragraph().add_run().add_break(WD_BREAK.PAGE)

    def contents(self):
        p = self.doc.add_paragraph(style="Heading 1")
        add_inline(p, "Contents")
        hint = self.doc.add_paragraph(style="Caption")
        add_inline(hint, "In Word, right-click the list and choose Update Field to add page numbers.")
        return p

    def fill_contents(self, anchor):
        """Insert a TOC field after `anchor`'s hint, whose cached result lists the headings (clickable)."""
        entries = self.toc
        if not entries:
            return
        hint = anchor._p.getnext()
        prev = hint
        for i, (level, text, bm) in enumerate(entries):
            p = OxmlElement("w:p")
            ppr = OxmlElement("w:pPr")
            ps = OxmlElement("w:pStyle")
            ps.set(qn("w:val"), self.doc.styles[f"toc {level}"].style_id)
            ppr.append(ps)
            p.append(ppr)
            if i == 0:
                for kind in ("begin", "instr", "separate"):
                    r = OxmlElement("w:r")
                    if kind == "instr":
                        it = OxmlElement("w:instrText")
                        it.set(qn("xml:space"), "preserve")
                        it.text = ' TOC \\o "1-2" \\h \\z \\u '
                        r.append(it)
                    else:
                        fc = OxmlElement("w:fldChar")
                        fc.set(qn("w:fldCharType"), kind)
                        r.append(fc)
                    p.append(r)
            h = OxmlElement("w:hyperlink")
            h.set(qn("w:anchor"), bm)
            h.set(qn("w:history"), "1")
            r = OxmlElement("w:r")
            t = OxmlElement("w:t")
            t.set(qn("xml:space"), "preserve")
            t.text = text
            r.append(t)
            h.append(r)
            p.append(h)
            if i == len(entries) - 1:
                r = OxmlElement("w:r")
                fc = OxmlElement("w:fldChar")
                fc.set(qn("w:fldCharType"), "end")
                r.append(fc)
                p.append(r)
            prev.addnext(p)
            prev = p
        brk = OxmlElement("w:p")
        r = OxmlElement("w:r")
        b = OxmlElement("w:br")
        b.set(qn("w:type"), "page")
        r.append(b)
        brk.append(r)
        prev.addnext(brk)


def _png_size(path: Path) -> tuple[int, int]:
    head = path.read_bytes()[:24]
    return int.from_bytes(head[16:20], "big"), int.from_bytes(head[20:24], "big")


def col_widths(rows: list[list[str]]) -> list[float]:
    """Column widths in inches: shared by text length, and no column narrower than its longest word (at 8.5 pt)."""
    ncol = len(rows[0])
    lens = [[len(plain(r[c])) for r in rows] for c in range(ncol)]
    weight, floor = [], []
    for c in range(ncol):
        mx = max(min(x, 60) for x in lens[c])
        avg = sum(lens[c]) / len(lens[c])
        weight.append(max(0.55 * mx + 0.45 * avg, 6))
        longest = max((len(w) for r in rows for w in re.split(r"[\s/]+", plain(r[c]))), default=4)
        floor.append(min(max(0.6, longest * 0.068 + 0.18), TEXT_W / ncol * 1.6))
    w = [TEXT_W * x / sum(weight) for x in weight]
    for _ in range(ncol):  # lift narrow columns, take the room from the wide ones
        short = [i for i in range(ncol) if w[i] < floor[i] - 1e-6]
        if not short:
            break
        need = sum(floor[i] - w[i] for i in short)
        rest = [i for i in range(ncol) if i not in short and w[i] > floor[i]]
        spare = sum(w[i] - floor[i] for i in rest)
        if spare <= 0:
            break
        take = min(need, spare)
        for i in short:
            w[i] = floor[i] if take >= need else w[i] + (floor[i] - w[i]) * take / need
        for i in rest:
            w[i] -= take * (w[i] - floor[i]) / spare
    return w


def _font_fallbacks(doc) -> None:
    """Declare the faces in the font table with a family and an alternate, so Word substitutes a sans, not a serif."""
    from lxml import etree

    part = next(p for p in doc.part.package.iter_parts() if p.partname == "/word/fontTable.xml")
    root = etree.fromstring(part.blob)
    w = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
    have = {f.get(f"{{{w}}}name") for f in root}
    for name, alt, family, pitch in (
        (DISPLAY, "Arial", "swiss", "variable"),
        (BODY, None, "swiss", "variable"),
        (MONO, "Courier New", "modern", "fixed"),
        (BENGALI, "Vrinda", "swiss", "variable"),
    ):
        if name in have:
            continue
        f = etree.SubElement(root, f"{{{w}}}font")
        f.set(f"{{{w}}}name", name)
        if alt:
            etree.SubElement(f, f"{{{w}}}altName").set(f"{{{w}}}val", alt)
        etree.SubElement(f, f"{{{w}}}family").set(f"{{{w}}}val", family)
        etree.SubElement(f, f"{{{w}}}pitch").set(f"{{{w}}}val", pitch)
    part._blob = etree.tostring(root, xml_declaration=True, encoding="UTF-8", standalone=True)


def _drop_thumbnail(doc) -> None:
    rels = doc.part.package.rels
    for rid, rel in list(rels.items()):
        if rel.reltype == RT.THUMBNAIL:
            rels.pop(rid)


# ---------------------------------------------------------------------------------------------- main
def build(src: Path, out: Path, date: str) -> dict:
    lines = src.read_text(encoding="utf-8").splitlines()
    blocks = parse_blocks(lines)
    title = next(b[2] for b in blocks if b[0] == "heading" and b[1] == 1)
    subtitle = next(b[2] for b in blocks if b[0] == "heading" and b[1] == 2)
    # front matter: the block quotes before the first rule
    first_rule = next(i for i, b in enumerate(blocks) if b[0] == "hr")
    front = [b for b in blocks[:first_rule] if b[0] == "quote"]
    meta = {}
    for q in front:
        for ln in q[1]:
            for part in ln.split(" · "):
                if m := re.match(r"^\*\*([^*]+?):\*\*\s*(.*)$", part.strip()):
                    meta[m.group(1)] = plain(m.group(2))
    b = Builder(date)
    b.cover(title, subtitle, meta)
    contents = b.contents()
    b.heading(1, "About this document")
    for q in front:
        b.quote(q[1])
    stats = {"tables": 0, "lists": 0, "diagrams": 0}
    section = ""
    for blk in blocks[first_rule + 1 :]:
        kind = blk[0]
        if kind == "heading":
            section = blk[2]
            b.heading(blk[1] - 1, blk[2])
        elif kind == "para":
            b.para(blk[1])
        elif kind == "quote":
            b.quote(blk[1])
        elif kind == "list":
            b.lst(blk[1])
            stats["lists"] += 1
        elif kind == "table":
            b.table(blk[1])
            stats["tables"] += 1
        elif kind == "hr":
            continue
        elif kind == "code" and blk[1] == "mermaid":
            first = blk[2][0].strip() if blk[2] else ""
            if first.startswith(("flowchart", "graph")):
                b.flowchart(blk[2][1:])
            elif first.startswith("sequenceDiagram"):
                b.sequence(blk[2][1:])
            else:
                raise SystemExit(
                    f"{src}: a {first or 'empty'} Mermaid block in '{section}' cannot be written out yet"
                )
            stats["diagrams"] += 1
        elif kind == "code":
            for ln in blk[2]:
                p = b.doc.add_paragraph()
                p.paragraph_format.space_after = Pt(0)
                _run(p, ln or " ", size=8.5, code=True)
    b.fill_contents(contents)
    _font_fallbacks(b.doc)
    zoom = b.doc.settings.element.find(qn("w:zoom"))
    if zoom is not None and zoom.get(qn("w:percent")) is None:
        zoom.set(qn("w:percent"), "100")
    _drop_thumbnail(b.doc)
    cp = b.doc.core_properties
    cp.title = f"{plain(title)}. {plain(subtitle)}"
    cp.subject = "PRD v2, Word edition generated from kb/product/prd-v2.md"
    cp.author = "Owletly product strategy"
    cp.last_modified_by = "kb/product/tools/prd_docx.py"
    cp.keywords = "Owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR, PRD"
    cp.comments = "Generated file: edit kb/product/prd-v2.md and run kb/product/tools/prd_docx.py again."
    stamp = dt.datetime.fromisoformat(date + "T00:00:00")
    cp.created = cp.modified = stamp
    cp.revision = 1
    b.doc.save(out)
    stats["headings"] = len(b.toc)
    return stats


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--src", type=Path, default=SRC)
    ap.add_argument("--out", type=Path, default=OUT)
    ap.add_argument(
        "--date", default=dt.date.today().isoformat(), help="edition date shown in the document (YYYY-MM-DD)"
    )
    a = ap.parse_args(argv)
    stats = build(a.src, a.out, a.date)
    print(
        f"wrote {a.out} ({stats['headings']} headings in the contents, {stats['tables']} tables, "
        f"{stats['lists']} lists, {stats['diagrams']} diagrams written out)"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
