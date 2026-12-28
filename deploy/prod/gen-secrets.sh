#!/usr/bin/env bash
# Writes deploy/prod/.env: every internal secret of the server and its per-server settings (kb/runbooks/deploy.md §1,
# accounts-and-secrets.md §3). Run it ON THE SERVER (never on a laptop), then copy each secret into the two-holder
# password manager (A-16). The file is git-ignored and mode 600; values are never printed.
#
#   deploy/prod/gen-secrets.sh                       create the file, or add only what is missing (idempotent)
#   deploy/prod/gen-secrets.sh --check               validate an existing file (formats, no dev values); exit 1 if not
#   deploy/prod/gen-secrets.sh --rotate              NEW values for every secret (graduation to live, ADR-0026 §1
#                                                    step 4); the old file is kept as .env.rotated-<time> (mode 600)
#   options: --env-file PATH   --domain owletly.com   --origin-port :18443 (rehearsal only)   --image-prefix ghcr.io/x
#
# Formats (what owletly-core's config.Validate and the services accept):
#   OWLETLY_JWT_SECRET, OWLETLY_PII_PEPPER, OWLETLY_LINK_SECRET   48 random bytes, base64 (64 characters), all different
#   OWLETLY_VAULT_KEY                                             "v1:" + base64 of 32 random bytes (platform/vault)
#   passwords that go inside URLs (database, Redis, NATS)         32 random bytes, hex (no escaping needed)
#   OWLETLY_VOICE_ARI_PASSWORD (the voice gateway's Asterisk ARI)  32 random bytes, hex; the Asterisk entrypoint takes
#                                                                 16-128 of A-Z a-z 0-9 . _ ~ - (BUG-1510)
#   gate (Authelia) session, storage and reset secrets             48 random bytes, hex
#   RESTIC_PASSWORD                                               48 random bytes, hex: a ROOT key, also kept offline
#   Owletly's own credentials at providers (.env.example §5.7)    OWLETLY_<PROVIDER>_<FIELD>, typed by hand, never generated:
#                                                                 --check wants whole blocks, Stripe sk_/rk_/pk_/whsec_ prefixes,
#                                                                 the Nagad keys as PEM or its base64; warns per unset provider (live)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="$here/.env"
mode=fill
domain=""
origin_port=""
origin_port_set=0
image_prefix=""

while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) env_file="$2"; shift 2 ;;
    --domain) domain="$2"; shift 2 ;;
    --origin-port) origin_port="$2"; origin_port_set=1; shift 2 ;;
    --image-prefix) image_prefix="$2"; shift 2 ;;
    --check) mode=check; shift ;;
    --rotate) mode=rotate; shift ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "gen-secrets.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

command -v openssl >/dev/null || { echo "gen-secrets.sh: openssl is required" >&2; exit 2; }

b64() { openssl rand -base64 "$1" | tr -d '\n'; }
hex() { openssl rand -hex "$1"; }

# name → generator. Order is the order in the file.
SECRETS=(
  OWLETLY_JWT_SECRET OWLETLY_PII_PEPPER OWLETLY_LINK_SECRET OWLETLY_VAULT_KEY OWLETLY_BRAIN_API_KEY
  OWLETLY_PG_SUPERUSER_PASSWORD OWLETLY_DB_OWNER_PASSWORD OWLETLY_DB_APP_PASSWORD OWLETLY_DB_BACKUP_PASSWORD
  OWLETLY_DB_MONITOR_PASSWORD OWLETLY_REDIS_PASSWORD OWLETLY_NATS_PASSWORD
  OWLETLY_GATE_SESSION_SECRET OWLETLY_GATE_STORAGE_KEY OWLETLY_GATE_RESET_SECRET OWLETLY_GRAFANA_SECRET_KEY
  OWLETLY_VOICE_ARI_PASSWORD RESTIC_PASSWORD
)
generate() {
  case "$1" in
    OWLETLY_JWT_SECRET|OWLETLY_PII_PEPPER|OWLETLY_LINK_SECRET) b64 48 ;;
    OWLETLY_VAULT_KEY) printf 'v1:%s' "$(b64 32)" ;;
    OWLETLY_GATE_SESSION_SECRET|OWLETLY_GATE_STORAGE_KEY|OWLETLY_GATE_RESET_SECRET|RESTIC_PASSWORD) hex 48 ;;
    *) hex 32 ;;
  esac
}

# per-server settings: written once with these defaults, then edited by hand (deploy.md §1)
SETTINGS=(
  "OWLETLY_DOMAIN=owletly.com"
  "OWLETLY_ORIGIN_PORT="
  "OWLETLY_IMAGE_PREFIX=ghcr.io/lumetrix"
  "OWLETLY_RELEASE_REPOSITORY="
  "OWLETLY_VERIFY_SIGNATURES=on"
  "OWLETLY_IMAGES=registry"
  "OWLETLY_VERSION=dev"
  "OWLETLY_ALPHA=1"
  "OWLETLY_INTEGRATIONS_MODE=simulator"
  "OWLETLY_CORE_API_ROLE=all"
  "OWLETLY_CORE_WORKER_REPLICAS=0"
  "OWLETLY_WEB_META=off"
  "OWLETLY_SERVER_NAME=core-sg1"
  "OWLETLY_SERVER_PROFILE=small"
  "OWLETLY_NETWORK=owletly"
  "OWLETLY_AI_PROFILE="
  "OWLETLY_ACME_EMAIL="
  "OWLETLY_GATE_CONSOLE_POLICY=one_factor"
  "OWLETLY_BACKUP_DIR=/var/backups/owletly"
  "OWLETLY_BACKUP_REMOTE_REPO="
  "OWLETLY_BACKUP_S3_ACCESS_KEY_ID="
  "OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY="
  "OWLETLY_ALERT_TELEGRAM_BOT_TOKEN="
  "OWLETLY_ALERT_TELEGRAM_CHAT_ID="
  "OWLETLY_ALERT_EMAIL_TO="
  "OWLETLY_ALERT_SMTP_SMARTHOST="
  "OWLETLY_HEARTBEAT_URL="
)

get() { # name file → value ("" when absent)
  local line
  line="$(grep -E "^$1=" "$2" 2>/dev/null | tail -n 1 || true)"
  printf '%s' "${line#*=}"
}
has() { grep -qE "^$1=" "$2" 2>/dev/null; }

# Owletly's own credentials at external providers (.env.example §5.7, D-1676; the same rules as owletly-core's
# config.PlatformCredentials.Validate, so a bad file is refused here before the deploy and not at the container's
# start). A provider is all or nothing: a block with some but not all REQUIRED variables set is refused; formats are
# checked wherever the provider's keys have one; in live mode Stripe test keys and sandbox / test / template values are
# refused — except on the staging set (mode `staging` below: live mode on a staging domain, deploy.md §7.3), which takes
# TEST credentials only and refuses the live keys it can recognise instead. Outside simulator mode a provider with NOTHING
# set is a warning on stderr (what stays off), never a problem: the file is valid without it. Variable NAMES only ever
# appear in the output.
# provider:REQUIRED,…:OPTIONAL,…
PLATFORM_CREDENTIALS=(
  "meta:OWLETLY_META_APP_ID,OWLETLY_META_APP_SECRET:OWLETLY_META_VERIFY_TOKEN"
  "stripe:OWLETLY_STRIPE_SECRET_KEY:OWLETLY_STRIPE_PUBLISHABLE_KEY,OWLETLY_STRIPE_WEBHOOK_SECRET,OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET"
  "bkash:OWLETLY_BKASH_APP_KEY,OWLETLY_BKASH_APP_SECRET,OWLETLY_BKASH_USERNAME,OWLETLY_BKASH_PASSWORD:OWLETLY_BKASH_API_VERSION"
  "nagad:OWLETLY_NAGAD_MERCHANT_ID,OWLETLY_NAGAD_PRIVATE_KEY,OWLETLY_NAGAD_PG_PUBLIC_KEY:"
  "sslcommerz:OWLETLY_SSLCOMMERZ_STORE_ID,OWLETLY_SSLCOMMERZ_STORE_PASSWD:"
  "shopify:OWLETLY_SHOPIFY_CLIENT_ID,OWLETLY_SHOPIFY_CLIENT_SECRET:"
  "woocommerce:OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET:"
  "daraz:OWLETLY_DARAZ_APP_KEY,OWLETLY_DARAZ_APP_SECRET:"
  "amazon:OWLETLY_AMAZON_APP_ID,OWLETLY_AMAZON_CLIENT_ID,OWLETLY_AMAZON_CLIENT_SECRET:"
  "whop:OWLETLY_WHOP_CLIENT_ID,OWLETLY_WHOP_CLIENT_SECRET:OWLETLY_WHOP_WEBHOOK_SECRET"
  "google:OWLETLY_GOOGLE_CLIENT_ID,OWLETLY_GOOGLE_CLIENT_SECRET:"
  "aliexpress:OWLETLY_ALIEXPRESS_APP_KEY,OWLETLY_ALIEXPRESS_APP_SECRET:"
  "sms_sslwireless:OWLETLY_SMS_SSLWIRELESS_API_TOKEN,OWLETLY_SMS_SSLWIRELESS_SID:"
  "sms_alphasms:OWLETLY_SMS_ALPHASMS_API_KEY:OWLETLY_SMS_ALPHASMS_SENDER_ID"
  "sms_twilio:OWLETLY_SMS_TWILIO_ACCOUNT_SID,OWLETLY_SMS_TWILIO_AUTH_TOKEN:OWLETLY_SMS_TWILIO_FROM"
  "sip:OWLETLY_SIP_HOST,OWLETLY_SIP_USERNAME,OWLETLY_SIP_PASSWORD:"
  "voice_gateway:OWLETLY_VOICE_GATEWAY_URL,OWLETLY_VOICE_GATEWAY_API_KEY,OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET:OWLETLY_VOICE_GATEWAY_CALLER_ID"
)
# public identifiers (never judged as test values): app ids, client ids, publishable key, merchant and store ids, account
# SIDs, senders — exactly the fields config/credentials.go marks `public` (TestCredentialEnvNamesMatchTheDeployTemplate
# holds the two lists together, so a live file --check passes is never refused at the container's start)
PLATFORM_PUBLIC="OWLETLY_META_APP_ID OWLETLY_STRIPE_PUBLISHABLE_KEY OWLETLY_BKASH_API_VERSION OWLETLY_NAGAD_MERCHANT_ID OWLETLY_NAGAD_PG_PUBLIC_KEY OWLETLY_SSLCOMMERZ_STORE_ID OWLETLY_SHOPIFY_CLIENT_ID OWLETLY_DARAZ_APP_KEY OWLETLY_AMAZON_APP_ID OWLETLY_AMAZON_CLIENT_ID OWLETLY_WHOP_CLIENT_ID OWLETLY_GOOGLE_CLIENT_ID OWLETLY_ALIEXPRESS_APP_KEY OWLETLY_SMS_SSLWIRELESS_SID OWLETLY_SMS_ALPHASMS_SENDER_ID OWLETLY_SMS_TWILIO_ACCOUNT_SID OWLETLY_SMS_TWILIO_FROM OWLETLY_SIP_HOST OWLETLY_SIP_USERNAME OWLETLY_VOICE_GATEWAY_URL OWLETLY_VOICE_GATEWAY_CALLER_ID"
platform_credential_names() { # every variable of every block, in order
  local entry req opt
  for entry in "${PLATFORM_CREDENTIALS[@]}"; do
    req="${entry#*:}"; opt="${req#*:}"; req="${req%%:*}"
    tr ',' '\n' <<<"$req"; [ -z "$opt" ] || tr ',' '\n' <<<"$opt"
  done
}
looks_dev() { # value → 0 when it belongs to a sandbox, a test or a template (config.looksDev)
  local l; l="$(tr '[:upper:]' '[:lower:]' <<<"$1")"
  case "$l" in dev-*|dev_*|test*|sandbox*|dummy*|fake*|sample*|changeme*|change-me*|change_me*|placeholder*|your-*|your_*|\<*|xxx*) return 0 ;; esac
  case "$l" in *insecure*|*example*|*changeme*|*change-me*|*placeholder*|*_test_*) return 0 ;; esac
  return 1
}
nagad_key() { # private|public value → 0 when the Nagad adapter will parse the key (owletly-core's config.nagadPrivateKey /
  # nagadPGPublicKey, which mirror the adapter's wallet keyDER + x509 parse): the padded standard-alphabet base64 of the
  # key's DER on one line (`openssl pkey -in key.pem -outform DER | base64 -w0`); the private key an RSA key as PKCS#8
  # or PKCS#1, the public key Nagad's RSA key as X.509 SubjectPublicKeyInfo. Base64 of the PEM text (`base64 key.pem`),
  # the URL alphabet, unpadded base64, an EC key or a PKCS#1 public key are refused: the adapter refuses them too. The
  # adapter also reads a PEM block with its line breaks, but this file carries one line per value, so a `-----BEGIN`
  # value here would reach the container squeezed onto one line and be refused there: refused here. Checked with
  # openssl, stricter than the container and never looser: the outer SEQUENCE must cover every byte (Go's PKCS#8 parser
  # would let trailing bytes through) and the public key must re-encode to itself (openssl -pubin would also take a
  # PKCS#1 public key or a private key, which Go does not). The key never leaves the temporary file, removed at once.
  local kind="$1" v="$2" der hdr hl l rc=1
  v="$(printf '%s' "$v" | tr -d '\r\n')"
  v="${v#"${v%%[![:space:]]*}"}"; v="${v%"${v##*[![:space:]]}"}"
  case "$v" in ''|-----*) return 1 ;; esac
  [[ "$v" =~ ^[A-Za-z0-9+/]+={0,2}$ ]] && [ $(( ${#v} % 4 )) -eq 0 ] || return 1
  der="$(mktemp)" || return 1
  if printf '%s' "$v" | base64 -d >"$der" 2>/dev/null; then
    hdr="$(openssl asn1parse -inform DER -in "$der" 2>/dev/null | head -n 1)"
    hdr="${hdr#*hl=}"; hl="${hdr%% *}"; hdr="${hdr#* l=}"; hdr="${hdr#"${hdr%%[![:space:]]*}"}"; l="${hdr%% *}"
    if [[ "$hl" =~ ^[0-9]+$ && "$l" =~ ^[0-9]+$ ]] && [ "$(wc -c <"$der" | tr -d ' ')" = "$(( hl + l ))" ]; then
      case "$kind" in
        private) openssl rsa -inform DER -in "$der" -noout >/dev/null 2>&1 && rc=0 ;;
        public) openssl rsa -pubin -inform DER -in "$der" -noout >/dev/null 2>&1 &&
          openssl pkey -pubin -inform DER -in "$der" -pubout -outform DER 2>/dev/null | cmp -s - "$der" && rc=0 ;;
      esac
    fi
  fi
  rm -f "$der"
  return $rc
}
warn() { echo "gen-secrets.sh: warning: $*" >&2; }
provider_off() { # provider → what stays off without its credentials (the live-mode warning)
  case "$1" in
    meta) echo "Facebook / Instagram / WhatsApp connect, the closer and live webhooks, the Conversions API, pulse and the catalog login" ;;
    stripe) echo "Stripe Connect for international merchants (Flow B) and card billing of Owletly's own invoices (Flow A)" ;;
    bkash) echo "bKash for Owletly's own subscriptions (a merchant's own bKash is theirs, per workspace)" ;;
    nagad) echo "Nagad for Owletly's own subscriptions (D-1120)" ;;
    sslcommerz) echo "the Bangladesh card contingency (dormant: unset is expected)" ;;
    shopify|daraz|amazon|whop|aliexpress) echo "connecting $1 stores (the flag connect.$1.enabled has nothing to enable)" ;;
    google) echo "connecting Google Merchant Center accounts (the flag connect.google_merchant.enabled has nothing to enable)" ;;
    woocommerce) echo "WooCommerce webhooks (connect.ensure_webhooks)" ;;
    sms_sslwireless|sms_alphasms) echo "the Bangladesh SMS route ${1#sms_} (email-and-sms.md §4)" ;;
    sms_twilio) echo "the international SMS route twilio (email-and-sms.md §4)" ;;
    sip) echo "Owletly's automated voice calls (the voice gateway has no trunk; kb/runbooks/voice.md)" ;;
    voice_gateway) echo "automated voice confirmation calls through Owletly's voice gateway (orders wait in the manual call queue)" ;;
    *) echo "that provider" ;;
  esac
}
# the staging set (deploy.md §7.3; deploy/prod/staging.sh): OWLETLY_DOMAIN carries a `staging` label (staging.owletly.com)
# or is a reserved test domain (RFC 6761 .test, RFC 2606 .example / .invalid) — never the production names. owletly-core's
# config.StagingSet applies the same rule to its public origins.
staging_domain() { # domain → 0 on a staging domain
  case "$(tr '[:upper:]' '[:lower:]' <<<"$1")" in staging|staging.*|*.staging|*.staging.*|*.test|*.example|*.invalid) return 0 ;; esac
  return 1
}
check_platform_credentials() { # file mode(simulator|live|staging) → prints problems, returns 1 if any
  local f="$1" mode="$2" bad=0 entry name req opt n v set missing
  problem() { echo "  - $*"; bad=1; }
  for entry in "${PLATFORM_CREDENTIALS[@]}"; do
    name="${entry%%:*}"; req="${entry#*:}"; opt="${req#*:}"; req="${req%%:*}"
    set=""; missing=""
    for n in ${req//,/ }; do
      if [ -n "$(get "$n" "$f")" ]; then set="${set:+$set, }$n"; else missing="${missing:+$missing, }$n"; fi
    done
    for n in ${opt//,/ }; do [ -n "$(get "$n" "$f")" ] && set="${set:+$set, }$n"; done
    if [ -n "$set" ] && [ -n "$missing" ]; then
      problem "$name: set $missing too (a provider's credentials are all or nothing), or unset $set"
    fi
    if [ "$mode" != simulator ] && [ -z "$set" ] && [ -n "$missing" ]; then
      warn "$name is not configured ($missing empty): $(provider_off "$name") stays off in live mode (.env.example §5.7)"
    fi
    for n in ${req//,/ } ${opt//,/ }; do
      v="$(get "$n" "$f")"; [ -n "$v" ] || continue
      case "$n" in
        OWLETLY_STRIPE_SECRET_KEY) [[ "$v" =~ ^(sk|rk)_(test|live)_[A-Za-z0-9]{8,}$ ]] || problem "$n must be a Stripe secret or restricted key (sk_… / rk_…)" ;;
        OWLETLY_STRIPE_PUBLISHABLE_KEY) [[ "$v" =~ ^pk_(test|live)_[A-Za-z0-9]{8,}$ ]] || problem "$n must be a Stripe publishable key (pk_…)" ;;
        OWLETLY_STRIPE_WEBHOOK_SECRET|OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET)
          local part
          for part in ${v//,/ }; do [[ "$part" =~ ^whsec_[A-Za-z0-9]{8,}$ ]] || { problem "$n must be whsec_… (comma separated during a rotation)"; break; }; done ;;
        OWLETLY_META_APP_ID) [[ "$v" =~ ^[0-9]{5,32}$ ]] || problem "$n must be the numeric Meta app id" ;;
        OWLETLY_WHOP_WEBHOOK_SECRET) [[ "$v" =~ ^(ws_|whsec_)[A-Za-z0-9+/=_-]{8,}$ ]] || problem "$n must be the ws_… webhook secret Whop shows (or a whsec_… Standard Webhooks secret)" ;;
        OWLETLY_BKASH_API_VERSION) case "$v" in v1.2.0-beta|v2) ;; *) problem "$n must be v1.2.0-beta or v2";; esac ;;
        OWLETLY_NAGAD_PRIVATE_KEY) nagad_key private "$v" || problem "$n must be the key as the base64 of its DER on one line (openssl pkey -in key.pem -outform DER | base64 -w0; an RSA key, never base64 of the PEM text)" ;;
        OWLETLY_NAGAD_PG_PUBLIC_KEY) nagad_key public "$v" || problem "$n must be the key as the base64 of its DER on one line (openssl pkey -pubin -in key.pem -outform DER | base64 -w0; Nagad's RSA X.509 public key, never base64 of the PEM text)" ;;
        OWLETLY_SIP_HOST) [[ "$v" =~ ^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?$ ]] || problem "$n must be host, host:port or [ipv6]:port" ;;
        OWLETLY_VOICE_GATEWAY_URL) [[ "$v" =~ ^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?/?$ ]] || problem "$n must be the gateway's http(s)://host:port" ;;
        OWLETLY_VOICE_GATEWAY_API_KEY|OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET) [[ "$v" =~ ^[[:graph:]]{32,256}$ ]] || problem "$n must be at least 32 characters (openssl rand -hex 32)" ;;
        OWLETLY_VOICE_GATEWAY_CALLER_ID) [[ "$v" =~ ^\+?[0-9]{3,20}$ ]] || problem "$n must be a number (digits, an optional leading +)" ;;
      esac
      if [ "$mode" = live ] && ! grep -qw -- "$n" <<<"$PLATFORM_PUBLIC" && looks_dev "$v"; then
        problem "$n holds a test, sandbox or template value; refused in live mode"
      fi
    done
  done
  if [ "$mode" = live ]; then
    case "$(get OWLETLY_STRIPE_SECRET_KEY "$f")" in sk_test_*|rk_test_*) problem "OWLETLY_STRIPE_SECRET_KEY is a test key; live mode needs the live key (sk_live_… / rk_live_…)";; esac
    case "$(get OWLETLY_STRIPE_PUBLISHABLE_KEY "$f")" in pk_test_*) problem "OWLETLY_STRIPE_PUBLISHABLE_KEY is a test key; live mode needs pk_live_…";; esac
  fi
  # the staging set takes TEST credentials only (D-1676; accounts-and-secrets.md §1.4): real money never reaches a
  # throwaway set, so the live keys this check can recognise are refused there
  if [ "$mode" = staging ]; then
    local only="the staging set takes TEST credentials only (sk_test_… / rk_test_…, D-1676; accounts-and-secrets.md §1.4)"
    case "$(get OWLETLY_STRIPE_SECRET_KEY "$f")" in sk_live_*|rk_live_*) problem "OWLETLY_STRIPE_SECRET_KEY is a LIVE key on a staging domain: $only";; esac
    case "$(get OWLETLY_STRIPE_PUBLISHABLE_KEY "$f")" in pk_live_*) problem "OWLETLY_STRIPE_PUBLISHABLE_KEY is a LIVE key on a staging domain: $only";; esac
  fi
  # the pre-D-1676 names: the sealing flow is gone from production, a variable of it is a leftover to move
  local leftovers
  leftovers="$(grep -oE '^OWLETLY_CONNECT_[A-Z0-9_]+=.+' "$f" | cut -d= -f1 | tr '\n' ' ' || true)"
  if [ -n "$leftovers" ]; then
    problem "${leftovers% }: the retired sealing flow (OWLETLY_CONNECT_*); move the values to the OWLETLY_<PLATFORM>_* variables of .env.example §5.7 (D-1676)"
  fi
  return "$bad"
}

check() { # file → prints problems, returns 1 if any
  local f="$1" bad=0 n v
  problem() { echo "  - $*"; bad=1; }
  [ -f "$f" ] || { echo "  - $f does not exist"; return 1; }
  local perm
  perm="$(stat -c %a "$f" 2>/dev/null || stat -f %Lp "$f")"
  [ "$perm" = 600 ] || problem "$f is mode $perm, want 600"
  # every line is empty, a comment or KEY=value: a stray line is a value cut in two (compose would read half of it,
  # or refuse the file at the next `up`); named by line number only, the line may be the rest of a secret
  local stray
  stray="$(grep -nvE '^[[:space:]]*($|#)|^[A-Za-z_][A-Za-z0-9_]*=' "$f" | cut -d: -f1 | head -n 5 | tr '\n' ' ' || true)"
  [ -z "$stray" ] || problem "line(s) ${stray}are not KEY=value or a comment (a value broken across lines?)"
  for n in "${SECRETS[@]}"; do
    v="$(get "$n" "$f")"
    if [ -z "$v" ]; then problem "$n is missing"; continue; fi
    case "$v" in dev-only*|*insecure*|changeme*|CHANGE*) problem "$n holds a development or placeholder value";; esac
    case "$n" in
      OWLETLY_JWT_SECRET|OWLETLY_PII_PEPPER|OWLETLY_LINK_SECRET) [ "${#v}" -ge 32 ] || problem "$n is shorter than 32 characters" ;;
      OWLETLY_VAULT_KEY)
        local key="${v#*:}" bytes
        bytes="$(printf '%s' "$key" | openssl base64 -d -A 2>/dev/null | wc -c | tr -d ' ')"
        [ "$bytes" = 32 ] || problem "OWLETLY_VAULT_KEY must be [<kid>:]base64 of 32 bytes" ;;
      OWLETLY_VOICE_ARI_PASSWORD) [[ "$v" =~ ^[A-Za-z0-9._~-]{16,128}$ ]] || problem "$n must be 16-128 of A-Z a-z 0-9 . _ ~ - (the voice gateway's Asterisk refuses anything else; openssl rand -hex 32)" ;;
      *) [[ "$v" =~ ^[0-9a-f]{40,}$ ]] || problem "$n must be lowercase hex, at least 40 characters (it goes inside URLs)" ;;
    esac
  done
  local j p l
  j="$(get OWLETLY_JWT_SECRET "$f")"; p="$(get OWLETLY_PII_PEPPER "$f")"; l="$(get OWLETLY_LINK_SECRET "$f")"
  if [ -n "$j" ] && { [ "$j" = "$p" ] || [ "$j" = "$l" ] || [ "$p" = "$l" ]; }; then
    problem "OWLETLY_JWT_SECRET, OWLETLY_PII_PEPPER and OWLETLY_LINK_SECRET must differ"
  fi
  # the training export's pepper (beta D5) is optional; when set, its own secret of 32 characters or more
  v="$(get OWLETLY_TRAINING_EXPORT_PEPPER "$f")"
  if [ -n "$v" ]; then
    [ "${#v}" -ge 32 ] || problem "OWLETLY_TRAINING_EXPORT_PEPPER is shorter than 32 characters"
    case "$v" in dev-only*|*insecure*|changeme*|CHANGE*) problem "OWLETLY_TRAINING_EXPORT_PEPPER holds a development or placeholder value";; esac
    { [ "$v" = "$j" ] || [ "$v" = "$p" ] || [ "$v" = "$l" ]; } && problem "OWLETLY_TRAINING_EXPORT_PEPPER must be its own secret (not the JWT secret, PII pepper or link secret)"
  fi
  local d
  d="$(get OWLETLY_DOMAIN "$f")"
  [[ "$d" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || problem "OWLETLY_DOMAIN '$d' is not a domain name"
  case "$d" in *localhost) problem "OWLETLY_DOMAIN must not be a localhost name (owletly-core refuses it in prod; use owletly.test for a rehearsal)";; esac
  # the staging set (deploy.md §7.3): live mode on a staging domain. It takes TEST credentials only (the mirror image
  # of a live server: sandbox values pass, a live key is refused) and, being a throwaway set, may run images built on
  # the machine; everything else is checked as on a live server
  local staging=0
  if [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = live ] && staging_domain "$d"; then staging=1; fi
  v="$(get OWLETLY_ORIGIN_PORT "$f")"
  [[ -z "$v" || "$v" =~ ^:[0-9]{2,5}$ ]] || problem "OWLETLY_ORIGIN_PORT must be empty or like :18443"
  # core's admin listener (hosting-topology.md EDGE-5): compose builds the scrape target and the heartbeat's URL as
  # core-api<value>, so a port only; never the API's own :8080
  v="$(get OWLETLY_ADMIN_ADDR "$f")"
  { [[ -z "$v" || "$v" =~ ^:[0-9]{2,5}$ ]] && [ "$v" != :8080 ]; } || problem "OWLETLY_ADMIN_ADDR must be empty or a port such as :9090 (not :8080, the API's)"
  # the drain before the 25 s shutdown must fit in compose.yml's 30 s stop grace period (EDGE-11)
  v="$(get OWLETLY_DRAIN_DELAY "$f")"
  local drain_ok=0
  if [[ -z "$v" || "$v" = 0 || "$v" =~ ^[0-5]s$ ]]; then drain_ok=1
  elif [[ "$v" =~ ^[0-9]{1,4}ms$ ]] && [ "${v%ms}" -le 5000 ]; then drain_ok=1; fi
  [ "$drain_ok" = 1 ] || problem "OWLETLY_DRAIN_DELAY must be empty or 0s..5s (the 25 s shutdown after it must fit in the 30 s stop grace period)"
  # the web apps this edge serves (hosting-topology.md WEB-6, DEP-6; ADR-0034): on, off or web (the web stack on this
  # host, behind this edge) each; the gate covers a console this edge serves (on, web) or one the web stack on another
  # server gates through auth.<domain> (OWLETLY_GATE_REMOTE=on): a static host or a CDN cannot ask the gate, so moving
  # it there while the gate is on would open it (DEP-7: the founders decide that)
  local app
  for app in SITE CONSOLE OPS CHECKOUT; do
    v="$(get "OWLETLY_EDGE_$app" "$f")"
    case "${v:-on}" in on|off|web) ;; *) problem "OWLETLY_EDGE_$app must be on, off or web";; esac
  done
  for v in OWLETLY_EDGE_OPS_API OWLETLY_GATE_REMOTE OWLETLY_PROBE_EXTERNAL_APPS; do
    case "$(get "$v" "$f")" in ""|on|off) ;; *) problem "$v must be on or off";; esac
  done
  v="$(get OWLETLY_WEB_UPSTREAM "$f")"
  [[ -z "$v" || "$v" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?:[0-9]{2,5}$ ]] || problem "OWLETLY_WEB_UPSTREAM must be host:port (the web stack's edge on the shared network, web-edge:8080)"
  if [ "$(get OWLETLY_EDGE_CONSOLE "$f")" = off ] && [ "$(get OWLETLY_GATE_CONSOLE "$f")" != off ] && [ "$(get OWLETLY_GATE_REMOTE "$f")" != on ]; then
    problem "OWLETLY_EDGE_CONSOLE=off while OWLETLY_GATE_CONSOLE is on: the console is then gated only by the web stack on another server, which asks this gate through auth.<domain>: set OWLETLY_GATE_REMOTE=on (a static host or a CDN cannot be gated: OWLETLY_GATE_CONSOLE=off is the founders' decision, hosting-topology DEP-7; deploy.md §1.9, §1.10)"
  fi
  # ops is same-origin only (A-13): its API (/ops/v1) is routed only through ops.<domain> on this edge, or through the
  # gated ops-api.<domain> for an ops console the web stack serves elsewhere (whose ops. is gated through auth.)
  if [ "$(get OWLETLY_EDGE_OPS_API "$f")" = on ] && [ "$(get OWLETLY_GATE_REMOTE "$f")" != on ]; then
    problem "OWLETLY_EDGE_OPS_API=on serves the ops API for an ops console on the web stack, which gates ops.<domain> through auth.<domain>: set OWLETLY_GATE_REMOTE=on too (A-13; deploy.md §1.10)"
  fi
  if [ "$(get OWLETLY_EDGE_OPS "$f")" = off ] && [ "$(get OWLETLY_EDGE_OPS_API "$f")" != on ]; then
    warn "OWLETLY_EDGE_OPS=off: this server has no ops console at all; ops is same-origin only (its API is reached only through ops.<domain> here, or ops-api.<domain> with OWLETLY_EDGE_OPS_API=on for the web stack), so admins use the CLI (deploy.md §1.9, §1.10)"
  fi
  # the DNS target map and the CAA issuers (hosting-topology.md DEP-13; deploy/prod/dns.sh, doctor.sh, smoke.sh)
  local name
  for name in APEX WWW APP OPS PAY API AUTH MON STATUS OPS_API; do
    v="$(get "OWLETLY_DNS_$name" "$f")"
    [[ -z "$v" || "$v" = server || "$v" = external || "$v" =~ ^A:[0-9]{1,3}(\.[0-9]{1,3}){3}(,[0-9a-fA-F:]+)?$ || "$v" =~ ^CNAME:[a-z0-9]([a-z0-9.-]*[a-z0-9])?\.?$ ]] \
      || problem "OWLETLY_DNS_$name must be server, A:<ipv4>[,<ipv6>], CNAME:<target> or external"
  done
  v="$(get OWLETLY_CAA_ISSUERS "$f")"
  [[ -z "$v" || "$v" =~ ^[a-z0-9.-]+([\ ,]+[a-z0-9.-]+)*$ ]] || problem "OWLETLY_CAA_ISSUERS: CA domain names, space or comma separated (letsencrypt.org pki.goog amazon.com …)"
  v="$(get OWLETLY_RELEASE_REPOSITORY "$f")"
  [[ -z "$v" || "$v" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || problem "OWLETLY_RELEASE_REPOSITORY must be <owner>/<repository> (or empty: the deploy workflow passes it)"
  v="$(get OWLETLY_VERIFY_SIGNATURES "$f")"
  case "${v:-on}" in on|off) ;; *) problem "OWLETLY_VERIFY_SIGNATURES must be on or off";; esac
  if [ "${v:-on}" = off ] && [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = live ] && [ "$staging" = 0 ]; then
    problem "OWLETLY_VERIFY_SIGNATURES=off in live mode: only a disposable copy or the staging set may run unsigned images"
  fi
  v="$(get OWLETLY_IMAGES "$f")"
  case "${v:-registry}" in
    registry) ;;
    local)
      [ "$(get OWLETLY_VERIFY_SIGNATURES "$f")" = off ] || problem "OWLETLY_IMAGES=local runs unsigned images: set OWLETLY_VERIFY_SIGNATURES=off to say so"
      [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = live ] && [ "$staging" = 0 ] && problem "OWLETLY_IMAGES=local in live mode: a live server runs only the signed release images (the staging set, on a staging domain, may)" ;;
    *) problem "OWLETLY_IMAGES must be registry or local" ;;
  esac
  v="$(get OWLETLY_INTEGRATIONS_MODE "$f")"
  case "$v" in simulator|live) ;; *) problem "OWLETLY_INTEGRATIONS_MODE must be simulator or live";; esac
  if [ "$v" = live ] && [ "$(get OWLETLY_ALPHA "$f")" = 1 ]; then problem "OWLETLY_ALPHA=1 with live mode: graduate first (ADR-0026)"; fi
  # the team's Android phone sends SMS in the alpha only (D-1126; a SIM is no lawful A2P route in Bangladesh, CF-10):
  # owletly-core refuses it in live mode too, this stops the deploy before anything changes
  if [ "$v" = live ] && [ -n "$(get OWLETLY_SMS_ANDROID_URL "$f")" ]; then
    problem "OWLETLY_SMS_ANDROID_URL is set in live mode: the Android phone route is alpha-only (deploy/prod/setup.sh sms-phone --remove)"
  fi
  local cred_mode="$v"
  [ "$staging" = 1 ] && cred_mode=staging
  check_platform_credentials "$f" "$cred_mode" || bad=1
  local sp
  sp="$(get OWLETLY_SERVER_PROFILE "$f")"
  if [ -n "$sp" ] && { [[ ! "$sp" =~ ^[a-z0-9-]+$ ]] || [ ! -f "$here/profiles/$sp.env" ]; }; then
    problem "OWLETLY_SERVER_PROFILE '$sp' has no deploy/prod/profiles/$sp.env (small or large)"
  fi
  # owletly-core as one process (core-api role all, no core-worker) or split (api + worker); the simulators keep their
  # state in memory per process, so simulator mode needs the one process (rehearsal 2026-12-07)
  local role replicas
  role="$(get OWLETLY_CORE_API_ROLE "$f")"; replicas="$(get OWLETLY_CORE_WORKER_REPLICAS "$f")"
  case "${role:-api}/${replicas:-1}" in
    all/0) ;;
    api/1) [ "$v" = simulator ] && problem "simulator mode with a separate worker: the simulators' state would differ between the two processes; set OWLETLY_CORE_API_ROLE=all and OWLETLY_CORE_WORKER_REPLICAS=0" ;;
    *) problem "OWLETLY_CORE_API_ROLE / OWLETLY_CORE_WORKER_REPLICAS must be all / 0 (one process) or api / 1 (split)" ;;
  esac
  return "$bad"
}

write_new() { # file: a complete new file
  local f="$1" tmp n kv
  tmp="$(mktemp "$(dirname "$f")/.env.new.XXXXXX")"
  chmod 600 "$tmp"
  {
    echo "# Owletly server settings and secrets. Generated by deploy/prod/gen-secrets.sh on $(date -u +%FT%TZ)."
    echo "# NEVER commit or share this file. Copy each secret into the password manager (A-16, accounts-and-secrets.md)."
    echo "# The root keys (OWLETLY_VAULT_KEY, OWLETLY_PII_PEPPER, RESTIC_PASSWORD) also go to offline escrow: losing them"
    echo "# makes saved platform logins, the fraud network and every backup unrecoverable."
    echo
    echo "# --- per-server settings (edit) ---"
    for kv in "${SETTINGS[@]}"; do
      n="${kv%%=*}"
      case "$n" in
        OWLETLY_DOMAIN) echo "OWLETLY_DOMAIN=${domain:-${kv#*=}}" ;;
        OWLETLY_ORIGIN_PORT) echo "OWLETLY_ORIGIN_PORT=${origin_port}" ;;
        OWLETLY_IMAGE_PREFIX) echo "OWLETLY_IMAGE_PREFIX=${image_prefix:-${kv#*=}}" ;;
        *) echo "$kv" ;;
      esac
    done
    echo
    echo "# --- generated secrets (do not edit; --rotate replaces them all) ---"
    for n in "${SECRETS[@]}"; do echo "$n=$(generate "$n")"; done
  } >"$tmp"
  mv "$tmp" "$f"
}

case "$mode" in
  check)
    if out="$(check "$env_file")"; then echo "gen-secrets.sh: $env_file is valid"; exit 0; fi
    echo "gen-secrets.sh: $env_file has problems:" >&2
    echo "$out" >&2
    exit 1
    ;;
  rotate)
    if [ -f "$env_file" ]; then
      keep="$env_file.rotated-$(date -u +%Y%m%dT%H%M%SZ)"
      cp -p "$env_file" "$keep"; chmod 600 "$keep"
      # keep EVERY setting, replace every secret: the per-server settings above and whatever the operator added by
      # hand or setup.sh wrote (core's SMTP, Alertmanager's mail and the escalation chain, the platform credentials of
      # D-1676, the backup repositories, Postgres tuning, a workstation's binds). The graduation rehearsal of
      # 2026-12-23 lost all of those when only the SETTINGS list was carried over, and its Caddy came up on the
      # production defaults. A key the template knows is replaced in place; any other goes under the settings header.
      [ -n "$domain" ] || domain="$(get OWLETLY_DOMAIN "$env_file")"
      [ "$origin_port_set" = 1 ] || origin_port="$(get OWLETLY_ORIGIN_PORT "$env_file")"
      [ -n "$image_prefix" ] || image_prefix="$(get OWLETLY_IMAGE_PREFIX "$env_file")"
      old_settings="$(grep -E '^[A-Za-z_][A-Za-z0-9_]*=' "$env_file" | grep -vE "^($(printf '%s|' "${SECRETS[@]}" | sed 's/|$//'))=" || true)"
      write_new "$env_file"
      while IFS= read -r line; do
        [ -n "$line" ] || continue
        n="${line%%=*}"
        tmp="$(mktemp "$(dirname "$env_file")/.env.new.XXXXXX")"; chmod 600 "$tmp"
        # the line goes in through the environment, never `-v`: awk interprets escapes in a -v value, and a carried
        # value holding \n, \t or \\ (an SMTP password, a platform credential of D-1676) would be cut or corrupted
        OLD_LINE="$line" OLD_KEY="$n" awk 'BEGIN {l = ENVIRON["OLD_LINE"]; n = ENVIRON["OLD_KEY"]}
          index($0, n "=") == 1 {print l; seen = 1; next}
          /^# --- generated secrets/ && !seen {print l; seen = 1} {print}' "$env_file" >"$tmp"
        mv "$tmp" "$env_file"
      done <<<"$old_settings"
      echo "gen-secrets.sh: every secret in $env_file is NEW; the old file is $keep (mode 600)."
      echo "  Database, Redis and NATS passwords only apply to a NEW data plane (graduation drops it, ADR-0026 step 3)."
      echo "  Destroy $keep and the old values in the password manager after the graduation smoke test (step 7)."
    else
      write_new "$env_file"
      echo "gen-secrets.sh: wrote $env_file"
    fi
    ;;
  fill)
    if [ ! -f "$env_file" ]; then
      umask 077
      write_new "$env_file"
      echo "gen-secrets.sh: wrote $env_file (mode 600) with ${#SECRETS[@]} new secrets:"
      printf '  %s\n' "${SECRETS[@]}"
    else
      chmod 600 "$env_file"
      added=()
      for kv in "${SETTINGS[@]}"; do
        n="${kv%%=*}"
        has "$n" "$env_file" || { echo "$kv" >>"$env_file"; added+=("$n"); }
      done
      for n in "${SECRETS[@]}"; do
        has "$n" "$env_file" || { echo "$n=$(generate "$n")" >>"$env_file"; added+=("$n"); }
      done
      if [ "${#added[@]}" -eq 0 ]; then
        echo "gen-secrets.sh: $env_file already has every setting and secret; nothing changed"
      else
        echo "gen-secrets.sh: added to $env_file:"; printf '  %s\n' "${added[@]}"
      fi
    fi
    echo "Next: copy the secrets into the password manager (A-16), then: deploy/prod/gen-secrets.sh --check"
    ;;
esac
