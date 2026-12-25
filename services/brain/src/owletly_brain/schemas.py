"""Request / response models for the HTTP API (contract §9). JSON is snake_case.

Fields beyond the contract are *additive* (clients that only know the contract ignore them):
``/v1/understand`` adds ``sentiment_score``, ``language_confidence``, ``alternatives`` and
``entities.division``; ``/v1/reply`` adds ``language``, ``model``, ``fallback_reason``,
``guardrail_violations``, ``variant``, ``variant_fallback_reason`` and accepts optional ``message`` / ``mode`` /
``workspace_id`` / ``variant``; ``/v1/embed`` accepts
``input_type``; ``/v1/voice/script`` adds ``language`` and ``xml_lang``.
"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field

Language = Literal["bn", "en", "banglish", "mixed"]
Intent = Literal[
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
]
SentimentLabel = Literal["positive", "neutral", "negative"]


class _In(BaseModel):
    model_config = ConfigDict(extra="ignore")


# ---------------------------------------------------------------------------- understand -------
class UnderstandRequest(_In):
    text: str = Field(..., min_length=1, description="Customer message (Bengali, English, Banglish or mixed)")
    locale_hint: str | None = Field(None, max_length=32, description="e.g. bn-BD, en, bn-Latn")
    context: dict[str, Any] | None = Field(
        None,
        description="Conversation state: previous_intent, awaiting (phone|address|confirmation|quantity|size|color), language",
    )


class EntitiesOut(BaseModel):
    phone: str | None = None
    address: str | None = None
    district: str | None = None
    division: str | None = None
    product_codes: list[str] = Field(default_factory=list)
    quantity: int | None = None
    size: str | None = None
    color: str | None = None


class IntentScore(BaseModel):
    intent: Intent
    score: float


class UnderstandResponse(BaseModel):
    language: Language
    normalized_text: str
    intent: Intent
    confidence: float
    entities: EntitiesOut
    sentiment: SentimentLabel
    sentiment_score: float
    language_confidence: float
    alternatives: list[IntentScore]


# --------------------------------------------------------------------------------- reply -------
class Persona(_In):
    model_config = ConfigDict(extra="allow")
    name: str | None = Field(None, max_length=80)
    shop_name: str | None = Field(None, max_length=120)
    honorific: str | None = Field(None, max_length=40, description="e.g. apu, bhaiya, Sir; 'none' disables")
    tone: str | None = Field(None, max_length=40)


class ReplyRequest(_In):
    intent: Intent
    language: Language
    facts: dict[str, Any] = Field(default_factory=dict)
    persona: Persona | None = None
    message: str | None = Field(
        None, description="The customer's message being answered (optional, untrusted)"
    )
    mode: Literal["auto", "template", "llm"] = "auto"
    workspace_id: str | None = Field(
        None,
        max_length=64,
        pattern=r"^[A-Za-z0-9._:-]+$",
        description="The workspace (tenant) the reply is for: keys its daily LLM budget (opaque id, no PII)",
    )
    variant: Literal["base", "own"] = Field(
        "base",
        description="Which model phrases it: base (the configured chain) or own (Owletly's own model, closer flag "
        "closer.llm_variant; used only while the adapter gate is open, else the base answers)",
    )


class ReplyResponse(BaseModel):
    text: str
    provider: str
    language: str
    model: str | None = None
    fallback_reason: str | None = None
    guardrail_violations: list[str] = Field(default_factory=list)
    # the variant that phrased it: own only when Owletly's own model wrote the text, else base (the base chain or the
    # templates); when own was asked for and did not phrase it, why: own_model_not_served | own_model_gate_closed |
    # own_model_failed (it was asked and did not answer, or its answer was refused: fallback_reason says how) |
    # template_path (the routing answered with the template and no model was asked: template mode, a fast-path intent
    # or a language the model does not phrase; outside the A/B, the same text under either variant)
    variant: str = "base"
    variant_fallback_reason: str | None = None


# --------------------------------------------------------------------------------- embed -------
class EmbedRequest(_In):
    texts: list[str] = Field(..., min_length=1)
    input_type: Literal["query", "passage"] = "query"


class EmbedResponse(BaseModel):
    model: str
    dim: int
    vectors: list[list[float]]


# --------------------------------------------------------------------------------- voice -------
class VoiceOrderItem(_In):
    model_config = ConfigDict(extra="allow")
    name: str | None = None
    product_name: str | None = None
    quantity: int | None = Field(None, ge=0, le=100_000)
    size: str | None = None
    color: str | None = None
    unit_price_minor: int | None = None


class VoiceOrder(_In):
    model_config = ConfigDict(extra="allow")
    order_number: str | None = None
    customer_name: str | None = None
    customer_phone: str | None = None
    shop_name: str | None = None
    items: list[VoiceOrderItem] = Field(default_factory=list)
    total_minor: int | None = None
    cod_amount_minor: int | None = None
    delivery_charge_minor: int | None = None
    currency: str | None = Field(None, min_length=3, max_length=3)
    payment_method: str | None = None
    address: str | dict[str, Any] | None = None
    support_phone: str | None = None
    greeting: str | None = None


class VoiceScriptRequest(_In):
    order: VoiceOrder
    language: Language = "bn"


class VoiceTurnOut(BaseModel):
    id: str
    kind: Literal["say", "ask", "end"]
    text: str
    ssml: str
    expect: dict[str, Any] | None = None
    next: dict[str, str] = Field(default_factory=dict)
    reprompt: str | None = None
    outcome: str | None = None


class VoiceScriptResponse(BaseModel):
    turns: list[VoiceTurnOut]
    ssml: str
    language: str
    xml_lang: str


# ----------------------------------------------------------------------------- stt / tts -------
class STTJsonRequest(_In):
    audio_base64: str
    content_type: str = "audio/ogg"
    language: str = "bn"


class STTResponse(BaseModel):
    text: str
    language: str
    confidence: float | None = None
    provider: str


class TTSRequest(_In):
    text: str | None = None
    ssml: str | None = None
    language: str = "bn"
    voice: str | None = None


# ------------------------------------------------------------------------------- listing ------
ListingChannel = Literal[
    "shopify", "woocommerce", "daraz", "amazon", "meta_catalog", "google_merchant", "whop"
]
ListingLanguage = Literal["en", "bn"]


class ListingVariantIn(_In):
    label: str | None = Field(None, max_length=200)
    attributes: dict[str, str] = Field(default_factory=dict)


class ListingProductIn(_In):
    name: str = Field(..., min_length=1, max_length=300)
    name_bn: str | None = Field(None, max_length=300)
    description: str | None = Field(None, max_length=20000)
    sku: str | None = Field(None, max_length=100)
    brand: str | None = Field(None, max_length=120)
    category: str | None = Field(None, max_length=200)
    attributes: dict[str, str] = Field(default_factory=dict)
    variants: list[ListingVariantIn] = Field(default_factory=list, max_length=200)


class ListingWriteRequest(_In):
    product: ListingProductIn
    channels: list[ListingChannel] = Field(..., min_length=1, max_length=10)
    languages: list[ListingLanguage] = Field(default_factory=lambda: ["en"], min_length=1, max_length=2)
    mode: Literal["auto", "template", "llm"] = "auto"
    tone: Literal["neutral", "friendly", "premium"] | None = None
    workspace_id: str | None = Field(None, max_length=64, pattern=r"^[A-Za-z0-9._:-]+$")


class ListingDraftOut(BaseModel):
    channel: str
    language: str
    title: str
    bullets: list[str]
    description: str
    category_hint: str = ""
    attributes: dict[str, str] = Field(default_factory=dict)
    warnings: list[str] = Field(default_factory=list)


class ListingWriteResponse(BaseModel):
    drafts: list[ListingDraftOut]
    provider: str
    model: str | None = None
    fallback_reason: str | None = None
    guardrail_violations: list[str] = Field(default_factory=list)
