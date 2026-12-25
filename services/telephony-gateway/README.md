# owletly-voice-gateway

Owletly's telephony gateway (beta A13): the service owletly-core's telephony `gateway` adapter
(`services/core/internal/integrations/telephony/gateway.go`) calls to place shield's Bengali confirmation calls, and the
Asterisk image it drives. Operations: [kb/runbooks/voice.md](../../kb/runbooks/voice.md). Compose:
`deploy/voice/compose.voice.yml`. No SIP trunk exists yet (gate G2): it is built and tested against a softphone, and
`shield.voice_enabled` stays off by default (D-1683).

## Why Asterisk

Asterisk 22 LTS, not FreeSWITCH:

* **ARI fits the job.** The Asterisk REST Interface is plain HTTP plus a WebSocket event stream: originate a call into a
  Stasis application, play audio, read DTMF, hang up. The control service is a small Go program on the standard library
  (no ESL client, no dialplan or Lua scripting per call); the call logic lives in Go, where it is unit tested against a fake.
* **Supply chain.** Both are in Alpine's main repository, so the image is the stack's pinned Alpine plus one package; no
  third-party container image and no vendor package repository (FreeSWITCH's upstream packages need a SignalWire token).
  Asterisk 22 is a long-term-support release with security fixes until 2029.
* **Small and lockable.** With `autoload = no` only the modules a call needs load (PJSIP, RTP, G.711, WAV, ARI): no
  manager interface, no voicemail, no other channel driver, no listener beyond SIP and ARI. The prompts reach Asterisk
  as files on a tmpfs volume it mounts read-only (its HTTP media cache never evicts, so it is not used).
* **One image, two roles.** The same image is the test softphone (an Asterisk user agent answering, recording and
  pressing keys), so the end-to-end test needs no third image.

## Layout

| Path | What |
|---|---|
| `cmd/owletly-voice-gateway` | the binary: `serve` (default), `check` (validate the configuration), `health` (the container's health check) |
| `internal/gateway` | the HTTP API, the call runner (render into `OWLETLY_VOICE_MEDIA_DIR`, originate, walk the script, hang up), the call store, quiet hours, caps, signed webhooks |
| `internal/ari` | the part of ARI the gateway uses (REST and the event stream) |
| `internal/ws` | a minimal RFC 6455 client for ARI's events (`wstest`: its server side, for tests) |
| `internal/speech` | text to 8 kHz speech: owletly-brain's `/v1/tts` (its Bangla voice, `OWLETLY_VOICE_TTS_VOICE` names one; the call records it as `brain:<provider>`), espeak-ng (Bengali and English), WAV decoding (PCM, float, G.711) and resampling; `testdata/brain_tts_simulator.wav` is the brain's TTS simulator answer (services/brain `test_speech.py` checks the same bytes) |
| `asterisk/` | the Asterisk image: `entrypoint.sh` renders `conf/{common,gateway,softphone}` from the environment into a tmpfs |
| `e2e/` | the end-to-end suite against the running slot (`deploy/voice/tests/e2e.sh`); `testdata/brain_script.json` is owletly-brain's script for a sample order; `testdata/recorded-call/` is one real call through the softphone (`call.wav`, µ-law, and `transcript.json`), written by `e2e.sh record` |

## API

| Request | Answer |
|---|---|
| `POST /calls`, `Authorization: Bearer <OWLETLY_VOICE_GATEWAY_API_KEY>`, `Idempotency-Key: <ref>`, body `CallRequest` (`to`, `language`, `turns` or `script`, `callback_url`, `max_duration_sec`) | `201` the call (`queued`); the same key again: `200` with that call (one key is one call, even when a retry carries a re-rendered script); the key with another number: `409`; `400` invalid; `422 quiet_hours` with `retry_at`; `429 busy`, `daily_limit`, `callee_limit` with `Retry-After`; `503 not_ready`, `trunk_not_configured`, `stopping` |
| `GET /calls/{id}` (bearer) | the call: `status` (`queued`, `ringing`, `completed`, `no_answer`, `busy`, `failed`), `outcome` (`confirmed`, `declined`, `address_changed`, `agent`, `wrong_person`, `unclear`), `dtmf`, `duration_sec`, `played`, `spoken_sec`, `reason`, `hangup_cause` |
| result webhook | `POST <callback_url>`, body the call, `X-Owletly-Signature: sha256=hex(HMAC-SHA256(OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET, body))`; retried with backoff, given up after a 4xx refusal (core polls `GET /calls/{id}` too) |
| `GET /healthz`, `GET /readyz` | alive; ARI connected, the trunk's state, calls in progress |

A `script` is owletly-brain's (`/v1/voice/script`): `say` turns are read, `ask` turns wait for a key mapped to an
answer (`expect.dtmf`), repeat once with the `reprompt`, then follow `next[answer]` or `next.no_input`; the `end` turn's
`outcome` is the call's (`cancelled` → `declined`, `address_change` → `address_changed`, `no_response` → `unclear`). Plain
`turns` (core's heuristic script) are read in order and the last asks for one key: 1 confirm, 2 cancel, 3 another address.

## Tests

```sh
go test -race ./...                   # unit tests (the e2e package skips without the slot, but checks the recorded call)
deploy/voice/tests/e2e.sh             # the slot with a softphone: real SIP calls, then core's adapter and shield suites,
                                      # then the gateway speaking with owletly-brain's voice (its TTS simulator, on the host)
deploy/voice/tests/e2e.sh record      # the same, and re-record e2e/testdata/recorded-call (commit both files)
```

`e2e/testdata/brain_script.json` was written from owletly-brain (`services/brain`):

```sh
.venv/bin/python -c 'import json; from dataclasses import asdict; from owletly_brain.voice import build_call_script
print(json.dumps(asdict(build_call_script({"order_number": "DT-000123", "shop_name": "রং বাজার", "customer_name": "রহিম",
  "items": [{"name": "শাড়ি", "quantity": 1}], "cod_amount_minor": 150000, "currency": "BDT", "payment_method": "cod",
  "address": "বাড়ি ১২, মিরপুর, ঢাকা"}, "bn"))["turns"], ensure_ascii=False, indent=1))'
```
