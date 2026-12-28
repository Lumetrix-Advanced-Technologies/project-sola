#!/usr/bin/env bash
# Validates the generated host configs with the real servers, each in its official docker image
# (kb/runbooks/web-hosting.md §3.1):
#
#   nginx.conf  → nginx -t                the server block as conf.d/default.conf; a throwaway self-signed
#                                         certificate is mounted at its ssl_certificate / ssl_certificate_key paths
#   Caddyfile   → caddy validate          adapts and provisions the site; `caddy fmt` must leave the file unchanged
#   envoy.yaml  → envoy --mode validate   the virtual host inside a minimal bootstrap (one listener, a static
#                                         cluster for every cluster its routes name)
#
#   deploy/web/validate.sh              # the reference configs, deploy/web/hosts/<app>/
#   deploy/web/validate.sh /tmp/edge    # what OWLETLY_EDGE_OUT=/tmp/edge wrote for a build (/tmp/edge/<app>/)
#
# With the four apps' site.caddy in the directory it also validates the web stack's edge (deploy/web/stack/Caddyfile,
# ADR-0034) with those bodies imported, as the remote layout (a server of its own: https, the console and ops behind the
# API server's gate, ops' API forwarded) and as the local one (behind the API's edge on one host: plain http on :8080).
#
# Needs docker and openssl. The images default to the ones below; OWLETLY_NGINX_IMAGE, OWLETLY_CADDY_IMAGE and
# OWLETLY_ENVOY_IMAGE override them (docker pulls a missing one). Containers run with --network none and read-only
# mounts and serve nothing. OWLETLY_VALIDATE_VERBOSE=1 prints every tool's full output. Exits 1 if any check fails.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="${1:-$here/hosts}"
NGINX_IMAGE="${OWLETLY_NGINX_IMAGE:-nginx:1.30-alpine}"
CADDY_IMAGE="${OWLETLY_CADDY_IMAGE:-caddy:2.11-alpine}"
ENVOY_IMAGE="${OWLETLY_ENVOY_IMAGE:-envoyproxy/envoy:v1.40-latest}"

die() { echo "validate.sh: $*" >&2; exit 2; }
command -v docker >/dev/null || die "docker is required"
command -v openssl >/dev/null || die "openssl is required (the throwaway certificate nginx -t loads)"
[ -d "$dir" ] || die "no such directory: $dir"
dir="$(cd "$dir" && pwd)"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj /CN=owletly-validate \
  -keyout "$work/key.pem" -out "$work/cert.pem" >/dev/null 2>&1 || die "openssl could not make a certificate"
chmod 644 "$work/key.pem" "$work/cert.pem"

failed=0
checked=0

# What the three print for a warning: they exit 0 on one, but a generated config should not need any.
WARNING='\[warn\]|"level":"warn|\[warning\]|not formatted'

# check LABEL COMMAND...: runs a validator; one line when it passes (its last line of output), all of it when not.
# A warning fails the check too.
check() {
  local label="$1" out status=0
  shift
  checked=$((checked + 1))
  out="$("$@" 2>&1)" || status=$?
  if [ "$status" -eq 0 ] && grep -qE "$WARNING" <<<"$out"; then status=warning; fi
  if [ "$status" = 0 ]; then
    printf 'ok    %s\n' "$label"
    if [ -n "${OWLETLY_VALIDATE_VERBOSE:-}" ]; then printf '%s\n' "$out" | sed 's/^/      /'; else printf '%s\n' "$out" | { grep -v '^\s*$' || true; } | tail -n 1 | sed 's/^/      /'; fi
  else
    printf 'FAIL  %s (exit %s)\n' "$label" "$status"
    printf '%s\n' "$out" | sed 's/^/      /'
    failed=1
  fi
}

nginx_t() { # app conf
  local mounts=(-v "$2:/etc/nginx/conf.d/default.conf:ro") path
  while read -r path; do mounts+=(-v "$work/cert.pem:$path:ro"); done < <(awk '$1 == "ssl_certificate" { sub(/;$/, "", $2); print $2 }' "$2")
  while read -r path; do mounts+=(-v "$work/key.pem:$path:ro"); done < <(awk '$1 == "ssl_certificate_key" { sub(/;$/, "", $2); print $2 }' "$2")
  check "$1/nginx.conf: nginx -t ($NGINX_IMAGE)" \
    docker run --rm --network none --entrypoint nginx "${mounts[@]}" "$NGINX_IMAGE" -t
}

caddy_validate() { # app Caddyfile
  check "$1/Caddyfile: caddy validate ($CADDY_IMAGE)" \
    docker run --rm --network none -v "$2:/etc/caddy/Caddyfile:ro" "$CADDY_IMAGE" \
    caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
  # caddy validate only warns about formatting; a generated file must be exactly what caddy fmt writes
  check "$1/Caddyfile: caddy fmt leaves it unchanged" \
    sh -c 'docker run --rm --network none -v "$1:/etc/caddy/Caddyfile:ro" "$2" caddy fmt /etc/caddy/Caddyfile | diff -u "$1" - && echo "formatted as caddy fmt writes it"' \
    _ "$2" "$CADDY_IMAGE"
}

envoy_validate() { # app envoy.yaml (a virtual host, a list item for route_config.virtual_hosts)
  local boot="$work/envoy-$1.yaml" cluster
  {
    cat <<'YAML'
# validate.sh: a minimal bootstrap around one generated virtual host
static_resources:
  listeners:
  - name: owletly_web
    address:
      socket_address: { address: 0.0.0.0, port_value: 10000 }
    filter_chains:
    - filters:
      - name: envoy.filters.network.http_connection_manager
        typed_config:
          "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
          stat_prefix: owletly_web
          http_filters:
          - name: envoy.filters.http.router
            typed_config:
              "@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
          route_config:
            name: owletly_web
            virtual_hosts:
YAML
    sed 's/^/            /' "$2"
    echo "  clusters:"
    for cluster in $({ grep -oE 'cluster: *"[^"]+"' "$2" || true; } | sed -E 's/.*"([^"]+)"/\1/' | sort -u); do
      cat <<YAML
  - name: "$cluster"
    type: STATIC
    load_assignment:
      cluster_name: "$cluster"
      endpoints:
      - lb_endpoints:
        - endpoint:
            address:
              socket_address: { address: 127.0.0.1, port_value: 8080 }
YAML
    done
  } >"$boot"
  chmod 644 "$boot"
  check "$1/envoy.yaml: envoy --mode validate ($ENVOY_IMAGE)" \
    docker run --rm --network none --entrypoint envoy -v "$boot:/etc/envoy/envoy.yaml:ro" "$ENVOY_IMAGE" \
    --mode validate -c /etc/envoy/envoy.yaml --log-level warn
}

for app_dir in "$dir"/*/; do
  app="$(basename "$app_dir")"
  if [ -f "$app_dir/nginx.conf" ]; then nginx_t "$app" "$app_dir/nginx.conf"; fi
  if [ -f "$app_dir/Caddyfile" ]; then caddy_validate "$app" "$app_dir/Caddyfile"; fi
  if [ -f "$app_dir/envoy.yaml" ]; then envoy_validate "$app" "$app_dir/envoy.yaml"; fi
done

# the web stack's edge with these app bodies, in both layouts (the variables web.sh derives)
stack="$here/stack/Caddyfile"
if [ -f "$stack" ] && [ -f "$dir/site/site.caddy" ] && [ -f "$dir/console/site.caddy" ] && [ -f "$dir/ops/site.caddy" ] && [ -f "$dir/checkout/site.caddy" ]; then
  # a release's host configs as activate.mjs leaves them: each app's site.caddy and the root.caddy that pins its files
  for app in site console ops checkout; do
    mkdir -p "$work/release/$app"
    cp "$dir/$app/site.caddy" "$work/release/$app/"
    printf '\troot * /srv/owletly/releases/validate/srv/%s\n' "$app" >"$work/release/$app/root.caddy"
  done
  chmod -R a+rX "$work/release"
  stack_validate() { # label VAR=value...
    local label="$1" kv envs=(); shift
    for kv in "$@"; do envs+=(-e "$kv"); done
    check "web stack/Caddyfile ($label): caddy validate ($CADDY_IMAGE)" \
      docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com "${envs[@]}" -v "$stack:/etc/caddy/Caddyfile:ro" \
      -v "$work/release:/srv/owletly/current/hosts:ro" "$CADDY_IMAGE" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
  }
  stack_validate "remote: every app, the gate, ops forwarded" OWLETLY_WEB_SITE=on OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on \
    OWLETLY_WEB_OPS_MODE=remote OWLETLY_WEB_CONSOLE_GATE=remote OWLETLY_WEB_GATE_URL=https://auth.owletly.com \
    OWLETLY_WEB_OPS_API_UPSTREAM=https://ops-api.owletly.com
  stack_validate "local: behind the API's edge on one host" OWLETLY_WEB_SITE=on OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on \
    OWLETLY_WEB_OPS_MODE=static OWLETLY_WEB_CONSOLE_GATE=off OWLETLY_WEB_SCHEME=http:// OWLETLY_WEB_PORT=:8080 \
    'OWLETLY_WEB_GLOBAL=auto_https off' OWLETLY_WEB_TRUSTED_PROXIES=private_ranges
  check "web stack/Caddyfile: caddy fmt leaves it unchanged" \
    sh -c 'docker run --rm --network none -v "$1:/etc/caddy/Caddyfile:ro" "$2" caddy fmt /etc/caddy/Caddyfile | diff -u "$1" - && echo "formatted as caddy fmt writes it"' \
    _ "$stack" "$CADDY_IMAGE"
fi

[ "$checked" -gt 0 ] || die "no nginx.conf, Caddyfile or envoy.yaml under $dir/<app>/"
if [ "$failed" -ne 0 ]; then
  echo "validate.sh: a host config failed its server's own check (see above)" >&2
  exit 1
fi
echo "validate.sh: $checked checks passed ($dir)"
