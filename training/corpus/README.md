# The team-written corpus (beta D5 part 2)

Dialogues written by Bangla speakers on the team: small, but the best signal for tone (500-1,000 good ones beat
50,000 mediocre ones; [ai-models runbook](../../kb/runbooks/ai-models.md) §8.2). It is training data for Owletly's own
model next to the synthetic rows (`python -m owletly_brain.synth generate`) and the consented first-party export (ops'
`POST /ops/v1/training/exports`). Only made-up shops, products and customers: never a real chat, never text copied from
Facebook, Instagram, WhatsApp, Shopify, Daraz or any other platform (D-746), never the output of Claude, GPT, Gemini or
another API (CF-06).

**Status (2026-12-25): no rows yet.** The format and its check are built; the writing and the second reading are the
team's (two Bangla speakers: one writes, another reviews).

## Format

One JSON object per line in `team.jsonl` (UTF-8), the synthetic row format with the reply written by a person:

| Field | What |
|---|---|
| `id` | unique, e.g. `team-0001` |
| `intent` | one of the closed intent set (ai.md §3.2) |
| `language` | `bn`, `en`, `banglish` or `mixed` (a mixed customer is answered in Bengali script) |
| `facts` | what owletly-core would send (ai.md §4.1): every price, quantity, date and link the reply states must be here |
| `persona` | `name`, `shop_name`, optional `honorific` (made up) |
| `message` | the customer's message |
| `target` | the shop's reply, as a good Bangladeshi shop assistant would write it |
| `author` | who wrote the dialogue |
| `reviewer` | the second Bangla speaker who read it (never the author) |
| `reviewed_on` | `YYYY-MM-DD` |

Personal details are written as the placeholders the brain itself uses when it masks a message before a model sees it
(security.md §8.3): `[CUSTOMER_NAME]`, `[PHONE_A]`, `[ADDRESS_A]` (a second one `[PHONE_B]`, `[ADDRESS_B]`). Never a
real-looking phone number, name or house address.

## Check

```bash
cd services/brain
.venv/bin/python -m owletly_brain.synth check ../../training/corpus/team.jsonl --corpus
```

It fails a row that misses a field, is reviewed by its author, carries personal data, repeats a text of an evaluation
set (`services/brain/tests/data`: the scorecard must never measure the model on what it trained on), duplicates
another row, or whose `target` production's checks would not let a customer read: a number or link not in `facts`, the
wrong register, an unsupported promise or policy, the vendor's name (`owletly_brain.reply.vet_model_text`).
