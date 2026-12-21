"""Entity extraction: phones, quantities, sizes, colours, product codes, districts, addresses."""

from __future__ import annotations

import pytest

from owletly_brain.districts import _DATA, all_districts, all_divisions, build_gazetteer
from owletly_brain.entities import Entities, extract_entities, normalize_bd_phone
from owletly_brain.normalize import normalize


def ents(text: str) -> Entities:
    return extract_entities(normalize(text))


# ----------------------------------------------------------------------------------- phones -----
@pytest.mark.parametrize(
    ("text", "expected"),
    [
        ("amar number 01712345678", "+8801712345678"),
        ("আমার নাম্বার ০১৭১২৩৪৫৬৭৮", "+8801712345678"),  # Bangla digits
        ("ফোন: ০১৮১২-৩৪৫৬৭৮", "+8801812345678"),
        ("+880 1812-345678", "+8801812345678"),
        ("+8801912345678", "+8801912345678"),
        ("8801512345678 e call diben", "+8801512345678"),
        ("phone: 017 1234 5678", "+8801712345678"),
        ("01611-234567 eta amar bkash", "+8801611234567"),
        ("mobile no. 01312345678", "+8801312345678"),
        ("contact +৮৮০১৭১২৩৪৫৬৭৮", "+8801712345678"),
    ],
)
def test_phone_extraction(text: str, expected: str) -> None:
    assert ents(text).phone == expected


@pytest.mark.parametrize(
    "text",
    [
        "01212345678",  # 012 is not a mobile operator prefix
        "0171234567",  # one digit short
        "order #12345678901",
        "dam 1700 taka",
        "",
    ],
)
def test_phone_rejects_non_mobile(text: str) -> None:
    assert ents(text).phone is None


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("01712345678", "+8801712345678"),
        ("+8801712345678", "+8801712345678"),
        ("8801712345678", "+8801712345678"),
        ("০১৭১২৩৪৫৬৭৮", "+8801712345678"),
        ("+৮৮০ ১৭১২-৩৪৫৬৭৮", "+8801712345678"),
        ("01212345678", None),
        ("0171234567", None),
        ("441712345678", None),
    ],
)
def test_normalize_bd_phone(raw: str, expected: str | None) -> None:
    assert normalize_bd_phone(raw) == expected


def test_multiple_phones_keep_order() -> None:
    e = ents("01712345678 ba 01812345678 e call diben")
    assert e.phones == ["+8801712345678", "+8801812345678"]
    assert e.phone == "+8801712345678"


# ------------------------------------------------------------------------------- quantities -----
@pytest.mark.parametrize(
    ("text", "qty"),
    [
        ("2 ta lagbe", 2),
        ("২ টা লাগবে", 2),
        ("৩টা লাগবে", 3),
        ("ekta nibo", 1),
        ("ekti dress chai", 1),
        ("duita dien", 2),
        ("dui ta pathan", 2),
        ("tinta red L size", 3),
        ("দুইটা দেন", 2),
        ("একটা নিবো", 1),
        ("পাঁচটা লাগবে", 5),
        ("x2 please", 2),
        ("A12 x3", 3),
        ("I want two of them", 2),
        ("qty: 4", 4),
    ],
)
def test_quantity(text: str, qty: int) -> None:
    assert ents(text).quantity == qty


@pytest.mark.parametrize("text", ["dam koto?", "850 taka", "32 size ache?", "01712345678", "দাম ৮৫০ টাকা"])
def test_quantity_not_confused_with_money_size_phone(text: str) -> None:
    assert ents(text).quantity is None


# ------------------------------------------------------------------------------------ sizes -----
@pytest.mark.parametrize(
    ("text", "size"),
    [
        ("size XL", "XL"),
        ("XXL ache?", "XXL"),
        ("M size e hobe?", "M"),
        ("L size ta den", "L"),
        ("S", "S"),
        ("free size?", "FREE"),
        ("ফ্রি সাইজ", "FREE"),
        ("32 size ache?", "32"),
        ("size 40", "40"),
        ("৩৬ সাইজ আছে?", "36"),
        ("medium size", "M"),
    ],
)
def test_size(text: str, size: str) -> None:
    assert ents(text).size == size


@pytest.mark.parametrize("text", ["size 12", "50 size", "I am fine", "Mirpur 10, Dhaka"])
def test_size_rejects_out_of_range_and_noise(text: str) -> None:
    assert ents(text).size is None


# ---------------------------------------------------------------------------------- colours -----
@pytest.mark.parametrize(
    ("text", "color"),
    [
        ("lal ta", "red"),
        ("লাল টা দেন", "red"),
        ("kalo color", "black"),
        ("কালো রঙের টা", "black"),
        ("sada color", "white"),
        ("সাদা", "white"),
        ("nil ta", "blue"),
        ("নীল", "blue"),
        ("sobuj ache?", "green"),
        ("সবুজ", "green"),
        ("holud", "yellow"),
        ("হলুদ", "yellow"),
        ("golapi ta", "pink"),
        ("গোলাপি", "pink"),
        ("blue one", "blue"),
        ("maroon er stock ache?", "maroon"),
        ("cream color", "cream"),
    ],
)
def test_color(text: str, color: str) -> None:
    assert ents(text).color == color


@pytest.mark.parametrize(
    "text",
    [
        "Barishal sadar",  # সদর, not "sada"+r (regression)
        "Cumilla Sadar upazila",
        "ei cream ta koto",  # face cream, not a colour
        "Lalbagh, Dhaka",
    ],
)
def test_color_false_friends(text: str) -> None:
    assert ents(text).color is None


def test_multiple_colors_in_order() -> None:
    e = ents("lal ar kalo duitai lagbe")
    assert e.colors[:2] == ["red", "black"]


# ---------------------------------------------------------------------------- product codes -----
@pytest.mark.parametrize(
    ("text", "codes"),
    [
        ("#A12 er dam koto", ["A12"]),
        ("A-12 ache?", ["A12"]),
        ("code 45", ["45"]),
        ("কোড ৪৫ এর দাম?", ["45"]),
        ("SKU123 available?", ["SKU123"]),
        ("#B7 ar #C21 duitai", ["B7", "C21"]),
    ],
)
def test_product_codes(text: str, codes: list[str]) -> None:
    assert ents(text).product_codes == codes


def test_codes_not_taken_from_sizes_or_addresses() -> None:
    assert ents("XL2 size").product_codes == []
    assert ents("House 12, Road 5, Dhanmondi, Dhaka").product_codes == []


# -------------------------------------------------------------------------- districts/places -----
def test_gazetteer_covers_all_64_districts_and_8_divisions() -> None:
    assert len(all_districts()) == 64
    assert len(set(all_districts())) == 64
    assert sorted(all_divisions()) == sorted(
        ["Barishal", "Chattogram", "Dhaka", "Khulna", "Mymensingh", "Rajshahi", "Rangpur", "Sylhet"]
    )
    gaz = build_gazetteer()
    assert {p.district for p in gaz.values() if p.kind == "district"} == set(all_districts())


@pytest.mark.parametrize("district", all_districts())
def test_every_district_resolves_in_english_and_bengali(district: str) -> None:
    bn = next(b for _, (_, ds) in _DATA.items() for name, b, *_ in ds if name == district)
    assert ents(f"delivery {district} e hobe?").district == district
    assert ents(f"{bn} জেলায় ডেলিভারি হবে?").district == district


@pytest.mark.parametrize(
    ("text", "district", "division"),
    [
        ("chittagong e delivery hobe?", "Chattogram", "Chattogram"),
        ("ctg te pathaben", "Chattogram", "Chattogram"),
        ("চট্টগ্রাম", "Chattogram", "Chattogram"),
        ("Cox's Bazar", "Cox's Bazar", "Chattogram"),
        ("coxsbazar", "Cox's Bazar", "Chattogram"),
        ("comilla", "Cumilla", "Chattogram"),
        ("Jessore", "Jashore", "Khulna"),
        ("bogra", "Bogura", "Rajshahi"),
        ("barisal", "Barishal", "Barishal"),
        ("Mirpur 10, Dhaka", "Dhaka", "Dhaka"),
        ("ঢাকা", "Dhaka", "Dhaka"),
        ("narayangonj", "Narayanganj", "Dhaka"),
        ("Tongi", "Gazipur", "Dhaka"),
    ],
)
def test_district_spellings(text: str, district: str, division: str) -> None:
    e = ents(text)
    assert (e.district, e.division) == (district, division)


@pytest.mark.parametrize(
    "text",
    [
        "House 12, Road 5, Dhanmondi, Dhaka",
        "address: Flat 3B, Bashundhara R/A, Dhaka",
        "বাসা ১২, রোড ৫, মিরপুর ১০, ঢাকা",
        "vill: Char Kukri, thana: Ramgati, Lakshmipur",
    ],
)
def test_address_line(text: str) -> None:
    e = ents(text)
    assert e.address, text
    assert e.district is not None


def test_address_not_extracted_from_plain_question() -> None:
    e = ents("chittagong e delivery hobe?")
    assert e.address is None
    assert e.district == "Chattogram"


def test_full_order_message() -> None:
    e = ents("#A12 lal ta XL size 2 ta dien. 01712345678. House 7, Road 3, Uttara, Dhaka")
    assert e.product_codes == ["A12"]
    assert (e.color, e.size, e.quantity) == ("red", "XL", 2)
    assert e.phone == "+8801712345678"
    assert e.district == "Dhaka"
    assert e.address and "Uttara" in e.address
