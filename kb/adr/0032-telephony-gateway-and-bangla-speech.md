---
status: "proposed"
date: 2026-12-26
decision-makers: ["Platform architect", "Shield lead", "AI lead"]
consulted: ["Security reviewer (call data, recordings, the speech servers)", "Founders (gate G2: the SIP trunk)"]
informed: ["All engineers", "Support"]
supersedes: []
superseded-by: ""
tags: [shield, voice, telephony, speech, tts, stt, sovereign-stack, public-beta]
---

# ADR-0032: Owletly's own telephony gateway and Bangla speech

> **Proposed 2026-12-26** with the public beta's task A13. Built: the gateway (part 1: Asterisk 22 driven by
> `owletly-voice-gateway`, `deploy/voice/compose.voice.yml`, tested against a softphone) and the Bangla speech path
> (part 2: owletly-brain's self-hosted TTS and STT adapters with simulators, the word-accuracy evaluation on a synthetic
> Bangla set, the gateway speaking with the brain's voice, one recorded end-to-end call). Not done, by design: no SIP
> trunk exists (gate G2), no speech model runs anywhere yet (a server step), and `shield.voice_enabled` stays off by
> default (D-1683). This ADR asks for acceptance of the architecture; turning voice on is
> [voice.md](../runbooks/voice.md) §7.

## Context and Problem Statement

Shield confirms cash-on-delivery orders before they are dispatched (fraud-scoring.md §10). An automated Bengali call
(an order summary read aloud, the customer pressing 1 to confirm) is the cheapest confirmation a Bangladeshi shop can
make at volume, but it touches three things Owletly cares about: the order's personal data (the customer's name, items,
amount and address are spoken), the telecom rules of Bangladesh (only a BTRC-licensed IPTSP can carry the calls, D-1675)
and the sovereign stack (ADR-0026: Owletly runs its own services; D-1685: no paid API fallback, no customer data to a
vendor that may keep it). How does Owletly place those calls, and with what voice, without handing the call or the
customer's words to a third-party platform?

## Decision Drivers

* D-1683: voice ships **off**; the manual call queue (click-to-call, "mark as called") is the path until a trunk exists.
* D-1685, D-746, ADR-0026: self-hosted first; a customer's voice and order details reach no speech or CPaaS vendor.
* The gateway is the last line before a real phone rings: quiet hours, destination prefixes, call caps and the
  maximum duration are enforced there as well as in shield.
* Bangla quality: espeak-ng's Bengali voice is intelligible but robotic; a better voice must prove itself on Bangla
  before customers hear it, and a recogniser must prove it hears Bangla before any spoken answer is trusted.
* No model weights on the development machine; every external piece has an adapter and a simulator (like the
  integrations hub).
* D-1676: platform credentials only in `deploy/prod/.env`, empty in the template.

## Considered Options

Gateway:

* A. Asterisk 22 LTS driven over ARI by a small Go service, on the stack's pinned Alpine (chosen)
* B. FreeSWITCH with its event socket
* C. A CPaaS (Twilio Programmable Voice, a Bangladeshi IVR platform) calling Owletly's webhooks

Speech:

* D. Adapters for speech servers Owletly runs (the OpenAI audio dialect: `/audio/speech`, `/audio/transcriptions`),
  simulators for tests, espeak-ng as the always-there fallback (chosen)
* E. A speech vendor's API (Google Cloud or Azure Bengali voices and recognisers)
* F. espeak-ng only, no recogniser

## Decision Outcome

Chosen options: **A** and **D**, because both keep the call and the customer's words on Owletly's own servers, need no
new third-party image or vendor account, and can be tested end to end on one machine.

### 1. The gateway (A13 part 1)

`services/telephony-gateway`: an Asterisk image (Alpine's Asterisk 22 on the pinned `alpine:3.24.4`; non-root, read-only
root filesystem, no capabilities, `autoload = no`, inbound calls refused) and `owletly-voice-gateway` (Go, standard
library): `POST /calls` with a bearer key and `Idempotency-Key`, `GET /calls/{id}`, an HMAC-SHA256 signed result webhook
with retries, owletly-brain's structured script (say / ask / end, DTMF answers, one reprompt), the maximum duration,
quiet hours, the `+8801` allow-list and per-day and per-number caps. owletly-core reaches it through the telephony
`gateway` adapter with the platform credentials `OWLETLY_VOICE_GATEWAY_*` (D-1676). It publishes no port. Details:
[README](../../services/telephony-gateway/README.md), [voice.md](../runbooks/voice.md) §1-§6.

### 2. Bangla speech providers (A13 part 2)

owletly-brain's `OWLETLY_BRAIN_TTS_PROVIDER` and `OWLETLY_BRAIN_STT_PROVIDER` each take `none` (the default: `/v1/tts`
and `/v1/stt` answer 501), `selfhosted` or `simulator`:

* **`selfhosted`** speaks the OpenAI audio dialect to a server Owletly runs: `POST {OWLETLY_BRAIN_TTS_URL}/audio/speech`
  (`response_format: wav`; a Bangla VITS-family model behind any OpenAI-compatible speech server, under a licence that allows commercial use) and
  `POST {OWLETLY_BRAIN_STT_URL}/audio/transcriptions` (a Whisper-class recogniser, ideally a Bangla fine-tune; multipart,
  `verbose_json`, `temperature=0`). One dialect, like the LLM chain's `openai_compat`, so the server can be swapped
  without code. The brain refuses a URL of an API vendor or a hosted-inference service (the list D5's distillation
  uses), and in production any URL that is not a private address or network name (the backend network, or WireGuard
  to a rented machine): a customer's voice, name and address never cross the internet to a third party.
* The brain turns the script's SSML into what such servers read: text pieces split at every `<break/>` (the pauses
  become silence), telephone numbers and codes read digit by digit; each piece is cached (the script's fixed sentences
  repeat across calls), and the answer is one 16-bit PCM WAV. A language the voice does not speak
  (`OWLETLY_BRAIN_TTS_LANGUAGES`, default `bn`) answers 501, a failing server 503.
* **`simulator`** (tests only; production refuses it): the TTS simulator writes deterministic tones per word with the
  text it spoke in a RIFF chunk, and the STT simulator reads it back (optionally with a word error rate).
* **The gateway uses the brain's voice for the script:** `OWLETLY_VOICE_TTS=brain,espeak` (the default) asks
  `/v1/tts` for every prompt before dialling and records which voice spoke (`tts: "brain:selfhosted"`, from the
  brain's `X-Owletly-TTS-Provider`); a 501 or any failure falls back to espeak-ng in the gateway's image, so a call never
  fails for want of a voice.

### 3. The word-accuracy evaluation and its gates

`owletly_brain.speech_eval` builds a synthetic Bangla set from D5's generator (`tests/data/speech_bn.jsonl`: 60 customer
messages, 60 template replies with Bengali product names, 60 call-script turns; made-up shops, customers and addresses)
and, per row, speaks it with the TTS provider, passes it through the phone line (8 kHz, G.711 µ-law) and recognises it
with the STT provider. Both sides are normalised alike (NFC, punctuation and the danda out, every number as Bengali
words); the word error rate is over the whole set. **Gates: word accuracy at least 0.85 over the set and 0.80 in every
kind of row.** The round trip judges the pair: a voice the recogniser cannot follow fails as surely as a recogniser
that does not hear Bangla. A provider is switched on in production only after a run of Owletly's own servers passed
and was committed under `services/brain/speech-evals/` (checked by `speech_eval check-reports`: a real provider, the
phone channel, the whole committed set by its SHA-256 with every kind of row, the gates not lowered, `passed` following
from the totals). The brain holds that rule at start-up too: in production a `selfhosted` TTS or STT is refused unless
the newest committed report of exactly that provider and model is valid and passed (`speech_eval.serving_problems`;
BUG-1514, BUG-1515). The run itself is a server step: no model weights on the development machine.

### 4. One recorded end-to-end call

`deploy/voice/tests/e2e.sh record` writes the softphone's recording of one real call (the plain three-turn script, key
1, espeak-ng's voice) and its transcript (what was played, in order, and the customer's key) to
`services/telephony-gateway/e2e/testdata/recorded-call` (µ-law, about 180 KB). It is the reference a recogniser is scored
against on the server (`speech_eval transcribe call.wav --reference transcript.json`); `TestRecordedCallFixture` keeps
it consistent. The suite's second phase runs owletly-brain with its TTS simulator and the gateway speaking through it
(`TestCallWithTheBrainVoice`).

### 5. What turns voice on

Nothing in the repository: G2 (a contracted IPTSP trunk, its calling rules in the decision log, a test call to a team
phone through it), then `shield.voice_enabled` per workspace by an operator (its default stays off, D-1683). The Bangla
voice is independent: it may stay espeak-ng until a speech run passes.

### Consequences

* Good, because no call, prompt, recording or transcript leaves Owletly's servers; the gateway, its caps and the speech
  path are tested end to end on one machine with no trunk and no model.
* Good, because a better Bangla voice or recogniser is a configuration change behind a measured gate, not code.
* Good, because espeak-ng keeps every call speakable whatever the brain's state.
* Bad, because Owletly operates Asterisk and, later, GPU-hungry speech servers itself (patching, capacity); a 24 GB
  CPU server runs a Bangla VITS voice comfortably, a Whisper-class recogniser slowly.
* Bad, because the gates measure synthetic, read speech; real customers on noisy lines will do worse. The recorded
  call and the pilot's manual reviews are the first real evidence.
* Neutral: speech recognition is not wired into the call yet (an address change ends the call with `address_changed`
  and shield sends the order to the manual queue); the STT path serves chat voice notes first.

### Confirmation

Brain: `tests/test_speech.py` (SSML pieces, WAV and G.711, the simulators, the self-hosted adapters against a fake
server, the settings' refusals, `/v1/tts` and `/v1/stt`, the gateway fixture), `tests/test_speech_eval.py` (scoring,
the set and its manifest, the gates, committed reports, the recorded call). Gateway: `internal/speech`
(`TestBrainSimulatorFixture`, `TestMuLawWAV`, `TestDecodeWAVFormats`), `e2e` (`TestCallsThroughTheSoftphone`,
`TestCallWithTheBrainVoice`, `TestRecordedCallFixture`). Deploy: `test_voice_compose_config`.

## Pros and Cons of the Options

### A. Asterisk over ARI (chosen)

* Good, because ARI is plain HTTP and a WebSocket: the call logic is Go, unit tested against a fake.
* Good, because Alpine packages it: no third-party image or vendor repository; LTS until 2029.
* Bad, because Asterisk's configuration surface is large: it must be locked down (`autoload = no`, no manager interface).

### B. FreeSWITCH

* Good, because it scales to many channels and has a mature event socket.
* Bad, because its upstream packages need a vendor token and the dialplan or Lua carries call logic outside Go.

### C. A CPaaS

* Good, because no SIP or media server to run.
* Bad, because every call, prompt and keypress (and with speech, the customer's voice) passes through a third party;
  international CPaaS termination into Bangladesh is not a licensed IPTSP route (D-1675); per-minute markup.

### D. Self-hosted speech servers behind adapters (chosen)

* Good, because the customer's voice stays with Owletly, and one dialect lets the server change without code.
* Bad, because no Bangla model is proven yet; the gates may keep espeak-ng for a while.

### E. A speech vendor's API

* Good, because Google's and Azure's Bengali voices are natural today.
* Bad, because a customer's name, order and voice go to the vendor (D-1685: no paid API fallback); cost per character.

### F. espeak-ng only

* Good, because it is already there, offline and free.
* Bad, because the robotic voice costs trust on a call that asks a customer to confirm money; no speech input ever.

## More Information

* Runbook: [voice.md](../runbooks/voice.md) (§7 turning voice on, §9 Bangla speech); architecture: [ai.md](../architecture/ai.md)
  §8; module: [shield.md](../architecture/modules/shield.md) §3.3-§3.4; secrets:
  [accounts-and-secrets.md](../runbooks/accounts-and-secrets.md) §4.14.
* Related: ADR-0026 (sovereign stack), D-1675 (the IPTSP and its KYC), D-1676, D-1683, D-1685, D-746.
