#!/usr/bin/env bash
# The voice gateway end to end (beta A13; kb/runbooks/voice.md §6): deploy/voice/compose.voice.yml with
# tests/compose.e2e.yml — Asterisk, owletly-voice-gateway and a softphone on a private network, no trunk, nothing
# published but the gateway's API on 127.0.0.1 — then real SIP calls with the Bangla script, DTMF answers and signed
# webhooks:
#
#   deploy/voice/tests/e2e.sh            build, start, run both suites, stop (CI)
#   deploy/voice/tests/e2e.sh up         build and start; prints the variables the suites read (`eval "$(… env)"`)
#   deploy/voice/tests/e2e.sh env        the variables again
#   deploy/voice/tests/e2e.sh down       stop and remove everything it started
#
# Suites: services/telephony-gateway/e2e (the gateway's API: confirmed, declined, the plain script, busy, no answer,
# and what the softphone heard), owletly-core's telephony adapter against it (TestGatewayAdapterAgainstTheVoiceGateway),
# and owletly-core's shield (TestVoiceGatewayEndToEnd: a voice-confirm order placed
# through the telephony "gateway" adapter with the platform credentials, the customer pressing 1 1 1 and the signed
# webhook moving the order on through applyCallResult). The second needs OWLETLY_TEST_DATABASE_URL, as every core
# integration test does; without it, it is skipped.
#
# Ports: OWLETLY_VOICE_E2E_PORT (18070, the gateway's API) and OWLETLY_VOICE_E2E_HOOK_PORT (18071, the webhook
# receiver of the gateway suite; core's suite takes 18072). The webhooks reach the host as host.docker.internal.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"
project="${OWLETLY_VOICE_E2E_PROJECT:-owletly-voice-e2e}"
state="${OWLETLY_VOICE_E2E_DIR:-${TMPDIR:-/tmp}/$project}"
port="${OWLETLY_VOICE_E2E_PORT:-18070}"
hook_port="${OWLETLY_VOICE_E2E_HOOK_PORT:-18071}"
core_hook_port="$((hook_port + 1))"
envf="$state/env"

compose() {
  docker compose --project-name "$project" --env-file "$envf" -f "$repo/deploy/voice/compose.voice.yml" -f "$here/compose.e2e.yml" "$@"
}

secrets() {
  mkdir -p "$state" && chmod 0700 "$state"
  [ -f "$envf" ] && return 0
  umask 077
  {
    echo "OWLETLY_NETWORK=$project"
    echo "OWLETLY_VOICE_E2E_PORT=$port"
    echo "OWLETLY_VOICE_GATEWAY_API_KEY=$(openssl rand -hex 32)"
    echo "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET=$(openssl rand -hex 32)"
    echo "OWLETLY_VOICE_GATEWAY_CALLER_ID=+8809610000000"
    echo "OWLETLY_VOICE_ARI_PASSWORD=$(openssl rand -hex 24)"
    # the softphone's "trunk" login: the gateway must answer its digest challenge with it
    echo "OWLETLY_SIP_USERNAME=owletly-e2e"
    echo "OWLETLY_SIP_PASSWORD=$(openssl rand -hex 16);x"
  } >"$envf"
}

get() { grep -E "^$1=" "$envf" | tail -n 1 | cut -d= -f2-; }

print_env() {
  local softphone
  softphone="$(compose ps -q softphone)"
  cat <<VARS
export OWLETLY_VOICE_E2E_URL=http://127.0.0.1:$port
export OWLETLY_VOICE_E2E_API_KEY=$(get OWLETLY_VOICE_GATEWAY_API_KEY)
export OWLETLY_VOICE_E2E_WEBHOOK_SECRET=$(get OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET)
export OWLETLY_VOICE_E2E_CALLER_ID=$(get OWLETLY_VOICE_GATEWAY_CALLER_ID)
export OWLETLY_VOICE_E2E_HOOK_LISTEN=0.0.0.0:$hook_port
export OWLETLY_VOICE_E2E_HOOK_URL=http://host.docker.internal:$hook_port
export OWLETLY_VOICE_E2E_CORE_HOOK_LISTEN=0.0.0.0:$core_hook_port
export OWLETLY_VOICE_E2E_CORE_HOOK_URL=http://host.docker.internal:$core_hook_port
export OWLETLY_VOICE_E2E_SOFTPHONE=$softphone
VARS
}

up() {
  secrets
  docker network inspect "$project" >/dev/null 2>&1 || docker network create "$project" >/dev/null
  compose build --quiet
  compose up -d --wait --wait-timeout 120
  local _ ready
  for _ in $(seq 1 60); do
    ready="$(curl -fsS "http://127.0.0.1:$port/readyz" 2>/dev/null || true)"
    if grep -q '"ari":"connected"' <<<"$ready"; then
      echo "e2e.sh: the voice gateway is ready on 127.0.0.1:$port" >&2
      return 0
    fi
    sleep 1
  done
  compose logs --tail 80 >&2
  echo "e2e.sh: the voice gateway did not become ready" >&2
  return 1
}

down() {
  [ -f "$envf" ] && compose down --volumes --remove-orphans >/dev/null 2>&1 || true
  docker network rm "$project" >/dev/null 2>&1 || true
  rm -rf "$state"
}

case "${1:-run}" in
  up) up; print_env ;;
  env) print_env ;;
  down) down ;;
  run)
    # shellcheck disable=SC2154 # rc is assigned inside the trap
    trap 'rc=$?; [ "$rc" -eq 0 ] || compose logs --tail 120 >&2 || true; down; exit "$rc"' EXIT
    up
    eval "$(print_env)"
    (cd "$repo/services/telephony-gateway" && go test -count=1 -v ./e2e/)
    (cd "$repo/services/core" && go test -count=1 -v -run 'TestGatewayAdapterAgainstTheVoiceGateway' ./internal/integrations/telephony/)
    (cd "$repo/services/core" && go test -count=1 -v -run 'TestVoiceGatewayEndToEnd' ./internal/modules/shield/)
    ;;
  *) sed -n '2,22p' "$0" >&2; exit 2 ;;
esac
