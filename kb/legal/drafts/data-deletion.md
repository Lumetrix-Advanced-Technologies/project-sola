# Owletly data deletion page (Facebook, Instagram, WhatsApp and other channels)

> Status: **Draft — not legal advice. Not reviewed by a lawyer.** · Owner: Founders (Lumetrix · Owletly team) ·
> Created 2026-12-07 · Revised 2026-12-08 (the Meta catalog disconnect as built) · Drafted by engineering (outreach and legal drafting role, AI-assisted) · Counsel status: none
>
> Why this page exists: Meta requires apps that use Facebook Login to give users a way to have their data deleted, either
> a **Data Deletion Callback URL** or a page of **Data Deletion Instructions**, and its Platform Terms (§3.d.i.2) require
> deleting Platform Data when a user asks; the privacy policy must describe it (Platform Terms §4). Owletly has the
> callback built (integrations/meta.md §12.1, closer `meta_data_deletion.go`); this page is the human-readable side, linked
> from the privacy policy and usable as the "instructions URL" fallback. Founders' answers used: **NEW-16** (disconnect a
> shop's Meta catalog automatically, with a human safety check and recovery), **NEW-8** (disconnecting in Owletly does not
> remove Owletly's Meta permissions; owners remove Owletly in Business integrations), **F-2** (Meta approvals start now).
>
> App Dashboard values (operators, not published): Data deletion callback URL
> `https://[TODO: API origin, e.g. api.owletly.com]/public/v1/closer/meta/data-deletion`; Deauthorize callback URL
> `https://[TODO: API origin]/public/v1/closer/meta/deauthorize`; Privacy policy URL = the published
> [privacy policy](privacy-policy.md); this page's URL as the data deletion instructions.
>
> `[TODO: …]` = a founder fact. `<!-- NOTE … -->` = drafting note, delete before publishing.

<!-- NOTE (NEW-16 as built; publish gate): the founders chose "disconnect automatically with a human-in-the-loop
safety fallback and recovery" for a shop's Meta catalog when the person who connected it asks Meta to delete their data.
Built in P2i (2026-12-07, connect `privacy_review.go`): the catalog connection is disconnected AT ONCE, the shop's owners
are told and reconnect in one click, and an operator's review is due within connect setting `meta_deletion_review_days`
(default 7; `connect.resolve_privacy_review`). The closer status page says the same. Review 2026-12-08: the earlier
[A]/[B] variants are gone (the site published [B], the not-built one). The text below is true only while connect setting
`meta_deletion_auto_disconnect` stays on (the default) for every workspace and `meta_deletion_review_days` stays at 7
or less: change this page first if either changes. -->

---

# Delete your data from Owletly

**Last updated:** [TODO: date of publication]

Owletly ([TODO: Lumetrix legal name], ABN [TODO], trading as Owletly) is business software that shops use to manage their
orders, stock and customer chats. This page explains how to remove Owletly's access to your accounts and have your data
deleted.

## If you connected Facebook, Instagram or WhatsApp to Owletly

You may have signed in with Facebook to connect a business's Facebook Page, Instagram account, WhatsApp number or Meta
catalog to Owletly. You can ask us to delete the data we hold about you in either of these ways.

**Option 1: through Facebook (automatic).**

1. In Facebook, go to **Settings & privacy → Settings**.
2. Open **Business integrations** (or **Apps and websites**). [TODO: check the current menu path on the day of
   publishing.]
3. Find **Owletly** and choose **Remove**, then confirm.

Facebook then sends Owletly a deletion request. We start straight away. You can follow it on the status page Facebook
shows you, which has a confirmation code, at an address like
`https://[TODO: API origin]/public/v1/closer/meta/data-deletion/<your code>`.

**Option 2: by email.** Write to **privacy@owletly.com** with the subject "Delete my Facebook data". Tell us your name as
it appears on Facebook and the Pages, Instagram accounts or WhatsApp numbers you connected. We may ask you to confirm that
the account is yours. We reply with a confirmation code.

### What we delete

In every business workspace where you connected Owletly with your Facebook account:

* your Facebook access tokens, and any WhatsApp PIN set through your connection;
* your name and Facebook ID as stored by Owletly (we replace them with an anonymous label);
* the connections you made: the Facebook Pages, Instagram accounts and WhatsApp numbers you connected are disconnected
  from Owletly, and Owletly stops receiving their messages.

If you also connected a business's **Meta catalog**, Owletly disconnects that catalog connection straight away. Because
the catalog belongs to the business, an Owletly team member checks each such disconnection with the business within 7
days, and the business can connect its catalog again through another administrator. Nothing is deleted from the catalog
on Meta.

### What we keep, and why

The business's own records stay with the business: conversations between the shop and its customers, and the shop's
orders. They are the business's records, not your Facebook data, and the business may be required by law to keep them.
If you are one of the shop's customers and want those records deleted, please contact the shop. Write to us if you cannot
reach it.

We keep a minimal record that your request was received and completed (the confirmation code, the date and counts of what
was deleted, **never** your Facebook ID or name), so that we can show we honoured it.

### How long it takes

We usually finish within minutes, and always within [TODO: 30] days. The status page shows "received", "completed" or
"needs attention". If it says "needs attention", we are working on it; write to privacy@owletly.com if you have questions.

## If you are a business owner: disconnecting a channel

You can disconnect any channel in Owletly under **Apps & channels**. When you do, Owletly deletes the access credentials,
stops syncing and erases buyer details that came only from that channel; your orders and books entries stay.
Disconnecting in Owletly does not remove Owletly's permissions inside Meta, because that would also cut your Meta catalog
connection. To remove Owletly from Meta completely, use **Business integrations** as above.

Platforms also send Owletly their own privacy requests, and we act on them:

* **Shopify:** when you uninstall Owletly, Shopify later asks us to erase your shop's data, and we do; we also act on
  Shopify's requests to share or erase a customer's data.
* **Amazon:** buyers' names, contacts and addresses are erased 30 days after an order closes.
* **Daraz, WooCommerce, Google, Whop and AliExpress:** disconnect in Owletly, or revoke Owletly's access in the platform's
  own settings.

## If you are a business owner: taking your data with you, or closing your workspace

In the console, under **Settings → Privacy**, a workspace owner can:

* **Export the workspace.** One archive a day: a spreadsheet (CSV) per table for every part of Owletly you use
  (contacts, orders, stock, books, chats, …) with a description of each file. We email the owners when it is ready and
  the download link works for 24 hours. Passwords, keys and other secrets are never part of it, nor are the copies of
  the emails and text messages we sent you (they carry sign-in and confirmation links).
* **Close the workspace.** You confirm from an email we send you; 30 days after you confirm, everything in the
  workspace is deleted — contacts, orders, chats, books, members — and the people who belonged to no other workspace
  lose their Owletly account. Until that day the workspace keeps working and any owner can cancel, from the same page
  or by writing to privacy@owletly.com. We email the owners when the deletion is complete.

What we keep after a workspace is closed, and why: the invoices Owletly issued to your business, their credits and
refunds and the figures of our own tax returns, for the period the tax law requires; the record that your request was
received and completed (dates and counts, no personal details); and our log of who did what, which names your
workspace by its identifier only. Your own business records (your books, your customers' orders) are not kept by us
after the deletion: export them first.

<!-- NOTE (as built, E7 2026-12-23): identity export.go / close.go; the kept tables are billing.invoices, credit_notes,
payment_refunds, invoice_sequences, revenue_months (+ subscriptions they reference), security.md §6.7. Change this
section first if the kept list or the 30 days change. The numbers this page states (one export a day, the 24-hour
link, the 30 days, the 7-day catalog review, Amazon's 30 days) are rows R15, R17, R18 and R19 of
kb/architecture/data-protection/retention-schedule.md (E16), which TestRetentionScheduleMatchesTheCode holds equal
to the code: when that test fails on one of them, this page changes too. The schedule's §2 lists the places where the
KB and the stack still disagree on a number (server logs, backups, the job and inbox prune); none of them is repeated
on this page, and the privacy policy draft §9 was corrected to the build on 2026-12-23. -->

## If you are a shopper

If you bought from a shop that uses Owletly, the shop holds your order and chat details and decides how they are used.
Please ask the shop first. For Owletly's fraud-check network, which holds only a pseudonym of your phone number and your
delivery results, write to privacy@owletly.com with your phone number; once we confirm it is yours, we delete those
records.

## Questions

privacy@owletly.com · [Owletly privacy policy](privacy-policy.md) [TODO: public URL]. If you are not satisfied with our
answer, you can complain to the Office of the Australian Information Commissioner (www.oaic.gov.au).
