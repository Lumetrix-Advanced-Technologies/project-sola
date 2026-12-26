# syntax=docker/dockerfile:1.7
# owletly-core: the Go modular monolith (HTTP API and workers in one binary, role by flag) plus the `owletly` operator
# CLI (migrate, seed, admin commands), in one small non-root image (kb/runbooks/deploy.md §2).
#
# The build context is the REPOSITORY ROOT (the ops console serves kb/ read-only from the image, OWLETLY_KB_DIR):
#
#   docker build -f services/core/Dockerfile --build-arg VERSION=$(git describe --tags --always) -t owletly-core .
#
#   docker run --rm owletly-core                    # owletly-core --role=all
#   docker run --rm owletly-core --role=api         # HTTP only
#   docker run --rm owletly-core --role=worker      # outbox relay, jobs, consumers
#   docker run --rm --entrypoint owletly owletly-core migrate up
#
# services/core/Dockerfile.dockerignore keeps the context small (BuildKit reads it for this Dockerfile only).
#
# Both FROM lines are pinned by digest and checked by deploy/prod/images.sh (BUG-1507): the official Go image of the
# release the voice gateway builds with, and the stack's Alpine. Move them with `deploy/prod/images.sh bump`.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src/services/core
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY services/core/go.mod services/core/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY services/core/ ./
ARG VERSION=dev
# timetzdata: Asia/Dhaka and every workspace's timezone resolve without the OS zone files.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -tags timetzdata -ldflags "-s -w -X main.version=${VERSION}" -o /out/ ./cmd/owletly-core ./cmd/owletly \
    && /out/owletly version

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG VERSION=dev
LABEL org.opencontainers.image.title="owletly-core" \
      org.opencontainers.image.description="Owletly core: API, workers and the owletly CLI" \
      org.opencontainers.image.vendor="Lumetrix · Owletly team" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="https://github.com/patihash/owletly"
# ca-certificates: TLS to providers in live mode. No shell tools beyond busybox (wget for the health check).
RUN apk add --no-cache ca-certificates \
    && addgroup -S -g 10001 owletly \
    && adduser -S -D -H -u 10001 -G owletly -s /sbin/nologin owletly
COPY --from=build /out/owletly-core /out/owletly /usr/local/bin/
COPY --chown=root:root kb /srv/owletly/kb
# the simulator state volume (OWLETLY_SIM_STATE_DIR, the alpha only) takes this ownership on its first mount
RUN mkdir -p /var/lib/owletly/sim && chown 10001:10001 /var/lib/owletly/sim
ENV OWLETLY_ENV=prod \
    OWLETLY_HTTP_ADDR=:8080 \
    OWLETLY_KB_DIR=/srv/owletly/kb \
    OWLETLY_LOG_FORMAT=json
USER 10001:10001
WORKDIR /tmp
EXPOSE 8080
# Liveness of the api / all roles; the compose file disables it for --role=worker (no HTTP listener).
HEALTHCHECK --interval=15s --timeout=3s --start-period=20s --retries=3 \
    CMD wget -q -T 2 -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["owletly-core"]
CMD ["--role=all"]
