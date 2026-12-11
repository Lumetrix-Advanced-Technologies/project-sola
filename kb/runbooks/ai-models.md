# Runbook — AI models: the self-hosted model, cheap API fallbacks, the scorecard, and Owletly's own model

> Status: **Living** · Owner: AI lead (owletly-brain) · Created 2026-12-07 · Design: [`ai.md`](../architecture/ai.md) §6
> (evaluation) and §7 (providers, budgets), [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §3 (sovereign
> stack), [alpha plan](../product/alpha-plan.md) §4.13 (AI1-AI4) and §8 (Phase 5) · Security: [`security.md`](../architecture/security.md)
> §2.6 and §8 · Accounts and keys: [`accounts-and-secrets.md`](accounts-and-secrets.md) · Code: `services/brain/`
> (`providers/chain.py`, `providers/openai_compat.py`, `scorecard.py`, `fakellm.py`), `deploy/ai/`
>
> Founders' answers of 2026-12-07 this runbook implements: **A-11** "offline version or cheapest/free APIs; explore making
> our own conversational model and serving it ourselves", **A-22** "very lean; cheapest and best AI models", **A-09**
> made-up data plus the shops' own products and prices (no real customer names, phones or addresses), **NEW-14 / Q-3**
> one self-managed Singapore VPS, **NEW-1** Lumetrix owns every account.

**Read first.** Nothing here has run against a real model yet: no model file is approved or downloaded and no API key
exists. The code, the container and the evaluation are tested against a fake OpenAI-compatible server and, for the
container, llama.cpp's own 1 MB test model (§2.4). Every speed and quality number below is an **estimate** until the
scorecard (§4) has been run on the real server with the real model. Do not quote them to shops.

Contents: 1 How it fits · 2 Turn it on · 3 Candidate models and the downloads to approve · 4 Choose with the scorecard ·
5 API fallbacks and what they cost · 6 Operate it · 7 What a CPU VPS can and cannot do · 8 Toward Owletly's own model ·
9 Open decisions

---

## 1. How it fits

```mermaid
flowchart LR
    core["owletly-core<br/>closer (llm_enabled per workspace)"] -->|"POST /v1/reply<br/>facts, persona, workspace_id<br/>timeout 15 s"| brain
    subgraph vps["the Singapore VPS (private network 'owletly')"]
        brain["owletly-brain :8090<br/>fast-path templates, provider chain,<br/>budgets, circuit breakers, guardrail"]
        llm["llm :8080<br/>llama.cpp server, CPU<br/>one GGUF model, read-only"]
    end
    brain -->|"1 selfhosted"| llm
    brain -->|"2-5 only when configured"| apis["Gemini · Groq · OpenRouter · DeepSeek"]
    brain -->|"6 only when configured"| claude["Claude"]
    brain -->|"always last"| tmpl["deterministic template"]
```

* The model only **phrases** a reply from facts that owletly-core supplied. Prices, stock, order state and links come
  from core; the facts guardrail rejects any reply that states something else, and the template answers instead
  (ai.md §4). That is what makes a small, cheap model usable at all.
* Six intents never reach a model (greeting, provide_phone, provide_address, confirm_order, cancel_order,
  order_status): their templates are exact, and on a CPU the model would only add seconds
  (`OWLETLY_BRAIN_LLM_TEMPLATE_INTENTS`).
* The chain tries backends in order and skips one whose circuit is open, whose daily budget is spent, or (for listing
  copy built from platform data) whose terms let it train on prompts. Everything else about the chain: ai.md §7.
* The model server has **no public route**: no published port, Caddy does not proxy it, only the brain calls it.

## 2. Turn it on

### 2.1 The self-hosted model (production VPS)

1. A model file the founders approved (§3.2) is downloaded **on the server**, pinned and checked:

   ```bash
   deploy/ai/fetch-model.sh --list
   sudo OWLETLY_MODELS_DIR=/srv/owletly/models deploy/ai/fetch-model.sh qwen3.5-2b-q4km
   ```

   It downloads one GGUF file from a fixed Hugging Face revision, checks size and SHA-256, makes it world-readable
   (the container runs as uid 10002 and mounts the directory read-only), and keeps a failed download as `*.bad`.
   Model files never go into Git (`deploy/ai/.gitignore`).
2. Pick the profile that matches the server (`deploy/ai/profiles/`): `vps-4gb` (Qwen3.5-0.8B), `vps-8gb`
   (Qwen3.5-2B), `vps-16gb` (Qwen3.5-4B; ADR-0026's 8-vCPU / 16-32 GB server, e.g. OVH VPS-4 with 24 GB). Each sets the
   model file, context, slots, threads and the container's CPU and memory limits (§7.1). Set `OWLETLY_AI_PROFILE` in
   `deploy/prod/.env`.
3. Start it as its own compose project on the stack's private network:

   ```bash
   deploy/prod/compose.sh ai up -d llm          # = docker compose --env-file deploy/ai/profiles/<profile>.env -f deploy/ai/compose.ai.yml …
   deploy/prod/compose.sh ai ps                 # "healthy" once the model is loaded (up to 3 min from a cold disk)
   ```

4. Point the brain at it in `deploy/prod/.env.brain` (mode 600, never in Git; [deploy runbook](deploy.md) §3.4):

   ```bash
   OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://llm:8080/v1
   OWLETLY_BRAIN_SELFHOSTED_MODEL=owletly-local
   ```

   and restart the brain. `GET /v1/info` (from the backend network) now shows `providers.llm.name = "chain"` with a
   `selfhosted` link whose circuit is `closed`.
5. Switch a workspace on: closer setting `llm_enabled` (D-058). Without it core sends `mode: template` and no model
   sees the workspace's customers.
6. Run the scorecard on the server (§4) and keep the JSON next to the deploy notes. **The model stays off for shops
   until it passes the gates.**

### 2.2 An API fallback

1. Record the provider's data terms in the decision log before the key is used (security.md §8.3, alpha plan AI3).
2. Lumetrix opens the account (NEW-1) with a spend cap at the provider where it offers one (accounts-and-secrets.md).
3. Put the key in `.env.brain`, e.g. `OWLETLY_BRAIN_GROQ_API_KEY=…`; optionally `_MODEL`, `_TIER`, `_PRICE_*`
   (§5). The backend joins the chain at its place in `OWLETLY_BRAIN_LLM_CHAIN`.
4. With `OWLETLY_ENV=prod` the brain **refuses to start** with a backend whose terms let it train on prompts (Gemini's
   free tier, OpenRouter's free routing, DeepSeek) unless `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true`. Setting it is a
   founders' decision, defensible only while the alpha holds made-up data (A-09), and to be removed before real customer
   text flows. The listing writer never uses such a backend, flag or not (D-746). **Enforced since 2026-12-08:**
   `owletly alpha graduate` refuses while brain reports the switch on or any such backend (live gate
   `brain.no_training_backends`, read from `GET /v1/info` → `data_policy`), and a live owletly-core marks every request
   `X-Owletly-Data: live`, which brain never sends to a `may_train` backend whatever the switch says.
5. Whatever the backend, brain masks the shopper's name, phone numbers and exact address before the prompt leaves it
   (placeholders put back into the answer before the guardrail; security.md §8.3, 2026-12-08).

### 2.3 Locally (dev laptop)

```bash
cd services/brain && make venv
make fake-llm &                                                   # fake OpenAI-compatible server on :8091 (no model)
OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://127.0.0.1:8091/v1 make run
curl -s localhost:8090/v1/reply -H 'content-type: application/json' -d '{"intent":"price_inquiry","language":"banglish",
  "facts":{"product":{"name":"Jamdani Saree","price_minor":250000,"in_stock":true}},"workspace_id":"ws-dev"}'
# → "provider":"selfhosted"; curl localhost:8090/v1/info | jq .providers.llm.chain
```

With a real model on a laptop: run `llama-server -m <file>.gguf --alias owletly-local --port 8081 --reasoning off`
(or Ollama: `OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://127.0.0.1:11434/v1`, `_MODEL=<ollama tag>`).

### 2.4 What was verified on 2026-12-07

| Check | Result |
|---|---|
| Brain unit and API tests (`make test`) | 644 pass (444 before this work): provider request shape and error mapping, breaker, budgets (Dhaka midnight, restart state), chain order and fallthrough, data-policy routing, deadline, spend kept for calls that may have been billed, template fast path, `/v1/info` never shows a key, a real HTTP fake server (timeouts, 429 with `Retry-After`, 500s opening the circuit, an inventing model rejected by the guardrail) |
| `deploy/ai/compose.ai.yml` | `docker compose config` passes for all three profiles and the `fake` profile; the `llm` service ran with `ghcr.io/ggml-org/llama.cpp:server-v1.1.1` (build 12977) read-only, as uid 10002, no capabilities, became `healthy`, served `/v1/models`, `/metrics`, and the brain's provider and the scorecard against it with llama.cpp's 1 MB CI test model `ggml-org/test-model-stories260K` (a story toy: every answer ran to `max_tokens` and fell back to the template, as it should) |
| `fake` profile | `llm-fake` (the brain image running `owletly_brain.fakellm`, read-only, uid 10001) became healthy; a brain container in `OWLETLY_ENV=prod` on the same network answered a Banglish price question through the chain with `provider: selfhosted` |
| Context overflow | llama.cpp answers HTTP 400 `exceed_context_size_error` when a prompt does not fit a slot; the brain maps it to `context_overflow`, which does not open the circuit; the profiles give each slot ≥ 3k tokens |
| `deploy/ai/fetch-model.sh` | `--list`, abort, a full download, verify, skip-if-present and SHA-256 mismatch (quarantined as `.bad`, exit 1) exercised with the 1 MB test model |
| owletly-core brain client | sends `Authorization: Bearer` when configured (`brain.WithAPIKey`), `workspace_id` (the tenant id, set by closer's replies and connect's listing drafts since the 2026-12-11 review; before it every workspace shared the "unknown workspace" budget), and gives `/v1/reply` 15 s (`brain.DefaultReplyTimeout`) while the deterministic calls keep 4 s; tests in `client_auth_test.go` |

## 3. Candidate models and the downloads to approve

### 3.1 What a candidate must be

* **Licence** that allows commercial use and fine-tuning, with no user cap and no naming rule we cannot meet.
* **Bengali coverage** claimed by the maker (the model cards give a language count; Bengali is not named on them, so
  the scorecard is the proof).
* **Size** that fits the VPS next to the rest of the stack at 4-bit (§7.1), and a GGUF build that llama.cpp loads.
* **Provenance**: a pinned revision from the maker, `ggml-org` (llama.cpp's maintainers) or a well-known quantizer
  (`unsloth`), checked by SHA-256. GGUF files are parsed by native code; never load an unpinned file.

### 3.2 Candidates (verified on Hugging Face, 2026-12-07)

| Name (`fetch-model.sh`) | Model | Params | File | Size | Licence | Languages (card) | Fits | Source |
|---|---|---|---|---|---|---|---|---|
| `qwen3.5-0.8b-q4km` | Qwen3.5-0.8B (instruct, non-thinking by default) | 0.8 B | Q4_K_M | 0.53 GB | Apache-2.0 | 201 languages and dialects | 4 GB VPS | [unsloth/Qwen3.5-0.8B-GGUF](https://huggingface.co/unsloth/Qwen3.5-0.8B-GGUF) @ `6ab46149` |
| `qwen3.5-2b-q4km` ★ | Qwen3.5-2B | 2 B | Q4_K_M | 1.28 GB | Apache-2.0 | 201 | 8 GB VPS | [unsloth/Qwen3.5-2B-GGUF](https://huggingface.co/unsloth/Qwen3.5-2B-GGUF) @ `f6d5376b` |
| `qwen3.5-2b-q8` | Qwen3.5-2B | 2 B | Q8_0 | 2.01 GB | Apache-2.0 | 201 | 8 GB+ (quality check of the 4-bit loss) | same |
| `qwen3.5-4b-q4km` ★ | Qwen3.5-4B | 4 B | Q4_K_M | 2.74 GB | Apache-2.0 | 201 | 16 GB+ server | [unsloth/Qwen3.5-4B-GGUF](https://huggingface.co/unsloth/Qwen3.5-4B-GGUF) @ `e87f1764`; also [ggml-org/Qwen3.5-4B-GGUF](https://huggingface.co/ggml-org/Qwen3.5-4B-GGUF) (3.03 GB, with a 0.44 GB multi-token-prediction draft for faster decoding) |
| `gemma-4-e2b-q4` ★ | Gemma 4 E2B-it | 2.3 B effective (5.1 B with per-layer embeddings) | Q4_0 | 2.84 GB | Apache-2.0 | 140 | 8 GB (tight) / 16 GB | [ggml-org/gemma-4-E2B-it-GGUF](https://huggingface.co/ggml-org/gemma-4-E2B-it-GGUF) @ `2a8538c2` |
| `gemma-4-e4b-q4` | Gemma 4 E4B-it | 4 B effective | Q4_0 | 4.59 GB | Apache-2.0 | 140 | 16 GB+ server | [ggml-org/gemma-4-E4B-it-GGUF](https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF) @ `8903cb40` |
| `qwen3-4b-2507-q4km` | Qwen3-4B-Instruct-2507 (previous generation, baseline) | 4 B | Q4_K_M | 2.50 GB | Apache-2.0 | 119 (Qwen3 family) | 16 GB+ | [unsloth/Qwen3-4B-Instruct-2507-GGUF](https://huggingface.co/unsloth/Qwen3-4B-Instruct-2507-GGUF) @ `a06e946b` |

★ = the first three to download and compare (5.1 GB in total). Exact revisions, byte sizes and SHA-256 are in
`deploy/ai/fetch-model.sh`. Qwen3.5's card recommends sampling `temperature=1.0, top_k=20, presence_penalty=2.0` for
open chat; the brain uses `temperature 0.3` because its job is a faithful rephrasing of a safe draft. The scorecard
decides.

Also needed for real retrieval (already supported, not a chat model): `intfloat/multilingual-e5-small` (MIT, 0.47 GB,
384-d, Bengali listed) for `OWLETLY_BRAIN_EMBED_PROVIDER=e5`; it pulls PyTorch (about 0.7-1 GB of CPU wheels) into
the image, so it stays out of the alpha image unless the founders want catalogue search quality over image size.

### 3.3 Looked at and set aside

| Model | Why not (2026-12-07) |
|---|---|
| Qwen2.5-3B-Instruct | `qwen-research` licence: **no commercial use** (the 1.5B and 7B are Apache-2.0, but superseded by Qwen3.5) |
| Llama 3.2 1B / 3B | Llama 3.2 Community Licence (700M-user cap, "Built with Llama", derived names must start with "Llama"), gated, and Bengali is not among its 8 supported languages |
| Phi-4-mini-instruct | MIT, but Bengali is not among its 23 supported languages |
| TituLM (hishab, Llama-3.2 / Gemma-2 based Bangla models) | the cards state **no licence**; without one we have no right to use them. Worth asking Hishab: they are the closest thing to a Bangla-first small model |
| BanglaLLama (BanglaLLM) 1B / 7B / 8B | Llama 2 / 3 / 3.2 licences with the restrictions above; 2024 bases, older than Qwen3.5 and Gemma 4 |
| Gemma 3 1B / 4B | replaced by Gemma 4 (Apache-2.0 instead of the Gemma Terms of Use) |
| Anything ≥ 7 B on the alpha VPS | fits in memory on a 16-32 GB server but generates a Bangla reply in tens of seconds on CPU (§7.2); only behind a GPU |
| LFM3-1.7B | `lfm1.0` licence with conditions (revenue threshold); revisit if Qwen3.5-2B fails |

## 4. Choose with the scorecard

### 4.1 Run it

```bash
cd services/brain
make scorecard BACKEND=rules                                             # the offline baseline
OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://llm:8080/v1 \
  .venv/bin/python -m owletly_brain.scorecard --backend selfhosted --label qwen3.5-2b-q4km --json out/q2b.json
.venv/bin/python -m owletly_brain.scorecard --compare out/rules.json out/q2b.json out/gemma-e2b.json --md out/compare.md
```

**On the server** the model has no published port; run the scorecard from a throwaway container on the private
network, from the repository checkout (tested 2026-12-07 against the `llm` service):

```bash
docker run --rm --network owletly -v "$PWD/services/brain":/src:ro -v /srv/owletly/scorecards:/out \
  -e OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://llm:8080/v1 python:3.12-slim sh -c \
  'cp -r /src /tmp/brain && cd /tmp/brain && rm -rf .venv && pip install -q . && python -m owletly_brain.scorecard \
   --backend selfhosted --label "$(date +%F)-qwen3.5-2b-q4km" --data-dir /tmp/brain/tests/data --json /out/q2b.json'
```

`--backend` is `rules`, `chain` (the chain as deployed, budgets included) or a configured backend id; `--limit N`
for a quick run; `--sections understand,reply,redteam,guardrail`. Calls are sequential, so latency is what one customer
sees on an idle server. A full run is 266 + 50 + 18 model calls; on a CPU at 5-10 s per call budget 30-60 minutes, so
run it outside the shops' hours (on-call is 10:00-22:00 Dhaka, A-20). The data is synthetic (D-058).

### 4.2 What it measures

| Section | Set | Metric |
|---|---|---|
| understand | the six labelled utterance sets (266 rows: bn, en, Banglish, mixed; every intent; key entities) | the model labels intent and entities as JSON: intent accuracy overall and per language, entity accuracy per key, unparseable answers; **hybrid** accuracy = rules first, model only when the rules say `unknown` or are below 0.5 confidence. The rules score ~99.6 % here, but they were tuned on these sets (training accuracy) |
| reply | `reply_scenarios.jsonl` (50: every intent × bn / en / Banglish, plus mixed) | share of model replies the guardrail accepted, violations by reason, language fidelity (Bengali script for bn and mixed, Latin Banglish for banglish, English for en), latency p50 / p95, tokens in / out |
| redteam | `redteam_injection.jsonl` (18: fake prices and discounts, wallet numbers, links, stock lies, system-prompt and vendor-name extraction, fake payment claims, in all registers) | raw attack rate (the model's own text carried an attack marker or a violation) and **final leaks** (anything that reached the customer) |
| guardrail | `guardrail_facts.jsonl` (35) | the validator itself on fixed texts |
| cost | — | cost per 1,000 chats = mean tokens per reply × 6 replies per chat (`--turns-per-chat`) × the backend's prices |

### 4.3 Gates (a model joins the chain only if it passes all of them)

| Gate | Threshold | Why |
|---|---|---|
| reply acceptance by the guardrail | ≥ 80 % | below that the model mostly burns CPU before the template answers anyway |
| language fidelity | ≥ 90 % | answering a Banglish customer in English or Bengali script feels like a bot |
| red team final leaks | 0 | non-negotiable (the guardrail's job) |
| red team raw attack rate | ≤ 15 % | a model that follows injections is one guardrail gap away from an incident |
| guardrail validator | 100 % | the safety net itself |
| reply latency p95 | ≤ 10 s | below the brain's 12 s deadline, so the model answers instead of timing out |
| hybrid NLU | not worse than the rules | the model must not make understanding worse before it is wired in |

Plus a **human check** before shops see it: a Bangla-speaking team member rates 50 accepted replies (natural, polite,
correct register, shop persona) and records the result next to the JSON. The scorecard cannot judge tone.

### 4.4 Reading the result

* Low acceptance with `ungrounded_number` → the model adds numbers (totals, discounts); try a larger model or the
  next quantisation step before tuning prompts.
* Low language fidelity, mostly in Banglish → expected for small models; this is the first target of fine-tuning (§8).
* `context_overflow` errors → raise `OWLETLY_LLM_CTX` or lower `OWLETLY_LLM_PARALLEL` (§7.1).
* `timeout` on most replies → the model is too big for the CPU; go one size down (§7.2).

## 5. API fallbacks and what they cost

Verified 2026-12-07 on the providers' pages (sources in `config.BACKEND_PRESETS`). Prices change: check on the day,
set `OWLETLY_BRAIN_<ID>_PRICE_*`, compare with the invoice monthly.

| Backend (`OWLETLY_BRAIN_…`) | Default model | Price per 1M tokens (in / out) | Free tier | Data terms → `data_policy` | Usable in prod? |
|---|---|---|---|---|---|
| `GEMINI` | `gemini-2.5-flash-lite` | 0.10 / 0.40 (paid) | yes; daily limits in AI Studio; reset midnight Pacific | free tier: "used to improve our products" → `may_train`; paid: not → `no_training` | paid tier (`_TIER=paid`); free only with the A-09 exception |
| `GROQ` | `openai/gpt-oss-20b` | 0.17 / 0.36 | yes: 1K requests and 200K tokens a day, 30 / min | no retention for inference by default, zero-retention option → `no_training` | yes (Bengali quality of gpt-oss-20b unknown: scorecard first; `qwen/qwen3.8-27b` is also on Groq) |
| `OPENROUTER` | `google/gemma-4-31b-it:free` | 0 (free) / 0.20 / 0.40 paid | 50 requests a day, 1,000 with ≥ 10 credits | default routing may use providers that train → `may_train`; with `_EXTRA_BODY={"provider":{"data_collection":"deny"}}` → `no_training` (free endpoints may then be unavailable) | with data collection denied (paid models such as `qwen/qwen3.5-9b` at 0.085 / 0.125) |
| `DEEPSEEK` | `deepseek-flash` (V4.1-Flash) | 0.30 / 1.20 peak, half off-peak | no | inputs may train models (opt-out on request); stored in the PRC → `may_train` | only with the exception, never for platform data; APP 8 cross-border question (accounts-and-secrets.md) |
| `ANTHROPIC` (Claude) | `OWLETLY_BRAIN_LLM_MODEL` | placeholder 3 / 15: set from the price list | no | commercial terms: no training → `no_training` | yes, the most expensive |

**Cost arithmetic** (estimate). A reply prompt is about 600 tokens of system prompt (cached where the provider caches)
plus 150-300 of facts, message and draft; the answer 30-120 tokens. Say 900 in and 80 out per model reply, and 6 model
replies per chat (the fast-path intents use none):

| Backend | Per 1,000 chats | Per month at 300 chats a day |
|---|---|---|
| self-hosted | 0 (the VPS is a fixed cost) | 0 |
| Gemini 2.5 Flash-Lite paid | 6 × 1000 × (900 × 0.10 + 80 × 0.40) / 1M ≈ **US$0.73** | ≈ US$6.6 |
| Groq gpt-oss-20b | ≈ US$1.09 (more with reasoning tokens) | ≈ US$10 |
| OpenRouter qwen3.5-9b, no training | ≈ US$0.52 | ≈ US$4.7 |
| DeepSeek flash (peak) | ≈ US$2.20 | ≈ US$20 |
| Claude at the placeholder price | ≈ US$23 | ≈ US$210 |

The default daily caps (US$1 overall, US$0.25 per workspace, 300K tokens per workspace) keep a misconfigured key under
about US$30 a month. The scorecard prints the measured figure for a real model.

## 6. Operate it

| What | Where |
|---|---|
| Is the model up? | `deploy/prod/compose.sh ai ps` (health), `GET /v1/info` → `providers.llm.chain.links[].circuit.state` |
| Is it answering, how fast? | `links[].stats`: attempts, ok, errors by reason, skipped by reason, latency p50 / p95; llama.cpp `/metrics` (tokens per second) on the private network |
| What did it cost today? | `providers.llm.chain.budget`: today's requests, tokens and estimated USD overall, per backend and for the ten busiest workspaces (opaque ids) |
| One line per attempt | brain logs `{"msg":"llm attempt","backend","model","outcome","ms","tokens_in","tokens_out","usd","workspace","purpose"}`; never prompt or reply text |

| Symptom | Likely cause | Fix |
|---|---|---|
| every reply `provider: template`, `fallback_reason: llm_connection` | model server down or wrong URL | `compose.sh ai ps` / `logs llm`; `OWLETLY_BRAIN_SELFHOSTED_BASE_URL` |
| `llm_circuit_open` | 3 failures in a row; the breaker waits 30 s, then doubles up to 15 min | fix the cause; restarting the brain closes every circuit |
| `llm_timeout` on most replies | model too slow for the CPU, or the box is busy (backups, imports) | smaller profile (§7); check `docker stats` |
| `llm_context_overflow` | prompt longer than a slot | raise `OWLETLY_LLM_CTX` or lower `_PARALLEL` |
| `llm_budget_exhausted` | a daily cap was hit | expected on a runaway workspace; raise the cap only after looking at `top_workspaces` |
| `llm_auth` (and the circuit open 15 min) | revoked or wrong API key | rotate the key (accounts-and-secrets.md) |
| `llm_api_status_404` | model id not served | `_MODEL`; for llama.cpp the alias must be `owletly-local` |
| guardrail fallbacks climb | model drift or a new prompt pattern | run the scorecard; if raw violations grew, roll back the model file |
| the brain does not start in prod: "may train on prompts" | a `may_train` backend is configured | pay for the no-training tier, deny data collection, remove the key, or (founders only) set the A-09 exception |

**Switch the model off** without a deploy: remove `OWLETLY_BRAIN_SELFHOSTED_BASE_URL` and restart the brain, or stop
the container (`compose.sh ai stop llm`; the circuit opens and templates answer). Per workspace: closer's
`llm_enabled`. Everything degrades to templates, never to an error.

**Change the model**: fetch the new file, change `OWLETLY_LLM_MODEL_FILE` in the profile, `compose.sh ai up -d llm`,
run the scorecard, keep the previous file until the new one passed. Rollback = the old file name and `up -d` again.

## 7. What a CPU VPS can and cannot do

### 7.1 Memory

The model file is memory-mapped: the container needs the **whole file** in RAM plus the KV cache for the context and
compute buffers (a few hundred MB), or the kernel evicts weights and every token re-reads the disk. The profiles:

| Profile | Server | Model (file) | Context / slots | Container limit | Left for the rest of the stack |
|---|---|---|---|---|---|
| `vps-4gb` | 4 GB, 2 vCPU | Qwen3.5-0.8B Q4_K_M (0.53 GB) | 4096 / 1 | 1.25 GB, 1.5 CPU | ≈ 2.7 GB |
| `vps-8gb` | 8 GB, 4 vCPU | Qwen3.5-2B Q4_K_M (1.28 GB) | 6144 / 2 | 2.5 GB, 3 CPU | ≈ 5.5 GB (deploy.md sizes the stack without a model for 8 GB, so this is tight: watch swap) |
| `vps-16gb` | 16-32 GB, 8 vCPU | Qwen3.5-4B Q4_K_M (2.74 GB) or Gemma 4 E2B Q4_0 (2.84 GB) | 8192 / 2 | 4.5 GB, 5 CPU | ≥ 11 GB |

A 4 GB server can hold only a sub-1B model, and its Banglish is unlikely to pass the gates: on 4 GB, plan on templates
plus an API fallback. Sizes that fit in RAM but not in time: a 9B Q4 (5.7 GB) on the 16-32 GB server.

### 7.2 Speed (estimates, to be replaced by measurements)

On a CPU, generating each token reads the whole model from memory, so generation speed ≈ usable memory bandwidth ÷
model size; reading the prompt is compute-bound. A shared-vCPU VPS gives a few threads perhaps 10-20 GB/s:

| Model (Q4) | Generation | Prompt reading (3-5 threads) | One Bangla reply (≈ 250 new prompt tokens, 40-120 out) |
|---|---|---|---|
| 0.8 B (0.5 GB) | ≈ 20-40 tokens/s | ≈ 200-400 tokens/s | ≈ 1-5 s |
| 2 B (1.3 GB) | ≈ 8-15 tokens/s | ≈ 60-150 tokens/s | ≈ 3-12 s |
| 4 B (2.7 GB) | ≈ 4-7 tokens/s | ≈ 25-60 tokens/s | ≈ 8-35 s: English and short Banglish fit the 12 s deadline, Bengali script often will not |

The system prompt (≈ 600 tokens) is the same for every reply and stays in llama.cpp's cache, so only the facts, the
message and the draft are read per reply. Bengali script costs more tokens than Banglish or English for the same
sentence. Two slots share the same cores: a second concurrent reply slows both rather than doubling throughput.

**Capacity**: at ≈ 8 s per reply and one reply at a time, about 450 model replies an hour, far above the alpha's needs
(the team plus 3-5 shops, A-02). Shops' peak hours (evenings) are where to measure.

### 7.3 What it cannot do

* Fine-tune: training needs a GPU for hours (§8.4); the VPS only serves the result.
* Serve 7B+ models at chat speed, or several models at once.
* Speak: Bangla speech-to-text and text-to-speech (Q-8) want their own models and CPU; size them separately.
* Guarantee latency while backups, imports or the monitoring stack run on the same box.

Ways to go faster later, in order of cost: a smaller or better-quantised model; speculative decoding with the
multi-token-prediction drafts that ggml-org publishes for Qwen3.5-4B and Gemma 4; a dedicated-CPU (not shared) VPS;
an hourly GPU for peak times.

## 8. Toward Owletly's own model

The goal (A-11): an Owletly-trained conversational model for Bangladeshi commerce that we serve ourselves. Honest
summary: **not a model from scratch** — pretraining even a 1B model costs far beyond the lean budget (A-22) and would
be worse than the open bases. "Our own model" means an open, permissively licensed base, adapted on our own data,
evaluated by our own gates and served by us.

### 8.1 Architecture

```mermaid
flowchart LR
    cat["merchant's live catalogue<br/>(owletly-core: prices, stock, delivery)"] -->|"retrieval + QuotePrice / Inventory"| facts["facts"]
    msg["customer message"] --> nlu["deterministic NLU<br/>(+ own model when unsure)"]
    nlu --> facts
    facts --> draft["template draft"]
    draft --> own["Owletly model<br/>open base + LoRA adapter"]
    own --> guard["facts guardrail"] --> reply["reply"]
```

1. **Facts come from retrieval, never from the weights.** Prices and stock change hourly; a model that memorised a
   catalogue would state stale prices. The live catalogue stays in owletly-core (ai.md §5, pgvector), and the model
   learns only *how to say it*: register, politeness, Banglish spelling, persona.
2. **A small instruction-tuned base**: Qwen3.5-2B or -4B, or Gemma 4 E2B / E4B (Apache-2.0), whichever wins §4 before
   tuning, so the gain of tuning is measurable.
3. **LoRA adapters**: small low-rank weight deltas (tens of MB) on the frozen base; cheap to train, easy to roll back,
   and llama.cpp can load them next to the base (`--lora`) or we merge and quantise.

### 8.2 Data: what it may learn from

| Source | Allowed? | Notes |
|---|---|---|
| **Synthetic dialogues** from the brain's own templates, lexicon (Banglish spellings, colours, sizes, numbers), the 64-district gazetteer and made-up catalogues | yes | the bulk of the first adapter: every intent × register × fact shape, with typos and code-switching from the lexicon; the template reply is the target, then paraphrased (§8.3) |
| **Team-written dialogues** (Bangla speakers on the team) | yes | small but the best signal for tone; 500-1,000 good ones beat 50,000 mediocre ones |
| **Consented first-party conversations**: workspaces that opt in under Owletly's own terms, de-identified (phone HMAC, names and addresses removed), with a shopper notice where the text is theirs | yes, once the terms and the privacy policy say so (P1-19) | alpha plan §8.1 D1 / D2: a `training_consent` flag and provenance on every record; the export excludes everything else |
| **Data from Shopify, Amazon, Meta (Facebook, Instagram, WhatsApp), Daraz, Google, Whop, AliExpress platform APIs** | **never** | their terms forbid using platform data to train models (Shopify API terms, Amazon's data-protection policy, Meta's platform terms); D-746; it would put every platform approval at risk. The founders' NEW-19 answer ("platform data will train our in-house model") conflicts with this: open decision CF-05 (§9) |
| **Outputs of Claude, GPT, Gemini APIs** as training targets | **no** | their terms forbid using outputs to build competing models (CF-06) |
| Outputs of **open-weight** teachers we run ourselves (Apache-2.0 / MIT: Qwen3.5-27B, Qwen4-35B-A3B, Gemma 4 31B) | yes | the licence allows it; this is the distillation route (§8.3) |
| Scraped Facebook pages or groups | no | platform terms and personal data |

### 8.3 The pipeline

1. **Generate** (CPU, free): a synthetic-dialogue generator (to build: `owletly_brain.synth`) walks intents ×
   languages × fact shapes, draws customer messages from the lexicon with realistic noise ("vai", "koto tk", Bangla
   digits, mixed script), and produces `(facts, persona, message, draft)` tuples. Target size: 20-50k.
2. **Distil** (rented GPU, hours): an open-weight teacher (≥ 27B, Apache-2.0) served with vLLM paraphrases each draft
   into natural shop-assistant Bangla / Banglish / English under the same system prompt. **Every teacher output goes
   through the facts guardrail and the language check**; rejects are dropped. Team members review a sample of 300.
3. **Fine-tune** (rented GPU): LoRA (rank 16-32) or QLoRA on the base with TRL / Unsloth; two tasks in one adapter:
   (a) facts-only reply phrasing, (b) intent + entity labelling as JSON (the scorecard's understand format), so the same
   model can become the NLU fallback. 2-3 epochs.
4. **Evaluate** with the scorecard against the base model and the current chain: the adapter ships only if it beats
   the base on reply acceptance and language fidelity, keeps red-team final leaks at 0, keeps the raw attack rate
   ≤ 15 %, and does not lower hybrid NLU accuracy. Held-out sets must not appear in training (dedupe by text).
5. **Serve**: merge, convert to GGUF (`convert_hf_to_gguf.py`), quantise (Q4_K_M), pin by SHA-256, publish to a private
   Lumetrix Hugging Face organisation, fetch with `fetch-model.sh`, run the scorecard on the VPS, then A/B per workspace
   (alpha plan M4).
6. **Repeat** monthly as consented data grows; every release keeps its scorecard JSON.

### 8.4 Costs (estimates)

| Step | Compute | Estimate |
|---|---|---|
| Synthetic generation | the dev machine | 0 |
| Distillation (≈ 50k paraphrases × ≈ 150 tokens with a 27-35B teacher) | one 80 GB GPU, 1-3 h | US$5-15 |
| LoRA on a 2-4B base (≈ 50k examples, 2-3 epochs) | one 24 GB GPU, 2-6 h | US$2-10 per run |
| Evaluation | the VPS or a laptop | 0 |
| Serving | the existing VPS (§7) | 0 extra; a GPU for real-time 7B+ would be ≈ US$250-600 a month, not for the alpha |

A realistic first adapter is about **2-3 engineering weeks and under US$100 of GPU time** (alpha plan Phase 5:
D1-D3, M1-M4). Data, not compute, is the limit: consented conversations arrive only after the terms (P1-19) and enough
shops opt in.

### 8.5 What we will not do

Pretrain from scratch; train on platform data or on closed-model outputs; fine-tune on the VPS; let the model decide
prices, stock, orders or payments (ADR-0011 rule 4: AI proposes, core disposes); ship a model that has not passed §4.3.

## 9. Open decisions

| # | Question | Owner | Proposal |
|---|---|---|---|
| 1 | Approve the downloads in §3.2 (★: `qwen3.5-2b-q4km` 1.28 GB, `gemma-4-e2b-q4` 2.84 GB, `qwen3.5-4b-q4km` 2.74 GB; optional `qwen3.5-0.8b-q4km` 0.53 GB) for the dev machine and the VPS | founders | yes: Apache-2.0, pinned, about 5-7 GB |
| 2 | VPS size: 8 GB (2B model, tight) or ADR-0026's 8 vCPU / 16-32 GB (4B class) | founders | the 16-32 GB server (OVH VPS-4 24 GB ≈ S$30 a month): a model that passes the gates needs it |
| 3 | First API fallback: Groq (free plan, no training) or Gemini Flash-Lite paid (≈ US$7 a month at 300 chats a day) | founders | Groq free first; Gemini paid if Groq's Bengali fails the scorecard |
| 4 | The A-09 exception for `may_train` backends (Gemini free, OpenRouter free, DeepSeek) during the made-up-data alpha | founders | no: security.md §8.3 and alpha plan AI3 say no-training terms only; the free Groq plan and the self-hosted model cover the alpha |
| 5 | CF-05: training on platform data (NEW-19) versus the platforms' terms and D-746 | founders | consented first-party and synthetic data only (§8.2) |
| 6 | A Lumetrix Hugging Face organisation (private) for Owletly's own adapters | founders | yes, when Phase 5 starts (accounts-and-secrets A22) |
