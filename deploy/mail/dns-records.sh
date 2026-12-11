#!/usr/bin/env bash
# The DNS checklist for Owletly's own mail (kb/runbooks/email-and-sms.md §3): prints the records to publish, in zone-file
# form, and with --check verifies what DNS answers now (needs `dig`). deploy/prod/dns.sh prints these AND the web and
# CAA records as rows for Spaceship's panel (where owletly.com's DNS is, D-1127); this script stays for the mail alone.
#
#   deploy/mail/dns-records.sh --domain owletly.com --ipv4 203.0.113.7 [--ipv6 2001:db8::7]
#                              [--dkim-file owl1.txt | --from-container] [--selector owl1] [--dmarc-policy none]
#                              [--mta-sts-mode testing] [--check]
#
# Gmail and Yahoo require SPF, DKIM and DMARC aligned with the From domain, a reverse DNS (PTR) that matches the
# server's name, and TLS. The PTR is set in the VPS provider's panel, not in the zone.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
domain="" ipv4="" ipv6="" dkim_file="" from_container=0 selector=owl1 policy=none sts_mode=testing check=0
while [ $# -gt 0 ]; do
  case "$1" in
    --domain) domain="$2"; shift 2 ;;
    --ipv4) ipv4="$2"; shift 2 ;;
    --ipv6) ipv6="$2"; shift 2 ;;
    --dkim-file) dkim_file="$2"; shift 2 ;;
    --from-container) from_container=1; shift ;;
    --selector) selector="$2"; shift 2 ;;
    --dmarc-policy) policy="$2"; shift 2 ;;
    --mta-sts-mode) sts_mode="$2"; shift 2 ;;
    --check) check=1; shift ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "dns-records.sh: unknown argument $1" >&2; exit 2 ;;
  esac
done
[[ "$domain" =~ ^[a-z0-9.-]+\.[a-z]{2,}$ ]] || { echo "dns-records.sh: --domain is required" >&2; exit 2; }
[[ "$ipv4" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { echo "dns-records.sh: --ipv4 is required" >&2; exit 2; }
case "$policy" in none|quarantine|reject) ;; *) echo "dns-records.sh: --dmarc-policy none|quarantine|reject" >&2; exit 2 ;; esac
case "$sts_mode" in testing|enforce) ;; *) echo "dns-records.sh: --mta-sts-mode testing|enforce" >&2; exit 2 ;; esac

# the DKIM public key: OpenDKIM's <selector>.txt is "selector._domainkey IN TXT ( "v=DKIM1; ..." "p=..." )"
dkim=""
if [ "$from_container" = 1 ]; then
  if [ -n "${MAIL_EXEC:-}" ]; then read -r -a mail_exec <<<"$MAIL_EXEC"; else mail_exec=("$here/../prod/compose.sh" --profile mail exec -T mail); fi
  txt="$("${mail_exec[@]}" sh -c \
    "cat /tmp/docker-mailserver/opendkim/keys/$domain/$selector.txt 2>/dev/null || cat /tmp/docker-mailserver/opendkim/$selector.txt")"
elif [ -n "$dkim_file" ]; then
  txt="$(cat "$dkim_file")"
else
  txt=""
fi
if [ -n "$txt" ]; then
  dkim="$(grep -o '"[^"]*"' <<<"$txt" | tr -d '"\n' | tr -s ' ')"
fi
[ -n "$dkim" ] || dkim="v=DKIM1; k=rsa; p=<run deploy/mail/setup.sh, then --from-container>"

sts_id="$(date -u +%Y%m%d)01"
# TXT values longer than 255 bytes are split in quoted chunks (one record)
chunk() { local s="$1" out=""; while [ -n "$s" ]; do out+="\"${s:0:250}\" "; s="${s:250}"; done; printf '%s' "${out% }"; }

cat <<EOF
; Owletly mail records for $domain (generated $(date -u +%Y-%m-%dT%H:%MZ)); TTL 3600 unless your DNS host decides
\$ORIGIN $domain.
@                       IN MX    10 mail.$domain.
mail                    IN A     $ipv4
EOF
[ -n "$ipv6" ] && echo "mail                    IN AAAA  $ipv6"
cat <<EOF
@                       IN TXT   "v=spf1 mx -all"
mail                    IN TXT   "v=spf1 a -all"
$selector._domainkey    IN TXT   $(chunk "$dkim")
_dmarc                  IN TXT   "v=DMARC1; p=$policy; rua=mailto:dmarc@$domain; adkim=s; aspf=s; fo=1; pct=100"
_mta-sts                IN TXT   "v=STSv1; id=$sts_id"
mta-sts                 IN A     $ipv4
_smtp._tls              IN TXT   "v=TLSRPTv1; rua=mailto:tls-reports@$domain"
; reverse DNS (set in the VPS provider's panel, not in this zone):
;   $ipv4 → mail.$domain.
EOF
[ -n "$ipv6" ] && echo ";   $ipv6 → mail.$domain."
cat <<EOF
; MTA-STS policy, served by Caddy at https://mta-sts.$domain/.well-known/mta-sts.txt (deploy/mail/mta-sts.caddy):
;   version: STSv1 / mode: $sts_mode / mx: mail.$domain / max_age: 86400
; DMARC: start with p=none, read the reports at dmarc@ for 2-4 clean weeks, then p=quarantine (runbook §3).
EOF

if [ "$check" = 1 ]; then
  command -v dig >/dev/null || { echo "dns-records.sh: --check needs dig (dnsutils)" >&2; exit 1; }
  ok=0 bad=0
  expect() { # name type pattern
    local got; got="$(dig +short "$2" "$1" | tr -d '"' | tr '\n' ' ')"
    if grep -qiE -- "$3" <<<"$got"; then ok=$((ok + 1)); printf 'ok    %-6s %s\n' "$2" "$1"
    else bad=$((bad + 1)); printf 'MISS  %-6s %s (got: %s)\n' "$2" "$1" "${got:-nothing}"; fi
  }
  expect "$domain" MX "mail\\.$domain\\.?"
  expect "mail.$domain" A "^$ipv4( |$)"
  expect "$domain" TXT "v=spf1"
  expect "$selector._domainkey.$domain" TXT "v=DKIM1"
  expect "_dmarc.$domain" TXT "v=DMARC1"
  expect "_mta-sts.$domain" TXT "v=STSv1"
  expect "_smtp._tls.$domain" TXT "v=TLSRPTv1"
  expect "$(awk -F. '{print $4"."$3"."$2"."$1".in-addr.arpa"}' <<<"$ipv4")" PTR "mail\\.$domain\\.?"
  echo "$ok ok, $bad missing"
  [ "$bad" = 0 ]
fi
