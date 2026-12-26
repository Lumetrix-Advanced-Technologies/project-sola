# syntax=docker/dockerfile:1.7
# owletly-voice-gateway: the control service of Owletly's voice gateway (beta A13; README.md, kb/runbooks/voice.md).
# One static Go binary (standard library only) and espeak-ng for the offline Bengali voice, on the Alpine base the
# stack pins; non-root, read-only root filesystem, state in one volume (OWLETLY_VOICE_STATE_DIR).
#
#   docker build -t owletly-local/owletly-voice-gateway:1 services/telephony-gateway
#
# Both FROM lines are pinned by digest and checked by deploy/prod/images.sh (golang: the official Go image, the same
# release services/core builds with; alpine: the stack's base).
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
# timetzdata: Asia/Dhaka (the quiet hours) resolves without the OS zone files
RUN go build -tags timetzdata -ldflags "-s -w -X main.version=${VERSION}" -o /out/owletly-voice-gateway ./cmd/owletly-voice-gateway

FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG VERSION=dev
LABEL org.opencontainers.image.title="owletly-voice-gateway" \
      org.opencontainers.image.description="Owletly voice gateway: calls, scripts, DTMF and signed results over ARI" \
      org.opencontainers.image.vendor="Lumetrix · Owletly team" \
      org.opencontainers.image.version="${VERSION}"
# espeak-ng: the offline voice (Bengali and English) behind owletly-brain's /v1/tts (internal/speech)
RUN apk add --no-cache espeak-ng \
    && addgroup -S -g 10001 owletly \
    && adduser -S -D -H -u 10001 -G owletly -s /sbin/nologin owletly \
    && mkdir -p /var/lib/owletly-voice && chown 10001:10001 /var/lib/owletly-voice && chmod 0700 /var/lib/owletly-voice
COPY --from=build /out/owletly-voice-gateway /usr/local/bin/owletly-voice-gateway
USER 10001:10001
WORKDIR /tmp
EXPOSE 8070
HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 CMD ["owletly-voice-gateway", "health"]
ENTRYPOINT ["owletly-voice-gateway"]
