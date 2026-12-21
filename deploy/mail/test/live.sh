#!/usr/bin/env bash
# End-to-end test of the mail slot (kb/runbooks/email-and-sms.md §8): a throw-away docker-mailserver with a self-signed
# certificate laid out like Caddy's storage, deploy/mail/setup.sh against it, then owletly-core's own SMTP client and
# bounce reader (go test -run TestLiveMailServer): STARTTLS + login, DKIM signing, sender-spoof protection (no-reply@
# may send only as no-reply@; a VERP extension or another address is refused), bounces back to no-reply@ over POP3S.
# Nothing leaves the machine (ports bound to 127.0.0.1, mail only to the test domain). About 200 MB of RAM for a minute.
#
#   deploy/mail/test/live.sh            run and clean up
#   KEEP=1 deploy/mail/test/live.sh     leave the container running (docker rm -f owletly-mail-test)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../../.." && pwd)"
image="ghcr.io/docker-mailserver/docker-mailserver:${OWLETLY_MAIL_VERSION:-17}"
name=owletly-mail-test
domain=owletly.test
work="$(mktemp -d)"
cleanup() {
  if [ "${KEEP:-0}" != 1 ]; then docker rm -f "$name" >/dev/null 2>&1 || true; docker volume rm "$name-config" >/dev/null 2>&1 || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

certdir="$work/certs/caddy/certificates/local/mail.$domain"
mkdir -p "$certdir"
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=mail.$domain" -addext "subjectAltName=DNS:mail.$domain" \
  -keyout "$certdir/mail.$domain.key" -out "$certdir/mail.$domain.crt" >/dev/null 2>&1
chmod 644 "$certdir/mail.$domain.key"

docker rm -f "$name" >/dev/null 2>&1 || true
docker volume rm "$name-config" >/dev/null 2>&1 || true
start() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --hostname mail --domainname "$domain" \
    -p 127.0.0.1:52587:587 -p 127.0.0.1:52995:995 -p 127.0.0.1:52025:25 \
    -e OVERRIDE_HOSTNAME="mail.$domain" -e POSTMASTER_ADDRESS="postmaster@$domain" -e SSL_TYPE=manual \
    -e SSL_CERT_PATH="/certs/caddy/certificates/local/mail.$domain/mail.$domain.crt" \
    -e SSL_KEY_PATH="/certs/caddy/certificates/local/mail.$domain/mail.$domain.key" \
    -e PERMIT_DOCKER=none -e SPOOF_PROTECTION=1 -e ENABLE_OPENDKIM=1 -e ENABLE_OPENDMARC=1 -e ENABLE_POLICYD_SPF=1 -e ENABLE_FAIL2BAN=0 \
    -e ENABLE_AMAVIS=0 -e ENABLE_CLAMAV=0 -e ENABLE_SPAMASSASSIN=0 -e ENABLE_RSPAMD=0 -e ENABLE_POSTGREY=0 \
    -e ENABLE_UPDATE_CHECK=0 -e ENABLE_POP3=1 -e ENABLE_IMAP=1 -e ENABLE_DNSBL=0 -e LOG_LEVEL=info \
    -v "$work/certs:/certs:ro" -v "$name-config:/tmp/docker-mailserver" -m 384m "$image" >/dev/null
}
start

wait_up() {
  for _ in $(seq 1 90); do
    if docker exec "$name" sh -c "ss --listening --tcp | grep -qP 'LISTEN.+:submission'" 2>/dev/null; then return 0; fi
    sleep 2
  done
  docker logs --tail 60 "$name"; return 1
}
# docker-mailserver starts Dovecot and Postfix only once an account exists (it waits 120 s): set up first, then wait
for _ in $(seq 1 30); do docker exec "$name" setup help >/dev/null 2>&1 && break; sleep 1; done

env_file="$work/test.env"
printf 'OWLETLY_DOMAIN=%s\n' "$domain" >"$env_file"
MAIL_EXEC="docker exec -i $name" "$repo/deploy/mail/setup.sh" --env-file "$env_file"
wait_up
# docker-mailserver copies the DKIM key into place only in a NEW container (docker compose up --force-recreate)
start
wait_up
sleep 3
records="$(MAIL_EXEC="docker exec -i $name" "$repo/deploy/mail/dns-records.sh" --domain "$domain" --ipv4 192.0.2.10 --from-container)"
grep -q 'owl1._domainkey    IN TXT   "v=DKIM1; h=sha256; k=rsa; p=MII' <<<"$records" \
  || { echo "live.sh: the DKIM record was not generated" >&2; echo "$records" >&2; exit 1; }

get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
docker stats --no-stream --format 'mail server memory: {{.MemUsage}}' "$name"
cd "$repo/services/core"
OWLETLY_TEST_LIVE_DOMAIN="$domain" \
OWLETLY_TEST_LIVE_SMTP_URL="smtp://no-reply%40$domain@127.0.0.1:52587?server_name=mail.$domain&ca_file=$certdir/mail.$domain.crt" \
OWLETLY_TEST_LIVE_SMTP_PASSWORD="$(get OWLETLY_SMTP_PASSWORD)" \
OWLETLY_TEST_LIVE_POP3_URL="pop3s://no-reply%40$domain@127.0.0.1:52995?server_name=mail.$domain&ca_file=$certdir/mail.$domain.crt" \
OWLETLY_TEST_LIVE_POP3_PASSWORD="$(get OWLETLY_MAIL_BOUNCE_PASSWORD)" \
  go test -count=1 -run TestLiveMailServer -v ./internal/integrations/messaging/
