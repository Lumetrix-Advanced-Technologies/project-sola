#!/usr/bin/env bash
# The guided installer (D-1122: cost-friendly, user-friendly; kb/runbooks/deploy.md §1). On a FRESH Ubuntu 24.04 VPS,
# from a clone of the repository, as root:
#
#   git clone <repository> /opt/owletly && sudo /opt/owletly/deploy/prod/setup.sh
#
# It asks only for the domain, the two key holders' SSH keys and emails (A-16), an optional SMTP relay and the alert
# channel, then: provisions the server (provision.sh), writes every secret (gen-secrets.sh), prints the DNS records for
# Spaceship (dns.sh) and waits for them, gets the images, starts the stack (deploy.sh), creates the first admins (the
# sign-in gate with TOTP, and Owletly's operators), sets up email when it can, and prints the next steps. Idempotent and
# resumable: every finished step is remembered (deploy/prod/.setup/), a second run continues where the first stopped.
#
#   setup.sh [install] [options]   the guided install (the default)
#   setup.sh status                which steps are done
#   setup.sh mail                  Owletly's own mail server (port 25, reverse DNS, mailboxes, DKIM) or the relay
#   setup.sh watch                 the outside heartbeat (Healthchecks.io, free) and the outside check
#   setup.sh offsite               off-site backups to a bucket (Backblaze B2 by default, or Cloudflare R2)
#   setup.sh sms-phone [--remove]  the ALPHA-ONLY Android phone SMS route (D-1126; graduation refuses while it is on)
#   setup.sh profile small|large   switch the server profile after resizing the VPS (deploy.md §4)
#
# Options (each answers a question, so with --yes nothing is asked):
#   --domain owletly.com          --holder EMAIL=KEYFILE (twice: the two key holders; KEYFILE an SSH public key)
#   --holder-name "Name" (twice, in the order of --holder)   --smtp-relay host:port --smtp-user USER
#                                 (the relay password: OWLETLY_SETUP_SMTP_PASSWORD)
#   --own-mail                    Owletly's own mail server (the default when no relay is given)
#   --alert-email a@x,b@y         --alert-telegram-chat -100… (bot token: OWLETLY_SETUP_TELEGRAM_TOKEN)
#   --heartbeat-url URL           (or later: setup.sh watch)
#   --profile small|large         --ipv4 IP (when the server is behind NAT)   --ssh-from CIDRS
#   --images registry|build|local --version vX.Y.Z (registry; default: the newest v* tag of this checkout)
#   --image-prefix ghcr.io/owner  --local-certs (a .test domain only: Caddy's own CA, for a rehearsal)
#   --skip-mail-checks            a .test rehearsal only: start the mail server without port 25 / reverse DNS
#   --from STEP                   redo from this step on (steps: provision place secrets dns images start admins mail)
#   --yes                         never ask; missing answers are errors      --dry-run   print, change nothing
#   setup.sh offsite: --offsite-provider b2|r2|s3 --offsite-endpoint HOST --offsite-bucket NAME --offsite-key-id ID
#                     (the secret key: OWLETLY_SETUP_OFFSITE_SECRET)
#   setup.sh sms-phone: the gateway's answers in OWLETLY_SETUP_SMS_USER, _PASSWORD, _WEBHOOK_KEY for a scripted run
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
dir="${OWLETLY_DIR:-/opt/owletly}"
stack="$dir/deploy/prod"
state="$stack/.setup"
env_file="$stack/.env"
steps=(provision place secrets dns images start admins mail)

DRY=0 YES=0 from="" cmd=install skip_mail_checks=0
domain="" profile="" ipv4="" ssh_from="" images="" version="" image_prefix="" local_certs=0
smtp_relay="" smtp_user="" mail_mode="" alert_email="" tg_chat="" heartbeat_url=""
off_provider="" off_endpoint="" off_bucket="" off_key_id=""
h_email=() h_key=() h_name=()
smtp_password="${OWLETLY_SETUP_SMTP_PASSWORD:-}"
tg_token="${OWLETLY_SETUP_TELEGRAM_TOKEN:-}"
sub_args=()

die() { echo "setup.sh: $*" >&2; exit 1; }
say() { printf '\n== %s\n' "$*"; }
note() { printf '   %s\n' "$*"; }

case "${1:-}" in
  install|status|mail|watch|offsite|sms-phone|profile) cmd="$1"; shift ;;
esac
while [ $# -gt 0 ]; do
  case "$1" in
    --domain) domain="$2"; shift 2 ;;
    --holder) h_email+=("${2%%=*}"); h_key+=("${2#*=}"); shift 2 ;;
    --holder-name) h_name+=("$2"); shift 2 ;;
    --smtp-relay) smtp_relay="$2"; mail_mode=relay; shift 2 ;;
    --smtp-user) smtp_user="$2"; shift 2 ;;
    --own-mail) mail_mode=self; shift ;;
    --alert-email) alert_email="$2"; shift 2 ;;
    --alert-telegram-chat) tg_chat="$2"; shift 2 ;;
    --heartbeat-url) heartbeat_url="$2"; shift 2 ;;
    --profile) profile="$2"; shift 2 ;;
    --ipv4) ipv4="$2"; shift 2 ;;
    --ssh-from) ssh_from="$2"; shift 2 ;;
    --images) images="$2"; shift 2 ;;
    --version) version="$2"; shift 2 ;;
    --image-prefix) image_prefix="$2"; shift 2 ;;
    --local-certs) local_certs=1; shift ;;
    --skip-mail-checks) skip_mail_checks=1; shift ;;
    --offsite-provider) off_provider="$2"; shift 2 ;;
    --offsite-endpoint) off_endpoint="$2"; shift 2 ;;
    --offsite-bucket) off_bucket="$2"; shift 2 ;;
    --offsite-key-id) off_key_id="$2"; shift 2 ;;
    --from) from="$2"; shift 2 ;;
    --yes|-y) YES=1; shift ;;
    --dry-run) DRY=1; shift ;;
    -h|--help) sed -n '2,/^set -euo pipefail$/p' "$0" | sed '$d'; exit 0 ;;
    --remove|small|large) sub_args+=("$1"); shift ;;
    *) die "unknown option $1 (setup.sh --help)" ;;
  esac
done

# ───────────────────────── helpers ─────────────────────────
is_root() { [ "$(id -u)" = 0 ]; }
# the stack runs as the deploy user (provision.sh made it; docker group). Tests and a deploy-user session run directly.
as_deploy() {
  if [ "$DRY" = 1 ]; then printf '+ (as deploy) %s\n' "$*"; return 0; fi
  if is_root && [ "${OWLETLY_SETUP_AS:-deploy}" = deploy ]; then
    runuser -u deploy -- env HOME=/home/deploy USER=deploy LOGNAME=deploy PATH="$PATH" "$@"
  else "$@"; fi
}
run() { if [ "$DRY" = 1 ]; then printf '+ %s\n' "$*"; else "$@"; fi; }
compose() { as_deploy "$stack/compose.sh" "$@"; }
interactive() { [ "$YES" = 0 ] && [ -r /dev/tty ] && [ -t 1 ]; }
ask() { # var prompt [default]: asks only when var is empty
  local __v="$1" __p="$2" __d="${3:-}" __a
  [ -n "${!__v}" ] && return 0
  if ! interactive; then [ -n "$__d" ] && { printf -v "$__v" '%s' "$__d"; return 0; }; return 1; fi
  read -r -p "   $__p${__d:+ [$__d]}: " __a </dev/tty || true
  printf -v "$__v" '%s' "${__a:-$__d}"
}
ask_secret() { # var prompt: hidden input, never echoed or stored outside .env
  local __v="$1" __a
  [ -n "${!__v}" ] && return 0
  interactive || return 1
  read -r -s -p "   $2: " __a </dev/tty || true; echo
  printf -v "$__v" '%s' "$__a"
}
confirm() { # prompt → 0 when yes (always yes with --yes)
  interactive || return 0
  local a; read -r -p "   $1 [Y/n] " a </dev/tty || true
  case "$a" in n|N|no|No) return 1 ;; *) return 0 ;; esac
}
pause() { interactive || return 0; read -r -p "   $1 (Enter) " _ </dev/tty || true; }

get() { grep -E "^$1=" "$env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- || true; }
# set_kv KEY VALUE: one atomic rewrite of .env (mode 600, the deploy user's), never printing the value
set_kv() {
  if [ "$DRY" = 1 ]; then printf '+ set %s in %s\n' "$1" "$env_file"; return 0; fi
  local tmp
  tmp="$(mktemp "$stack/.env.XXXXXX")"
  { grep -vE "^$1=" "$env_file" || true; printf '%s=%s\n' "$1" "$2"; } >"$tmp"
  chmod 600 "$tmp"
  is_root && [ "${OWLETLY_SETUP_AS:-deploy}" = deploy ] && chown deploy:deploy "$tmp"
  mv "$tmp" "$env_file"
}
unset_kv() { [ -n "$(get "$1")" ] && set_kv "$1" "" || true; }

answer() { grep -E "^$1=" "$state/answers" 2>/dev/null | tail -n 1 | cut -d= -f2- || true; }
save_answer() {
  [ "$DRY" = 1 ] && return 0
  local tmp; tmp="$(mktemp "$state/answers.XXXXXX")"
  { grep -vE "^$1=" "$state/answers" 2>/dev/null || true; printf '%s=%s\n' "$1" "$2"; } >"$tmp"
  chmod 600 "$tmp"; mv "$tmp" "$state/answers"
}
done_step() { grep -qxF "$1" "$state/done" 2>/dev/null; }
mark_done() { [ "$DRY" = 1 ] || { grep -qxF "$1" "$state/done" 2>/dev/null || echo "$1" >>"$state/done"; }; }
unmark_from() { # step: forget it and every later one
  [ -f "$state/done" ] || return 0
  local s on=0 keep=()
  for s in "${steps[@]}"; do [ "$s" = "$1" ] && on=1; [ "$on" = 0 ] && done_step "$s" && keep+=("$s"); done
  [ "$DRY" = 1 ] || printf '%s\n' "${keep[@]}" >"$state/done"
}

urlencode() { # RFC 3986 percent-encoding of everything but unreserved characters (a user name inside a URL)
  local s="$1" i c out=""
  for ((i = 0; i < ${#s}; i++)); do
    c="${s:i:1}"
    case "$c" in [A-Za-z0-9._~-]) out+="$c" ;; *) out+="$(printf '%%%02X' "'$c")" ;; esac
  done
  printf '%s' "$out"
}
# a script of the stack, or this checkout's copy before the place step has put the stack in place (a dry run)
script() { if [ -x "$stack/$1" ]; then printf '%s' "$stack/$1"; else printf '%s' "$here/$1"; fi; }
valid_domain() { [[ "$1" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]]; }
valid_email() { [[ "$1" =~ ^[^@[:space:]\"]+@[^@[:space:]\"]+\.[^@[:space:]\"]+$ ]]; }
# a login name from an email: the local part, lower case, letters/digits/-/_ only, starting with a letter
user_from_email() {
  local u; u="$(printf '%s' "${1%%@*}" | tr '[:upper:]' '[:lower:]' | tr -c 'a-z0-9_-' '-' | sed 's/^[^a-z]*//; s/-*$//')"
  u="${u:0:24}"; [ ${#u} -ge 2 ] || u="holder${u}"
  printf '%s' "$u"
}
# an SSH public key: a file or the key itself; never a private key; one line per key; validated by ssh-keygen
read_key() { # source → prints the key line(s)
  local src="$1" k
  if [ -f "$src" ]; then k="$(cat "$src")"; else k="$src"; fi
  grep -q 'PRIVATE KEY' <<<"$k" && die "that is a PRIVATE key: give the public one (the .pub file)"
  k="$(grep -E '^(ssh-(ed25519|rsa)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com) ' <<<"$k" || true)"
  [ -n "$k" ] || die "not an SSH public key: $src"
  printf '%s\n' "$k"
}
key_fingerprint() { ssh-keygen -lf <(printf '%s\n' "$1") 2>/dev/null | head -n 1 || echo "(cannot read it: ssh-keygen missing?)"; }

public_ipv4() {
  [ -n "$ipv4" ] && { printf '%s' "$ipv4"; return; }
  ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1 || true
}
private_ipv4() { [[ "$1" =~ ^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.|127\.) ]]; }

git_repo() { git -c safe.directory="$repo" -C "$repo" "$@"; }
latest_tag() { git_repo tag --list 'v*' --sort=-v:refname 2>/dev/null | head -n 1 || true; }
github_repo() { # owner/repository of the checkout's origin on GitHub, or nothing
  local u; u="$(git_repo remote get-url origin 2>/dev/null || true)"
  sed -nE 's#^(git@github\.com:|https://github\.com/|ssh://git@github\.com/)([^/]+/[^/]+)$#\2#p' <<<"${u%.git}"
}

# ───────────────────────── the answers ─────────────────────────
load_answers() {
  [ -n "$domain" ] || domain="$(answer domain)"
  [ -n "$profile" ] || profile="$(answer profile)"
  [ -n "$mail_mode" ] || mail_mode="$(answer mail_mode)"
  [ -n "$smtp_relay" ] || smtp_relay="$(answer smtp_relay)"
  [ -n "$smtp_user" ] || smtp_user="$(answer smtp_user)"
  [ -n "$alert_email" ] || alert_email="$(answer alert_email)"
  [ -n "$tg_chat" ] || tg_chat="$(answer telegram_chat)"
  [ -n "$images" ] || images="$(answer images)"
  [ -n "$version" ] || version="$(answer version)"
  [ -n "$image_prefix" ] || image_prefix="$(answer image_prefix)"
  [ -n "$ssh_from" ] || ssh_from="$(answer ssh_from)"
  [ -n "$ipv4" ] || ipv4="$(answer ipv4)"
  [ "$local_certs" = 1 ] || [ "$(answer local_certs)" != 1 ] || local_certs=1
  [ "$skip_mail_checks" = 1 ] || [ "$(answer skip_mail_checks)" != 1 ] || skip_mail_checks=1
  local i
  if [ "${#h_email[@]}" = 0 ]; then
    for i in 1 2; do
      [ -n "$(answer "holder${i}_email")" ] || continue
      h_email+=("$(answer "holder${i}_email")"); h_key+=("$state/holder$i.pub"); h_name+=("$(answer "holder${i}_name")")
    done
  fi
}

questions() {
  say "a few questions (each is asked once; the answers are kept in $state/answers, the secrets only in .env)"
  ask domain "Domain (registered at Spaceship)" "owletly.com" || die "--domain is required"
  domain="$(tr '[:upper:]' '[:lower:]' <<<"$domain")"
  valid_domain "$domain" || die "not a domain name: $domain"
  case "$domain" in *.localhost) die "a *.localhost domain is refused by owletly-core in prod: use a .test domain for a rehearsal";; esac
  if [ "$local_certs" = 1 ] && [[ "$domain" != *.test ]]; then die "--local-certs is for a rehearsal on a .test domain only"; fi
  if [ "$skip_mail_checks" = 1 ] && [ "$local_certs" = 0 ]; then die "--skip-mail-checks is for a .test rehearsal with --local-certs only"; fi

  local i e k n
  for i in 0 1; do
    e="${h_email[$i]:-}" k="${h_key[$i]:-}" n="${h_name[$i]:-}"
    if [ -z "$e" ]; then ask e "Key holder $((i + 1)) (A-16): email" || die "two --holder EMAIL=KEYFILE are required (the two key holders)"; fi
    valid_email "$e" || die "not an email address: $e"
    if [ -z "$k" ]; then ask k "Key holder $((i + 1)): SSH public key (a .pub file path, or paste the key)" || die "--holder $e=KEYFILE: the SSH public key is required"; fi
    [ -n "$k" ] || die "key holder $e: an SSH public key is required"
    if [ -z "$n" ]; then
      local def; def="$(sed 's/[._-]/ /g; s/\b\(.\)/\u\1/g' <<<"${e%%@*}")"
      ask n "Key holder $((i + 1)): name as shown in the apps" "$def" || true
    fi
    h_email[i]="$e" h_key[i]="$k" h_name[i]="$n"
  done
  [ "${h_email[0],,}" != "${h_email[1],,}" ] || die "the two key holders need two different emails (A-16: two people)"

  if [ -z "$mail_mode" ]; then
    note "Email: Owletly runs its own mail server (sovereign, P2-12) once the VPS provider allows outbound port 25 and the"
    note "reverse DNS is set; an SMTP relay is the fallback. Leave the relay empty to use the own server."
    ask smtp_relay "SMTP relay host:port (optional)" || true
    if [ -n "$smtp_relay" ]; then mail_mode=relay; else mail_mode=self; fi
  fi
  if [ "$mail_mode" = relay ]; then
    [[ "$smtp_relay" =~ ^[A-Za-z0-9.-]+:[0-9]{2,5}$ ]] || die "--smtp-relay must be host:port (587 STARTTLS or 465 TLS)"
    ask smtp_user "SMTP relay user name" || die "--smtp-user is required with a relay"
    [ -n "$(get OWLETLY_SMTP_PASSWORD)" ] || ask_secret smtp_password "SMTP relay password (hidden)" \
      || die "set OWLETLY_SETUP_SMTP_PASSWORD with --yes and a relay"
  fi

  if [ -z "$alert_email$tg_chat" ] && [ -z "$(answer alerts_asked)" ] && interactive; then
    note "Alerts reach the person on duty (A-20) by email and/or Telegram (a bot from @BotFather and a private group)."
    ask alert_email "Alert email address(es), comma separated (optional)" "${h_email[0]},${h_email[1]}" || true
    ask tg_chat "Telegram alerts group chat id, e.g. -1001234567890 (optional)" || true
  fi
  [ -z "$tg_chat" ] || [[ "$tg_chat" =~ ^-?[0-9]+$ ]] || die "the Telegram chat id is a number like -1001234567890"
  if [ -n "$tg_chat" ] && [ -z "$(get OWLETLY_ALERT_TELEGRAM_BOT_TOKEN)" ]; then
    ask_secret tg_token "Telegram bot token (hidden)" || die "set OWLETLY_SETUP_TELEGRAM_TOKEN with --yes and a Telegram chat"
  fi
  if [ -z "$heartbeat_url" ] && interactive && [ -z "$(get OWLETLY_HEARTBEAT_URL)" ]; then
    note "Outside heartbeat (free): a check at healthchecks.io, period 1 minute, grace 3 minutes; paste its ping URL,"
    note "or leave it empty and run \`setup.sh watch\` later."
    ask heartbeat_url "Healthchecks.io ping URL (optional)" || true
  fi
  [ -z "$heartbeat_url" ] || [[ "$heartbeat_url" =~ ^https://[^[:space:]]+$ ]] || die "the heartbeat URL must start with https://"

  [ -n "$profile" ] || profile=small
  case "$profile" in small|large) ;; *) die "--profile small|large" ;; esac
  [ -n "$images" ] || images=auto
  case "$images" in auto|registry|build|local) ;; *) die "--images registry|build|local" ;; esac
  if [ "$images" = auto ]; then
    [ -n "$version" ] || version="$(latest_tag)"
    if [ -n "$version" ]; then images=registry
    else
      note "No release tag in this checkout and no --version: the images will be built on this server (about 20-30"
      note "minutes on 4 vCPU). Later releases come from the registry (deploy.md §6)."
      images=build
    fi
  fi

  if [ "$DRY" = 0 ]; then
    install -d -m 700 "$state"
    save_answer domain "$domain"; save_answer profile "$profile"; save_answer mail_mode "$mail_mode"
    save_answer smtp_relay "$smtp_relay"; save_answer smtp_user "$smtp_user"; save_answer alert_email "$alert_email"
    save_answer telegram_chat "$tg_chat"; save_answer ssh_from "$ssh_from"; save_answer ipv4 "$ipv4"
    save_answer local_certs "$local_certs"; save_answer skip_mail_checks "$skip_mail_checks"
    save_answer images "$images"; save_answer alerts_asked 1
    [ "$images" = registry ] && save_answer version "$version"
    for i in 0 1; do
      read_key "${h_key[$i]}" >"$state/holder$((i + 1)).pub.new"
      mv "$state/holder$((i + 1)).pub.new" "$state/holder$((i + 1)).pub"
      h_key[i]="$state/holder$((i + 1)).pub"
      save_answer "holder$((i + 1))_email" "${h_email[$i]}"; save_answer "holder$((i + 1))_name" "${h_name[$i]}"
    done
  else
    for i in 0 1; do read_key "${h_key[$i]}" >/dev/null; done
  fi
}

holder_user() { # index → login name (unique between the two)
  local u; u="$(user_from_email "${h_email[$1]}")"
  if [ "$1" = 1 ] && [ "$u" = "$(user_from_email "${h_email[0]}")" ]; then u="${u}2"; fi
  printf '%s' "$u"
}

# ───────────────────────── preflight ─────────────────────────
preflight() {
  say "preflight: this server"
  local mem_kb mem_gb disk_gb ip
  if [ -f /etc/os-release ]; then
    # shellcheck disable=SC1091
    . /etc/os-release
    [ "${ID:-}" = ubuntu ] || note "WARNING: written for Ubuntu 24.04 LTS; this is ${PRETTY_NAME:-unknown}"
  fi
  mem_kb="$(awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null || echo 0)"
  mem_gb=$(( (mem_kb + 524288) / 1048576 ))
  note "memory: ${mem_gb} GB; profile: $profile"
  if [ "$profile" = large ] && [ "$mem_kb" -lt 22000000 ]; then die "the large profile needs a 24 GB server (this one has ${mem_gb} GB): --profile small"; fi
  if [ "$profile" = small ] && [ "$mem_kb" -lt 7000000 ]; then
    note "WARNING: the small profile is sized for 8 GB; ${mem_gb} GB is tight (no local model, deploy.md §4)"
  fi
  disk_gb="$(df -P / 2>/dev/null | awk 'NR == 2 {print int($4 / 1048576)}' || echo 0)"
  note "free disk: ${disk_gb} GB"
  [ "${disk_gb:-0}" -ge 25 ] || note "WARNING: less than 25 GB free on /: images, the database and local backups need room"
  ip="$(public_ipv4)"
  [ -n "$ip" ] || die "cannot tell this server's IPv4 address: pass --ipv4 <public address>"
  if private_ipv4 "$ip" && [ "$local_certs" = 0 ]; then
    note "WARNING: $ip is a private address: if this server is behind NAT, pass --ipv4 <its public address>"
  fi
  note "public IPv4: $ip"
  if is_root && command -v ss >/dev/null 2>&1; then
    local busy; busy="$(ss -Hltnp 2>/dev/null | awk '$4 ~ /:(80|443)$/' | grep -v -e docker-proxy -e '"caddy"' || true)"
    [ -z "$busy" ] || die "something else listens on port 80 or 443 (a web server?): stop and disable it first: $busy"
  fi
}

# ───────────────────────── steps ─────────────────────────
step_provision() {
  local i args=() keys="$state/deploy-keys.pub"
  note "the deploy user (runs the stack; the key holders' keys), each key holder's sudo account, SSH keys only, no root"
  note "login, firewall, fail2ban, automatic security updates, Docker, swap (deploy/prod/provision.sh)"
  for i in 0 1; do note "key holder $((i + 1)): ${h_email[$i]} → login $(holder_user "$i"), key $(key_fingerprint "$(read_key "${h_key[$i]}")")"; done
  note "After this, root can no longer log in over SSH: check in a NEW terminal that \`ssh $(holder_user 0)@$(public_ipv4)\` works"
  note "before you close this one."
  confirm "Provision this server now?" || die "stopped before provisioning (nothing changed)"
  local kf=("${h_key[@]}")
  if [ "$DRY" = 1 ]; then
    keys="$(mktemp)"; kf=("$(mktemp)" "$(mktemp)")
    for i in 0 1; do read_key "${h_key[$i]}" >"${kf[$i]}"; done
  fi
  cat "${kf[0]}" "${kf[1]}" >"$keys"
  args=(--deploy-keys "$keys")
  for i in 0 1; do args+=(--admin "$(holder_user "$i")" --admin-keys "${kf[$i]}"); done
  [ -z "$ssh_from" ] || args+=(--ssh-from "$ssh_from")
  [ "$mail_mode" = self ] && args+=(--mail)
  [ "$DRY" = 1 ] && args+=(--dry-run)
  OWLETLY_PROVISION_FROM_SETUP=1 "${OWLETLY_SETUP_PROVISION:-$here/provision.sh}" "${args[@]}"
}

step_place() {
  if [ "$repo" = "$dir" ]; then note "the repository is already at $dir"
  else
    note "copying the repository's deploy/ (and, to build images here, the sources) to $dir"
    run install -d -m 0755 "$dir"
    local src=(deploy)
    [ "${images:-registry}" = build ] && src=(.)
    local s
    for s in "${src[@]}"; do
      # never the model files a workstation may hold (deploy/ai/models: fetched on the server by fetch-model.sh)
      run rsync -a --exclude .git --exclude node_modules --exclude 'deploy/ai/models/' --exclude '*.gguf*' \
        --exclude '*.safetensors' --exclude 'deploy/prod/.env*' --exclude 'deploy/prod/.setup/' \
        --exclude 'deploy/prod/gate/accounts/' --exclude 'deploy/prod/.deploy-history' --exclude 'deploy/prod/rehearsal/' \
        "$repo/$s" "$dir/"
    done
  fi
  if is_root && [ "${OWLETLY_SETUP_AS:-deploy}" = deploy ]; then run chown -R deploy:deploy "$dir"; fi
  # the answers and the done steps live with the stack from now on
  if [ "$DRY" = 0 ] && [ "$here/.setup" != "$stack/.setup" ] && [ -d "$here/.setup" ] && [ ! -d "$stack/.setup" ]; then
    cp -a "$here/.setup" "$stack/.setup"
  fi
}

step_secrets() {
  local repo_slug prefix
  repo_slug="$(github_repo)"
  prefix="$image_prefix"
  if [ -z "$prefix" ]; then
    case "${images:-registry}" in
      build|local) prefix=owletly-local ;;
      *) [ -n "$repo_slug" ] && prefix="ghcr.io/$(tr '[:upper:]' '[:lower:]' <<<"${repo_slug%%/*}")" ;;
    esac
  fi
  [ -n "$prefix" ] || die "cannot tell the image registry from this checkout (no GitHub origin): pass --image-prefix ghcr.io/<owner>"
  if [ ! -f "$env_file" ] || [ "$DRY" = 1 ]; then
    note "every internal secret, generated here and never printed (gen-secrets.sh)"
    as_deploy "$stack/gen-secrets.sh" --env-file "$env_file" --domain "$domain" --image-prefix "$prefix" | sed 's/^/   /'
  else
    as_deploy "$stack/gen-secrets.sh" --env-file "$env_file" | sed 's/^/   /'
  fi
  set_kv OWLETLY_DOMAIN "$domain"
  set_kv OWLETLY_IMAGE_PREFIX "$prefix"
  set_kv OWLETLY_SERVER_PROFILE "$profile"
  set_kv OWLETLY_ACME_EMAIL "${h_email[0]}"
  [ -n "$repo_slug" ] && [ -z "$(get OWLETLY_RELEASE_REPOSITORY)" ] && set_kv OWLETLY_RELEASE_REPOSITORY "$repo_slug"
  case "${images:-registry}" in
    build|local) set_kv OWLETLY_IMAGES local; set_kv OWLETLY_VERIFY_SIGNATURES off ;;
    *) set_kv OWLETLY_IMAGES registry; set_kv OWLETLY_VERIFY_SIGNATURES on ;;
  esac
  # alerts (A-20)
  [ -n "$alert_email" ] && set_kv OWLETLY_ALERT_EMAIL_TO "$alert_email"
  if [ -n "$tg_chat" ]; then set_kv OWLETLY_ALERT_TELEGRAM_CHAT_ID "$tg_chat"; fi
  if [ -n "$tg_token" ]; then set_kv OWLETLY_ALERT_TELEGRAM_BOT_TOKEN "$tg_token"; fi
  [ -n "$heartbeat_url" ] && set_kv OWLETLY_HEARTBEAT_URL "$heartbeat_url"
  set_kv OWLETLY_GATE_SMTP_SENDER "Owletly <alerts@$domain>"
  set_kv OWLETLY_ALERT_SMTP_FROM "Owletly alerts <alerts@$domain>"
  # email through a relay (CF-09 fallback; the own mail server is set up in the mail step)
  if [ "$mail_mode" = relay ]; then
    local host="${smtp_relay%:*}" port="${smtp_relay##*:}" tls=starttls scheme=submission user_enc
    [ "$port" = 465 ] && { tls=implicit; scheme=submissions; }
    user_enc="$(urlencode "$smtp_user")"
    set_kv OWLETLY_SMTP_URL "smtp://$user_enc@$host:$port?tls=$tls"
    [ -n "$smtp_password" ] && set_kv OWLETLY_SMTP_PASSWORD "$smtp_password"
    set_kv OWLETLY_GATE_SMTP_ADDRESS "$scheme://$host:$port"
    set_kv OWLETLY_GATE_SMTP_USERNAME "$smtp_user"
    [ -n "$smtp_password" ] && set_kv OWLETLY_GATE_SMTP_PASSWORD "$smtp_password"
    set_kv OWLETLY_ALERT_SMTP_SMARTHOST "$host:$port"
    set_kv OWLETLY_ALERT_SMTP_USERNAME "$smtp_user"
    [ -n "$smtp_password" ] && set_kv OWLETLY_ALERT_SMTP_PASSWORD "$smtp_password"
    note "email through the relay $host:$port as $smtp_user (the relay must accept no-reply@ and alerts@$domain as senders)"
  fi
  # a rehearsal on a .test domain: Caddy's own CA instead of Let's Encrypt, and the probes and heartbeat trust it
  if [ "$local_certs" = 1 ]; then
    set_kv OWLETLY_CADDY_GLOBAL local_certs
    set_kv OWLETLY_PROBE_MODULE https_2xx_insecure
    set_kv OWLETLY_HEARTBEAT_INSECURE 1
    # the mail server reads mail.<domain>'s certificate from Caddy's local CA directory
    set_kv OWLETLY_MAIL_CERT_ISSUER local
  fi
  as_deploy "$stack/gen-secrets.sh" --env-file "$env_file" --check
  note "copy every secret of $env_file into the two-holder password manager (A-16); the root keys OWLETLY_VAULT_KEY,"
  note "OWLETLY_PII_PEPPER and RESTIC_PASSWORD also into offline escrow (deploy.md §1.3)"
}

step_dns() {
  local ip; ip="$(public_ipv4)"
  local mailopt=(); [ "$mail_mode" = self ] || mailopt=(--no-mail)
  "$(script dns.sh)" --env-file "$env_file" --domain "$domain" --ipv4 "$ip" "${mailopt[@]}"
  [ "$mail_mode" = relay ] && note "With the relay, add the SPF and DKIM records your relay gives you for $domain as well."
  if [ "$local_certs" = 1 ]; then note "a .test rehearsal: no public DNS to check"; return 0; fi
  [ "$DRY" = 1 ] && { note "+ wait until deploy/prod/dns.sh --check --web-only passes"; return 0; }
  while ! "$(script dns.sh)" --env-file "$env_file" --domain "$domain" --ipv4 "$ip" --check --web-only "${mailopt[@]}"; do
    if ! interactive; then
      note "WARNING: the web records do not resolve to $ip yet: Caddy keeps retrying its certificates; re-run"
      note "deploy/prod/doctor.sh once they do"; return 0
    fi
    local a; read -r -p "   Add the records above at Spaceship, then press Enter to check again (or type skip): " a </dev/tty || true
    [ "$a" = skip ] && { note "continuing: Caddy gets the certificates once the records resolve"; return 0; }
  done
}

step_images() {
  case "${images:-registry}" in
    registry)
      [ -n "$version" ] || version="$(latest_tag)"
      [ -n "$version" ] || die "no release to install: pass --version vX.Y.Z (a tag the release workflow built) or --images build"
      save_answer version "$version"
      local ref; ref="$(get OWLETLY_IMAGE_PREFIX)/owletly-core:$version"
      [ "$DRY" = 1 ] && { note "+ docker manifest inspect $ref (log in to the registry when it is private)"; return 0; }
      if ! as_deploy docker manifest inspect "$ref" >/dev/null 2>&1; then
        note "the registry refuses $ref: the packages are private. Log the server in with a GitHub classic token that"
        note "has read:packages ONLY (deploy.md §8; it stays in the deploy user's docker login, nowhere else)."
        local gh_user="" gh_token=""
        ask gh_user "GitHub user name" || die "log in first: docker login ghcr.io (as the deploy user), then re-run"
        ask_secret gh_token "Token (hidden)" || die "no token given"
        printf '%s' "$gh_token" | as_deploy docker login ghcr.io -u "$gh_user" --password-stdin >/dev/null
        as_deploy docker manifest inspect "$ref" >/dev/null || die "still no access to $ref: check the tag and the token"
      fi
      note "release $version from $(get OWLETLY_IMAGE_PREFIX) (deploy.sh verifies every image's signature)" ;;
    build)
      version="local-$(git_repo rev-parse --short HEAD 2>/dev/null || date -u +%Y%m%d%H%M)"
      save_answer version "$version"
      set_kv OWLETLY_VERSION "$version"
      note "building the four images here, one at a time (owletly-core, -brain, -web for $domain, -backup)"
      local s; for s in core-api brain caddy backup; do compose build "$s"; done ;;
    local)
      version="${version:-$(get OWLETLY_VERSION)}"
      [ -n "$version" ] && [ "$version" != dev ] || die "--images local needs --version <the tag of the loaded images>"
      save_answer version "$version"
      local img missing=""
      for img in core brain web backup; do
        img="$(get OWLETLY_IMAGE_PREFIX)/owletly-$img:$version"
        [ "$DRY" = 1 ] || as_deploy docker image inspect "$img" >/dev/null 2>&1 || missing+=" $img"
      done
      [ -z "$missing" ] || die "not on this server:$missing. Load them (docker load -i <file>, as root or deploy), then run setup.sh again"
      note "images already on this server: $(get OWLETLY_IMAGE_PREFIX)/owletly-{core,brain,web,backup}:$version" ;;
  esac
}

step_start() {
  [ -n "$version" ] || version="$(answer version)"
  [ -n "$version" ] || die "no version (run the images step: setup.sh --from images)"
  local out rc=0
  if [ "$DRY" = 1 ]; then as_deploy "$stack/deploy.sh" "$version"; return 0; fi
  out="$(as_deploy "$stack/deploy.sh" "$version" 2>&1 | tee /dev/stderr)" || rc=$?
  [ "$rc" = 0 ] && return 0
  if grep -q 'is up but the smoke test failed' <<<"$out"; then
    note "the stack is up; the smoke test failed (usually: certificates wait for DNS). Run deploy/prod/doctor.sh in a"
    note "few minutes; deploy/prod/smoke.sh passes once Caddy holds every certificate."
    return 0
  fi
  return "$rc"
}

step_admins() {
  local i u e n out pw uri
  note "the two key holders become the first admins (A-13): an account at the sign-in gate (password + TOTP) and an"
  note "Owletly operator account (its own two-step login on first sign-in). Passwords are shown ONCE: pass the second"
  note "holder's privately (A-27), never by email or a group chat."
  for i in 0 1; do
    u="$(holder_user "$i")" e="${h_email[$i]}" n="${h_name[$i]:-$u}"
    say "admin $((i + 1)): $n <$e> (gate login: $u)"
    if [ "$DRY" = 0 ] && grep -qE "^$u " <<<"$(as_deploy "$stack/gate/user.sh" list 2>/dev/null)"; then note "gate account $u exists (gate/user.sh reset $u gives a new password)"
    else
      out="$(as_deploy "$stack/gate/user.sh" add "$u" "$e" admins "$n")"
      pw="$(sed -n 's/^one-time password.*: //p' <<<"$out")"
      if [ "$DRY" = 1 ]; then printf '%s\n' "$out"; else note "gate one-time password: $pw"; fi
    fi
    if [ "$DRY" = 0 ]; then
      sleep 2
      if uri="$(as_deploy "$stack/gate/user.sh" totp "$u" 2>/dev/null)" && [ -n "$uri" ]; then
        note "scan this in an authenticator app (TOTP for the gate), or type the secret from the URI:"
        command -v qrencode >/dev/null 2>&1 && qrencode -t ansiutf8 "$uri" | sed 's/^/   /'
        note "$uri"
      else note "TOTP already set up for $u (gate/user.sh totp $u --force replaces it)"; fi
    else as_deploy "$stack/gate/user.sh" totp "$u"; fi
    compose run --rm -T cli admin create --email "$e" --name "$n" 2>&1 | { grep -v '^{"time"' || true; } | sed 's/^/   /'
    [ "$i" = 0 ] && pause "Holder 1 has saved the above; clear the screen if holder 2 should not see it"
  done
  note "sign in at https://ops.$domain: the gate (password + TOTP), then Owletly (one-time password → own password →"
  note "two-step login with 10 recovery codes kept offline)"
}

mail_prechecks() { # → 0 when the own mail server can start; prints plain-English fixes otherwise
  local ip ok=0 ptr cert
  ip="$(public_ipv4)"
  local probe="${OWLETLY_SETUP_SMTP_PROBE:-gmail-smtp-in.l.google.com:25}"
  if timeout 6 bash -c "</dev/tcp/${probe%:*}/${probe##*:}" 2>/dev/null; then note "ok   outbound port 25 is open"
  else ok=1; note "WAIT outbound port 25 is blocked: ask the VPS provider to open it (OVHcloud does not block it"
    note "     preventively; others need a ticket: \"transactional mail for our own domain, SPF/DKIM/DMARC set, low volume\")"; fi
  ptr="$(${OWLETLY_DIG:-dig} +short +time=3 -x "$ip" @1.1.1.1 2>/dev/null | head -n 1 || true)"
  if [ "${ptr%.}" = "mail.$domain" ]; then note "ok   reverse DNS of $ip is mail.$domain"
  else ok=1; note "WAIT reverse DNS of $ip is '${ptr:-nothing}': set it to mail.$domain in the VPS provider's panel"; fi
  cert="$(compose exec -T caddy sh -c "ls /data/caddy/certificates/*/mail.$domain/mail.$domain.crt 2>/dev/null" || true)"
  if [ -n "$cert" ]; then note "ok   Caddy holds the certificate of mail.$domain"
  else ok=1; note "WAIT Caddy has no certificate for mail.$domain yet: the A record of mail must point here (dns.sh --check)"; fi
  return "$ok"
}

step_mail() {
  case "$mail_mode" in
    relay) note "email goes through the relay ${smtp_relay}: send a test from ops (notify.send_test, email-and-sms.md §2)"; return 0 ;;
    self) ;;
    *) note "no email configured"; return 0 ;;
  esac
  note "Owletly's own mail server (docker-mailserver; P2-12): needs outbound port 25, the reverse DNS and the certificate"
  if [ "$DRY" = 1 ]; then
    note "+ check port 25, the reverse DNS of $(public_ipv4) and Caddy's certificate of mail.$domain"
  elif [ "$skip_mail_checks" = 1 ]; then
    note "a .test rehearsal: port 25 and the reverse DNS are not checked (nothing can leave this machine)"
  elif ! mail_prechecks; then
    note "the mail server waits for the above; owletly-core keeps showing one-time passwords meanwhile (nothing breaks)."
    note "Re-run \`deploy/prod/setup.sh mail\` once they are done."
    return 2
  fi
  compose --profile mail up -d mail
  as_deploy "$dir/deploy/mail/setup.sh" --env-file "$env_file"
  compose --profile mail up -d --force-recreate mail
  # the gate and Alertmanager send as alerts@ through the same server, by the certificate's name
  local alerts_pw=""
  [ -f "$env_file.mail" ] && alerts_pw="$(grep -E "^alerts@$domain=" "$env_file.mail" | tail -n 1 | cut -d= -f2- || true)"
  if [ -n "$alerts_pw" ] || [ "$DRY" = 1 ]; then
    set_kv OWLETLY_GATE_SMTP_ADDRESS "submission://mail.$domain:587"
    set_kv OWLETLY_GATE_SMTP_USERNAME "alerts@$domain"
    set_kv OWLETLY_GATE_SMTP_PASSWORD "$alerts_pw"
    set_kv OWLETLY_ALERT_SMTP_SMARTHOST "mail.$domain:587"
    set_kv OWLETLY_ALERT_SMTP_USERNAME "alerts@$domain"
    set_kv OWLETLY_ALERT_SMTP_PASSWORD "$alerts_pw"
  fi
  compose up -d core-api gate alertmanager
  "$(script dns.sh)" --env-file "$env_file" --domain "$domain" --ipv4 "$(public_ipv4)" --from-container
  note "add the DKIM record above (owl1._domainkey) at Spaceship; then: deploy/prod/doctor.sh. Move the mailbox"
  note "passwords from $env_file.mail into the password manager, then delete that file (accounts-and-secrets S19)."
}

next_steps() {
  say "done: Owletly runs on https://$domain (simulator mode, the alpha: ADR-0026)"
  cat <<EOF
   Next, in this order (each is one command; kb/runbooks/alpha-go-live-checklist.md "Alpha in 10 steps"):
     1. deploy/prod/doctor.sh                 checks DNS, certificates, mail records, ports, memory and backups,
                                              and says in plain words what to fix
     2. deploy/prod/setup.sh watch            the free outside heartbeat (Healthchecks.io) and outside check
     3. deploy/prod/setup.sh offsite          off-site backups (Backblaze B2, first 10 GB free)
     4. deploy/prod/setup.sh mail             if the mail step above is waiting (port 25, reverse DNS)
     5. deploy/prod/setup.sh sms-phone        optional, the team phase only: SMS from the team's Android phone (D-1126)
     6. testers: deploy/prod/gate/user.sh add … testers and \`compose.sh run --rm cli workspace create …\` (alpha.md §6)
     7. releases: the CI deploy key (deploy.md §8), then Actions → deploy alpha
EOF
}

# ───────────────────────── sub-commands ─────────────────────────
cmd_status() {
  local s
  echo "setup of ${domain:-$(answer domain)} ($stack)"
  for s in "${steps[@]}"; do if done_step "$s"; then echo "  done     $s"; else echo "  pending  $s"; fi; done
  [ -f "$env_file" ] || return 0
  echo "  profile  $(get OWLETLY_SERVER_PROFILE) · images $(get OWLETLY_IMAGES) $(get OWLETLY_VERSION) · mail ${mail_mode:-?}"
  echo "  watch    $([ -n "$(get OWLETLY_HEARTBEAT_URL)" ] && echo "heartbeat set" || echo "no heartbeat (setup.sh watch)")"
  echo "  offsite  $([ -n "$(get OWLETLY_BACKUP_REMOTE_REPO)" ] && get OWLETLY_BACKUP_REMOTE_REPO | sed -E 's#^s3:https?://([^/]+)/.*#\1#' || echo "none (setup.sh offsite)")"
  echo "  sms      $([ -n "$(get OWLETLY_SMS_ANDROID_URL)" ] && echo "Android phone route ON (alpha only: graduation refuses)" || echo "simulator / licensed routes only")"
}

cmd_watch() {
  [ -f "$env_file" ] || die "run the install first"
  domain="$(get OWLETLY_DOMAIN)"
  say "the outside view (ADR-0026 §2; D-1122: free, no second VPS)"
  cat <<EOF
   1. Healthchecks.io (free Hobbyist plan: 20 checks, email and Telegram alerts; open source, so it can be self-hosted
      later): sign up with a Lumetrix role address, create a check "owletly $domain", Period 1 minute, Grace 3
      minutes, and connect Email and Telegram under Integrations. It receives only the ping: no body, no data, the
      server's own address. Paste its ping URL (https://hc-ping.com/…) below.
   2. Optional second layer, from outside in (DNS, the provider's network): UptimeRobot (free plan, commercial use
      allowed, 5-minute checks): a Keyword monitor on https://api.$domain/healthz for the word "ok". It sees only what
      any visitor sees.
EOF
  ask heartbeat_url "Healthchecks.io ping URL" "$(get OWLETLY_HEARTBEAT_URL)" || die "--heartbeat-url is required"
  [[ "$heartbeat_url" =~ ^https://[^[:space:]]+$ ]] || die "the ping URL must start with https://"
  set_kv OWLETLY_HEARTBEAT_URL "$heartbeat_url"
  compose up -d heartbeat
  note "the heartbeat pings every minute while core is ready, the API answers through Caddy and alerting works:"
  note "watch the check turn green at healthchecks.io within two minutes (compose.sh logs heartbeat says why not)."
  note "Drill once (ADR-0026): deploy/prod/compose.sh stop caddy; the alert must arrive within 5 minutes; then start caddy."
}

cmd_offsite() {
  [ -f "$env_file" ] || die "run the install first"
  local provider="$off_provider" endpoint="$off_endpoint" bucket="$off_bucket" key_id="$off_key_id" \
    secret="${OWLETLY_SETUP_OFFSITE_SECRET:-}"
  say "off-site backups (ADR-0026 §2): restic encrypts on this server, the bucket only ever sees ciphertext"
  cat <<'EOF'
   Backblaze B2 (default): first 10 GB free, then about US$7 per TB a month, no per-request charges. Create a PRIVATE
   bucket (EU Central or US) and an application key restricted to that bucket; the endpoint is shown on the bucket
   page (s3.<region>.backblazeb2.com). Cloudflare R2: 10 GB free and free egress, then about US$18 per TB; endpoint
   <account id>.r2.cloudflarestorage.com, an API token with Object Read & Write on that bucket only.
EOF
  ask provider "Provider (b2, r2 or s3)" "b2"
  case "$provider" in b2|r2|s3) ;; *) die "provider b2, r2 or s3" ;; esac
  ask endpoint "S3 endpoint host (e.g. s3.eu-central-003.backblazeb2.com)" || die "the endpoint is required"
  ask bucket "Bucket name" || die "the bucket is required"
  [[ "$endpoint" =~ ^[A-Za-z0-9.-]+$ ]] || die "the endpoint is a host name only, like s3.eu-central-003.backblazeb2.com"
  [[ "$bucket" =~ ^[a-z0-9][a-z0-9.-]{1,62}$ ]] || die "not a bucket name: $bucket"
  ask key_id "Access key id (B2: keyID)" || die "the key id is required"
  ask_secret secret "Secret access key (hidden; B2: applicationKey)" || die "the secret key is required"
  set_kv OWLETLY_BACKUP_REMOTE_REPO "s3:https://$endpoint/$bucket/owletly"
  set_kv OWLETLY_BACKUP_S3_ACCESS_KEY_ID "$key_id"
  set_kv OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY "$secret"
  compose up -d backup
  note "a first backup now (it initialises the encrypted repository in the bucket):"
  local out; out="$(compose run --rm -T backup backup 2>&1 | tail -n 3)" || true
  printf '%s\n' "$out" | sed 's/^/   /'
  [ "$DRY" = 1 ] || grep -q 'off-site yes' <<<"$out" || die "the off-site copy failed: check the endpoint, bucket and key (the local copy is fine)"
  note "off-site backups run every night with the local one; RESTIC_PASSWORD (offline escrow) is the only way to read them."
}

cmd_sms_phone() {
  [ -f "$env_file" ] || die "run the install first"
  domain="$(get OWLETLY_DOMAIN)"
  if [ "${sub_args[0]:-}" = --remove ]; then
    say "removing the Android phone route (before graduation; D-1126, CF-10)"
    local k; for k in URL USERNAME PASSWORD WEBHOOK_KEY SIM; do unset_kv "OWLETLY_SMS_ANDROID_$k"; done
    compose --profile sms rm -sf sms-gateway || true
    as_deploy docker volume rm "${OWLETLY_COMPOSE_PROJECT:-owletly}_sms_data" 2>/dev/null || true
    is_root && run ufw delete allow 51820/udp >/dev/null 2>&1 || true
    compose up -d core-api
    note "done: SMS go to the simulator (or a licensed aggregator) again; graduation's notify.android_gateway_off passes"
    return 0
  fi
  say "SMS from the team's own Android phone — the ALPHA ONLY (D-1126)"
  cat <<'EOF'
   For the team phase: a phone the team owns, with its own SIM, sends the alpha's SMS to the team's and testers' own
   verified numbers (never shoppers). A SIM is not a lawful business SMS route in Bangladesh (CF-10): owletly-core
   refuses it in live mode and `owletly alpha graduate` refuses while it is configured. Keep the volume tiny.
EOF
  confirm "Set up the phone route now?" || return 0
  if is_root; then run ufw allow 51820/udp comment 'sms tunnel to the alpha phone (alpha only)'
  else note "not root: open UDP 51820 yourself (sudo ufw allow 51820/udp)"; fi
  compose --profile sms build sms-gateway
  say "on the phone, step by step (kb/runbooks/email-and-sms.md §5)"
  cat <<'EOF'
   1. Install "SMS Gateway for Android" (sms-gate.app) and the official WireGuard app.
   2. WireGuard app → + → Scan from QR code → scan the code below → name it "owletly" → turn it on.
EOF
  compose --profile sms run --rm sms-gateway init "$(public_ipv4)"
  cat <<'EOF'
   3. SMS Gateway app → Settings → Local server: ON, port 8080; note the user name and set a long password.
   4. SMS Gateway app → Settings → Webhooks → Signing key: set a long random key (type the same one below).
   5. Keep the phone charged, on Wi-Fi or data, with battery optimisation OFF for both apps.
EOF
  # the answers can come from the environment for a scripted rehearsal (never stored anywhere but .env)
  local user="${OWLETLY_SETUP_SMS_USER:-}" pass="${OWLETLY_SETUP_SMS_PASSWORD:-}" key="${OWLETLY_SETUP_SMS_WEBHOOK_KEY:-}"
  ask user "The gateway's user name" "sms" || die "the user name is required"
  ask_secret pass "The gateway's password (hidden)" || die "the password is required"
  ask_secret key "The webhook signing key (hidden)" || die "the signing key is required"
  set_kv OWLETLY_SMS_ANDROID_URL http://sms-gateway:8085
  set_kv OWLETLY_SMS_ANDROID_USERNAME "$user"
  set_kv OWLETLY_SMS_ANDROID_PASSWORD "$pass"
  set_kv OWLETLY_SMS_ANDROID_WEBHOOK_KEY "$key"
  compose --profile sms up -d sms-gateway
  compose up -d core-api
  # the credentials reach register-webhooks through the environment, by name only: never on a command line, which any
  # local user can read while it runs (ps, /proc/<pid>/cmdline)
  OWLETLY_SMS_ANDROID_USERNAME="$user" OWLETLY_SMS_ANDROID_PASSWORD="$pass" \
    compose --profile sms run --rm -T -e OWLETLY_SMS_ANDROID_USERNAME -e OWLETLY_SMS_ANDROID_PASSWORD \
    sms-gateway register-webhooks "https://api.$domain/hooks/notify/sms/android" || \
    note "could not reach the phone yet: is the WireGuard tunnel on? Re-run: deploy/prod/setup.sh sms-phone"
  note "test: in ops, Modules → notify → notify.send_test {channel: sms, to: <your own number>}."
  note "Before graduation: deploy/prod/setup.sh sms-phone --remove (graduation refuses while it is on)."
}

cmd_profile() {
  [ -f "$env_file" ] || die "run the install first"
  local p="${sub_args[0]:-}" mem_kb
  case "$p" in small|large) ;; *) die "usage: setup.sh profile small|large" ;; esac
  mem_kb="$(awk '/^MemTotal:/ {print $2}' "${OWLETLY_SETUP_MEMINFO:-/proc/meminfo}")"
  [ "$p" = small ] || [ "$mem_kb" -ge 22000000 ] || die "the large profile needs a 24 GB server: resize the VPS first (OVHcloud: VPS → Upgrade)"
  set_kv OWLETLY_SERVER_PROFILE "$p"
  as_deploy "$stack/gen-secrets.sh" --env-file "$env_file" --check >/dev/null
  compose up -d --no-build --pull never --wait --wait-timeout 300
  note "the stack runs with the $p profile's limits (deploy/prod/profiles/$p.env)."
  if [ "$p" = large ] && [ -z "$(get OWLETLY_AI_PROFILE)" ]; then
    note "a local model now fits: OWLETLY_AI_PROFILE=vps-16gb once the AI engineer's model passed the scorecard (deploy.md §3.4)"
  fi
}

# ───────────────────────── main ─────────────────────────
if [ "$DRY" = 0 ] && [ "$cmd" != status ] && ! is_root && [ "${OWLETLY_SETUP_TEST:-}" != 1 ]; then
  die "run as root: sudo $0 $cmd"
fi
# before the place step the answers live next to this script; afterwards with the stack
if [ ! -d "$state" ] && [ "$repo" != "$dir" ]; then state="$here/.setup"; fi
load_answers

case "$cmd" in
  status) cmd_status; exit 0 ;;
  watch) cmd_watch; exit 0 ;;
  offsite) cmd_offsite; exit 0 ;;
  sms-phone) cmd_sms_phone; exit 0 ;;
  profile) cmd_profile; exit 0 ;;
  mail)
    [ -f "$env_file" ] || die "run the install first"
    set +e; ( set -e; step_mail ); rc=$?; set -e
    [ "$rc" = 0 ] && mark_done mail
    exit "$rc" ;;
esac

if [ -n "$from" ]; then
  grep -qxF "$from" < <(printf '%s\n' "${steps[@]}") || die "--from: one of ${steps[*]}"
  unmark_from "$from"
fi
echo "Owletly guided set-up (deploy/prod/setup.sh$([ "$DRY" = 1 ] && echo ', DRY RUN: nothing changes'))"
questions
preflight
for st in "${steps[@]}"; do
  if done_step "$st"; then echo; echo "== $st: done earlier (setup.sh --from $st redoes it)"; continue; fi
  say "$st"
  # a subshell with errexit in force: any failing command stops the step (inside `f || rc=$?` bash would ignore
  # set -e for the whole function); what later steps need is saved in the answers file
  set +e; ( set -e; "step_$st" ); rc=$?; set -e
  case "$rc" in
    0) # after the place step the answers and the finished steps live with the stack
       if [ "$st" = place ] && [ "$DRY" = 0 ]; then state="$stack/.setup"; install -d -m 700 "$state"; fi
       mark_done "$st" ;;
    2) note "(left pending: setup.sh $st, or setup.sh --from $st, finishes it)" ;;
    *) die "step $st failed (exit $rc): fix what it says, then run setup.sh again: it continues here" ;;
  esac
done
next_steps
