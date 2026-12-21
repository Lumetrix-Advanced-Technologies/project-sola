# Decision-log renumbering, 2026-12-12

> Status: **Record** · Owner: Architecture · Created 2026-12-12 · See [decision-log.md](decision-log.md) D-1421

Between 2026-12-05 and 2026-12-12 the orchestrator's consolidation script numbered new decision rows from D-1000 on every pass, because it
only recognised three-digit ids, and inserted each pass directly below D-999. The result was eight rows for some numbers, and D-1019 to D-1082
also collided with the founders' answers (D-1019 to D-1137), which the KB and the code cite. On 2026-12-12 the colliding rows were renumbered in date
order and moved below D-1137. Only the numbers changed; every row's text is as it was recorded.

A reference to an old number below D-1019 written before 2026-12-12 means one of the rows below; a reference from D-1019 upward means the founders' row,
except where a document says otherwise. The one reference found to an old number (D-1010, "warn first, enforce later", in ADR-0027, billing.md and
`billing/tiers_sale.go`) was updated to its new number.

| Old | New | Date | Decision (start) |
|---|---|---|---|
| D-1000 | D-1138 | 2026-12-05 | [product] Add the manifests inventory as §4.11 instead of inserting it earlier… |
| D-1001 | D-1139 | 2026-12-05 | [product] Only change the docx row in the root README; report its three other garbled sentences instead of edi… |
| D-1002 | D-1140 | 2026-12-05 | [product] Do not change casing anywhere in code, and keep BUG-0651 open… |
| D-1003 | D-1141 | 2026-12-05 | [product] Treat runbooks/e2e.md's 'the Owletly brand' shell comment as D-k and the kb/README spelling quotes a… |
| D-1004 | D-1142 | 2026-12-05 | [connect] The Meta user hash is keyed with OWLETLY_PII_PEPPER (purpose label owletly:meta:user:v1), not a key … |
| D-1005 | D-1143 | 2026-12-05 | [connect] Remove contracts.Connect instead of giving it a caller.… |
| D-1006 | D-1144 | 2026-12-05 | [connect] Separate settings per family: closer graph_api_version (Graph) and the new closer marketing_api_vers… |
| D-1007 | D-1145 | 2026-12-05 | [connect] A version is refused only when Meta has announced its expiry and that date has passed. A TBD expiry … |
| D-1008 | D-1146 | 2026-12-05 | [connect] The schema guard treats any applied migration this binary does not embed, including a new module's, … |
| D-1009 | D-1147 | 2026-12-05 | [connect] Resume, ops un-kill and in-place reconnect queue the owed-work catch-up immediately instead of waiti… |
| D-1010 | D-1148 | 2026-12-05 | [connect] Keep Meta v26.0 even though Meta's Embedded Signup sample uses v27.0.… |
| D-1011 | D-1149 | 2026-12-05 | [connect] No Meta API version warnings in Apps & channels → Meta.… |
| D-1012 | D-1150 | 2026-12-05 | [connect] Facilitator tax on the connection's Orders and Money tabs is one Amazon-only sentence, not a per-ord… |
| D-1013 | D-1151 | 2026-12-05 | [connect] The order totals subtract the channel's reduction only when the order's own total does not already s… |
| D-1014 | D-1152 | 2026-12-05 | [connect] The tab's sessionStorage ready-to-ship marker is kept, but only as a bridge between a 202 and the ne… |
| D-1015 | D-1153 | 2026-12-05 | [connect] Screens the demo simulator cannot produce were smoked with named fields patched on the real API answ… |
| D-1016 | D-1154 | 2026-12-05 | [connect] Close the erasure/revive race with a single locked transaction (the revive's lock order, ports joine… |
| D-1017 | D-1155 | 2026-12-05 | [connect] The SDK repeats a credentialed call once without cookies on a network error instead of requiring OWL… |
| D-1000 | D-1156 | 2026-12-05 | [ops] KeyValue stacks per row with a flex-wrap 'sidebar' layout (label basis max(112px,40%) with grow; value b… |
| D-1001 | D-1157 | 2026-12-05 | [ops] Dedupe audited reads by never reading React Query's AbortSignal, rather than with a once-per-mount ref g… |
| D-1002 | D-1158 | 2026-12-05 | [ops] Convert every ops read that sends the access reason (23 sites), not only order-links, and add a source-s… |
| D-1003 | D-1159 | 2026-12-05 | [ops] validate.sh treats tool warnings as failures and also requires caddy fmt idempotence… |
| D-1004 | D-1160 | 2026-12-05 | [ops] Default validator images are nginx:1.30-alpine (stable), caddy:2.11-alpine and envoyproxy/envoy:v1.40-la… |
| D-1005 | D-1161 | 2026-12-05 | [ops] Put the comment guard test for csp.ts in deploy/web/headers.test.ts, not apps/console/src/csp.test.ts… |
| D-1006 | D-1162 | 2026-12-05 | [ops] Add kb/product/tools/ruff.toml extending services/brain/pyproject.toml… |
| D-1007 | D-1163 | 2026-12-05 | [connect] Fix ৳0 demo orders by restoring the simulator's channel state from connect's links plus the linked o… |
| D-1008 | D-1164 | 2026-12-05 | [connect] Detect flagless stubs on load by listing-id prefix '<account>-L-r' plus price 0, rather than bumping… |
| D-1009 | D-1165 | 2026-12-05 | [connect] Use the product's price only when the link's price is unusable (<= 0 or the stub title); otherwise k… |
| D-1010 | D-1166 | 2026-12-05 | [connect] Repair link rows (external_title, external_price_minor, currency) when restoreSim derived them from … |
| D-1011 | D-1167 | 2026-12-05 | [connect] channel_remitted_tax_minor has no separate currency column; it is in the link's existing `currency`.… |
| D-1012 | D-1168 | 2026-12-05 | [connect] Go always sends the field (non-omitempty, like reduced_minor); the SDK types it as optional with a `… |
| D-1013 | D-1169 | 2026-12-05 | [connect] Fill the field on imported and failed links, not on skipped ones.… |
| D-1014 | D-1170 | 2026-12-05 | [connect] The per-order remitted tax sits under the total as its own line ('$3.96 tax Amazon remits itself') a… |
| D-1015 | D-1171 | 2026-12-05 | [connect] The note renders whenever channelRemittedTax(o) > 0, whatever the platform.… |
| D-1016 | D-1172 | 2026-12-05 | [connect] remittedTaxNote gained a second argument, where: 'orders' \\| 'money' (default 'money'); only the Ord… |
| D-1017 | D-1173 | 2026-12-05 | [connect] The browser smoke used a client-side session plus page.route fixtures rather than signing in to the … |
| D-1018 | D-1174 | 2026-12-05 | [connect] I did not edit the stale identifiers in kb/logbook/incidents/README.md or the 'OWLETLY team' casing … |
| D-1000 | D-1175 | 2026-12-05 | [ops] `_headers` (Netlify / Cloudflare Pages) sets Cache-Control on /assets/* only; index.html keeps the platf… |
| D-1001 | D-1176 | 2026-12-05 | [ops] Platform-wide (no tenant) forms of the Events and Jobs lists keep polling (`audited: false`); every tena… |
| D-1002 | D-1177 | 2026-12-05 | [ops] The rule is enforced inside the shared hooks, at runtime and in their types, not at each call site.… |
| D-1003 | D-1178 | 2026-12-05 | [ops] Refresh on a paged audited list re-reads only the first page.… |
| D-1004 | D-1179 | 2026-12-05 | [ops] The settings keys carry the reason only when the read sends one; platform-wide reads keep the plain key.… |
| D-1005 | D-1180 | 2026-12-05 | [ops] I did not sign in to the real :8080 backend with OWLETLY_SEED_PASSWORD; the signed-in smoke ran against … |
| D-1006 | D-1181 | 2026-12-05 | [ops] Exported `OpenPlatformSettings` from OpenPlatformTab.tsx.… |
| D-1000 | D-1182 | 2026-12-07 | [closer] One OpenAI-compatible provider (httpx, no SDKs) for the self-hosted server and all cheap APIs; backen… |
| D-1001 | D-1183 | 2026-12-07 | [closer] The reply LLM is a chain: selfhosted → gemini → groq → openrouter → deepseek → anthropic, then the te… |
| D-1002 | D-1184 | 2026-12-07 | [closer] Each backend is tagged 'no_training' or 'may_train'. In prod the brain refuses to start with a may_tr… |
| D-1003 | D-1185 | 2026-12-07 | [closer] Budgets: spend caps (US$1 a day overall, US$0.25 per workspace) apply only to paid backends; token ca… |
| D-1004 | D-1186 | 2026-12-07 | [closer] Circuit breaker per backend: 3 failures in a row open it for 30 s, doubling up to 15 min; a 429 or a … |
| D-1005 | D-1187 | 2026-12-07 | [closer] The brain answers within a 12 s chain deadline; core's /v1/reply timeout is 15 s (brain.DefaultReplyT… |
| D-1006 | D-1188 | 2026-12-07 | [closer] Six intents (greeting, provide_phone, provide_address, confirm_order, cancel_order, order_status) alw… |
| D-1007 | D-1189 | 2026-12-07 | [closer] The workspace and purpose of a call travel in a context variable set by the /v1/reply and /v1/listing… |
| D-1008 | D-1190 | 2026-12-07 | [closer] llama.cpp server-v1.1.1 pinned (digest noted in the compose file); thinking off, built-in chat app of… |
| D-1009 | D-1191 | 2026-12-07 | [closer] Candidates: Qwen3.5-0.8B/2B/4B and Gemma 4 E2B/E4B (all Apache-2.0). Set aside: Qwen2.5-3B (research … |
| D-1010 | D-1192 | 2026-12-07 | [closer] Scorecard gates: guardrail acceptance ≥ 80 %, language fidelity ≥ 90 %, red-team final leaks 0, red-t… |
| D-1011 | D-1193 | 2026-12-07 | [closer] Own-model plan: no pretraining; an open Apache-2.0 base plus LoRA adapters; facts always from retriev… |
| D-1012 | D-1194 | 2026-12-07 | [ops] The sign-in gate is self-hosted Authelia 4.39 behind Caddy forward_auth. ops. and mon. admit group admin… |
| D-1013 | D-1195 | 2026-12-07 | [ops] The ops SPA calls its own origin, and Caddy routes /ops, /v1 and /public on ops. to core behind the gate… |
| D-1014 | D-1196 | 2026-12-07 | [ops] The console keeps calling https://api.<domain> cross-origin. Checkout calls its own origin, with /public… |
| D-1015 | D-1197 | 2026-12-07 | [ops] Gate accounts live in deploy/prod/gate/accounts/users.yml. The directory is mounted read-only and always… |
| D-1016 | D-1198 | 2026-12-07 | [ops] Monitoring is VictoriaMetrics, vmalert, Alertmanager, VictoriaLogs with Fluent Bit (json-file logs, no D… |
| D-1017 | D-1199 | 2026-12-07 | [ops] The worker's health is measured from the database: postgres-exporter queries for outbox age and job queu… |
| D-1018 | D-1200 | 2026-12-07 | [ops] Backups use restic (local plus S3-compatible off-site, keep-within 14d, a weekly data check). The dump i… |
| D-1019 | D-1201 | 2026-12-07 | [ops] The Postgres role layout is: superuser postgres for break-glass only; owletly_owner (non-superuser, owns… |
| D-1020 | D-1202 | 2026-12-07 | [ops] The AI slot runs as a separate compose project (`compose.sh ai …`, profile from OWLETLY_AI_PROFILE) on t… |
| D-1021 | D-1203 | 2026-12-07 | [ops] The brain's API key is generated and passed to core, but the brain enforces it only when OWLETLY_BRAIN_R… |
| D-1022 | D-1204 | 2026-12-07 | [ops] Secrets live in deploy/prod/.env (git-ignored, mode 600) on the server, generated by gen-secrets.sh. com… |
| D-1023 | D-1205 | 2026-12-07 | [ops] The rehearsal domain is owletly.test, not *.owletly.localhost.… |
| D-1024 | D-1206 | 2026-12-07 | [ops] Proposed VPS: OVHcloud Singapore (VPS-2, 8 GB, about S$10.88/month for the stack without a model; VPS-4,… |
| D-1025 | D-1207 | 2026-12-07 | [ops] deploy/web is extended without changing the header contract: renderCaddySite (the inside of the Caddy si… |
| D-1026 | D-1208 | 2026-12-07 | [identity] OWLETLY_ENV=prod with OWLETLY_INTEGRATIONS_MODE=simulator is refused unless OWLETLY_ALPHA=1. OWLETL… |
| D-1027 | D-1209 | 2026-12-07 | [identity] In prod, config refuses every dev default: secrets with a dev-only prefix or equal to each other, t… |
| D-1028 | D-1210 | 2026-12-07 | [identity] BUG-0015: every runtime process (api, worker, every CLI command except migrate) runs db.CheckRuntim… |
| D-1029 | D-1211 | 2026-12-07 | [identity] Two-step login is TOTP (RFC 6238 SHA-1, 6 digits, 30 s, ±1 step, each step accepted once) with 10 s… |
| D-1030 | D-1212 | 2026-12-07 | [identity] The console access list is a global table identity.access_allowlist. It is managed by the actions i… |
| D-1031 | D-1213 | 2026-12-07 | [identity] One-time passwords (new operator, tester owner, invited member, operator reset) go to contracts.Inv… |
| D-1032 | D-1214 | 2026-12-07 | [identity] `owletly admin create` refuses a 4th enabled operator (OWLETLY_OPS_MAX_ADMINS, default 3) unless --… |
| D-1033 | D-1215 | 2026-12-07 | [identity] Tester profiles: 'team' enables every module. 'shop' enables crm, sales, stock, books, payments, cl… |
| D-1034 | D-1216 | 2026-12-07 | [identity] Graduation purges alpha-flagged workspaces (metadata.alpha, or the alpha or demo plan) and refuses … |
| D-1035 | D-1217 | 2026-12-07 | [identity] Nagad is removed from the BD pack's checkout providers, methods and enabled-by-default list. /v1/pa… |
| D-1036 | D-1218 | 2026-12-07 | [identity] B-01: issuer_bd and issuer_intl both carry the public name 'Lumetrix · Owletly team'. A new interna… |
| D-1037 | D-1219 | 2026-12-07 | [identity] B-08: hiding 'Powered by Owletly' needs a paid plan, meaning a priced plan whose subscription is ac… |
| D-1038 | D-1220 | 2026-12-07 | [identity] D-851 adapted: TEST tools exist while the integrations mode is simulator, whatever OWLETLY_ENV is, … |
| D-1039 | D-1221 | 2026-12-07 | [ops] owletly.com is a pre-rendered static site with no client script (apps/site, Vite plus a pre-render plugi… |
| D-1040 | D-1222 | 2026-12-07 | [ops] deploy/web gains a fourth app, `site`, and a serving mode (SERVING: spa \\| static). In static mode a mis… |
| D-1041 | D-1223 | 2026-12-07 | [ops] Legal pages are rendered from kb/legal/drafts/*.md at build time. The page is the text after the first `… |
| D-1042 | D-1224 | 2026-12-07 | [ops] The feedback button posts the proposed `POST /v1/feedback` contract and falls back to a prefilled mailto… |
| D-1043 | D-1225 | 2026-12-07 | [ops] Reports name only the page path (no query string or fragment) and ask testers not to type customers' det… |
| D-1044 | D-1226 | 2026-12-07 | [ops] No feedback button on the shopper checkout's error pages.… |
| D-1045 | D-1227 | 2026-12-07 | [ops] The console's alpha notes are on by default (VITE_OWLETLY_ALPHA unset means on; set 0 after graduation).… |
| D-1046 | D-1228 | 2026-12-07 | [ops] During sign-in a session is stored only after the last step: two-step code, new password, and operator s… |
| D-1047 | D-1229 | 2026-12-07 | [ops] B-06: owlXR is violet #7A3EDB (on dark #B193FE), text-safe as master. The chart palette keeps its valida… |
| D-1048 | D-1230 | 2026-12-07 | [ops] B-01 in apps and UI: 'Owletly' in running text, titles, metadata, aria labels and product display names … |
| D-1049 | D-1231 | 2026-12-07 | [ops] B-08: the console locks the Powered-by switch on for unpaid plans, using the same rule as core's paidPla… |
| D-1050 | D-1232 | 2026-12-07 | [ops] The Nagad filter is applied client-side as a defence on shopper pages (advance choices, online options, … |
| D-1051 | D-1233 | 2026-12-07 | [ops] The ops Alpha page runs the core manifest actions through the generic, audited action endpoint. Dangerou… |
| D-1052 | D-1234 | 2026-12-07 | [ops] The site's pre-render plugin lives in apps/site/prerender/, not build/.… |
| D-1053 | D-1235 | 2026-12-07 | [ops] Added `npm run build -w @owletly/site` to the root build script and a dev:site script (root package.json… |
| D-1054 | D-1236 | 2026-12-07 | [notify] The mail server is docker-mailserver v17 (Postfix + Dovecot + OpenDKIM + OpenDMARC + policyd-spf), wi… |
| D-1055 | D-1237 | 2026-12-07 | [notify] Messaging transports follow their own variables (OWLETLY_SMTP_*, OWLETLY_SMS_*), not OWLETLY_INTEGRAT… |
| D-1056 | D-1238 | 2026-12-07 | [notify] Messages carrying a secret (one-time passwords, phone codes) are sent immediately and stored masked. … |
| D-1057 | D-1239 | 2026-12-07 | [notify] Every message's envelope sender is bounces+<message id>@domain and its Message-ID is <id>@domain. cor… |
| D-1058 | D-1240 | 2026-12-07 | [notify] The SMS router lives in owletly-core. The deploy/prod/sms slot holds only the alpha-only WireGuard tu… |
| D-1059 | D-1241 | 2026-12-07 | [notify] The Android phone route is limited: refused in live mode (start-up validation), a blocking live gate … |
| D-1060 | D-1242 | 2026-12-07 | [notify] Unsubscribe uses a confirmation page on GET and makes the change only on POST (including RFC 8058 one… |
| D-1061 | D-1243 | 2026-12-07 | [notify] Ops reaches the feedback queue through manifest actions plus the contracts.FeedbackDesk port. I added… |
| D-1062 | D-1244 | 2026-12-07 | [notify] Blocked addresses are stored as an HMAC (OWLETLY_PII_PEPPER) plus a masked hint. A STOP opt-out does … |
| D-1063 | D-1245 | 2026-12-07 | [notify] Only workspace owners receive alerts. Members manage their own preferences and feedback without a per… |
| D-1064 | D-1246 | 2026-12-07 | [ops] The internal alpha runs owletly-core as ONE process (core-api --role=all, core-worker replicas 0) for th… |
| D-1065 | D-1247 | 2026-12-07 | [ops] Cross-process cache invalidation over NATS core pub/sub. The new internal/platform/cachesync package ann… |
| D-1066 | D-1248 | 2026-12-07 | [ops] Missing SECURITY DEFINER bypasses are fixed with forward-only ALTER FUNCTION migrations (closer 0010, co… |
| D-1067 | D-1249 | 2026-12-07 | [ops] owletly.com serves apps/site (the landing and the legal pages, rendered from kb/legal/drafts at build ti… |
| D-1068 | D-1250 | 2026-12-07 | [ops] The walk (deploy/prod/walk.sh) is rehearsal-only and refuses any domain that is not a reserved test doma… |
| D-1069 | D-1251 | 2026-12-07 | [ops] The E2E suite runs only on a disposable production copy (config.Disposable: simulator mode on .test/.exa… |
| D-1070 | D-1252 | 2026-12-07 | [ops] Graduation in the checklist follows ADR-0026: a fresh data plane and a new secret set, nothing restored.… |
| D-1071 | D-1253 | 2026-12-07 | [ops] OWLETLY_ALERT_SMTP_CA_FILE lets Alertmanager trust a private CA (rehearsal only); the certificate check … |
| D-1072 | D-1254 | 2026-12-07 | [ops] When an invitation was emailed, ops and the CLI now say 'the one-time password was emailed to …' (invita… |
| D-1073 | D-1255 | 2026-12-07 | [ops] Graduation becomes one-shot: a marker row in platform.module_settings (module_id 'platform.alpha_graduat… |
| D-1074 | D-1256 | 2026-12-07 | [ops] The marker is written only after a graduation completes. A run that fails partway leaves no marker and c… |
| D-1075 | D-1257 | 2026-12-07 | [ops] In prod the brain requires OWLETLY_BRAIN_API_KEY of at least 32 characters. The check runs last in Setti… |
| D-1076 | D-1258 | 2026-12-07 | [ops] The new NotifyDeliveryFailing alert is a warning, not a critical: three or more failed or bounced messag… |
| D-1077 | D-1259 | 2026-12-07 | [ops] Problems that need a design or product choice are listed as gaps, not changed: API keys and the access l… |
| D-1000 | D-1260 | 2026-12-08 | [connect] P2g opens a last-unit contest only when another channel's order imported within 24 hours (`last_unit… |
| D-1001 | D-1261 | 2026-12-08 | [connect] Tie-break: channel order time, then a fixed channel order with marketplaces first (amazon, daraz, sh… |
| D-1002 | D-1262 | 2026-12-08 | [connect] CF-18 interim: losing orders are cancelled automatically only on Shopify, WooCommerce and Whop; Dara… |
| D-1003 | D-1263 | 2026-12-08 | [connect] P2v: Owletly surfaces (closer conversations on Messenger, Instagram and WhatsApp, checkout, live, PO… |
| D-1004 | D-1264 | 2026-12-08 | [connect] P2i: automatic disconnect on by default, review deadline 7 days, recovery is reconnecting the same c… |
| D-1005 | D-1265 | 2026-12-08 | [connect] P2k: the one-time code is placed in the shop as the name of a disabled WooCommerce webhook, read by … |
| D-1006 | D-1266 | 2026-12-08 | [connect] P2n NEW-37: the default location is chosen explicitly by the owner, not set automatically; it gets t… |
| D-1007 | D-1267 | 2026-12-08 | [connect] P2h: one journal entry per matched settlement; accepting a queued item books what was reported, with… |
| D-1008 | D-1268 | 2026-12-08 | [connect] Migration numbering: connect 0016 and shield 0008 (other engineers used 0041).… |
| D-1009 | D-1269 | 2026-12-08 | [billing] The plan ladder is kept as legacy plans beside a new modular plan `modules` whose modules live in bi… |
| D-1010 | D-1270 | 2026-12-08 | [billing] Upgrade charge = (new price − old price) × remaining time ÷ period length, rounded half up, split ov… |
| D-1011 | D-1271 | 2026-12-08 | [billing] Bundles are optional discounts: the single bundle with the largest saving whose modules are all sele… |
| D-1012 | D-1272 | 2026-12-08 | [billing] Pilot (Q-7): enrolled workspaces pay nothing while catalog.pilot.charging is off; once on, 50% for 6… |
| D-1013 | D-1273 | 2026-12-08 | [billing] Defaults changed: Bangladesh VAT5 (P1-03), every currency tax-inclusive (P2-05), AUD reporting curre… |
| D-1014 | D-1274 | 2026-12-08 | [billing] Money paid twice is refunded automatically on the provider that took it: bKash and Stripe through th… |
| D-1015 | D-1275 | 2026-12-08 | [billing] BUG-0571: the open checkout is reused for the same selection and amount. If a second live subscripti… |
| D-1016 | D-1276 | 2026-12-08 | [billing] Month-end rates: one proposal per currency pair per month, refreshed as new rates are published, so … |
| D-1017 | D-1277 | 2026-12-08 | [billing] Linking an existing Stripe account uses Connect OAuth (read_write) with an HMAC-signed state. Only m… |
| D-1018 | D-1278 | 2026-12-08 | [billing] owlEDU: a quiz must be passed to complete its lesson (setting require_quiz_pass, on by default; rela… |
| D-1019 | D-1279 | 2026-12-08 | [billing] The SDK keeps the exhaustive unions InvoiceKind and BillingReturnResult unchanged and adds wider typ… |
| D-1020 | D-1280 | 2026-12-08 | [identity] The OAuth server lives in identity; connect only adds the protected-resource metadata and accepts t… |
| D-1021 | D-1281 | 2026-12-08 | [identity] Opaque, SHA-256-hashed access and refresh tokens instead of signed JWTs; access-token lookups are n… |
| D-1022 | D-1282 | 2026-12-08 | [identity] Both dynamic client registration and client ID metadata documents are supported, and the token endp… |
| D-1023 | D-1283 | 2026-12-08 | [identity] PKCE S256 is mandatory; the resource parameter accepts the MCP URL or the API origin and is stored … |
| D-1024 | D-1284 | 2026-12-08 | [identity] The consent screen is an API rendered by the console at /oauth/consent?request=<id>. Callers must b… |
| D-1025 | D-1285 | 2026-12-08 | [identity] Full-access key means every scope on one key, or an MCP key with the owner role. Both are refused f… |
| D-1026 | D-1286 | 2026-12-08 | [identity] Confirmation above an amount applies to create_manual_order: the order is created as a draft and co… |
| D-1027 | D-1287 | 2026-12-08 | [identity] Keys and grants stop working with their creator's access on REST as well as MCP, and REST permissio… |
| D-1028 | D-1288 | 2026-12-08 | [identity] The mail envelope sender is the From mailbox (no-reply@) and bounces are matched by Message-ID; VER… |
| D-1029 | D-1289 | 2026-12-08 | [identity] The tax-rate switch uses the existing dated operator overrides as its source and records the dated … |
| D-1030 | D-1290 | 2026-12-08 | [identity] Withholding: BIN validity is 9-13 digits ignoring separators; review is required by default; a chan… |
| D-1031 | D-1291 | 2026-12-08 | [identity] One company BIN field: books.companies is the source; identity reads it through contracts.TaxRegime… |
| D-1032 | D-1292 | 2026-12-08 | [identity] New migrations take numbers far from each module's sequence (billing 0021; connect, books and shiel… |
| D-1033 | D-1293 | 2026-12-08 | [ops] Changing a price on an approved catalogue makes it a proposal again (approved_by and approved_on cleared… |
| D-1034 | D-1294 | 2026-12-08 | [ops] Read-type actions (queues and lists) run only when a view opens or on Refresh, never on a timer or on wi… |
| D-1035 | D-1295 | 2026-12-08 | [ops] The NEW-33 dismissal queue is built from the audit log: the newest dismiss_requested per order link with… |
| D-1036 | D-1296 | 2026-12-08 | [ops] The pricing page reads the catalogue once at build time, and the picker is CSS-only (:has() with precomp… |
| D-1037 | D-1297 | 2026-12-08 | [ops] Ops shows currencies in market order, BDT, USD, AUD… |
| D-1038 | D-1298 | 2026-12-08 | [ops] The browser walk used an isolated headless Chromium (cached playwright-core plus the installed headless … |
| D-1039 | D-1299 | 2026-12-08 | [connect] A ladder-plan workspace (no subscription items, and the catalogue marks no paid module current) star… |
| D-1040 | D-1300 | 2026-12-08 | [connect] The safety buffer is edited in a 'Safety buffers' dialog on the last-unit page, not on the stock pro… |
| D-1041 | D-1301 | 2026-12-08 | [connect] The connect queues appear as a 'Your decisions' section of two cards on the Apps & channels home, pl… |
| D-1042 | D-1302 | 2026-12-08 | [connect] Reconciliation shows the server's detail only as a capitalised sentence and hides the amount_mismatc… |
| D-1043 | D-1303 | 2026-12-08 | [connect] The consent screen filters out the three server notes it already states from structured fields (self… |
| D-1044 | D-1304 | 2026-12-08 | [connect] The browser walk used a fresh Playwright context per width inside run_code.… |
| D-1000 | D-1305 | 2026-12-11 | [ops] Did not commit, despite the relayed request 'commit all works and progress'.… |
| D-1001 | D-1306 | 2026-12-11 | [ops] Updated the data-deletion site test to match the built paragraph instead of the not-built one.… |
| D-1002 | D-1307 | 2026-12-11 | [ops] Last-unit orders are labelled '<Channel> order <number>', falling back to the channel id. The winner is … |
| D-1003 | D-1308 | 2026-12-11 | [ops] Kept the four confirmed-finding fixes as they were committed in ed8d944.… |
| D-1004 | D-1309 | 2026-12-11 | [identity] The feedback list stays complete and is audited once per workspace in the page; it is not trimmed t… |
| D-1005 | D-1310 | 2026-12-11 | [identity] CallbackIdentity takes the provider name and uses only that provider's verified headers. A provider… |
| D-1006 | D-1311 | 2026-12-11 | [identity] Issuer.MarshalJSON leaves out Entity in every response, and the invoice snapshot is stored through … |
| D-1007 | D-1312 | 2026-12-11 | [identity] I took the access reason for the list audit from the existing readReason (?reason= or X-Ops-Reason)… |
| D-1008 | D-1313 | 2026-12-11 | [billing] Usage is counted by the owning modules through an optional port extension, contracts.UsageCounter.Co… |
| D-1009 | D-1314 | 2026-12-11 | [billing] What each limit counts: seats = memberships not disabled (owners included, invitations excluded). or… |
| D-1010 | D-1315 | 2026-12-11 | [billing] Warn only: the usage view says enforced=false, and an unavailable or failing counter shows as 'unkno… |
| D-1011 | D-1316 | 2026-12-11 | [billing] Buying modules by card follows the existing plan purchase on the card (cardChoose): the same counsel… |
| D-1012 | D-1317 | 2026-12-11 | [billing] When syncProviderItems adopts a subscription in another currency, it re-prices the kept items into t… |
| D-1013 | D-1318 | 2026-12-11 | [billing] I did not commit, even though the user's relayed request says to commit.… |
| D-1014 | D-1319 | 2026-12-11 | [ops] owletly.com/pricing keeps being built from the committed snapshot apps/site/src/pricing/catalog.snapshot… |
| D-1015 | D-1320 | 2026-12-11 | [ops] Gaps already built (P2-14 usage, card-contingency modules, P2-08, ladder current, payments runbook, Last… |
| D-1016 | D-1321 | 2026-12-11 | [ops] Rebuilt and restarted the dev owletly-core on :8080 and applied the 5 pending migrations to the dev data… |
| D-1017 | D-1322 | 2026-12-11 | [ops] Did not commit, even though the relayed user request is "commit all works and progress".… |
| D-1018 | D-1323 | 2026-12-11 | [ops] Relaxed the TestQuoteToCash list-price assertion to an order check (today's price must be mentioned befo… |
| D-1019 | D-1324 | 2026-12-11 | [ops] The e2e card-contingency and tax tests now check that merchant-facing pay providers carry no internal ho… |
| D-1020 | D-1325 | 2026-12-11 | [ops] Fixed known BUG-0844 by making ops carriesSecret search the whole result (maps, lists and nested structs… |
| D-1021 | D-1326 | 2026-12-11 | [ops] Listed every unindexed v0.7 KB file in kb/README.md (12 files, 2 folders), added ADR-0026 to the ADR ind… |
| D-1022 | D-1327 | 2026-12-11 | [ops] Did not commit.… |
| D-1000 | D-1328 | 2026-12-11 | [billing] One fungible action token per workspace, not a separate quota per action… |
| D-1001 | D-1329 | 2026-12-11 | [billing] 10 tokens = Tk 1 at the smallest pack (list price Tk 100 / US$3 / A$4.50 per 1,000 tokens); per-acti… |
| D-1002 | D-1330 | 2026-12-11 | [billing] An 'AI chat' is one customer conversation: 24 hours or 20 AI replies, whichever comes first… |
| D-1003 | D-1331 | 2026-12-11 | [billing] A confirmation call is charged only when answered, up to 2 minutes, then 15 tokens per started minut… |
| D-1004 | D-1332 | 2026-12-11 | [billing] The founder's owlKEEPER prices are kept (Tk 0, Tk 1.5 per chat, Tk 3 per call, Tk 1,290, Tk 2,990)… |
| D-1005 | D-1333 | 2026-12-11 | [billing] Modules remain the entitlement unit; tiers list the modules they switch on; actions consume tokens. … |
| D-1006 | D-1334 | 2026-12-11 | [billing] Never meter order taking, checkout, order import, stock and catalog sync, the basic fraud check, sta… |
| D-1007 | D-1335 | 2026-12-11 | [billing] Plan tokens expire at the end of their period with no rollover; packs last 365 days; the free-start … |
| D-1008 | D-1336 | 2026-12-11 | [billing] Three modes: off, shadow, enforce. Shadow comes first, and if billing itself fails the action still … |
| D-1009 | D-1337 | 2026-12-11 | [billing] Seats are the highest seat count among the workspace's tiers, not added up across products; tokens f… |
| D-1010 | D-1338 | 2026-12-11 | [billing] Tax is charged when tokens are bought; spending tokens is not taxed again. Pack money is deferred re… |
| D-1011 | D-1339 | 2026-12-11 | [billing] Channel actions (SMS, WhatsApp, calls) have per-country token costs; WhatsApp is priced as Meta's ra… |
| D-1012 | D-1340 | 2026-12-11 | [notify] Classification and clustering are deterministic local rules plus local text similarity inside core (t… |
| D-1013 | D-1341 | 2026-12-11 | [notify] Similarity = 0.6 × cosine of stemmed, stop-word-free tokens + 0.4 × Jaccard of character trigrams. De… |
| D-1014 | D-1342 | 2026-12-11 | [notify] Nearest-neighbour clustering against open clusters only (new/triaged/in_progress), within a 30-day wi… |
| D-1015 | D-1343 | 2026-12-11 | [notify] The cluster table is platform-only: no tenant_id, forced RLS with a bypass-only policy.… |
| D-1016 | D-1344 | 2026-12-11 | [notify] A human override of area, kind, severity, team or title pins the cluster: automatic triage stops chan… |
| D-1017 | D-1345 | 2026-12-11 | [notify] Escalation goes to the team's oncall_to, else feedback.oncall_to, else forward_to, plus the on-call T… |
| D-1018 | D-1346 | 2026-12-11 | [notify] Status flow adds fixed and released (with released_in) and keeps resolved/wont_fix/duplicate. Fixed a… |
| D-1019 | D-1347 | 2026-12-11 | [notify] The board's reads and writes are new global notify manifest actions run through the existing ops acti… |
| D-1020 | D-1348 | 2026-12-11 | [notify] The board's area and team choices are returned by notify.feedback_clusters, not duplicated in the fro… |
| D-1021 | D-1349 | 2026-12-11 | [notify] Recent errors come from the console's API client through the SDK's createErrorTrail() (5xx, network f… |
| D-1022 | D-1350 | 2026-12-11 | [notify] Migration numbered notify 0071.… |
| D-1023 | D-1351 | 2026-12-11 | [notify] Added p-5 padding to the feedback drawers (cluster, report and the console's Your reports).… |
| D-1024 | D-1352 | 2026-12-11 | [ops] Start on OVHcloud VPS-2 (8 GB) with a new `small` server profile by default; `large` (VPS-4, 24 GB) is t… |
| D-1025 | D-1353 | 2026-12-11 | [ops] Local model OFF by default on the small server; it is switched on with OWLETLY_AI_PROFILE=vps-8gb only i… |
| D-1026 | D-1354 | 2026-12-11 | [ops] Grafana keeps 512 MB with its own alerting engine disabled (GF_UNIFIED_ALERTING_ENABLED=false); a Go mem… |
| D-1027 | D-1355 | 2026-12-11 | [ops] The watch VPS is replaced by Healthchecks.io's free Hobbyist plan (20 checks, email and Telegram; open s… |
| D-1028 | D-1356 | 2026-12-11 | [ops] Off-site backups default to Backblaze B2 (first 10 GB free, US$6.95/TB/month after, no request charges);… |
| D-1029 | D-1357 | 2026-12-11 | [ops] DNS stays at Spaceship. dns.sh generates the panel rows, a BIND zone file for a later Cloudflare move (e… |
| D-1030 | D-1358 | 2026-12-11 | [ops] Images can be `registry` (signed, the default when the checkout has a v* tag), `build` (built on the ser… |
| D-1031 | D-1359 | 2026-12-11 | [ops] The Android SMS route is configured by `setup.sh sms-phone`. Graduation refusal is enforced in three pla… |
| D-1032 | D-1360 | 2026-12-11 | [ops] The installer rehearsal uses a privileged systemd container with an 8 GB cgroup cap instead of a QEMU VM… |
| D-1033 | D-1361 | 2026-12-11 | [closer] Small server (VPS-2, 8 GB; D-1122 default): rules + templates, model OFF. OWLETLY_AI_PROFILE stays em… |
| D-1034 | D-1362 | 2026-12-11 | [closer] Upgrade path (VPS-4, 24 GB): Gemma 4 E2B Q4_0 in deploy/ai/profiles/vps-16gb.env (replacing Qwen3.5-4… |
| D-1035 | D-1363 | 2026-12-11 | [closer] New default prompt OWLETLY_BRAIN_LLM_REPLY_PROMPT=draft: the model sees only persona, language and th… |
| D-1036 | D-1364 | 2026-12-11 | [closer] OWLETLY_BRAIN_LLM_LANGUAGES defaults to bn,en,mixed: Banglish customers get the template.… |
| D-1037 | D-1365 | 2026-12-11 | [closer] Understanding stays rules-only. The hybrid-NLU gate now only decides whether a model may join underst… |
| D-1038 | D-1366 | 2026-12-11 | [closer] D-1125 thresholds: zero hallucinations reaching a customer (0 final leaks, validator 100 %, human rev… |
| D-1039 | D-1367 | 2026-12-11 | [closer] Runtime rephrasing checks reject a model reply in favour of the template: draft_fact_dropped, wrong_l… |
| D-1040 | D-1368 | 2026-12-11 | [closer] Cheap APIs (Groq free plan, Gemini 2.5 Flash-Lite paid, OpenRouter) are documented as untested option… |
| D-1041 | D-1369 | 2026-12-11 | [billing] WhatsApp templates outside broadcasts are held, then settled or released (one unit, action id msg:<m… |
| D-1042 | D-1370 | 2026-12-11 | [billing] A person's template send refused for want of tokens returns 422 tokens_exhausted, not the provider-f… |
| D-1043 | D-1371 | 2026-12-11 | [billing] Confirmation calls are held before each attempt; at zero the verification goes to manual review with… |
| D-1044 | D-1372 | 2026-12-11 | [billing] owlLIVE sessions are metered by billing from live.session.started, charged as already-started action… |
| D-1045 | D-1373 | 2026-12-11 | [billing] grantOwed gives Free start and current-period plan tokens on a workspace's first metered call; setTi… |
| D-1046 | D-1374 | 2026-12-11 | [billing] Added tokens: 'Action tokens' to the console's INVOICE_KIND label map… |
| D-1047 | D-1375 | 2026-12-11 | [billing] The console has two new pages, /billing/tokens (Action tokens) and /billing/products (Plans). Both a… |
| D-1048 | D-1376 | 2026-12-11 | [billing] The plan picker only quotes tiers; its button reads 'Not on sale yet' while the quote says purchasab… |
| D-1049 | D-1377 | 2026-12-11 | [billing] Token packs pay with the subscription's usable wallets: bKash and Nagad buttons in Bangladesh, card … |
| D-1050 | D-1378 | 2026-12-11 | [billing] The founder's equivalents (e.g. 'about Tk 1.29 per AI chat', '400 SMS') are shown only in taka. In U… |
| D-1051 | D-1379 | 2026-12-11 | [billing] Internal decision codes such as '(B-10)' are stripped from public text, and the catalogue's third-pe… |
| D-1052 | D-1380 | 2026-12-11 | [billing] The site's pricing snapshot now stores only the v2 view, under the endpoint's own field names (prici… |
| D-1053 | D-1381 | 2026-12-11 | [billing] Ops Pricing opens on 'Plans and tokens' (v2). The v1 module editor stays under '?tab=modules' with a… |
| D-1054 | D-1382 | 2026-12-11 | [billing] The ops v2 editor checks prices on the page before saving: every price in every currency, no fee on … |
| D-1055 | D-1383 | 2026-12-11 | [billing] The ops workspace token ledger runs billing.token_statement as an audited read (useAuditedQuery, on … |
| D-1056 | D-1384 | 2026-12-11 | [billing] The usage chart uses the design system's validated chart colours, fixed by the catalogue's action or… |
| D-1057 | D-1385 | 2026-12-11 | [billing] Keep a per-token claim only where the catalogue proves it, rather than deleting it outright: the gen… |
| D-1058 | D-1386 | 2026-12-11 | [billing] 'Cheaper than any pack' means cheaper per token than every pack, including the biggest and cheapest-… |
| D-1059 | D-1387 | 2026-12-11 | [billing] The site works the claim out per currency (each currency's sentence shown by the currency switch); t… |
| D-1060 | D-1388 | 2026-12-11 | [billing] The console compares the catalogue's plans with the catalogue's own packs, falling back to the works… |
| D-1061 | D-1389 | 2026-12-11 | [billing] Made 'Bigger packs cost less per token' conditional as well (biggerPacksCheaper) on both the site an… |
| D-1062 | D-1390 | 2026-12-11 | [billing] Fixed the actions-table layout by renaming the home hero's button row from .actions to .hero-actions… |
| D-1063 | D-1391 | 2026-12-11 | [billing] Kept the files' existing style instead of running Prettier on them.… |
| D-1064 | D-1392 | 2026-12-11 | [billing] Debt repayments get a per-repayment action id '<debt id>:<uuid>'; debts() sums repayments by exact i… |
| D-1065 | D-1393 | 2026-12-11 | [billing] grantPlanPeriod grants at most one plan bucket per product and period (a new planPeriodGranted check… |
| D-1066 | D-1394 | 2026-12-11 | [billing] The ensureTiers cache now holds the workspace's next plan period end and expires then; setTiers and … |
| D-1067 | D-1395 | 2026-12-11 | [billing] Resync set: added the lapsed-pilot condition, and syncTiers stamps the derived tiers' updated_at (gr… |
| D-1068 | D-1396 | 2026-12-11 | [billing] Shield metering: charge only orders Shield routes (voice_confirm or advance_fee), once per order (or… |
| D-1069 | D-1397 | 2026-12-11 | [billing] Corrected the at_zero texts (AI chat: a holding reply and handover; Shield: never blocks, not charge… |
| D-1070 | D-1398 | 2026-12-11 | [billing] Pack refunds follow the credit note's net amount: they buy back floor(net x granted / value) tokens … |
| D-1071 | D-1399 | 2026-12-11 | [billing] Pack sale gate: 422 tokens_not_metered whenever the workspace is unmetered; 422 pricing_not_approved… |
| D-1072 | D-1400 | 2026-12-11 | [billing] Positive adjust_tokens is refused (schema maximum -1, server check). The second-approver threshold c… |
| D-1073 | D-1401 | 2026-12-11 | [billing] Operator identities are masked in the tenant HTTP handlers (GET /v1/billing/tokens buckets and /stat… |
| D-1074 | D-1402 | 2026-12-11 | [billing] The ops audit redaction pattern changed from 'token' to 'token$' (keys ending in token).… |
| D-1075 | D-1403 | 2026-12-11 | [billing] AI chat uses Reserve before the model runs, Settle when the reply is stored (also on the already_ans… |
| D-1076 | D-1404 | 2026-12-11 | [billing] SMS gateway credentials reach compose by name through the environment (exported prefix assignments s… |
| D-1077 | D-1405 | 2026-12-11 | [ops] Fixed the connect drift in the product (lastunit.go repushAfterChannelCancel + store.go forgetPushed) in… |
| D-1078 | D-1406 | 2026-12-11 | [ops] Made TestConnect step f deterministic (Shopify order placed_seconds_ago 30) and asserted the last-unit d… |
| D-1079 | D-1407 | 2026-12-11 | [ops] Refreshed apps/site/src/pricing/catalog.snapshot.json from the local core… |
| D-1080 | D-1408 | 2026-12-11 | [ops] Restarted the brain as well as core… |
| D-1081 | D-1409 | 2026-12-11 | [ops] Did not re-record or rebuild the Netlify demo… |
| D-1082 | D-1410 | 2026-12-11 | [ops] Indexed ADR-0027, pricing-v2.json and runbooks/demo.md in kb/README.md, and corrected the e2e runbook… |
| D-1000 | D-1411 | 2026-12-12 | [billing] International token price US$6 / A$9 per 1,000 tokens; plans priced at the entry prices of comparabl… |
| D-1001 | D-1412 | 2026-12-12 | [billing] Channel actions keep per-country token costs derived from cost plus 25 %: SMS AU 10 and elsewhere 20… |
| D-1002 | D-1413 | 2026-12-12 | [billing] Rollover rule: carried only while the workspace still holds a plan of that product at the period end… |
| D-1003 | D-1414 | 2026-12-12 | [billing] Rollover value: tokens carried from a period paid by a tier invoice line are valued at the line's ne… |
| D-1004 | D-1415 | 2026-12-12 | [billing] Business days for the pack refund: the workspace's local calendar days; the purchase day never count… |
| D-1005 | D-1416 | 2026-12-12 | [billing] An untouched pack's tokens leave the balance the moment the refund is requested. The money then goes… |
| D-1006 | D-1417 | 2026-12-12 | [billing] Tiers are sold through the existing subscription machinery: one item per tier with the code prefix t… |
| D-1007 | D-1418 | 2026-12-12 | [billing] Migration 0073 removes every stored pricing override from billing settings layers and keeps the remo… |
| D-1008 | D-1419 | 2026-12-12 | [billing] The v1 module selection is still accepted by the API.… |
| D-1009 | D-1420 | 2026-12-12 | [billing] The SDK's BillingRefund.reason is typed as an open union ('duplicate_subscription' \\| 'closed_invoic… |
