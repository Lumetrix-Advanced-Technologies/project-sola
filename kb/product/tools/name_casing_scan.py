#!/usr/bin/env python3
"""How the name is written ("Owletly", "owletly", "OWLETLY"): inventory and the one pass for founders' question B-01.

Standard library only. See kb/product/name-casing-inventory.md for what the groups mean and what each answer changes.
The founders answered B-01 on 2026-12-07 (D-1081): answer C, "Owletly" everywhere.

    python3 kb/product/tools/name_casing_scan.py                 # summary table (inventory §4)
    python3 kb/product/tools/name_casing_scan.py --files         # per-file counts for every group
    python3 kb/product/tools/name_casing_scan.py --list S2       # every hit of one group: file:line: text
    python3 kb/product/tools/name_casing_scan.py --json          # every hit, one JSON object per line
    python3 kb/product/tools/name_casing_scan.py --plan C        # what answer A, B, R or C would change, per group
    python3 kb/product/tools/name_casing_scan.py --apply C       # make that change in the working tree (review the diff)
    python3 kb/product/tools/name_casing_scan.py --plan C --under kb/ --under README.md   # only these paths
    python3 kb/product/tools/name_casing_scan.py --root /copy    # scan or change a copy of the repository instead

Files: git ls-files (tracked and untracked, not ignored), text only; the inventory document and this script are left
out (they are about the name). A hit is any spelling of the name. It is an IDENTIFIER, never changed, when it is part
of a longer name: a letter, digit or _ touches it, or @ / . - # comes before it, or / follows it, or a lower-case
"owletly-" compound follows (owletly-core, owletly-scroll), or "-X" follows the capitals (OWLETLY-SIMULATED-AUDIO), or
".x" / ":x" follows (owletly.com, owletly.navigate, owletly.<type>, owletly.>, owletly:meta:user:v1); the JetStream
stream name OWLETLY is one too, and so is the manifest product id in a module table's product cell ("| `ops` | owletly |").
Everything else is the WORD: "Owletly team", "Owletly's", "Owletly-run", "owletly ops".

Go, TypeScript, JavaScript, Python, SQL and shell files are lexed (comment, string, code); Markdown code spans (also
across a line break) and fences are told apart from prose, and the labels of Mermaid diagrams count as prose. Groups:

  S1   invoice and tax-document strings: the issuer names, provider line items, provider tax-rate text
  S2   other product text served by owletly-core (notices, errors, settings, manifest and permission descriptions),
       the tax-regime seed kb/legal/tax-regimes.proposed.json that taxpack is tested against and the pricing
       catalogue kb/product/pricing-v2.json that billing embeds byte for byte
  S3   owlEDU starter lessons (edu/starter_content.go)
  S4   operator-facing text (ops module, apps/ops, the seeded platform admin, edu authoring)
  S5   the AI service (services/brain/src)
  S6   developer metadata (Makefile, package.json, docker-compose.yml, pyproject, brand scripts and tokens)
  S7   demo data (books seed)
  T-issuer  test strings that pin the invoice issuer;  T-other  test messages and fixtures
  C    comments in code
  ART  "OWLETLY team", "OWLETLY total", "pays OWLETLY": the mechanical rename's spelling of "SOLA team" (not records)
  D    living documentation prose;  D-k  documentation code spans, fences and diagrams
  R    append-only records (decision records in kb/decisions/, logbook, changelog, PRD v1 mirror, ADR-0017, ADR-0023,
       decision bank) and applied migrations (checksummed: a changed comment fails `owletly migrate`, BUG-0843)
  low  product strings already written owletly;  ID  identifiers

A hit is ABOUT THE NAME, never changed and listed for a person, when its line is one of ABOUT_THE_NAME, when a
documentation hit is quoted on its own ("owletly"), or when it names the drawn wordmark or a lockup's letters
("the lower-case wordmark owletly", "by owletly" in the owlKEEPER lockup).

Answer C (D-1081; applied to kb/ and README.md on 2026-12-19, BUG-0651) writes "Owletly" for every word in S1 to S7, ART,
documentation prose and Mermaid labels, "Powered by Owletly" too (brand guidelines §3.2 rule 2: the drawn wordmark stays
lower-case until CF-16, the text does not). It leaves identifiers, records, test fixtures, code comments, code spans and fences
and lines about the name as they are, and counts the "low" product strings for a person: most are identifiers inside strings.
"""

from __future__ import annotations

import argparse
import bisect
import collections
import json
import os
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
SELF = {"kb/product/name-casing-inventory.md", "kb/product/tools/name_casing_scan.py"}
SKIP_EXT = (
    ".docx",
    ".png",
    ".jpg",
    ".jpeg",
    ".webp",
    ".ico",
    ".woff",
    ".woff2",
    ".ttf",
    ".otf",
    ".pdf",
    ".gif",
    ".glb",
    ".mp4",
    ".lock",
)
RECORDS = (
    "kb/decisions/",  # the decision log and its dated companions (the 2026-12-12 renumbering record)
    "kb/logbook/",
    "kb/changelog.md",
    "kb/product/prd-v1-original.md",
    "kb/adr/0017-",
    "kb/adr/0023-",
    "brand/legacy-sola/",
    "kb/product/decision-bank-v0.3.json",
)
MIGRATION = re.compile(r"/migrations/[^/]+\.sql$")  # applied migrations are checksummed (BUG-0843)
# Product data kept in kb/ that code embeds or is tested against: it moves with the product strings, never with the docs.
SEED_AS_PRODUCT = ("kb/legal/tax-regimes.proposed.json", "kb/product/pricing-v2.json")
DOC_EXT = (".md", ".txt", ".json", ".svg", ".html", ".yml", ".yaml", ".toml", ".csv", ".css", ".webmanifest")
INVOICE = re.compile(
    r"· Owletly team\"|\"Owletly subscription, invoice \"|\"Owletly \" \+ inv\.PlanCode"
    r"|\), Owletly subscription\""
)
ISSUER_PIN = re.compile(r"· Owletly team|Owletly team[\"']")
ARTEFACT = re.compile(r"OWLETLY[ -]team|OWLETLY total|pays (\*\*)?OWLETLY")
STREAM = re.compile(r"[\"`]OWLETLY[\"`]|stream OWLETLY|OWLETLY (JetStream )?stream")

# "owletly-hosted", "owletly-run", "owletly-wide": the name joined to an English word by a hyphen is prose, not an
# identifier like owletly-core or owletly-brain (BUG-0651 review: ten such lines stayed lower-case after plan C).
COMPOUND_WORD = re.compile(
    r"-(?:hosted|run|wide|side|only|managed|owned|operated|controlled|provided|issued|branded|native|specific|level|first"
    r"|made|ready|style|like|based|built|backed|driven|led|facing|paid|powered|signed|sent)(?![\w-])"
)
WORD = re.compile(r"owletly", re.I)
# Lines that are about the spelling itself: never changed by --apply, listed by --plan for a person to decide.
ABOUT_THE_NAME = [
    ("kb/brand/brand-guidelines.md", r'Never "Owletly"'),
    ("kb/product/founder-questions-v0.3.md", r"\*\*Q7[67]\.\*\*"),
    ("kb/architecture/security.md", r"never names the vendor|never say Owletly"),
    ("apps/ops/src/lib/kbPaths.ts", r"Owletly\|owletly"),
    ("services/core/e2e/brand_test.go", r"nor Owletly|as Owletly or"),
    ("kb/runbooks/e2e.md", r"never say owletly or Owletly"),
    # the marks table names the drawn wordmarks (CF-16); the KB tests quote the spellings they forbid
    ("brand/README.md", r"^\| owletly(, parent mark| ops)? .*\.svg`"),
    ("services/core/internal/modules/all/kb_docs_test.go", r"OWLETLY team|OWLETLY total|pays \*\*OWLETLY"),
]
# The drawn wordmark and the letters of a lockup (brand guidelines §3.2 rule 2, §6): "the lower-case wordmark **owletly**",
# "Wordmark: lowercase owletly", the owlKEEPER lockup "owlkeeper by owletly" and its descriptor "by owletly".
ARTWORK = re.compile(r"(?i)(wordmark|lower-?case|owlkeeper by|[\"“]by)[\s*_`\"]*$")
# A module table's product cell holds the manifest's Product id: | `identity` | owletly | platform | … (overview §10.2).
PRODUCT_CELL = re.compile(r"^\|\s*`[a-z]+`\s*\|\s*$")
QUOTES_OPEN, QUOTES_CLOSE = "\"'“‘", "\"'”’"

ORDER = [
    "S1",
    "S2",
    "S3",
    "S4",
    "S5",
    "S6",
    "S7",
    "T-issuer",
    "T-other",
    "C",
    "ART",
    "D",
    "D-k",
    "R",
    "low",
    "ID",
]
TITLES = {
    "S1": "Invoice and tax-document strings",
    "S2": "Other product text from owletly-core",
    "S3": "owlEDU starter lessons",
    "S4": "Operator-facing text",
    "S5": "AI service",
    "S6": "Developer metadata",
    "S7": "Demo data",
    "T-issuer": "Tests pinning the invoice issuer",
    "T-other": "Test messages and fixtures",
    "C": "Code comments",
    "ART": "OWLETLY team / total (rename artefact)",
    "D": "Living documentation prose",
    "D-k": "Documentation code spans and diagrams",
    "R": "Append-only records",
    "low": "Product strings already lower-case",
    "ID": "Identifiers (never change)",
}


def is_test(f: str) -> bool:
    return bool(re.search(r"(_test\.go$|\.test\.tsx?$|/e2e/|/tests?/|(^|/)test_[^/]*\.py$|\.spec\.)", f))


def lex(src: str, ext: str) -> bytearray:
    """Per character: c code, l line comment, b block comment, s string, d documentation."""
    n = len(src)
    if ext in DOC_EXT:
        return bytearray(b"d" * n)
    st = bytearray(b"c" * n)
    line_comment = {".py": ["#"], ".sql": ["--"], ".sh": ["#"], "Makefile": ["#"], ".example": ["#"]}.get(
        ext, ["//"]
    )
    block = ext in (".go", ".ts", ".tsx", ".js", ".mjs", ".cjs", ".sql")
    quotes = {
        ".go": ['"', "`", "'"],
        ".py": ['"""', "'''", '"', "'"],
        ".sql": ["'"],
        ".sh": ['"', "'"],
        "Makefile": ['"', "'"],
        ".example": ['"', "'"],
    }.get(ext, ['"', "'", "`"])
    i = 0
    while i < n:
        hit = False
        for lc in line_comment:
            if src.startswith(lc, i):
                j = src.find("\n", i)
                j = n if j < 0 else j
                st[i:j] = b"l" * (j - i)
                i, hit = j, True
                break
        if hit:
            continue
        if block and src.startswith("/*", i):
            j = src.find("*/", i + 2)
            j = n if j < 0 else j + 2
            st[i:j] = b"b" * (j - i)
            i = j
            continue
        for q in quotes:
            if src.startswith(q, i):
                j = i + len(q)
                while j < n:
                    if src[j] == "\\" and q != "`":
                        j += 2
                        continue
                    if src.startswith(q, j):
                        j += len(q)
                        break
                    if len(q) == 1 and q in "\"'" and src[j] == "\n" and ext != ".sql":
                        break
                    j += 1
                st[i:j] = b"s" * (j - i)
                i, hit = j, True
                break
        if not hit:
            i += 1
    return st


def md_mask(src: str) -> bytearray:
    """Per character: p prose, k code (a code span, also one that runs over a line break, or a fence), m a Mermaid fence.

    Code spans follow CommonMark: a run of n backticks opens a span that the next run of exactly n backticks in the same
    paragraph closes; an unclosed run is literal text."""
    mask = bytearray(b"p" * len(src))

    def spans(start: int, end: int) -> None:
        runs = [(m.start(), len(m.group())) for m in re.finditer(r"`+", src[start:end])]
        i = 0
        while i < len(runs):
            a, n = runs[i]
            j = next((j for j in range(i + 1, len(runs)) if runs[j][1] == n), None)
            if j is None:
                i += 1
                continue
            b = runs[j][0] + n
            mask[start + a : start + b] = b"k" * (b - a)
            i = j + 1

    fence, para, pos = None, None, 0
    for line in src.split("\n"):
        end = pos + len(line)
        if line.lstrip().startswith("```"):
            if para is not None:
                spans(para, pos)
                para = None
            mask[pos:end] = b"k" * (end - pos)
            fence = None if fence else (line.lstrip()[3:].strip() or "text")
        elif fence:
            mask[pos:end] = (b"m" if fence == "mermaid" else b"k") * (end - pos)
        elif not line.strip():
            if para is not None:
                spans(para, pos)
                para = None
        elif para is None:
            para = pos
        pos = end + 1
    if para is not None:
        spans(para, len(src))
    return mask


def mermaid_label(line: str, col: int) -> bool:
    """Whether column col of a Mermaid line is label text ("…", […], (…), {…}, |…|, a title, a message or a participant's
    alias) or a node id."""
    before = line[:col]
    if re.match(r"\s*(title|Note\b)", line) or re.match(r"\s*\w+\s*-[-.>x)]+\w*\s*\w+\s*:", before):
        return True
    if re.match(r"\s*(participant|actor)\s+\S+\s+as\s", before):
        return True
    if before.count('"') % 2 or re.search(r"[-=.]+[>ox]?\|[^|]*$", before):
        return True
    depth = 0
    for ch in re.sub(r'"[^"]*"', "", before):
        depth += ch in "[({"
        depth -= ch in "])}" and depth > 0
    return depth > 0


def group(h: dict) -> str:
    f, form, state = h["file"], h["form"], h["state"]
    if h["identifier"]:
        return "ID"
    if f.startswith(RECORDS) or MIGRATION.search(f):
        return "R"
    if form == "UP" and ARTEFACT.search(h["text"]):
        return "ART"
    if f in SEED_AS_PRODUCT:
        return "low" if form == "low" else "S2"
    if f.endswith(".md") or (f.startswith("kb/") and f.endswith(DOC_EXT)):
        return "D-k" if state == "k" else "D"
    if is_test(f):
        if state in "lb":
            return "C"
        return "T-issuer" if ISSUER_PIN.search(h["text"]) else "T-other"
    if state in "lb":
        return "C"
    if form == "low":
        return "low"
    if INVOICE.search(h["text"]) and "billing/" in f:
        return "S1"
    if f.endswith("modules/edu/starter_content.go"):
        return "S3"
    if f.startswith(("services/core/internal/modules/ops/", "apps/ops/")) or f.endswith(
        ("modules/identity/seed.go", "modules/edu/module.go")
    ):
        return "S4"
    if f.startswith("services/brain/src/") and not f.endswith("__init__.py"):
        return "S5"
    if f in (
        "Makefile",
        "package.json",
        "docker-compose.yml",
        "services/brain/pyproject.toml",
        "services/brain/src/owletly_brain/__init__.py",
    ) or f.startswith("brand/"):
        return "S6"
    if f.endswith("modules/books/seed.go"):
        return "S7"
    return "S2"


def scan(root: Path) -> list[dict]:
    files = (
        subprocess.run(
            ["git", "ls-files", "-co", "--exclude-standard", "-z"], cwd=root, capture_output=True, check=True
        )
        .stdout.decode()
        .split("\0")
    )
    hits = []
    for f in files:
        if not f or f in SELF or f.endswith(SKIP_EXT) or f.endswith("package-lock.json"):
            continue
        p = root / f
        if not p.is_file() or p.is_symlink():
            continue
        try:
            src = p.read_text(encoding="utf-8")
        except (UnicodeDecodeError, OSError):
            continue
        if not WORD.search(src):
            continue
        base = os.path.basename(f)
        ext = "Makefile" if base == "Makefile" else (os.path.splitext(f)[1] or base)
        states = lex(src, ext)
        starts = [0] + [m.end() for m in re.finditer("\n", src)]
        mask = md_mask(src) if f.endswith(".md") else None
        for m in WORD.finditer(src):
            s, e, tok = m.start(), m.end(), m.group(0)
            before = src[s - 1] if s else " "
            after = src[e] if e < len(src) else " "
            ident = bool(
                re.match(r"\w", before)
                or re.match(r"\w", after)
                or before in "@/-.#"
                or after == "/"
                or (
                    after == "-"
                    and (
                        (tok == "owletly" and not COMPOUND_WORD.match(src[e:]))
                        or re.match(r"-[A-Z]", src[e : e + 2])
                    )
                )
                or (after in ".:" and re.match(r"[.:][\w<>*{]", src[e : e + 2]))
            )
            form = {"Owletly": "Cap", "owletly": "low", "OWLETLY": "UP"}.get(tok, "mixed")
            if form == "UP" and STREAM.search(src[max(0, s - 7) : e + 17]):
                ident = True
            ln = bisect.bisect_right(starts, s) - 1
            col = s - starts[ln]
            end = src.find("\n", s)
            text = src[starts[ln] : end if end >= 0 else len(src)]
            state = chr(states[s])
            label = False
            if mask is not None:
                c = chr(mask[s])
                if c in "km":
                    state = "k"
                    label = c == "m" and mermaid_label(text, col)
                    if c == "m" and not label:
                        ident = True  # a Mermaid node id: renaming it would have to rename every edge
                    if form == "UP" and not ARTEFACT.search(text):
                        ident = True  # OWLETLY in a code span or fence is the stream or a prefix
                elif PRODUCT_CELL.match(text[:col]) and text[col + 7 :].lstrip().startswith("|"):
                    ident = True  # the manifest's product id in a module table
            h = {
                "file": f,
                "line": ln + 1,
                "offset": s,
                "form": form,
                "identifier": ident,
                "state": state,
                "issuer": src[max(0, s - 2) : s] == "· " and src[e : e + 5] == " team",
                "team": src[e : e + 5] == " team",
                "quoted": before in QUOTES_OPEN and after in QUOTES_CLOSE,
                "lockup": src[max(0, s - 11) : s] == "Powered by ",  # BUG-0651: it read 12 characters
                "ops": src[e : e + 4] == " Ops",
                "label": label,
                "text": text.strip()[:300],
            }
            h["group"] = group(h)
            h["about"] = (
                any(f == af and re.search(rx, text) for af, rx in ABOUT_THE_NAME)
                or (h["group"] in ("D", "D-k") and h["quoted"])
                or (h["group"] in ("D", "D-k") and bool(ARTWORK.search(text[:col])))
            )
            hits.append(h)
    return hits


# ---------------------------------------------------------------------------------------------------- the one pass
LOWER, CAP = "owletly", "Owletly"


def target(h: dict, answer: str) -> str | None:
    """The spelling answer A, B, R or C gives this hit, or None to leave it as it is (inventory §5)."""
    g = h["group"]
    if answer == "C":  # the founders' answer (D-1081): "Owletly" everywhere, identifiers kept
        if g in ("ID", "R", "T-other", "C", "low") or h.get("about"):
            # Comments are neither product nor documentation text. "low" strings are mostly identifiers inside strings
            # that the lexer cannot tell from text (database names, file names, hash domains, the drawn wordmark, names
            # other platforms match on): --plan C counts them for a person instead (inventory §5.1).
            return None
        if g == "T-issuer":
            return CAP if h["team"] else None
        if g == "D-k":
            return CAP if h.get("label") else None  # diagram labels are prose; code spans quote code as it is
        return CAP  # S1 to S7, ART and documentation prose
    issuer_form = LOWER if answer == "A" else CAP  # the invoice issuer and provider line items
    prose_docs = CAP if answer == "B" else LOWER  # running text in the documentation
    if g in ("ID", "R", "low", "T-other") or h.get("about"):
        return None
    if g == "S1":
        return issuer_form
    if g == "T-issuer":
        return issuer_form if h["team"] else None
    if h["issuer"]:  # "patiHash · Owletly team" quoted anywhere
        return issuer_form
    if g in ("S2", "S3", "S4", "S5", "S6", "S7"):
        return LOWER  # the app and the product: lower-case under every answer
    if g == "C":
        return LOWER if answer in ("A", "R") else None  # comments follow the KB rule; B leaves them
    if g == "ART":
        return prose_docs if h["file"].endswith(".md") else LOWER
    if g == "D":
        if h["lockup"]:
            return LOWER  # "Powered by owletly" is the mark, not running text
        return prose_docs
    if g == "D-k":
        return (
            prose_docs if h["form"] != "low" else None
        )  # diagram labels follow the prose; code spans keep their case
    return None


def plan(hits: list[dict], answer: str) -> list[tuple[dict, str]]:
    out = []
    for h in hits:
        t = target(h, answer)
        if t is None:
            continue
        current = {"Cap": CAP, "low": LOWER, "UP": "OWLETLY"}.get(h["form"])
        if current != t:
            out.append((h, t))
    return out


def apply(root: Path, changes: list[tuple[dict, str]]) -> int:
    by_file = collections.defaultdict(list)
    for h, t in changes:
        by_file[h["file"]].append((h, t))
    for f, items in by_file.items():
        p = root / f
        src = p.read_text(encoding="utf-8")
        for h, t in sorted(items, key=lambda x: -x[0]["offset"]):
            s = h["offset"]
            new = t
            if h["ops"] and t == LOWER and h["group"] in ("S4", "S2", "C"):
                src = (
                    src[:s] + "owletly ops" + src[s + len("Owletly Ops") :]
                )  # the seeded admin "owletly ops"
                continue
            src = src[:s] + new + src[s + 7 :]
        p.write_text(src, encoding="utf-8")
    return len(by_file)


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--root", type=Path, default=ROOT, help="repository to scan (default: this one)")
    ap.add_argument("--files", action="store_true", help="per-file counts for every group")
    ap.add_argument("--list", metavar="GROUP", help="every hit of one group")
    ap.add_argument("--json", action="store_true", help="every hit as JSON lines")
    ap.add_argument("--plan", choices=["A", "B", "R", "C"], help="what an answer to B-01 changes (C: D-1081)")
    ap.add_argument("--apply", choices=["A", "B", "R", "C"], help="make that change in the working tree")
    ap.add_argument(
        "--under",
        action="append",
        metavar="PATH",
        help="only files at or under this repository path (a directory ends in /); repeatable",
    )
    a = ap.parse_args(argv)
    hits = scan(a.root)
    if a.under:
        inside = lambda f: any(f == u or (u.endswith("/") and f.startswith(u)) for u in a.under)  # noqa: E731
        hits = [h for h in hits if inside(h["file"])]
    if a.json:
        for h in hits:
            print(json.dumps(h, ensure_ascii=False))
        return 0
    if a.list:
        for h in hits:
            if h["group"] == a.list:
                print(f"{h['file']}:{h['line']}: [{h['form']}] {h['text'][:200]}")
        return 0
    if a.plan or a.apply:
        answer = a.plan or a.apply
        changes = plan(hits, answer)
        per = collections.Counter((h["group"], f"{h['form']}→{t}") for h, t in changes)
        print(f"Answer {answer}: {len(changes)} changes in {len({h['file'] for h, _ in changes})} files")
        for (g, how), n in sorted(per.items(), key=lambda x: ORDER.index(x[0][0])):
            print(f"  {g:9} {how:20} {n}")
        if answer == "C" and any(h["group"] == "low" for h in hits):
            low = [h for h in hits if h["group"] == "low"]
            print(
                f"Not changed by C, for a person (group low, product strings still lower-case): {len(low)} hits in "
                f"{len({h['file'] for h in low})} files (--list low)"
            )
        review = [h for h in hits if h.get("about") and h["group"] not in ("ID", "R")]
        if review:
            print(
                f"Left for a person (lines about the spelling itself): {len(review)} hits on "
                f"{len({(h['file'], h['line']) for h in review})} lines"
            )
            for key in sorted({(h["file"], h["line"]) for h in review}):
                print(f"  {key[0]}:{key[1]}")
        if a.apply:
            n = apply(a.root, changes)
            print(f"changed {n} files: review `git diff`, then run the checks in inventory §5.4")
        return 0
    by = collections.defaultdict(collections.Counter)
    files = collections.defaultdict(set)
    per_file = collections.defaultdict(collections.Counter)
    for h in hits:
        by[h["group"]][h["form"]] += 1
        files[h["group"]].add(h["file"])
        per_file[h["group"]][(h["file"], h["form"])] += 1
    print("| Group | What | Owletly | owletly | OWLETLY | Files |")
    print("|---|---|---:|---:|---:|---:|")
    for g in ORDER:
        if g in by:
            c = by[g]
            print(f"| {g} | {TITLES[g]} | {c['Cap']} | {c['low']} | {c['UP']} | {len(files[g])} |")
    if a.files:
        for g in ORDER:
            if g not in per_file or g in ("ID", "low"):
                continue
            print(f"\n{g} {TITLES[g]}")
            for f in sorted({f for f, _ in per_file[g]}):
                c = per_file[g]
                print(f"  {f}  Owletly {c[(f, 'Cap')]}  owletly {c[(f, 'low')]}  OWLETLY {c[(f, 'UP')]}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
