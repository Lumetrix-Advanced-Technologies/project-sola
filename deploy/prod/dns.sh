#!/usr/bin/env bash
# Every DNS record Owletly needs, ready to type into Spaceship's DNS panel (owletly.com is registered at Spaceship,
# D-1127), as a zone file for Cloudflare or any other DNS host, or as Spaceship's API payload; and --check verifies
# what the internet's DNS answers now. kb/runbooks/deploy.md §2.
#
#   deploy/prod/dns.sh                              the records for this server, as a table for Spaceship's panel
#   deploy/prod/dns.sh --format zone                the same as a BIND zone file (Cloudflare: DNS → Records → Import)
#   deploy/prod/dns.sh --format json                the same as Spaceship's API payload (PUT /v1/dns/records/<domain>)
#   deploy/prod/dns.sh --check [--web-only]         ask a public resolver (1.1.1.1) whether each record is there
#
#   options: --domain owletly.com (default: OWLETLY_DOMAIN of deploy/prod/.env)   --ipv4 IP (default: this server's)
#            --ipv6 IP|auto   --ttl 300   --no-mail   --dkim-file FILE | --from-container (the mail server's key)
#            --selector owl1   --dmarc-policy none|quarantine|reject   --mta-sts-mode testing|enforce
#            --mta-sts-id ID (the _mta-sts TXT id; default: the date the mail server's DKIM key was made, else today)
#            --resolver 1.1.1.1   --env-file PATH
#
# Spaceship (checked 2026-12-11 against its public API schema, docs.spaceship.dev): record types A, AAAA, ALIAS, CAA,
# CNAME, HTTPS, MX, NS, PTR, SRV, SVCB, TLSA, TXT; "Host" is the name without the domain and "@" is the domain itself;
# TTL 60-3600 seconds; a TXT value is one string of up to 65,535 characters (type it without quotes); CAA takes a flag
# (0 or 128), a tag (issue, issuewild, iodef) and a value; a CNAME at "@" becomes an ALIAS (CNAME flattening). By
# default every name is an A record to this one server. OWLETLY_DNS_<NAME> in the env file points a name elsewhere
# (another server's A, a static host's or a CDN's CNAME, or external: not listed) and OWLETLY_CAA_ISSUERS widens the
# CAA record to that host's CA (deploy/prod/targets.sh; hosting-topology.md DEP-13, kb/runbooks/deploy.md §1.10).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="$here/.env"
domain="" ipv4="" ipv6="" ttl=300 format=spaceship mail=1 dkim_file="" from_container=0 selector=owl1
policy=none sts_mode=testing sts_id="" check=0 web_only=0 resolver="${OWLETLY_DNS_RESOLVER:-1.1.1.1}"
DIG="${OWLETLY_DIG:-dig}"

while [ $# -gt 0 ]; do
  case "$1" in
    --domain) domain="$2"; shift 2 ;;
    --ipv4) ipv4="$2"; shift 2 ;;
    --ipv6) ipv6="$2"; shift 2 ;;
    --ttl) ttl="$2"; shift 2 ;;
    --format) format="$2"; shift 2 ;;
    --no-mail) mail=0; shift ;;
    --dkim-file) dkim_file="$2"; shift 2 ;;
    --from-container) from_container=1; shift ;;
    --selector) selector="$2"; shift 2 ;;
    --dmarc-policy) policy="$2"; shift 2 ;;
    --mta-sts-mode) sts_mode="$2"; shift 2 ;;
    --mta-sts-id) sts_id="$2"; shift 2 ;;
    --check) check=1; shift ;;
    --web-only) web_only=1; shift ;;
    --resolver) resolver="$2"; shift 2 ;;
    --env-file) env_file="$2"; shift 2 ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "dns.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

die() { echo "dns.sh: $*" >&2; exit 2; }
get() { grep -E "^$1=" "$env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- || true; }

[ -n "$domain" ] || domain="$(get OWLETLY_DOMAIN)"
[[ "$domain" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || die "--domain is missing or not a domain name"
# this server's own addresses: the source address of its default route (a VPS has its public address on its interface)
if [ -z "$ipv4" ]; then
  ipv4="$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1 || true)"
fi
[[ "$ipv4" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || die "--ipv4 is required (this server's public IPv4 address)"
if [ "$ipv6" = auto ]; then
  ipv6="$(ip -6 route get 2606:4700:4700::1111 2>/dev/null | sed -n 's/.* src \([0-9a-f:]*\).*/\1/p' | head -n 1 || true)"
  case "$ipv6" in fe80:*|fc*|fd*) ipv6="" ;; esac
fi
[ -z "$ipv6" ] || [[ "$ipv6" =~ ^[0-9a-fA-F:]+$ ]] || die "--ipv6 is not an IPv6 address"
[[ "$ttl" =~ ^[0-9]+$ ]] && [ "$ttl" -ge 60 ] && [ "$ttl" -le 3600 ] || die "--ttl must be 60-3600 seconds (Spaceship's range)"
case "$format" in spaceship|zone|json) ;; *) die "--format spaceship|zone|json" ;; esac
case "$policy" in none|quarantine|reject) ;; *) die "--dmarc-policy none|quarantine|reject" ;; esac
case "$sts_mode" in testing|enforce) ;; *) die "--mta-sts-mode testing|enforce" ;; esac
[[ "$selector" =~ ^[a-z0-9-]{1,63}$ ]] || die "bad --selector"

# The DKIM public key: OpenDKIM's <selector>.txt is `selector._domainkey IN TXT ( "v=DKIM1; ..." "p=..." )`
dkim="" dkim_stamp=""
if [ "$mail" = 1 ]; then
  txt=""
  if [ "$from_container" = 1 ]; then
    if [ -n "${MAIL_EXEC:-}" ]; then read -r -a mail_exec <<<"$MAIL_EXEC"; else mail_exec=("$here/compose.sh" --profile mail exec -T mail); fi
    txt="$("${mail_exec[@]}" sh -c "cat /tmp/docker-mailserver/opendkim/keys/$domain/$selector.txt 2>/dev/null" || true)"
    dkim_stamp="$("${mail_exec[@]}" sh -c "date -u -r /tmp/docker-mailserver/opendkim/keys/$domain/$selector.txt +%Y%m%d 2>/dev/null" || true)"
  elif [ -n "$dkim_file" ]; then
    txt="$(cat "$dkim_file")"
    dkim_stamp="$(date -u -r "$dkim_file" +%Y%m%d 2>/dev/null || true)"
  fi
  [ -n "$txt" ] && dkim="$(grep -o '"[^"]*"' <<<"$txt" | tr -d '"\n' | tr -s ' ' | sed 's/^ //; s/ $//')"
fi
# MTA-STS policy id: changes only when the policy does (a new mail server key is the usual reason)
[ -n "$sts_id" ] || sts_id="${dkim_stamp:-$(date -u +%Y%m%d)}01"
[[ "$sts_id" =~ ^[A-Za-z0-9]{1,32}$ ]] || die "--mta-sts-id must be 1-32 letters or digits"

# ── the records: type|host|value|extra (MX preference, or "flag tag" for CAA) ──
# shellcheck source=deploy/prod/targets.sh
. "$here/targets.sh"
records=()
# each public name where OWLETLY_DNS_<NAME> says (targets.sh): this server (the default), another server's address, a
# CNAME (an ALIAS at the apex), or nothing for a name another host lists — by default a web app this edge does not serve
# (OWLETLY_EDGE_<APP>=off, deploy.md §1.9): the host that serves it says what it points at
elsewhere=() cnames=0
for n in "${owletly_names[@]}"; do
  h="$(label_of "$n")" tgt="$(target_of "$n")"
  case "$tgt" in
    server) records+=("A|$h|$ipv4|"); [ -n "$ipv6" ] && records+=("AAAA|$h|$ipv6|") ;;
    A:*) a="${tgt#A:}"; records+=("A|$h|${a%%,*}|"); [[ "$a" != *,* ]] || records+=("AAAA|$h|${a#*,}|") ;;
    CNAME:*) cnames=1; t="${tgt#CNAME:}"; t="${t%.}"; if [ "$h" = @ ]; then records+=("ALIAS|$h|$t|"); else records+=("CNAME|$h|$t|"); fi ;;
    external) if [ -n "$(app_of "$n")" ] && [ -z "$(get "OWLETLY_DNS_$n")" ]; then elsewhere+=("$h|OWLETLY_EDGE_$(app_of "$n")=off"); else elsewhere+=("$h|OWLETLY_DNS_$n=external"); fi ;;
    none) ;;
  esac
done
for h in mail mta-sts; do
  records+=("A|$h|$ipv4|")
  [ -n "$ipv6" ] && records+=("AAAA|$h|$ipv6|")
done
# only these CAs may issue certificates for the domain (Let's Encrypt, Caddy's issuer, by default; OWLETLY_CAA_ISSUERS
# adds a CDN's), never a wildcard; misissue reports by mail
issuers=()
while IFS= read -r ca; do issuers+=("$ca"); records+=("CAA|@|$ca|0 issue"); done < <(caa_issuers)
records+=("CAA|@|;|0 issuewild" "CAA|@|mailto:security@$domain|0 iodef")
if [ "$mail" = 1 ]; then
  records+=(
    "MX|@|mail.$domain|10"
    "TXT|@|v=spf1 mx -all|"
    "TXT|mail|v=spf1 a -all|"
    "TXT|_dmarc|v=DMARC1; p=$policy; rua=mailto:dmarc@$domain; adkim=s; aspf=s; fo=1; pct=100|"
    "TXT|_mta-sts|v=STSv1; id=$sts_id|"
    "TXT|_smtp._tls|v=TLSRPTv1; rua=mailto:tls-reports@$domain|"
  )
  [ -n "$dkim" ] && records+=("TXT|$selector._domainkey|$dkim|")
fi

fqdn() { if [ "$1" = @ ]; then printf '%s' "$domain"; else printf '%s.%s' "$1" "$domain"; fi; }

print_spaceship() {
  local n=0 r type host value extra
  cat <<EOF
DNS records for $domain at Spaceship
  Spaceship → Domain list → $domain → Advanced DNS → DNS records → Custom records → "+ Add record", once per row.
  Host: the name without "$domain" ("@" is $domain itself). TXT values: type them exactly, WITHOUT quotes.
  TTL: $ttl seconds while you set up; raise every record to 3600 (Spaceship's maximum) after a quiet week.
  First delete any record Spaceship made for parking or forwarding ($domain or www pointing elsewhere, or MX records
  of an email service you do not use): two answers for one name split the traffic.

EOF
  row() { printf '%3s  %-5s  %-16s  %-50s  %s\n' "$@"; }
  row "#" Type Host Value TTL
  for r in "${records[@]}"; do
    IFS='|' read -r type host value extra <<<"$r"
    n=$((n + 1))
    case "$type" in
      MX) row "$n" "$type" "$host" "$value  (priority $extra)" "$ttl" ;;
      ALIAS) row "$n" "$type" "$host" "$value  (a CNAME at @, flattened)" "$ttl" ;;
      CAA) row "$n" "$type" "$host" "flag ${extra% *}, tag ${extra#* }, value $value" "$ttl" ;;
      *) if [ "${#value}" -gt 50 ]; then
           row "$n" "$type" "$host" "(the line below, all of it)" "$ttl"
           printf '       %s\n' "$value"
         else row "$n" "$type" "$host" "$value" "$ttl"; fi ;;
    esac
  done
  echo "  (CAA: only ${issuers[*]} may issue certificates (Let's Encrypt is Caddy's issuer; OWLETLY_CAA_ISSUERS adds others);"
  echo "  the value \";\" of issuewild means no wildcard certificate from anyone; iodef is where a CA reports a refused request.)"
  if [ "$cnames" = 1 ]; then
    echo "  (CNAME and ALIAS rows point a name at a static host or a CDN; Spaceship turns a CNAME at \"@\" into an ALIAS.)"
  fi
  echo
  if [ "$mail" = 1 ] && [ -z "$dkim" ]; then
    echo "  DKIM ($selector._domainkey) is not listed yet: the mail server makes its key in \`deploy/prod/setup.sh mail\`,"
    echo "  which prints this table again with it."
  fi
  if [ "$mail" = 1 ]; then
    echo "  Not at Spaceship: the reverse DNS (PTR) of $ipv4${ipv6:+ and $ipv6} → mail.$domain, set in the VPS provider's panel"
    echo "  (OVHcloud: Bare Metal Cloud → VPS → your server → IP → Modify the reverse DNS)."
  fi
  print_elsewhere "  "
  echo "  Check from anywhere: deploy/prod/dns.sh --check (or deploy/prod/doctor.sh on the server)."
}

# the names of the apps hosted elsewhere, and what the CAA records above mean for them
print_elsewhere() { # prefix
  local e h app
  [ "${#elsewhere[@]}" -gt 0 ] || return 0
  for e in "${elsewhere[@]}"; do
    h="${e%|*}" why="${e#*|}"
    echo "${1}Not listed: $(fqdn "$h") ($why): add the record its static host or CDN gives you."
  done
  echo "${1}The CAA records cover those names too: a host whose CA is not ${issuers[*]} needs its CA added (OWLETLY_CAA_ISSUERS)."
}

print_zone() {
  local r type host value extra
  chunk() { local s="$1" out=""; while [ -n "$s" ]; do out+="\"${s:0:250}\" "; s="${s:250}"; done; printf '%s' "${out% }"; }
  echo "; Owletly records for $domain (deploy/prod/dns.sh, $(date -u +%Y-%m-%dT%H:%MZ)). Cloudflare: DNS → Records →"
  echo "; Import and Export → import this file, then set every record to \"DNS only\" (grey cloud)."
  print_elsewhere "; "
  echo "\$ORIGIN $domain."
  echo "\$TTL $ttl"
  for r in "${records[@]}"; do
    IFS='|' read -r type host value extra <<<"$r"
    case "$type" in
      A|AAAA) printf '%-24s IN %-5s %s\n' "$host" "$type" "$value" ;;
      # a CNAME at the apex is not standard DNS; Cloudflare imports it and flattens it
      CNAME|ALIAS) printf '%-24s IN %-5s %s.\n' "$host" CNAME "$value" ;;
      MX) printf '%-24s IN %-5s %s %s.\n' "$host" "$type" "$extra" "$value" ;;
      CAA) printf '%-24s IN %-5s %s "%s"\n' "$host" "$type" "$extra" "$value" ;;
      TXT) printf '%-24s IN %-5s %s\n' "$host" "$type" "$(chunk "$value")" ;;
    esac
  done
}

print_json() {
  local r type host value extra first=1
  json_str() { python3 -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$1"; }
  printf '{"force": true, "items": ['
  for r in "${records[@]}"; do
    IFS='|' read -r type host value extra <<<"$r"
    [ "$first" = 1 ] || printf ','
    first=0
    case "$type" in
      A|AAAA) printf '\n  {"type": "%s", "name": "%s", "address": "%s", "ttl": %s}' "$type" "$host" "$value" "$ttl" ;;
      CNAME) printf '\n  {"type": "CNAME", "name": "%s", "cname": "%s", "ttl": %s}' "$host" "$value" "$ttl" ;;
      ALIAS) printf '\n  {"type": "ALIAS", "name": "%s", "aliasName": "%s", "ttl": %s}' "$host" "$value" "$ttl" ;;
      MX) printf '\n  {"type": "MX", "name": "%s", "exchange": "%s", "preference": %s, "ttl": %s}' "$host" "$value" "$extra" "$ttl" ;;
      CAA) printf '\n  {"type": "CAA", "name": "%s", "flag": %s, "tag": "%s", "value": %s, "ttl": %s}' "$host" "${extra% *}" "${extra#* }" "$(json_str "$value")" "$ttl" ;;
      TXT) printf '\n  {"type": "TXT", "name": "%s", "value": %s, "ttl": %s}' "$host" "$(json_str "$value")" "$ttl" ;;
    esac
  done
  printf '\n]}\n'
}

run_check() {
  command -v "${DIG%% *}" >/dev/null 2>&1 || { echo "dns.sh: --check needs dig (apt install dnsutils)" >&2; exit 2; }
  local r type host value extra name got norm marker others ok=0 bad=0
  # the answers on one line, quotes kept (CAA values) or dropped (TXT: dig splits long strings into quoted chunks)
  q() { $DIG +short +time=3 +tries=2 "@$resolver" "$2" "$1" 2>/dev/null | tr '\n' ' ' | sed 's/ *$//' || true; }
  verdict() { # good? what fix
    if [ "$1" = 1 ]; then ok=$((ok + 1)); printf 'ok    %s\n' "$2"
    else bad=$((bad + 1)); printf 'MISS  %s\n      fix: %s\n' "$2" "$3"; fi
  }
  echo "== DNS of $domain as $resolver answers it (a record added minutes ago can take up to its TTL to show)"
  local e
  for e in "${elsewhere[@]}"; do printf 'skip  %s: %s, served by another host\n' "$(fqdn "${e%|*}")" "${e#*|}"; done
  for r in "${records[@]}"; do
    IFS='|' read -r type host value extra <<<"$r"
    if [ "$web_only" = 1 ]; then case "$type" in A|AAAA|CNAME|ALIAS) ;; *) continue ;; esac; fi
    name="$(fqdn "$host")"
    got="$(q "$name" "$type")"
    case "$type" in
      A|AAAA)
        others="$(tr ' ' '\n' <<<"$got" | grep -vxF -e "$value" -e '' | tr '\n' ' ' | sed 's/ *$//' || true)"
        if [ -n "$others" ]; then
          verdict 0 "$type $name → $got (want only $value)" "at Spaceship delete the other $type record(s) of Host \"$host\" ($others): two answers split the traffic"
        elif [ "$got" = "$value" ]; then verdict 1 "$type $name → $value" ""
        else verdict 0 "$type $name → nothing (want $value)" "add at Spaceship: $type  Host \"$host\"  Value $value"; fi ;;
      CNAME)
        if [ "$(tr '[:upper:]' '[:lower:]' <<<"${got%.}")" = "$value" ]; then verdict 1 "CNAME $name → $value" ""
        else verdict 0 "CNAME $name → ${got:-nothing} (want $value)" "add at Spaceship: CNAME  Host \"$host\"  Value $value (and delete its A and AAAA records)"; fi ;;
      ALIAS)
        # a flattened CNAME answers with the target's addresses: any A answer is the ALIAS working
        got="$(q "$name" A)"
        if [ -n "$got" ]; then verdict 1 "ALIAS $name → $value (answers $got)" ""
        else verdict 0 "ALIAS $name → nothing (want $value)" "add at Spaceship: ALIAS  Host \"@\"  Value $value (and delete its A and AAAA records)"; fi ;;
      MX)
        if grep -qiE "(^| )$extra mail\\.${domain//./\\.}\\.?( |$)" <<<"$got"; then verdict 1 "MX $name → $extra mail.$domain" ""
        else verdict 0 "MX $name → ${got:-nothing} (want $extra mail.$domain)" "add at Spaceship: MX  Host \"@\"  Value mail.$domain  priority $extra (and delete other MX records)"; fi ;;
      CAA)
        if grep -qF "${extra#* } \"$value\"" <<<"$got"; then verdict 1 "CAA $name ${extra#* } \"$value\"" ""
        else verdict 0 "CAA $name ${extra#* } \"$value\": missing" "add at Spaceship: CAA  Host \"@\"  flag ${extra% *}  tag ${extra#* }  value $value"; fi ;;
      TXT)
        norm="$(tr -d '" ' <<<"$got")"
        case "$value" in
          v=spf1*) marker="$(tr -d ' ' <<<"$value")" ;;          # SPF: exactly ours (one SPF record per name)
          v=DKIM1*) marker="p=${value##*p=}"; marker="${marker:0:60}" ;; # DKIM: our public key
          *) marker="$(tr -d ' ' <<<"${value%%;*}")" ;;            # DMARC, MTA-STS, TLS-RPT: the record exists
        esac
        if [ -n "$norm" ] && grep -qF -- "$marker" <<<"$norm"; then verdict 1 "TXT $name (${marker:0:24}…)" ""
        else verdict 0 "TXT $name → ${got:-nothing}" "add at Spaceship: TXT  Host \"$host\"  Value $value"; fi ;;
    esac
  done
  if [ "$mail" = 1 ] && [ "$web_only" = 0 ]; then
    [ -n "$dkim" ] || printf 'WARN  DKIM %s._domainkey.%s not checked: the mail server has no key yet\n      fix: deploy/prod/setup.sh mail\n' "$selector" "$domain"
    got="$($DIG +short +time=3 +tries=2 "@$resolver" -x "$ipv4" 2>/dev/null | tr '\n' ' ' || true)"
    if grep -qiE "(^| )mail\\.${domain//./\\.}\\.?( |$)" <<<"$got"; then verdict 1 "PTR $ipv4 → mail.$domain" ""
    else verdict 0 "PTR $ipv4 → ${got:-nothing} (want mail.$domain)" "set the reverse DNS of $ipv4 to mail.$domain in the VPS provider's panel (not at Spaceship)"; fi
  fi
  echo "$ok ok, $bad missing"
  [ "$bad" = 0 ]
}

if [ "$check" = 1 ]; then run_check; exit $?; fi
case "$format" in
  spaceship) print_spaceship ;;
  zone) print_zone ;;
  json) print_json ;;
esac
