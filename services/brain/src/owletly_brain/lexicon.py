"""Curated lexicons for Bengali, Banglish (romanised Bengali) and English chat in Bangladeshi f-commerce.

Sources: hand-curated from the way BD customers actually write on Messenger / Instagram / WhatsApp
(standard colloquial + common Dhaka dialect forms such as ``nimu``/``dimu``). Every list here is
data, not logic — extend freely; ``tests/test_lang.py`` guards the minimum sizes.
"""

from __future__ import annotations

# ---------------------------------------------------------------------------------------------
# Banglish tokens → evidence weight for language identification.
# 1.0 = essentially never an English word; 0.5 = ambiguous with English / very short.
# Tokens are in *canonical* form (after ``SPELLING_VARIANTS`` has been applied).
# ---------------------------------------------------------------------------------------------
_STRONG = """
ami amar amake amra amader amio apni apnar apnake apnara apnader apnio tumi tomar tomake tumake
ora oder tara tader uni unar ei eita eta etar eitar oi oita ota otar oitar sei shei kono konta
keu kichu kisu kicchu sob shob ki koto koyta kemon kothay kobe keno kivabe kon kara kar
ache achhe achen nai chilo silo thakbe thakle thake hobe hoy hoise hoyeche hoyse hoye hocche hoche
hosse hoini hobena korbo korben koren korte kore korchi korsi korechi korlam korsilam korun kori
dibo diben den dao dite diye dichi disi dilam nibo niben nite nilam nibe nici nichi lagbe lagbo
laglo lage lagche pabo paben pai paini pailam pathan pathaben pathiye pathabo pathano bolen bolben
bolo bolchi bolsi bolchilam jante janaben janan janabo janai chai chaichi chaisi chacchi dekhan
dekhte dekhao dekhi dekhchi kinbo kinte kinlam jabe jacche jabo jai asbe ashbe aste ashen asen
ashe esheche bhai bhaiya apu apa bhabi dada didi mama khala
taka valo kharap baje faltu sundor joss onek khub ekdom beshi besi kom
ekta ekti duita duto duti tinta tinti charta charti pachta pachti choyta
ji hae accha thik kintu tahole tahle karon jodi ekhon ekhono ajke aj kalke porshu
jinish jinis kapor rong maap dhonnobad shukriya salam
lal kalo sada sobuj holud golapi komola beguni kheyeri meroon
porbo porte deya neya dewa newa parben parbo parbe pari bujhi bujhlam bujhte rakhen rakhte rakhbo
ekhane okhane shekhane dorkar proyojon ferot batil thikana naam kotha sathe shathe jonno
theke moto mone dekhechi ta ti gulo gula shudhu sudhu abar arekta onno onnota
hoilo holo hole hobena parlam parina pacchi pacchina dekhlam shuni shunen
nimu dimu korum kinmu jamu khamu
"""

_WEAK = """
na ha ar o e se ke to tar dam mal din por age kal nil pore mash bad bari basa mane bole
"""

BANGLISH_LEXICON: dict[str, float] = {}
for _tok in _STRONG.split():
    BANGLISH_LEXICON[_tok] = 1.0
for _tok in _WEAK.split():
    BANGLISH_LEXICON.setdefault(_tok, 0.5)

# English function words: evidence that a Latin-script message is English rather than Banglish.
# Commerce nouns (order, price, delivery, size, …) are deliberately absent — Banglish uses them too.
ENGLISH_FUNCTION_WORDS: dict[str, float] = dict.fromkeys(
    """
the is are was were be been being am i you he she it we they my your our their me him her us them
this that these those what which who whom whose how when where why do does did done have has had
can could will would should shall may might must please want need get got give tell know of in on
at for with from by about and or but not no yes if then than there here much many more any some
all just also very still yet an it's i'm i'll don't can't won't didn't isn't doesn't would've
""".split(),
    1.0,
)
for _w in ("to", "so", "a"):
    ENGLISH_FUNCTION_WORDS[_w] = 0.5

# ---------------------------------------------------------------------------------------------
# Spelling variants → canonical token. Applied per token after lowercasing and elongation
# reduction ("koooto" → "koto"). Keep keys lowercase ASCII.
# ---------------------------------------------------------------------------------------------
_VARIANT_GROUPS: dict[str, str] = {
    "koto": "kto kotto ktoo kot",
    "taka": "tk tka takah",
    "dam": "daam dham",
    "price": "prize pris prise prc",
    "lagbe": "lgbe lagba lagbey lagby lagbee",
    "bhai": "vai vaii bhaii",
    "bhaiya": "vaiya bhaia vaia vaiyya bhaiyya vaiyaa bhaiyaa",
    "apu": "afu appu aapu apuu",
    "ache": "ase asey aache achey",
    "achen": "asen achhen",
    "nai": "nei naai nay",
    "kemon": "kmn kamon kemn",
    "kothay": "kothai kothae kotay kuthay kothy",
    "kobe": "kbe kobey",
    "kivabe": "kibhabe kivhabe kibabe kivabay",
    "delivery": "deliveri delivary delivry dlvry delevary delevery dilivery delivari delivery",
    "charge": "charj charg chrg charze",
    "order": "ordar odar ordr oderr",
    "please": "plz pls plss plij pleas plese plzz",
    "thanks": "thx thnx tnx thanku thanq thnks tnq tnx thankss",
    "hello": "hlw hlo helo hellow hallo hellw",
    "salam": "slm salaam assalamualaikum asalamualaikum assalamu aslamualikum assalamualikum asslamualaikum salamualaikum assalamualaykum",
    "valo": "bhalo vhalo",
    "cancel": "cencel cansel cancle cnsl cancell cancl kansel",
    "confirm": "confarm cnfrm confrm confurm comfirm konfirm",
    "available": "availble avaiable avilable availabe abailable avlbl avail available",
    "address": "adress addres addr adres addrss adrs",
    "number": "nmbr nambar nombor nmber numbr nambor",
    "parcel": "percel parsel porcel",
    "pathan": "patan pathaen",
    "dibo": "debo dbo",
    "nibo": "nebo nbo",
    "korbo": "krbo",
    "koren": "kren",
    "chai": "cai chaai",
    "ekta": "akta",
    "dhonnobad": "dhonyobad dhonnyobad donnobad dhonnobaad dhanyabad dhonnobaad",
    "ji": "jee jii jhi",
    "hae": "hya hea haa hn",
    "accha": "acha achha assa",
    "thik": "thk",
    "color": "colour kalar colur",
    "stock": "stok stk",
    "product": "prodact prduct prodct",
    "kapor": "kapar kaapor",
    "kharap": "kharab kharaap",
    "ekhono": "akhono ekhno ekhonu",
    "paini": "payni painai paaini",
    "pabo": "pbo",
    "jabe": "jbe",
    "hobe": "hbe hobee",
    "dorkar": "drkar darkar",
    "kinbo": "kinum",
    "apnar": "apner apnr",
    "amar": "amr",
    "thikana": "thikna",
}

SPELLING_VARIANTS: dict[str, str] = {}
for _canon, _variants in _VARIANT_GROUPS.items():
    for _v in _variants.split():
        if _v != _canon:
            SPELLING_VARIANTS[_v] = _canon

# Multi-word phrases canonicalised before tokenisation (lowercase, Latin).
PHRASE_CANON: tuple[tuple[str, str], ...] = (
    ("assalamu alaikum", "salam"),
    ("assalamu alaykum", "salam"),
    ("as salamu alaikum", "salam"),
    ("asalamu alaikum", "salam"),
    ("walaikum assalam", "salam"),
    ("wa alaikum assalam", "salam"),
    ("thank you", "thanks"),
    ("thank u", "thanks"),
    ("ty vai", "thanks bhai"),
)

# Extra vocabulary so that elongation repair ("goood" → "good") can recognise real words.
COMMON_ENGLISH_VOCAB: frozenset[str] = frozenset(
    """
good bad nice great awesome love like hate worst best fine okay ok cool wow beautiful pretty
order price delivery charge size color product available stock cancel confirm address number
phone mobile parcel courier tracking refund return damaged broken wrong fake fraud quality
dress shirt saree sari pant panjabi shoe shoes bag watch cream lipstick three piece kurti
hi hello hey bye thanks sorry help agent human manager please need want buy send done yes sure
""".split()
)

KNOWN_VOCAB: frozenset[str] = frozenset(
    set(BANGLISH_LEXICON)
    | set(ENGLISH_FUNCTION_WORDS)
    | set(SPELLING_VARIANTS.values())
    | COMMON_ENGLISH_VOCAB
)


def lexicon_sizes() -> dict[str, int]:
    return {
        "banglish_tokens": len(BANGLISH_LEXICON),
        "banglish_spelling_variants": len(SPELLING_VARIANTS),
        "english_function_words": len(ENGLISH_FUNCTION_WORDS),
    }
