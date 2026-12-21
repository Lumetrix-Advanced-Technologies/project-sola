"""Deterministic intent classifier over the closed intent set of contract §9.

Scoring = Σ weights of matched lexicon patterns (bn / en / Banglish, matched on ``normalized`` text)
+ entity features (a phone number is strong evidence of ``provide_phone``)
+ conversation-context boosts (a phone right after ``order_intent`` → ``provide_phone``; "ji" while
  a confirmation is awaited → ``confirm_order``)
+ negation handling ("lagbe na" is a cancellation, not an order)
+ greeting/smalltalk damping when a substantive intent is also present ("salam vai, order cancel").

Confidence is a calibrated squash of evidence strength × margin over the runner-up; below
``intent_min_score`` the result is ``unknown``.
"""

from __future__ import annotations

import math
import re
from dataclasses import dataclass, field
from typing import Any

from .entities import Entities
from .normalize import NormalizedText, nfc
from .sentiment import SentimentResult

INTENTS: tuple[str, ...] = (
    "greeting",
    "product_inquiry",
    "price_inquiry",
    "availability",
    "order_intent",
    "provide_phone",
    "provide_address",
    "confirm_order",
    "cancel_order",
    "order_status",
    "complaint",
    "human_handoff",
    "smalltalk",
    "unknown",
)
_SOCIAL = ("greeting", "smalltalk")

_W = r"a-z0-9ঀ-৿"
_LB = rf"(?<![{_W}])"
_RB = rf"(?![{_W}])"
_S = r"(?:টা|টি|টো|গুলো|খানা|য়|র|ের|এর|ে|তে|ও|ই|কে)?"  # Bengali suffix
_s = r"(?:ta|ti|tar|ter|ra|r|er|e|te)?"  # Banglish suffix

# (pattern, weight). Patterns are regex fragments over normalized (lower-case, canonical) text.
PATTERNS: dict[str, list[tuple[str, float]]] = {
    "greeting": [
        (
            r"hi|hello|hey|hii|hiii|salam|assalam|namaskar|nomoskar|adab|good\s+(?:morning|evening|afternoon)",
            2.0,
        ),
        (r"হাই|হ্যালো|হেলো|সালাম|আসসালামু\s?আলাইকুম|আসসালামুয়ালাইকুম|নমস্কার|আদাব|শুভ\s+(?:সকাল|সন্ধ্যা)", 2.0),
    ],
    "smalltalk": [
        (r"thanks|thank|dhonnobad|shukriya|ধন্যবাদ|শুকরিয়া", 2.0),
        (r"kemon\s+(?:achen|acho|ache)|how\s+are\s+you|ki\s+khobor|কেমন\s+আছেন|কেমন\s+আছো|কি\s+খবর", 2.2),
        (r"bye|allah\s+hafez|khoda\s+hafez|good\s+night|see\s+you|আল্লাহ\s+হাফেজ|খোদা\s+হাফেজ|শুভ\s+রাত্রি", 2.0),
        (r"ok|okay|okk|accha|hmm|hm|ওকে|আচ্ছা|হুম", 1.0),
        (r"nice|wow|sundor|darun|joss|beautiful|pretty|awesome|lovely|সুন্দর|দারুণ|দারুন|জোস|অসাধারণ", 1.2),
        (r"who\s+are\s+you|are\s+you\s+(?:a\s+)?(?:bot|robot)|apni\s+ke|আপনি\s+কে|ki\s+koren|কি\s+করেন", 1.6),
        (r"valo\s+achi|ভালো\s+আছি|i'?m\s+(?:fine|good)", 1.6),
    ],
    "product_inquiry": [
        (r"details?|bistarito|বিস্তারিত|ডিটেইলস?|ডিটেলস?", 2.0),
        (rf"material|fabric|kapor{_s}|কাপড়{_S}|ম্যাটেরিয়াল|ফেব্রিক", 1.6),
        (r"quality|কোয়ালিটি|কোয়ালিটি|মান\s+কেমন", 1.5),
        (r"original|authentic|orginal|অরিজিনাল|আসল", 1.4),
        (rf"size\s+chart|measurement|maap{_s}|মাপ{_S}|সাইজ\s+চার্ট|length|lomba|লম্বা|chest|বুক", 1.6),
        (rf"pics?|pictures?|photos?|chobi|sobi|video|real\s+pic|ছবি{_S}|ফটো|ভিডিও", 1.6),
        (r"dekhan|dekhao|dekhte\s+chai|show\s+me|দেখান|দেখাও|দেখতে\s+চাই|দেখাবেন", 1.6),
        (r"kemon|কেমন", 0.9),
        (r"ki\s+(?:diye|dia)\s+(?:toiri|banano)|কি\s+দিয়ে\s+তৈরি|what\s+(?:is\s+it\s+)?made\s+of", 1.8),
        (r"warranty|guarantee|ওয়ারেন্টি|গ্যারান্টি", 1.6),
        (
            r"tell\s+me\s+(?:more\s+)?about|more\s+(?:info|information|details)|info|information|jante\s+chai|জানতে\s+চাই",
            1.4,
        ),
        (
            r"which\s+(?:one|colou?rs?|sizes?)|ki\s+ki\s+(?:color|size|rong|design)|কি\s+কি\s+(?:কালার|সাইজ|রং|রঙ|ডিজাইন)|kon\s+kon",
            1.4,
        ),
        (r"eta\s+ki|ki\s+eta|what\s+is\s+(?:this|it)|এটা\s+কি|এটি\s+কি", 1.2),
        (r"collection|new\s+arrival|কালেকশন|নতুন\s+(?:কি|কালেকশন)", 1.2),
        (r"cotton|silk|linen|georgette|leather|chiffon|কটন|সিল্ক|লেদার|জর্জেট", 1.1),
        (r"fit\s+(?:hobe|korbe)|ফিট\s+হবে|wash|ধোয়া|rong\s+uthbe|রং\s+উঠবে", 1.4),
        # delivery coverage / COD policy questions ("do u deliver outside dhaka?", "COD hobe?")
        (
            r"do\s+(?:you|u)\s+deliver|delivery\s+(?:hobe|hoy|den|dey|koren)|home\s+delivery|"
            r"ডেলিভারি\s+(?:হবে|হয়|দেন|দেওয়া\s+হয়|করেন)|"
            r"(?:cod|cash\s+on\s+delivery|ক্যাশ\s+অন\s+ডেলিভারি)\s+(?:hobe|ache|hoy|available|হবে|আছে|হয়)",
            2.0,
        ),
        (r"(?:size|সাইজ)\s+(?:chart|চার্ট)", 1.6),
    ],
    "price_inquiry": [
        (rf"price{_s}|dam{_s}|pricing|rate|cost|মূল্য|দাম{_S}|প্রাইস|রেট", 2.0),
        (r"koto|কত", 1.0),
        (r"pp|p\.p|price\s+(?:plz|pls|please)|দাম\s+(?:বলেন|জানাবেন)", 2.2),
        (
            r"koto\s+taka|taka\s+koto|কত\s+টাকা|টাকা\s+কত|how\s+much|কত\s+পড়বে|koto\s+porbe|koto\s+hobe|কত\s+হবে",
            2.4,
        ),
        (r"taka|টাকা|৳|bdt", 0.6),
        (
            r"discount|offer|ছাড়|ডিসকাউন্ট|অফার|kom\s+(?:hobe|koren|rakhen|den|kore)|last\s+price|fixed\s+price|কম\s+হবে|কম\s+রাখা|lowest",
            1.8,
        ),
        (r"delivery\s+charge|shipping\s+(?:charge|cost|fee)|ডেলিভারি\s+চার্জ|courier\s+charge", 2.2),
        (r"charge|চার্জ", 1.0),
        (r"bkash|nagad|payment|advance|অগ্রিম|বিকাশ|নগদ|পেমেন্ট|অ্যাডভান্স", 0.8),
    ],
    "availability": [
        (r"available|availability|এভেইলেবল|অ্যাভেইলেবল|অ্যাভেলেবল", 2.2),
        (rf"stock{_s}|in\s+stock|out\s+of\s+stock|sold\s+out|স্টক{_S}", 2.2),
        (r"(?<!thik\s)(?<!kemon\s)(?<!sob\s)ache(?:\?|\s+ki)?|(?<!ঠিক\s)(?<!কেমন\s)আছে", 1.0),
        (r"ache\s*\?|ache\s+ki|ki\s+ache|আছে\s*\?|আছে\s+কি|কি\s+আছে", 1.1),
        (
            r"paoa\s+jabe|pawa\s+jabe|pabo\s+ki|পাওয়া\s+যাবে|পাবো\s+কি|do\s+you\s+have|have\s+you\s+got|is\s+(?:it|this|the\s+\w+)\s+available|do\s+you\s+sell",
            2.0,
        ),
        (
            r"restock|abar\s+(?:ashbe|asbe)|(?:ashbe|asbe)\s+abar|আবার\s+আসবে|কবে\s+আসবে|kobe\s+(?:ashbe|asbe)",
            1.8,
        ),
        (r"shesh|sesh|শেষ", 1.0),
        # "r kono color nai?" / "এই সাইজ নেই?" — asking whether an option is missing
        (
            rf"(?:color|colour|size|rong|design|model|stock){_s}\s+(?:nai|nei)|"
            rf"(?:কালার|রং|রঙ|সাইজ|ডিজাইন|মডেল|স্টক){_S}\s+(?:নাই|নেই)",
            2.0,
        ),
        # "সাইজ ৪২ হবে?" / "XL size hobe?" / "blue color pawa jabe?"
        (
            rf"(?:size|color|colour|rong|সাইজ|কালার|রং|রঙ){_S}\s*(?:[a-z0-9]{{1,4}}\s+)?"
            r"(?:hobe|milbe|pawa\s+jabe|হবে|মিলবে|পাওয়া\s+যাবে)\s*\?",
            2.0,
        ),
    ],
    "order_intent": [
        (rf"order{_s}|অর্ডার{_S}", 1.6),
        (
            r"order\s+(?:korbo|korte\s+chai|dibo|dite\s+chai|nibo|place|korchi|dilam)|place\s+(?:an\s+)?order|অর্ডার\s+(?:করব|করবো|করতে\s+চাই|দিব|দিবো|দিতে\s+চাই|দিলাম)",
            2.6,
        ),
        (r"nibo|nite\s+chai|nimu|nilam|নিব|নিবো|নেব|নেবো|নিতে\s+চাই|নিতে\s+চাচ্ছি|নিলাম", 2.2),
        (r"lagbe|লাগবে|dorkar|দরকার", 1.8),
        (
            r"kinbo|kinte\s+chai|কিনব|কিনবো|কিনতে\s+চাই|buy|purchase|add\s+to\s+cart|i'?ll\s+take|i\s+will\s+take|book\s+(?:koren|kore\s+(?:din|den)|one|it|this|that|now|for\s+me)|বুক\s+করুন|বুক\s+করে\s+দিন",
            2.2,
        ),
        (r"i\s+want|i\s+need|i'?d\s+like|want\s+to\s+order", 1.4),
        (
            r"pathiye\s+(?:din|den|diben)|send\s+(?:it|me\s+(?:one|two|this|the))|ship\s+it|পাঠিয়ে\s+দিন|পাঠিয়ে\s+দেন",
            2.0,
        ),
        # "আমার জন্য দুটি রেখে দিন" / "ekta rekhe den" / "hold one for me" — reserve = buy intent
        (
            r"rekhe\s+(?:din|den|diben|dio)|রেখে\s+(?:দিন|দেন|দিবেন|দেবেন|দিও)|hold\s+(?:it|one|two|this|that)|reserve",
            2.0,
        ),
        (r"pathan|pathaben|পাঠান|পাঠাবেন", 1.0),
        (r"cod|cash\s+on\s+delivery|ক্যাশ\s+অন\s+ডেলিভারি", 0.8),
    ],
    "provide_phone": [
        (r"(?:my|amar|আমার)\s+(?:phone|mobile|number|contact|ফোন|মোবাইল|নাম্বার|নম্বর)", 2.0),
        (r"phone|mobile|number|contact|ফোন|মোবাইল|নাম্বার|নম্বর|ph|mob", 0.8),
    ],
    "provide_address": [
        (rf"address|thikana{_s}|ঠিকানা{_S}", 1.6),
        (r"(?:my|amar|আমার)\s+(?:delivery\s+)?(?:address|thikana|ঠিকানা)", 2.2),
        (rf"basha{_s}|bari{_s}|বাসা{_S}|বাড়ি{_S}", 0.8),
    ],
    "confirm_order": [
        (r"confirm|confirmed|কনফার্ম|নিশ্চিত", 2.4),
        (
            r"(?:order\s+)?confirm\s+(?:koren|korun|kore\s+(?:den|din|dilam)|korlam|korchi|korte\s+chai)|কনফার্ম\s+(?:করুন|করেন|করে\s+দিন|করলাম)|go\s+ahead|proceed",
            2.8,
        ),
        (r"hae|ha|yes|yep|yeah|ji|জি|জ্বি|হ্যাঁ|হ্যা|হুম", 1.0),
        (r"thik\s+ache|ঠিক\s+আছে|okay|ok|done|sure|alright|ওকে|ডান", 0.8),
        (r"(?:sob|all)\s+(?:thik|ok|correct)|সব\s+ঠিক|correct|সঠিক|right", 1.2),
    ],
    "cancel_order": [
        (r"cancel|batil|বাতিল|ক্যানসেল|ক্যান্সেল", 2.8),
        (
            r"(?:lagbe|nibo|kinbo|chai|korbo|dorkar|nebo)\s+na|(?:লাগবে|নিব|নিবো|নেব|চাই|কিনব|দরকার|করব)\s+না|na\s+(?:lagbe|nibo)",
            2.6,
        ),
        (
            r"don'?t\s+want|do\s+not\s+want|no\s+longer\s+(?:need|want)|changed\s+my\s+mind|not\s+interested",
            2.6,
        ),
        (r"(?:order\s+)?(?:ta\s+)?(?:baad|bad)\s+(?:den|dao|din|diben)|বাদ\s+(?:দিন|দেন|দাও)", 2.6),
        (r"mind\s+change|মত\s+পরিবর্তন|ইচ্ছা\s+নেই", 1.6),
    ],
    "order_status": [
        (
            r"(?:order|parcel|product|jinish|পার্সেল|অর্ডার|প্রোডাক্ট|জিনিস)\s*(?:ta|টা|টি)?\s*(?:kothay|koi|কোথায়|কই)",
            3.0,
        ),
        (r"kothay|কোথায়|koi|কই", 1.4),
        (
            r"kobe\s+(?:pabo|paben|deliver|delivery|pathaben|dibe|diben|pouchabe)|কবে\s+(?:পাব|পাবো|পাঠাবেন|ডেলিভারি|দিবেন)|when\s+will\s+(?:i|it|my)",
            2.4,
        ),
        (
            r"track|tracking|ট্র্যাকিং|ট্র্যাক|consignment|status|স্ট্যাটাস|where\s+is\s+my|shipped|dispatched|courier\s+e\s+(?:diyechen|disen|dice)|কুরিয়ারে\s+দিয়েছেন",
            2.4,
        ),
        (
            r"ekhono\s+(?:paini|pai\s+nai|asheni|ashe\s+nai)|এখনো\s+(?:পাইনি|পাই\s+নাই|আসেনি)|still\s+(?:not\s+)?(?:received|waiting)|not\s+(?:yet\s+)?received|haven'?t\s+(?:yet\s+)?received|didn'?t\s+(?:get|receive)",
            2.2,
        ),
        # "hasn't arrived" / "still not delivered" / "not come yet"
        (
            r"(?:hasn'?t|has\s+not|haven'?t|have\s+not|didn'?t|did\s+not|still\s+not|not\s+yet)\s+"
            r"(?:yet\s+)?(?:arrived|arrive|come|came|reached|been\s+delivered|delivered|shipped)",
            2.2,
        ),
        # "kono khobor nai" / "any update on my order?" / "কোনো খবর পাইনি" — chasing news of an order
        (
            r"(?:kono\s+)?(?:khobor|update)\s+(?:nai|paini|pai\s+nai|pacchi\s+na)|"
            r"(?:কোনো\s+|কোন\s+)?(?:খবর|আপডেট)\s+(?:নাই|নেই|পাইনি|পাচ্ছি\s+না)|"
            r"(?:any|no)\s+(?:update|news)|update\s+(?:on|about|of)\s+(?:my|the)\s+(?:order|parcel|delivery)",
            2.4,
        ),
        # past (perfect) orders: "order korsilam", "অর্ডার করেছিলাম", "I ordered ... ago", "it's been 5 days"
        (
            r"order\s+(?:korsilam|korechilam|korchilam|diyechilam|disilam|dichilam)|"
            r"অর্ডার\s+(?:করেছিলাম|দিয়েছিলাম|করছিলাম|করলাম)|i\s+(?:ordered|placed\s+(?:an?\s+|my\s+)?order)|"
            r"it'?s\s+been\s+\d+\s+(?:days?|weeks?)|\d+\s+din\s+(?:hoye\s+gelo|hoye\s+geche|holo)|\d+\s+দিন\s+(?:হয়ে\s+গেল|হলো)",
            1.6,
        ),
        (r"koto\s+din|কত\s+দিন|how\s+(?:many\s+days|long)", 1.0),
        (
            r"(?:ashlo|aslo|elo|pouchalo|pouchay\s+nai)\s+na|(?:আসলো|এলো|পৌঁছালো)\s+না|পৌঁছায়নি|"
            r"(?:product|parcel|jinish|order|hate)\s*(?:ta|ti)?\s+(?:pai\s*nai|paini|pailam\s+na)|"
            r"(?:হাতে|পণ্য|প্রোডাক্ট|পার্সেল|জিনিস)\S*\s+(?:পাইনি|পাই\s+নাই|পাইনাই|পেলাম\s+না)",
            2.2,
        ),
        (r"\d+\s+(?:week|weeks|saptaho|soptaho|সপ্তাহ)\s+(?:hoye\s+gelo|hoye\s+geche|holo|হয়ে\s+গেল|হলো)", 1.6),
        (r"parcel|পার্সেল|courier|কুরিয়ার", 0.8),
    ],
    "complaint": [
        (r"complain|complaint|ovijog|অভিযোগ", 2.6),
        (
            r"bad|worst|poor|terrible|horrible|awful|faltu|baje|kharap|bekar|jaghonno|ফালতু|বাজে|খারাপ|বেকার|জঘন্য",
            1.4,
        ),
        (
            r"damaged|damage|broken|torn|defective|noshto|chera|chhera|vanga|bhanga|ফাটা|নষ্ট|ছেঁড়া|ছেড়া|ভাঙা|ভাঙ্গা|ডিফেক্ট",
            2.4,
        ),
        (
            r"wrong\s+(?:product|item|size|colou?r)|(?:vul|bhul)\s+(?:product|jinish|size|color)|ভুল\s+(?:প্রোডাক্ট|জিনিস|সাইজ|কালার)|different\s+(?:product|colou?r|item)|onno\s+(?:product|jinish)|mile\s*na|milena|mileni|মিলেনি|মিলে\s+নি|মিলছে\s+না|আলাদা",
            2.4,
        ),
        (
            r"fake|fraud|scam|cheat|cheated|batpar|dhoka|vua|bhua|protarona|ভুয়া|প্রতারণা|প্রতারক|ধোকা|বাটপার|ঠকানো|ঠকিয়েছেন",
            2.6,
        ),
        (
            r"refund|return|ferot|রিফান্ড|ফেরত|রিটার্ন|exchange|change\s+kore\s+(?:den|din)|বদলে\s+দিন|এক্সচেঞ্জ",
            2.2,
        ),
        (r"late|delay|deri|দেরি|দেরী", 1.2),
        (r"disappointed|not\s+happy|unhappy|hotash|birokto|হতাশ|বিরক্ত|rag\s+lag|রাগ", 1.6),
        (
            r"(?:reply|answer|uttor)\s+(?:den|din|dichen|diben|dey)\s+na|no\s+(?:reply|response)|not\s+replying|"
            r"(?:রিপ্লাই|উত্তর)\s+(?:দেন|দিচ্ছেন|দিবেন|দেয়)\s+না",
            2.2,
        ),
    ],
    "human_handoff": [
        (
            r"human|real\s+person|agent|representative|customer\s+(?:care|service|support)|manager|owner|admin|moderator|manush",
            2.6,
        ),
        # Bengali nouns take case suffixes ("এডমিনকে দেন", "মানুষের সাথে") — the suffix group is required.
        (rf"(?:মানুষ|এজেন্ট|এডমিন|অ্যাডমিন|ম্যানেজার|প্রতিনিধি|মালিক){_S}|কাস্টমার\s+কেয়ার", 2.6),
        (
            r"call\s+(?:me|den|din|dite|korun|koren|diben)|phone\s+(?:den|din|koren|korun|diben)|কল\s+(?:দিন|দেন|করুন|করেন|দিবেন)|ফোন\s+(?:দিন|দেন|করুন|করেন|দিবেন)",
            2.6,
        ),
        (r"talk\s+to|speak\s+(?:to|with)|kotha\s+bolte\s+chai|kotha\s+bolbo|কথা\s+বলতে\s+চাই|কথা\s+বলব", 2.4),
        (r"(?:bot|robot)\s+(?:na|noy)|not\s+(?:a\s+)?bot|stop\s+bot|বট\s+না|বটের\s+সাথে\s+না", 2.2),
        (r"apnar\s+number\s+(?:den|din|diben)|আপনার\s+নাম্বার\s+(?:দিন|দেন)|your\s+number", 2.0),
    ],
}
_NEGATED_ORDER_RE = re.compile(
    nfc(
        _LB
        + r"(?:(?:lagbe|nibo|kinbo|korbo|dorkar|nebo|chai)\s+na|(?:লাগবে|নিব|নিবো|নেব|কিনব|দরকার|করব|চাই)\s+না|don'?t\s+want|do\s+not\s+want)"
        + _RB
    ),
    re.IGNORECASE,
)
# "if I buy 3", "3 ta nile", "দুইটা নিলে" — a hypothetical purchase is a question, not an order.
_CONDITIONAL_PURCHASE_RE = re.compile(
    nfc(_LB + r"(?:if\s+i\s+(?:buy|take|order|get)|nile|kinle|order\s+korle|নিলে|কিনলে|অর্ডার\s+করলে)" + _RB),
    re.IGNORECASE,
)
_YES_RE = re.compile(
    nfc(
        _LB
        + r"(?:hae|ha|yes|yep|yeah|ji|ok|okay|thik\s+ache|sure|done|confirm|জি|জ্বি|হ্যাঁ|হ্যা|ঠিক\s+আছে|ওকে|হুম)"
        + _RB
    ),
    re.IGNORECASE,
)
_NO_RE = re.compile(nfc(_LB + r"(?:na|no|nah|nope|না|নাহ)" + _RB), re.IGNORECASE)


def _compile() -> dict[str, list[tuple[re.Pattern[str], float, str]]]:
    out: dict[str, list[tuple[re.Pattern[str], float, str]]] = {}
    for intent, pats in PATTERNS.items():
        out[intent] = [(re.compile(nfc(_LB + "(?:" + p + ")" + _RB), re.IGNORECASE), w, p) for p, w in pats]
    return out


_COMPILED = _compile()


@dataclass(slots=True)
class IntentResult:
    intent: str
    confidence: float
    scores: dict[str, float]
    alternatives: list[tuple[str, float]]
    evidence: dict[str, list[str]] = field(default_factory=dict)


def _context_get(context: dict[str, Any] | None, *keys: str) -> Any:
    if not context:
        return None
    for k in keys:
        v = context.get(k)
        if v not in (None, ""):
            return v
    return None


def calibrate(top: float, second: float) -> float:
    """Map (top score, runner-up score) → confidence in [0.05, 0.99].

    Evidence strength saturates (1 - e^(-s/1.6)); the margin over the runner-up scales it. A clean
    single strong cue (~2.5, no competitor) lands ≈0.85; a 2-vs-2 tie ≈0.5.
    """
    if top <= 0:
        return 0.05
    strength = 1.0 - math.exp(-top / 1.6)
    margin = max(0.0, (top - second) / top)
    conf = 0.3 + 0.69 * strength * (0.45 + 0.55 * margin)
    return round(min(0.99, max(0.05, conf)), 3)


def classify(
    text: NormalizedText,
    entities: Entities,
    sentiment: SentimentResult | None = None,
    context: dict[str, Any] | None = None,
    *,
    min_score: float = 1.0,
) -> IntentResult:
    norm = text.normalized
    scores: dict[str, float] = dict.fromkeys(INTENTS, 0.0)
    evidence: dict[str, list[str]] = {}

    for intent, pats in _COMPILED.items():
        for rx, weight, _raw in pats:
            m = rx.search(norm)
            if m:
                scores[intent] += weight
                evidence.setdefault(intent, []).append(m.group(0))

    # ---- entity features ---------------------------------------------------------------------
    if entities.phone:
        scores["provide_phone"] += 3.0
        evidence.setdefault("provide_phone", []).append("entity:phone")
    if entities.address:
        scores["provide_address"] += 3.0 + (0.5 if entities.phone else 0.0)
        evidence.setdefault("provide_address", []).append("entity:address")
    elif entities.district or entities.division:
        scores["provide_address"] += 0.8
    if entities.product_codes:
        scores["product_inquiry"] += 0.9
    if entities.quantity:
        scores["order_intent"] += 0.8

    # ---- negation: "lagbe na" / "nibo na" is a cancellation, not an order ---------------------
    if _NEGATED_ORDER_RE.search(norm):
        scores["order_intent"] *= 0.25
        scores["availability"] *= 0.6

    if _CONDITIONAL_PURCHASE_RE.search(norm):
        scores["order_intent"] *= 0.5

    # ---- sentiment ---------------------------------------------------------------------------
    if sentiment is not None and sentiment.score < -0.3:
        scores["complaint"] += min(2.0, -sentiment.score * 1.8)
        scores["smalltalk"] *= 0.5

    # ---- conversation context ----------------------------------------------------------------
    awaiting = str(_context_get(context, "awaiting", "expecting") or "").lower()
    previous = str(_context_get(context, "previous_intent", "last_intent") or "").lower()
    yes = bool(_YES_RE.search(norm))
    no = bool(_NO_RE.search(norm))
    if entities.phone and (
        awaiting == "phone" or previous in ("order_intent", "provide_address", "confirm_order")
    ):
        scores["provide_phone"] += 1.5
    if (entities.address or entities.district) and (
        awaiting == "address" or previous in ("order_intent", "provide_phone")
    ):
        scores["provide_address"] += 2.0 if awaiting == "address" else 1.0
    if awaiting in ("confirmation", "confirm", "confirm_order"):
        if yes and not no:
            scores["confirm_order"] += 2.5
        elif no:
            scores["cancel_order"] += 2.5
    elif previous in ("order_intent", "provide_phone", "provide_address") and yes and not no:
        scores["confirm_order"] += 1.0
    if awaiting in ("quantity", "size", "color", "colour") and (
        entities.quantity or entities.size or entities.color
    ):
        scores["order_intent"] += 1.5

    # ---- one-shot order: "#A12 lal XL 2 ta lagbe, 01712345678, Mirpur" — ordering is the act, the
    # phone/address are slots (still returned as entities). Needs explicit order wording.
    if (
        (entities.phone or entities.address)
        and scores["order_intent"] >= 1.5
        and (entities.product_codes or entities.quantity or entities.size or entities.color)
        and awaiting not in ("phone", "address")
    ):
        contact = max(scores["provide_phone"], scores["provide_address"])
        if contact >= scores["order_intent"]:
            scores["order_intent"] = contact + 0.5
            evidence.setdefault("order_intent", []).append("one_shot_order")

    # ---- social damping: "salam vai, amar order cancel koren" is a cancellation ----------------
    substantive = max(v for k, v in scores.items() if k not in _SOCIAL and k != "unknown")
    if substantive >= 1.5:
        for k in _SOCIAL:
            scores[k] *= 0.4

    ranked = sorted(((k, round(v, 3)) for k, v in scores.items() if k != "unknown"), key=lambda kv: -kv[1])
    top_intent, top = ranked[0]
    second = ranked[1][1] if len(ranked) > 1 else 0.0
    if top < min_score:
        conf = round(max(0.3, 0.9 - top * 0.4), 3)
        return IntentResult("unknown", conf, scores, ranked[:3], evidence)
    return IntentResult(top_intent, calibrate(top, second), scores, ranked[:3], evidence)


def pattern_counts() -> dict[str, int]:
    return {intent: len(p) for intent, p in PATTERNS.items()}
