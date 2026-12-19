# SSLCommerz — Bangladesh card gateway on the merchant's own account (integration research)

> **Naming note (2026-12-04).** Written before the product was named Owletly ([ADR-0023](../../adr/0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](../../adr/0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "Owletly books" or "Owletly closer" map to owlERP, owlKEEPER and the rest (glossary).

> Status: **Living** · Owner: `payments` module team · Drafted by engineering (integration research) 2026-12-03 · **Research, not legal advice**
> Decisions: [D-585, D-586](../../decisions/decision-log.md) (Bangladesh card contingency, built **dormant**), [ADR-0021](../../adr/0021-payment-providers.md) (option T4 "Bangladesh card gateway", now the
> contingency), [ADR-0022](../../adr/0022-tax-per-market-country-locked.md) (country lock), D-057 (pull-to-verify), D-060 (diagram rules) · Related research:
> [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) · Runbook: [`runbooks/payments.md`](../../runbooks/payments.md) · Companion: [`stripe-bd-cardholders.md`](stripe-bd-cardholders.md)
>
> Every fact carries a source tag (section 15, each with its access date). **[P]** = SSLCommerz's own documentation, pages, terms or official library; **[S]** = press or other
> secondary source; **[U]** = unconfirmed or inferred by us — test it in the sandbox or ask SSLCommerz before relying on it. Nothing here has been run against SSLCommerz's sandbox.

Contents: 1 Summary · 2 Owletly's role and the money flow · 3 Merchant onboarding · 4 Environments, hosts and network · 5 API reference · 6 Amounts, currency, limits and duplicates ·
7 Payment methods and how a merchant restricts them · 8 Risk, 3-D Secure and fraud flags · 9 Fees, settlement, refunds and chargebacks · 10 Security and PCI posture ·
11 Licence and regulatory status · 12 Verify before trusting (sequence) · 13 Status mapping and proposed adapter shape · 14 What we could not confirm · 15 Questions · 16 Sources

---

## 1. Summary

1. **What it is.** SSLCOMMERZ is a Bangladeshi payment gateway (payment aggregator) that takes Visa, Mastercard, Amex, local card schemes, internet banking and mobile
   wallets (bKash among the documented gateway keys) on **one hosted page** and settles the net amount in BDT to the **merchant's** bank account [P: SC1, SC5, SC8].
2. **Who contracts.** Each merchant signs its **own** Merchant Enrollment Form (MEF) with SSLCommerz and gets its own store credentials (`store_id`, `store_passwd`), separately for
   sandbox and live [P: SC1, SC3, SC8]. The merchant "authorizes SSL to receive all the payments and act as the Online Payment Gateway Facilitator on behalf of the merchant"
   (MEF 1.5) [P: SC8]. Owletly is not a party and never holds, pools or forwards the money.
3. **Integration in three calls** [P: SC1]: create a session (`POST /gwprocess/v4/api.php`) → redirect the shopper to `GatewayPageURL` → receive the **IPN** (server-to-server form
   POST) and **always** call the **Order Validation API** (`GET /validator/api/validationserverAPI.php?val_id=…`) before trusting the payment. SSLCommerz's own documentation says
   "You must validate your transaction and amount by calling our Order Validation API" [P: SC1].
4. **The IPN signature is weak.** `verify_sign` is an MD5 over the posted fields plus `md5(store_passwd)` (scheme from the official library, not from the API document) and the
   official library ships with hash verification **off** by default [P: SC9]. Owletly treats every IPN and browser return as a **hint** and pulls the validation API (D-057).
5. **Hosts:** sandbox `https://sandbox.sslcommerz.com`, live `https://securepay.sslcommerz.com`; TLS 1.2 or higher only [P: SC1].
6. **Amounts:** `total_amount` is a decimal string with two places, **10.00 to 500,000.00 BDT**; other currencies are converted to BDT by SSLCommerz [P: SC1]. Owletly sends **BDT only**.
7. **`tran_id` is at most 30 characters** and SSLCommerz does **not** appear to reject a repeated `tran_id`: its own example of a query by `tran_id` returns five transactions
   under one `tran_id` [P: SC1, inference U]. An Owletly attempt UUID (36 characters) does not fit; see section 13.
8. **Refunds** go through an API (partial allowed), need a unique `refund_trans_id` (mandatory since 24/02/2025) and, in live, **Owletly's public IP registered with SSLCommerz** for
   the merchant's store [P: SC1, SC4]. Customers receive refunds in 5 to 7 working days [P: SC4].
9. **No dispute, settlement or void API** is documented. Chargebacks are handled with SSLCommerz in the merchant panel, the merchant bears them without delivery proof, and
   SSLCommerz may charge back within **180 days** (MEF 3.2, 3.4) [P: SC4, SC8]. Settlement is "released on proof of delivery" (MEF 2.5) [P: SC8].
10. **Price (published):** 2.5 % per successful transaction (3.5 % Amex) across "Visa, Mastercard, bKash, Nagad, Rocket, and more", plus a one-time setup fee of ৳ 25,500
    (non-refundable) on the Basic plan [P: SC5].
11. **PCI:** a full redirect to SSLCommerz's hosted page keeps Owletly at **SAQ A** without the script-protection criterion that applies to embedded pages; Owletly must **not** use the
    "Easy Checkout" pop-up embed [P: SC1; PCI1].
12. **Licence:** SSLCommerz states it holds a Bangladesh Bank **Payment System Operator (PSO)** licence [P: SC6]; the press reported the PSO licence to SSLCOMMERZ Limited in
    December 2022 [S: N1, N2]. We could **not** read Bangladesh Bank's own list (bot challenge) [U: N3].

## 2. Owletly's role and the money flow

Founders, 2026-12-03 (binding): Owletly is a dashboard / management layer for **business owners**. It never takes, holds, pools, routes or forwards a buyer's payment, takes no
cut of it and is never the buyer's merchant of record. For SSLCommerz that means:

* the shopper pays on **SSLCommerz's** hosted page, under the **merchant's** store (the merchant supplies its logo to SSLCommerz for the payment page, MEF 1.2 [P: SC8]; the
  session response returns the store's `storeLogo` and `storeBanner` [P: SC1]);
* SSLCommerz settles the net amount to the **merchant's** bank account under the **merchant's** MEF [P: SC8];
* Owletly only creates the session with the merchant's own credentials, verifies the result, records it in the merchant's books and, on the merchant's instruction, asks
  SSLCommerz to refund. **No application fee, no split, no payout** — none exists in the SSLCommerz API anyway [P: SC1].
* Shopper-facing pages present **the merchant as the seller** (name, trade licence or TIN number, address, refund policy: section 3.3).

```mermaid
flowchart LR
    shopper["Shopper - the merchant's buyer"] -->|"card or wallet on the hosted page"| gw["SSLCommerz hosted page under the merchant's store_id"]
    gw -->|"net amount after fees, released on proof of delivery"| bank["Merchant's own bank account"]
    owletly["Owletly - software only, never in the money path"] -.->|"create session with the merchant's credentials"| gw
    gw -.->|"IPN and browser return, hints only"| owletly
    owletly -.->|"validate by val_id, query, refund on the merchant's instruction"| gw
```

Contract notes that bear on this role (for counsel, no conclusion drawn): MEF 1.4 says the merchant "is not authorized to resell or sub-contract this service to any third
parties" [P: SC8]. Owletly must therefore never let one merchant's store serve another merchant's orders (already an Owletly rule for bKash, legal §3.8), and whether a merchant
letting a software provider operate its integration with its credentials is acceptable to SSLCommerz is an open question (section 15, Q-S1).

## 3. Merchant onboarding

### 3.1 Accounts and credentials

| Item | Detail | Source |
|---|---|---|
| Sandbox account | self-registration at `https://developer.sslcommerz.com/registration/`; separate sandbox `store_id` / `store_passwd` | [P: SC1] |
| Live account | registration at `https://signup.sslcommerz.com/register`; credentials "collected through our managers" after review | [P: SC1] |
| Credentials | `store_id` (string 30), `store_passwd` (string 30). Both go in every API call (session as form fields, validation / query / refund as **query-string** parameters) | [P: SC1] |
| Merchant panel | `merchant.sslcommerz.com`: transactions, settlements, refunds, chargebacks; settlement reports under "Accounting" | [P: SC4] |
| IPN listener | configured by the merchant in the SSLCommerz administrator panel, and/or per session with `ipn_url` | [P: SC1] |
| Live refund API | "Your Public IP must be registered at SSLCOMMERZ Live System" | [P: SC1] |
| One store per website | "I want a payment gateway for another website": a new MID (store) is requested for that website | [P: SC4] |
| Verification time | 1 to 2 business days, notified by email | [S: search summary of SSLCommerz pages, not seen on a page we read — U] |

### 3.2 Documents (as published on the onboarding page)

[P: SC3] lists per business type. The rows most relevant to Owletly's merchants:

| Business type | Documents listed |
|---|---|
| **Facebook Merchant** (social-commerce sellers) | contact number, valid mail address, NID of the person (UBO), passport-size photo (UBO), digital signature (owner), formal undertaking with seal and sign, DBID |
| Proprietorship | updated trade licence, company bank account and cheque leaf, attested photo and NID of the signatory, TIN certificate, DBID, duly signed and sealed MEF, owner photo, sector licences if required (drug licence for pharmacies, EPB / IRC / ERC, BTRC clearance), formal undertaking; "Merchant Checked with blacklist" |
| Partnership | partnership deed, trade licence, company BIN, TIN certificate, signatory NID and photo, authorisation letter for the signatory, cheque leaf, DBID, MEF |
| Private limited | updated trade licence, owner / signatory NID and photo, incorporation certificate, MOA / AOA, Form XII, cheque leaf, BIN / VAT certificate, NIDs of shareholders named in Form XII, TIN, MEF, RCBFI (foreign investment), DBID |

The **DBID** (Digital Business Identification Number, `dbid.gov.bd`) is listed for every commercial type [P: SC3]. Owletly collects none of these documents: the merchant
deals with SSLCommerz directly.

### 3.3 Website requirements a merchant must meet (they bind Owletly-hosted shopper pages)

SSLCommerz's published terms require, on the merchant's website [P: SC7]: Terms and Conditions, Return and Refund Policy and Privacy Policy in the footer; a refund timeline
("7 to 10 working days"); About Us with company and management details; the registered address from the trade licence; delivery times ("Inside Dhaka – 5 days & Outside
Dhaka – 10 days"); the trade licence or TIN number; SSLCommerz's payment banner; stock quantity on product pages; **an unchecked checkbox before placing the order** linking to
the T&C, privacy and refund policies; and "No demo version or maintenance site will be acceptable". Whether a **Owletly-hosted** checkout or storefront page counts as the
merchant's website for SSLCommerz's review is not stated [U] (Q-S2). Design consequence for checkout when the contingency is on: the shopper page names the merchant as the
seller and shows the items above from the merchant's settings, with the consent checkbox.

**Built 2026-12-19 (BUG-0600, founders' default for Q73; [checkout.md §3.7](../modules/checkout.md)).** Every Owletly-hosted checkout page shows, from the merchant's own
settings: its legal name, business address, phone, e-mail and trade licence (or TIN, BIN, UBID, DBID, PRA) number, and links to the terms and conditions, refund and return
policy, privacy policy and delivery times it published (its own text, or a plain template whose blanks it must fill and whose review it confirms); a shopper paying online
first ticks an **unchecked** box agreeing to the terms, refund and privacy policies, recorded with the order (the versions the page showed; a page opened before the
merchant changed one asks again). The console's setup checklist lists what is missing, and the SSLCommerz card is offered, at checkout and on shield's advance-fee page alike,
only once every item is there; the advance page's pay also waits for the payer's consent. Not covered: SSLCommerz's own payment banner (their image asset; the card choice names the brands and
SSLCommerz in text), stock quantity on product pages (Owletly has no storefront page yet), "About Us" management details beyond the legal name and address, and whether
SSLCommerz accepts an Owletly-hosted page as the merchant's site at all (Q-S2, still open).

## 4. Environments, hosts and network

| Purpose | Sandbox | Live | Method |
|---|---|---|---|
| Create session | `https://sandbox.sslcommerz.com/gwprocess/v4/api.php` | `https://securepay.sslcommerz.com/gwprocess/v4/api.php` | POST (form) |
| Hosted page (returned) | `https://sandbox.sslcommerz.com/gwprocess/v4/gw.php?Q=PAY&SESSIONKEY=…` | `https://securepay.sslcommerz.com/gwprocess/v4/gw.php?…` (host as returned) | browser |
| Order validation | `https://sandbox.sslcommerz.com/validator/api/validationserverAPI.php` | `https://securepay.sslcommerz.com/validator/api/validationserverAPI.php` | GET |
| Query by `sessionkey` / `tran_id`, refund, refund status | `https://sandbox.sslcommerz.com/validator/api/merchantTransIDvalidationAPI.php` | `https://securepay.sslcommerz.com/validator/api/merchantTransIDvalidationAPI.php` | GET |
| Easy Checkout embed script (**not used by Owletly**) | `https://sandbox.sslcommerz.com/embed.min.js` | `https://seamless-epay.sslcommerz.com/embed.min.js` | script |
| TLS check | `curl "https://sandbox.sslcommerz.com/public/tls/" -v` prints "TLS is okay" | — | GET |

All from [P: SC1, SC2]. One endpoint (`merchantTransIDvalidationAPI.php`) serves four operations; the **parameters** select the operation (section 5.6, 5.7).

**Network** [P: SC1, SC2, "Common Issues"]: the IPN listener must be on port 80 or 443 and reachable from the internet. Live IPNs come **from** `103.26.139.81` and
`103.132.153.81` (sandbox `103.26.139.87`); Owletly must reach TCP 443 of `103.26.139.148` and `103.132.153.148` (sandbox `103.26.139.87`). Use these for firewall rules and
alerting only, **never as authentication** (validation is the authentication).

## 5. API reference

Conventions for this section: all names are exactly as SSLCommerz documents them; lengths are SSLCommerz's; "Owletly" says what Owletly sends or checks. Credentials in examples
are placeholders.

### 5.1 Create a session — `POST /gwprocess/v4/api.php`

Form-encoded POST (`application/x-www-form-urlencoded`, as in SSLCommerz's curl example; the PHP library's array body is sent as multipart, so both appear to be
accepted [U]). Fields [P: SC1]:

| Field | Type | Required | Notes, and what Owletly sends |
|---|---|---|---|
| `store_id` | string (30) | yes | the merchant's store id |
| `store_passwd` | string (30) | yes | the merchant's store password (masked secret in Owletly) |
| `total_amount` | decimal (10,2) | yes | "from 10.00 BDT to 500000.00 BDT"; Owletly formats minor units as `"1250.00"` |
| `currency` | string (3) | yes | `BDT`, `USD`, `EUR`, … — non-BDT is converted to BDT at SSLCommerz's rate. Owletly: **`BDT` only** |
| `tran_id` | string (30) | yes | "Unique transaction ID to identify your order"; see section 6.3 |
| `product_category` | string (50 / 100) | yes | open text (`clothing`, `electronic`, …) |
| `success_url`, `fail_url`, `cancel_url` | string (255) | yes | browser return targets; Owletly: its public return link (must accept **POST**, section 5.3) |
| `ipn_url` | string (255) | "Important! Not mandatory" | server-to-server notification target; Owletly: its hook with a signed routing token (section 13) |
| `multi_card_name` | string (30) | no ("Do not Use! If you do not customize the gateway list") | restricts the channels shown (section 7) |
| `allowed_bin` | string (255) | no ("Do not Use! If you do not control on transaction") | comma-separated card BINs; Owletly: not sent |
| `emi_option` | integer (1) | yes if EMI enabled | `1` offers EMI; Owletly: `0` |
| `emi_max_inst_option`, `emi_selected_inst`, `emi_allow_only` | integer | no | EMI tenor controls; Owletly: not sent |
| `cus_name`, `cus_email`, `cus_add1`, `cus_city`, `cus_postcode`, `cus_country`, `cus_phone` | string (50; phone 20; postcode 30) | marked "Mandatory" (several also "Not mandatory but useful") | the shopper; `cus_email` receives SSLCommerz's receipt. Owletly sends what the order holds (data minimisation; see Q-S4 for shoppers without email) |
| `cus_add2`, `cus_state`, `cus_fax` | string | no | — |
| `shipping_method` | string (50) | yes | `YES`, `NO`, `Courier` or `SSLCOMMERZ_LOGISTIC` |
| `num_of_item` | integer (1) | yes | item count |
| `weight_of_items`, `logistic_pickup_id`, `logistic_delivery_type` | | only for `SSLCOMMERZ_LOGISTIC` | Owletly: not used |
| `ship_name`, `ship_add1`, `ship_area`, `ship_city`, `ship_sub_city`, `ship_postcode`, `ship_country` | string (50) | yes if `shipping_method=YES` | delivery address (also the chargeback evidence, MEF 3.3–3.4) |
| `product_name` | string (255) | yes | comma-separated names |
| `product_profile` | string (100) | yes | `general`, `physical-goods`, `non-physical-goods`, `airline-tickets`, `travel-vertical`, `telecom-vertical` ("necessary … to avoid chargeback"); Owletly: `physical-goods` for orders |
| vertical fields (`hours_till_departure`, `pnr`, `hotel_name`, `topup_number`, …) | | only for those profiles | not used |
| `cart` | JSON | no (required for logistics) | `[{"sku","product","quantity","amount","unit_price"}]` |
| `product_amount`, `vat`, `discount_amount`, `convenience_fee` | decimal (10,2) | no | shown in the merchant panel for reconciliation |
| `value_a` … `value_d` | string (255) | no | echoed back in IPN, validation and query responses; Owletly: `value_a` = attempt id (informational only) |

Request (sandbox, placeholders):

```bash
curl -X POST https://sandbox.sslcommerz.com/gwprocess/v4/api.php \
  -d store_id=<store_id> -d store_passwd=<store_passwd> \
  -d total_amount=1250.00 -d currency=BDT -d tran_id=S0BKWY2WTGX9T5SRZSD9SN8P30X \
  -d success_url=https://core.example/public/v1/payments/return/<token> \
  -d fail_url=https://core.example/public/v1/payments/return/<token> \
  -d cancel_url=https://core.example/public/v1/payments/return/<token> \
  -d ipn_url=https://core.example/hooks/payments/sslcommerz?t=<routing-token> \
  -d cus_name="Shopper Name" -d cus_email=shopper@example.test -d cus_add1=Dhaka -d cus_city=Dhaka \
  -d cus_postcode=1207 -d cus_country=Bangladesh -d cus_phone=01700000000 \
  -d shipping_method=Courier -d num_of_item=2 -d product_name="Kurti,Scarf" \
  -d product_category=clothing -d product_profile=physical-goods -d emi_option=0 \
  -d value_a=<attempt uuid>
```

Response fields [P: SC1]: `status` (string 10, `SUCCESS` or `FAILED`), `failedreason` (string 255, set when FAILED), `sessionkey` (string 50, "must be saved … to query the
transaction status any time"), `gw` (active gateways grouped as `visa`, `master`, `amex`, `othercards`, `internetbanking`, `mobilebanking`), `GatewayPageURL` (string 255,
"the main URL which you will use for the integration"), `redirectGatewayURL`, `directPaymentURLBank`, `directPaymentURLCard`, `directPaymentURL`,
`redirectGatewayURLFailed`, `storeBanner`, `storeLogo`, `desc` (one object per gateway: `name`, `type`, `logo`, `gw`, `r_flag`, `redirectGatewayURL`), `is_direct_pay_enable`.
Abridged example (SSLCommerz's sample values):

```json
{
  "status": "SUCCESS",
  "failedreason": "",
  "sessionkey": "F298BC45B0688E02768900C4F6B28C8B",
  "gw": {
    "visa": "dbbl_visa,brac_visa,city_visa,ebl_visa,visacard",
    "master": "dbbl_master,brac_master,city_master,ebl_master,mastercard",
    "amex": "city_amex,amexcard",
    "othercards": "dbbl_nexus,qcash,fastcash",
    "internetbanking": "city,bankasia,ibbl,mtbl",
    "mobilebanking": "dbblmobilebanking,bkash,abbank,ibbl"
  },
  "GatewayPageURL": "https://sandbox.sslcommerz.com/gwprocess/v4/gw.php?Q=PAY&SESSIONKEY=F298BC45B0688E02768900C4F6B28C8B",
  "storeBanner": "https://securepay.sslcommerz.com/testbox/stores/banners/easyv1.png?v=5c5f37e4c6ee6",
  "storeLogo": "https://securepay.sslcommerz.com/testbox/stores/logos/logo_SCZ100197.jpg?v=5c5f37e4c6f30",
  "is_direct_pay_enable": "1"
}
```

Owletly rules: HTTP status other than 200, `status` ≠ `SUCCESS` or an empty `GatewayPageURL` → the attempt fails with the provider's `failedreason` (never shown verbatim to
shoppers); **check that `GatewayPageURL`'s scheme is `https` and its host is the configured SSLCommerz host** before redirecting (no open redirect); store `sessionkey`.
No numeric error codes are documented for this call [P: SC1]. No idempotency header exists (section 6.3).

### 5.2 Hosted page

The shopper chooses a channel on SSLCommerz's page; card entry and 3-D Secure happen there [P: SC1, SC4]. `redirectGatewayURL` / per-gateway `desc[].redirectGatewayURL`
deep-link to one channel ("If you add this key with the parameter of redirectGatewayURL, then it will be redirected to that gateway directly") [P: SC1]. Owletly uses
`GatewayPageURL` (all channels the store and `multi_card_name` allow) and does not deep-link.

### 5.3 Browser return (`success_url`, `fail_url`, `cancel_url`)

After payment SSLCommerz sends the shopper back to the merchant side [P: SC1]. The official library's `success.php` reads `tran_id`, `amount`, `currency` and the rest from
**`$_POST`**, i.e. the return is a **browser form POST** carrying the IPN-style fields [P: SC9]. Owletly's return endpoint must accept POST, treat the body as a hint and verify by
`val_id` or by `sessionkey` query (section 12). **Pitfall in the official sample:** it passes the **posted** `amount` as the expected amount into the validation check, so a
tampered post would be compared with itself; Owletly compares with **its own stored** attempt amount [P: SC9].

### 5.4 IPN — what SSLCommerz posts

Server-to-server `POST` (form-urlencoded) to the IPN listener "prior to user return back" [P: SC1]. If an IPN is set up, "our system makes multiple attempts until the accurate
status is reflected in your system" [P: SC4]; the retry schedule and the expected response are not documented ("YOU CAN PRINT ANY MESSAGE") [P: SC1; U].

| Field | Type | Meaning [P: SC1] |
|---|---|---|
| `status` | string (20) | `VALID` (successful), `FAILED` (declined by issuer), `CANCELLED` (by the customer), `UNATTEMPTED` (no channel chosen), `EXPIRED` (payment timeout) |
| `tran_date` | datetime | `2016-05-08 15:53:49` format |
| `tran_id` | string (30) | the merchant's id — "needs to be validated with your system database" |
| `val_id` | string (50) | validation id to pass to the validation API |
| `amount` | decimal (10,2) | amount (in BDT when converted) |
| `store_amount` | decimal (10,2) | what the merchant receives after the bank charge (fee = `amount − store_amount`) |
| `card_type` | string (50) | gateway chosen, e.g. `VISA-Dutch Bangla` |
| `card_no` | string (80) | **masked** card number (e.g. `425272XXXXXX3456`); a reference id for wallets and internet banking |
| `currency` | string (3) | the **settlement** currency of `amount` |
| `bank_tran_id` | string (80) | the bank's transaction id — **required later for refunds** |
| `card_issuer`, `card_brand`, `card_issuer_country`, `card_issuer_country_code` | string | issuer bank; `VISA`, `MASTER`, `AMEX`, `IB` or `MOBILE BANKING`; issuer country and ISO-2 code |
| `currency_type`, `currency_amount`, `currency_rate`, `base_fair` | | the **initiation** currency and amount (validate these against the order) |
| `value_a` … `value_d` | string (255) | echoed |
| `verify_sign`, `verify_key` | string | "Data Validation Key" (section 5.4.1) |
| `risk_level`, `risk_title` | integer (1), string (50) | `0` safe, `1` risky ("Please hold the service and proceed to collect customer verification documents") |
| `store_id`, `cus_fax`, … | | also present in the sample |

Sample (SSLCommerz's values, abridged):

```text
tran_id=5a16c68b23783&val_id=1711231900331kHP17lnrr9T8Gt&amount=100&card_type=VISA-Dutch Bangla&store_amount=97
&card_no=425272XXXXXX3456&bank_tran_id=1711231900331S0R8atkhAZksmM&status=VALID&tran_date=2017-11-23 18:59:55
&currency=BDT&card_issuer=Standard Chartered Bank&card_brand=VISA&card_issuer_country=Bangladesh
&card_issuer_country_code=BD&store_id=<store_id>&verify_sign=8070c0cefed9e629b01100d8a92afda2
&verify_key=amount,bank_tran_id,base_fair,card_brand,card_issuer,card_issuer_country,card_issuer_country_code,card_no,card_type,currency,currency_amount,currency_rate,currency_type,risk_level,risk_title,status,store_amount,store_id,tran_date,tran_id,val_id,value_a,value_b,value_c,value_d
&currency_type=BDT&currency_amount=100.00&currency_rate=1.0000&base_fair=0.00&risk_level=0&risk_title=Safe
```

#### 5.4.1 `verify_sign` / `verify_key`

The API document only names them "Data Validation Key" [P: SC1]. The official PHP library (`SslCommerzNotification::SSLCOMMERZ_hash_verify`) implements [P: SC9]:

1. split `verify_key` on commas; for each listed key present in the post, take the posted value;
2. add `store_passwd` = **MD5(store password)**;
3. sort by key (PHP `ksort`), join as `key=value` pairs with `&` (values **not** URL-encoded);
4. `MD5(joined string)` must equal `verify_sign`.

Assessment: an MD5 keyed only by the store password, over a field list chosen by the sender, with no timestamp or nonce — it does not stop replay and is weak by modern
standards, and the library's default config has `'verify_hash' => false` [P: SC9]. **Owletly may compute it as a cheap filter (log and count mismatches) but never as proof**:
the validation API is the proof (D-057; ADR-0021 §2 "unsigned providers return a hint to pull").

### 5.5 Order Validation API — `GET /validator/api/validationserverAPI.php`

Request parameters [P: SC1]: `val_id` (string 50, required), `store_id` (required), `store_passwd` (required), `format` (`json` default, or `xml`), `v` (integer, "Open for
future use only"; the library sends `v=1`).

```bash
curl -G https://sandbox.sslcommerz.com/validator/api/validationserverAPI.php \
  --data-urlencode val_id=1709162025351ElIuHtUtFReBwE \
  --data-urlencode store_id=<store_id> --data-urlencode store_passwd=<store_passwd> \
  -d v=1 -d format=json
```

Response (SSLCommerz's sample, abridged):

```json
{
  "status": "VALIDATED",
  "tran_date": "2017-09-16 20:25:27",
  "tran_id": "SSLCZ_TEST_59bd349436a7b",
  "val_id": "1709162025351ElIuHtUtFReBwE",
  "amount": "103.00",
  "store_amount": "98.88",
  "currency": "BDT",
  "bank_tran_id": "1709162025350IvUOK8nCTb6Uan",
  "card_type": "VISA-Brac bank",
  "card_no": "455445XXXXXX4326",
  "card_issuer": "STANDARD CHARTERED BANK",
  "card_brand": "VISA",
  "card_issuer_country": "Bangladesh",
  "card_issuer_country_code": "BD",
  "currency_type": "BDT",
  "currency_amount": "103.00",
  "currency_rate": "1.0000",
  "base_fair": "0.00",
  "value_a": "ref001",
  "emi_instalment": "0",
  "emi_amount": "0.00",
  "risk_title": "Safe",
  "risk_level": "0",
  "APIConnect": "DONE",
  "validated_on": "2017-09-16 20:25:37",
  "gw_version": ""
}
```

`status` values [P: SC1]: **`VALID`** (successful), **`VALIDATED`** ("A successful transaction but called by your end more than one" — so re-validation is safe and
idempotent), **`INVALID_TRANSACTION`** (invalid `val_id`). Also returned: `discount_amount`, `discount_percentage`, `discount_remarks` (campaigns), `emi_*`,
`account_details`. SSLCommerz's own "Security Check Points": track the order by transaction id, "Must validate amount and incoming amount from your Database", "check the
currency type", check the status [P: SC1].

**Owletly's acceptance rule** (all must hold, else the attempt is not paid and `payments_amount_mismatch_total` increments where amounts differ):
`APIConnect = DONE` (when present) · `status ∈ {VALID, VALIDATED}` · `tran_id` = the attempt's `tran_id` · `currency_type = BDT` and `currency_amount` = the attempt amount
**exactly** · `currency = BDT` and `amount` = the attempt amount exactly · `val_id` not already applied to another attempt (unique) · the call was made with **this tenant's**
credentials. Record `bank_tran_id`, `store_amount` (fee), `card_brand`, masked `card_no` → brand and last four only, `card_issuer_country_code`, `risk_level`. The official
library accepts an amount difference under 1.00 (`abs(…) < 1`) — **Owletly does not** [P: SC9].

### 5.6 Transaction query — `GET /validator/api/merchantTransIDvalidationAPI.php`

**By session** (`sessionkey` + `store_id` + `store_passwd`; the library adds `v=1&format=json`) [P: SC1]: returns one transaction with `status` = `VALID` / `VALIDATED` /
**`PENDING`** ("still not completed and waiting to get the status") / `FAILED`, plus `sessionkey`, `tran_date`, `tran_id`, `val_id`, `amount`, `store_amount`, `bank_tran_id`,
`card_*`, `currency_type`, `currency_amount`, `currency_rate`, `value_*`, `risk_*`, `APIConnect`, `validated_on`, `gw_version`.

**By transaction id** (`tran_id` + `store_id` + `store_passwd`) [P: SC1]: returns `APIConnect`, `no_of_trans_found` and `element[]`, one entry **per attempt made under that
`tran_id`** (each with its own `val_id`, `status`, `bank_tran_id`, `amount`, `store_amount`, `card_*`, `risk_*`, `bank_gw`, `error` "Transaction failed reason (if any)!"). SSLCommerz's
own example returns `"no_of_trans_found": 5` for one `tran_id`, mixing `VALIDATED` and `FAILED` entries.

Owletly uses **by session** in the reconcile job and on the browser return (one attempt = one session), and **by `tran_id`** in the "provider says paid twice" investigation and
after a session-creation timeout (section 6.3).

`APIConnect` values for this endpoint [P: SC1]: `INVALID_REQUEST` (invalid data), `FAILED` (authentication failed), `INACTIVE` (API user / store inactive), `DONE`.

### 5.7 Refund — initiate and query (same endpoint, `GET`)

**Initiate** [P: SC1]:

| Parameter | Type | Required | Notes |
|---|---|---|---|
| `bank_tran_id` | string (80) | yes | from validation |
| `refund_trans_id` | string (30) | yes | "Generate a unique transaction ID for the refund … Note: this is a new parameter introduced on 24/02/2025" |
| `refund_amount` | decimal (10,2) | yes | partial allowed [P: SC4] |
| `refund_remarks` | string (255) | yes | reason (Owletly redacts card-like text, as for other providers) |
| `refe_id` | string (50) | no | your reconciliation reference |
| `store_id`, `store_passwd` | string (30) | yes | |
| `format` | string | no | `json` / `xml` |

```bash
curl -G https://sandbox.sslcommerz.com/validator/api/merchantTransIDvalidationAPI.php \
  --data-urlencode bank_tran_id=1709162345070ANJdZV8LyI4cMw --data-urlencode refund_trans_id=R2Y39Y3PBTD99Q8Q70D3RQKMJTW \
  --data-urlencode refund_amount=5.50 --data-urlencode "refund_remarks=Out of Stock" \
  --data-urlencode store_id=<store_id> --data-urlencode store_passwd=<store_passwd> -d v=1 -d format=json
```

```json
{ "APIConnect": "DONE", "bank_tran_id": "1709162345070ANJdZV8LyI4cMw", "trans_id": "SSLCZ_TEST_59bd635981a94",
  "refund_ref_id": "59bd63fea5455", "status": "success", "errorReason": "" }
```

`status`: `success` (initiated), `failed` (could not initiate; see `errorReason`), `processing` ("The refund has been initiated already" — the duplicate answer).
`refund_ref_id` (string 50) is returned only when initiated and is the key for the status query [P: SC1]. The library's sample refund call omits `refund_trans_id` (it predates
2025) [P: SC9]; follow the API document.

**Query refund status** (`refund_ref_id` + `store_id` + `store_passwd`) [P: SC1]:

```json
{ "APIConnect": "DONE", "bank_tran_id": "1709162345070ANJdZV8LyI4cMw", "tran_id": "SSLCZ_TEST_59bd635981a94",
  "initiated_on": "2017-09-16 23:48:46", "refunded_on": "2017-09-17 08:53:51", "status": "refunded", "refund_ref_id": "59bd63fea5455" }
```

`status`: `refunded` (done), `processing`, `cancelled`. The document describes `cancelled` as "Refund request has been proceeded successfully" — an evident copy error;
Owletly treats `cancelled` as **not refunded** (refund `failed`, money still with the merchant) until SSLCommerz confirms otherwise [P: SC1; U].

Both refund calls: "Your Public IP must be registered at SSLCOMMERZ Live System" [P: SC1]. Refunds reach the customer in "5 to 7 working days" [P: SC4]; no refund **window**
(maximum age of a refundable payment) is published [U]. Refunds are funded from the merchant's settlement: SSLCommerz debits the merchant's account and, if insufficient,
claims the amount from the merchant (MEF 4.1–4.3) [P: SC8].

### 5.8 Status and error catalogue

| Where | Field | Values |
|---|---|---|
| Session | `status` | `SUCCESS`, `FAILED` (+ `failedreason` text) |
| IPN / browser return | `status` | `VALID`, `FAILED`, `CANCELLED`, `UNATTEMPTED`, `EXPIRED` |
| Validation | `status` | `VALID`, `VALIDATED`, `INVALID_TRANSACTION` |
| Query by session / by `tran_id` | `status` | `VALID`, `VALIDATED`, `PENDING`, `FAILED` (+ per-element `error` text) |
| Query, refund, refund status | `APIConnect` | `INVALID_REQUEST`, `FAILED`, `INACTIVE`, `DONE` |
| Refund initiate | `status` | `success`, `failed`, `processing` (+ `errorReason`) |
| Refund status | `status` | `refunded`, `processing`, `cancelled` (+ `errorReason`) |
| Risk | `risk_level` / `risk_title` | `0` / `Safe`, `1` / e.g. `Not Safe` |

No HTTP status codes or numeric error codes are documented; the library treats anything other than HTTP 200 as "Failed to connect" [P: SC1, SC9].

## 6. Amounts, currency, limits and duplicates

### 6.1 Amount format and limits

* `total_amount`, `refund_amount`: decimal (10,2), e.g. `55.40` [P: SC1]. Owletly converts `money.Amount{Minor, "BDT"}` (paisa) to `fmt.Sprintf("%d.%02d", minor/100, minor%100)`
  and parses responses back to minor units with exact decimal parsing (never floats).
* Per transaction **10.00 to 500,000.00 BDT** [P: SC1]; "Transaction limit depends on the acquiring bank. The standard limit for a single transaction through our gateway is
  5 Lac BDT" [P: SC4]. Owletly refuses below 10.00 BDT before calling (422, the shopper keeps the other methods) and lets SSLCommerz refuse above the store's own limit.

### 6.2 Currency

* BDT is the settlement currency; a non-BDT `currency` is converted "based on the current convert rate" and `amount` / `currency` then carry BDT while `currency_type` /
  `currency_amount` carry the original [P: SC1]. SSLCommerz also markets "Accept international payments" from customers outside Bangladesh [P: SC10].
* **Owletly sends BDT only**: the provider is offered only to Bangladeshi workspaces (country lock, ADR-0022) whose orders are in BDT; a non-BDT attempt is refused before the call.

### 6.3 `tran_id`, duplicates and idempotency

* `tran_id` is the merchant's key, **≤ 30 characters** [P: SC1]. SSLCommerz offers **no idempotency header**. Its query-by-`tran_id` example returns several transactions for
  one `tran_id` [P: SC1], so **a repeated `tran_id` is evidently not rejected** [U: confirm in the sandbox].
* Owletly rules: one **fresh `tran_id` per attempt**, generated and persisted **before** the session call (section 13); after a timeout of the session call, query by `tran_id`
  and reuse an existing session only if one exists and is unpaid, otherwise start a **new attempt** (new `tran_id`); never reuse a `tran_id` for a different amount.
* Because several payments can complete under one `tran_id` or one shopper can pay two sessions, the second **validated** payment is recorded (never dropped) and flagged like
  `late_capture` / unapplied for a refund decision; the unique index is on `val_id` (and `bank_tran_id`).
* Refunds: a unique `refund_trans_id` per Owletly refund; a retry with the same values returns `processing` "initiated already" [P: SC1]; whether SSLCommerz keys that duplicate
  check on `refund_trans_id` or on `bank_tran_id` + amount is not documented [U].

## 7. Payment methods and how a merchant restricts them

* **Channels on the hosted page** (session `gw` groups) [P: SC1]: `visa`, `master`, `amex`, `othercards` (e.g. DBBL Nexus, QCash), `internetbanking`, `mobilebanking`
  (bKash among others). The pricing page lists "Visa, Mastercard, bKash, Nagad, Rocket, and more" as standard channels [P: SC5]; EMI from "30+ banks" [P: SC10].
  Which channels a particular store shows depends on what SSLCommerz has enabled for that store ("based on the acceptance and certification by respective banks", MEF 2.3) [P: SC8].
* **`multi_card_name` keys** (documented list) [P: SC1]: bank-specific `brac_visa`, `dbbl_visa`, `city_visa`, `ebl_visa`, `sbl_visa`, `brac_master`, `dbbl_master`,
  `city_master`, `ebl_master`, `sbl_master`, `city_amex`, `qcash`, `dbbl_nexus`, `bankasia`, `abbank`, `ibbl`, `mtbl`, `bkash`, `dbblmobilebanking`, `city`, `upay`, `tapnpay`;
  group keys `internetbank` (all internet banking), `mobilebank` (all mobile banking), `othercard` (all cards except Visa, Master and Amex), `visacard`, `mastercard`, `amexcard`.
  **No `nagad` key is documented** [U] — Nagad's presence on a store can only be read from the session's `gw` / `desc` lists (Q-S5).
* **How a merchant restricts methods:** per session with `multi_card_name` (comma-separated, e.g. `visacard,mastercard,amexcard` for cards only), or per card range with
  `allowed_bin`; both are flagged "Do not Use!" unless you customise [P: SC1]. Proposed Owletly behaviour: a merchant setting chooses **cards only** (`visacard,mastercard,amexcard`)
  while Owletly's direct bKash / Nagad are working, or **cards and wallets** (omit `multi_card_name`) when operators have switched the direct wallets off (D-585). This is how the
  contingency keeps wallets reachable through SSLCommerz's own wallet relationships — **provided the merchant's store has those channels enabled** [U].
* **EMI** (`emi_option`): Owletly sends `0`; EMI needs the merchant's EMI arrangement with SSLCommerz and converts after payment in 5–7 working days [P: SC4].

## 8. Risk, 3-D Secure and fraud flags

* `risk_level` `1` = "most risky"; SSLCommerz advises to "hold the service and proceed to collect customer verification documents" [P: SC1]. "When a card does not comply
  with 3D security, it is considered a risky transaction"; most flagged transactions "are made by foreign cards" [P: SC4].
* SSLCommerz "shall have the full authority to reject any transaction request if it seems suspicious or fraudulent" (MEF 2.2) [P: SC8].
* 3-D Secure (OTP) happens on the hosted page; the sandbox uses a mobile OTP of `111111` or `123456` [P: SC1]. Owletly never implements the challenge (ADR-0021 §2).
* Proposed Owletly behaviour: a validated payment with `risk_level = 1` is **captured** (the money did move to the merchant's store) but the order is held for the merchant's review
  (shield / manual review), with the risk title shown; the merchant may refund. Owletly does not decide fraud on the merchant's behalf.

## 9. Fees, settlement, refunds and chargebacks

| Topic | Published position | Source |
|---|---|---|
| Transaction fee | 2.5 % per successful transaction, 3.5 % for Amex; "Applicable for all standard payment channels – Visa, Mastercard, bKash, Nagad, Rocket, and more" | [P: SC5] |
| Setup fee | Basic plan ৳ 25,500, non-refundable, one-time (basic API integration and dashboard) | [P: SC5] |
| Fee per transaction in the API | `store_amount` = amount after the bank commission (e.g. 100 → 96 at 4 %) | [P: SC1] |
| Fee changes | SSLCommerz may revise fees and TDRs with written notice (MEF 2.4) | [P: SC8] |
| Settlement timing | **not published**; "Settlement Net Amount for transactions will be released on proof of delivery" (MEF 2.5); settlement reports in the merchant panel ("Accounting") | [P: SC4, SC8; timing U] |
| Escrow regime | Bangladesh Bank's escrow rules for e-commerce apply to PSOs as acquirers (legal research §4.4) — consistent with MEF 2.5 | internal: legal §4.4 |
| Refund to customer | 5 to 7 working days; partial refunds allowed; refund requests also possible in the panel | [P: SC4] |
| Refund funding | debited from the merchant's account; if insufficient, claimed from the merchant (MEF 4.1–4.3) | [P: SC8] |
| Chargebacks | bank may charge back within 180 days by debiting the merchant (MEF 3.2); merchant must verify and deliver only to the customer's address and keep delivery receipts and invoices, "otherwise Merchant will bear the liability of charge back" (MEF 3.3–3.4); no drop-shipping documents (MEF 6) | [P: SC8] |
| Dispute handling | SSLCommerz asks the merchant for proof of delivery and forwards it to the acquirer; "Chargeback executed as per agreement" | [P: SC4] |
| Customer data | the merchant provides customers' information for successful transactions to SSL when asked (MEF 1.3) | [P: SC8] |

Consequences for Owletly: **no settlement API** → like bKash and Nagad, the payout and its fees reach books through bank reconciliation (books → bank statement import); the
per-transaction fee is known from `store_amount` and can be recorded on the attempt. Books already has **1155 "Card & gateway clearing (SSLCommerz)"** and **6310 "Payment
gateway fees (bKash/Nagad/SSLCommerz)"** in the chart of accounts. **No dispute API or event** → Owletly cannot open a `disputed` state automatically; chargebacks surface in
the merchant panel and the bank statement (gap, section 14). Payments must not be treated as settled at capture while escrow / proof-of-delivery rules apply.

## 10. Security and PCI posture

* **SAQ A.** Owletly redirects the shopper to `GatewayPageURL`; no card field exists on any Owletly page (ADR-0021 C1, the `nocarddata` test). Since PCI DSS v4.0.1 SAQ A (effective
  1 April 2025) the new criterion "not susceptible to attacks from scripts" applies to merchants that **embed** a provider's form (iframe); per the PCI SSC's FAQ summary,
  pure redirect models are outside that criterion [PCI1]. Therefore **do not use SSLCommerz's "Easy Checkout" pop-up** (`embed.min.js` on Owletly's page). The merchant, not
  Owletly, is the PCI "merchant"; Owletly's own SAQ A position stays the ADR-0021 counsel item 5 (QSA confirmation).
* SSLCommerz's certifications page cites **PCI DSS v3.2.1**, ISO/IEC 27001:2013 and CMMI-DEV level 3 [P: SC6]; v3.2.1 has been superseded by v4.x, so ask for a current
  Attestation of Compliance (Q-S6) [U].
* **Card data from SSLCommerz is masked** (`card_no` like `425272XXXXXX3456`) [P: SC1]; Owletly keeps only brand and last four (ADR-0021 §8) and still runs its Luhn redaction.
* **Credentials travel in query strings** on every GET (validation, query, refund) [P: SC1]. Owletly must: never log outbound URLs for this adapter; strip the query from any
  wrapped transport error (Go's `*url.Error` prints the full URL, including `store_passwd`); keep `store_passwd` a masked, write-only tenant secret; keep `base_url` operator-only.
* **Never disable TLS verification.** SSLCommerz's samples set `CURLOPT_SSL_VERIFYPEER` to false "IF YOU RUN FROM LOCAL PC" [P: SC1, SC9]; Owletly's client verifies certificates
  always; TLS 1.2+ is required by SSLCommerz anyway.
* The IPN source IPs (section 4) are an allow-list hint for the edge, never authentication.

## 11. Licence and regulatory status

| Claim | Status | Source |
|---|---|---|
| SSLCommerz "has been authorized and licensed repeatedly by Bangladesh Bank with the PSO license" | SSLCommerz's own statement | [P: SC6] |
| Bangladesh Bank gave SSLCOMMERZ Limited a **Payment System Operator** licence (reported 12–13 Dec 2022; the ninth PSO; white-label merchant acquiring incl. e-commerce) | press | [S: N1, N2] |
| An earlier PSO licence under the Bangladesh Payment and Settlement Systems Regulations 2014 was reported for SSL Wireless | search summary only | [S/U] |
| Bangladesh Bank's own PSO list | **not verified** — the page is behind a bot challenge | [U: N3] |
| Effect of the Payment and Settlement Systems Act 2024 on existing PSO licences (re-licensing) | not researched | legal §4.1, [U] |
| Contracting entity | the signup terms name "Software Shop Limited (… SSL)" and "SSL Wireless"; the website footer says "SSLCOMMERZ Ltd." — **confirm which entity signs the MEF** | [P: SC8, SC5; U] |

Bangladesh Bank warned on 28 Sep 2026 against 22 unlicensed "pay" platforms (legal research §4.1, [S7] there). The research did not record the 22 names and the warning was
not re-read for this document, so "SSLCommerz is not on it" is **unverified** [U] (it would contradict the licence above).

## 12. Verify before trusting (sequence)

Rules (D-057, ADR-0021 §2): an IPN or browser return **never** changes state on its own; state follows the **validation API** (or a session query) made with the
**tenant's own** credentials; the hook acknowledges only after persisting; a forged, replayed or mismatching notification changes nothing; duplicates are idempotent.

```mermaid
sequenceDiagram
    autonumber
    participant S as Shopper browser
    participant PM as payments module
    participant DB as Postgres
    participant G as SSLCommerz
    participant H as hooks/payments/sslcommerz
    participant BK as books
    S->>PM: pay order by card (checkout pay-first page)
    PM->>DB: insert attempt with fresh tran_id, status created
    PM->>G: POST gwprocess/v4/api.php with the merchant store_id and store_passwd
    G-->>PM: status SUCCESS, sessionkey, GatewayPageURL
    PM->>PM: GatewayPageURL must be https on the configured SSLCommerz host
    PM->>DB: save sessionkey, status requires_action
    PM-->>S: redirect to GatewayPageURL
    S->>G: pay on the hosted page, card with OTP or a wallet
    G->>H: IPN form POST with status, tran_id, val_id, amount, verify_sign
    H->>H: check routing token, attempt by tran_id, store_id equals the tenant store
    H->>DB: insert webhook event keyed by val_id, digest only, no body
    H-->>G: 200 once persisted
    PM->>G: GET validationserverAPI.php with val_id and the tenant credentials
    G-->>PM: VALID or VALIDATED with tran_id, currency_amount, bank_tran_id, store_amount, risk_level
    alt tran_id, BDT amount and currency match and val_id unused
        PM->>DB: one transaction - attempt captured, fee, bank_tran_id, outbox payments.payment.captured
        DB-->>BK: event via outbox and NATS
        BK->>BK: post capture to 1155 clearing against customer advance, idempotent
    else any mismatch or INVALID_TRANSACTION
        PM->>DB: attempt unchanged, amount_mismatch or rejected recorded
    end
    G-->>S: browser form POST to success_url
    S->>PM: POST public return link, treated as a hint
    PM->>G: GET merchantTransIDvalidationAPI.php by sessionkey when not yet captured
    PM-->>S: redirect to the order page showing the verified state
```

The reconcile job (`payments.reconcile_pending`, every five minutes, and `payments.reconcile_provider`) runs the **session query** for every open SSLCommerz attempt, so a lost
IPN and a lost browser return are both recovered; an attempt past its TTL is closed only after a query that is not `VALID` / `VALIDATED` (a later `VALID` becomes
`late_capture`, never dropped).

## 13. Status mapping and proposed adapter shape (dormant)

```mermaid
stateDiagram-v2
    [*] --> created
    created --> failed: session status FAILED
    created --> requires_action: session SUCCESS, shopper redirected
    requires_action --> captured: validation VALID or VALIDATED and amounts match
    requires_action --> failed: IPN or query FAILED
    requires_action --> cancelled: IPN CANCELLED
    requires_action --> expired: IPN EXPIRED or UNATTEMPTED, or TTL with no VALID on query
    captured --> partially_refunded: refund status refunded, part
    captured --> refunded: refund status refunded, full
    partially_refunded --> refunded: remaining refunded
```

`PENDING` on a query keeps `requires_action`. There is no `authorised` / `voided` path (no auth-capture or void API) and no automatic `disputed` path (no dispute API).

**Proposed for the implementer** (names are proposals; the implementing change owns them and records them in the payments module doc):

| Aspect | Proposal |
|---|---|
| Provider name | `sslcommerz` (payment kind, ADR-0012: simulator by default, live client registered in `init()`, never constructed in simulator mode) |
| Capabilities (`payment.Capabilities`) | `AuthCapture=false`, `ConfirmRequired=false`, `Void=false`, `Recurring=false` (Flow B only), `ThreeDS=true`, `RefundPartial=true`, `ManualRefunds=false`, `RefundIdempotent=true` (2026-12-18, BUG-1002: a refund sent again carries the same `refund_trans_id`), `Settlements=false`, `SignedWebhooks=false` (MD5 hint, always pull), `Connect=false`, `HostedCheckout=true`, `Methods=[card]` (+ wallets when `multi_card_name` allows them), `Currencies=[BDT]` |
| Credentials (tenant settings, merchant-owned) | `credentials.sslcommerz.store_id`, `credentials.sslcommerz.store_passwd` (secret, masked `••••1234`, write-only), `credentials.sslcommerz.mode` (`test` → sandbox host, `live` → securepay host); `credentials.sslcommerz.base_url` **operator-only** |
| `tran_id` | `S` + 26-character Crockford base32 of the attempt UUID (27 characters ≤ 30, reversible); `refund_trans_id` = `R` + base32 of the refund UUID |
| Routing | `ipn_url` = `<public core>/hooks/payments/sslcommerz?t=<signed token>` (≤ 255 characters); return URLs = the existing public return link, accepting POST |
| Metadata | `value_a` = attempt UUID (informational; trusted only as echoed by the validation API) |
| Dormancy | the provider is offered **only** to `BD` workspaces and **only** while its operator switch is on; the per-provider kill flag `payments.provider.sslcommerz.enabled` defaults **off**, unlike the existing providers' flags; both visible and audited in ops |
| Books | clearing **1155**, fees **6310** (both already in the chart of accounts); fees via `store_amount` and bank reconciliation |
| Refunds | API refunds with `refund_trans_id`; status polled with `refund_ref_id`; `cancelled` → refund failed |
| Flow A | **not used** — Owletly's own subscription never runs through a merchant's store (and the contingency's Flow A rail is Stripe, see the companion document) |

**As built (2026-12-03, added by the KB editor from the decision log and the code; the adapter and module were built after this section was written).** The shape above held, with four deliberate differences:
(1) the per-provider kill flag `payments.provider.sslcommerz.enabled` defaults **on**, like every provider's; dormancy is the separate operator flag `payments.bd_card_contingency` (default off), and the merchant must still enable `sslcommerz` itself ([D-599](../../decisions/decision-log.md));
(2) the IPN is routed by its `tran_id` (the provider reference), not by a signed token in the `ipn_url`; Owletly sends `ipn_url = <return_base_url>/hooks/payments/sslcommerz` per session, and the retrieve looks a transaction up by `tran_id`, not by session key (D-600);
(3) `refund_trans_id` is derived from the refund's idempotency key rather than `R` plus base32 of the refund id, refunds stay pending until the status query says `refunded` (the optional `RefundQuerier`), and a refund accepted without a reference becomes a manual refund (D-602, review 2026-12-03);
(4) SSLCommerz's own fee (amount minus `store_amount`) is posted by books **at capture**, not left to bank reconciliation (D-603). Everything else (capabilities, credentials, hosted redirect only, `S` plus base32 `tran_id`, clearing 1155, fees 6310) is as proposed. Behaviour and tests: [`modules/payments.md`](../modules/payments.md) §14.

## 14. What we could not confirm

* Bangladesh Bank's own register of SSLCommerz's PSO licence, and any re-licensing under the PSS Act 2024 (bot challenge on bb.org.bd; legal research §4.1).
* Settlement timing (T+n) and how "released on proof of delivery" works operationally for an Owletly merchant (what proof, submitted where, by whom).
* Whether a repeated `tran_id` is accepted or rejected at session creation (inferred accepted).
* IPN retry schedule, expected acknowledgement, and whether a per-session `ipn_url` overrides the store's panel IPN URL.
* Session lifetime before `EXPIRED`.
* The gateway key for **Nagad** and whether a given store has bKash / Nagad enabled (only the session's `gw` list tells).
* Refund window (maximum age of a refundable transaction), the duplicate-refund key, and the true meaning of refund status `cancelled`.
* Any dispute / chargeback API or notification; any settlement report API.
* Whether SSLCommerz accepts a software platform operating merchant-owned credentials (MEF 1.4 "not … sub-contract"), and whether Owletly-hosted pages satisfy its website review.
* Which legal entity currently signs the MEF (Software Shop Limited, SSL Wireless or SSLCOMMERZ Ltd.).
* The "1–2 business days" verification time (seen only in a search summary).
* Current PCI DSS attestation version.

## 15. Questions

For **SSLCommerz** (through the founders):

* **Q-S1.** May a merchant authorise a software provider (Owletly) to create sessions, validate, query and refund on the merchant's own store with the merchant's credentials,
  without Owletly ever receiving funds? Is a written consent or a partner / technology-provider agreement required, and does MEF 1.4 apply?
* **Q-S2.** Does an Owletly-hosted checkout and storefront page satisfy the website requirements for a merchant with no website of its own (Facebook merchants), and does a
  merchant already using SSLCommerz on its own website need a second store (MID) for Owletly (FAQ "another website")?
* **Q-S3.** Settlement timing and the proof-of-delivery process (MEF 2.5): what the merchant submits, where, and whether an API exists for it or for settlement reports.
* **Q-S4.** What should be sent as `cus_email` when the shopper has no email (common in social commerce)? Is it truly mandatory?
* **Q-S5.** The `multi_card_name` key for Nagad; whether bKash and Nagad are enabled by default on new stores; per-channel fees if they differ from 2.5 %.
* **Q-S6.** A current PCI DSS AOC (v4.x); the refund window; the duplicate-refund rule; the meaning of refund status `cancelled`; the IPN retry policy and `ipn_url` precedence;
  whether a repeated `tran_id` is rejected; a dispute notification or API.
* **Q-S7.** For the live refund API's IP registration: can one Owletly egress IP be registered once for all merchants who authorise Owletly, or must each merchant register it?

For the **founders**:

* **Q-F1.** Is the ৳ 25,500 one-time setup fee plus 2.5 % (3.5 % Amex) acceptable for small Bangladeshi merchants as the card fallback, and will Owletly tell merchants to apply
  to SSLCommerz themselves when the switch is turned on (Owletly cannot apply for them)?
* **Q-F2.** When the switch is on and bKash / Nagad direct are off, should SSLCommerz show wallets as well as cards (omit `multi_card_name`) by default?

For **counsel** (no conclusion drawn here): the PSO licence and PSS Act 2024 status; the escrow / proof-of-delivery regime for cards and wallets collected through a PSO
(legal §4.4, Q5); whether Owletly-hosted pages make Owletly a "marketplace" (legal Q16) now that a card gateway is involved; chargeback liability stays the merchant's under the MEF
(ADR-0021 counsel item 6).

## 16. Sources

All accessed **2026-12-03**.

* **[SC1]** SSLCOMMERZ, *Integrate API — Documentation (Version 4.00)* (page header "Updated: May 12th, 2019"; contains the 24/02/2025 `refund_trans_id` note):
  https://developer.sslcommerz.com/doc/v4/ (accessed 2026-12-03)
* **[SC2]** SSLCOMMERZ, *Sandbox Docs — Getting Started, Integration V4, Refund API, Order Query, Common Issues*: https://sandbox-gw.sslcommerz.com/docs (accessed 2026-12-03)
* **[SC3]** SSLCOMMERZ, *Onboarding Requirements*: https://sslcommerz.com/onboarding-requirements/ (accessed 2026-12-03)
* **[SC4]** SSLCOMMERZ, *FAQ*: https://sslcommerz.com/faq/ (accessed 2026-12-03)
* **[SC5]** SSLCOMMERZ, *Pricing*: https://sslcommerz.com/pricing/ (accessed 2026-12-03)
* **[SC6]** SSLCOMMERZ, *Our Certifications* (PSO licence, PCI DSS v3.2.1, ISO/IEC 27001:2013, CMMI-DEV, BTRC TVAS): https://sslcommerz.com/certifications/ (accessed 2026-12-03)
* **[SC7]** SSLCOMMERZ, *Terms and conditions* (merchant website requirements): https://sslcommerz.com/terms-and-conditions/ (accessed 2026-12-03)
* **[SC8]** SSLCOMMERZ, *Terms & Conditions* (basis of the Merchant Enrollment Form: obligations, settlement, chargeback, refunds): https://signup.sslcommerz.com/term-condition (accessed 2026-12-03)
* **[SC9]** SSLCOMMERZ, official PHP library *SSLCommerz-PHP* — `lib/SslCommerzNotification.php` (`validate`, `SSLCOMMERZ_hash_verify`), `config/config.php`, `pg_redirection/success.php`,
  `pg_redirection/ipn.php` (last commit 2026-06-14): https://github.com/sslcommerz/SSLCommerz-PHP (accessed 2026-12-03)
* **[SC10]** SSLCOMMERZ, *Payment Gateway* and *EMI* product pages: https://sslcommerz.com/payment-gateway/ , https://sslcommerz.com/emi/ (accessed 2026-12-03)
* **[N1]** The Daily Star, *SSLCOMMERZ gets payment system operator licence* (13 Dec 2022):
  https://www.thedailystar.net/business/news/sslcommerz-gets-payment-system-operator-licence-3195211 (accessed 2026-12-03)
* **[N2]** The Business Standard, *Payment gateway SSLCOMMERZ gets licence as payment system operator* (12 Dec 2022):
  https://www.tbsnews.net/economy/payment-gateway-sslcommerz-gets-licence-payment-system-operator-550310 (accessed 2026-12-03)
* **[N3]** Bangladesh Bank, payment system operator pages: https://www.bb.org.bd/en/index.php/financialactivity/pso — **not readable** (bot challenge; not bypassed) (accessed 2026-12-03)
* **[PCI1]** PCI Security Standards Council blog, *FAQ clarifies new SAQ A eligibility criteria for e-commerce merchants* (28 Feb 2025), summarising FAQ 1588:
  https://blog.pcisecuritystandards.org/faq-clarifies-new-saq-a-eligibility-criteria-for-e-commerce-merchants (accessed 2026-12-03; FAQ 1588 itself not fetched)
* Internal: [`kb/legal/bangladesh-payments-and-bkash.md`](../../legal/bangladesh-payments-and-bkash.md) §3.8, §4.1, §4.4, §8 (Q4, Q5, Q16); [ADR-0021](../../adr/0021-payment-providers.md);
  [ADR-0022](../../adr/0022-tax-per-market-country-locked.md); decision log D-057, D-060, D-585, D-586; `services/core/internal/modules/books/coa.go` (accounts 1155, 6310);
  `services/core/internal/integrations/payment/provider.go` (`Capabilities`) (read 2026-12-03).
