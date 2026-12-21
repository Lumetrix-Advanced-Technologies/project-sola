"""Bangladesh gazetteer: 8 divisions, 64 districts (zila) and frequent city areas.

Canonical names follow the current official English spellings (2018 renaming: Chattogram, Cumilla,
Barishal, Jashore, Bogura). Every entry lists common romanised spellings customers actually type and
Bengali-script forms. "-ganj" names automatically also match "-gonj".
"""

from __future__ import annotations

from dataclasses import dataclass

# division -> list of (canonical district, bengali, [romanised variants], [bengali variants])
_DATA: dict[str, tuple[str, list[tuple[str, str, list[str], list[str]]]]] = {
    "Barishal": (
        "বরিশাল",
        [
            ("Barguna", "বরগুনা", [], []),
            ("Barishal", "বরিশাল", ["barisal", "borishal"], []),
            ("Bhola", "ভোলা", [], []),
            ("Jhalokati", "ঝালকাঠি", ["jhalakathi", "jhalokathi", "jhalakati"], ["ঝালকাঠী"]),
            ("Patuakhali", "পটুয়াখালী", ["potuakhali"], ["পটুয়াখালি"]),
            ("Pirojpur", "পিরোজপুর", [], []),
        ],
    ),
    "Chattogram": (
        "চট্টগ্রাম",
        [
            ("Bandarban", "বান্দরবান", ["bandorban"], []),
            ("Brahmanbaria", "ব্রাহ্মণবাড়িয়া", ["b.baria", "bbaria", "brahmonbaria", "b baria"], ["বি বাড়িয়া"]),
            ("Chandpur", "চাঁদপুর", ["chadpur"], ["চাদপুর"]),
            (
                "Chattogram",
                "চট্টগ্রাম",
                ["chittagong", "ctg", "chottogram", "chatgaon", "chattagram"],
                ["চিটাগাং"],
            ),
            (
                "Cox's Bazar",
                "কক্সবাজার",
                ["coxs bazar", "cox bazar", "coxsbazar", "coxbazar", "cox's bazaar"],
                [],
            ),
            ("Cumilla", "কুমিল্লা", ["comilla", "kumilla"], []),
            ("Feni", "ফেনী", [], ["ফেনি"]),
            ("Khagrachhari", "খাগড়াছড়ি", ["khagrachari", "khagrachori"], []),
            ("Lakshmipur", "লক্ষ্মীপুর", ["laxmipur", "lokkhipur", "lakhsmipur"], ["লক্ষীপুর"]),
            ("Noakhali", "নোয়াখালী", [], ["নোয়াখালি"]),
            ("Rangamati", "রাঙ্গামাটি", ["rangamati"], ["রাঙামাটি"]),
        ],
    ),
    "Dhaka": (
        "ঢাকা",
        [
            ("Dhaka", "ঢাকা", ["dacca"], []),
            ("Faridpur", "ফরিদপুর", [], []),
            ("Gazipur", "গাজীপুর", [], ["গাজিপুর"]),
            ("Gopalganj", "গোপালগঞ্জ", [], []),
            ("Kishoreganj", "কিশোরগঞ্জ", ["kishorganj"], []),
            ("Madaripur", "মাদারীপুর", [], ["মাদারিপুর"]),
            ("Manikganj", "মানিকগঞ্জ", [], []),
            ("Munshiganj", "মুন্সীগঞ্জ", [], ["মুন্সিগঞ্জ"]),
            ("Narayanganj", "নারায়ণগঞ্জ", ["n.ganj", "narayangonj"], ["নারায়নগঞ্জ"]),
            ("Narsingdi", "নরসিংদী", ["narshingdi", "norsingdi"], ["নরসিংদি"]),
            ("Rajbari", "রাজবাড়ী", [], ["রাজবাড়ি"]),
            ("Shariatpur", "শরীয়তপুর", ["shoriatpur"], ["শরিয়তপুর"]),
            ("Tangail", "টাঙ্গাইল", [], ["টাংগাইল"]),
        ],
    ),
    "Khulna": (
        "খুলনা",
        [
            ("Bagerhat", "বাগেরহাট", [], []),
            ("Chuadanga", "চুয়াডাঙ্গা", [], ["চুয়াডাঙা"]),
            ("Jashore", "যশোর", ["jessore", "joshor", "jashor"], []),
            ("Jhenaidah", "ঝিনাইদহ", ["jhenaidaha", "jhinaidah", "jhenidah"], []),
            ("Khulna", "খুলনা", [], []),
            ("Kushtia", "কুষ্টিয়া", [], []),
            ("Magura", "মাগুরা", [], []),
            ("Meherpur", "মেহেরপুর", [], []),
            ("Narail", "নড়াইল", [], []),
            ("Satkhira", "সাতক্ষীরা", ["shatkhira"], ["সাতক্ষিরা"]),
        ],
    ),
    "Mymensingh": (
        "ময়মনসিংহ",
        [
            ("Jamalpur", "জামালপুর", [], []),
            ("Mymensingh", "ময়মনসিংহ", ["mymensing", "moymonsingh", "maimansingh", "mymenshing"], []),
            ("Netrokona", "নেত্রকোণা", ["netrakona"], ["নেত্রকোনা"]),
            ("Sherpur", "শেরপুর", [], []),
        ],
    ),
    "Rajshahi": (
        "রাজশাহী",
        [
            ("Bogura", "বগুড়া", ["bogra"], ["বগুরা"]),
            (
                "Chapai Nawabganj",
                "চাঁপাইনবাবগঞ্জ",
                ["chapainawabganj", "chapai", "nawabganj"],
                ["চাঁপাই নবাবগঞ্জ", "চাপাইনবাবগঞ্জ"],
            ),
            ("Joypurhat", "জয়পুরহাট", ["jaipurhat"], []),
            ("Naogaon", "নওগাঁ", ["nogaon"], ["নওগা"]),
            ("Natore", "নাটোর", ["nator"], []),
            ("Pabna", "পাবনা", [], []),
            ("Rajshahi", "রাজশাহী", ["rajshai"], ["রাজশাহি"]),
            ("Sirajganj", "সিরাজগঞ্জ", [], []),
        ],
    ),
    "Rangpur": (
        "রংপুর",
        [
            ("Dinajpur", "দিনাজপুর", [], []),
            ("Gaibandha", "গাইবান্ধা", ["gaybandha"], []),
            ("Kurigram", "কুড়িগ্রাম", [], []),
            ("Lalmonirhat", "লালমনিরহাট", [], []),
            ("Nilphamari", "নীলফামারী", [], ["নীলফামারি"]),
            ("Panchagarh", "পঞ্চগড়", ["panchagar", "panchogor"], []),
            ("Rangpur", "রংপুর", ["rongpur"], []),
            ("Thakurgaon", "ঠাকুরগাঁও", [], ["ঠাকুরগাও"]),
        ],
    ),
    "Sylhet": (
        "সিলেট",
        [
            ("Habiganj", "হবিগঞ্জ", ["hobiganj"], []),
            ("Moulvibazar", "মৌলভীবাজার", ["moulvi bazar", "maulvibazar", "moulovibazar"], ["মৌলভিবাজার"]),
            ("Sunamganj", "সুনামগঞ্জ", [], []),
            ("Sylhet", "সিলেট", ["silet", "sileth"], []),
        ],
    ),
}

# Frequent delivery areas (thana / city area) -> district. Lets "House 5, Mirpur 10" resolve to
# Dhaka, which drives the inside/outside-Dhaka delivery charge in BD courier pricing.
AREAS: dict[str, tuple[str, list[str]]] = {
    "Dhaka": (
        "ঢাকা",
        [
            "mirpur",
            "মিরপুর",
            "uttara",
            "উত্তরা",
            "dhanmondi",
            "ধানমন্ডি",
            "gulshan",
            "গুলশান",
            "banani",
            "বনানী",
            "mohammadpur",
            "মোহাম্মদপুর",
            "badda",
            "বাড্ডা",
            "rampura",
            "রামপুরা",
            "motijheel",
            "মতিঝিল",
            "jatrabari",
            "যাত্রাবাড়ী",
            "bashundhara",
            "বসুন্ধরা",
            "khilgaon",
            "খিলগাঁও",
            "tejgaon",
            "তেজগাঁও",
            "farmgate",
            "ফার্মগেট",
            "malibagh",
            "মালিবাগ",
            "shyamoli",
            "শ্যামলী",
            "lalbagh",
            "লালবাগ",
            "old dhaka",
            "puran dhaka",
            "পুরান ঢাকা",
            "savar",
            "সাভার",
            "keraniganj",
            "কেরানীগঞ্জ",
            "ashulia",
            "আশুলিয়া",
            "demra",
            "ডেমরা",
            "wari",
            "ওয়ারী",
            "mugda",
            "মুগদা",
            "pallabi",
            "পল্লবী",
            "kafrul",
            "কাফরুল",
            "cantonment",
            "ক্যান্টনমেন্ট",
            "khilkhet",
            "খিলক্ষেত",
            "baridhara",
            "বারিধারা",
            "niketon",
            "নিকেতন",
            "azimpur",
            "আজিমপুর",
            "kamrangirchar",
            "কামরাঙ্গীরচর",
            "shantinagar",
            "শান্তিনগর",
            "moghbazar",
            "মগবাজার",
            # colour-word lookalikes: "Nil Khet" / "Lal Bagh" are places, not blue / red
            "nilkhet",
            "nil khet",
            "নীলক্ষেত",
            "lal bagh",
            "লাল বাগ",
            "new market",
            "নিউ মার্কেট",
            "elephant road",
            "এলিফ্যান্ট রোড",
        ],
    ),
    "Gazipur": ("গাজীপুর", ["tongi", "টঙ্গী", "board bazar", "বোর্ড বাজার", "chandra", "kaliakoir"]),
    "Narayanganj": ("নারায়ণগঞ্জ", ["fatullah", "ফতুল্লা", "siddhirganj", "সিদ্ধিরগঞ্জ", "rupganj"]),
    "Chattogram": (
        "চট্টগ্রাম",
        ["agrabad", "আগ্রাবাদ", "halishahar", "হালিশহর", "pahartali", "পাহাড়তলী", "chawkbazar", "nasirabad", "gec"],
    ),
    "Sylhet": ("সিলেট", ["zindabazar", "জিন্দাবাজার", "ambarkhana", "আম্বরখানা"]),
}


@dataclass(frozen=True, slots=True)
class Place:
    district: str
    division: str
    kind: str  # "district" | "division" | "area"
    name_bn: str


def _variants_latin(name: str, extra: list[str]) -> list[str]:
    out = {name.lower(), *[e.lower() for e in extra]}
    for v in list(out):
        if "ganj" in v:
            out.add(v.replace("ganj", "gonj"))
        if "'" in v:
            out.add(v.replace("'", ""))
    return sorted(out)


def build_gazetteer() -> dict[str, Place]:
    """Surface form (lowercase Latin or Bengali, *not yet NFC-normalised*) → Place."""
    gaz: dict[str, Place] = {}
    for division, (div_bn, districts) in _DATA.items():
        for name, bn, latin_variants, bn_variants in districts:
            place = Place(district=name, division=division, kind="district", name_bn=bn)
            for form in _variants_latin(name, latin_variants):
                gaz[form] = place
            for form in (bn, *bn_variants):
                gaz[form] = place
        # division names coincide with their HQ district names; keep the district reading.
        gaz.setdefault(division.lower(), Place(division, division, "division", div_bn))
        gaz.setdefault(div_bn, Place(division, division, "division", div_bn))
    district_division = {d: div for div, (_, ds) in _DATA.items() for d, *_ in ds}
    for district, (bn, forms) in AREAS.items():
        for form in forms:
            key = form if not form.isascii() else form.lower()
            gaz.setdefault(key, Place(district, district_division[district], "area", bn))
    return gaz


def all_districts() -> list[str]:
    return [d for _, (_, ds) in _DATA.items() for d, *_ in ds]


def all_divisions() -> list[str]:
    return list(_DATA)
