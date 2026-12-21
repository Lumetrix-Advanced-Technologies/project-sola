---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "AI lead"]
consulted: ["Closer lead", "Shield lead", "Live lead"]
informed: ["All engineers"]
supersedes: ["PRD v1 §System Architecture C (fine-tuned SLMs, separate AI Sales Agent service)"]
tags: [ai, nlp, llm, python, voice]
---

# ADR-0011: owletly-brain — a Python AI service with a provider abstraction, Claude as primary provider when configured, a deterministic multilingual fallback, and price/stock guardrails

## Context and Problem Statement

Owletly's AI capabilities — understanding Bengali, English, Banglish and mixed messages; replying in the
customer's register; extracting phone/address/district/product codes; embeddings for retrieval; Bengali
voice scripts, STT and TTS — need the Python ML ecosystem. PRD v1 proposed fine-tuned small language
models and an "AI Sales Agent (Py/Go)" service. Fine-tuning requires labelled Bengali commerce data we
do not have yet; a hard dependency on any external LLM would make dev/test non-deterministic, cost
money on every CI run, and take the agent down when the provider is unreachable. The single most
damaging AI failure in commerce is the model **inventing a price, discount or stock level**. How do we
structure the AI layer?

## Decision Drivers

* Quality on Bengali/Banglish conversational commerce from day one.
* Deterministic, offline, free operation for dev, CI and degraded production (provider outage).
* No hallucinated commercial facts (price, stock, delivery charge, discounts).
* Provider portability (cost, data-residency, outages); no vendor lock-in in owletly-core.
* Cost control at chat volumes (thousands of messages/day per large merchant).
* Clear boundary: owletly-core owns business state and decisions; the AI service is stateless.

## Considered Options

* Separate stateless **Python FastAPI service "owletly-brain"** with a provider abstraction (Claude primary when `ANTHROPIC_API_KEY` is set; deterministic rule-based fallback always available) and guardrails
* LLM calls embedded directly in Go (owletly-core) with no separate service
* Fine-tuned self-hosted SLM (PRD v1) as the only engine
* Third-party chatbot platform

## Decision Outcome

Chosen option: **owletly-brain**, a stateless Python 3.12 FastAPI service (port 8090, API in contract §9),
because it isolates the Python ecosystem, keeps business logic in owletly-core, works offline through a
deterministic fallback, and allows provider switching per deployment without touching Go code.

Key rules:

1. **Closed intent set** (contract §9): `greeting, product_inquiry, price_inquiry, availability,
   order_intent, provide_phone, provide_address, confirm_order, cancel_order, order_status, complaint,
   human_handoff, smalltalk, unknown`. Adding an intent is a contract change (ADR).
2. **Provider abstraction**: `Understand`, `Reply`, `Embed`, `VoiceScript`, `STT`, `TTS` behind
   interfaces; `GET /v1/info` reports active providers/models. Claude is primary for understand/reply
   when `ANTHROPIC_API_KEY` is configured; the deterministic fallback (keyword/regex lexicons for
   Bengali script, Banglish transliterations and English; phone/district/address extractors; templated
   replies) serves when no key is set, on provider error/timeout, or when ops forces it.
   owletly-core's `integrations/brain` client also contains a minimal local heuristic fallback for when
   owletly-brain itself is unreachable (contract §8).
3. **Guardrail — facts-only commerce**: `/v1/reply` receives `facts{}` assembled by owletly-core
   (prices from `contracts.Catalog.QuotePrice`, availability from `contracts.Inventory`, delivery
   charges from settings). The reply must not state any price, discount, stock quantity, delivery
   charge or date that is not in `facts`; a post-generation validator extracts numbers/currency
   expressions (Bengali and Latin digits) and rejects/repairs replies containing unsupported figures,
   falling back to the template reply.
4. **AI proposes, core disposes**: the AI never creates orders, changes prices or approves risk. It
   returns structured intents/entities; owletly-core validates and acts (closer → sales/checkout ports).
5. **Customer text is untrusted input** (prompt-injection — security.md §8): it is placed only in
   delimited user-content positions, never in system instructions; tool access is not given to the LLM.
6. Embeddings: `/v1/embed` returns 384-dim vectors with a `model` id (ADR-0004); the fallback embedder is
   deterministic (hash-based) so dev search works offline, with lower quality.

### Consequences

* Good, because dev/CI need no API key and produce deterministic results; production survives provider outages.
* Good, because the worst commercial hallucination (wrong price) is structurally prevented and tested.
* Good, because providers can change (Claude model upgrades, a self-hosted Bengali model later) behind the same API.
* Bad, because an extra service to deploy and monitor; network hop adds latency (target p95 < 1.5 s for
  `/v1/reply` with LLM, < 50 ms fallback).
* Bad, because the fallback is noticeably less fluent; ops must see when it is active (metric
  `brain_fallback_ratio`).
* Bad, because LLM cost scales with traffic; requires caching and routing controls (ai.md §7).

### Confirmation

* owletly-brain pytest suite: intent classification golden set (bn / en / Banglish / mixed) for the
  fallback; extraction tests (phones in Bengali digits `০১৭…`, districts, sizes/colours); guardrail tests
  where an LLM stub emits an unsupported price and the validator rejects it.
* Contract tests between owletly-core `integrations/brain` and owletly-brain (request/response shapes of contract §9).
* Offline evaluation harness (ai.md §6) run before changing model/prompt; results recorded in the PR.
* Ops: `GET /ops/v1/system` shows brain status and provider; alert when fallback ratio > 20 % for 15 min
  while a key is configured.

## Pros and Cons of the Options

### owletly-brain (Python, provider abstraction, fallback, guardrails)

* Good, because ecosystem fit, isolation, offline determinism, portability.
* Bad, because one more service; cross-language contract to maintain.

### LLM calls directly from Go

* Good, because no extra hop.
* Bad, because the Python NLP/speech ecosystem (tokenisers, Bengali text normalisation, STT/TTS SDKs,
  embedding models) is unavailable; mixes AI churn into the core release train.

### Self-hosted fine-tuned SLM only (PRD v1)

* Good, because data stays in-house, low marginal cost.
* Bad, because no labelled data yet, GPU operations, and quality risk at launch. Kept as a future
  provider behind the same abstraction once data exists.

### Third-party chatbot platform

* Good, because fastest demo.
* Bad, because no control over guardrails, data, Bengali quality, or integration with our ledger/stock;
  undermines the AI-native differentiation.

## More Information

* Contract §9. AI architecture: `kb/architecture/ai.md`. Security: `kb/architecture/security.md` §8.
* Decision log: D-012, D-038, D-039.
