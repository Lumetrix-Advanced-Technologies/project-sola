# Committed speech evaluations (beta A13 part 2)

One folder per server run of the word-accuracy evaluation that decides whether a Bangla voice (text-to-speech) and a
recogniser (speech-to-text) may serve customers: the JSON `python -m owletly_brain.speech_eval run` wrote and, if
useful, a Markdown note on the server's set-up. The set is synthetic (`tests/data/speech_bn.jsonl`, made by
`speech_eval generate` from the D5 generator); no audio and no model file ever comes here. The runbook is
[kb/runbooks/voice.md](../../../kb/runbooks/voice.md) §9; the decision is
[ADR-0032](../../../kb/adr/0032-telephony-gateway-and-bangla-speech.md).

```
speech-evals/
  README.md                      this file
  <YYYY-MM-DD>-<label>/          one run: the date it ran, its label (e.g. bn-voice+whisper-bn)
    <label>.json                 speech_eval run --tts selfhosted --stt selfhosted --channel phone --json …
    *.md                         optional notes
```

**Status (2026-12-26): no run committed yet.** The speech servers and their model files are a server step (no weights
on the development machine); until a run here passes its gates, `OWLETLY_BRAIN_TTS_PROVIDER` and `_STT_PROVIDER`
stay `none` in production and owletly-voice-gateway speaks with espeak-ng's Bengali voice.

**Rules** (`python -m owletly_brain.speech_eval check-reports`, run by the brain's tests): only report JSON (at most
2 MB) and Markdown; a report is a real provider's run (never a simulator's) through the phone channel, of the whole
committed set (its `set.sha256` one of `speech_eval.SETS`, every one of its rows, every kind of row in `by_category`),
its gates at least the module's (word accuracy 0.85 over the set, 0.80 in every kind of row), and its `passed` follows
from its totals. In production the brain starts a `selfhosted` TTS or STT only on the newest valid, passing report of
exactly that provider and model (`speech_eval.serving_problems`; the image copies this folder).
