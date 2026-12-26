#!/usr/bin/env bash
# The voice gateway end to end (beta A13; kb/runbooks/voice.md §6): deploy/voice/compose.voice.yml with
# tests/compose.e2e.yml — Asterisk, owletly-voice-gateway and a softphone on a private network, no trunk, nothing
# published but the gateway's API on 127.0.0.1 — then real SIP calls with the Bangla script, DTMF answers and signed
# webhooks:
#
#   deploy/voice/tests/e2e.sh            build, start, run the suites, stop (CI)
#   deploy/voice/tests/e2e.sh record     the same, and the plain-script call becomes the committed recorded call
#                                        (services/telephony-gateway/e2e/testdata/recorded-call: call.wav, transcript.json)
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
# Second phase (beta A13 part 2): owletly-brain runs on the host (services/brain/.venv, `make venv` there) with its TTS
# simulator on 0.0.0.0:$OWLETLY_VOICE_E2E_BRAIN_PORT (18073) and its own key, the gateway is recreated with
# OWLETLY_VOICE_TTS=brain,espeak, and TestCallWithTheBrainVoice places a call the brain's voice speaks. Without the
# brain's venv the phase is skipped with a message, unless OWLETLY_VOICE_E2E_BRAIN=required (CI) makes that an error.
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
brain_port="${OWLETLY_VOICE_E2E_BRAIN_PORT:-18073}"
brain_py="$repo/services/brain/.venv/bin/python"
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
    # the second phase: the gateway asks the brain on the host for its prompts
    echo "OWLETLY_VOICE_BRAIN_URL=http://host.docker.internal:$brain_port"
    echo "OWLETLY_BRAIN_API_KEY=$(openssl rand -hex 32)"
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
  wait_ready
}

wait_ready() {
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

# owletly-brain on the host with its TTS simulator (offline, deterministic: tones per word), for the second phase
brain_up() {
  if [ ! -x "$brain_py" ]; then
    if [ "${OWLETLY_VOICE_E2E_BRAIN:-}" = required ]; then
      echo "e2e.sh: $brain_py is missing (cd services/brain && make venv)" >&2
      return 1
    fi
    echo "e2e.sh: no owletly-brain venv ($brain_py): the brain-voice phase is skipped" >&2
    return 2
  fi
  (cd "$repo/services/brain" && OWLETLY_ENV=dev OWLETLY_BRAIN_HOST=0.0.0.0 OWLETLY_BRAIN_PORT="$brain_port" \
    OWLETLY_BRAIN_API_KEY="$(get OWLETLY_BRAIN_API_KEY)" OWLETLY_BRAIN_LLM_PROVIDER=none \
    OWLETLY_BRAIN_TTS_PROVIDER=simulator OWLETLY_BRAIN_STT_PROVIDER=simulator OWLETLY_BRAIN_LOG_LEVEL=WARNING \
    exec "$brain_py" -m owletly_brain >"$state/brain.log" 2>&1) &
  echo $! >"$state/brain.pid"
  local _
  for _ in $(seq 1 30); do
    if curl -fsS "http://127.0.0.1:$brain_port/healthz" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  cat "$state/brain.log" >&2
  echo "e2e.sh: owletly-brain did not start on :$brain_port" >&2
  return 1
}

brain_down() {
  [ -f "$state/brain.pid" ] && kill "$(cat "$state/brain.pid")" 2>/dev/null || true
  rm -f "$state/brain.pid"
}

# `go test` in a module; OWLETLY_VOICE_E2E_GO replaces the go command (a wrapper that takes go's arguments)
gotest() {
  local dir="$1"
  shift
  ${OWLETLY_VOICE_E2E_GO:-go} -C "$dir" test -count=1 -v "$@"
}

# the suites; "record" writes the recorded-call fixture from the plain-script call
suites() {
  local gw="$repo/services/telephony-gateway" core="$repo/services/core"
  (
    [ "${1:-}" = record ] && export OWLETLY_VOICE_E2E_RECORD_DIR="$gw/e2e/testdata/recorded-call"
    gotest "$gw" ./e2e/
  )
  gotest "$core" -run 'TestGatewayAdapterAgainstTheVoiceGateway' ./internal/integrations/telephony/
  gotest "$core" -run 'TestVoiceGatewayEndToEnd' ./internal/modules/shield/
  local rc=0
  brain_up || rc=$?
  [ "$rc" -eq 2 ] && return 0
  [ "$rc" -eq 0 ] || return "$rc"
  OWLETLY_VOICE_E2E_TTS=brain,espeak compose up -d --wait --wait-timeout 120 voice-gateway
  wait_ready
  (export OWLETLY_VOICE_E2E_BRAIN_TTS=1 && gotest "$gw" -run 'TestCallWithTheBrainVoice' ./e2e/)
}

down() {
  brain_down
  [ -f "$envf" ] && compose down --volumes --remove-orphans >/dev/null 2>&1 || true
  docker network rm "$project" >/dev/null 2>&1 || true
  rm -rf "$state"
}

case "${1:-run}" in
  up) up; print_env ;;
  env) print_env ;;
  down) down ;;
  run | record)
    # shellcheck disable=SC2154 # rc is assigned inside the trap
    trap 'rc=$?; [ "$rc" -eq 0 ] || { compose logs --tail 120 >&2; cat "$state/brain.log" >&2; } 2>/dev/null || true; down; exit "$rc"' EXIT
    up
    eval "$(print_env)"
    suites "${1:-run}"
    ;;
  *) sed -n '2,30p' "$0" >&2; exit 2 ;;
esac
