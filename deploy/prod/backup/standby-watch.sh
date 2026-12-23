#!/bin/bash
# The primary's view of the warm standby (kb/runbooks/backups.md §7). The standby cannot reach this server's
# monitoring network and this server must not open a port for it, so the standby's `standby.sh refresh` leaves its
# report in the OFF-SITE restic repository both already share: a tiny snapshot tagged `standby` whose other tags carry
# the state (host=, behind=, lag=, version=, images=, recovery=). Every OWLETLY_STANDBY_WATCH_INTERVAL seconds
# (default 300) this watcher reads the newest one and pushes it as metrics:
#   owletly_standby_reported_timestamp_seconds   when the standby last reported (StandbyStale: 45 min)
#   owletly_standby_behind_segments              WAL segments between the archive's newest and the standby's replay
#   owletly_standby_replay_lag_seconds           now minus the last replayed transaction (idle hours make it grow)
#   owletly_standby_images_ready                 1 when the standby has this release's images pulled and verified
#   owletly_standby_in_recovery                  1 while it is a standby (0 after a promotion: it IS the primary)
#   owletly_standby_version_matches              1 when its OWLETLY_VERSION is this server's
# Once an hour it forgets all but the newest 8 reports (the nightly prune frees the space). Run by schedule.sh when
# OWLETLY_STANDBY=on; `standby-watch.sh --once` for a single pass (tests).
set -uo pipefail
# shellcheck source=lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
repo="${OWLETLY_BACKUP_REMOTE_REPO:-}"
[ -n "$repo" ] || die "OWLETLY_STANDBY=on needs the off-site repository (OWLETLY_BACKUP_REMOTE_REPO): the standby reports through it"
interval="${OWLETLY_STANDBY_WATCH_INTERVAL:-300}"
once=0; [ "${1:-}" = --once ] && once=1
last_forget=0

pass() {
  local json snap tag_line reported behind lag version images recovery
  json="$(restic -r "$repo" snapshots --tag standby --latest 1 --json 2>/dev/null)" || { log "could not read the standby's reports from $(redact "$repo")"; return 1; }
  snap="$(jq -c 'if type == "array" and length > 0 then last else empty end' <<<"$json" 2>/dev/null)"
  [ -n "$snap" ] || { log "no standby report in the repository yet (standby.sh refresh writes one every 15 minutes)"; return 1; }
  # restic prints the snapshot's time in this container's zone (Asia/Dhaka: "+06:00"), which jq's date functions
  # cannot read; GNU date can
  reported="$(date -d "$(jq -r '.time' <<<"$snap")" +%s 2>/dev/null)" || { log "unreadable time on the standby's report: $(jq -r '.time' <<<"$snap")"; return 1; }
  tag_line="$(jq -r '.tags | join(" ")' <<<"$snap")"
  tag() { tr ' ' '\n' <<<"$tag_line" | sed -n "s/^$1=//p" | head -n 1; }
  behind="$(tag behind)"; lag="$(tag lag)"; version="$(tag version)"; images="$(tag images)"; recovery="$(tag recovery)"
  printf 'owletly_standby_configured 1\nowletly_standby_reported_timestamp_seconds %s\nowletly_standby_behind_segments %s\nowletly_standby_replay_lag_seconds %s\nowletly_standby_images_ready %s\nowletly_standby_in_recovery %s\nowletly_standby_version_matches %s\n' \
    "$reported" "${behind:--1}" "${lag:--1}" "$([ "$images" = ok ] && echo 1 || echo 0)" "$([ "$recovery" = yes ] && echo 1 || echo 0)" \
    "$([ -n "$version" ] && [ "$version" = "${OWLETLY_VERSION:-}" ] && echo 1 || echo 0)" | push_metrics
  log "standby $(tag host): reported $(( $(date +%s) - reported ))s ago, ${behind:-?} segments behind (lag ${lag:-?}s), images ${images:-?} ($version), recovery ${recovery:-?}"
  # one group per standby host: restic's default grouping (host, paths AND tags) would put every report, whose
  # behind= and lag= tags differ, in a group of its own and keep them all
  if [ $(( $(date +%s) - last_forget )) -ge 3600 ]; then
    restic -r "$repo" forget --quiet --tag standby --group-by host --keep-last 8 >/dev/null 2>&1 && last_forget=$(date +%s)
  fi
}

while :; do
  pass || true
  [ "$once" = 1 ] && exit 0
  sleep "$interval"
done
