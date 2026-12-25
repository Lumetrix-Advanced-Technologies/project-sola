"""Runtime configuration, read from environment variables.

All service variables are prefixed ``OWLETLY_`` (contract §3). The single exception is
``ANTHROPIC_API_KEY`` — the Anthropic SDK's standard variable, named explicitly by contract §9.
Every tunable lives here (contract §4 rule 4: no hard-coded operator knobs).

LLM backends (kb/runbooks/ai-models.md): the reply LLM is a *chain* of optional backends tried in
``OWLETLY_BRAIN_LLM_CHAIN`` order — a self-hosted OpenAI-compatible server (llama.cpp, Ollama, vLLM), cheap
APIs (Gemini, Groq, OpenRouter, DeepSeek) and Claude — with the deterministic templates always last. Each
backend is configured by ``OWLETLY_BRAIN_<ID>_*`` variables and is only part of the chain when its base URL
(self-hosted) or API key is set. :data:`BACKEND_PRESETS` holds the defaults and where they come from.
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Literal
from urllib.parse import urlsplit

Language = Literal["bn", "en", "banglish", "mixed"]
LANGUAGES: tuple[str, ...] = ("bn", "en", "banglish", "mixed")
SPEECH_PROVIDERS: tuple[str, ...] = ("none", "selfhosted", "simulator")  # OWLETLY_BRAIN_{TTS,STT}_PROVIDER


def _env(name: str, default: str) -> str:
    value = os.environ.get(name)
    return default if value is None or value.strip() == "" else value.strip()


def _env_int(name: str, default: int) -> int:
    raw = os.environ.get(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        return int(raw)
    except ValueError as exc:  # fail fast on misconfiguration
        raise ValueError(f"{name} must be an integer, got {raw!r}") from exc


def _env_float(name: str, default: float) -> float:
    raw = os.environ.get(name)
    if raw is None or raw.strip() == "":
        return default
    try:
        return float(raw)
    except ValueError as exc:
        raise ValueError(f"{name} must be a number, got {raw!r}") from exc


def _env_bool(name: str, default: bool) -> bool:
    raw = os.environ.get(name)
    if raw is None or raw.strip() == "":
        return default
    value = raw.strip().lower()
    if value in ("1", "true", "yes", "on"):
        return True
    if value in ("0", "false", "no", "off"):
        return False
    raise ValueError(f"{name} must be true or false, got {raw!r}")


# ===================================================================================== LLM backends =====
DATA_POLICIES = ("no_training", "may_train")
TIERS = ("free", "paid")
BACKEND_KINDS = ("openai", "anthropic")


@dataclass(frozen=True)
class BackendPreset:
    """Defaults for one backend id. Prices are USD per 1M tokens; ``source`` says where they were read."""

    id: str
    kind: str  # "openai" (OpenAI-compatible /chat/completions) | "anthropic" (Messages API via the SDK)
    base_url: str
    model: str
    timeout_s: float
    max_tokens: int
    extra_body: str  # JSON object merged into the request body
    price_in: float  # paid tier
    price_out: float
    data_policy: str  # what the provider may do with prompts on the default tier
    tier: str = "paid"  # default tier when the operator does not say
    free_data_policy: str = "may_train"  # data policy on the free tier (when the provider has one)
    daily_requests: int = 0  # default daily request cap on the free tier (0 = none)
    source: str = ""


# Defaults verified 2026-12-07 (kb/runbooks/ai-models.md §3 lists the pages). Prices and free-tier terms change:
# the operator overrides every value with OWLETLY_BRAIN_<ID>_* and checks the invoice monthly.
BACKEND_PRESETS: dict[str, BackendPreset] = {
    p.id: p
    for p in (
        BackendPreset(
            id="selfhosted",
            kind="openai",
            base_url="",  # required, e.g. http://llm:8080/v1 (deploy/ai/compose.ai.yml)
            model="owletly-local",  # llama.cpp --alias; Ollama/vLLM: the served model name
            timeout_s=20.0,
            max_tokens=320,
            # Qwen3-family templates think unless told not to; other servers ignore unknown template kwargs.
            extra_body='{"chat_template_kwargs": {"enable_thinking": false}}',
            price_in=0.0,
            price_out=0.0,
            data_policy="no_training",  # our own server: prompts never leave the VPS
            tier="paid",
            free_data_policy="no_training",
            source="self-hosted; no per-call cost (the VPS is a fixed cost)",
        ),
        # Owletly's own model (beta D5 M4, D-1693): the merged and quantised adapter on its own llama.cpp server
        # (deploy/ai/compose.ai.yml `llm-own`). Never a chain link: only a workspace whose closer flag
        # closer.llm_variant asks for it reaches it, and only while the adapter gate is open (owletly_brain.ownmodel).
        BackendPreset(
            id="selfhosted_own",
            kind="openai",
            base_url="",  # required, e.g. http://llm-own:8080/v1
            model="owletly-own",  # llm-own's --alias
            timeout_s=20.0,
            max_tokens=320,
            extra_body='{"chat_template_kwargs": {"enable_thinking": false}}',
            price_in=0.0,
            price_out=0.0,
            data_policy="no_training",
            tier="paid",
            free_data_policy="no_training",
            source="self-hosted (Owletly's own adapter); no per-call cost",
        ),
        BackendPreset(
            id="gemini",
            kind="openai",
            base_url="https://generativelanguage.googleapis.com/v1beta/openai",
            model="gemini-2.5-flash-lite",
            timeout_s=10.0,
            max_tokens=320,
            extra_body='{"reasoning_effort": "none"}',  # Gemini 2.5: thinking off (Gemini 3+ cannot turn it off)
            price_in=0.10,
            price_out=0.40,
            data_policy="no_training",  # paid tier: not used to improve Google's products
            tier="free",
            free_data_policy="may_train",  # free tier: "used to improve our products"
            source="aistudio.google.com/docs/pricing and /docs/openai, 2026-12-07",
        ),
        BackendPreset(
            id="groq",
            kind="openai",
            base_url="https://api.groq.com/openai/v1",
            model="openai/gpt-oss-20b",
            timeout_s=8.0,
            max_tokens=512,  # gpt-oss reasons before answering; reasoning tokens count toward max_tokens
            extra_body='{"reasoning_effort": "low"}',
            price_in=0.17,
            price_out=0.36,
            data_policy="no_training",  # no retention for inference by default; ZDR available
            tier="free",
            free_data_policy="no_training",
            daily_requests=1000,  # free plan: 1K requests/day, 200K tokens/day for this model
            source="console.groq.com/docs/models, /docs/rate-limits, /docs/your-data, 2026-12-07",
        ),
        BackendPreset(
            id="openrouter",
            kind="openai",
            base_url="https://openrouter.ai/api/v1",
            model="google/gemma-4-31b-it:free",
            timeout_s=12.0,
            max_tokens=320,
            extra_body="{}",
            price_in=0.20,  # the paid google/gemma-4-31b-it endpoint
            price_out=0.40,
            data_policy="may_train",  # routing default data_collection=allow; set provider.data_collection=deny
            tier="free",
            free_data_policy="may_train",  # the :free endpoints are served by providers' free tiers
            daily_requests=50,  # free models: 50/day without credits, 1000/day with >= 10 credits
            source="openrouter.ai/docs (limits, provider selection, data collection) and /api/v1/models, 2026-12-07",
        ),
        BackendPreset(
            id="deepseek",
            kind="openai",
            base_url="https://api.deepseek.com",
            model="deepseek-flash",
            timeout_s=12.0,
            max_tokens=320,
            extra_body='{"thinking": {"type": "disabled"}}',
            price_in=0.30,  # peak-hour cache-miss price (off-peak is half)
            price_out=1.20,
            data_policy="may_train",  # privacy policy: inputs may train models (opt-out on request); data in the PRC
            tier="paid",
            free_data_policy="may_train",
            source="api-docs.deepseek.com (pricing, quick start) and the DeepSeek privacy policy, 2026-12-07",
        ),
        BackendPreset(
            id="anthropic",
            kind="anthropic",
            base_url="https://api.anthropic.com",
            model="",  # OWLETLY_BRAIN_LLM_MODEL
            timeout_s=15.0,  # OWLETLY_BRAIN_LLM_TIMEOUT_S
            max_tokens=1024,  # budget reservation only; the request uses OWLETLY_BRAIN_LLM_MAX_TOKENS
            extra_body="{}",
            price_in=3.0,  # conservative placeholder: set OWLETLY_BRAIN_ANTHROPIC_PRICE_* from the price list
            price_out=15.0,
            data_policy="no_training",  # commercial API terms: no training on customer content
            tier="paid",
            source="placeholder prices; verify on the Anthropic price list before enabling",
        ),
    )
}
DEFAULT_TEMPLATE_INTENTS: tuple[str, ...] = (
    "greeting",
    "provide_phone",
    "provide_address",
    "confirm_order",
    "cancel_order",
    "order_status",
)
DEFAULT_CHAIN: tuple[str, ...] = ("selfhosted", "gemini", "groq", "openrouter", "deepseek", "anthropic")
# Self-hosted backends: present when their base URL is set, no API key needed, prompts never leave the VPS.
SELF_HOSTED: frozenset[str] = frozenset({"selfhosted", "selfhosted_own"})
# Variant backends are never links of OWLETLY_BRAIN_LLM_CHAIN: a request asks for them (ReplyRequest.variant).
OWN_BACKEND = "selfhosted_own"
VARIANT_BACKENDS: frozenset[str] = frozenset({OWN_BACKEND})


@dataclass(frozen=True)
class BackendSpec:
    """One configured LLM backend (a link of the provider chain)."""

    id: str
    kind: str
    base_url: str
    model: str
    timeout_s: float
    max_tokens: int
    temperature: float = 0.3
    extra_body: str = "{}"
    price_in_per_mtok: float = 0.0
    price_out_per_mtok: float = 0.0
    daily_requests: int = 0  # 0 = no cap of ours (the provider may still answer 429)
    data_policy: str = "no_training"
    tier: str = "paid"
    api_key: str | None = field(default=None, repr=False)

    @property
    def host(self) -> str:
        return urlsplit(self.base_url).netloc

    def extra(self) -> dict[str, object]:
        value = json.loads(self.extra_body or "{}")
        if not isinstance(value, dict):
            raise ValueError(f"OWLETLY_BRAIN_{self.id.upper()}_EXTRA_BODY must be a JSON object")
        return value

    def validate(self) -> None:
        prefix = f"OWLETLY_BRAIN_{self.id.upper()}_"
        if self.kind not in BACKEND_KINDS:
            raise ValueError(f"{prefix}: unknown backend kind {self.kind!r}")
        if self.kind == "openai":
            parts = urlsplit(self.base_url)
            if parts.scheme not in ("http", "https") or not parts.netloc:
                raise ValueError(f"{prefix}BASE_URL must be an http(s) URL, got {self.base_url!r}")
            if not self.model:
                raise ValueError(f"{prefix}MODEL must not be empty")
        if self.timeout_s <= 0:
            raise ValueError(f"{prefix}TIMEOUT_S must be > 0")
        if self.max_tokens < 16:
            raise ValueError(f"{prefix}MAX_TOKENS must be >= 16")
        if not 0.0 <= self.temperature <= 2.0:
            raise ValueError(f"{prefix}TEMPERATURE must be in [0, 2]")
        if self.price_in_per_mtok < 0 or self.price_out_per_mtok < 0 or self.daily_requests < 0:
            raise ValueError(f"{prefix}PRICE_* and DAILY_REQUESTS must be >= 0")
        if self.data_policy not in DATA_POLICIES:
            raise ValueError(f"{prefix}DATA_POLICY must be one of {DATA_POLICIES}")
        if self.tier not in TIERS:
            raise ValueError(f"{prefix}TIER must be one of {TIERS}")
        try:
            self.extra()
        except json.JSONDecodeError as exc:
            raise ValueError(f"{prefix}EXTRA_BODY must be valid JSON: {exc}") from exc


def _routes_without_training(extra_body: str) -> bool:
    """OpenRouter: ``provider.data_collection = "deny"`` or ``provider.zdr = true`` excludes training providers."""
    try:
        body = json.loads(extra_body or "{}")
    except json.JSONDecodeError:
        return False
    provider = body.get("provider") if isinstance(body, dict) else None
    if not isinstance(provider, dict):
        return False
    return provider.get("data_collection") == "deny" or provider.get("zdr") is True


def backend_from_env(backend_id: str, *, anthropic_api_key: str | None = None) -> BackendSpec | None:
    """The backend ``backend_id`` as configured by ``OWLETLY_BRAIN_<ID>_*``, or ``None`` when it is not set up
    (self-hosted: no base URL; APIs: no key)."""
    preset = BACKEND_PRESETS[backend_id]
    prefix = f"OWLETLY_BRAIN_{backend_id.upper()}_"
    if preset.kind == "anthropic":
        api_key = anthropic_api_key
        base_url = preset.base_url
        if not api_key:
            return None
    else:
        api_key = os.environ.get(prefix + "API_KEY") or None
        base_url = _env(prefix + "BASE_URL", preset.base_url).rstrip("/")
        if backend_id in SELF_HOSTED and not os.environ.get(prefix + "BASE_URL", "").strip():
            return None
        if backend_id not in SELF_HOSTED and not api_key:
            return None
    tier = _env(prefix + "TIER", preset.tier).lower()
    extra_body = _env(prefix + "EXTRA_BODY", preset.extra_body)
    if tier == "free":
        default_policy = preset.free_data_policy
        price_in = price_out = 0.0
        daily = preset.daily_requests
    else:
        default_policy = preset.data_policy
        price_in, price_out, daily = preset.price_in, preset.price_out, 0
    if backend_id == "openrouter" and _routes_without_training(extra_body):
        default_policy = "no_training"
    return BackendSpec(
        id=backend_id,
        kind=preset.kind,
        base_url=base_url,
        model=_env(prefix + "MODEL", preset.model)
        if preset.kind == "openai"
        else _env("OWLETLY_BRAIN_LLM_MODEL", "claude-sonnet-5-5"),
        timeout_s=_env_float(prefix + "TIMEOUT_S", preset.timeout_s)
        if preset.kind == "openai"
        else _env_float("OWLETLY_BRAIN_LLM_TIMEOUT_S", preset.timeout_s),
        max_tokens=_env_int(prefix + "MAX_TOKENS", preset.max_tokens),
        temperature=_env_float(prefix + "TEMPERATURE", 0.3),
        extra_body=extra_body,
        price_in_per_mtok=_env_float(prefix + "PRICE_IN_PER_MTOK", price_in),
        price_out_per_mtok=_env_float(prefix + "PRICE_OUT_PER_MTOK", price_out),
        daily_requests=_env_int(prefix + "DAILY_REQUESTS", daily),
        data_policy=_env(prefix + "DATA_POLICY", default_policy).lower(),
        tier=tier,
        api_key=api_key,
    )


def _intent_list(raw: str) -> tuple[str, ...]:
    if raw.strip().lower() == "none":
        return ()
    return tuple(dict.fromkeys(p.strip().lower() for p in raw.split(",") if p.strip()))


@dataclass(frozen=True)
class Settings:
    env: str = "dev"
    log_level: str = "INFO"
    host: str = "127.0.0.1"  # the Docker image sets OWLETLY_BRAIN_HOST=0.0.0.0
    port: int = 8090  # contract §3

    # --- LLM (Claude) -------------------------------------------------------------------------
    # auto = use Anthropic when ANTHROPIC_API_KEY is set and the SDK is installed; none = never.
    llm_provider: str = "auto"
    llm_model: str = "claude-sonnet-5-5"
    llm_max_tokens: int = 16000  # cap, not a target: adaptive thinking tokens count toward it
    llm_effort: str = "low"  # chat replies: low effort keeps latency down
    llm_timeout_s: float = 15.0
    llm_fallbacks: str = "default"  # server-side refusal fallback ("default" | "off")
    anthropic_api_key: str | None = field(default=None, repr=False)

    # --- LLM backend chain (kb/runbooks/ai-models.md) -------------------------------------------
    llm_chain: tuple[str, ...] = DEFAULT_CHAIN  # order in which configured backends are tried
    llm_backends: tuple[BackendSpec, ...] = ()  # configured backends (from_env fills it in chain order)
    llm_deadline_s: float = 12.0  # whole chain, per request; owletly-core's reply timeout must be longer
    # Budgets reset at local midnight (UTC offset below; Bangladesh is UTC+6 all year). 0 = no cap.
    llm_budget_global_usd_per_day: float = 1.0  # estimated spend on paid backends, all workspaces
    llm_budget_workspace_usd_per_day: float = 0.25
    llm_budget_global_tokens_per_day: int = 0
    llm_budget_workspace_tokens_per_day: int = 300_000  # every backend, self-hosted included (CPU is shared)
    llm_budget_utc_offset_h: float = 6.0
    llm_budget_state_path: str | None = None  # JSON file that keeps today's counters across restarts
    llm_breaker_failures: int = 3  # consecutive failures that open a backend's circuit
    llm_breaker_cooldown_s: float = 30.0  # first open period; doubles on each failed trial
    llm_breaker_max_cooldown_s: float = 900.0
    # Backends whose terms let them train on prompts are refused in prod unless this is true (alpha with
    # made-up data only, A-09). They are never used for platform data (the listing writer).
    llm_allow_may_train: bool = False
    # Intents always answered by the deterministic template, never by a model (ai.md §7.2 fast paths): the
    # template is already exact, and a CPU-served model would only add seconds and risk.
    llm_template_intents: tuple[str, ...] = DEFAULT_TEMPLATE_INTENTS
    # What a model sees to phrase a reply (reply.py): "facts" = the facts JSON and the safe draft; "draft" = the safe
    # draft only (the templates decide what is said, the model only how). Scorecard 2026-12-11 (D-1125).
    llm_reply_prompt: str = "draft"
    # Customer languages a model may phrase; the others get the template. Banglish stays on templates: Gemma 4 E2B either
    # copied the Banglish template or broke its grammar ("Apni bujhte perechi"), scorecard 2026-12-11 (D-1125).
    llm_languages: tuple[str, ...] = ("bn", "en", "mixed")

    # --- Deployment (reported in /v1/info → deployment; ops' System page, beta D4) ---------------
    # The server's AI profile (deploy/ai/profiles: vps-16gb, ...; compose passes OWLETLY_AI_PROFILE), "" = no model.
    ai_profile: str = ""
    # The committed scorecards (services/brain/scorecards; the image copies them to /opt/brain/scorecards).
    scorecards_dir: str | None = None
    # The committed speech evaluations (services/brain/speech-evals; the image copies them to /opt/brain/speech-evals):
    # in prod a self-hosted TTS or STT starts only on a passing run of it (speech_eval.serving_problems, BUG-1514).
    speech_evals_dir: str | None = None
    # Owletly's own model (beta D5 M4): OWLETLY_BRAIN_SELFHOSTED_OWN_* (None = not served). Used only for a request
    # with variant "own" and only while the committed scorecards open the adapter gate (owletly_brain.ownmodel).
    own_backend: BackendSpec | None = None
    # The SHA-256 of the merged GGUF llm-own serves: its pin line in deploy/ai/own-models.catalog, which fetch-model.sh
    # verified on disk. The adapter gate counts only scorecards of that exact file; "" keeps the gate closed.
    own_model_sha256: str = ""

    # --- Embeddings ----------------------------------------------------------------------------
    embed_provider: str = "hash"  # hash | e5 | auto
    embed_model: str = "intfloat/multilingual-e5-small"

    # --- Speech (beta A13 part 2, ADR-0032; providers/tts.py, providers/stt.py) -------------------
    # none | selfhosted (a speech server Owletly runs, OpenAI audio dialect) | simulator (tests; refused in prod)
    stt_provider: str = "none"
    tts_provider: str = "none"
    # the self-hosted servers: base URL (…/v1), model id, optional bearer key of that server, timeout
    tts_url: str = ""
    tts_model: str = ""
    tts_voice: str = ""
    tts_api_key: str | None = field(default=None, repr=False)
    tts_timeout_s: float = 20.0
    tts_languages: tuple[str, ...] = (
        "bn",
    )  # what the self-hosted voice speaks; others answer 501 (espeak-ng then)
    stt_url: str = ""
    stt_model: str = ""
    stt_api_key: str | None = field(default=None, repr=False)
    stt_timeout_s: float = 30.0

    # --- Behaviour knobs -----------------------------------------------------------------------
    default_language: str = "banglish"  # used when a message carries no letters at all
    intent_min_score: float = 1.0  # below this the intent is "unknown"
    mixed_minority_share: float = 0.2  # min share of the minority script to call a message "mixed"

    # --- Limits & security ---------------------------------------------------------------------
    api_key: str | None = field(default=None, repr=False)  # optional shared secret for /v1/*
    max_body_bytes: int = 1_048_576
    max_audio_body_bytes: int = 15_728_640
    max_text_chars: int = 4000
    max_embed_texts: int = 256

    @classmethod
    def from_env(cls) -> Settings:
        anthropic_api_key = os.environ.get("ANTHROPIC_API_KEY") or None
        chain = tuple(
            dict.fromkeys(
                part.strip().lower()
                for part in _env("OWLETLY_BRAIN_LLM_CHAIN", ",".join(DEFAULT_CHAIN)).split(",")
                if part.strip()
            )
        )
        unknown = [b for b in chain if b not in BACKEND_PRESETS or b in VARIANT_BACKENDS]
        if unknown:
            raise ValueError(
                f"OWLETLY_BRAIN_LLM_CHAIN: unknown backend(s) {unknown}; known: "
                f"{[b for b in BACKEND_PRESETS if b not in VARIANT_BACKENDS]} ({OWN_BACKEND} is a variant, never a link)"
            )
        backends = tuple(
            spec
            for spec in (backend_from_env(b, anthropic_api_key=anthropic_api_key) for b in chain)
            if spec is not None
        )
        settings = cls(
            env=_env("OWLETLY_ENV", "dev"),
            log_level=_env("OWLETLY_BRAIN_LOG_LEVEL", "INFO").upper(),
            host=_env("OWLETLY_BRAIN_HOST", "127.0.0.1"),
            port=_env_int("OWLETLY_BRAIN_PORT", 8090),
            llm_provider=_env("OWLETLY_BRAIN_LLM_PROVIDER", "auto").lower(),
            llm_model=_env("OWLETLY_BRAIN_LLM_MODEL", "claude-sonnet-5-5"),
            llm_max_tokens=_env_int("OWLETLY_BRAIN_LLM_MAX_TOKENS", 16000),
            llm_effort=_env("OWLETLY_BRAIN_LLM_EFFORT", "low").lower(),
            llm_timeout_s=_env_float("OWLETLY_BRAIN_LLM_TIMEOUT_S", 15.0),
            llm_fallbacks=_env("OWLETLY_BRAIN_LLM_FALLBACKS", "default").lower(),
            anthropic_api_key=anthropic_api_key,
            llm_chain=chain,
            llm_backends=backends,
            llm_deadline_s=_env_float("OWLETLY_BRAIN_LLM_DEADLINE_S", 12.0),
            llm_budget_global_usd_per_day=_env_float("OWLETLY_BRAIN_LLM_BUDGET_GLOBAL_USD_PER_DAY", 1.0),
            llm_budget_workspace_usd_per_day=_env_float(
                "OWLETLY_BRAIN_LLM_BUDGET_WORKSPACE_USD_PER_DAY", 0.25
            ),
            llm_budget_global_tokens_per_day=_env_int("OWLETLY_BRAIN_LLM_BUDGET_GLOBAL_TOKENS_PER_DAY", 0),
            llm_budget_workspace_tokens_per_day=_env_int(
                "OWLETLY_BRAIN_LLM_BUDGET_WORKSPACE_TOKENS_PER_DAY", 300_000
            ),
            llm_budget_utc_offset_h=_env_float("OWLETLY_BRAIN_LLM_BUDGET_UTC_OFFSET_H", 6.0),
            llm_budget_state_path=os.environ.get("OWLETLY_BRAIN_LLM_BUDGET_STATE_PATH") or None,
            llm_breaker_failures=_env_int("OWLETLY_BRAIN_LLM_BREAKER_FAILURES", 3),
            llm_breaker_cooldown_s=_env_float("OWLETLY_BRAIN_LLM_BREAKER_COOLDOWN_S", 30.0),
            llm_breaker_max_cooldown_s=_env_float("OWLETLY_BRAIN_LLM_BREAKER_MAX_COOLDOWN_S", 900.0),
            llm_allow_may_train=_env_bool("OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN", False),
            llm_template_intents=_intent_list(
                _env("OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS", ",".join(DEFAULT_TEMPLATE_INTENTS))
            ),
            llm_reply_prompt=_env("OWLETLY_BRAIN_LLM_REPLY_PROMPT", "draft").lower(),
            llm_languages=_intent_list(_env("OWLETLY_BRAIN_LLM_LANGUAGES", "bn,en,mixed")),
            ai_profile=_env("OWLETLY_BRAIN_AI_PROFILE", "").strip(),
            scorecards_dir=os.environ.get("OWLETLY_BRAIN_SCORECARDS_DIR") or None,
            speech_evals_dir=os.environ.get("OWLETLY_BRAIN_SPEECH_EVALS_DIR") or None,
            own_backend=backend_from_env(OWN_BACKEND),
            own_model_sha256=_env("OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256", "").strip().lower(),
            embed_provider=_env("OWLETLY_BRAIN_EMBED_PROVIDER", "hash").lower(),
            embed_model=_env("OWLETLY_BRAIN_EMBED_MODEL", "intfloat/multilingual-e5-small"),
            stt_provider=_env("OWLETLY_BRAIN_STT_PROVIDER", "none").lower(),
            tts_provider=_env("OWLETLY_BRAIN_TTS_PROVIDER", "none").lower(),
            tts_url=_env("OWLETLY_BRAIN_TTS_URL", "").strip().rstrip("/"),
            tts_model=_env("OWLETLY_BRAIN_TTS_MODEL", "").strip(),
            tts_voice=_env("OWLETLY_BRAIN_TTS_VOICE", "").strip(),
            tts_api_key=os.environ.get("OWLETLY_BRAIN_TTS_API_KEY") or None,
            tts_timeout_s=_env_float("OWLETLY_BRAIN_TTS_TIMEOUT_S", 20.0),
            tts_languages=_intent_list(_env("OWLETLY_BRAIN_TTS_LANGUAGES", "bn")),
            stt_url=_env("OWLETLY_BRAIN_STT_URL", "").strip().rstrip("/"),
            stt_model=_env("OWLETLY_BRAIN_STT_MODEL", "").strip(),
            stt_api_key=os.environ.get("OWLETLY_BRAIN_STT_API_KEY") or None,
            stt_timeout_s=_env_float("OWLETLY_BRAIN_STT_TIMEOUT_S", 30.0),
            default_language=_env("OWLETLY_BRAIN_DEFAULT_LANGUAGE", "banglish").lower(),
            intent_min_score=_env_float("OWLETLY_BRAIN_INTENT_MIN_SCORE", 1.0),
            mixed_minority_share=_env_float("OWLETLY_BRAIN_MIXED_MINORITY_SHARE", 0.2),
            api_key=os.environ.get("OWLETLY_BRAIN_API_KEY") or None,
            max_body_bytes=_env_int("OWLETLY_BRAIN_MAX_BODY_BYTES", 1_048_576),
            max_audio_body_bytes=_env_int("OWLETLY_BRAIN_MAX_AUDIO_BODY_BYTES", 15_728_640),
            max_text_chars=_env_int("OWLETLY_BRAIN_MAX_TEXT_CHARS", 4000),
            max_embed_texts=_env_int("OWLETLY_BRAIN_MAX_EMBED_TEXTS", 256),
        )
        settings.validate()
        return settings

    def _validate_speech(self) -> None:
        """The speech providers (ADR-0032): a known name; a self-hosted server named by an http(s) URL that is not an
        API vendor's or a hosted-inference service's (a customer's voice, name and address are personal data, D-1685),
        and in prod on a private address or network name (reached over the backend network or WireGuard); no simulator
        in prod (a customer would hear tones)."""
        from urllib.parse import urlsplit

        from .synth import hosted_inference, self_run_host  # lazy: synth imports this module

        for kind, provider, url, model in (
            ("TTS", self.tts_provider, self.tts_url, self.tts_model),
            ("STT", self.stt_provider, self.stt_url, self.stt_model),
        ):
            if provider not in SPEECH_PROVIDERS:
                raise ValueError(f"OWLETLY_BRAIN_{kind}_PROVIDER must be one of {'|'.join(SPEECH_PROVIDERS)}")
            if provider == "simulator" and self.env == "prod":
                raise ValueError(
                    f"OWLETLY_BRAIN_{kind}_PROVIDER=simulator is for tests only; prod refuses it"
                )
            if provider != "selfhosted":
                continue
            parts = urlsplit(url)
            host = (parts.hostname or "").lower()
            if parts.scheme not in ("http", "https") or not host:
                raise ValueError(
                    f"OWLETLY_BRAIN_{kind}_URL must be the http(s) base URL of Owletly's own speech server "
                    f"(e.g. http://{kind.lower()}:8000/v1) when OWLETLY_BRAIN_{kind}_PROVIDER=selfhosted"
                )
            if hosted_inference(host):
                raise ValueError(
                    f"OWLETLY_BRAIN_{kind}_URL names {host}, an API vendor or hosted-inference service: speech carries "
                    "customers' personal data and goes only to a server Owletly runs (D-1685)"
                )
            if self.env == "prod" and not self_run_host(host, ()):
                raise ValueError(
                    f"OWLETLY_BRAIN_{kind}_URL must be a private address or network name in prod (the backend "
                    f"network or WireGuard), not {host}"
                )
            if not model:
                raise ValueError(
                    f"OWLETLY_BRAIN_{kind}_MODEL is required with OWLETLY_BRAIN_{kind}_PROVIDER=selfhosted"
                )
            if self.env == "prod":
                # ADR-0032, voice.md §9.3 (BUG-1514): no voice speaks to customers, and no recogniser hears them,
                # before a committed word-accuracy run of exactly that provider and model passed its gates
                # lazy: speech_eval imports the providers
                from .speech_eval import REPORTS_DIR, serving_problems

                root = Path(self.speech_evals_dir) if self.speech_evals_dir else REPORTS_DIR
                if problems := serving_problems(kind.lower(), provider, model, root):
                    raise ValueError(
                        f"OWLETLY_BRAIN_{kind}_PROVIDER=selfhosted ({model}) has no passing committed speech "
                        f"evaluation: {'; '.join(problems)}. Leave it none until a server run passes "
                        "(kb/runbooks/voice.md §9)"
                    )
        if self.tts_timeout_s <= 0 or self.stt_timeout_s <= 0:
            raise ValueError("OWLETLY_BRAIN_TTS_TIMEOUT_S and OWLETLY_BRAIN_STT_TIMEOUT_S must be > 0")
        bad = [lang for lang in self.tts_languages if lang not in ("bn", "en")]
        if bad or not self.tts_languages:
            raise ValueError("OWLETLY_BRAIN_TTS_LANGUAGES must list bn and/or en")

    def validate(self) -> None:
        if self.default_language not in LANGUAGES:
            raise ValueError(f"OWLETLY_BRAIN_DEFAULT_LANGUAGE must be one of {LANGUAGES}")
        if not re.fullmatch(r"[a-z0-9][a-z0-9-]{0,39}|", self.ai_profile):
            raise ValueError(
                "OWLETLY_BRAIN_AI_PROFILE must be a deploy/ai/profiles name (e.g. vps-16gb) or empty"
            )
        if self.llm_provider not in ("auto", "chain", "anthropic", "none"):
            raise ValueError("OWLETLY_BRAIN_LLM_PROVIDER must be auto|chain|anthropic|none")
        for b in self.llm_chain:
            if b not in BACKEND_PRESETS:
                raise ValueError(f"OWLETLY_BRAIN_LLM_CHAIN: unknown backend {b!r}")
            if b in VARIANT_BACKENDS:
                raise ValueError(
                    f"OWLETLY_BRAIN_LLM_CHAIN: {b} is a variant (ReplyRequest.variant), never a chain link"
                )
        for spec in self.llm_backends:
            spec.validate()
        if self.own_backend is not None:
            self.own_backend.validate()
            if self.own_backend.id != OWN_BACKEND or self.own_backend.data_policy != "no_training":
                # Owletly's own model runs on Owletly's server: a training data policy means it is not (D-1685)
                raise ValueError(
                    "OWLETLY_BRAIN_SELFHOSTED_OWN_* must describe Owletly's own server (data policy no_training)"
                )
        if not re.fullmatch(r"[0-9a-f]{64}|", self.own_model_sha256):
            raise ValueError(
                "OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256 must be the 64-hex SHA-256 of the served file or empty"
            )
        from .intents import INTENTS  # lazy: intents → entities → … never import config

        unknown_intents = [i for i in self.llm_template_intents if i not in INTENTS]
        if unknown_intents:
            raise ValueError(f"OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS: unknown intent(s) {unknown_intents}")
        bad_languages = [lang for lang in self.llm_languages if lang not in LANGUAGES]
        if bad_languages:
            raise ValueError(
                f"OWLETLY_BRAIN_LLM_LANGUAGES: unknown language(s) {bad_languages}; known: {LANGUAGES}"
            )
        if self.llm_reply_prompt not in ("facts", "draft"):
            raise ValueError("OWLETLY_BRAIN_LLM_REPLY_PROMPT must be facts|draft")
        if self.llm_deadline_s <= 0:
            raise ValueError("OWLETLY_BRAIN_LLM_DEADLINE_S must be > 0")
        if (
            min(
                self.llm_budget_global_usd_per_day,
                self.llm_budget_workspace_usd_per_day,
                self.llm_budget_global_tokens_per_day,
                self.llm_budget_workspace_tokens_per_day,
            )
            < 0
        ):
            raise ValueError("OWLETLY_BRAIN_LLM_BUDGET_* must be >= 0 (0 = no cap)")
        if not -12 <= self.llm_budget_utc_offset_h <= 14:
            raise ValueError("OWLETLY_BRAIN_LLM_BUDGET_UTC_OFFSET_H must be in [-12, 14]")
        if self.llm_breaker_failures < 1 or self.llm_breaker_cooldown_s <= 0:
            raise ValueError("OWLETLY_BRAIN_LLM_BREAKER_FAILURES must be >= 1 and _COOLDOWN_S > 0")
        if self.llm_breaker_max_cooldown_s < self.llm_breaker_cooldown_s:
            raise ValueError(
                "OWLETLY_BRAIN_LLM_BREAKER_MAX_COOLDOWN_S must be >= OWLETLY_BRAIN_LLM_BREAKER_COOLDOWN_S"
            )
        if self.env == "prod" and not self.llm_allow_may_train and self.llm_provider != "none":
            training = [b.id for b in self.llm_backends if b.data_policy == "may_train"]
            if training:
                raise ValueError(
                    f"LLM backend(s) {training} may train on prompts (free tier or provider terms); prod refuses them "
                    "unless OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true (made-up data only, founders' A-09) or a paid "
                    "no-training tier is configured (OWLETLY_BRAIN_<ID>_TIER=paid / _DATA_POLICY)"
                )
        if self.llm_effort not in ("low", "medium", "high", "xhigh", "max"):
            raise ValueError("OWLETLY_BRAIN_LLM_EFFORT must be low|medium|high|xhigh|max")
        if self.llm_fallbacks not in ("default", "off"):
            raise ValueError("OWLETLY_BRAIN_LLM_FALLBACKS must be default|off")
        self._validate_speech()
        if self.embed_provider not in ("hash", "e5", "auto"):
            raise ValueError("OWLETLY_BRAIN_EMBED_PROVIDER must be hash|e5|auto")
        if not 0.0 < self.mixed_minority_share < 0.5:
            raise ValueError("OWLETLY_BRAIN_MIXED_MINORITY_SHARE must be in (0, 0.5)")
        if self.llm_max_tokens < 256:
            raise ValueError("OWLETLY_BRAIN_LLM_MAX_TOKENS must be >= 256 (thinking tokens count toward it)")
        if self.max_text_chars < 1 or self.max_embed_texts < 1:
            raise ValueError("OWLETLY_BRAIN_MAX_TEXT_CHARS and OWLETLY_BRAIN_MAX_EMBED_TEXTS must be >= 1")
        if not 0 < self.port < 65536:
            raise ValueError("OWLETLY_BRAIN_PORT must be a TCP port")
        # review 2026-12-07: in prod /v1 is never open to whatever else is on the network (owletly-core sends the key)
        if self.env == "prod" and (not self.api_key or len(self.api_key) < 32):
            raise ValueError(
                "OWLETLY_BRAIN_API_KEY is required in prod (at least 32 characters; deploy/prod/gen-secrets.sh makes it)"
            )
