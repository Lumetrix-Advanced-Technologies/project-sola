"""Entity extraction for BD f-commerce chat (Bengali / Banglish / English, Bangla digits).

Extraction order matters and uses span masking on the ``clean`` text so a span is consumed once:
phone → address line → product codes → sizes → money amounts → quantity → colour → district.
(Address detection runs before *bare* product codes so "H-12, R-5" inside an address is not read as
two product codes; colours are not read from inside an address — "Nil Khet" is a place.)
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

from .districts import Place, all_divisions, build_gazetteer
from .normalize import NormalizedText, bn_digits_to_ascii, nfc

# Boundaries that treat Bengali letters, vowel signs and digits as word characters. Python's \b
# is wrong for Bengali (vowel signs are category Mc, which \w does not match).
_W = r"A-Za-z0-9ঀ-৿"
LB = rf"(?<![{_W}])"
RB = rf"(?![{_W}])"
_BN_SUFFIX = nfc(r"(?:টা|টি|টো|গুলো|গুলা|খানা|য়|র|ের|এর|ে|তে|ও|ই|কে)?")


def _rx(pattern: str, flags: int = re.IGNORECASE) -> re.Pattern[str]:
    return re.compile(nfc(pattern), flags)


# --------------------------------------------------------------------------------- phone ------
_PHONE_RE = re.compile(r"(?<![\d+])((?:\+\s?)?(?:88)?[\s-]?0?[\s-]?1[3-9](?:[\s.-]?\d){8})(?!\d)")


def normalize_bd_phone(raw: str) -> str | None:
    """Return E.164 ``+8801XXXXXXXXX`` for a Bangladeshi mobile number (ASCII or Bangla digits), else ``None``."""
    digits = re.sub(r"\D", "", bn_digits_to_ascii(raw))
    if len(digits) < 10:
        return None
    local, prefix = digits[-10:], digits[:-10]
    if not re.fullmatch(r"1[3-9]\d{8}", local):
        return None
    if prefix not in ("0", "880", "8800"):
        return None
    return "+880" + local


# ------------------------------------------------------------------------- product codes ------
_CODE_BODY = r"([A-Za-z]{0,4}[-\s]?\d{1,6}[A-Za-z]?)"
_CODE_HASH_RE = re.compile(rf"#\s?{_CODE_BODY}(?![A-Za-z0-9])")
_CODE_CUE_RE = _rx(
    LB + r"(?:product\s*code|item\s*code|code|kod|কোড|sku|article|art|model|design|ডিজাইন|প্রোডাক্ট কোড)"
    r"(?:\s*(?:no\.?|number|নং|নম্বর)?\s*[:#.\-ঃ]\s*|\s+(?:no\.?\s*|number\s*|নং\s*|নম্বর\s*)?)"
    r"([A-Za-z]{0,4}-?\d{1,6}[A-Za-z]?)(?![A-Za-z0-9])"
)
_CODE_BARE_RE = re.compile(r"(?<![A-Za-z0-9#])([A-Za-z]{1,3})-?(\d{1,5})([A-Za-z]?)(?![A-Za-z0-9])")
_CODE_BARE_EXCLUDED_PREFIXES = frozenset(
    {
        "x",
        "tk",
        "bdt",
        "qty",
        "pc",
        "pcs",
        "rs",
        "no",
        "nos",
        "ta",
        "ti",
        "to",
        "h",
        "r",
        "rd",
        "sec",
        "ps",
        "po",
    }
)


def canonical_code(raw: str) -> str:
    return re.sub(r"[\s\-]", "", raw).upper()


# --------------------------------------------------------------------------------- sizes ------
_SIZE_NAMED_RE = re.compile(
    r"(?<![A-Za-z0-9])(XXXXL|XXXL|XXL|XL|XS|[2-5]XL|xxxxl|xxxl|xxl|xl|xs|[2-5]xl)(?![A-Za-z0-9])"
)
_SIZE_LETTER_RE = re.compile(r"(?<![A-Za-z0-9'’.])([SML])(?![A-Za-z0-9'’])")
_SIZE_CUED_LETTER_RE = _rx(
    r"(?:size|saiz|সাইজ)\s*(?:holo|hocche|is|ta|টা)?\s*[:=\-ঃ]?\s*([sml])(?![A-Za-z0-9])"
)
_SIZE_FREE_RE = _rx(r"(?:free[\s-]?size|ফ্রি\s?সাইজ)")
_SIZE_WORDS: list[tuple[str, str]] = [
    (r"double\s+(?:xl|extra\s+large)|ডাবল\s+এক্সএল", "XXL"),
    (r"extra\s+large|এক্সট্রা\s+লার্জ|এক্সএল", "XL"),
    (r"extra\s+small", "XS"),
    (r"small|স্মল", "S"),
    (r"medium|midium|মিডিয়াম|মিডিয়াম", "M"),
    (r"large|লার্জ", "L"),
]
_SIZE_WORD_RES = [(_rx(LB + "(?:" + p + ")" + RB), v) for p, v in _SIZE_WORDS]
_SIZE_NUM_CUE_BEFORE_RE = _rx(
    r"(?:size|saiz|সাইজ|waist|komor|কোমর|chest|bust|বুক|জুতার সাইজ|shoe size)\s*(?:holo|hocche|is|er|ta|টা)?"
    r"\s*[:=\-ঃ]?\s*(\d{2})(?!\d)"
)
_SIZE_NUM_CUE_AFTER_RE = _rx(
    r"(?<!\d)(\d{2})\s*(?:size|saiz|সাইজ|সাইজের|inch|ইঞ্চি|er\s+ta|এর\s?টা|no\.?\s+size)"
)

# --------------------------------------------------------------------------------- money ------
_MONEY_RE = _rx(
    r"(?<![\d.])(\d[\d,]*(?:\.\d+)?)\s*(?:/-|tk\.?|taka|টাকা|৳|bdt)"
    r"|(?:tk\.?|৳|bdt|taka|টাকা)\s*(\d[\d,]*(?:\.\d+)?)"
)

# ------------------------------------------------------------------------------ quantity -------
_QTY_CLASSIFIER_RE = _rx(
    r"(?<![\d.,])(\d{1,3})\s*(?:ta|ti|টা|টি|টো|খানা|pcs?|pieces?|pis|nos?|units?|sets?|pairs?|jora|joda|"
    r"জোড়া|পিস|সেট|packets?|boxes|box|প্যাকেট|বক্স|items?)(?![A-Za-z])"
)
_QTY_X_RE = _rx(r"(?:(?<![A-Za-z0-9])[x×]\s*(\d{1,3})(?!\d)|(?<![\d.,])(\d{1,3})\s*[x×](?![A-Za-z0-9]))")
_QTY_LABEL_RE = _rx(r"(?:qty|quantity|qnty|poriman|পরিমাণ|পরিমান)\s*[:=\-ঃ]?\s*(\d{1,3})(?!\d)")
# "order 2 of the red ones", "I'll take 3 of these"
_QTY_OF_RE = _rx(r"(?<![\d.,+])(\d{1,2})\s+of\s+(?:the|them|these|those|this|it|each)(?![A-Za-z])")
_QTY_VERB_RE = _rx(
    r"(?<![\d.,+])(\d{1,2})\s+(?:lagbe|lgbe|lagbo|nibo|nebo|nimu|chai|dorkar|লাগবে|নিব|নেব|নিবো|নেবো|চাই|দরকার)"
)
_NUMBER_WORDS: dict[int, list[str]] = {
    1: [
        "ekta",
        "ekti",
        "akta",
        "ek ta",
        "ek piece",
        "ek pis",
        "একটা",
        "একটি",
        "এক টা",
        "এক পিস",
        "একখানা",
        "one piece",
        "one pcs",
    ],
    2: [
        "duita",
        "duiti",
        "duto",
        "duti",
        "dui ta",
        "dui piece",
        "dui pis",
        "দুইটা",
        "দুইটি",
        "দুটো",
        "দুটি",
        "দুই টা",
        "দুই পিস",
        "দুখানা",
        "two pieces",
        "two pcs",
    ],
    3: [
        "tinta",
        "tinti",
        "teenta",
        "tin ta",
        "tin piece",
        "তিনটা",
        "তিনটি",
        "তিন টা",
        "তিন পিস",
        "three pieces",
        "three pcs",
    ],
    4: ["charta", "charti", "char ta", "চারটা", "চারটি", "চার টা", "চার পিস", "four pieces"],
    5: ["pachta", "pachti", "panchta", "pach ta", "পাঁচটা", "পাঁচটি", "পাঁচ টা", "পাঁচ পিস", "five pieces"],
    6: ["choyta", "choyti", "soyta", "chhoyta", "ছয়টা", "ছয়টি", "six pieces"],
    7: ["satta", "shatta", "sat ta", "সাতটা", "সাতটি", "seven pieces"],
    8: ["atta", "aatta", "at ta", "আটটা", "আটটি", "eight pieces"],
    9: ["noyta", "নয়টা", "নয়টি", "nine pieces"],
    10: ["doshta", "dosta", "দশটা", "দশটি", "ten pieces"],
    12: ["a dozen", "one dozen", "ek dozen", "এক ডজন"],
}
_EN_NUM = {
    "one": 1,
    "two": 2,
    "three": 3,
    "four": 4,
    "five": 5,
    "six": 6,
    "seven": 7,
    "eight": 8,
    "nine": 9,
    "ten": 10,
}
_EN_QTY_RE = _rx(
    r"(?<![A-Za-z])(?:(?:need|want|take|order|buy|get|send)\s+(one|two|three|four|five|six|seven|eight|nine|ten)"
    r"(?![A-Za-z])|(one|two|three|four|five|six|seven|eight|nine|ten)\s+(?:pieces?|pcs|items?|units?|sets?|pairs?|"
    r"of\s+(?:them|these|those|this|it)|dresses|shirts|sarees?|bottles?|packets?))"
)
_NUM_WORD_ALT = sorted(((nfc(w), n) for n, ws in _NUMBER_WORDS.items() for w in ws), key=lambda x: -len(x[0]))
_NUM_WORD_RE = re.compile(
    LB + "(" + "|".join(re.escape(w) for w, _ in _NUM_WORD_ALT) + ")" + RB, re.IGNORECASE
)
_NUM_WORD_VALUE = {w.lower(): n for w, n in _NUM_WORD_ALT}
_BARE_NUM_VERB_RE = _rx(
    LB + r"(dui|tin|char|pach|duita|এক|দুই|তিন|চার|পাঁচ)\s+(?:lagbe|nibo|nebo|chai|লাগবে|নিব|নেব|চাই|দরকার)" + RB
)
_BARE_NUM_VALUE = {"dui": 2, "duita": 2, "tin": 3, "char": 4, "pach": 5, "এক": 1, "দুই": 2, "তিন": 3, "চার": 4}
_BARE_NUM_VALUE[nfc("পাঁচ")] = 5

# -------------------------------------------------------------------------------- colours ------
_COLORS: dict[str, list[str]] = {
    "red": ["red", "lal", "laal", "লাল", "রেড"],
    "black": ["black", "kalo", "kaalo", "কালো", "ব্লাক", "ব্ল্যাক"],
    "white": ["white", "sada", "shada", "সাদা", "হোয়াইট"],
    "blue": ["blue", "nil", "neel", "নীল", "নিল", "ব্লু"],
    "green": ["green", "sobuj", "shobuj", "সবুজ", "গ্রিন"],
    "yellow": ["yellow", "holud", "হলুদ", "ইয়েলো"],
    "pink": ["pink", "golapi", "gulapi", "গোলাপি", "গোলাপী", "পিংক"],
    "orange": ["orange", "komola", "কমলা", "অরেঞ্জ"],
    "purple": ["purple", "violet", "beguni", "বেগুনি", "বেগুনী", "পার্পল"],
    "brown": ["brown", "khoyeri", "kheyeri", "badami", "খয়েরি", "বাদামি", "ব্রাউন"],
    "maroon": ["maroon", "meroon", "merun", "মেরুন"],
    "grey": ["grey", "gray", "ash", "dhusor", "dhushor", "ধূসর", "অ্যাশ", "গ্রে"],
    "navy": ["navy blue", "navy", "নেভি ব্লু", "নেভি"],
    "sky blue": ["sky blue", "akashi", "আকাশি", "স্কাই ব্লু"],
    "golden": ["golden", "sonali", "সোনালি", "সোনালী", "গোল্ডেন"],
    "silver": ["silver", "rupali", "রুপালি", "সিলভার"],
    "off-white": ["off white", "off-white", "offwhite", "অফ হোয়াইট"],
    "multicolor": ["multicolor", "multicolour", "multi color", "মাল্টিকালার"],
    "beige": ["beige"],
    "magenta": ["magenta", "ম্যাজেন্টা"],
}
# Forms that are also common nouns ("ei cream ta koto" = face cream) need an explicit colour cue.
_COLORS_CUED: dict[str, list[str]] = {
    "cream": ["cream", "ক্রিম"],
    "olive": ["olive", "অলিভ"],
    "sky blue": ["sky"],
    "peach": ["peach", "পিচ"],
    "golden": ["gold"],
}
_COLOR_CUE = nfc(r"\s*(?:color|colour|kalar|rong|rang|রং|রঙ|রঙের|কালার)")
_LATIN_COLOR_SUFFIX = r"(?:ta|ti|tar|ter|r|er)?"
# Colour form + suffix that is really another word: "sadar" / "shadar" = সদর (district HQ, in addresses).
_COLOR_FALSE_FRIENDS = frozenset({"sadar", "shadar"})


def _color_regex(table: dict[str, list[str]], cued: bool) -> tuple[re.Pattern[str], dict[str, str]]:
    lookup: dict[str, str] = {}
    alts: list[str] = []
    for canon, forms in table.items():
        for form in forms:
            f = nfc(form).lower()
            lookup[f] = canon
            alts.append(f)
    alts.sort(key=len, reverse=True)
    body = "|".join(re.escape(a) for a in alts)
    cue = _COLOR_CUE if cued else ""
    pattern = rf"{LB}({body})(?:{_LATIN_COLOR_SUFFIX}|{_BN_SUFFIX}){cue}{RB}"
    return re.compile(pattern, re.IGNORECASE), lookup


_COLOR_RE, _COLOR_LOOKUP = _color_regex(_COLORS, cued=False)
_COLOR_CUED_RE, _COLOR_CUED_LOOKUP = _color_regex(_COLORS_CUED, cued=True)

# ----------------------------------------------------------------------- districts / places ----
_GAZ: dict[str, Place] = {nfc(k).lower(): v for k, v in build_gazetteer().items()}
_DIVISION_NAMES = {d.lower() for d in all_divisions()} | {
    nfc(p.name_bn) for p in _GAZ.values() if p.kind == "division"
}


def _place_regex() -> re.Pattern[str]:
    latin = sorted((k for k in _GAZ if k.isascii()), key=len, reverse=True)
    bengali = sorted((k for k in _GAZ if not k.isascii()), key=len, reverse=True)
    latin_alt = "|".join(re.escape(k).replace(r"\ ", r"\s+") for k in latin)
    bn_alt = "|".join(re.escape(k) for k in bengali)
    pattern = rf"{LB}(?:(?P<lat>{latin_alt})(?:e|te|r|er|y|ey|ay)?|(?P<bn>{bn_alt}){_BN_SUFFIX}){RB}"
    return re.compile(pattern, re.IGNORECASE)


_PLACE_RE = _place_regex()

# ------------------------------------------------------------------------------- address -------
_ADDRESS_PREFIX_RE = _rx(
    r"(?:(?:amar|my|আমার)\s+)?(?:delivery\s+|shipping\s+|ডেলিভারি\s+)?"
    r"(?:address|addr|adress|thikana|ঠিকানা)\s*(?:holo|hocche|is|ta|টা|হলো|হচ্ছে)?\s*[:=\-ঃ]?\s*"
)
_ADDRESS_CUES = [
    r"house",
    r"h\s?#",
    r"h/n",
    r"holding",
    r"road",
    r"rd",
    r"lane",
    r"goli",
    r"gali",
    r"sector",
    r"block",
    r"flat",
    r"floor",
    r"apartment",
    r"apt",
    r"building",
    r"bldg",
    r"tower",
    r"village",
    r"vill",
    r"gram",
    r"para",
    r"mohalla",
    r"moholla",
    r"bazar",
    r"bazaar",
    r"market",
    r"thana",
    r"upazila",
    r"upozila",
    r"union",
    r"post\s+office",
    r"p\.?\s?o\.?(?=[\s:])",
    r"district",
    r"dist",
    r"zila",
    r"jela",
    r"near",
    r"beside",
    r"opposite",
    r"pashe",
    r"samne",
    r"basha",
    r"bari",
    r"barir",
    r"ward",
    r"avenue",
    r"street",
    r"mor",
    r"chowrasta",
    r"bus\s+stand",
    r"school",
    r"college",
    r"mosque",
    r"masjid",
    r"hospital",
    r"bank",
    r"বাসা",
    r"বাড়ি",
    r"বাসার",
    r"রোড",
    r"সড়ক",
    r"লেন",
    r"গলি",
    r"সেক্টর",
    r"ব্লক",
    r"ফ্ল্যাট",
    r"তলা",
    r"ভবন",
    r"টাওয়ার",
    r"গ্রাম",
    r"পাড়া",
    r"মহল্লা",
    r"বাজার",
    r"থানা",
    r"উপজেলা",
    r"ইউনিয়ন",
    r"পোস্ট অফিস",
    r"ডাকঘর",
    r"জেলা",
    r"মোড়",
    r"পাশে",
    r"সামনে",
    r"হোল্ডিং",
    r"ওয়ার্ড",
    r"নং",
]
_ADDRESS_CUE_RE = _rx(LB + "(?:" + "|".join(_ADDRESS_CUES) + r")(?:-?\d+)?" + _BN_SUFFIX + RB)
_SEGMENT_SPLIT_RE = re.compile(r"[\n;|।]+")
_PHONE_LABEL = r"(?:phone|mobile|mob|cell|ph|number|nmbr|contact|ফোন|মোবাইল|নাম্বার|নম্বর)"
_LABEL_STOP_RE = _rx(
    r"[,.\s]+(?:" + _PHONE_LABEL + r"\s*(?:no\.?|number|নং)?\s*[:=ঃ]?\s*(?=[+\d])|(?:name|nam|নাম)\s*[:=ঃ])"
)
# Order-clause vocabulary (never part of a street address) and "#A12"-style product codes.
_ORDER_CLAUSE_RE = _rx(
    nfc(
        LB + r"(?:lagbe|lagbo|dien|diyen|den|diben|deben|nibo|nebo|chai|order|size|saiz|pcs|piece|"
        r"লাগবে|দিন|দেন|দিবেন|নিবো|নেবো|চাই|অর্ডার|সাইজ|পিস)" + RB + r"|#\s?[A-Za-z]{1,4}-?\d"
    )
)
_TRAILING_LABEL_RE = _rx(r"[,.\s]*" + _PHONE_LABEL + r"\s*(?:no\.?|number|নং)?\s*[:=ঃ]?\s*$")


@dataclass(slots=True)
class Entities:
    phone: str | None = None
    phones: list[str] = field(default_factory=list)
    address: str | None = None
    district: str | None = None
    division: str | None = None
    product_codes: list[str] = field(default_factory=list)
    quantity: int | None = None
    size: str | None = None
    color: str | None = None
    colors: list[str] = field(default_factory=list)


class _Spans:
    def __init__(self) -> None:
        self._spans: list[tuple[int, int]] = []

    def free(self, start: int, end: int) -> bool:
        return all(end <= s or start >= e for s, e in self._spans)

    def take(self, start: int, end: int) -> None:
        self._spans.append((start, end))


def _extract_phones(clean: str, spans: _Spans) -> list[str]:
    phones: list[str] = []
    for m in _PHONE_RE.finditer(clean):
        e164 = normalize_bd_phone(m.group(1))
        if e164:
            spans.take(m.start(1), m.end(1))
            if e164 not in phones:
                phones.append(e164)
    return phones


def find_places(text: str) -> list[tuple[int, int, str, Place]]:
    out: list[tuple[int, int, str, Place]] = []
    for m in _PLACE_RE.finditer(text):
        key = (m.group("lat") or m.group("bn") or "").lower()
        key = re.sub(r"\s+", " ", key)
        place = _GAZ.get(key)
        if place:
            out.append((m.start(), m.end(), key, place))
    return out


def _resolve_place(places: list[tuple[int, int, str, Place]]) -> Place | None:
    if not places:
        return None
    districts = [p for p in places if p[3].kind == "district"]
    if len(districts) > 1:
        # "Narayanganj, Dhaka": the "Dhaka" there is the division — drop a division-named match
        # when another matched district lies inside that division.
        kept = [
            p
            for p in districts
            if not (
                p[2] in _DIVISION_NAMES
                and any(o[3].division == p[3].division and o[3].district != p[3].district for o in districts)
            )
        ]
        districts = kept or districts
    if districts:
        return districts[-1][3]
    areas = [p for p in places if p[3].kind == "area"]
    if areas:
        return areas[-1][3]
    return places[-1][3]


def _count_cues_outside_places(text: str) -> tuple[int, int]:
    """(address cues not inside a place name, place matches) — "Cox's Bazar" is one place, not a cue."""
    places = find_places(text)
    cues = 0
    for m in _ADDRESS_CUE_RE.finditer(text):
        if all(m.end() <= ps or m.start() >= pe for ps, pe, _, _ in places):
            cues += 1
    return cues, len(places)


def _extract_address(clean: str) -> tuple[str | None, tuple[int, int] | None]:
    best: tuple[float, str, tuple[int, int]] | None = None
    offset = 0
    for segment in _SEGMENT_SPLIT_RE.split(clean):
        seg_start = clean.find(segment, offset)
        offset = seg_start + len(segment)
        if not segment.strip():
            continue
        explicit_m = _ADDRESS_PREFIX_RE.search(segment)
        if not explicit_m and "?" in segment:
            continue  # questions ("Narayanganj, Dhaka te delivery hobe?") are not addresses
        explicit = _ADDRESS_PREFIX_RE.search(segment)
        body, body_start = segment, seg_start
        if explicit:
            body = segment[explicit.end() :]
            body_start = seg_start + explicit.end()
            # stop at a following "phone/number/name:" label on the same line
            stop = _LABEL_STOP_RE.search(body)
            if stop:
                body = body[: stop.start()]
        # Keep the contiguous run of comma/sentence parts that look like address parts. A part
        # with digits only counts when it is not an order clause ("#A12 XL 2 ta dien.") — else
        # the product code, size and quantity before an address on the same line get swallowed.
        parts = re.split(r"(,|\.\s+)", body)
        chunks: list[tuple[str, bool, str]] = []
        for i in range(0, len(parts), 2):
            part = parts[i]
            sep = parts[i + 1] if i + 1 < len(parts) else ""
            cues, places = _count_cues_outside_places(part)
            digits = bool(re.search(r"\d", _PHONE_RE.sub("", part)))
            order_clause = bool(_ORDER_CLAUSE_RE.search(part))
            looks = cues > 0 or places > 0 or (digits and not order_clause)
            chunks.append((part, looks, sep))
        idx = [i for i, (_, looks, _) in enumerate(chunks) if looks]
        if not idx:
            continue
        kept = "".join(
            c + (sep if i < idx[-1] else "") for i, (c, _, sep) in enumerate(chunks) if idx[0] <= i <= idx[-1]
        )
        kept = _PHONE_RE.sub(" ", kept)
        kept = _TRAILING_LABEL_RE.sub("", kept.rstrip(" ,.-:;"))
        kept = re.sub(r"\s*,\s*(?:,\s*)+", ", ", kept)
        kept = re.sub(r"\s+", " ", kept).strip(" ,.-:;")
        if not kept:
            continue
        cues, n_places = _count_cues_outside_places(kept)
        qualifies = bool(explicit) or (cues >= 1 and (n_places >= 1 or cues >= 2)) or n_places >= 2
        if not qualifies:
            continue
        score = cues + 1.5 * n_places + (3 if explicit else 0) + len(kept) / 200
        start = body_start + body.find(kept[:10]) if kept[:10] in body else body_start
        span = (max(start, seg_start), seg_start + len(segment))
        if best is None or score > best[0]:
            best = (score, kept, span)
    if best is None:
        return None, None
    return best[1], best[2]


def _first_quantity(clean: str, normalized: str, spans: _Spans) -> int | None:
    candidates: list[tuple[int, int]] = []  # (position, value)
    for rx in (_QTY_CLASSIFIER_RE, _QTY_X_RE, _QTY_LABEL_RE, _QTY_VERB_RE, _QTY_OF_RE):
        for m in rx.finditer(clean):
            grp = next((g for g in m.groups() if g), None)
            if grp is None:
                continue
            gi = m.groups().index(grp) + 1
            if not spans.free(m.start(gi), m.end(gi)):
                continue
            value = int(grp)
            if 1 <= value <= 999:
                candidates.append((m.start(), value))
    for m in _NUM_WORD_RE.finditer(clean):
        value = _NUM_WORD_VALUE.get(nfc(m.group(1)).lower())
        if value:
            candidates.append((m.start(), value))
    for m in _BARE_NUM_VERB_RE.finditer(clean):
        value = _BARE_NUM_VALUE.get(nfc(m.group(1)).lower())
        if value:
            candidates.append((m.start(), value))
    for m in _EN_QTY_RE.finditer(clean):
        word = (m.group(1) or m.group(2) or "").lower()
        if word in _EN_NUM:
            candidates.append((m.start(), _EN_NUM[word]))
    if not candidates:
        # normalised text repairs spellings ("akta" → "ekta"); positions there are not comparable,
        # so it is only a last resort.
        m = _NUM_WORD_RE.search(normalized)
        if m:
            return _NUM_WORD_VALUE.get(nfc(m.group(1)).lower())
        return None
    candidates.sort()
    return candidates[0][1]


def extract_entities(text: NormalizedText) -> Entities:
    clean = text.clean
    spans = _Spans()
    ent = Entities()

    ent.phones = _extract_phones(clean, spans)
    ent.phone = ent.phones[0] if ent.phones else None

    address, address_span = _extract_address(clean)
    ent.address = address

    def outside_address(start: int, end: int) -> bool:
        return address_span is None or end <= address_span[0] or start >= address_span[1]

    # Product codes: explicit cue ("code 45", "SKU-12", "কোড ৪৫") anywhere; "#A12" and bare "A12"
    # only outside a detected address line.
    codes: list[tuple[int, str]] = []
    for m in _CODE_CUE_RE.finditer(clean):
        if spans.free(m.start(1), m.end(1)):
            spans.take(m.start(1), m.end(1))
            codes.append((m.start(1), canonical_code(m.group(1))))
    for m in _CODE_HASH_RE.finditer(clean):
        if spans.free(m.start(1), m.end(1)) and outside_address(m.start(), m.end()):
            spans.take(m.start(1), m.end(1))
            codes.append((m.start(1), canonical_code(m.group(1))))
    for m in _CODE_BARE_RE.finditer(clean):
        prefix = m.group(1).lower()
        if prefix in _CODE_BARE_EXCLUDED_PREFIXES or not outside_address(m.start(), m.end()):
            continue
        if re.fullmatch(r"x+l|xs|[sml]", prefix):  # "XL2"-style noise, sizes
            continue
        if spans.free(m.start(), m.end()):
            spans.take(m.start(), m.end())
            codes.append((m.start(), canonical_code(m.group(0))))
    seen: set[str] = set()
    for _, code in sorted(codes):
        if code and code not in seen:
            seen.add(code)
            ent.product_codes.append(code)

    # Sizes
    size_hits: list[tuple[int, str, int, int]] = []
    for m in _SIZE_NAMED_RE.finditer(clean):
        size_hits.append((m.start(), m.group(1).upper(), m.start(1), m.end(1)))
    for m in _SIZE_FREE_RE.finditer(clean):
        size_hits.append((m.start(), "FREE", m.start(), m.end()))
    for m in _SIZE_CUED_LETTER_RE.finditer(clean):
        size_hits.append((m.start(1), m.group(1).upper(), m.start(1), m.end(1)))
    for m in _SIZE_LETTER_RE.finditer(clean):
        size_hits.append((m.start(1), m.group(1), m.start(1), m.end(1)))
    for rx, value in _SIZE_WORD_RES:
        for m in rx.finditer(clean):
            size_hits.append((m.start(), value, m.start(), m.end()))
    for rx in (_SIZE_NUM_CUE_BEFORE_RE, _SIZE_NUM_CUE_AFTER_RE):
        for m in rx.finditer(clean):
            n = int(m.group(1))
            if 28 <= n <= 46:
                size_hits.append((m.start(1), str(n), m.start(1), m.end(1)))
    size_hits = [h for h in size_hits if spans.free(h[2], h[3]) and outside_address(h[2], h[3])]
    if size_hits:
        size_hits.sort()
        ent.size = size_hits[0][1]
        for _, _, s, e in size_hits:
            spans.take(s, e)

    # Money amounts are not returned (yet) but must not be read as quantities.
    for m in _MONEY_RE.finditer(clean):
        gi = 1 if m.group(1) else 2
        spans.take(m.start(gi), m.end(gi))

    ent.quantity = _first_quantity(clean, text.normalized, spans)

    # Colours (not from inside an address line, nor inside a place name: "Nil Khet", "Lal Bagh")
    places = find_places(clean)
    colors: list[tuple[int, str]] = []
    for rx, lookup in ((_COLOR_RE, _COLOR_LOOKUP), (_COLOR_CUED_RE, _COLOR_CUED_LOOKUP)):
        for m in rx.finditer(clean):
            if not outside_address(m.start(), m.end()):
                continue
            if any(m.start() < pe and m.end() > ps for ps, pe, _, _ in places):
                continue
            if m.group(0).lower() in _COLOR_FALSE_FRIENDS:
                continue
            canon = lookup.get(nfc(m.group(1)).lower())
            if canon:
                colors.append((m.start(), canon))
    for _, c in sorted(colors):
        if c not in ent.colors:
            ent.colors.append(c)
    ent.color = ent.colors[0] if ent.colors else None

    place = _resolve_place(places)
    if place:
        ent.district = place.district if place.kind != "division" else None
        ent.division = place.division
    return ent
