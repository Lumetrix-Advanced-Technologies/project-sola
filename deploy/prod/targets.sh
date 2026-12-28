# shellcheck shell=bash
# Where each public name of the deployment points (hosting-topology.md DEP-13; kb/runbooks/deploy.md §1.5, §1.10).
# Sourced by dns.sh, doctor.sh and smoke.sh, each of which defines get <KEY> (a line of the env file) first.
#
#   OWLETLY_DNS_<NAME>=server            this server (A and AAAA to its own addresses; the default)
#   OWLETLY_DNS_<NAME>=A:<ipv4>[,<ipv6>] another server, such as the web stack's (deploy/web/stack)
#   OWLETLY_DNS_<NAME>=CNAME:<target>    a static host or a CDN (Vercel, Cloudflare Pages, CloudFront…); at the apex
#                                        Spaceship flattens it into an ALIAS
#   OWLETLY_DNS_<NAME>=external          not this deployment's to list (its host gives the record)
#
# NAME: APEX (the domain itself) WWW APP OPS PAY API AUTH MON STATUS OPS_API (ops-api.). Unset: server, except a web
# app's name this edge does not serve (OWLETLY_EDGE_<APP>=off), which is external, and ops-api., which exists only with
# OWLETLY_EDGE_OPS_API=on. mail. and mta-sts. always point at this server (the mail slot, MX and PTR).
# OWLETLY_CAA_ISSUERS: the CAs allowed to issue certificates for the domain (space or comma separated; default
# letsencrypt.org, Caddy's). A CDN whose certificates come from another CA needs its CA added (Cloudflare: pki.goog,
# ssl.com; AWS CloudFront with ACM: amazon.com), or it cannot get one.
# shellcheck disable=SC2034 # read by the scripts that source this file
owletly_names=(APEX WWW APP OPS PAY API AUTH MON STATUS OPS_API)
label_of() { case "$1" in APEX) echo @ ;; OPS_API) echo ops-api ;; *) echo "${1,,}" ;; esac; }
app_of() { case "$1" in APEX|WWW) echo SITE ;; APP) echo CONSOLE ;; OPS) echo OPS ;; PAY) echo CHECKOUT ;; esac; }
# shellcheck disable=SC2154 # domain: the sourcing script's
host_of() { local l; l="$(label_of "$1")"; if [ "$l" = @ ]; then printf '%s' "$domain"; else printf '%s.%s' "$l" "$domain"; fi; }
target_of() { # NAME → server | A:<ipv4>[,<ipv6>] | CNAME:<target> | external | none
  local v app
  v="$(get "OWLETLY_DNS_$1" || true)"
  if [ -n "$v" ]; then printf '%s' "$v"; return 0; fi
  if [ "$1" = OPS_API ]; then if [ "$(get OWLETLY_EDGE_OPS_API)" = on ]; then echo server; else echo none; fi; return 0; fi
  app="$(app_of "$1")"
  if [ -n "$app" ] && [ "$(get "OWLETLY_EDGE_$app")" = off ]; then echo external; else echo server; fi
}
caa_issuers() { local v; v="$(get OWLETLY_CAA_ISSUERS || true)"; v="${v:-letsencrypt.org}"; sed -E 's/[ ,]+/\n/g' <<<"$v" | sed '/^$/d'; }
