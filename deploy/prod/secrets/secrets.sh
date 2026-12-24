#!/usr/bin/env bash
# The production secrets at rest (beta E10, D-1687; kb/runbooks/deploy.md §1.3, accounts-and-secrets.md §1.2 and §5).
#
# The server's env file (deploy/prod/.env: every internal secret and setting, gen-secrets.sh) lives encrypted with
# sops + age in a PRIVATE repository, one file per server (<server>.env.sops), readable by the two custodians (C1, C2)
# and by the server it belongs to. Nobody keeps a plaintext copy: the server decrypts it as the deploy user when it
# deploys, a custodian decrypts it on a workstation only to change it and encrypts it straight back. The age identities
# of the custodians are escrowed in the Bitwarden organisation "Owletly ops"; a server's identity never leaves the
# server (a rebuilt server gets a new one and is added as a recipient). sops encrypts the VALUES and keeps the keys and
# the order readable, so a change is a reviewable diff of key names; the whole file is authenticated (a tampered line
# fails to decrypt).
#
#   secrets.sh install                       sops (pinned release, checksum verified) and age (the distribution's package), as root
#   secrets.sh keygen <name> [--out <file>]  an age identity for a custodian (c1, c2) or this server; prints the public key and
#                                            what to escrow, NEVER the secret key
#   secrets.sh recipe [--dir <repo>]         writes <repo>/.sops.yaml from <repo>/recipients.txt ("<name> age1…" per line)
#   secrets.sh encrypt [--env-file <f>] [--dir <repo>] [--out <file>]
#                                            deploy/prod/.env → <repo>/<server>.env.sops (the server name from the env file);
#                                            refuses a file not in mode 600 and an output that still holds a plaintext value
#   secrets.sh decrypt [--in <file>] [--env-file <f>] [--dir <repo>]
#                                            on the server, as the deploy user: <repo>/<server>.env.sops → deploy/prod/.env
#                                            (mode 600, the previous file kept as .env.previous), checked with gen-secrets.sh
#   secrets.sh check <file.env.sops> [--dir <repo>]
#                                            a sops dotenv file, every value encrypted, its recipients = .sops.yaml's
#   secrets.sh updatekeys <file.env.sops> [--dir <repo>]
#                                            re-wraps the file for the recipients of .sops.yaml (a custodian or server changed)
#   secrets.sh rotate jwt|pepper [--env-file <f>]
#                                            the overlap rotation: a new secret FIRST in the ring, the old one kept behind it
#                                            (OWLETLY_JWT_SECRET "k2:<new>,k1:<old>", OWLETLY_PII_PEPPER "2:<new>,1:<old>")
#   secrets.sh retire jwt|pepper [--env-file <f>]
#                                            drops the retired secret from the ring (JWT: after 12 h; pepper: after
#                                            crm.rewrap_pepper reports remaining 0)
#
# Nothing here prints a secret value: paths, key names, public keys and counts only. OWLETLY_SECRETS_DIR is the default
# repository checkout (/opt/owletly/secrets on a server, wherever the custodian cloned it on a workstation);
# OWLETLY_AGE_KEY_FILE the identity sops decrypts with (default /etc/owletly/age/<user>.txt, mode 600).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"

# sops: one reviewed release, its published checksums (github.com/getsops/sops/releases). To install another, set both.
SOPS_VERSION="${OWLETLY_SOPS_VERSION:-3.13.3}"
SOPS_SHA256_AMD64="${OWLETLY_SOPS_SHA256_AMD64:-e5bec3346a873ae91d871550f3e698c1aad962aff462a080e40f25fde17fef6b}"
SOPS_SHA256_ARM64="${OWLETLY_SOPS_SHA256_ARM64:-53b0abacd38ef1b12a66d6c100956691b9cefce018d91f81e73ddf7438b94d77}"

die() { echo "secrets.sh: $*" >&2; exit 1; }
usage() { sed -n '2,38p' "$0" | sed 's/^# \{0,1\}//'; }

secrets_dir="${OWLETLY_SECRETS_DIR:-/opt/owletly/secrets}"
env_file="$prod/.env"
in_file=""; out_file=""; key_file=""
parse() { # the common options; the rest stays in $rest
  rest=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) secrets_dir="$2"; shift 2 ;;
      --env-file) env_file="$2"; shift 2 ;;
      --in) in_file="$2"; shift 2 ;;
      --out) out_file="$2"; shift 2 ;;
      --key-file) key_file="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) rest+=("$1"); shift ;;
    esac
  done
}

get() { grep -E "^$1=" "$2" | tail -n 1 | cut -d= -f2-; }
set_kv() { # key value file: replace the line (the value is never echoed to a terminal; it goes into the file alone)
  local tmp; tmp="$(mktemp "$(dirname "$3")/.env.set.XXXXXX")"; chmod 600 "$tmp"
  awk -v k="$1" -v v="$2" 'BEGIN{done=0} index($0, k"=")==1 {print k"="v; done=1; next} {print} END{if(!done) print k"="v}' "$3" >"$tmp"
  cat "$tmp" >"$3"; rm -f "$tmp"
}
mode_of() { stat -c %a "$1" 2>/dev/null || echo "?"; }
need() { command -v "$1" >/dev/null 2>&1 || die "$1 is not installed (secrets.sh install)"; }
recipients_of_yaml() { grep -Eo 'age1[0-9a-z]{58}' "$1" | sort -u; }
sops_dotenv=(--input-type dotenv --output-type dotenv)

# ───────────────────────── install ─────────────────────────
cmd_install() {
  [ "$(id -u)" = 0 ] || die "install needs root (sudo deploy/prod/secrets/secrets.sh install)"
  local arch sum url tmp
  case "$(uname -m)" in
    x86_64) arch=amd64; sum="$SOPS_SHA256_AMD64" ;;
    aarch64|arm64) arch=arm64; sum="$SOPS_SHA256_ARM64" ;;
    *) die "no sops build for $(uname -m)" ;;
  esac
  if ! command -v age >/dev/null 2>&1; then
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends age >/dev/null || die "apt-get install age failed"
  fi
  if command -v sops >/dev/null 2>&1 && grep -q "sops $SOPS_VERSION" <<<"$(sops --version 2>/dev/null)"; then
    echo "sops $SOPS_VERSION and $(age --version 2>/dev/null || echo age) already installed"; return 0
  fi
  url="${OWLETLY_SOPS_URL:-https://github.com/getsops/sops/releases/download/v$SOPS_VERSION/sops-v$SOPS_VERSION.linux.$arch}"
  tmp="$(mktemp)"
  curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp" "$url" || { rm -f "$tmp"; die "downloading sops v$SOPS_VERSION failed"; }
  if [ "$(sha256sum "$tmp" | cut -d' ' -f1)" != "$sum" ]; then
    rm -f "$tmp"; die "sops v$SOPS_VERSION ($arch): checksum mismatch, nothing installed (a tampered download or a moved release: stop and ask)"
  fi
  install -m 0755 "$tmp" /usr/local/bin/sops && rm -f "$tmp"
  echo "installed sops $SOPS_VERSION (/usr/local/bin/sops) and $(age --version 2>/dev/null || echo age)"
}

# ───────────────────────── keygen ─────────────────────────
cmd_keygen() {
  need age-keygen
  local name="${1:-}" file pub
  [[ "$name" =~ ^[a-z0-9][a-z0-9-]{0,31}$ ]] || die "keygen: a name such as c1, c2 or core-sg1 (lower-case letters, digits, -)"
  file="${out_file:-${key_file:-${OWLETLY_AGE_KEY_FILE:-/etc/owletly/age/$name.txt}}}"
  [ ! -e "$file" ] || die "keygen: $file exists; a key is never overwritten (move it away first if you really mean it)"
  mkdir -p "$(dirname "$file")"; chmod 700 "$(dirname "$file")" 2>/dev/null || true
  (umask 077; age-keygen -o "$file" >/dev/null 2>&1) || die "keygen: age-keygen failed"
  chmod 600 "$file"
  pub="$(grep -Eo 'age1[0-9a-z]{58}' "$file" | head -n 1)"
  [ -n "$pub" ] || die "keygen: no public key in $file"
  cat <<EOF
age identity for $name written to $file (mode 600)
public key (the recipient; goes into recipients.txt of the secrets repository): $pub
escrow: a custodian's identity file goes into Bitwarden, organisation "Owletly ops", item "age identity $name" (the
file's contents as a secure note; two custodians can read it); a server's identity stays on the server only — it is
recreated with the server and the new public key added as a recipient (secrets.sh recipe, then updatekeys).
EOF
}

# ───────────────────────── recipe ─────────────────────────
cmd_recipe() {
  local list="$secrets_dir/recipients.txt" yaml="$secrets_dir/.sops.yaml" n=0 name pub recips=()
  [ -f "$list" ] || die "recipe: no $list (one line per recipient: <name> <age public key>; custodians c1 and c2, then each server)"
  while read -r name pub _; do
    case "$name" in ''|'#'*) continue ;; esac
    [[ "$name" =~ ^[a-z0-9][a-z0-9-]{0,31}$ ]] || die "recipe: $list: bad name $name"
    [[ "$pub" =~ ^age1[0-9a-z]{58}$ ]] || die "recipe: $list: $name has no age public key (age1…, 62 characters)"
    recips+=("$pub"); n=$((n + 1))
  done <"$list"
  [ "$n" -ge 2 ] || die "recipe: at least the two custodians (A-16) must be recipients; $list has $n"
  {
    echo "# Generated by deploy/prod/secrets/secrets.sh recipe from recipients.txt: do not edit by hand."
    echo "# Every <server>.env.sops is encrypted for all of these; after a change: secrets.sh updatekeys <file> for each file."
    echo "creation_rules:"
    echo "  - path_regex: \\.env\\.sops\$"
    echo "    age: >-"
    local i
    for i in "${!recips[@]}"; do
      if [ "$i" -lt $((n - 1)) ]; then echo "      ${recips[$i]},"; else echo "      ${recips[$i]}"; fi
    done
  } >"$yaml"
  echo "wrote $yaml for $n recipients"
}

# ───────────────────────── encrypt ─────────────────────────
cmd_encrypt() {
  need sops
  local yaml="$secrets_dir/.sops.yaml" server out tmp key value n=0 leaked=0
  [ -f "$env_file" ] || die "encrypt: no $env_file"
  [ "$(mode_of "$env_file")" = 600 ] || die "encrypt: $env_file is mode $(mode_of "$env_file"), must be 600"
  [ -f "$yaml" ] || die "encrypt: no $yaml (secrets.sh recipe)"
  server="$(get OWLETLY_SERVER_NAME "$env_file")"; server="${server:-core-sg1}"
  out="${out_file:-$secrets_dir/$server.env.sops}"
  tmp="$(mktemp "$(dirname "$out")/.sops.XXXXXX")"; chmod 600 "$tmp"
  if ! sops --config "$yaml" --encrypt "${sops_dotenv[@]}" --filename-override "$out" "$env_file" >"$tmp" 2>/dev/null; then
    rm -f "$tmp"; die "encrypt: sops failed (recipients in $yaml? age installed?)"
  fi
  # belt and braces: no value of the input appears in the output (short and empty values aside: on/off, a port)
  while IFS= read -r line; do
    case "$line" in ''|'#'*) continue ;; esac
    key="${line%%=*}"; value="${line#*=}"; n=$((n + 1))
    if [ "${#value}" -ge 8 ] && grep -qF -- "=$value" "$tmp"; then echo "encrypt: $key is still readable in the output" >&2; leaked=1; fi
    grep -q "^$key=" "$tmp" || { echo "encrypt: $key missing from the output" >&2; leaked=1; }
  done <"$env_file"
  [ "$leaked" = 0 ] || { rm -f "$tmp"; die "encrypt: refusing to write $out"; }
  mv "$tmp" "$out"; chmod 644 "$out"
  echo "encrypted $n keys of $env_file to $out for $(recipients_of_yaml "$yaml" | wc -l) recipients (commit it in the secrets repository)"
}

# ───────────────────────── decrypt ─────────────────────────
cmd_decrypt() {
  need sops
  local server in tmp prev keyf owner
  # as the owner of deploy/prod (the deploy user), never root: the env file must stay the deploy user's (compose.sh)
  owner="$(stat -c %U "$prod" 2>/dev/null || echo root)"
  if [ "$(id -u)" = 0 ] && [ "$owner" != root ] && [ "$owner" != UNKNOWN ] && [ -z "${OWLETLY_SECRETS_TEST:-}" ]; then
    exec runuser -u "$owner" -- env HOME="$(getent passwd "$owner" | cut -d: -f6)" "$0" "${orig_args[@]}"
  fi
  keyf="${key_file:-${OWLETLY_AGE_KEY_FILE:-/etc/owletly/age/$(id -un).txt}}"
  [ -f "$keyf" ] || die "decrypt: no age identity $keyf (secrets.sh keygen $(id -un), then add its public key to the recipients)"
  [ "$(mode_of "$keyf")" = 600 ] || die "decrypt: $keyf is mode $(mode_of "$keyf"), must be 600"
  if [ -n "$in_file" ]; then in="$in_file"
  else
    server="${OWLETLY_SERVER_NAME:-}"
    [ -n "$server" ] || { [ -f "$env_file" ] && server="$(get OWLETLY_SERVER_NAME "$env_file")"; }
    in="$secrets_dir/${server:-core-sg1}.env.sops"
  fi
  [ -f "$in" ] || die "decrypt: no $in"
  tmp="$(mktemp "$(dirname "$env_file")/.env.sops.XXXXXX")"; chmod 600 "$tmp"
  if ! SOPS_AGE_KEY_FILE="$keyf" sops --decrypt "${sops_dotenv[@]}" "$in" >"$tmp" 2>/dev/null; then
    rm -f "$tmp"; die "decrypt: sops could not decrypt $in with $keyf (is this server a recipient? secrets.sh updatekeys on a custodian's workstation)"
  fi
  [ -s "$tmp" ] || { rm -f "$tmp"; die "decrypt: $in decrypted to nothing"; }
  if [ -z "${OWLETLY_SECRETS_SKIP_CHECK:-}" ] && [ -x "$prod/gen-secrets.sh" ]; then
    "$prod/gen-secrets.sh" --check --env-file "$tmp" >/dev/null || { rm -f "$tmp"; die "decrypt: the decrypted file fails gen-secrets.sh --check: not installed"; }
  fi
  if [ -f "$env_file" ]; then
    if cmp -s "$env_file" "$tmp"; then rm -f "$tmp"; echo "$env_file already matches $in"; return 0; fi
    prev="$env_file.previous"; cp -p "$env_file" "$prev"; chmod 600 "$prev"
  fi
  mv "$tmp" "$env_file"; chmod 600 "$env_file"
  echo "decrypted $in to $env_file (mode 600${prev:+; the previous file kept as $prev})"
}

# ───────────────────────── check ─────────────────────────
cmd_check() {
  local f="${1:-}" yaml="$secrets_dir/.sops.yaml" bad=0 key value n=0 want have
  [ -n "$f" ] && [ -f "$f" ] || die "check: which file? secrets.sh check <server>.env.sops"
  if ! { grep -q '^sops_version=' "$f" && grep -q '^sops_mac=' "$f"; }; then echo "check: $f is not a sops dotenv file (no sops metadata)"; bad=1; fi
  while IFS= read -r line; do
    case "$line" in ''|'#'*|sops_*) continue ;; esac
    key="${line%%=*}"; value="${line#*=}"; n=$((n + 1))
    case "$value" in ''|'ENC['*']') ;; *) echo "check: $key holds a plaintext value"; bad=1 ;; esac
  done <"$f"
  [ "$n" -gt 0 ] || { echo "check: $f holds no keys"; bad=1; }
  if [ -f "$yaml" ]; then
    want="$(recipients_of_yaml "$yaml")"
    have="$(grep -E '^sops_age__list_[0-9]+__map_recipient=' "$f" | cut -d= -f2 | sort -u)"
    if [ "$want" != "$have" ]; then
      echo "check: the recipients of $f differ from $yaml (secrets.sh updatekeys $(basename "$f"))"; bad=1
    fi
  else
    echo "check: no $yaml to compare the recipients with" >&2
  fi
  [ "$bad" = 0 ] && echo "check: $f: $n encrypted keys, recipients as in .sops.yaml"
  return "$bad"
}

# ───────────────────────── updatekeys ─────────────────────────
cmd_updatekeys() {
  need sops
  local f="${1:-}" yaml="$secrets_dir/.sops.yaml"
  [ -n "$f" ] && [ -f "$f" ] || die "updatekeys: which file? secrets.sh updatekeys <server>.env.sops"
  [ -f "$yaml" ] || die "updatekeys: no $yaml (secrets.sh recipe)"
  sops --config "$yaml" updatekeys --yes "${sops_dotenv[@]}" "$f" >/dev/null 2>&1 || die "updatekeys: sops failed (your identity must be a current recipient: SOPS_AGE_KEY_FILE)"
  echo "re-wrapped $f for $(recipients_of_yaml "$yaml" | wc -l) recipients (commit it)"
}

# ───────────────────────── rotate / retire ─────────────────────────
# The rings owletly-core reads (internal/platform/keyring): the first entry signs or derives, every entry verifies.
new_secret() { head -c 48 /dev/urandom | base64 | tr -d '\n'; }
ring_var() { case "$1" in jwt) echo OWLETLY_JWT_SECRET ;; pepper) echo OWLETLY_PII_PEPPER ;; *) die "$2: jwt or pepper" ;; esac; }
cmd_rotate() {
  local what="${1:-}" var cur first id next
  var="$(ring_var "$what" rotate)"
  [ -f "$env_file" ] || die "rotate: no $env_file"
  [ "$(mode_of "$env_file")" = 600 ] || die "rotate: $env_file is mode $(mode_of "$env_file"), must be 600"
  cur="$(get "$var" "$env_file")"; [ -n "$cur" ] || die "rotate: $var is not set in $env_file"
  if [[ "$cur" == *,* ]]; then die "rotate: $var already holds two secrets: retire the old one first (secrets.sh retire $what), then rotate"; fi
  first="${cur%%,*}"
  case "$what" in
    jwt) if [[ "$first" =~ ^k([0-9]+):.+$ ]]; then id="k$((BASH_REMATCH[1] + 1))"; else id=k2; cur="k1:$cur"; fi ;;
    pepper) if [[ "$first" =~ ^([0-9]+):.+$ ]]; then id="$((BASH_REMATCH[1] + 1))"; else id=2; cur="1:$cur"; fi ;;
  esac
  next="$(new_secret)"
  set_kv "$var" "$id:$next,$cur" "$env_file"
  case "$what" in
    jwt) echo "$var: new key $id first, the previous key kept for verification. Restart core-api and core-worker; sessions signed with the old key stay valid; after 12 h (auth.DefaultTTL): secrets.sh retire jwt" ;;
    pepper) echo "$var: new pepper version $id first, the previous version kept for reading. Restart core-api and core-worker; the crm rewrap job moves every contact (hourly, or now: ops action crm.rewrap_pepper); when it reports remaining 0: secrets.sh retire pepper" ;;
  esac
  echo "then: secrets.sh encrypt (and commit), and the new value into Bitwarden (accounts-and-secrets.md §1.2)"
}
cmd_retire() {
  local what="${1:-}" var cur
  var="$(ring_var "$what" retire)"
  [ -f "$env_file" ] || die "retire: no $env_file"
  cur="$(get "$var" "$env_file")"
  [[ "$cur" == *,* ]] || die "retire: $var holds one secret; nothing to retire"
  set_kv "$var" "${cur%%,*}" "$env_file"
  echo "$var: the retired secret dropped; the current one stays ${cur%%:*}. Restart core-api and core-worker; secrets.sh encrypt (and commit); remove the old value from Bitwarden"
}

orig_args=("$@")
cmd="${1:-}"; [ $# -gt 0 ] && shift
parse "$@"
case "$cmd" in
  install) cmd_install ;;
  keygen) cmd_keygen "${rest[@]}" ;;
  recipe) cmd_recipe ;;
  encrypt) cmd_encrypt ;;
  decrypt) cmd_decrypt ;;
  check) cmd_check "${rest[@]}" ;;
  updatekeys) cmd_updatekeys "${rest[@]}" ;;
  rotate) cmd_rotate "${rest[@]}" ;;
  retire) cmd_retire "${rest[@]}" ;;
  -h|--help|help) usage ;;
  '') usage >&2; exit 2 ;;
  *) echo "secrets.sh: unknown command $cmd" >&2; usage >&2; exit 2 ;;
esac
