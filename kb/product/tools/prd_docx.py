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
import re
from pathlib import Path

from prd_docx_word import OUT, SRC, Builder, Pt, _drop_thumbnail, _font_fallbacks, _run, plain, qn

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
