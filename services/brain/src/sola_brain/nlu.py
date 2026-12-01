"""The deterministic NLU pipeline behind ``POST /v1/understand``.

normalize → language → entities → sentiment → intent. Pure functions, no I/O, no global state
beyond compiled regexes — safe to call from any thread.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

from .entities import Entities, extract_entities
from .intents import IntentResult, classify
from .lang import LanguageResult, detect_language
from .normalize import NormalizedText, normalize
from .sentiment import SentimentResult, analyze_sentiment


@dataclass(slots=True)
class Understanding:
    text: NormalizedText
    language: LanguageResult
    entities: Entities
    sentiment: SentimentResult
    intent: IntentResult


def understand(
    text: str,
    *,
    locale_hint: str | None = None,
    context: dict[str, Any] | None = None,
    default_language: str = "banglish",
    mixed_minority_share: float = 0.2,
    intent_min_score: float = 1.0,
) -> Understanding:
    norm = normalize(text)
    ctx_lang = None
    if context:
        raw = context.get("language")
        ctx_lang = raw if isinstance(raw, str) else None
    language = detect_language(
        norm,
        locale_hint=locale_hint,
        context_language=ctx_lang,
        default_language=default_language,
        mixed_minority_share=mixed_minority_share,
    )
    entities = extract_entities(norm)
    sentiment = analyze_sentiment(norm)
    intent = classify(norm, entities, sentiment, context, min_score=intent_min_score)
    return Understanding(norm, language, entities, sentiment, intent)
