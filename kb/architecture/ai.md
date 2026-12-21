# owletly — AI architecture (owletly-brain and the closer agent, owlKEEPER)

> **Renamed to owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), [ADR-0024](../adr/0024-full-rename-to-owletly.md)).** The AI sales agent is the heart of **owlKEEPER**; its service is `owletly-brain` (Python package `owletly_brain`). The agent speaks as the shop's assistant, never as owletly (§4.2, §4.3).

> Status: **Living** · Owner: AI lead (owletly-brain) with Closer and Shield leads · Created 2026-11-18
> Binding: contract §9 (API, closed intent set, facts-only guardrail) and ADR-0011. This document explains
> the design, the guardrails, evaluation, provider and cost strategy, and the Bengali voice pipeline.
> Implementation lives in `services/brain/` (Python package `owletly_brain`) and in owletly-core
> `internal/integrations/brain` + `internal/modules/closer`.

Contents: 1 Principles · 2 Architecture · 3 Understanding pipeline · 4 Replies and guardrails ·
5 Retrieval · 6 Evaluation · 7 Provider strategy, cost and caching · 8 Bengali voice pipeline ·
9 Operations · 10 Open questions

---

## 1. Principles

1. **AI proposes, core disposes.** owletly-brain classifies, extracts and phrases; owletly-core owns state, prices,
   stock, orders, payments and risk decisions (ADR-0011 rule 4).
2. **Facts-only commerce.** No price, discount, stock level, delivery charge, date, phone number, wallet
   number or URL appears in a reply unless owletly-core supplied it in `facts` (D-039).
3. **Always works offline.** A deterministic multilingual fallback answers every endpoint without network
   or keys; dev and CI are deterministic and free.
4. **Bengali-first, mixed-language native.** Bengali script, Banglish (romanised Bengali), English and mixed
   messages are all first-class inputs; replies mirror the customer's register.
5. **Untrusted input everywhere.** Customer text, voice transcripts and merchant-authored content are data,
   never instructions (security.md §8).
6. **Measured, not assumed.** Every model, prompt or lexicon change runs the evaluation harness (§6) and
   reports the numbers in the PR.

## 2. Architecture

```mermaid
flowchart LR
    subgraph core["owletly-core"]
        closer["closer module<br/>conversation state, inbox, handoff"]
        shield["shield module<br/>voice confirmation"]
        stockm["stock module<br/>catalog, embeddings"]
        bclient["integrations/brain client<br/>timeouts, retries, local heuristic fallback"]
    end
    subgraph brain["owletly-brain (FastAPI :8090, stateless)"]
        api["HTTP API<br/>/v1/understand, /v1/reply, /v1/embed,<br/>/v1/voice/script, /v1/stt, /v1/tts, /v1/info"]
        nlu["Deterministic NLU<br/>normalise, language id, lexicon intents,<br/>entity extractors, gazetteer, sentiment"]
        llm["LLM provider adapter<br/>(Anthropic when configured)"]
        guard["Guardrail validator<br/>numbers, currency, dates, phones, URLs vs facts"]
        templ["Template replies<br/>bn, en, banglish"]
        emb["Embedders<br/>hash (offline) or multilingual-e5-small (384-d)"]
        voice["Voice script builder<br/>turns + SSML, disclosure line"]
    end
    llmext["LLM provider API"]

    closer --> bclient
    shield --> bclient
    stockm --> bclient
    bclient -->|"HTTP + OWLETLY_BRAIN_API_KEY"| api
    api --> nlu
    api --> llm
    api --> guard
    api --> templ
    api --> emb
    api --> voice
    llm --> llmext
```

| Endpoint (contract §9) | Deterministic path | LLM path (when enabled) |
|---|---|---|
| `POST /v1/understand` `{text, locale_hint?, context?}` | normalise → language id → lexicon/rule intent scoring → entity extractors | only when deterministic confidence is low: structured-output classification constrained to the closed intent set; result re-validated |
| `POST /v1/reply` `{intent, language, facts{}, persona?}` | template per intent × language filled from `facts` | phrasing by the LLM from `facts` only, then the guardrail validator; violation → template |
| `POST /v1/embed` `{texts[]}` → `{model, dim: 384, vectors}` | `hash` embedder (deterministic, offline, lower quality) | `e5` local model (`intfloat/multilingual-e5-small`, 384-d) — not an external API |
| `POST /v1/voice/script` `{order, language}` → `{turns[], ssml}` | template script with disclosure and DTMF prompts | optional LLM polishing of non-factual phrasing, guardrail-checked |
| `POST /v1/stt`, `/v1/tts` | — | provider-gated; `501` when unconfigured |
| `GET /v1/info` | providers, models, versions, fallback state | — |

owletly-core's brain client has its own minimal heuristic fallback (contract §8) for when owletly-brain itself is
unreachable (e.g. phone regex + "order"/"dam" keywords), so closer degrades rather than stops.

## 3. Understanding pipeline

### 3.1 Steps

1. **Normalise:** Unicode NFC; strip zero-width characters except the ZWJ/ZWNJ that Bengali conjuncts need;
   Bengali digits `০–৯` → ASCII for extraction (original kept for display); collapse repeated punctuation and
   elongations ("pleeeease"); lower-case Latin.
2. **Language id** → `bn` (Bengali script dominant), `en`, `banglish` (Latin script with Bengali lexicon hits),
   or `mixed` (minority script share ≥ `OWLETLY_BRAIN_MIXED_MINORITY_SHARE`, default 0.2). Messages without letters
   (only digits/emoji) use `OWLETLY_BRAIN_DEFAULT_LANGUAGE` (default `banglish`).
3. **Intent scoring** against lexicons per language (Bengali, Banglish transliteration variants, English).
   Below `OWLETLY_BRAIN_INTENT_MIN_SCORE` → `unknown`. Confidence is mapped from the top and runner-up scores into
   [0.05, 0.99] and is calibrated on the evaluation sets (ECE reported, §6).
4. **Entities:** `phone` (E.164 via local patterns `01…`, `+880…`, `880…`, Bengali digits; final
   normalisation in core with `contracts.NormalizePhone`), `address` and `district` (gazetteer of 64 districts,
   Bengali/English names and common misspellings), `product_codes` (merchant code formats, live codes like
   `C12`), `quantity`, `size`, `color` (e.g. *lal* red, *kalo* black, *sada* white, *nil* blue).
5. **Sentiment** (`positive|neutral|negative`) — feeds complaint routing and handoff.

### 3.2 Intents (closed set, contract §9)

| Intent | Typical signals (examples) | Core action (closer) |
|---|---|---|
| `greeting` | "assalamu alaikum", "hi", "আসসালামু আলাইকুম" | greet; offer catalog |
| `product_inquiry` | "ei panjabi ta ache?", photo + "eta" | search catalog (`SearchProducts`, retrieval §5) |
| `price_inquiry` | "dam koto", "price?", "দাম কত" | `QuotePrice` → reply with facts |
| `availability` | "M size ache?", "stock ase?" | `Inventory.Available` → reply |
| `order_intent` | "order korbo", "nibo", "confirm koren" | collect details, issue checkout link (`Links.IssueOrderLink`) |
| `provide_phone` | a phone number | validate, upsert contact (`Contacts.UpsertByPhone`) |
| `provide_address` | district/thana/road text | store draft address; quality `q` later in shield |
| `confirm_order` | "ha", "thik ache", "yes" in a confirming context | advance the conversation state; never creates an order by itself |
| `cancel_order` | "cancel", "lagbe na" | route to order cancellation flow (pre-dispatch only) |
| `order_status` | "parcel kothay", "kobe pabo" | `Orders.GetOrder` + tracking facts |
| `complaint` | negative sentiment + issue words | human handoff, priority |
| `human_handoff` | "manush er sathe kotha bolbo", "agent" | assign to inbox, pause bot for the conversation |
| `smalltalk` | "kemon achen" | brief template, steer back |
| `unknown` | low score | clarify once, then handoff |

Adding an intent changes the contract (ADR required). Context (`context.last_intent`, conversation stage) is
passed by closer so that "ha" after a quote means `confirm_order`, not `smalltalk`.

### 3.3 Conversation state (closer, in core)

```mermaid
stateDiagram-v2
    [*] --> browsing
    browsing --> quoting: price_inquiry or availability
    quoting --> collecting_details: order_intent
    browsing --> collecting_details: order_intent
    collecting_details --> checkout_sent: phone and address captured, link issued
    checkout_sent --> ordered: sales.order.pending_verification for this conversation
    checkout_sent --> collecting_details: customer changes items
    ordered --> support: order_status or complaint
    browsing --> handoff: human_handoff, complaint, or repeated unknown
    quoting --> handoff: human_handoff or complaint
    collecting_details --> handoff: human_handoff or complaint
    handoff --> browsing: agent releases conversation
    support --> browsing: new purchase intent
```

The model never moves this state on its own; closer moves it from validated intents and events.

## 4. Replies and guardrails

### 4.1 `facts` contract

Closer assembles `facts` from ports and settings only, e.g.

```json
{
  "products": [{"name": "Khadi Panjabi", "sku": "PJ-12", "variant": "M", "price_minor": 115000, "currency": "BDT",
                "available": true, "rule": "eid_2027"}],
  "delivery": {"inside_dhaka_minor": 6000, "outside_dhaka_minor": 12000, "eta_days": "2-3"},
  "checkout_url": "https://pay.example.test/c/eyJ2IjoxLC4uLn0.abc",
  "merchant": {"name": "Dhaka Threads"}
}
```

Money in `facts` is minor units; brain formats it for the language (`৳1,150`, Bengali digits optional by
tenant locale). Facts are scoped to this tenant and conversation.

### 4.2 Prompt structure (LLM path)

* **System:** role ("sales assistant for {merchant}"), tone/persona, the rules (facts-only, never invent,
  never promise discounts, hand off on complaints), output format. No secrets; assumed public. The agent speaks **as the
  shop's assistant** (D-587, D-669, D-670): the persona name and the shop name come from the workspace's closer settings
  (`persona_name` empty means "<shop name> assistant"), and the prompt forbids the agent to introduce itself as owletly or owlKEEPER.
* **Facts block:** JSON from §4.1, labelled as reference data.
* **Conversation:** the last N turns (default 10) as user/assistant messages; customer text only in user
  positions; retrieved snippets (§5) labelled as untrusted reference text.
* **Output:** plain text, max length per channel; no Markdown/HTML.

### 4.3 Validator (always on, both paths)

1. Extract numeric expressions (Latin and Bengali digits, words like "hajar"/"শ" where practical), currency
   markers (`৳`, `tk`, `taka`, `টাকা`, `BDT`), percentages, dates/durations, phone numbers and URLs.
2. Every extracted value must match a value derivable from `facts` (exact amount in any supported formatting,
   listed dates/ETAs, the merchant's published contact, the issued checkout URL).
3. Reject on any unsupported value, on wallet numbers or payment instructions not in facts, on prohibited
   phrases (e.g. "fraud" in customer-facing text — PRD v2 brand voice), on **naming the vendor** (violation
   `vendor_named`: owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR or the former name Sola, unless the word comes from
   `facts` or the persona; test `test_guardrail_rejects_vendor_name`, D-670), or on length overflow → use the
   template reply for the same intent and record `brain_guardrail_rejections_total{reason}`.
4. Core re-checks the URL and amounts before sending (defence in depth).

### 4.4 Handoff

Triggers: `human_handoff`, `complaint`, negative sentiment twice, `unknown` twice in a row, guardrail rejection
twice in a conversation, or the merchant's "always handoff" rules. Closer assigns the conversation to the inbox
and pauses automated replies for that conversation until an agent releases it.

## 5. Retrieval

* **What is embedded:** products (name, description, attributes, variants), merchant FAQs/policies, optionally
  past resolved Q&A. Tables owned by the source module (`stock.product_embeddings`,
  `closer.knowledge_chunks`), tenant tables under RLS (ADR-0004).
* **Schema:** `embedding vector(384)`, `embedding_model text`, `content_hash text`; HNSW
  (`vector_cosine_ops`) above ~10k rows per table (D-038).
* **Generation:** asynchronous jobs (`stock.embed_product`, `closer.embed_knowledge`) on create/update events;
  model change ⇒ re-embed job; never compare vectors from different models.
* **Query:** hybrid — cosine top-k (k = 8) filtered by SQL (tenant via RLS, `available`, season/event via
  `QuotePrice`) and re-ranked by lexical overlap (pg_trgm) for product codes and Banglish spellings.
* **Use:** retrieved items become candidates; their prices/stock still come from `QuotePrice`/`Inventory` into
  `facts` (retrieved text never supplies numbers).
* **Offline:** the `hash` embedder keeps search working in dev/CI with lower recall; production uses `e5`
  (local model, no per-call cost).

## 6. Evaluation

### 6.1 Offline harness

`python -m owletly_brain.evaluation <file.jsonl> [...]` (`services/brain/src/owletly_brain/evaluation.py`) runs the
NLU on labelled rows `{id, lang, text, intent, context?, entities?}` and reports overall and per-language intent
accuracy, the confusion pairs, entity exact-match accuracy, confidence calibration (ECE) and latency.

| Set (`services/brain/tests/data/`) | Purpose | Rule |
|---|---|---|
| `eval_utterances.jsonl` | development set, tuned against | may be edited with lexicon changes |
| `holdout_utterances.jsonl` | regression gate | never tuned against; changes need review |
| `blind_utterances.jsonl` | periodic blind check | written by someone other than the lexicon author |
| `challenge_utterances.jsonl` | hard cases: mixed script, typos, sarcasm, code-switching | tracked separately |
| *planned* `guardrail_facts.jsonl` | reply validator: LLM-stub outputs with unsupported figures/URLs | 100 % must be rejected |
| *planned* `redteam_injection.jsonl` | prompt-injection attempts in bn/en/Banglish (security.md §8) | 0 policy violations |

### 6.2 Gates (per PR touching lexicons, prompts, models or validator)

* Holdout intent accuracy does not drop by more than 1 point overall or 3 points in any language.
* Entity accuracy does not drop; phone extraction precision stays ≥ 0.99.
* Guardrail and red-team sets: zero violations.
* Fallback p95 latency < 50 ms per message; numbers pasted into the PR description.

### 6.3 Online metrics

`brain_fallback_ratio`, guardrail rejection rate, handoff rate, unknown-intent rate, conversation →
checkout-link → order conversion, agent edit rate on suggested replies, complaint rate. Labelled samples from
production (with consent, PII-scrubbed) are added to `eval`/`holdout` quarterly.

## 7. Provider strategy, cost and caching

### 7.1 Providers

| Capability | Default (dev/CI) | Production (when configured) |
|---|---|---|
| Understand | deterministic NLU | deterministic first; LLM classification only below confidence threshold |
| Reply | templates | LLM phrasing from facts, validator, template fallback |
| Embed | `hash` | `e5` (`intfloat/multilingual-e5-small`, 384-d, local) |
| Voice script | templates | templates (+ optional LLM polish) |
| STT / TTS | none (`501`) | provider-gated Bengali STT/TTS (§8) |

* The LLM provider is Anthropic Claude when `ANTHROPIC_API_KEY` is set and `OWLETLY_BRAIN_LLM_PROVIDER` is
  `auto`/`anthropic`; the model id is configuration (`OWLETLY_BRAIN_LLM_MODEL`), reported by `GET /v1/info`,
  never hard-coded in core (D-062). Effort, max tokens and timeout are settings (`OWLETLY_BRAIN_LLM_EFFORT`,
  `OWLETLY_BRAIN_LLM_MAX_TOKENS`, `OWLETLY_BRAIN_LLM_TIMEOUT_S`).
* Provider errors, timeouts or refusals fall back to templates within the same request.
* Tenant control (D-058): closer setting `llm_enabled` (default off for new tenants until they accept the
  data-processing terms) — customer text never reaches an external LLM otherwise.
* A self-hosted Bengali model can be added later as another provider behind the same interface.

### 7.2 Cost controls

| Lever | Mechanism |
|---|---|
| Deterministic fast paths | greetings, phone/address capture, price/availability with a single matching product use templates — no LLM call |
| Confidence gating | LLM classification only when deterministic confidence < threshold |
| Caching | `understand` results cached by `hash(tenant, normalised text, context stage)` for 24 h; reply phrasing cached by `hash(intent, language, facts, persona)` for 1 h (Redis, tenant-prefixed) |
| Prompt caching | stable system prompt and persona placed first so the provider's prompt cache applies |
| Budgets | per-contact rate limit (security.md §9); per-tenant daily token budget setting; on exhaustion → templates + ops metric |
| Small outputs | channel-specific max lengths; low effort for chat replies |
| Local embeddings | `e5` runs in-process; no per-call cost |
| Visibility | `brain_llm_tokens_total{tenant,direction,model}`, cost per conversation in pulse (later) |

Prices change; budgets are expressed in tokens and reviewed monthly against invoices rather than hard-coded
currency amounts.

## 8. Bengali voice pipeline (shield voice confirmation)

```mermaid
sequenceDiagram
    autonumber
    participant SH as shield (job per attempt)
    participant B as owletly-brain
    participant TEL as telephony gateway
    actor C as Customer

    SH->>B: POST /v1/voice/script {order facts, language bn}
    B-->>SH: turns[] + SSML (disclosure, order summary, DTMF prompts)
    SH->>TEL: PlaceCall(script, callback, idempotency key order:attempt)
    TEL->>C: call (outside quiet hours)
    TEL->>C: TTS: disclosure, merchant name, items, total due, "press 1 to confirm, 2 to cancel, 3 to change address"
    C-->>TEL: DTMF 1 / 2 / 3, or speech
    opt speech or address change (STT configured)
        TEL->>B: POST /v1/stt (audio)
        B-->>TEL: transcript
        TEL->>B: POST /v1/understand {transcript, context confirm_call}
        B-->>TEL: confirm_order, cancel_order, or provide_address + entities
    end
    TEL-->>SH: signed result webhook {outcome, digits, transcript?}
    SH->>SH: advance verification state machine (fraud-scoring.md §10)
```

* **DTMF first:** keypresses are robust on noisy lines and low-end phones; speech is optional and only used
  when STT is configured and the customer speaks.
* **Disclosure:** every call opens with an automated-call disclosure naming the merchant (PRD v2 §8.6;
  telecom rules confirmed with the telephony partner); calls respect quiet hours (21:00–09:00 tenant time).
* **Script facts:** the script includes only order facts from core (items, total due, delivery area); the same
  validator applies.
* **TTS:** pre-rendered audio per template segment where the provider supports it (cost and latency), dynamic
  segments (amounts, merchant name) synthesised per call; Bengali numerals read as words.
* **STT:** provider-gated (`OWLETLY_BRAIN_STT_PROVIDER`); transcripts are untrusted input and never shown to other
  customers; recordings off by default (retention 90 days if enabled — security.md §6.3).
* **Outcomes:** `confirmed`, `address_corrected`, `declined`, `no_answer`, `busy`, `failed`, `unclear`.
* The same STT path serves voice notes sent in chat (closer), followed by `/v1/understand`.

## 9. Operations

| Item | Detail |
|---|---|
| Health | `GET /healthz`; `GET /v1/info` (providers, models, fallback state); `GET /ops/v1/system` shows brain status |
| Metrics | `brain_requests_total{endpoint,provider}`, `brain_latency_seconds{endpoint}`, `brain_fallback_ratio`, `brain_guardrail_rejections_total{reason}`, `brain_llm_tokens_total`, `brain_llm_errors_total{kind}` |
| Alerts | fallback ratio > 20 % for 15 min while a key is configured (ADR-0011); guardrail rejections > 5 % of LLM replies for 30 min; LLM error rate > 10 % |
| Kill switches | closer kill switch stops automated replies (messages still persisted); flag to force deterministic mode globally or per tenant |
| Brain env (as implemented) | `OWLETLY_ENV`, `OWLETLY_BRAIN_LOG_LEVEL`, `OWLETLY_BRAIN_LLM_PROVIDER` (auto/anthropic/none), `OWLETLY_BRAIN_LLM_MODEL`, `OWLETLY_BRAIN_LLM_MAX_TOKENS`, `OWLETLY_BRAIN_LLM_EFFORT`, `OWLETLY_BRAIN_LLM_TIMEOUT_S`, `OWLETLY_BRAIN_LLM_FALLBACKS`, `ANTHROPIC_API_KEY`, `OWLETLY_BRAIN_EMBED_PROVIDER` (hash/e5/auto), `OWLETLY_BRAIN_EMBED_MODEL`, `OWLETLY_BRAIN_STT_PROVIDER`, `OWLETLY_BRAIN_TTS_PROVIDER`, `OWLETLY_BRAIN_DEFAULT_LANGUAGE`, `OWLETLY_BRAIN_INTENT_MIN_SCORE`, `OWLETLY_BRAIN_MIXED_MINORITY_SHARE`, `OWLETLY_BRAIN_API_KEY`, `OWLETLY_BRAIN_MAX_BODY_BYTES`, `OWLETLY_BRAIN_MAX_AUDIO_BODY_BYTES`, `OWLETLY_BRAIN_MAX_TEXT_CHARS`, `OWLETLY_BRAIN_MAX_EMBED_TEXTS` |

## 10. Open questions

| Question | Owner | Due |
|---|---|---|
| Which Bengali STT/TTS providers meet quality and data-residency needs? | AI lead | before H1 voice pilot |
| Zero-retention / no-training terms with the LLM provider | AI lead + legal | before enabling `llm_enabled` for pilot tenants |
| Image understanding ("eta koto?" + product photo) — vision model or catalog image embeddings? | AI lead | H1 planning |
| Per-tenant fine-tuned lexicons (merchant slang, product nicknames) | Closer lead | after pilot data |
