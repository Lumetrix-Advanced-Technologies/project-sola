#!/usr/bin/env bash
# The warm standby (kb/runbooks/backups.md §7-§9; beta E8): a small VPS at a SECOND provider that holds a replica of
# the database fed from the off-site archive (pgBackRest, replayed as the primary archives), the images of the
# running release pulled and verified, and the escrowed secret set — so that when the production server is lost,
# `standby.sh promote` makes this server the production server within the DNS TTL (300 s). Runs on the standby, in
# the same checkout layout as production (/opt/owletly), with the escrowed deploy/prod/.env plus this server's own
# OWLETLY_SERVER_NAME and, optionally, OWLETLY_STANDBY_HEARTBEAT_URL (its own dead man's switch).
#
#   standby.sh init [--delta]      pull and verify the release's images, restore the newest backup from the archive as
#                                  a standby (standby-restore in the backup image) and start it in recovery
#   standby.sh refresh             every 15 minutes (install-timer): follow the primary's release (pull and verify its
#                                  images), measure how far the replay is behind the archive, report to the primary
#                                  through the off-site repository, ping this server's dead man's switch
#   standby.sh status              the measurements alone: nothing pulled, changed or reported
#   standby.sh promote --confirm [--ipv4 IP]
#                                  the failover (backups.md §8), as root (sudo: it stops the systemd timer): stop the
#                                  timer, promote the database, restore Caddy's certificates and the gate's devices
#                                  from the newest snapshot, start the whole stack from the pre-pulled images, smoke
#                                  test, print the DNS records to change
#   standby.sh drill [--keep] [--ipv4 IP]
#                                  the rehearsed failover (backups.md §9), as root: catch up, promote WITHOUT archiving
#                                  (the real archive never sees the drill's timeline), start the stack WITHOUT a worker
#                                  and without alert channels (nothing of the restored outbox and queues is sent,
#                                  nobody is paged), smoke, record every timing, then back to a standby built afresh
#                                  from the archive with the env file exactly as escrowed (unless --keep). A failure
#                                  anywhere after the env file was overridden puts it back the same way
#   standby.sh install-timer       the systemd timer for refresh (*:0/15)
#
# Everything outside this file goes through the scripts beside it (compose.sh, smoke.sh, dns.sh, backup/pitr.sh) and
# docker, cosign, curl, systemctl, so deploy/prod/tests/run.sh drives it against fakes. Exit 0 when the command did
# what it says; refresh exits 1 when the report could not be written (systemd shows it; the timer runs again).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"
env_file="${OWLETLY_ENV_FILE:-$prod/.env}"
compose="$prod/compose.sh"
project="${OWLETLY_COMPOSE_PROJECT:-owletly}"
state="${OWLETLY_STANDBY_STATE_DIR:-$prod/.standby}"
# shellcheck source=../backup/pitr.sh
. "$prod/backup/pitr.sh" # wal_segment_name, wal_segment_number (pure bash)

log() { printf 'standby.sh: %s\n' "$*"; }
die() { printf 'standby.sh: %s\n' "$*" >&2; exit 1; }
# a missing key is an empty value, never a failed pipeline (set -e and pipefail: the optional settings)
get() { grep -E "^$1=" "$env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- || true; }
set_kv() { # key value: the env file keeps its mode and owner
  local tmp
  tmp="$(mktemp "$(dirname "$env_file")/.env.new.XXXXXX")"; chmod 600 "$tmp"
  grep -vE "^$1=" "$env_file" >"$tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$tmp"
  chown --reference="$env_file" "$tmp" 2>/dev/null || true
  mv "$tmp" "$env_file"
}
del_kv() { # key: the line goes (a drill's override of a key the escrowed set did not have)
  local tmp
  tmp="$(mktemp "$(dirname "$env_file")/.env.new.XXXXXX")"; chmod 600 "$tmp"
  grep -vE "^$1=" "$env_file" >"$tmp" || true
  chown --reference="$env_file" "$tmp" 2>/dev/null || true
  mv "$tmp" "$env_file"
}
now() { date +%s; }
pg_query() { "$compose" exec -T postgres psql -U postgres -d postgres -XAtc "$1" 2>/dev/null; }

# What a drill overrides in the env file for its promotion (backups.md §9), and puts back exactly afterwards. The
# drill's copy of production must never: archive onto the real archive's timeline (two primaries in one stanza corrupt
# the point-in-time history); ping production's dead man's switch; report as the standby or write a snapshot into
# production's off-site repository (its backup service would, at OWLETLY_BACKUP_AT); SEND what the restored outbox,
# notification queue, scheduled jobs and webhook deliveries hold — every sender runs in the worker role (outbox relay,
# job workers, event consumers, module starters), so the stack comes up with core-api in role api (HTTP only) and no
# core-worker; or page anyone from its own Alertmanager (no Telegram, no e-mail: the channels render empty). The
# escalation addresses (on-call.md §4) come off with the channels: Alertmanager's render.sh refuses a backup or
# sponsor address whose channel is blank, and a crash-looping Alertmanager is a failed `up --wait`, a failed drill.
drill_overrides=(OWLETLY_PITR=off OWLETLY_HEARTBEAT_URL= OWLETLY_STANDBY=off OWLETLY_BACKUP_REMOTE_REPO=
  OWLETLY_CORE_API_ROLE=api OWLETLY_CORE_WORKER_REPLICAS=0
  OWLETLY_ALERT_TELEGRAM_BOT_TOKEN= OWLETLY_ALERT_TELEGRAM_CHAT_ID= OWLETLY_ALERT_EMAIL_TO= OWLETLY_ALERT_SMTP_SMARTHOST=
  OWLETLY_ALERT_BACKUP_EMAIL_TO= OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID= OWLETLY_ALERT_SPONSOR_EMAIL_TO= OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID=)
declare -A drill_saved=() # key → "set:<value>" or "unset" (a key the escrowed set did not have is removed again)
drill_save() {
  local kv k
  for kv in "${drill_overrides[@]}"; do
    k="${kv%%=*}"
    if grep -qE "^$k=" "$env_file"; then drill_saved[$k]="set:$(get "$k")"; else drill_saved[$k]="unset"; fi
  done
}
drill_apply() { local kv; for kv in "${drill_overrides[@]}"; do set_kv "${kv%%=*}" "${kv#*=}"; done; }
drill_restore() {
  local k
  for k in "${!drill_saved[@]}"; do
    case "${drill_saved[$k]}" in unset) del_kv "$k" ;; set:*) set_kv "$k" "${drill_saved[$k]#set:}" ;; esac
  done
}
# The EXIT trap while a drill holds the env file (set -e: a die or a failed command anywhere after drill_apply lands
# here — a stack that does not come up, a smoke test that hangs, a failed init). The escrowed set goes back first,
# whatever else fails; then, unless the database is still a standby in recovery, the stack comes down and its volume
# goes: a promoted copy must never start again with the escrowed OWLETLY_PITR=on (it would archive its own timeline
# onto production's stanza), and `standby.sh init` builds a standby afresh from the archive.
drill_armed=0
drill_from_cmd_drill=0 # cmd_drill sets it around its promote call: only then does the EXIT trap outlive cmd_promote
drill_promoted=0 # set the moment pg_ctl promote is attempted: before it the standby is still a standby, whatever psql says
drill_abort() {
  local rc=$?
  [ "$drill_armed" = 1 ] || return 0
  drill_armed=0
  drill_restore
  start_refresh_timer
  measure
  if [ "$recovery" = yes ]; then
    log "drill ABORTED (exit $rc): the env file is back as escrowed and the refresh timer restarted; the database is still a standby in recovery"
  elif [ "$drill_promoted" != 1 ] && [ "$recovery" = down ]; then
    # the realistic pre-promotion failure: postgres did not come back up (or not yet) after the restart with archiving
    # off. It was never promoted, so it is still a standby and its volume is kept; a teardown here would cost a full
    # archive restore. Start it again by hand.
    log "drill ABORTED (exit $rc): the env file is back as escrowed and the refresh timer restarted; postgres was not reachable but was never promoted, so the standby and its volume are KEPT: start it again with \`$compose up -d postgres\` and check \`standby.sh status\`"
  else
    "$compose" down >/dev/null 2>&1 || true
    docker volume rm "${project}_pg_data" >/dev/null 2>&1 || true
    log "drill ABORTED (exit $rc): the env file is back as escrowed and the refresh timer restarted; the database here was no longer a standby ($recovery), so the stack is down and its volume dropped — run standby.sh init to be a standby again (backups.md §9)"
  fi
  own_state
}
trap drill_abort EXIT

# The refresh timer AND a refresh that is running right now: it would follow the primary's version and pull images
# mid-promotion. systemctl needs root (hence sudo in backups.md §8-§9): a stop that fails while the timer is active
# is refused, never shrugged off.
stop_refresh_timer() {
  systemctl stop owletly-standby-refresh.timer owletly-standby-refresh.service >/dev/null 2>&1 && return 0
  if systemctl is-active --quiet owletly-standby-refresh.timer 2>/dev/null; then
    die "could not stop owletly-standby-refresh.timer and it is active: run this as root (sudo deploy/prod/standby/standby.sh …), or a refresh rewrites OWLETLY_VERSION and pulls images mid-promotion"
  fi
  log "no active refresh timer to stop (standby.sh install-timer sets it up)"
}
start_refresh_timer() {
  systemctl start owletly-standby-refresh.timer >/dev/null 2>&1 && return 0
  if [ -e "${OWLETLY_STANDBY_SYSTEMD_DIR:-/etc/systemd/system}/owletly-standby-refresh.timer" ]; then
    log "WARNING: could not start owletly-standby-refresh.timer (sudo systemctl start owletly-standby-refresh.timer): until it runs, the primary sees this standby as stale"
  fi
}
# promote and drill run as root; the timer's refresh runs as the checkout's owner and appends to the same history
own_state() { [ "$(id -u)" != 0 ] || chown -R --reference="$prod" "$state" 2>/dev/null || true; }

require_env() {
  [ -f "$env_file" ] || die "$env_file does not exist: copy the escrowed secret set here first (backups.md §7)"
  [ "$(get OWLETLY_PITR)" = on ] || die "OWLETLY_PITR is not on in $env_file: a standby replays the archive (backups.md §6)"
  [ -n "$(get OWLETLY_DOMAIN)" ] || die "OWLETLY_DOMAIN missing in $env_file"
  name="$(get OWLETLY_SERVER_NAME)"; name="${name:-standby}"
  remote="$(get OWLETLY_BACKUP_REMOTE_REPO)"
  domain="$(get OWLETLY_DOMAIN)"
  mkdir -p "$state" 2>/dev/null || state="$(mktemp -d)"
  own_state
}

# ---- measurements ----
recovery=down lag=-1 behind=-1 archive_max=- replayed_segment=-
measure() {
  recovery=down lag=-1 behind=-1 archive_max=- replayed_segment=-
  local row rec lsn tli info
  row="$(pg_query "$(standby_state_query)")" || return 0
  IFS='|' read -r rec lag lsn tli <<<"$row"
  [ "$rec" = t ] && recovery=yes || recovery=no
  lag="${lag:--1}"
  # the archive's newest segment, asked of pgBackRest inside the database container (it has the settings and jq)
  info="$("$compose" exec -T postgres bash -c '. /usr/local/lib/owletly-backup/pitr.sh && pitr_env && pitr_info' 2>/dev/null || true)"
  read -r _ _ _ archive_max <<<"${info:-0 0 0 -}"
  archive_max="${archive_max:--}"
  if [ "$recovery" = yes ] && [ -n "$lsn" ] && [ -n "$tli" ] && [ "$archive_max" != - ]; then
    replayed_segment="$(wal_segment_name "$tli" "$lsn")" || replayed_segment=-
    if [ "$replayed_segment" != - ]; then
      behind=$(( $(wal_segment_number "$archive_max") - $(wal_segment_number "$replayed_segment") ))
      [ "$behind" -ge 0 ] || behind=0
    fi
  fi
}
healthy() { [ "$recovery" = yes ] && [ "$behind" -ge 0 ] && [ "$behind" -le 1 ] && [ "$images" = ok ]; }
summary() { printf 'standby %s: recovery %s, %s segments behind the archive (replay lag %ss, archive max %s), images %s (%s), primary %s' \
  "$name" "$recovery" "$behind" "$lag" "$archive_max" "$images" "$(get OWLETLY_VERSION)" "${primary:-not asked}"; }

# ---- the release's images: follow the primary, pull, verify like deploy.sh ----
images=unknown primary=
primary_version() { # the primary's running release from its public health endpoint (no secret needed); empty when down
  local body
  body="$(curl -fsS -m 10 "https://api.$domain/healthz" 2>/dev/null)" || return 0
  sed -n 's/.*"version":"\([^"]*\)".*/\1/p' <<<"$body" | head -n 1
}
verify_images() { # the same policy as deploy.sh: every image under the prefix carries the release workflow's signature
  [ "$(get OWLETLY_IMAGES)" = local ] && return 0
  [ "$(get OWLETLY_VERIFY_SIGNATURES)" = off ] && return 0
  command -v cosign >/dev/null 2>&1 || { log "cosign is not installed (provision.sh installs it)"; return 1; }
  local repo prefix img digests ref identity n=0
  repo="$(get OWLETLY_RELEASE_REPOSITORY)"
  [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { log "OWLETLY_RELEASE_REPOSITORY is not <owner>/<repository>"; return 1; }
  identity="^https://github\\.com/${repo//./\\.}/\\.github/workflows/release\\.yml@refs/tags/v"
  prefix="$(get OWLETLY_IMAGE_PREFIX)"
  while IFS= read -r img; do
    case "$img" in "$prefix"/*) ;; *) continue ;; esac
    digests="$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$img" 2>/dev/null || true)"
    ref="$(grep -m1 -F "${img%:*}@sha256:" <<<"$digests" || true)"
    [ -n "$ref" ] || { log "$img has no registry digest"; return 1; }
    cosign verify --certificate-identity-regexp "$identity" --certificate-oidc-issuer https://token.actions.githubusercontent.com "$ref" >/dev/null 2>&1 \
      || { log "$ref: no valid signature from $repo's release workflow"; return 1; }
    n=$((n + 1))
  done < <("$compose" config --images | sort -u)
  [ "$n" -gt 0 ]
}
refresh_images() { # sets images=ok|stale|bad and primary=<version>|unreachable
  local current wanted
  current="$(get OWLETLY_VERSION)"
  wanted="$(primary_version)"
  primary="${wanted:-unreachable}"
  if [ -n "$wanted" ] && [ "$wanted" != "$current" ] && [ "$(get OWLETLY_STANDBY_FOLLOW_VERSION)" != off ]; then
    [[ "$wanted" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || { log "the primary reports an odd version '$wanted': keeping $current"; wanted=""; }
    if [ -n "$wanted" ]; then log "the primary runs $wanted, this server had $current: following it"; set_kv OWLETLY_VERSION "$wanted"; fi
  fi
  images=ok
  if [ "$(get OWLETLY_IMAGES)" != local ] && ! "$compose" pull --quiet >/dev/null 2>&1; then images=stale; fi
  if [ "$images" = ok ] && ! verify_images; then
    images=bad
    if [ -n "$wanted" ] && [ "$wanted" != "$current" ]; then set_kv OWLETLY_VERSION "$current"; log "the images of $wanted did not verify: back to $current"; fi
  fi
}

# ---- the report to the primary (standby-watch.sh reads it) and this server's own dead man's switch ----
report() {
  [ -n "$remote" ] || { log "no OWLETLY_BACKUP_REMOTE_REPO: the primary cannot see this standby (StandbyStale will not know)"; return 0; }
  local tmp rc=0
  tmp="$(mktemp -d)"
  printf '{"host":"%s","at":"%s","recovery":"%s","behind":%s,"lag_seconds":%s,"archive_max":"%s","version":"%s","images":"%s","primary":"%s"}\n' \
    "$name" "$(date -u +%FT%TZ)" "$recovery" "$behind" "$lag" "$archive_max" "$(get OWLETLY_VERSION)" "$images" "${primary:-}" >"$tmp/status.json"
  "$compose" run --rm --no-deps -T -v "$tmp:/report:ro" backup restic -r "$remote" backup --quiet --host "owletly-standby-$name" \
    --tag standby --tag "host=$name" --tag "recovery=$recovery" --tag "behind=$behind" --tag "lag=$lag" \
    --tag "version=$(get OWLETLY_VERSION)" --tag "images=$images" /report/status.json >/dev/null 2>&1 || rc=1
  rm -rf "$tmp"
  [ "$rc" = 0 ] || log "could not write the report to the off-site repository (locked by a prune? it retries in 15 minutes)"
  return "$rc"
}
heartbeat() {
  local url; url="$(get OWLETLY_STANDBY_HEARTBEAT_URL)"
  [ -n "$url" ] || return 0
  if healthy; then curl -fsS -m 10 -o /dev/null --data-raw "$(summary)" "$url" >/dev/null 2>&1 || true
  else curl -fsS -m 10 -o /dev/null --data-raw "$(summary)" "$url/fail" >/dev/null 2>&1 || true; fi
}

wait_for() { # <yes|no> <seconds>: until recovery is that
  local want="$1" until=$(( $(now) + $2 ))
  while [ "$(now)" -lt "$until" ]; do
    measure
    [ "$recovery" = "$want" ] && return 0
    sleep "${OWLETLY_STANDBY_POLL:-5}"
  done
  return 1
}

# ---- commands ----
cmd_init() {
  local delta=""
  [ "${1:-}" = --delta ] && delta=--delta
  require_env
  if [ -n "$("$compose" ps -q postgres 2>/dev/null)" ]; then die "postgres is running here: compose.sh stop postgres first (a standby is built onto a stopped volume)"; fi
  local t0; t0=$(now)
  refresh_images
  [ "$images" = ok ] || die "the images of $(get OWLETLY_VERSION) are not pulled and verified ($images): a standby that cannot start the stack is no standby"
  log "images of $(get OWLETLY_VERSION) ready in $(( $(now) - t0 ))s; restoring the newest backup from the archive as a standby"
  t0=$(now)
  # shellcheck disable=SC2086 # $delta is one word or empty
  "$compose" run --rm --no-deps -T --entrypoint /usr/local/lib/owletly-backup/entrypoint.sh postgres standby-restore $delta \
    || die "standby-restore failed (the archive, the bucket key, RESTIC_PASSWORD: backups.md §7)"
  "$compose" up -d --no-build --pull never postgres >/dev/null
  wait_for yes "${OWLETLY_STANDBY_INIT_WAIT:-300}" || die "the database did not come up in recovery (compose.sh logs postgres)"
  log "standby restored and in recovery in $(( $(now) - t0 ))s: $(summary)"
  printf '%s\tinit\t%s\n' "$(date -u +%FT%TZ)" "$(summary)" >>"$state/history"
}

cmd_refresh() {
  require_env
  refresh_images
  measure
  local rc=0
  report || rc=1
  heartbeat
  log "$(summary)"
  printf '%s\trefresh\t%s\n' "$(date -u +%FT%TZ)" "$(summary)" >>"$state/history"
  return "$rc"
}

cmd_status() {
  require_env
  images="not checked"
  measure
  summary; echo
  [ "$recovery" = yes ]
}

# promote [--confirm] [--drill] [--ipv4 IP]
cmd_promote() {
  local confirm=0 drill=0 ipv4="" t0 t_promote t_files t_up t_smoke smoke=skipped
  while [ $# -gt 0 ]; do
    case "$1" in
      --confirm) confirm=1; shift ;;
      --drill) drill=1; shift ;;
      --ipv4) ipv4="$2"; shift 2 ;;
      *) die "promote: unknown option $1" ;;
    esac
  done
  require_env
  [ "$confirm" = 1 ] || die "promote makes THIS server the production server. First fence the old one (stop its stack or power it off at the provider: two primaries archiving into one repository corrupt the point-in-time history), then: standby.sh promote --confirm (backups.md §8)"
  measure
  [ "$recovery" = yes ] || die "the database here is not in recovery ($recovery): nothing to promote (standby.sh init builds a standby)"
  stop_refresh_timer
  t0=$(now)
  if [ "$drill" = 1 ]; then
    # the drill's settings (drill_overrides above); cmd_drill saved the escrowed values and puts them back afterwards,
    # the EXIT trap (drill_abort) when anything from here on fails
    [ "${#drill_saved[@]}" -gt 0 ] || drill_save
    drill_armed=1
    drill_apply
    "$compose" up -d --no-build --pull never --wait --wait-timeout 300 postgres >/dev/null || die "postgres did not restart with archiving off (compose.sh logs postgres)"
    wait_for yes 120 || die "postgres is not back in recovery after the restart"
  fi
  drill_promoted=1
  "$compose" exec -T postgres gosu postgres pg_ctl promote -D /var/lib/postgresql/data -w -t 120 >/dev/null || die "pg_ctl promote failed (compose.sh logs postgres)"
  wait_for no 180 || die "the database did not leave recovery"
  t_promote=$(( $(now) - t0 )); t0=$(now)
  log "promoted: the database is the primary now ($t_promote s)"
  # Caddy's certificates and ACME account and the gate's devices from the newest snapshot: the edge answers with valid
  # certificates the moment DNS arrives, and admins keep their TOTP devices
  if "$compose" run --rm --no-deps -T -e "OWLETLY_RESTORE_REPO=$remote" -v "${project}_caddy_data:/restore/caddy" -v "${project}_gate_data:/restore/gate" \
      backup restore-files >/dev/null 2>&1; then log "Caddy's certificates and the gate's devices restored from the newest snapshot"
  else log "WARNING: could not restore Caddy's certificates and the gate's devices (Caddy will request new certificates once DNS points here; gate users set up two-step again)"; fi
  t_files=$(( $(now) - t0 )); t0=$(now)
  "$compose" up -d --no-build --pull never --remove-orphans --wait --wait-timeout 300 >/dev/null || die "the stack did not come up healthy (compose.sh ps -a; compose.sh logs core-api)"
  t_up=$(( $(now) - t0 )); t0=$(now)
  if "$prod/smoke.sh" >"$state/smoke.log" 2>&1; then smoke=passed; else smoke=FAILED; fi
  t_smoke=$(( $(now) - t0 ))
  [ -n "$ipv4" ] || ipv4="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
  {
    echo "promote $(date -u +%FT%TZ) on $name$([ "$drill" = 1 ] && echo ' (DRILL: archiving off)')"
    echo "  promote database: ${t_promote}s   files restore: ${t_files}s   stack up: ${t_up}s   smoke: $smoke in ${t_smoke}s"
    echo "  release $(get OWLETLY_VERSION); DNS TTL 300 s: visitors reach this server within 5 minutes of the record change"
  } | tee -a "$state/history"
  [ "$smoke" = passed ] || log "WARNING: the smoke test failed ($state/smoke.log): decide before changing DNS"
  # a direct `promote --confirm --drill` (not driven by cmd_drill) ends here with the copy promoted on purpose: the EXIT
  # trap must not read a clean exit as an abort and drop the volume. cmd_drill re-arms nothing: it decides itself.
  [ "$drill_from_cmd_drill" = 1 ] || drill_armed=0
  if [ "$drill" = 0 ]; then
    echo
    echo "Now change DNS at Spaceship (deploy.md §1.5): every web host's A record to $ipv4 (the mail records stay with the mail server):"
    "$prod/dns.sh" --env-file "$env_file" --ipv4 "${ipv4:-<this server>}" --ttl 300 --no-mail 2>/dev/null || true
    echo "Then: deploy/prod/setup.sh watch (the heartbeat pings from here now), tell the team, open an incident (incident-response.md), and build a new standby (backups.md §8)."
  fi
  own_state
}

# drill [--keep] [--ipv4 IP]
cmd_drill() {
  local keep=0 ipv4=() t0 t_catch t_reinit
  while [ $# -gt 0 ]; do
    case "$1" in --keep) keep=1; shift ;; --ipv4) ipv4=(--ipv4 "$2"); shift 2 ;; *) die "drill: unknown option $1" ;; esac
  done
  require_env
  drill_save
  refresh_images
  [ "$images" = ok ] || die "the images are not ready ($images): a drill starts from a standby that could take over"
  t0=$(now)
  measure
  [ "$recovery" = yes ] || die "not in recovery ($recovery): standby.sh init first"
  log "catching up with the archive (behind $behind)"
  until [ "$behind" -ge 0 ] && [ "$behind" -le 1 ]; do
    [ $(( $(now) - t0 )) -lt "${OWLETLY_STANDBY_CATCHUP_WAIT:-1200}" ] || die "still $behind segments behind after 20 minutes: not drilling on a standby that is not current"
    sleep "${OWLETLY_STANDBY_POLL:-5}"; measure
  done
  t_catch=$(( $(now) - t0 ))
  echo "drill $(date -u +%FT%TZ) on $name: caught up in ${t_catch}s (behind $behind, archive max $archive_max)" | tee -a "$state/history"
  drill_from_cmd_drill=1
  cmd_promote --confirm --drill "${ipv4[@]}"
  if [ "$keep" = 1 ]; then
    drill_armed=0 # the promoted copy and the drill's env file stay on purpose
    log "kept promoted (--keep): compose.sh down, then standby.sh init, to be a standby again; until then the env file carries the drill's settings (${drill_overrides[*]}): restore them from the escrowed set first"
    return 0
  fi
  # back to a standby built afresh from the archive, with the escrowed settings exactly as they were (a failure in
  # here still lands in drill_abort: the env file is put back again, the stack down, init to be run by hand)
  t0=$(now)
  "$compose" down >/dev/null 2>&1 || true
  docker volume rm "${project}_pg_data" >/dev/null 2>&1 || true
  drill_restore
  cmd_init
  start_refresh_timer
  drill_armed=0
  own_state
  t_reinit=$(( $(now) - t0 ))
  echo "  back to a standby from the archive in ${t_reinit}s; whole drill $(( $(now) - t0 + t_catch ))s plus the promotion above" | tee -a "$state/history"
}

cmd_install_timer() {
  require_env
  local dir="${OWLETLY_STANDBY_SYSTEMD_DIR:-/etc/systemd/system}" user
  user="$(stat -c %U "$prod" 2>/dev/null || echo root)"
  mkdir -p "$dir"
  cat >"$dir/owletly-standby-refresh.service" <<EOF
[Unit]
Description=Owletly warm standby refresh (kb/runbooks/backups.md §7)
After=docker.service
Requires=docker.service

[Service]
Type=oneshot
User=$user
ExecStart=$here/standby.sh refresh
EOF
  cat >"$dir/owletly-standby-refresh.timer" <<EOF
[Unit]
Description=Owletly warm standby refresh every 15 minutes

[Timer]
OnCalendar=*:0/15
RandomizedDelaySec=60
Persistent=true

[Install]
WantedBy=timers.target
EOF
  systemctl daemon-reload
  systemctl enable --now owletly-standby-refresh.timer
  log "refresh runs every 15 minutes as $user (systemctl list-timers owletly-standby-refresh.timer; journalctl -u owletly-standby-refresh)"
}

cmd="${1:-}"; [ $# -gt 0 ] && shift
case "$cmd" in
  init) cmd_init "$@" ;;
  refresh) cmd_refresh "$@" ;;
  status) cmd_status "$@" ;;
  promote) cmd_promote "$@" ;;
  drill) cmd_drill "$@" ;;
  install-timer) cmd_install_timer "$@" ;;
  *) sed -n '2,25p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
