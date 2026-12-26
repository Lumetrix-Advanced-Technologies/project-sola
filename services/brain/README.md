# owletly-brain

The conversational brain of **owlKEEPER**, Owletly's AI sales agent ("your AI shopkeeper that never sleeps"), and
the voice-script generator for **owlERP Shield** (Bengali COD confirmation calls). Python 3.12+, FastAPI, port
**8090**. Settings use the `OWLETLY_BRAIN_*` prefix (D-738).
Replies and calls always speak for the merchant's shop (`persona.name`, `persona.shop_name`), never as Owletly (D-587).
Contract: `kb/architecture/00-architecture-contract.md` §9.

Built for Bangladeshi f-commerce chat: Bengali script, English, romanised Bengali ("Banglish"),
and any mix of them — Bangla digits (০-৯), BD phone formats, 64 districts, colour/size/quantity
words in all three registers.

* **Everything works offline.** NLU, template replies, embeddings and voice scripts are
  deterministic (no model downloads, no network). This is what dev and tests use.
* **An LLM is optional, and cheap.** `/v1/reply` can let a model phrase the reply: a **chain** of backends tried in
  order — a self-hosted OpenAI-compatible server (llama.cpp / Ollama / vLLM, `deploy/ai/compose.ai.yml`), cheap
  APIs (Gemini, Groq, OpenRouter, DeepSeek) and Claude — each optional, with daily budgets per workspace and overall,
  timeouts and circuit breakers; the template is always the last fallback. A fact guardrail rejects any reply that
  mentions a number, price, stock claim, promise or link that is not in `facts`, falling back to the template.
  Setup, model choice and costs: [`kb/runbooks/ai-models.md`](../../kb/runbooks/ai-models.md).

## Run

```bash
cd services/brain
make venv            # python3 -m venv .venv && .venv/bin/pip install -e '.[dev]'
make test            # ruff + pytest (prints the intent-eval confusion summary)
make run             # uvicorn on 127.0.0.1:8090 (Ctrl-C to stop)
make eval            # evaluation report over every labelled set in tests/data/
```

Without make: `.venv/bin/python -m owletly_brain` (or `.venv/bin/owletly-brain`), or
`.venv/bin/uvicorn owletly_brain.main:create_app --factory --port 8090`.

Docker: `make docker-build && docker run --rm -p 8090:8090 owletly-brain:dev`
(image: `python:3.12-slim`, runs as uid 10001, includes the `llm` extra).

## Environment

All service variables are prefixed `OWLETLY_BRAIN_` (contract §3); see `.env.example`.

| Variable | Default | Meaning |
|---|---|---|
| `OWLETLY_ENV` | `dev` | `prod` disables `/docs` and `/openapi.json` |
| `OWLETLY_BRAIN_HOST` / `OWLETLY_BRAIN_PORT` | `127.0.0.1` / `8090` | bind address (`0.0.0.0` in the image) |
| `OWLETLY_BRAIN_LOG_LEVEL` | `INFO` | JSON logs to stdout; message bodies are never logged |
| `OWLETLY_BRAIN_API_KEY` | – | if set, `/v1/*` requires `Authorization: Bearer <key>` (or `X-API-Key`) |
| `OWLETLY_BRAIN_LLM_PROVIDER` | `auto` | `auto` (every configured backend) · `chain` (same, fail fast if none) · `anthropic` (Claude only) · `none` |
| `OWLETLY_BRAIN_LLM_CHAIN` | `selfhosted,gemini,groq,openrouter,deepseek,anthropic` | order in which configured backends are tried |
| `OWLETLY_BRAIN_<ID>_BASE_URL` / `_API_KEY` / `_MODEL` | – | a backend joins the chain when its base URL (`SELFHOSTED`) or key is set; also `_TIMEOUT_S`, `_MAX_TOKENS`, `_TEMPERATURE`, `_EXTRA_BODY`, `_PRICE_IN_PER_MTOK`, `_PRICE_OUT_PER_MTOK`, `_DAILY_REQUESTS`, `_DATA_POLICY`, `_TIER` (defaults: `config.BACKEND_PRESETS`) |
| `OWLETLY_BRAIN_LLM_DEADLINE_S` | `12` | whole chain per request; owletly-core's reply timeout (15 s) is longer |
| `OWLETLY_BRAIN_LLM_BUDGET_{GLOBAL,WORKSPACE}_USD_PER_DAY` | `1.0` / `0.25` | estimated spend caps (paid backends only) |
| `OWLETLY_BRAIN_LLM_BUDGET_{GLOBAL,WORKSPACE}_TOKENS_PER_DAY` | `0` / `300000` | token caps (every backend; 0 = none) |
| `OWLETLY_BRAIN_LLM_BUDGET_UTC_OFFSET_H` / `_STATE_PATH` | `6` / – | budget day; optional JSON file that survives restarts |
| `OWLETLY_BRAIN_LLM_BREAKER_FAILURES` / `_COOLDOWN_S` / `_MAX_COOLDOWN_S` | `3` / `30` / `900` | circuit breaker per backend |
| `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN` | `false` | in `prod`, refuse backends whose terms let them train on prompts unless true (alpha's made-up data only: requests marked `X-Owletly-Data: live` never reach such a backend, and owletly-core's graduation refuses while it is on). **Stays unset** in `.env.example` and `deploy/prod/.env.brain` (D-1685; `deploy/prod/tests` and `doctor.sh` check it) |
| `OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS` | `greeting,provide_phone,provide_address,confirm_order,cancel_order,order_status` | always the template, never a model |
| `OWLETLY_BRAIN_LLM_LANGUAGES` | `bn,en,mixed` | customer languages a model may phrase; the others (Banglish by default, scorecard 2026-12-11) get the template |
| `OWLETLY_BRAIN_LLM_REPLY_PROMPT` | `draft` | what a model sees: `draft` (the safe draft only, never the facts or the customer's message: templates decide what is said, the model only how) or `facts` (the facts JSON, the message and the draft) |
| `ANTHROPIC_API_KEY` | – | adds Claude to the chain (standard Anthropic SDK variable) |
| `OWLETLY_BRAIN_LLM_MODEL` | `claude-sonnet-5-5` | Claude model id for chat replies |
| `OWLETLY_BRAIN_LLM_EFFORT` | `low` | `output_config.effort` (`low` keeps chat latency down) |
| `OWLETLY_BRAIN_LLM_MAX_TOKENS` | `16000` | cap incl. adaptive-thinking tokens (not a target) |
| `OWLETLY_BRAIN_LLM_TIMEOUT_S` | `15` | per request; 1 SDK retry; templates are the fallback |
| `OWLETLY_BRAIN_LLM_FALLBACKS` | `default` | server-side refusal fallback (`fallbacks: "default"`), `off` to disable |
| `OWLETLY_BRAIN_EMBED_PROVIDER` | `hash` | `hash` (deterministic) · `e5` (multilingual-e5-small) · `auto` |
| `OWLETLY_BRAIN_EMBED_MODEL` | `intfloat/multilingual-e5-small` | sentence-transformers model for `e5` (must be 384-dim) |
| `OWLETLY_BRAIN_AI_PROFILE` | empty | the server's AI profile (`deploy/ai/profiles`; compose passes `OWLETLY_AI_PROFILE`), reported in `GET /v1/info` → `deployment` with the newest committed model review for it (ops' System page; beta D4) |
| `OWLETLY_BRAIN_SELFHOSTED_OWN_BASE_URL` / `_MODEL` | – (`owletly-own`) | Owletly's own model (beta D5, D-1693): the second self-hosted backend `selfhosted_own` (compose.ai.yml `llm-own`); never a chain link, used only for `variant: own` while the adapter gate is open (below) |
| `OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256` | – | the SHA-256 of the merged GGUF `llm-own` serves (its pin in `deploy/ai/own-models.catalog`): the adapter gate counts only scorecards of that file; unset keeps the gate closed |
| `OWLETLY_BRAIN_SCORECARDS_DIR` | `scorecards/` (the image: `/opt/brain/scorecards`) | the committed scorecards and reviews (`scorecards/README.md`; `python -m owletly_brain.scorecards check`) |
| `OWLETLY_BRAIN_STT_PROVIDER` / `OWLETLY_BRAIN_TTS_PROVIDER` | `none` | speech providers: `none` (501), `selfhosted` (Owletly's own speech server: `_URL`, `_MODEL`, `_API_KEY`, `_TIMEOUT_S`; TTS also `_VOICE`, `_LANGUAGES`), `simulator` (tests; refused in prod) |
| `OWLETLY_BRAIN_DEFAULT_LANGUAGE` | `banglish` | language when a message has no letters (e.g. only `"2"`) |
| `OWLETLY_BRAIN_INTENT_MIN_SCORE` | `1.0` | evidence below this → `unknown` |
| `OWLETLY_BRAIN_MIXED_MINORITY_SHARE` | `0.2` | minority-script share for `mixed` |
| `OWLETLY_BRAIN_MAX_TEXT_CHARS` / `_MAX_EMBED_TEXTS` | `4000` / `256` | input limits |
| `OWLETLY_BRAIN_MAX_BODY_BYTES` / `_MAX_AUDIO_BODY_BYTES` | 1 MiB / 15 MiB | request body limits (413) |

## API (contract §9)

Errors are RFC 9457 `application/problem+json` in owletly-core's shape:
`{type: "urn:owletly:problem:<code>", title, status, detail, code, instance, errors?: [{field, code, message}]}`.
Validation → `400 validation_failed`; missing STT/TTS/LLM provider → `501 provider_not_configured`;
oversize body → `413 payload_too_large`; bad API key → `401 unauthorized`.

```bash
B=http://127.0.0.1:8090
curl -s $B/healthz
curl -s $B/v1/info                     # providers, models, intents, lexicon sizes, limits, data_policy
```

### `POST /v1/understand`

```bash
curl -s $B/v1/understand -H 'content-type: application/json' \
  -d '{"text": "vai lal dress ta koto taka? 2 ta lagbe, Mirpur 10 e delivery hobe"}'
# {"language":"banglish","normalized_text":"bhai lal dress ta koto taka? 2 ta lagbe, ...",
#  "intent":"price_inquiry","confidence":0.71,
#  "entities":{"phone":null,"address":null,"district":"Dhaka","division":"Dhaka","product_codes":[],
#              "quantity":2,"size":null,"color":"red"},
#  "sentiment":"neutral","sentiment_score":0.0,"language_confidence":0.97,"alternatives":[...]}

curl -s $B/v1/understand -H 'content-type: application/json' \
  -d '{"text": "আমার নাম্বার ০১৭১২৩৪৫৬৭৮", "context": {"previous_intent": "order_intent", "awaiting": "phone"}}'
```

* `language`: `bn` | `en` | `banglish` | `mixed`. `sentiment`: `positive` | `neutral` | `negative`
  (plus `sentiment_score` in [-1, 1]).
* `context` (optional) improves turn-taking: `previous_intent`, `awaiting`
  (`phone` | `address` | `confirmation` | `quantity` | `size` | `color`), `language`.
  E.g. a bare `"ji"` while `awaiting: "confirmation"` → `confirm_order`.
* Entities: phone → E.164 `+8801XXXXXXXXX`; quantity from digits, `2 ta`, `x2`, `ekta/duita/tinta`,
  `দুইটা`, `৩টা`; size `S…XXXL`, `FREE`, numeric `28–46`; colour canonical English; district canonical
  2018 spelling (Chattogram, Cumilla, Barishal, Jashore, Bogura) + `division`.

### `POST /v1/reply`

```bash
curl -s $B/v1/reply -H 'content-type: application/json' -d '{
  "intent": "price_inquiry", "language": "banglish",
  "facts": {"product": {"name": "Jamdani Saree", "code": "#A12", "price_minor": 250000, "in_stock": true},
            "delivery_charge_inside_dhaka_minor": 6000, "delivery_charge_outside_dhaka_minor": 12000},
  "persona": {"shop_name": "Rong Fashion", "honorific": "apu"},
  "message": "apu jamdani ta koto?"}'
# {"text":"Jamdani Saree (#A12) er dam 2,500 taka. Delivery charge Dhakar vitore 60 taka, Dhakar baire 120 taka. Order korben?",
#  "provider":"template","language":"banglish","model":null,"fallback_reason":null,"guardrail_violations":[]}
```

* Money in `facts` follows contract §5: `<name>_minor` integer paisa + `currency` (default BDT);
  plain `<name>` in major units is also accepted. Display uses lakh grouping (`1,25,000`).
* Reply languages: `bn`, `en`, `banglish`; `mixed` replies in Bengali script.
* `mode`: `auto` (Claude if configured, else template) · `template` · `llm` (501 if no LLM).
* `provider` is `template` or the backend that wrote the text (`selfhosted`, `gemini`, `groq`, `openrouter`,
  `deepseek`, `anthropic`); when the model's text is rejected, `fallback_reason` is `guardrail` (with
  `guardrail_violations`, e.g. `ungrounded_number:999`, `unsupported_promise`, `unsupported_policy:cash_on_delivery`,
  `unsupported_action:shipped`, `meta_talk`, `persona_name_misuse`, `draft_fact_dropped:2500`, `wrong_language`,
  `echoes_customer`, `garbled_text`, `added_greeting`) or `llm_<reason>` (`llm_timeout`,
  `llm_rate_limited`, `llm_connection`, `llm_circuit_open`, `llm_budget_exhausted`, `llm_context_overflow`, …).
* `workspace_id` (optional, opaque tenant id) keys the per-workspace daily LLM budget.
* `variant` (optional, `base` default | `own`; closer's flag `closer.llm_variant`): `own` asks for Owletly's own model,
  which answers only while the adapter gate is open (`GET /v1/info` → `deployment.own_model.gate`); otherwise the base
  answers and `variant_fallback_reason` says why (`own_model_not_served`, `own_model_gate_closed`). The response's
  `variant` is `own` only when the own model wrote the text; when it was asked and did not (an error, its breaker, the
  budget, or the guardrail refused its answer) it is `base` with `own_model_failed`. A reply the routing sends to the
  template before any model is asked (template mode, a fast-path intent in `OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS`, a
  language outside `OWLETLY_BRAIN_LLM_LANGUAGES`) is `base` with `template_path`: no part of the A/B.
* Full facts schema: see the docstring at the top of `src/owletly_brain/reply.py`.

### `POST /v1/embed`

```bash
curl -s $B/v1/embed -H 'content-type: application/json' -d '{"texts": ["লাল শাড়ি", "lal shari"]}'
# {"model":"owletly-hash-384-v1","dim":384,"vectors":[[...384 floats...],[...]]}
```

Always 384-dim, L2-normalised (cosine = dot product). Store `model` next to each vector: vectors from
`owletly-hash-384-v1` and `intfloat/multilingual-e5-small` are not comparable. `input_type`
(`query` | `passage`) only matters for e5.

### `POST /v1/voice/script`

```bash
curl -s $B/v1/voice/script -H 'content-type: application/json' -d '{
  "language": "bn",
  "order": {"order_number": "SO-1042", "customer_name": "Riya", "customer_phone": "01712345678",
            "shop_name": "Rong Fashion",
            "items": [{"name": "Jamdani Saree", "quantity": 2, "color": "red"}],
            "delivery_charge_minor": 6000, "total_minor": 506000, "payment_method": "cod",
            "address": {"line": "House 12, Road 5", "area": "Mirpur 10", "district": "Dhaka"},
            "support_phone": "01811111111"}}'
```

Returns `{turns[], ssml, language, xml_lang}`. Turns: `greeting → identity_check → read_order →
confirm_address → confirm_order → closing_{confirmed|cancelled|address_change|wrong_person|agent|no_response}`.
Each `ask` turn has `expect: {type: "yes_no", dtmf: {"1": "yes", "2": "no", "3": "agent"}, speech: {...},
timeout_s, max_retries}` and `next: {yes, no, agent, no_input}`; each `end` turn has an `outcome`.
Per-turn `ssml` is SSML 1.1 (`<speak>`, `<break>`, `<say-as interpret-as="telephone">`); the top-level
`ssml` strings the happy path together with `<mark name="<turn id>"/>` for previews. Quantities and
money are spoken as Bengali words (`দুইটি`, `পাঁচ হাজার ষাট টাকা`), displayed with Bangla numerals.

### `POST /v1/stt`, `POST /v1/tts`

Provider-gated (beta A13 part 2, [ADR-0032](../../kb/adr/0032-telephony-gateway-and-bangla-speech.md)): `501
provider_not_configured` with `none`, `501 language_not_supported` for a language the voice does not speak (the voice
gateway's espeak-ng then speaks), `503 provider_unavailable` when the speech server fails.
STT accepts raw `audio/*` bytes (`?language=bn`) or JSON `{audio_base64, content_type, language}`;
TTS accepts JSON `{text | ssml, language, voice?}` and returns `audio/wav` (16-bit PCM mono) with
`X-Owletly-TTS-Provider` naming the voice.

## Quality

* **Provider scorecard** — `python -m owletly_brain.scorecard --backend rules|chain|selfhosted|gemini|… --json out.json`
  (or `make scorecard BACKEND=selfhosted LABEL=qwen3.5-2b SCORECARD_ARGS="--keep-text"`) runs the labelled sets below
  plus `reply_scenarios.jsonl` (50 replies, every intent × bn / en / Banglish / mixed), `redteam_injection.jsonl`
  (22 injections) and `guardrail_facts.jsonl` (58 validator cases) against a backend and reports accuracy per
  language, guardrail acceptance (overall and on the model path), the model's own language fidelity and fact recall,
  red-team leaks, latency per language, tokens and cost per 1,000 chats, with pass/fail gates (D-1125);
  `--compare a.json b.json` puts candidates side by side, `--keep-text` records every answer for the human review and
  `--recheck card.json` replays recorded answers through today's guardrail. `../../deploy/ai/eval-model.sh <profile>
  <file.gguf>` scores a model file in the production llama.cpp container under a server profile's limits and records
  its peak memory. Results of 2026-12-11: [ai-models runbook §4.5](../../kb/runbooks/ai-models.md).
  `python -m owletly_brain.fakellm` is a fake OpenAI-compatible server for tests and dry runs (no model).
* **Committed scorecards and the CI gate** (beta D3, D4) — the runs that decide a model live in Git under
  [`scorecards/`](scorecards/README.md), one folder per run with its JSON and the Bangla reviewer's `REVIEW.md`
  (`OWLETLY_EVAL_SCORECARDS=services/brain/scorecards deploy/ai/eval-model.sh …` writes both;
  `python -m owletly_brain.scorecards new-review card.json` makes the sheet). `make scorecard-gate` is what CI's
  `brain-scorecard` workflow runs on pull requests touching this package (`src/owletly_brain/**`), `pyproject.toml` or
  the data sets: the rules floor with `--fail-on-gates`, then `make scorecards-check` (every run valid, every recorded
  answer replayed through today's guardrail: no new violation, no blocked answer now let through unreviewed, no
  red-team leak, no recorded answer whose scenario is gone from the data sets). `--recheck card.json --strict` is the same replay for one file, exit 1 on a regression.
* **Owletly's own model** (beta D5 part 2, D-1693; [ai.md §7.5](../../kb/architecture/ai.md), [ai-models runbook
  §8.7](../../kb/runbooks/ai-models.md)) — `python -m owletly_brain.synth generate --seed 7 --rows 30000 --out …` makes
  the synthetic corpus (every intent × bn / en / Banglish / mixed × fact shape, deduplicated against `tests/data`, no
  personal data by construction, with a manifest; `synth check` re-verifies a file, `--corpus` the team-written one,
  `synth distil` paraphrases with an open-weight teacher listed in `synth.TEACHER_MODELS`, on a host Owletly runs:
  private, or named with `--teacher-host`, never an API vendor or hosted inference service); `python -m owletly_brain.recipe plan
  ../../training/recipe.toml` checks the LoRA recipe, its data and the GPU budget (the GPU run is `training/`).
  `owletly_brain.ownmodel` is the adapter interface (`ServedOwnModel`, backend `selfhosted_own`; `SimulatedOwnModel`,
  `scorecard --backend own-sim`) and the adapter gate: closed unless the newest committed, reviewed own-model run of
  the served file (`OWLETLY_BRAIN_SELFHOSTED_OWN_SHA256`) beats the current path, the base model's newest accepted
  review on the profile or else the rules floor (`scorecard --compare BASE.json OWN.json --gate`; `scorecards check`
  reports it).
* **Bangla speech** (beta A13 part 2; [kb/runbooks/voice.md §9](../../kb/runbooks/voice.md)) — `python -m
  owletly_brain.speech_eval generate` makes `tests/data/speech_bn.jsonl` (180 synthetic rows from synth and the call
  scripts, with a manifest); `run --tts … --stt … --channel phone` speaks, sends through the phone line (8 kHz G.711)
  and recognises every row, and gates word accuracy (≥ 0.85 over the set, ≥ 0.80 per kind of row); `transcribe` scores a
  recogniser on the recorded call (`../telephony-gateway/e2e/testdata/recorded-call`); `check-reports` checks the
  committed server runs in `speech-evals/`.

* `tests/data/eval_utterances.jsonl` — 98 labelled utterances (33 bn, 32 en, 33 Banglish/mixed)
  covering all 14 intents with key entities; `test_eval.py` asserts accuracy ≥ 0.85 and prints a
  confusion summary at the end of every pytest run.
* `holdout_`, `challenge_` and `blind_utterances.jsonl` — extra sets (held-out phrasing, hard
  slang/typos, and a set written after the rules were frozen). Note: misses on all three were later
  used to fix rules, so treat their current 100% as *training* accuracy; their first-run scores are
  recorded in the engineering log (blind 0.976, holdout 0.970, challenge 0.792).
* `fresh_utterances.jsonl` (45, all intents, bn/en/Banglish/mixed) — measured **before** any tuning:
  45/45. `hard_utterances.jsonl` (25: "pp", "kto tk", "parcel ashlo na", "হাতে পাইনি", "do u deliver
  outside dhaka?") — **14/25 = 0.56 untuned** (misses fell to `unknown`); the lexicon gaps were then
  fixed, so its current 24/25 is training accuracy. Known remaining confusion: "taka ferot din, ar
  kinbo na" (refund + won't buy again) → `cancel_order` instead of `complaint`. Expect real traffic to
  sit between those two numbers until the rules are calibrated on exported conversations.
* Unit tests: `test_entities.py` (phones incl. Bangla digits/+880, quantities, sizes, colours,
  codes, all 64 districts in English + Bengali, addresses), `test_lang_normalize.py`,
  `test_intents_sentiment.py` (context boosts, calibration), `test_reply.py` (every intent × language
  template is grounded; a fake LLM inventing a price/stock claim is rejected; Anthropic request shape
  with an injected fake client), `test_embed.py`, `test_voice.py` (turn graph, DTMF, Bengali number
  words, well-formed/escaped SSML), `test_api.py` (TestClient: shapes, problem+json, auth, limits),
  `test_config.py` (`.env.example` parses into valid settings).
* Latency: deterministic `/v1/understand` p50 ≈ 0.2 ms in-process and ≈ 1 ms over HTTP with uvicorn
  (test asserts < 10 ms through the full ASGI stack).

## Extending

**Fine-tuned Bengali SLM for NLU.** Keep the response contract and add a second classifier behind
`nlu.understand`: e.g. a BanglaBERT / XLM-R-base fine-tune on the closed intent set, served via
ONNX Runtime. Run both, use the model's intent when its calibrated confidence beats the rule
confidence, and keep the rules for entities (they are exact). Train on real conversations exported
from owlKEEPER (with PII scrubbed), and grow `tests/data/*.jsonl` as the regression gate.

**Different LLM for replies.** Any OpenAI-compatible endpoint needs no code: add a preset to
`config.BACKEND_PRESETS` (or point `OWLETLY_BRAIN_SELFHOSTED_BASE_URL` at it). Anything else implements the
`LLMProvider` protocol in `providers/llm.py` (`name`, `model`, `available`, `async generate(system=, user=) ->
LLMResult`) and is wired in `providers/chain.build_provider_for`. The guardrail (`guardrail.py`, run by `reply.py`) applies to every
provider — do not bypass it. Run the scorecard before and after.

**Bangla speech (STT and TTS).** `selfhosted` speaks the OpenAI audio dialect to a server Owletly runs
(`POST …/audio/speech`, `POST …/audio/transcriptions`): any OpenAI-compatible speech server in front of a Bangla
VITS-family voice or a Whisper-class recogniser needs no code (model licences: voice.md §9.2). A speech vendor's API is not an option: a customer's
voice, name and address go only to Owletly's own servers (D-1685; the brain refuses a vendor or hosted-inference URL,
and in prod a non-private one). Before a provider leaves `none` in production it passes the word-accuracy gates on the
synthetic Bangla set (`python -m owletly_brain.speech_eval run …`, `make speech-eval`; word accuracy ≥ 0.85 through
the phone line) and the run is committed under `speech-evals/` ([kb/runbooks/voice.md](../../kb/runbooks/voice.md) §9).
Messenger/WhatsApp voice notes are usually OGG/Opus or AAC/MP4; Whisper-class servers decode them. Pipe the
transcript into `/v1/understand`.

**Real embeddings.** `pip install -e '.[e5]'` and `OWLETLY_BRAIN_EMBED_PROVIDER=e5` switches to
`intfloat/multilingual-e5-small` (384-dim, same pgvector column). Re-embed stored vectors — the
`model` field tells you which ones are stale.
