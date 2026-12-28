# Runbook: the voice gateway (automated confirmation calls)

> Status: **Living** · Owner: Shield lead with Platform · Created 2026-12-26 (beta A13 part 1) · Updated 2026-12-26 (A13 part 2:
> the Bangla voice and recogniser, §9; the recorded call, §6; turning voice on, §7; [ADR-0032](../adr/0032-telephony-gateway-and-bangla-speech.md))
> Code: [`services/telephony-gateway/`](../../services/telephony-gateway/README.md) · Compose: `deploy/voice/compose.voice.yml` ·
> Design: [ai.md §8](../architecture/ai.md) · Module: [shield](../architecture/modules/shield.md) · Decisions: D-1683 (voice off by
> default, the manual call queue ships), D-1676 (platform credentials in `.env`), D-1685 (self-hosted only, no paid API fallback)

Owletly's voice gateway places shield's Bengali confirmation calls: Asterisk (the SIP engine) and `owletly-voice-gateway`
(the small control service owletly-core's telephony `gateway` adapter calls). It is built and tested against a softphone;
**no SIP trunk exists yet** (gate G2: a BTRC-licensed IPTSP), so `shield.voice_enabled` stays **off** by default and every
voice-confirm order waits in the manual call queue (click-to-call, "mark as called"). Nothing in this runbook turns voice
on for a workspace; §7 says what does, once a trunk is contracted.

Contents: 1 What runs where · 2 The trunk (G2) · 3 Secrets and first start · 4 Settings · 5 Network, NAT and a real trunk ·
6 Tests (the softphone) · 7 Turning voice on · 8 Operations and troubleshooting · 9 The Bangla voice and recogniser

## 1. What runs where

```mermaid
flowchart LR
    core["owletly-core<br/>shield voice job<br/>telephony gateway adapter"]
    gw["voice-gateway :8070<br/>owletly-voice-gateway<br/>POST /calls, GET /calls/{id}"]
    ast["voice-asterisk<br/>Asterisk 22 LTS (PJSIP, ARI)"]
    trunk["IPTSP SIP trunk<br/>(gate G2)"]
    phone["customer's phone"]
    brain["owletly-brain<br/>/v1/tts (when configured, §9)"]
    speech["Owletly's speech server<br/>(Bangla TTS, a server step)"]
    core -->|"Bearer OWLETLY_VOICE_GATEWAY_API_KEY<br/>Idempotency-Key = order:voice:n"| gw
    gw -->|"ARI REST + events<br/>(network voice_ctl, internal)"| ast
    media[("voice_media (tmpfs)<br/>the call's rendered prompts")]
    gw -->|"writes"| media
    media -->|"read-only"| ast
    gw -->|"TTS, optional"| brain
    brain -.->|"OpenAI audio dialect"| speech
    ast -->|"SIP + RTP (network voice_sip)"| trunk --> phone
    gw -->|"signed result webhook<br/>X-Owletly-Signature"| core
```

| Container | Image | Networks | Writes |
|---|---|---|---|
| `voice-asterisk` | `owletly-local/owletly-voice-asterisk:1`, built here from `services/telephony-gateway/asterisk` (Alpine's Asterisk 22 on the stack's pinned Alpine) | `voice_ctl` (internal), `voice_sip` (egress to the trunk) | tmpfs only |
| `voice-gateway` | `owletly-local/owletly-voice-gateway:1`, built here from `services/telephony-gateway` (Go, standard library only; espeak-ng) | backend (`owletly`, alias `voice-gateway`), `voice_ctl` | `voice_state`: one 0600 JSON record per call, 7 days; `voice_media` (tmpfs, read-only in Asterisk): each call's prompts, removed when it ends |

Both run as non-root users, with read-only root filesystems, every capability dropped and no new privileges; **no port is
published**. The project is its own (`owletly-voice`), on the stack's backend network, like the AI slot.

A call, step by step: shield asks owletly-brain for the script (`/v1/voice/script`: greeting, identity, order, address,
confirmation, closings; Bangla), posts it to the gateway with the order's idempotency key; the gateway renders every
prompt to 8 kHz audio first (owletly-brain's `/v1/tts` when it has a voice, espeak-ng's Bengali voice otherwise) into
`voice_media`, dials
through the trunk, and once the customer answers walks the script: each question waits for a key (1 yes, 2 no, 3 a
person), repeats once with the reprompt, and ends in the closing turn's outcome. It hangs up, stores the result and posts
it, signed, to `/hooks/shield/telephony`; shield's `applyCallResult` moves the order on (`confirmed` → ready for dispatch,
`declined` → cancelled, `address_changed` without an address, `agent`, `wrong_person` → the manual queue with the reason,
no answer / busy / unclear → the next attempt). Core also polls `GET /calls/{id}` when no webhook arrives.

## 2. The trunk (G2)

Automated calls need a SIP trunk from a BTRC-licensed IPTSP (accounts-and-secrets.md, the SIP trunk row; only ISP
licensees can hold the licence, KYC may need a local customer, D-1675). Until it is contracted:

* `OWLETLY_SIP_HOST` stays empty: Asterisk starts without a trunk, `GET /readyz` says `"trunk":"not_configured"` and
  `POST /calls` answers `503 trunk_not_configured`;
* `shield.voice_enabled` stays off (D-1683) and orders wait in the manual queue.

What to ask the IPTSP for, besides the login: the host and port (a port skips the NAPTR/SRV lookups), whether the trunk
wants a REGISTER (`OWLETLY_SIP_REGISTER=1`), whether it answers OPTIONS pings without a challenge (`OWLETLY_SIP_QUALIFY`),
the caller id it will present, the number format it dials (`OWLETLY_VOICE_DIAL_FORMAT`: `e164` or `national`), its codecs
(G.711 a-law / µ-law), whether it needs our public address in SDP (`OWLETLY_VOICE_EXTERNAL_ADDRESS`), its source IPs for
the firewall, and its written calling rules (hours, disclosure, consent) for the decision log.

## 3. Secrets and first start

Every value goes in `deploy/prod/.env` (D-1676); the template lists them empty (`.env.example` §5.7 for the credentials).

| Variable | What | How |
|---|---|---|
| `OWLETLY_VOICE_GATEWAY_URL` | the gateway as core reaches it | `http://voice-gateway:8070` |
| `OWLETLY_VOICE_GATEWAY_API_KEY` | core's bearer key at the gateway | `openssl rand -hex 32` |
| `OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET` | signs the results (HMAC-SHA256) | `openssl rand -hex 32`, different from the key |
| `OWLETLY_VOICE_GATEWAY_CALLER_ID` | the trunk number the customer sees (optional) | from the IPTSP |
| `OWLETLY_VOICE_ARI_PASSWORD` | the gateway's login at Asterisk's ARI (never leaves `voice_ctl`) | generated by `deploy/prod/gen-secrets.sh` with the other internal secrets (`.env.example` §3; `--check` holds it to the 16-128 of `A-Z a-z 0-9 . _ ~ -` Asterisk takes) |
| `OWLETLY_SIP_HOST`, `_USERNAME`, `_PASSWORD` | the trunk's login | from the IPTSP (G2) |

```sh
deploy/prod/gen-secrets.sh --check                 # the voice gateway's block is all or nothing, formats checked
deploy/prod/compose.sh voice build                 # both images, from this checkout
deploy/prod/compose.sh voice up -d
deploy/prod/compose.sh voice ps                    # both healthy
deploy/prod/compose.sh restart core-api core-worker   # core reads OWLETLY_VOICE_GATEWAY_* at start
```

Core's telephony `gateway` adapter uses the platform credentials for every workspace with no gateway of its own (no
`base_url` in shield's credentials): all of them or none, so a workspace's own gateway never receives Owletly's key and
no workspace setting can change the caller id on Owletly's trunk (`integrations.platformCredentialsFor`). Rotation: set a
new key or secret in `.env`, then restart the voice project and core together (the gateway accepts one key at a time).

## 4. Settings

Defaults are in `deploy/voice/compose.voice.yml`; set a variable in `.env` to change one.

| Variable | Default | Meaning |
|---|---|---|
| `OWLETLY_VOICE_QUIET_HOURS` / `_TIMEZONE` | `21:00-09:00` / `Asia/Dhaka` | no call starts inside (`422 quiet_hours` with `retry_at`); shield's own quiet hours apply first, and a refusal is not an attempt: shield schedules the same attempt again at `retry_at` (at most a day ahead; after three such refusals the order waits in the manual call queue and the attempt's token hold is freed) |
| `OWLETLY_VOICE_MAX_DURATION_SECONDS` | 180 | the cap on any answered call (shield's `voice_max_duration_seconds` may lower it, never raise it; Asterisk's `TIMEOUT(absolute)` backs it up) |
| `OWLETLY_VOICE_RING_SECONDS` | 30 | ringing before `no_answer` |
| `OWLETLY_VOICE_ALLOWED_PREFIXES` | `+8801` | destinations the gateway dials (Bangladeshi mobiles only: no premium or international number, whatever core sends) |
| `OWLETLY_VOICE_MAX_CONCURRENT` | 4 | lines at once (`429 busy` beyond) |
| `OWLETLY_VOICE_MAX_CALLS_PER_DAY` / `_PER_NUMBER` | 500 / 6 | rolling 24 hours (`429 daily_limit` / `callee_limit`): a runaway job never floods a number or the bill |
| `OWLETLY_VOICE_CALLBACK_HOSTS` | `OWLETLY_PUBLIC_API_URL` when set, else `api.${OWLETLY_DOMAIN}` | hosts the result webhook may go to (comma separated; an entry may be an origin such as `https://api.example.com`, of which the gateway keeps the host, so the default follows the API when it moves, [deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)). Shield's callback URL is its `webhook_base_url`; on a prod server that leaves the setting at its development default (`http://localhost:8080`) shield uses owletly-core's public API origin (`OWLETLY_PUBLIC_API_URL`, `https://api.<domain>`), which this default allows |
| `OWLETLY_VOICE_TTS` | `brain,espeak` | speech providers in order (the brain's Bangla voice, §9; espeak-ng's Bengali voice in the image when the brain has none or fails). Every prompt is rendered before dialling: the providers before the last share a 30 s budget per call, and one that hung or could not be reached is not asked again on that call, so a brain that never answers delays a call by at most that much, never 20 s per prompt; the whole rendering is capped at 2 minutes |
| `OWLETLY_VOICE_TTS_VOICE` | (none) | a voice of the brain's speech server, passed as `voice` (letters, digits, `. _ : / -`) |
| `OWLETLY_VOICE_RETENTION_DAYS` | 7 | call records (number, outcome, keys; never the script: its name, items and address are dropped when the call ends) |
| `OWLETLY_SIP_REGISTER`, `OWLETLY_SIP_QUALIFY` | 0, 0 | REGISTER to the trunk; seconds between OPTIONS pings (only for a trunk that answers them unchallenged: an unanswered ping marks the trunk unavailable) |
| `OWLETLY_VOICE_EXTERNAL_ADDRESS` | (none) | the public address in SDP and Contact, when the trunk needs one (§5) |

## 5. Network, NAT and a real trunk

Calls are outbound: Asterisk sends INVITE and RTP to the trunk from `voice_sip`, and the trunk's answers return through
the egress's connection tracking (symmetric RTP, `rtp_symmetric` and `force_rport` on the trunk endpoint). That is why the
slot publishes nothing. Many IPTSPs work so. If the trunk sends media to the address in our SDP instead, or must reach the
server first (inbound media without a prior packet, an allow-list of our IP), activating the trunk is a G2 decision to
record in the decision log: set `OWLETLY_VOICE_EXTERNAL_ADDRESS`, publish `5060/udp` and the RTP range
(`OWLETLY_VOICE_RTP_START`-`_END`, 10000-10199) bound to the trunk's source IPs only, and allow them in the host firewall
for those IPs only. Inbound calls are refused in any case (the dialplan hangs up every one with cause 21).

## 6. Tests (the softphone)

`deploy/voice/tests/e2e.sh` builds both images and starts the slot with `deploy/voice/tests/compose.e2e.yml`: a
**softphone** (the same Asterisk image in its softphone role) takes the trunk's place on `voice_sip`, made internal (a
private network: nothing else on it, no route out), and the gateway's API is on `127.0.0.1:18070` for the test driver.
The softphone demands the trunk login (so the gateway's digest authentication runs), answers, records what it hears and
presses the keys its dialled number names (the digits after `+8801711`, zeros dropped: `+8801711000111` presses 1, 1, 1;
a first key 7 never answers, 8 is busy, 9 answers and stays silent).

```sh
deploy/voice/tests/e2e.sh              # everything, then tears it down (CI job `voice`)
deploy/voice/tests/e2e.sh record       # the same, and re-records the committed call (below)
deploy/voice/tests/e2e.sh up           # start it and print the variables; then run a suite by hand
eval "$(deploy/voice/tests/e2e.sh env)"
deploy/voice/tests/e2e.sh down
```

| Suite | Proves |
|---|---|
| `services/telephony-gateway/e2e` | real SIP calls with owletly-brain's Bangla script: confirmed (1 1 1), declined (1 1 2), core's plain three-turn script (1), busy, no answer; every result signed; the softphone's recording holds seconds of speech, not silence |
| core `TestGatewayAdapterAgainstTheVoiceGateway` | the telephony adapter against the real gateway: placed, idempotent per ref, read back until confirmed |
| core `TestVoiceGatewayEndToEnd` | the whole chain: shield (live mode, only the platform credentials) places two voice-confirm orders through the gateway with the brain's structured script; the signed webhooks reach `/hooks/shield/telephony` and `applyCallResult` approves one order and cancels the other |
| `TestCallWithTheBrainVoice` (second phase) | the gateway speaking with owletly-brain's voice: e2e.sh starts the brain on the host (`services/brain/.venv`, port 18073, its own key) with the TTS simulator, recreates the gateway with `OWLETLY_VOICE_TTS=brain,espeak`, and one call is spoken by the brain (`tts: brain:simulator`) and heard by the softphone. Without the brain's venv the phase is skipped with a message; CI sets `OWLETLY_VOICE_E2E_BRAIN=required` |
| `TestRecordedCallFixture` (no stack needed) | the committed recorded call below is consistent: a µ-law recording of speech, its SHA-256 and length, and the transcript's turns in the order they were played |

The unit tests (`go test ./...` in `services/telephony-gateway`) cover the same paths against a fake Asterisk, plus
max duration, hang-ups, quiet hours, caps, idempotency, webhook retries and the restart recovery. As built on
2026-12-26 a confirmed call through the softphone takes about 75 seconds (espeak-ng reads the six turns slowly).
`OWLETLY_VOICE_E2E_GO` replaces the `go` command the script runs (a wrapper taking go's arguments).

**The recorded call.** `deploy/voice/tests/e2e.sh record` runs everything and keeps the plain three-turn call (key 1)
as `services/telephony-gateway/e2e/testdata/recorded-call`: `call.wav` (what the softphone heard, G.711 µ-law 8 kHz,
about 180 KB) and `transcript.json` (the call's result without ids or times, the recording's length, voiced seconds and
SHA-256, and the turns: what Owletly said, in order, and the key the customer pressed). It is made-up data on a private
network. Re-record it when the gateway's prompts or voice change, and commit both files together. On the server it is
the reference a recogniser is scored against (§9.3).

## 7. Turning voice on

Only once G2 is done; nothing in the repository turns a call on (D-1683). In this order, each step recorded:

1. **The trunk.** An IPTSP contracted (§2), its login in `deploy/prod/.env` (`OWLETLY_SIP_*`, §3), its calling rules
   (hours, disclosure, consent, opt-out) and the network decision (§5) in the decision log.
2. **The software against it.** `deploy/prod/compose.sh voice up -d` with the trunk set; `GET /readyz` reports the trunk;
   one call through the real trunk to a team phone (the gateway's API from the server: `POST /calls` with core's key and
   a test `Idempotency-Key`, the script of a made-up order), heard and answered with each key. `e2e.sh` proves the
   software, not the trunk.
3. **The voice (optional).** The call speaks with espeak-ng's Bengali voice unless owletly-brain has a Bangla voice that
   passed the word-accuracy gates on this server (§9); a voice is never a reason to wait, and never one to skip step 2.
4. **A pilot workspace.** An operator turns `shield.voice_enabled` on for one workspace (the flag's default stays off),
   watches its first calls (`shield_voice_calls_total{outcome}`, the manual queue for `agent`, `wrong_person` and
   address changes) and the complaints channel for a week before the next workspace.

A workspace with its own gateway sets shield's `telephony_provider` credentials instead; everyone else uses Owletly's.
Turning voice off again is the same flag; calls already placed finish, and the manual queue takes the rest.

## 8. Operations and troubleshooting

| Symptom | Look at | Usually |
|---|---|---|
| `POST /calls` → 503 `not_ready` | `compose.sh voice logs voice-gateway` ("ARI event stream unavailable") | Asterisk is starting or down; the gateway reconnects by itself |
| 503 `trunk_not_configured` | `GET /readyz` | `OWLETLY_SIP_HOST` empty (expected before G2) |
| Every call `no_answer` within the ring time, nothing reaches the trunk | `compose.sh voice exec voice-asterisk asterisk -C /run/asterisk/etc/asterisk.conf -rx 'pjsip show contacts'` | the trunk's contact is `Unavail` (qualify pings unanswered: set `OWLETLY_SIP_QUALIFY=0`), or DNS: a host without a port is looked up as NAPTR and SRV first; give the port |
| Calls connect, no key is ever heard | `-rx 'pjsip set logger on'` | the trunk sends DTMF in-band or as SIP INFO: ask for RFC 4733 (`dtmf_mode`) |
| Results arrive late | core's `shield.voice_poll` jobs; the gateway's "result webhook failed" lines | the callback host is unreachable from the gateway (`OWLETLY_VOICE_CALLBACK_HOSTS`, core's `webhook_base_url`); core's poll still collects every result |
| A call ended `failed` / `gateway_restart` | the gateway was restarted mid-call | shield retries the attempt as for any failed call |

Logs never carry a whole phone number (`+88017******11`) or the script's text. `GET /readyz` reports the ARI connection,
the trunk's state and the calls in progress; the container health checks cover liveness.

## 9. The Bangla voice and recogniser (A13 part 2)

owletly-brain speaks and hears Bangla through providers chosen in `deploy/prod/.env.brain`
(`OWLETLY_BRAIN_TTS_PROVIDER`, `OWLETLY_BRAIN_STT_PROVIDER`; template `services/brain/.env.example`;
[ai.md §8](../architecture/ai.md), [ADR-0032](../adr/0032-telephony-gateway-and-bangla-speech.md)):

| Value | What |
|---|---|
| `none` (default) | `/v1/tts` and `/v1/stt` answer 501; the gateway speaks with espeak-ng |
| `selfhosted` | a speech server **Owletly runs**, over the OpenAI audio dialect: `POST {OWLETLY_BRAIN_TTS_URL}/audio/speech` (WAV) and `POST {OWLETLY_BRAIN_STT_URL}/audio/transcriptions` (`verbose_json`). `_MODEL` is required; `_API_KEY` is that server's own key, if it has one; `OWLETLY_BRAIN_TTS_LANGUAGES` (default `bn`) lists what the voice speaks (others: 501, espeak-ng speaks). The brain refuses an API vendor's or hosted-inference service's URL, and in prod any URL that is not a private address or network name |
| `simulator` | tests only (tones per word, the text in the audio); prod refuses it |

### 9.1 Status (2026-12-26)

Built and tested with the simulators and a fake server; **no speech server runs anywhere yet**, and no model file is
fetched on the development machine. The steps below are the server's, pending like the LLM review of
[ai-models.md](ai-models.md) §4.6. Until a run passes, both providers stay `none` in production.

### 9.2 Bringing up a speech server (on the server)

1. Choose the models and record them in the decision log with their licences, checked on each model card: a Bangla
   voice (a VITS-family Bangla model under a licence that allows commercial use; Meta's MMS-TTS Bangla voice, for
   example, is CC-BY-NC and does not qualify) and a Whisper-class recogniser (Whisper large-v3 turbo, MIT, or a Bangla
   fine-tune of it under a compatible licence).
2. Serve each behind an OpenAI-compatible speech server in its own compose project on the backend network, like the AI
   slot (`deploy/ai/compose.ai.yml`): an official, version-pinned image pinned by digest through
   `deploy/prod/images.sh`, non-root, read-only, no published port, the model files under `/srv/owletly/models/` fetched
   with their SHA-256 checked. That compose file is written with the first chosen server (it is not in the repository
   yet: no image is pinned that nobody has run).
3. In `deploy/prod/.env.brain`: `OWLETLY_BRAIN_TTS_URL=http://tts:8000/v1`, `_MODEL`, and the STT equivalents, the
   providers still `none`; restart the brain.

### 9.3 The word-accuracy run and its gates

```sh
cd services/brain
.venv/bin/python -m owletly_brain.speech_eval check                       # the committed set and its manifest
OWLETLY_BRAIN_TTS_URL=http://tts:8000/v1 OWLETLY_BRAIN_TTS_MODEL=… OWLETLY_BRAIN_STT_URL=http://stt:8000/v1 \
OWLETLY_BRAIN_STT_MODEL=… .venv/bin/python -m owletly_brain.speech_eval run --tts selfhosted --stt selfhosted \
  --channel phone --label <voice>+<recogniser> --json speech-evals/<date>-<label>/<label>.json --md /tmp/speech.md
.venv/bin/python -m owletly_brain.speech_eval transcribe \
  ../telephony-gateway/e2e/testdata/recorded-call/call.wav \
  --reference ../telephony-gateway/e2e/testdata/recorded-call/transcript.json   # the recogniser on a real call
.venv/bin/python -m owletly_brain.speech_eval check-reports                  # before committing the run
```

The set (`tests/data/speech_bn.jsonl`, `make speech-set`) is 180 synthetic rows from the D5 generator and the call
scripts: customer messages, template replies, call turns. Each row is spoken, passed through the phone line (8 kHz,
G.711 µ-law) and recognised; numbers and punctuation are normalised on both sides. **Gates: word accuracy ≥ 0.85 over
the set, ≥ 0.80 in every kind of row, no failed row.** The pair is judged together: a voice the recogniser cannot follow
fails, so does a recogniser that does not hear Bangla. The recorded call (espeak-ng through a real call) is reported
beside it, not gated: it tells how the recogniser does on a robotic voice over the line.

Commit the run under `services/brain/speech-evals/<date>-<label>/` (its README has the rules); a Bangla speaker on the
team listens to ten of the voice's answers to the call script and writes a note beside the JSON. Then, and only then:

* `OWLETLY_BRAIN_TTS_PROVIDER=selfhosted` in `.env.brain`, restart the brain: the gateway's next calls speak with it
  (`tts: brain:selfhosted` in each result); a failing server falls back to espeak-ng for that call's prompts;
* `OWLETLY_BRAIN_STT_PROVIDER=selfhosted` for chat voice notes (`/v1/stt`); the call itself does not listen yet.

A new model or a new server version is a new run. A failed run changes nothing: the providers stay as they were.

The brain enforces the order itself (BUG-1514): with `OWLETLY_ENV=prod`, a `selfhosted` TTS or STT starts only when the
newest committed report that ran exactly that provider and model in that role (the image carries
`speech-evals/` as `OWLETLY_BRAIN_SPEECH_EVALS_DIR`) is valid and passed its gates; otherwise the brain refuses to
start and says which run is missing or failing. A later failing run of the same model takes it off again at the next
restart. A report counts only on the whole committed set (`set.sha256` one of `speech_eval.SETS`, every row, every kind
of row in `by_category`; BUG-1515), never on an easier, partial or home-made file.

