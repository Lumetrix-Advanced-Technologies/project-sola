#!/usr/bin/env python3
"""How the name is written ("Owletly", "owletly", "OWLETLY"): inventory and the one pass for founders' question B-01.

Standard library only. See kb/product/name-casing-inventory.md for what the groups mean and what each answer changes.

    python3 kb/product/tools/name_casing_scan.py                 # summary table (inventory §4)
    python3 kb/product/tools/name_casing_scan.py --files         # per-file counts for every group
    python3 kb/product/tools/name_casing_scan.py --list S2       # every hit of one group: file:line: text
    python3 kb/product/tools/name_casing_scan.py --json          # every hit, one JSON object per line
    python3 kb/product/tools/name_casing_scan.py --plan R        # what answer A, B or R would change, per group and file
    python3 kb/product/tools/name_casing_scan.py --apply R       # make that change in the working tree (review the diff)
    python3 kb/product/tools/name_casing_scan.py --root /copy    # scan or change a copy of the repository instead

Files: git ls-files (tracked and untracked, not ignored), text only; the inventory document and this script are left
out (they are about the name). A hit is any spelling of the name. It is an IDENTIFIER, never changed, when it is part
of a longer name: a letter, digit or _ touches it, or @ / . - comes before it, or / follows it, or a lower-case
"owletly-" compound follows (owletly-core, owletly-scroll), or "-X" follows the capitals (OWLETLY-SIMULATED-AUDIO), or
".x" follows (owletly.com, owletly.navigate); the JetStream stream name OWLETLY is one too. Everything else is the
WORD: "Owletly team", "Owletly's", "Owletly-run", "owletly ops".

Go, TypeScript, JavaScript, Python, SQL and shell files are lexed (comment, string, code); Markdown code spans and
fences are told apart from prose. Groups:

  S1   invoice and tax-document strings: the issuer names, provider line items, provider tax-rate text
  S2   other product text served by owletly-core (notices, errors, settings, manifest and permission descriptions)
       and the tax-regime seed kb/legal/tax-regimes.proposed.json that taxpack is tested against
  S3   owlEDU starter lessons (edu/starter_content.go)
  S4   operator-facing text (ops module, apps/ops, the seeded platform admin, edu authoring)
  S5   the AI service (services/brain/src)
  S6   developer metadata (Makefile, package.json, docker-compose.yml, pyproject, brand scripts and tokens)
  S7   demo data (books seed)
  T-issuer  test strings that pin the invoice issuer;  T-other  test messages and fixtures
  C    comments in code
  ART  "OWLETLY team", "OWLETLY total", "pays OWLETLY": the mechanical rename's spelling of "SOLA team" (not records)
  D    living documentation prose;  D-k  documentation code spans, fences and diagrams
  R    append-only records (decision log, logbook, changelog, PRD v1 mirror, ADR-0017, ADR-0023, decision bank)
  low  product strings already written owletly;  ID  identifiers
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
    "kb/decisions/decision-log.md",
    "kb/logbook/",
    "kb/changelog.md",
    "kb/product/prd-v1-original.md",
    "kb/adr/0017-",
    "kb/adr/0023-",
    "brand/legacy-sola/",
    "kb/product/decision-bank-v0.3.json",
)
SEED_AS_PRODUCT = ("kb/legal/tax-regimes.proposed.json",)
DOC_EXT = (".md", ".txt", ".json", ".svg", ".html", ".yml", ".yaml", ".toml", ".csv", ".css", ".webmanifest")
INVOICE = re.compile(
    r"· Owletly team\"|\"Owletly subscription, invoice \"|\"Owletly \" \+ inv\.PlanCode"
    r"|\), Owletly subscription\""
)
ISSUER_PIN = re.compile(r"· Owletly team|Owletly team[\"']")
ARTEFACT = re.compile(r"OWLETLY[ -]team|OWLETLY total|pays (\*\*)?OWLETLY")
STREAM = re.compile(r"[\"`]OWLETLY[\"`]|stream OWLETLY|OWLETLY (JetStream )?stream")
WORD = re.compile(r"owletly", re.I)
# Lines that are about the spelling itself: never changed by --apply, listed by --plan for a person to decide.
ABOUT_THE_NAME = [
    ("kb/brand/brand-guidelines.md", r'Never "Owletly"'),
    ("kb/product/founder-questions-v0.3.md", r"\*\*Q7[67]\.\*\*"),
    ("kb/architecture/security.md", r"never names the vendor|never say Owletly"),
    ("apps/ops/src/lib/kbPaths.ts", r"Owletly\|owletly"),
    ("services/core/e2e/brand_test.go", r"nor Owletly|as Owletly or"),
]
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


def md_code(src: str) -> list:
    """Per line: 'all' inside a fence, else the (start, end) column ranges of code spans."""
    out, fence = [], False
    for line in src.split("\n"):
        if line.lstrip().startswith("```"):
            fence = not fence
            out.append("all")
        elif fence:
            out.append("all")
        else:
            out.append([(m.start(), m.end()) for m in re.finditer(r"`[^`]*`", line)])
    return out


def group(h: dict) -> str:
    f, form, state = h["file"], h["form"], h["state"]
    if h["identifier"]:
        return "ID"
    if f.startswith(RECORDS):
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
        code = md_code(src) if f.endswith(".md") else None
        for m in WORD.finditer(src):
            s, e, tok = m.start(), m.end(), m.group(0)
            before = src[s - 1] if s else " "
            after = src[e] if e < len(src) else " "
            ident = bool(
                re.match(r"\w", before)
                or re.match(r"\w", after)
                or before in "@/-."
                or after == "/"
                or (after == "-" and (tok == "owletly" or re.match(r"-[A-Z]", src[e : e + 2])))
                or (after == "." and re.match(r"\.\w", src[e : e + 2]))
            )
            form = {"Owletly": "Cap", "owletly": "low", "OWLETLY": "UP"}.get(tok, "mixed")
            if form == "UP" and STREAM.search(src[max(0, s - 7) : e + 17]):
                ident = True
            ln = bisect.bisect_right(starts, s) - 1
            col = s - starts[ln]
            end = src.find("\n", s)
            text = src[starts[ln] : end if end >= 0 else len(src)]
            state = chr(states[s])
            if code is not None:
                c = code[ln]
                if c == "all" or any(a <= col < b for a, b in c):
                    state = "k"
                    if form == "UP" and not ARTEFACT.search(text):
                        ident = True  # OWLETLY in a code span or fence is the stream or a prefix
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
                "lockup": src[max(0, s - 12) : s] == "Powered by ",
                "ops": src[e : e + 4] == " Ops",
                "text": text.strip()[:300],
            }
            h["group"] = group(h)
            h["about"] = any(f == af and re.search(rx, text) for af, rx in ABOUT_THE_NAME) or (
                h["group"] in ("D", "D-k") and h["quoted"]
            )
            hits.append(h)
    return hits


# ---------------------------------------------------------------------------------------------------- the one pass
LOWER, CAP = "owletly", "Owletly"


def target(h: dict, answer: str) -> str | None:
    """The spelling answer A, B or R gives this hit, or None to leave it as it is (inventory §5)."""
    g = h["group"]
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
    ap.add_argument("--plan", choices=["A", "B", "R"], help="what an answer to B-01 would change")
    ap.add_argument("--apply", choices=["A", "B", "R"], help="make that change in the working tree")
    a = ap.parse_args(argv)
    hits = scan(a.root)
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
