# syntax=docker/dockerfile:1.7
# owletly-web: Caddy, the edge of the single server (TLS, routing, the sign-in gate, the generated security headers),
# with the three static apps and the owletly.com site (apps/site: landing and legal pages) baked in (kb/runbooks/deploy.md §2).
#
# The build context is the REPOSITORY ROOT; deploy/prod/web.Dockerfile.dockerignore keeps it small:
#
#   docker build -f deploy/prod/web.Dockerfile --build-arg OWLETLY_DOMAIN=owletly.com -t owletly-web .
#
# The apps are built for ONE domain: the console calls the API at https://api.<domain> (cross-origin, so connect's
# consent cookie lands on the API origin, connect.md §10); ops and checkout call their own origin, which Caddy routes to
# owletly-core. OWLETLY_ORIGIN_PORT (":18443") is for a local rehearsal only. OWLETLY_WEB_META=off (the default here)
# leaves Meta's script out of the console's policy: the alpha runs the simulator (founders NEW-15); a live build with
# approved Meta connect passes on.
#
# Each app's build writes its Caddy site body (site.caddy, generated from deploy/web/headers.ts, the one source of truth
# for the headers) into /etc/caddy/apps/<app>/; deploy/prod/caddy/Caddyfile imports them. Each app's site block is
# optional at run time (OWLETLY_EDGE_SITE, _CONSOLE, _OPS, _CHECKOUT; deploy.md §1.9), so the same image runs as the
# API-only or admin edge of a split deployment, the apps then served from the release's owletly-web-<app> artefacts
# (release.yml, kb/runbooks/web-hosting.md §3.3): deploy/web/release.sh copies them out of this image, so a CDN
# serves the same bytes as this edge. The builds also get the site's, the console's and the checkout's URLs
# (VITE_OWLETLY_SITE_URL, _CONSOLE_URL, _CHECKOUT_URL: the cross-app links, each app's owletly-config.json).
# deploy/web/configure.mjs can point a copy of these dists at another API without a rebuild.
#
# The Caddy binary is Caddy plus caddy-ratelimit (the `edge` stage, xcaddy): the Caddyfile's `rate_limit` on sign-in,
# sign-up, password recovery and checkout submit (beta E5, kb/architecture/security.md §2.1). Chosen over CrowdSec
# because it is in-process (no agent, LAPI or bouncer container on the 8 GB server), configured in the Caddyfile next to
# the routes it protects, and answers 429 with Retry-After from the edge like core does. The module is pinned by version
# (CADDY_RATELIMIT_VERSION); `caddy list-modules` in the final stage proves it is in. deploy/prod/tests/run.sh builds
# this stage alone (--target edge) to check the Caddyfile with the same binary.
#
# owletly.com/pricing is built from the COMMITTED snapshot apps/site/src/pricing/catalog.snapshot.json, never from a live
# API: OWLETLY_PRICING_API is unset here on purpose (the build is reproducible, and ops → Pricing compares production's
# catalogue with the snapshot this same image carries). A stale snapshot is stopped before this image is built: the
# release workflow's `pricing` job runs `npm run pricing:check -w @owletly/site` against production and `images` needs
# it (.github/workflows/release.yml; kb/runbooks/web-hosting.md, "pricing snapshot refresh"). To publish new prices,
# refresh the snapshot (`OWLETLY_PRICING_API=https://api.<domain> npm run pricing:snapshot -w @owletly/site`), commit it
# and release.
# Base images: exact versions pinned by digest, checked and bumped by deploy/prod/images.sh like every other image
# (they were the floating tags 24 and 2.11, which move under a release: phase 5 follow-up, 2026-12-26).
ARG CADDY_RATELIMIT_VERSION=v0.1.0

# Caddy with the rate-limit module (github.com/mholt/caddy-ratelimit; the stock image refuses `rate_limit`)
FROM caddy:2.11.9-builder-alpine@sha256:9b3b78b3c3217d80a9c3b1ed0bef225f88a08b13b6ab49d2acb9c25236ce2d8b AS edge
ARG CADDY_RATELIMIT_VERSION
RUN xcaddy build --with github.com/mholt/caddy-ratelimit@${CADDY_RATELIMIT_VERSION} --output /usr/bin/caddy \
    && /usr/bin/caddy list-modules | grep -qx 'http.handlers.rate_limit'

FROM node:24.23.0-alpine@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54 AS build
WORKDIR /src
COPY package.json package-lock.json tsconfig.base.json ./
COPY apps/console/package.json apps/console/
COPY apps/ops/package.json apps/ops/
COPY apps/checkout/package.json apps/checkout/
COPY apps/site/package.json apps/site/
COPY packages/ui/package.json packages/ui/
COPY packages/sdk/package.json packages/sdk/
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY packages packages
COPY apps apps
COPY deploy/web deploy/web
# apps/site renders the legal pages from the drafts at build time (each page says "Draft for review" and is noindex
# while its draft's status line says Draft)
COPY kb/legal/drafts kb/legal/drafts
# the one legal entity behind the brand: apps/site imports it (alpha plan CF-02); the dockerignore lets it through
COPY brand/legal-entity.json brand/
ARG OWLETLY_DOMAIN=owletly.com
ARG OWLETLY_ORIGIN_PORT=
ARG OWLETLY_WEB_META=off
# the release (a tag): the console's and ops' feedback reports name it (VITE_OWLETLY_BUILD; 'dev' for a local build)
ARG VERSION=dev
ENV OWLETLY_EDGE_OUT=/edge OWLETLY_WEB_META=${OWLETLY_WEB_META} VITE_OWLETLY_BUILD=${VERSION}
RUN case "$OWLETLY_DOMAIN" in *[!a-z0-9.-]*|"") echo "bad OWLETLY_DOMAIN: $OWLETLY_DOMAIN" >&2; exit 1;; esac \
    && case "$OWLETLY_ORIGIN_PORT" in ""|:[0-9]*) ;; *) echo "bad OWLETLY_ORIGIN_PORT: $OWLETLY_ORIGIN_PORT" >&2; exit 1;; esac \
    && export VITE_OWLETLY_SITE_URL="https://${OWLETLY_DOMAIN}${OWLETLY_ORIGIN_PORT}" \
              VITE_OWLETLY_CONSOLE_URL="https://app.${OWLETLY_DOMAIN}${OWLETLY_ORIGIN_PORT}" \
              VITE_OWLETLY_CHECKOUT_URL="https://pay.${OWLETLY_DOMAIN}${OWLETLY_ORIGIN_PORT}" \
    && VITE_OWLETLY_API_URL="https://api.${OWLETLY_DOMAIN}${OWLETLY_ORIGIN_PORT}" OWLETLY_EDGE_DOMAIN="app.${OWLETLY_DOMAIN}" \
       npm run build -w @owletly/console \
    && VITE_OWLETLY_API_URL= OWLETLY_EDGE_DOMAIN="ops.${OWLETLY_DOMAIN}" npm run build -w @owletly/ops \
    && VITE_OWLETLY_API_URL= OWLETLY_EDGE_DOMAIN="pay.${OWLETLY_DOMAIN}" npm run build -w @owletly/checkout \
    && OWLETLY_PRICING_API= OWLETLY_EDGE_DOMAIN="${OWLETLY_DOMAIN}" npm run build -w @owletly/site \
    && for app in site console ops checkout; do test -s "/edge/$app/site.caddy" && test -s "apps/$app/dist/index.html"; done \
    && for app in console ops checkout; do test -s "apps/$app/dist/owletly-config.json"; done \
    && test -s apps/site/dist/404.html && test -s apps/site/dist/legal/alpha-tester-agreement/index.html \
    && test -s apps/site/dist/pricing/index.html \
    && if [ "$OWLETLY_WEB_META" = off ] && grep -q "facebook" apps/console/dist/index.html /edge/console/site.caddy; then \
         echo "OWLETLY_WEB_META=off but the console's policy still admits Meta's origins" >&2; exit 1; fi

FROM caddy:2.11.9-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0
ARG VERSION=dev
ARG OWLETLY_DOMAIN=owletly.com
ARG OWLETLY_WEB_META=off
# org.owletly.web-meta: the console's Meta policy, which deploy/web/release.sh checks before it packs these files as
# the release's web archives (the NEW-15 guard of the build stage, applied to the archives too)
LABEL org.opencontainers.image.title="owletly-web" \
      org.opencontainers.image.description="Owletly edge: Caddy with the site, console, ops and checkout apps" \
      org.opencontainers.image.vendor="Lumetrix · Owletly team" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/patihash/owletly" \
      org.owletly.web-meta="${OWLETLY_WEB_META}"
COPY --from=edge /usr/bin/caddy /usr/bin/caddy
COPY --from=build /src/apps/console/dist /srv/owletly/console
COPY --from=build /src/apps/ops/dist /srv/owletly/ops
COPY --from=build /src/apps/checkout/dist /srv/owletly/checkout
COPY --from=build /edge /etc/caddy/apps
COPY --from=build /src/apps/site/dist /srv/owletly/site
COPY deploy/prod/caddy/Caddyfile /etc/caddy/Caddyfile
# the public status page (beta E12): its site body the Caddyfile imports, and the template Caddy renders
COPY deploy/prod/status/site.caddy /etc/caddy/status/site.caddy
COPY deploy/prod/status/index.html deploy/prod/status/status.css /srv/owletly/status/
# the domain the apps were built for; the Caddyfile's site addresses use it, so the two cannot disagree
ENV OWLETLY_DOMAIN=${OWLETLY_DOMAIN}
# the Caddyfile adapts with this binary in both console-gate renderings (OWLETLY_GATE_CONSOLE on and off), as an
# API-only edge (every OWLETLY_EDGE_<APP>=off, deploy.md §1.9) and in front of the web stack on this host with ops-api.
# and the remote gate check (every OWLETLY_EDGE_<APP>=web, deploy.md §1.10; ADR-0034)
RUN caddy list-modules | grep -qx 'http.handlers.rate_limit' \
    && caddy fmt --diff /etc/caddy/Caddyfile >/dev/null \
    && for gate in on off; do OWLETLY_ACME_EMAIL=ops@example.com OWLETLY_GATE_CONSOLE=$gate \
         caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null || exit 1; done \
    && OWLETLY_ACME_EMAIL=ops@example.com OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_OPS=off OWLETLY_EDGE_CHECKOUT=off \
         caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null \
    && OWLETLY_ACME_EMAIL=ops@example.com OWLETLY_EDGE_SITE=web OWLETLY_EDGE_CONSOLE=web OWLETLY_EDGE_OPS=web OWLETLY_EDGE_CHECKOUT=web \
         OWLETLY_EDGE_OPS_API=on OWLETLY_GATE_REMOTE=on caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null
