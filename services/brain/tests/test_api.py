"""HTTP API (contract §9) through FastAPI's TestClient: shapes, problem+json errors, auth, limits."""

from __future__ import annotations

import statistics
import time

from fastapi.testclient import TestClient

from owletly_brain.config import LANGUAGES, Settings

from .conftest import FakeLLM

PROBLEM = "application/problem+json"


def assert_problem(resp, status: int, code: str) -> dict:
    assert resp.status_code == status, resp.text
    assert resp.headers["content-type"].startswith(PROBLEM)
    body = resp.json()
    assert body["status"] == status and body["code"] == code
    assert body["type"] == f"urn:owletly:problem:{code}"
    assert body["title"]
    return body


# ------------------------------------------------------------------------------- ops / meta -----
def test_healthz_and_readyz(client: TestClient) -> None:
    r = client.get("/healthz")
    assert r.status_code == 200 and r.json()["status"] == "ok"
    assert client.get("/readyz").json()["status"] == "ready"


def test_request_id_is_echoed_or_generated(client: TestClient) -> None:
    assert client.get("/healthz", headers={"X-Request-ID": "req-123"}).headers["x-request-id"] == "req-123"
    assert len(client.get("/healthz").headers["x-request-id"]) == 32


def test_info_lists_providers_models_and_lexicons(client: TestClient) -> None:
    info = client.get("/v1/info").json()
    providers = info["providers"]
    assert providers["llm"] == {
        "name": "none",
        "available": False,
        "model": None,
        "configured_model": "claude-sonnet-5-5",
        "effort": "low",
        "fallbacks": "default",
    }
    assert providers["reply"]["default"] == "template"
    assert providers["embed"]["dim"] == 384
    assert providers["stt"]["configured"] is False and providers["tts"]["configured"] is False
    assert info["models"]["llm"] == "claude-sonnet-5-5"
    lex = info["lexicons"]
    assert lex["banglish_tokens"] >= 150
    assert lex["districts"] == 64 and lex["divisions"] == 8
    assert len(info["intents"]) == 14
    assert info["languages"] == ["bn", "en", "banglish", "mixed"]


# ------------------------------------------------------------------------------- understand -----
def test_understand_banglish_order(client: TestClient) -> None:
    r = client.post(
        "/v1/understand", json={"text": "apu #A12 lal ta XL size 2 ta lagbe, amar number 01712345678"}
    )
    assert r.status_code == 200, r.text
    body = r.json()
    assert set(body) >= {"language", "normalized_text", "intent", "confidence", "entities", "sentiment"}
    assert body["language"] == "banglish"
    assert body["intent"] == "order_intent"
    assert 0.0 <= body["confidence"] <= 1.0
    e = body["entities"]
    assert e["product_codes"] == ["A12"]
    assert (e["color"], e["size"], e["quantity"]) == ("red", "XL", 2)
    assert e["phone"] == "+8801712345678"
    assert body["sentiment"] in ("positive", "neutral", "negative")


def test_understand_bengali_script_with_bangla_digits(client: TestClient) -> None:
    r = client.post("/v1/understand", json={"text": "আমার নাম্বার ০১৭১২৩৪৫৬৭৮, ঠিকানা: বাসা ১২, রোড ৫, মিরপুর ১০, ঢাকা"})
    body = r.json()
    assert body["language"] == "bn"
    assert body["intent"] in ("provide_address", "provide_phone")
    assert body["entities"]["phone"] == "+8801712345678"
    assert body["entities"]["district"] == "Dhaka"
    assert body["entities"]["address"]
    assert "01712345678" in body["normalized_text"]


def test_understand_uses_context(client: TestClient) -> None:
    r = client.post(
        "/v1/understand", json={"text": "01712345678", "context": {"previous_intent": "order_intent"}}
    )
    assert r.json()["intent"] == "provide_phone"


def test_understand_validation_errors(client: TestClient) -> None:
    body = assert_problem(client.post("/v1/understand", json={"text": ""}), 400, "validation_failed")
    assert body["errors"][0]["field"] == "text"
    assert_problem(client.post("/v1/understand", json={}), 400, "validation_failed")
    assert_problem(
        client.post("/v1/understand", content=b"{not json", headers={"content-type": "application/json"}),
        400,
        "validation_failed",
    )
    body = assert_problem(client.post("/v1/understand", json={"text": "a" * 4001}), 400, "validation_failed")
    assert body["errors"][0]["code"] == "too_long"


def test_understand_latency_p50_under_10ms(client: TestClient) -> None:
    texts = ["ei dress ta koto taka?", "এই ড্রেসটার দাম কত?", "2 ta lagbe, Mirpur 10, Dhaka", "01712345678"]
    for t in texts:  # warm-up
        client.post("/v1/understand", json={"text": t})
    samples = []
    for i in range(60):
        start = time.perf_counter()
        client.post("/v1/understand", json={"text": texts[i % len(texts)]})
        samples.append((time.perf_counter() - start) * 1000)
    assert statistics.median(samples) < 10.0, statistics.median(samples)


# ------------------------------------------------------------------------------------ reply -----
def test_reply_template(client: TestClient) -> None:
    r = client.post(
        "/v1/reply",
        json={
            "intent": "price_inquiry",
            "language": "banglish",
            "facts": {"product": {"name": "Cotton Kurti", "price_minor": 85000}},
            "persona": {"honorific": "apu"},
        },
    )
    body = r.json()
    assert r.status_code == 200
    assert body["provider"] == "template"
    assert "850" in body["text"] and "Cotton Kurti" in body["text"]


def test_reply_rejects_unknown_intent(client: TestClient) -> None:
    assert_problem(
        client.post("/v1/reply", json={"intent": "buy_now", "language": "en"}), 400, "validation_failed"
    )


def test_reply_llm_mode_without_provider_is_501(client: TestClient) -> None:
    assert_problem(
        client.post("/v1/reply", json={"intent": "greeting", "language": "en", "mode": "llm"}),
        501,
        "provider_not_configured",
    )


def test_reply_guardrail_rejects_invented_price_over_http(make_client) -> None:
    c = make_client(Settings(llm_languages=LANGUAGES), llm=FakeLLM(reply="Dam matro 650 taka apu!"))
    facts = {"product": {"name": "Cotton Kurti", "price_minor": 85000}}
    body = c.post(
        "/v1/reply", json={"intent": "price_inquiry", "language": "banglish", "facts": facts}
    ).json()
    assert body["provider"] == "template"
    assert body["fallback_reason"] == "guardrail"
    assert "ungrounded_number:650" in body["guardrail_violations"]
    assert "650" not in body["text"]
    assert c.get("/v1/info").json()["providers"]["reply"]["default"] == "fake"


def test_reply_grounded_llm_output_is_returned(make_client) -> None:
    c = make_client(
        Settings(llm_languages=LANGUAGES),
        llm=FakeLLM(reply="Ji apu, Cotton Kurti er dam 850 taka. Order korben?"),
    )
    facts = {"product": {"name": "Cotton Kurti", "price_minor": 85000}}
    body = c.post(
        "/v1/reply", json={"intent": "price_inquiry", "language": "banglish", "facts": facts}
    ).json()
    assert body == {
        "text": "Ji apu, Cotton Kurti er dam 850 taka. Order korben?",
        "provider": "fake",
        "language": "banglish",
        "model": "fake-model-1",
        "fallback_reason": None,
        "guardrail_violations": [],
        "variant": "base",
        "variant_fallback_reason": None,
    }


# ------------------------------------------------------------------------------------ embed -----
def test_embed(client: TestClient) -> None:
    r = client.post("/v1/embed", json={"texts": ["lal saree", "লাল শাড়ি", "kalo jeans"]})
    body = r.json()
    assert r.status_code == 200
    assert body["dim"] == 384 and body["model"] == "owletly-hash-384-v1"
    assert len(body["vectors"]) == 3 and all(len(v) == 384 for v in body["vectors"])
    again = client.post("/v1/embed", json={"texts": ["lal saree"]}).json()
    assert again["vectors"][0] == body["vectors"][0]


def test_embed_limits(make_client) -> None:
    c = make_client(Settings(max_embed_texts=2))
    assert_problem(c.post("/v1/embed", json={"texts": []}), 400, "validation_failed")
    body = assert_problem(c.post("/v1/embed", json={"texts": ["a", "b", "c"]}), 400, "validation_failed")
    assert body["errors"][0]["code"] == "too_many"


# ------------------------------------------------------------------------------------ voice -----
def test_voice_script(client: TestClient) -> None:
    order = {
        "order_number": "SO-7",
        "customer_name": "Karim",
        "shop_name": "Deshi Bazar",
        "items": [{"name": "Panjabi", "quantity": 1, "unit_price_minor": 150000}],
        "total_minor": 160000,
        "delivery_charge_minor": 10000,
        "address": "Agrabad, Chattogram",
    }
    r = client.post("/v1/voice/script", json={"order": order, "language": "bn"})
    assert r.status_code == 200, r.text
    body = r.json()
    assert body["ssml"].startswith("<speak") and body["xml_lang"] == "bn-BD"
    ids = [t["id"] for t in body["turns"]]
    assert ids[:5] == ["greeting", "identity_check", "read_order", "confirm_address", "confirm_order"]
    ask = body["turns"][1]
    assert ask["kind"] == "ask" and ask["expect"]["dtmf"] == {"1": "yes", "2": "no", "3": "agent"}


def test_voice_script_validation(client: TestClient) -> None:
    assert_problem(
        client.post("/v1/voice/script", json={"order": {"items": [{"quantity": -1}]}}),
        400,
        "validation_failed",
    )


# ------------------------------------------------------------------------------- stt / tts -----
def test_stt_and_tts_are_501_when_unconfigured(client: TestClient) -> None:
    assert_problem(
        client.post("/v1/stt", content=b"OggS....", headers={"content-type": "audio/ogg"}),
        501,
        "provider_not_configured",
    )
    assert_problem(client.post("/v1/tts", json={"text": "ধন্যবাদ"}), 501, "provider_not_configured")


# ------------------------------------------------------------------------- errors / security -----
def test_unknown_route_and_method_are_problems(client: TestClient) -> None:
    assert_problem(client.get("/v1/nope"), 404, "not_found")
    assert_problem(client.get("/v1/understand"), 405, "method_not_allowed")


def test_optional_api_key(make_client) -> None:
    c = make_client(Settings(api_key="test-shared-secret-not-real"))
    assert c.get("/healthz").status_code == 200  # probes stay open
    r = c.post("/v1/understand", json={"text": "hi"})
    assert_problem(r, 401, "unauthorized")
    assert r.headers["www-authenticate"] == "Bearer"
    assert_problem(
        c.post("/v1/understand", json={"text": "hi"}, headers={"Authorization": "Bearer wrong"}),
        401,
        "unauthorized",
    )
    ok = c.post(
        "/v1/understand", json={"text": "hi"}, headers={"Authorization": "Bearer test-shared-secret-not-real"}
    )
    assert ok.status_code == 200
    ok = c.get("/v1/info", headers={"X-API-Key": "test-shared-secret-not-real"})
    assert ok.status_code == 200


def test_body_size_limit(make_client) -> None:
    c = make_client(Settings(max_body_bytes=256))
    assert_problem(c.post("/v1/understand", json={"text": "x" * 1000}), 413, "payload_too_large")


def test_openapi_hidden_in_prod(make_client) -> None:
    assert make_client(Settings()).get("/openapi.json").status_code == 200
    assert make_client(Settings(env="prod", api_key="k" * 40)).get("/openapi.json").status_code == 404
