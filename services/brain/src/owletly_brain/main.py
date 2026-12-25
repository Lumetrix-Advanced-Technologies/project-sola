"""owletly-brain HTTP service (contract §9). Run: ``uvicorn owletly_brain.main:create_app --factory --port 8090``.

Routes: ``GET /healthz`` · ``GET /readyz`` · ``GET /v1/info`` · ``POST /v1/understand`` ·
``POST /v1/reply`` · ``POST /v1/embed`` · ``POST /v1/voice/script`` · ``POST /v1/stt`` · ``POST /v1/tts`` ·
``POST /v1/listing/write`` (the AI listing writer, :mod:`owletly_brain.listing`).

Errors are RFC 9457 ``application/problem+json`` in the exact shape owletly-core emits
(``type: urn:owletly:problem:<code>``, ``title`` = HTTP status text, ``status``, ``detail``, ``code``,
``instance``, ``errors[] {field, code, message}``). Request validation → ``400 validation_failed``.
Message bodies are never logged (they carry customer PII: phones, addresses).
"""

from __future__ import annotations

import base64
import binascii
import contextlib
import hmac
import json
import logging
import time
import uuid
from collections.abc import AsyncIterator
from http import HTTPStatus
from pathlib import Path
from typing import Any

from fastapi import Depends, FastAPI, Request
from fastapi.concurrency import run_in_threadpool
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, Response
from starlette.exceptions import HTTPException as StarletteHTTPException
from starlette.types import ASGIApp, Message, Receive, Scope, Send

from . import SERVICE_NAME, __version__
from .config import Settings
from .districts import AREAS, all_districts, all_divisions
from .embed import Embedder, build_embedder
from .entities import _COLORS, _NUMBER_WORDS
from .intents import INTENTS, pattern_counts
from .lexicon import lexicon_sizes
from .listing import write_listings
from .nlu import understand
from .ownmodel import OWN_PROVIDERS, adapter_gate, build_own_chain, build_own_model
from .providers import (
    LanguageNotSupported,
    LLMProvider,
    SpeechError,
    SpeechToText,
    TextToSpeech,
    build_llm_provider,
    build_stt_provider,
    build_tts_provider,
    llm_scope,
)
from .providers.chain import training_backends
from .reply import generate_reply
from .schemas import (
    EmbedRequest,
    EmbedResponse,
    EntitiesOut,
    IntentScore,
    ListingDraftOut,
    ListingWriteRequest,
    ListingWriteResponse,
    ReplyRequest,
    ReplyResponse,
    STTJsonRequest,
    STTResponse,
    TTSRequest,
    UnderstandRequest,
    UnderstandResponse,
    VoiceScriptRequest,
    VoiceScriptResponse,
)
from .scorecards import ROOT as SCORECARDS_ROOT
from .scorecards import latest_review
from .sentiment import sentiment_lexicon_size
from .voice import build_call_script

log = logging.getLogger("owletly_brain")
access_log = logging.getLogger("owletly_brain.access")

PROBLEM_JSON = "application/problem+json"
AUDIO_PATHS = frozenset({"/v1/stt"})


# =============================================================================== problems =====
class ProblemError(Exception):
    def __init__(
        self,
        status: int,
        code: str,
        detail: str = "",
        errors: list[dict[str, str]] | None = None,
        headers: dict[str, str] | None = None,
    ) -> None:
        super().__init__(detail or code)
        self.status = status
        self.code = code
        self.detail = detail
        self.errors = errors or []
        self.headers = headers or {}


def problem_body(
    status: int, code: str, detail: str = "", instance: str = "", errors: list[dict[str, str]] | None = None
) -> dict[str, Any]:
    body: dict[str, Any] = {
        "type": f"urn:owletly:problem:{code}",
        "title": HTTPStatus(status).phrase,
        "status": status,
        "code": code,
    }
    if detail:
        body["detail"] = detail
    if instance:
        body["instance"] = instance
    if errors:
        body["errors"] = errors
    return body


def problem_response(
    status: int,
    code: str,
    detail: str = "",
    instance: str = "",
    errors: list[dict[str, str]] | None = None,
    headers: dict[str, str] | None = None,
) -> JSONResponse:
    return JSONResponse(
        problem_body(status, code, detail, instance, errors),
        status_code=status,
        media_type=PROBLEM_JSON,
        headers=headers,
    )


_HTTP_CODES = {
    400: "bad_request",
    401: "unauthorized",
    403: "forbidden",
    404: "not_found",
    405: "method_not_allowed",
    413: "payload_too_large",
    415: "unsupported_media_type",
    429: "rate_limited",
}


# ============================================================================= middleware =====
class BodyLimitMiddleware:
    """Reject request bodies over the limit (``Content-Length`` up front, chunked bodies while streaming)."""

    def __init__(self, app: ASGIApp, default_limit: int, audio_limit: int) -> None:
        self.app = app
        self.default_limit = default_limit
        self.audio_limit = audio_limit

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return
        limit = self.audio_limit if scope["path"] in AUDIO_PATHS else self.default_limit
        for name, value in scope.get("headers", []):
            if name == b"content-length":
                try:
                    too_big = int(value) > limit
                except ValueError:
                    too_big = False
                if too_big:
                    response = problem_response(
                        413, "payload_too_large", f"request body exceeds {limit} bytes", scope["path"]
                    )
                    await response(scope, receive, send)
                    return
        received = 0

        async def limited_receive() -> Message:
            nonlocal received
            message = await receive()
            if message["type"] == "http.request":
                received += len(message.get("body", b""))
                if received > limit:
                    # FastAPI re-raises HTTPException from body reading; our handler renders it.
                    raise StarletteHTTPException(413, f"request body exceeds {limit} bytes")
            return message

        await self.app(scope, limited_receive, send)


class RequestContextMiddleware:
    """``X-Request-ID`` propagation + one JSON access-log line per request (no bodies, no query strings)."""

    def __init__(self, app: ASGIApp) -> None:
        self.app = app

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return
        rid = ""
        for name, value in scope.get("headers", []):
            if name == b"x-request-id":
                rid = value.decode("latin-1")[:128]
                break
        rid = rid or uuid.uuid4().hex
        status = 500
        start = time.perf_counter()

        async def send_wrapper(message: Message) -> None:
            nonlocal status
            if message["type"] == "http.response.start":
                status = message["status"]
                message.setdefault("headers", [])
                message["headers"] = [*message["headers"], (b"x-request-id", rid.encode("latin-1"))]
            await send(message)

        try:
            await self.app(scope, receive, send_wrapper)
        finally:
            if access_log.isEnabledFor(logging.INFO):
                access_log.info(
                    json.dumps(
                        {
                            "msg": "request",
                            "method": scope.get("method"),
                            "path": scope.get("path"),
                            "status": status,
                            "ms": round((time.perf_counter() - start) * 1000, 2),
                            "request_id": rid,
                        }
                    )
                )


# ==================================================================================== app =====
def _lexicon_stats() -> dict[str, int]:
    stats = dict(lexicon_sizes())
    stats.update(
        {
            "districts": len(all_districts()),
            "divisions": len(all_divisions()),
            "city_areas": sum(len(forms) for _, forms in AREAS.values()),
            "color_forms": sum(len(v) for v in _COLORS.values()),
            "quantity_number_words": sum(len(v) for v in _NUMBER_WORDS.values()),
            "sentiment_terms": sentiment_lexicon_size(),
            "intent_patterns": sum(pattern_counts().values()),
        }
    )
    return stats


def _deployment(settings: Settings) -> dict[str, Any]:
    """The deployed AI profile and the newest committed model review for it (services/brain/scorecards, read once
    at start: the image carries the folder of its release). ``llm_enabled`` waits for a review whose status is
    ``accepted`` and ``valid`` (kb/runbooks/ai-models.md §4.6). A server without a profile (the 8 GB default: no local
    model) has no review: another profile's review says nothing about it."""
    root = Path(settings.scorecards_dir) if settings.scorecards_dir else SCORECARDS_ROOT
    try:
        review = latest_review(root, settings.ai_profile) if settings.ai_profile else None
    except (OSError, ValueError) as exc:  # a broken folder never stops the brain; it reports no review
        log.warning("scorecards unreadable", extra={"error": str(exc)})
        review = None
    try:
        # only scorecards of the exact file llm-own serves count (OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256; "" = closed)
        gate = adapter_gate(root, settings.ai_profile or None, settings.own_model_sha256).as_dict()
    except (OSError, ValueError) as exc:
        log.warning("scorecards unreadable", extra={"error": str(exc)})
        gate = {"open": False, "reasons": ["the scorecards could not be read"]}
    return {
        "ai_profile": settings.ai_profile or None,
        "selfhosted": any(b.id == "selfhosted" for b in settings.llm_backends),
        "model_review": review,
        # Owletly's own model (beta D5 M4, D-1693): served at all, and the gate that decides whether it may answer
        "own_model": {"served": settings.own_backend is not None, "gate": gate},
    }


def create_app(
    settings: Settings | None = None,
    *,
    llm: LLMProvider | None = None,
    own_llm: LLMProvider | None = None,
    embedder: Embedder | None = None,
    stt: SpeechToText | None = None,
    tts: TextToSpeech | None = None,
) -> FastAPI:
    settings = settings or Settings.from_env()
    settings.validate()
    llm = llm if llm is not None else build_llm_provider(settings)
    embedder = embedder if embedder is not None else build_embedder(settings)
    stt = stt if stt is not None else build_stt_provider(settings)
    tts = tts if tts is not None else build_tts_provider(settings)
    started = time.time()
    lexicon_stats = _lexicon_stats()
    deployment = _deployment(settings)
    # variant "own" (closer flag closer.llm_variant): the own model, then the base chain, then templates; only while the
    # committed scorecards open the adapter gate (read once at start, like the model review)
    own_llm = own_llm if own_llm is not None else build_own_model(settings)
    own_chain = build_own_chain(settings, llm, own_llm)
    deployment["own_model"]["served"] = own_llm is not None
    own_open = bool(deployment["own_model"]["gate"].get("open"))

    @contextlib.asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        yield
        closer = getattr(llm, "aclose", None)  # pooled HTTP clients of the LLM backends
        if closer is not None:
            await closer()
        own_closer = getattr(own_llm, "aclose", None)
        if own_closer is not None:
            await own_closer()
        for speech in (stt, tts):  # the self-hosted speech servers' pooled clients
            speech_closer = getattr(speech, "aclose", None)
            if speech_closer is not None:
                await speech_closer()

    app = FastAPI(
        title="owletly-brain",
        version=__version__,
        description="NLU, reply generation, embeddings and Bengali voice scripts for Owletly (owlKEEPER, owlERP Shield; contract §9).",
        docs_url=None if settings.env == "prod" else "/docs",
        redoc_url=None,
        openapi_url=None if settings.env == "prod" else "/openapi.json",
        lifespan=lifespan,
    )
    app.state.settings = settings
    app.state.llm = llm
    app.state.embedder = embedder
    app.add_middleware(
        BodyLimitMiddleware, default_limit=settings.max_body_bytes, audio_limit=settings.max_audio_body_bytes
    )
    app.add_middleware(RequestContextMiddleware)

    # ---------------------------------------------------------------- error handlers ---------
    @app.exception_handler(ProblemError)
    async def _problem(request: Request, exc: ProblemError) -> JSONResponse:
        return problem_response(exc.status, exc.code, exc.detail, request.url.path, exc.errors, exc.headers)

    @app.exception_handler(RequestValidationError)
    async def _validation(request: Request, exc: RequestValidationError) -> JSONResponse:
        errors = []
        for err in exc.errors():
            loc = [str(p) for p in err.get("loc", ()) if p not in ("body", "query", "path")]
            errors.append(
                {
                    "field": ".".join(loc) or "body",
                    "code": str(err.get("type", "invalid")),
                    "message": str(err.get("msg", "")),
                }
            )
        return problem_response(
            400, "validation_failed", "request validation failed", request.url.path, errors
        )

    @app.exception_handler(StarletteHTTPException)
    async def _http(request: Request, exc: StarletteHTTPException) -> JSONResponse:
        code = _HTTP_CODES.get(exc.status_code, "error")
        detail = exc.detail if isinstance(exc.detail, str) else ""
        return problem_response(
            exc.status_code, code, detail, request.url.path, headers=getattr(exc, "headers", None)
        )

    @app.exception_handler(Exception)
    async def _internal(request: Request, exc: Exception) -> JSONResponse:
        log.exception("unhandled error on %s", request.url.path)
        return problem_response(500, "internal", "internal error", request.url.path)

    # ---------------------------------------------------------------------- auth -------------
    async def require_api_key(request: Request) -> None:
        expected = settings.api_key
        if not expected:
            return
        supplied = request.headers.get("x-api-key", "")
        auth = request.headers.get("authorization", "")
        if auth.lower().startswith("bearer "):
            supplied = auth[7:].strip()
        if not supplied or not hmac.compare_digest(supplied.encode(), expected.encode()):
            raise ProblemError(
                401, "unauthorized", "missing or invalid API key", headers={"WWW-Authenticate": "Bearer"}
            )

    guarded = [Depends(require_api_key)]

    def _too_long(field: str, limit: int) -> ProblemError:
        return ProblemError(
            400,
            "validation_failed",
            "request validation failed",
            [{"field": field, "code": "too_long", "message": f"at most {limit} characters"}],
        )

    # --------------------------------------------------------------------- routes ------------
    LIVE_DATA_HEADER = "X-Owletly-Data"

    @app.get("/healthz", tags=["ops"])
    async def healthz() -> dict[str, Any]:
        return {"status": "ok", "service": SERVICE_NAME, "version": __version__}

    @app.get("/readyz", tags=["ops"])
    async def readyz() -> dict[str, Any]:
        return {"status": "ready", "embedder": embedder.model, "llm": llm.name}

    def llm_info() -> dict[str, Any]:
        out: dict[str, Any] = {
            "name": llm.name,
            "available": llm.available,
            "model": llm.model if llm.available else None,
            "configured_model": settings.llm_model,
            "effort": settings.llm_effort,
            "fallbacks": settings.llm_fallbacks,
        }
        describe = getattr(llm, "describe", None)
        if describe is not None:  # the provider chain: links, circuits, budgets (never keys)
            out["chain"] = describe()
        return out

    @app.get("/v1/info", dependencies=guarded, tags=["meta"])
    async def info() -> dict[str, Any]:
        return {
            "service": SERVICE_NAME,
            "version": __version__,
            "env": settings.env,
            "uptime_s": round(time.time() - started, 1),
            "deterministic_nlu": True,
            "providers": {
                "nlu": {"name": "rules", "description": "lexicon + regex scoring, offline"},
                "llm": llm_info(),
                "reply": {
                    "default": llm.name if llm.available else "template",
                    "guardrail": "facts-grounding",
                },
                "embed": {"name": embedder.name, "model": embedder.model, "dim": embedder.dim},
                "stt": {"name": stt.name, "configured": stt.configured, "model": getattr(stt, "model", None)},
                "tts": {
                    "name": tts.name,
                    "configured": tts.configured,
                    "model": getattr(tts, "model", None),
                    "languages": list(getattr(tts, "languages", ())),
                },
            },
            "models": {"llm": settings.llm_model, "embed": embedder.model},
            # owletly-core's graduation gate brain.no_training_backends reads this (review 2026-12-08)
            "data_policy": {
                "allow_may_train": settings.llm_allow_may_train,
                "may_train_backends": training_backends(llm),
                "live_data_guard": True,  # requests marked X-Owletly-Data: live never reach them
            },
            # what this server runs and the model review behind it (beta D4): ops' System page reads it
            "deployment": deployment,
            "intents": list(INTENTS),
            "languages": ["bn", "en", "banglish", "mixed"],
            "lexicons": lexicon_stats,
            "limits": {
                "max_text_chars": settings.max_text_chars,
                "max_embed_texts": settings.max_embed_texts,
                "max_body_bytes": settings.max_body_bytes,
                "max_audio_body_bytes": settings.max_audio_body_bytes,
            },
        }

    @app.post("/v1/understand", response_model=UnderstandResponse, dependencies=guarded, tags=["nlu"])
    async def understand_ep(req: UnderstandRequest) -> UnderstandResponse:
        if len(req.text) > settings.max_text_chars:
            raise _too_long("text", settings.max_text_chars)
        u = understand(
            req.text,
            locale_hint=req.locale_hint,
            context=req.context,
            default_language=settings.default_language,
            mixed_minority_share=settings.mixed_minority_share,
            intent_min_score=settings.intent_min_score,
        )
        e = u.entities
        return UnderstandResponse(
            language=u.language.language,  # type: ignore[arg-type]
            normalized_text=u.text.normalized,
            intent=u.intent.intent,  # type: ignore[arg-type]
            confidence=u.intent.confidence,
            entities=EntitiesOut(
                phone=e.phone,
                address=e.address,
                district=e.district,
                division=e.division,
                product_codes=e.product_codes,
                quantity=e.quantity,
                size=e.size,
                color=e.color,
            ),
            sentiment=u.sentiment.label,  # type: ignore[arg-type]
            sentiment_score=u.sentiment.score,
            language_confidence=u.language.confidence,
            alternatives=[IntentScore(intent=k, score=v) for k, v in u.intent.alternatives],  # type: ignore[arg-type]
        )

    @app.post("/v1/reply", response_model=ReplyResponse, dependencies=guarded, tags=["reply"])
    async def reply_ep(req: ReplyRequest, request: Request) -> ReplyResponse:
        if req.message and len(req.message) > settings.max_text_chars:
            raise _too_long("message", settings.max_text_chars)
        if req.mode == "llm" and not llm.available:
            raise ProblemError(
                501,
                "provider_not_configured",
                "no LLM backend is configured (kb/runbooks/ai-models.md: OWLETLY_BRAIN_SELFHOSTED_BASE_URL or an API key)",
            )
        persona = req.persona.model_dump(exclude_none=True) if req.persona else {}
        # owletly-core in live mode marks its requests: real customer text never reaches a training backend (D-746)
        live = request.headers.get(LIVE_DATA_HEADER, "").strip().lower() == "live"
        reply_llm, variant, variant_reason = llm, "base", None
        if req.variant == "own":
            if own_chain is None:
                variant_reason = "own_model_not_served"
            elif not own_open:
                variant_reason = "own_model_gate_closed"  # D-1693: not before it beats the current path
            else:
                reply_llm, variant = own_chain, "own"
        with llm_scope(req.workspace_id, "chat", live_data=live):
            result = await generate_reply(
                intent=req.intent,
                language=req.language,
                facts=req.facts,
                persona=persona,
                message=req.message,
                llm=reply_llm,
                mode="template" if req.mode == "template" else "auto",
                # an explicit mode=llm asks for the model even on fast-path intents
                template_intents=() if req.mode == "llm" else settings.llm_template_intents,
                prompt=settings.llm_reply_prompt,
                # an explicit mode=llm asks for the model in every language too
                model_languages=None if req.mode == "llm" else settings.llm_languages,
            )
        if variant == "own" and result.template_route is not None:
            # the routing sent it to the template before any model was asked (template mode, a fast-path intent, a
            # register the model does not phrase): the same text either way, so it is no part of the A/B and never
            # counts as the own model failing (review 2026-12-25)
            variant, variant_reason = "base", "template_path"
        elif variant == "own" and result.provider not in OWN_PROVIDERS:
            # the own model was asked but did not phrase it (an error, its breaker or the budget, or the guardrail
            # refused its answer): the base chain or the templates did, and the reply says so
            variant, variant_reason = "base", "own_model_failed"
        if result.fallback_reason:
            log.warning(
                json.dumps(
                    {
                        "msg": "llm reply rejected",
                        "reason": result.fallback_reason,
                        "violations": result.guardrail_violations[:10],
                    }
                )
            )
        return ReplyResponse(
            text=result.text,
            provider=result.provider,
            language=result.language,
            model=result.model,
            fallback_reason=result.fallback_reason,
            guardrail_violations=result.guardrail_violations,
            variant=variant,
            variant_fallback_reason=variant_reason,
        )

    @app.post("/v1/embed", response_model=EmbedResponse, dependencies=guarded, tags=["embed"])
    async def embed_ep(req: EmbedRequest) -> EmbedResponse:
        if len(req.texts) > settings.max_embed_texts:
            raise ProblemError(
                400,
                "validation_failed",
                "request validation failed",
                [
                    {
                        "field": "texts",
                        "code": "too_many",
                        "message": f"at most {settings.max_embed_texts} texts",
                    }
                ],
            )
        for i, t in enumerate(req.texts):
            if len(t) > settings.max_text_chars:
                raise _too_long(f"texts.{i}", settings.max_text_chars)
        vectors = await run_in_threadpool(embedder.embed, req.texts, input_type=req.input_type)
        return EmbedResponse(model=embedder.model, dim=embedder.dim, vectors=vectors)

    @app.post(
        "/v1/listing/write", response_model=ListingWriteResponse, dependencies=guarded, tags=["listing"]
    )
    async def listing_write_ep(req: ListingWriteRequest) -> ListingWriteResponse:
        if req.mode == "llm" and not llm.available:
            raise ProblemError(
                501,
                "provider_not_configured",
                "no LLM backend is configured (kb/runbooks/ai-models.md: OWLETLY_BRAIN_SELFHOSTED_BASE_URL or an API key)",
            )
        product = req.product.model_dump(exclude_none=True)
        # listing copy is built from commerce-platform data: never sent to a backend that may train on it (D-746)
        with llm_scope(req.workspace_id, "listing"):
            result = await write_listings(
                product,
                list(req.channels),
                list(req.languages),
                llm,
                mode="template" if req.mode == "template" else "auto",
                tone=req.tone or "neutral",
            )
        if result.guardrail_violations:
            log.warning(
                json.dumps({"msg": "listing drafts rejected", "violations": result.guardrail_violations[:10]})
            )
        return ListingWriteResponse(
            drafts=[ListingDraftOut(**d.as_dict()) for d in result.drafts],
            provider=result.provider,
            model=result.model,
            fallback_reason=result.fallback_reason,
            guardrail_violations=result.guardrail_violations,
        )

    @app.post("/v1/voice/script", response_model=VoiceScriptResponse, dependencies=guarded, tags=["voice"])
    async def voice_script_ep(req: VoiceScriptRequest) -> VoiceScriptResponse:
        order = req.order.model_dump(exclude_none=True)
        script = build_call_script(order, req.language)
        return VoiceScriptResponse(
            turns=[t.as_dict() for t in script.turns],  # type: ignore[misc]
            ssml=script.ssml,
            language=script.language,
            xml_lang=script.xml_lang,
        )

    @app.post("/v1/stt", response_model=STTResponse, dependencies=guarded, tags=["voice"])
    async def stt_ep(request: Request, language: str = "bn") -> STTResponse:
        if not stt.configured:
            raise ProblemError(
                501,
                "provider_not_configured",
                "no speech-to-text provider is configured (OWLETLY_BRAIN_STT_PROVIDER)",
            )
        content_type = request.headers.get("content-type", "").split(";")[0].strip().lower()
        if content_type == "application/json":
            try:
                payload = STTJsonRequest.model_validate_json(await request.body())
                audio = base64.b64decode(payload.audio_base64, validate=True)
            except (ValueError, binascii.Error) as exc:
                raise ProblemError(400, "validation_failed", f"invalid STT JSON body: {exc}") from exc
            content_type, language = payload.content_type, payload.language
        elif content_type.startswith("audio/") or content_type == "application/octet-stream":
            audio = await request.body()
        else:
            raise ProblemError(
                415, "unsupported_media_type", "send audio/* bytes or application/json with audio_base64"
            )
        if not audio:
            raise ProblemError(400, "validation_failed", "empty audio")
        try:
            transcript = await stt.transcribe(audio, content_type=content_type, language=language)
        except SpeechError as exc:
            log.warning("stt provider %s failed: %s", stt.name, exc.reason)
            raise ProblemError(503, "provider_unavailable", f"speech-to-text failed ({exc.reason})") from exc
        return STTResponse(
            text=transcript.text,
            language=transcript.language,
            confidence=transcript.confidence,
            provider=stt.name,
        )

    @app.post("/v1/tts", dependencies=guarded, tags=["voice"], response_class=Response)
    async def tts_ep(req: TTSRequest) -> Response:
        if not tts.configured:
            raise ProblemError(
                501,
                "provider_not_configured",
                "no text-to-speech provider is configured (OWLETLY_BRAIN_TTS_PROVIDER)",
            )
        if bool(req.text) == bool(req.ssml):
            raise ProblemError(400, "validation_failed", "provide exactly one of text or ssml")
        if len(req.text or req.ssml or "") > settings.max_text_chars:
            raise _too_long("ssml" if req.ssml else "text", settings.max_text_chars)
        try:
            audio = await tts.synthesize(text=req.text, ssml=req.ssml, language=req.language, voice=req.voice)
        except LanguageNotSupported as exc:
            # owletly-voice-gateway reads 501 as "this voice cannot", and its next provider (espeak-ng) speaks
            raise ProblemError(501, "language_not_supported", str(exc)) from exc
        except SpeechError as exc:
            log.warning("tts provider %s failed: %s", tts.name, exc.reason)
            raise ProblemError(503, "provider_unavailable", f"text-to-speech failed ({exc.reason})") from exc
        return Response(
            content=audio.audio,
            media_type=audio.content_type,
            headers={"x-owletly-tts-provider": audio.provider},
        )

    return app
