# The alpha-only tunnel to the team's Android SMS phone (deploy/prod/sms/compose.yml; kb/runbooks/email-and-sms.md §5):
# kernel WireGuard (the host's module) + a TCP forward sms-gateway:8085 → the phone's local API. About 5 MB of RAM.
FROM alpine:3.24
RUN apk add --no-cache wireguard-tools-wg iproute2 socat curl libqrencode-tools
COPY tunnel.sh /usr/local/bin/tunnel.sh
RUN chmod 0755 /usr/local/bin/tunnel.sh
EXPOSE 51820/udp 8085/tcp
ENTRYPOINT ["/usr/local/bin/tunnel.sh"]
CMD ["run"]
