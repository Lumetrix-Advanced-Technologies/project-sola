#!/usr/bin/env bash
# The alpha walk, on the workstation rehearsal only (deploy/prod/rehearse.sh walk; kb/runbooks/deploy.md §7): what the
# founders, the first tester and on-call do after the first deploy (kb/runbooks/alpha-go-live-checklist.md), scripted
# end to end through Caddy, the sign-in gate and the public names exactly as a browser reaches them, and the CLI the
# way it runs on the server (`compose.sh run --rm cli …`). It reads invitations from the rehearsal's mail catcher and
# plays the courier with the link secret, so it never runs against the alpha itself.
#
#   1 the first operator (A-13): `cli admin create`, the invitation email, an own password, two-step login, the ops
#     API through the gate (an operator without two-step login gets 403 mfa_required)
#   2 a tester workspace (A-27, shop profile) and the demo shop with the tester as a member; the invitation email
#   3 the console access list (A-14): sign-up closed, an email taken off the list refused, the gate lets a tester into
#     the console but not ops, the tester signs in with an own password
#   4 a simulated order end to end in the demo shop, with the tester's own product (A-09): chat → checkout link → bKash
#     TEST payment (no Nagad for shoppers) → shield → courier → delivered → books (payment, paid invoice, balanced)
#   5 a feedback report from the console (A-19) with a screenshot, seen in ops and forwarded by email
#   6 an SMS through the simulator route and an email through SMTP (notify.send_test)
#   7 monitoring: every scrape target up; an alert fires (the brain stopped), reaches Alertmanager and the alert
#     mailbox, and resolves once the brain is back
#   8 a backup of what the walk made, and the restore test
#
# Environment (rehearse.sh sets it): OWLETLY_ENV_FILE, OWLETLY_COMPOSE_PROJECT, OWLETLY_COMPOSE_EXTRA; optional
# OWLETLY_WALK_SKIP_ALERT=1 (skips the ~4 minutes of step 7's alert). Prints ok / FAIL per check; exit 1 if any failed.
#
# shellcheck disable=SC2016,SC2015,SC2001
# (jq programs are single-quoted on purpose; `ok` never fails, so `test && ok || bad` is an if-then-else; sed reads
# better than parameter expansion for the masked CLI output)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:?run through deploy/prod/rehearse.sh walk}"
dir="$(dirname "$env_file")"
compose="$here/compose.sh"
gate_user() { OWLETLY_GATE_USERS="$here/gate/accounts/users.yml" "$here/gate/user.sh" "$@"; }
get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }

domain="$(get OWLETLY_DOMAIN)"
port_suffix="$(get OWLETLY_ORIGIN_PORT)"
port="${port_suffix#:}"; port="${port:-443}"
case "$domain" in *.test|*.example|*.invalid) ;; *) echo "walk.sh: $domain is not a reserved test domain: the walk runs on a rehearsal only" >&2; exit 2 ;; esac
cacert="$dir/caddy-root.crt"
mail_api="http://127.0.0.1:${OWLETLY_REHEARSAL_MAIL_UI:-18025}/api/v1"
run_id="$(date +%H%M%S)"
work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT
resp="$work/resp"

failed=0
ok() { printf 'ok    %s\n' "$*"; }
bad() { printf 'FAIL  %s\n' "$*"; failed=1; }
die() { printf 'FAIL  %s\n' "$*"; echo "walk.sh: stopped (a later step needs this one)" >&2; exit 1; }
step() { printf '\n== %s\n' "$*"; }

# ── HTTP through Caddy: every public name resolves to the rehearsal's loopback port, Caddy's local CA ─────────────
R=()
for h in "" www. app. ops. pay. api. auth. mon.; do R+=(--resolve "${h}${domain}:${port}:127.0.0.1"); done
url() { printf 'https://%s%s%s' "$1" "$domain" "$port_suffix"; }
jar="" tok=""
# call METHOD URL [JSON]: uses $jar (the gate's cookie, optional) and $tok (owletly-core's bearer, optional); sets $code
call() {
  local args=(-sS -m 30 -o "$resp" -w '%{http_code}' -X "$1" "${R[@]}" --cacert "$cacert" -H 'Accept: application/json')
  [ -n "$jar" ] && args+=(-b "$jar" -c "$jar")
  [ -n "$tok" ] && args+=(-H "Authorization: Bearer $tok")
  [ $# -ge 3 ] && args+=(-H 'Content-Type: application/json' --data "$3")
  code="$(curl "${args[@]}" "$2" 2>/dev/null)" || code=000
}
j() { jq -r "$1" <"$resp" 2>/dev/null; }
expect() { # what want-status: checks the last call
  if [ "$code" = "$2" ]; then ok "$1 ($code)"; return 0; fi
  bad "$1: answered $code, want $2: $(head -c 300 "$resp")"; return 1
}
json() { jq -cn "$@"; }

# ── two-step codes (RFC 6238), never the same 30-second step twice per secret: core and the gate refuse a replay ──
declare -A last_step
otp=""
totp_fresh() { # secret → $otp
  local s="$1" step
  while :; do
    step=$(($(date +%s) / 30))
    [ "${last_step[$s]:-0}" -lt "$step" ] && break
    sleep 2
  done
  last_step[$s]=$step
  otp="$(python3 -c 'import base64,hashlib,hmac,struct,sys
s=sys.argv[1].upper();k=base64.b32decode(s+"="*(-len(s)%8));h=hmac.new(k,struct.pack(">Q",int(sys.argv[2])),hashlib.sha1).digest();o=h[-1]&15
print("%06d"%((struct.unpack(">I",h[o:o+4])[0]&0x7FFFFFFF)%1000000))' "$s" "$step")"
}

# ── the mail catcher ─────────────────────────────────────────────────────────────────────────────────────────────
mail_id="" mail_text=""
mail_wait() { # to-address subject-part (any case) [seconds] → $mail_id, $mail_text of the newest match
  local q i
  q="$(jq -rn --arg q "to:$1" '$q|@uri')"
  mail_id="" mail_text=""
  for ((i = 0; i < ${3:-45}; i++)); do
    mail_id="$(curl -fsS -m 5 "$mail_api/search?query=$q" 2>/dev/null |
      jq -r --arg s "$2" '[.messages[]? | select(.Subject | ascii_downcase | contains($s | ascii_downcase))][0].ID // empty')" || true
    [ -n "$mail_id" ] && break
    sleep 1
  done
  [ -n "$mail_id" ] || return 1
  mail_text="$(curl -fsS -m 5 "$mail_api/message/$mail_id" | jq -r .Text)"
}
password_in_mail() { # the one-time password of an invitation (English or Bangla template)
  printf '%s\n' "$mail_text" | sed -n 's/^\(One-time password\|এককালীন পাসওয়ার্ড\): *\([^ ]*\).*/\2/p' | head -n 1 | tr -d '\r'
}

cli() { "$compose" run --rm -T cli "$@" 2>&1; }
gate_signin() { # username password [totp secret] → a fresh cookie jar in $jar
  jar="$(mktemp "$work/jar.XXXXXX")"
  local saved_tok="$tok"; tok=""
  call POST "$(url auth.)/api/firstfactor" "$(json --arg u "$1" --arg p "$2" --arg t "$(url ops.)/" '{username:$u,password:$p,keepMeLoggedIn:false,targetURL:$t}')"
  expect "gate: first factor for $1" 200 || die "gate sign-in"
  if [ -n "${3:-}" ]; then
    totp_fresh "$3"
    call POST "$(url auth.)/api/secondfactor/totp" "$(json --arg c "$otp" --arg t "$(url ops.)/" '{token:$c,targetURL:$t}')"
    expect "gate: second factor (TOTP) for $1" 200 || die "gate two-step sign-in"
  fi
  tok="$saved_tok"
}
core_login() { # host email password [tenant slug] → $code; the answer in $resp
  local body
  body="$(json --arg e "$2" --arg p "$3" --arg s "${4:-}" '{email:$e,password:$p} + (if $s == "" then {} else {tenant_slug:$s} end)')"
  call POST "$(url "$1")/public/v1/identity/auth/login" "$body"
}
ops_action() { # module key input-json [tenant id]
  local body
  body="$(json --arg r "rehearsal walk $run_id" --argjson i "$3" --arg t "${4:-}" '{reason:$r,confirm:true,input:$i} + (if $t == "" then {} else {tenant_id:$t} end)')"
  call POST "$(url ops.)/ops/v1/modules/$1/actions/$2" "$body"
}
wait_for() { # seconds description command...: retries the command until it succeeds
  local n="$1" what="$2" i; shift 2
  for ((i = 0; i < n; i++)); do "$@" && return 0; sleep 1; done
  bad "timed out after ${n}s waiting for: $what"; return 1
}

[ -f "$cacert" ] || "$compose" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$cacert"
call GET "$(url api.)/healthz"; expect "owletly-core answers through Caddy" 200 || die "the stack is not up (rehearse.sh up)"

# ═════ 1. the first operator ═════════════════════════════════════════════════════════════════════════════════════
step "1. the first operator (A-13): created on the server, invited by email, own password, two-step login"
ops_email="ops-lead@$domain"
gate_user remove rehearsal-ops >/dev/null 2>&1 || true
gate_pw="$(gate_user add rehearsal-ops "$ops_email" admins "Ops lead" | sed -n 's/^one-time password[^:]*: *//p')"
sleep 2 # the gate reloads its accounts file
gate_totp="$(gate_user totp rehearsal-ops --force | sed -n 's/.*[?&]secret=\([A-Z2-7]*\).*/\1/p')"
[ -n "$gate_pw" ] && [ -n "$gate_totp" ] || die "gate account for the operator"
ok "gate account rehearsal-ops (group admins, TOTP enrolled)"

out="$(cli admin create --email "$ops_email" --name "Ops lead")"
subject="Your Owletly operator account"
if grep -q 'already an operator' <<<"$out"; then # a second walk on the same stack: the lost-phone procedure
  out="$(cli admin create --email "$ops_email" --name "Ops lead" --reset-password)"
  cli admin reset-two-step --email "$ops_email" >/dev/null
  # identity sends an operator's new one-time password as an operator invitation again (the newest one counts)
  ok "operator existed: new one-time password and two-step login reset (the lost-phone procedure)"
fi
ops_otp=""
if grep -q 'sent by the notifications module' <<<"$out" && mail_wait "$ops_email" "$subject"; then
  ops_otp="$(password_in_mail)"
  [ -n "$ops_otp" ] && ok "operator invitation emailed (mail catcher: \"$subject\"), CLI printed no password" || bad "invitation email without a password"
else
  bad "operator invitation not emailed: $(sed 's/password[^:]*:.*/password: …/' <<<"$out" | head -n 3)"
  ops_otp="$(sed -n 's/^one-time password[^:]*: *//p' <<<"$out")"
fi
[ -n "$ops_otp" ] || die "no one-time password for the operator"

gate_signin rehearsal-ops "$gate_pw" "$gate_totp"
ops_jar="$jar"
core_login ops. "$ops_email" "$ops_otp"; expect "operator signs in with the one-time password (through the gate)" 200 || die "operator login"
tok="$(j .access_token)"
[ "$(j .user.password_change_required)" = true ] && ok "one-time password: a new password is required" || bad "password_change_required not set: $(j .user)"
ops_pw="Walk-$(openssl rand -hex 12)"
call POST "$(url ops.)/v1/identity/auth/change-password" "$(json --arg c "$ops_otp" --arg n "$ops_pw" '{current_password:$c,new_password:$n}')"
expect "operator chooses an own password" 204 || die "change password"
core_login ops. "$ops_email" "$ops_pw"; expect "operator signs in with the own password" 200 || die "operator login"
tok="$(j .access_token)"
call GET "$(url ops.)/ops/v1/system"
if [ "$code" = 403 ] && [ "$(j .code)" = mfa_required ]; then ok "ops refuses an operator without two-step login (403 mfa_required)"; else bad "ops without two-step login: $code $(head -c 200 "$resp")"; fi
call POST "$(url ops.)/v1/identity/mfa/totp/setup" "$(json --arg p "$ops_pw" '{password:$p}')"
expect "two-step set-up: a secret and an otpauth URI" 200 || die "totp setup"
core_totp="$(j .secret)"
totp_fresh "$core_totp"
call POST "$(url ops.)/v1/identity/mfa/totp/enable" "$(json --arg c "$otp" '{code:$c}')"
expect "two-step login on (first code)" 200 || die "totp enable"
[ "$(j '.recovery_codes | length')" = 10 ] && ok "10 recovery codes shown once" || bad "recovery codes: $(j '.recovery_codes | length')"
core_login ops. "$ops_email" "$ops_pw"
[ "$code" = 200 ] && [ "$(j .mfa_required)" = true ] && ok "sign-in now asks for the second step (mfa_required)" || bad "no two-step challenge: $code $(head -c 200 "$resp")"
mfa_token="$(j .mfa_token)"
totp_fresh "$core_totp" # the code of the enable step is spent (replay guard): the next step's
call POST "$(url ops.)/public/v1/identity/auth/mfa" "$(json --arg t "$mfa_token" --arg c "$otp" '{mfa_token:$t,code:$c}')"
expect "second step accepted" 200 || die "two-step sign-in"
tok="$(j .access_token)"
[ "$(j .mfa)" = true ] || bad "the session does not say mfa"
ops_tok="$tok"
call GET "$(url ops.)/ops/v1/system"; expect "ops API through the gate with a two-step session" 200 || die "ops API"
sys="$(cat "$resp")"
if [ "$(jq -r '[.env, .alpha, .integrations_mode, .disposable] | map(tostring) | join(" ")' <<<"$sys")" = "prod true simulator true" ]; then
  ok "the stack says: OWLETLY_ENV=prod, alpha, simulator mode, a disposable copy (owletly.test)"
else
  bad "system: $(jq -c '{env, alpha, integrations_mode, disposable}' <<<"$sys")"
fi
tok="$ops_tok" jar=""
call GET "$(url api.)/ops/v1/system"; expect "the ops API is never served on api." 404 || true

# ═════ 2. a tester workspace and the demo shop ══════════════════════════════════════════════════════════════════
step "2. a tester workspace (shop profile, alpha plan) and the demo shop (A-27)"
tester="mina-$run_id@rangpur.$domain"
slug="rangpur-$run_id"
out="$(cli workspace create --name "Rangpur Crafts $run_id" --slug "$slug" --owner-email "$tester" --owner-name "Mina" --profile shop)"
grep -q "created: profile shop, plan alpha (applied: true)" <<<"$out" && ok "workspace $slug created on the alpha plan" || bad "workspace create: $out"
grep -q "on the access list: true" <<<"$out" && ok "the owner is on the console access list" || bad "owner not on the access list: $out"
tester_otp=""
if grep -q "emailed to $tester" <<<"$out" && mail_wait "$tester" "Rangpur Crafts $run_id"; then
  tester_otp="$(password_in_mail)"
  [ -n "$tester_otp" ] && ok "tester invitation emailed (mail catcher), CLI printed no password" || bad "invitation email without a password"
else
  bad "tester invitation not emailed: $(sed 's/password[^:]*:.*/password: …/' <<<"$out" | tail -n 2)"
  tester_otp="$(sed -n 's/^one-time password[^:]*: *//p' <<<"$out")"
fi
[ -n "$tester_otp" ] || die "no one-time password for the tester"
out="$(cli alpha demo-shop --member "$tester:Mina:admin")"
grep -q "demo shop \"Dhaka Threads" <<<"$out" && ok "demo shop loaded (simulator mode only)" || bad "demo-shop: $out"
grep -q "$tester joined as admin" <<<"$out" && ok "the tester joined the demo shop as admin" || bad "demo-shop member: $out"

# ═════ 3. the console access list ═══════════════════════════════════════════════════════════════════════════════
step "3. the console access list (A-14) and the gate"
tok="" jar=""
call POST "$(url api.)/public/v1/identity/auth/signup" "$(json --arg e "walk-$run_id@$domain" --arg s "walk-$run_id" \
  '{tenant_name:"Walk",slug:$s,email:$e,password:"a-long-password-123",name:"Walk"}')"
[ "$code" = 403 ] && [ "$(j .code)" = signup_disabled ] && ok "sign-up is closed (403 signup_disabled)" || bad "sign-up: $code $(head -c 200 "$resp")"
stranger="rafi-$run_id@rangpur.$domain"
out="$(cli workspace add-member --workspace "$slug" --email "$stranger" --name Rafi --role sales)"
stranger_otp="$(sed -n 's/^one-time password[^:]*: *//p' <<<"$out")"
if [ -z "$stranger_otp" ] && mail_wait "$stranger" "Rangpur Crafts $run_id"; then stranger_otp="$(password_in_mail)"; fi
cli allowlist remove "$stranger" >/dev/null
core_login api. "$stranger" "${stranger_otp:-x}"
[ "$code" = 403 ] && [ "$(j .code)" = access_not_allowlisted ] && ok "an account taken off the access list cannot sign in (403 access_not_allowlisted)" ||
  bad "off-list sign-in: $code $(head -c 200 "$resp")"
gate_user remove rehearsal-shop >/dev/null 2>&1 || true
shop_gate_pw="$(gate_user add rehearsal-shop "$tester" testers "Mina" | sed -n 's/^one-time password[^:]*: *//p')"
sleep 2
gate_signin rehearsal-shop "$shop_gate_pw"
call GET "$(url app.)/"; expect "gate: a tester reaches the console (one factor, A-14)" 200 || true
call GET "$(url ops.)/"; expect "gate: a tester never reaches ops" 403 || true
call GET "$(url mon.)/"; expect "gate: a tester never reaches monitoring" 403 || true
jar=""
core_login api. "$tester" "$tester_otp"; expect "tester signs in at api. with the one-time password" 200 || die "tester login"
tok="$(j .access_token)"
[ "$(j .user.password_change_required)" = true ] && ok "tester must choose an own password" || bad "password_change_required: $(j .user)"
tester_pw="Mina-$(openssl rand -hex 12)"
call POST "$(url api.)/v1/identity/auth/change-password" "$(json --arg c "$tester_otp" --arg n "$tester_pw" '{current_password:$c,new_password:$n}')"
expect "tester chooses an own password" 204 || die "tester password"
core_login api. "$tester" "$tester_pw" dhaka-threads; expect "tester signs in to the demo shop" 200 || die "tester demo login"
tok="$(j .access_token)"
[ "$(j .tenant.slug)" = dhaka-threads ] && [ "$(j '.tenants | length')" = 2 ] && ok "the tester belongs to 2 workspaces (own shop, demo shop)" || bad "tenants: $(j '[.tenants[].slug]')"
tester_tok="$tok"

# ═════ 4. a simulated order end to end ══════════════════════════════════════════════════════════════════════════
step "4. a simulated order: chat → checkout → bKash TEST payment → shield → courier → books"
call GET "$(url api.)/v1/stock/warehouses"; expect "warehouses" 200 || die "warehouses"
wh="$(j '[.data[] | select(.is_default)][0].id')"
code_p="W$(printf '%04d' $((RANDOM % 10000)))"
call POST "$(url api.)/v1/stock/products" "$(json --arg s "WALK-$run_id" --arg c "$code_p" \
  '{sku:$s,name:("Nakshi kantha "+$c),list_price_minor:250000,cost_minor:120000,codes:[$c],description:"the tester'"'"'s own product (rehearsal walk)"}')"
expect "the tester adds an own product with its price (A-09)" 201 || die "product"
pid="$(j .id)"
call POST "$(url api.)/v1/stock/moves" "$(json --arg p "$pid" --arg w "$wh" --arg r "walk-receipt-$run_id" \
  '{kind:"receipt",ref:$r,lines:[{product_id:$p,qty:"10",warehouse_id:$w,unit_cost_minor:120000}]}')"
expect "10 units received" 201 || die "receipt"

phone="017$(printf '%07d' $((RANDOM * RANDOM % 10000000)))1" # made up (A-09); ending in 1: no courier history
psid="walk-$run_id"
chat() { call POST "$(url api.)/v1/closer/sandbox/messages" "$(json --arg u "$psid" --arg t "$1" '{channel:"messenger",external_user_id:$u,name:"Karim Walk",text:$t}')"; }
chat "assalamu alaikum, $code_p er dam koto?"; expect "chat: a Banglish price question" 200 || die "chat"
[ "$(j '.inbound.intent')" = price_inquiry ] && ok "the agent understood a price question" || bad "intent $(j .inbound.intent)"
grep -q '২,৫০০\|2,500' <<<"$(j '[.replies[].body] | join(" ")')" && ok "the agent quoted the shop's price (৳2,500)" || bad "reply: $(j '[.replies[].body] | join(" ")')"
chat "1ta nibo"; expect "chat: one piece" 200 || true
chat "amar number $phone"; expect "chat: the phone number" 200 || true
chat "House 12, Road 5, Dhanmondi, Dhaka"; expect "chat: the address" 200 || die "chat"
link="$(j '.checkout_url // .conversation.context.checkout_url // empty')"
[ -n "$link" ] && ok "the agent sent a checkout link" || die "no checkout link: $(head -c 300 "$resp")"
token="${link##*/}"; token="${token%%\?*}"

tok=""
call GET "$(url pay.)/public/v1/checkout/links/$token"; expect "shopper opens the checkout page on pay." 200 || die "checkout page"
methods="$(j '[.payment.options[].method] | join(",")')"
grep -q 'online:bkash' <<<"$methods" && ok "bKash offered to the shopper ($methods)" || bad "no bKash: $methods"
grep -qi nagad <<<"$methods" && bad "Nagad offered to a shopper (founders: subscriptions only): $methods" || ok "no Nagad on shopper checkout"
call POST "$(url pay.)/public/v1/checkout/links/$token/submit" "$(json --arg p "$pid" --arg ph "$phone" \
  '{name:"Karim Walk",phone:$ph,address:{line1:"House 12, Road 5",area:"Dhanmondi",district:"Dhaka"},lines:[{product_id:$p,qty:"1"}],payment_method:"online:bkash",note:"rehearsal walk"}')"
expect "shopper submits with bKash" 201 || die "submit"
number="$(j .order_number)"; total="$(j .totals.total_minor)"; pay_url="$(j .next_action.payment_url)"
sim="${pay_url##*/pay/sim/}"; sim="${sim%%\?*}"
[ "$sim" != "$pay_url" ] && ok "order $number waits for a TEST payment of $total (minor units)" || die "not a TEST page: $pay_url"
call GET "$(url pay.)/public/v1/payments/sim/$sim"; expect "the TEST payment page" 200 || die "sim page"
[ "$(j .test)" = true ] && ok "the page says TEST: no money moves" || bad "page without test=true"
call POST "$(url pay.)/public/v1/payments/sim/$sim/complete" '{"outcome":"approve"}'; expect "shopper approves the TEST payment" 200 || die "approve"

tok="$tester_tok"
order_state() { call GET "$(url api.)/v1/sales/orders/by-number/$number"; [ "$code" = 200 ] && grep -qx "$1" <<<"$(j .status)"; }
wait_for 90 "order $number to be dispatched (shield PREPAID auto-approve, courier booked)" order_state 'dispatched' &&
  ok "order $number paid, approved by shield and handed to the courier"
oid="$(j .id)"; courier="$(j .courier)"; tracking="$(j .tracking_id)"
[ "$(j .paid_minor)" = "$total" ] && [ "$(j .due_minor)" = 0 ] && ok "paid in full online, nothing due on delivery" || bad "paid $(j .paid_minor) due $(j .due_minor)"
hook="$(json --arg t "$tracking" --arg at "$(date -u +%FT%TZ)" '{tracking_id:$t,status:"delivered",at:$at}')"
sig="$(printf '%s' "$hook" | openssl dgst -sha256 -hmac "$(get OWLETLY_LINK_SECRET)" -r | cut -d' ' -f1)"
tok=""
code="$(curl -sS -m 20 -o "$resp" -w '%{http_code}' "${R[@]}" --cacert "$cacert" -H 'Content-Type: application/json' \
  -H "X-Owletly-Signature: sha256=$sig" --data "$hook" "$(url api.)/hooks/shield/courier/$courier" 2>/dev/null)" || code=000
expect "the courier ($courier) reports the parcel delivered (signed webhook on api.)" 200 || true
tok="$tester_tok"
wait_for 60 "order $number to be delivered" order_state delivered && ok "order delivered"
books_paid() {
  call GET "$(url api.)/v1/books/payments?order_id=$oid"
  [ "$(j '[.data[] | select(.direction == "inbound" and .method == "bkash")] | length')" = 1 ]
}
wait_for 60 "books to record the bKash payment" books_paid && ok "books: one inbound bKash payment of $(j '[.data[] | select(.direction == "inbound")][0].amount_minor')"
invoice_paid() {
  call GET "$(url api.)/v1/books/invoices?order_id=$oid"
  [ "$(j '[.data[] | select(.kind == "out_invoice" and .state == "paid")] | length')" = 1 ]
}
wait_for 60 "the order's invoice to be paid" invoice_paid && ok "books: the customer invoice is paid"
call GET "$(url api.)/v1/books/reports/trial-balance"
[ "$code" = 200 ] && [ "$(j .balanced)" = true ] && ok "books: trial balance balanced" || bad "trial balance: $code $(j .balanced)"
call GET "$(url api.)/v1/books/reports/integrity"
[ "$code" = 200 ] && [ "$(j .ok)" = true ] && ok "books: integrity report ok" || bad "integrity: $code $(head -c 200 "$resp")"

# ═════ 5. feedback ══════════════════════════════════════════════════════════════════════════════════════════════
step "5. feedback from the console (A-19)"
call POST "$(url api.)/v1/notify/feedback" "$(json --arg r "$run_id" \
  '{text:("Rehearsal walk "+$r+": the order page could show the courier name."),kind:"idea",severity:"normal",page_url:"/orders",app:"console",app_version:"rehearsal",locale:"en"}')"
expect "tester sends a feedback report" 201 || true
fid="$(j .id)"
upload="$(j '.screenshot_upload // empty')"
python3 -c 'import base64,sys;sys.stdout.buffer.write(base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="))' >"$work/shot.png"
code="$(curl -sS -m 20 -o "$resp" -w '%{http_code}' -X PUT "${R[@]}" --cacert "$cacert" -H "Authorization: Bearer $tok" \
  -H 'Content-Type: image/png' --data-binary "@$work/shot.png" "$(url api.)${upload:-/v1/notify/feedback/$fid/screenshot}" 2>/dev/null)" || code=000
case "$code" in 200|201|204) ok "screenshot attached ($code)" ;; *) bad "screenshot: $code $(head -c 200 "$resp")" ;; esac
tok="$ops_tok" jar="$ops_jar"
ops_action notify notify.feedback_list '{}'
[ "$code" = 200 ] && grep -q "$fid" "$resp" && ok "ops sees the report (notify.feedback_list)" || bad "feedback_list: $code $(head -c 200 "$resp")"
mail_wait "support@" "feedback" 90 && ok "the report was emailed to support@ (mail catcher)" || bad "no feedback email to support@ within 90 s"

# ═════ 6. SMS and email through notify ══════════════════════════════════════════════════════════════════════════
step "6. an SMS through the simulator route, an email through SMTP (notify.send_test)"
ops_action notify notify.send_test "$(json --arg t "+88$phone" '{channel:"sms",to:$t}')"
if [ "$code" = 200 ] && [ "$(j .result.left_the_server)" = false ] && [ "$(j .result.status)" = simulated ]; then
  ok "SMS to a made-up number went to the simulator route (status simulated, provider $(j .result.provider))"
else
  bad "SMS test: $code $(j .result)"
fi
ops_action notify notify.send_test "$(json --arg t "walk-$run_id@$domain" '{channel:"email",to:$t}')"
[ "$code" = 200 ] && [ "$(j .result.left_the_server)" = true ] && ok "test email accepted by the SMTP server" || bad "email test: $code $(j .result)"
mail_wait "walk-$run_id@$domain" "" 30 && ok "test email in the mail catcher" || bad "test email not in the mail catcher"
ops_action notify notify.status '{}'
[ "$code" = 200 ] && ok "notify.status: email $(j '.result.transports.email // .result.email // "?"' | head -c 80)" || bad "notify.status: $code"

# ═════ 7. monitoring and an alert ═══════════════════════════════════════════════════════════════════════════════
step "7. monitoring: every service seen, an alert fires and resolves"
tok="" jar="$ops_jar"
call GET "$(url mon.)/vm/api/v1/query?query=up"
if [ "$code" = 200 ]; then
  n="$(j '.data.result | length')"; down="$(j '[.data.result[] | select(.value[1] != "1") | .metric.job + "/" + .metric.instance] | join(", ")')"
  [ -z "$down" ] && ok "VictoriaMetrics: all $n scrape targets up" || bad "targets down: $down"
else bad "VictoriaMetrics query: $code"; fi
call GET "$(url mon.)/vm/api/v1/query?query=probe_success"
down="$(j '[.data.result[] | select(.value[1] != "1") | .metric.instance] | join(", ")')"
[ "$code" = 200 ] && [ -z "$down" ] && ok "blackbox: $(j '.data.result | length') probes succeed (public names and internal services)" || bad "probes failing: $down"
call GET "$(url mon.)/api/health"; expect "Grafana healthy behind the gate" 200 || true
if [ "${OWLETLY_WALK_SKIP_ALERT:-}" = 1 ]; then
  echo "skip  the alert (OWLETLY_WALK_SKIP_ALERT=1)"
else
  "$compose" stop brain >/dev/null 2>&1
  ok "brain stopped (InternalServiceDown after 2 minutes)"
  firing() { call GET "$(url mon.)/alertmanager/api/v2/alerts?filter=alertname%3D%22InternalServiceDown%22"; [ "$(j 'length')" -gt 0 ] 2>/dev/null; }
  wait_for 300 "InternalServiceDown in Alertmanager" firing && ok "InternalServiceDown fired (vmalert → Alertmanager, $(j '.[0].labels.instance'))"
  mail_wait "alerts@" "InternalServiceDown" 120 && ok "the alert reached the alert mailbox by email (Alertmanager → SMTP with STARTTLS)" ||
    bad "no alert email to alerts@ within 2 minutes"
  "$compose" start brain >/dev/null 2>&1
  resolved() { call GET "$(url mon.)/alertmanager/api/v2/alerts?filter=alertname%3D%22InternalServiceDown%22&active=true"; [ "$(j 'length')" = 0 ]; }
  wait_for 300 "InternalServiceDown to resolve" resolved && ok "brain back, the alert resolved"
fi

# ═════ 8. backup and restore test ═══════════════════════════════════════════════════════════════════════════════
step "8. a backup of what the walk made, then the restore test"
out="$("$compose" run --rm -T backup backup 2>&1 | tail -n 3)"
grep -q 'backup done' <<<"$out" && ok "backup: $(grep -o 'backup done.*' <<<"$out")" || bad "backup: $out"
out="$("$compose" run --rm -T restore-test 2>&1 | tail -n 10)"
grep -q 'restore test passed' <<<"$out" && ok "restore test: $(grep -o 'row counts.*' <<<"$out" | head -n 1)" || bad "restore test: $out"

echo
if [ "$failed" = 0 ]; then echo "walk.sh: every check passed (run $run_id)"; else echo "walk.sh: some checks FAILED (run $run_id)" >&2; exit 1; fi
