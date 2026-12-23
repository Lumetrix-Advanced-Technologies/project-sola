#!/usr/bin/env bash
# The human notice on the public status page, status.<domain> (beta E12; kb/runbooks/on-call.md §5): the person on duty
# writes it at the start of an incident and for planned work, in the words of the incident template of
# kb/runbooks/incident-response.md §6, and clears it at resolution. Caddy renders it on the page from its data volume
# (/data/status/notice.html, deploy/prod/status/site.caddy); no deploy, no restart.
#
#   deploy/prod/status/notice.sh set "<title>" "<text>"     publish (plain text; HTML is escaped; the time is added)
#   deploy/prod/status/notice.sh show                       the current notice, or "no notice"
#   deploy/prod/status/notice.sh clear                      remove it
#
# OWLETLY_ENV_FILE and OWLETLY_COMPOSE_PROJECT pick the stack (a rehearsal), as for compose.sh.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
compose="$here/../compose.sh"
file=/data/status/notice.html

esc() { # text → HTML-escaped (the page's CSP has no script, but a notice is never allowed to be markup)
  printf '%s' "$1" | sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g; s/"/\&quot;/g'
}

case "${1:-}" in
  set)
    [ $# -ge 3 ] && [ -n "$2" ] && [ -n "$3" ] || { echo "notice.sh: set \"<title>\" \"<text>\"" >&2; exit 2; }
    when="$(TZ=Asia/Dhaka date '+%Y-%m-%d %H:%M %Z')"
    body="$(printf '<h2>%s</h2>\n<p>%s</p>\n<p><time>%s</time> <span class="by">· the Owletly team</span></p>\n' "$(esc "$2")" "$(esc "$3")" "$(esc "$when")")"
    printf '%s' "$body" | "$compose" exec -T caddy sh -c "mkdir -p /data/status && cat >$file.tmp && mv $file.tmp $file"
    echo "notice.sh: published at $when: $2" ;;
  show)
    "$compose" exec -T caddy sh -c "cat $file 2>/dev/null || echo 'no notice'" ;;
  clear)
    "$compose" exec -T caddy sh -c "rm -f $file"
    echo "notice.sh: cleared" ;;
  *) sed -n '2,12p' "$0"; exit 2 ;;
esac
