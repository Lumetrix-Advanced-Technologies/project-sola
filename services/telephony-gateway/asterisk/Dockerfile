# syntax=docker/dockerfile:1.7
# The SIP engine of Owletly's voice gateway (beta A13; kb/runbooks/voice.md): Asterisk 22 LTS from Alpine's main
# repository on the Alpine base the stack already pins (deploy/prod/images.sh lists this file), no third-party image.
#
# One image, two roles (OWLETLY_VOICE_ROLE, rendered by entrypoint.sh into /run/asterisk/etc at start):
#   gateway     the trunk side: PJSIP to OWLETLY_SIP_HOST with the trunk's login, ARI for owletly-voice-gateway
#               (the control service), nothing answers inbound calls
#   softphone   TESTS ONLY (deploy/voice/tests): a SIP user agent standing in for the customer's phone on a private
#               network: it challenges the gateway with the trunk login, answers, records what it hears and presses
#               the keys its dialled number names (conf/softphone/extensions.conf)
#
# Hardened: runs as the package's unprivileged asterisk user, needs no capability (SIP 5060 and RTP 10000+ are
# unprivileged ports), and works on a read-only root filesystem: every directory it writes is a tmpfs
# (deploy/voice/compose.voice.yml). No sound packages, no music on hold, no voicemail: it plays only the audio the
# control service renders for each call, from a tmpfs volume it mounts read-only (/run/owletly-voice/media).
#
#   docker build -t owletly-local/owletly-voice-asterisk:1 services/telephony-gateway/asterisk
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

LABEL org.opencontainers.image.title="owletly-voice-asterisk" \
      org.opencontainers.image.description="Owletly voice gateway: the Asterisk SIP engine" \
      org.opencontainers.image.vendor="Lumetrix · Owletly team"

# asterisk~22: the 22 LTS line (security fixes until 2029), whatever its Alpine revision; the package creates the
# unprivileged asterisk user (uid 100). The sample configuration is removed: the entrypoint writes the only one.
RUN apk add --no-cache 'asterisk~22' \
    && rm -rf /etc/asterisk/* /var/lib/asterisk/* /var/spool/asterisk/* \
    && mkdir -p /usr/share/owletly-voice

COPY conf /usr/share/owletly-voice/conf
COPY entrypoint.sh /usr/local/bin/owletly-voice-asterisk
RUN chmod 0755 /usr/local/bin/owletly-voice-asterisk && chmod -R a+rX /usr/share/owletly-voice

USER asterisk
WORKDIR /run/asterisk
EXPOSE 5060/udp 8088/tcp
# alive and answering its own console (the control service checks ARI itself)
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD asterisk -C /run/asterisk/etc/asterisk.conf -rx 'core show uptime' >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/usr/local/bin/owletly-voice-asterisk"]
