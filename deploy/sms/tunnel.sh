#!/bin/sh
# Alpha-only SMS tunnel (kb/runbooks/email-and-sms.md §5). Commands:
#   run                       bring wg0 up from /etc/owletly-sms and forward :8085 to the phone (the default)
#   init <endpoint-host>      create the server and phone keys once; print the phone's WireGuard config (and a QR code)
#   phone-config              print the phone's config again
#   register-webhooks <url>   register the gateway's sms:sent/delivered/failed/received webhooks to <url>
#                             (needs OWLETLY_SMS_ANDROID_USERNAME / _PASSWORD in the environment)
# Keys live only in the sms_data volume (mode 600); nothing here is ever printed except the phone's own config.
set -eu
dir=/etc/owletly-sms
net=10.77.0
phone="${OWLETLY_SMS_PHONE_ADDR:-$net.2:8080}"

die() { echo "tunnel: $*" >&2; exit 1; }

phone_conf() {
  [ -f "$dir/phone.key" ] || die "run 'init <endpoint-host>' first"
  endpoint="$(cat "$dir/endpoint")"
  printf '[Interface]\nPrivateKey = %s\nAddress = %s.2/32\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:51820\nAllowedIPs = %s.1/32\nPersistentKeepalive = 25\n' \
    "$(cat "$dir/phone.key")" "$net" "$(wg pubkey <"$dir/server.key")" "$endpoint" "$net"
}

case "${1:-run}" in
  init)
    endpoint="${2:-${OWLETLY_SMS_TUNNEL_ENDPOINT:-}}"
    [ -n "$endpoint" ] || die "usage: init <public host name or IP of the server>"
    umask 077
    [ -f "$dir/server.key" ] || wg genkey >"$dir/server.key"
    [ -f "$dir/phone.key" ] || wg genkey >"$dir/phone.key"
    printf '%s\n' "$endpoint" >"$dir/endpoint"
    printf '[Interface]\nPrivateKey = %s\nListenPort = 51820\n\n[Peer]\nPublicKey = %s\nAllowedIPs = %s.2/32\n' \
      "$(cat "$dir/server.key")" "$(wg pubkey <"$dir/phone.key")" "$net" >"$dir/wg0.conf"
    echo "# WireGuard config for the SMS phone (import it in the WireGuard app; keep it private):"
    phone_conf
    command -v qrencode >/dev/null && phone_conf | qrencode -t ansiutf8 || true
    ;;
  phone-config)
    phone_conf
    ;;
  register-webhooks)
    url="${2:-}"
    [ -n "$url" ] || die "usage: register-webhooks https://api.<domain>/hooks/notify/sms/android"
    [ -n "${OWLETLY_SMS_ANDROID_USERNAME:-}" ] && [ -n "${OWLETLY_SMS_ANDROID_PASSWORD:-}" ] || die "set OWLETLY_SMS_ANDROID_USERNAME and _PASSWORD"
    # the credentials go to curl as a config on its standard input, never in its arguments (any local user reads a
    # process's arguments, a container's from the host too); printf is the shell's own, so no process carries them
    cred="$(printf '%s:%s' "$OWLETLY_SMS_ANDROID_USERNAME" "$OWLETLY_SMS_ANDROID_PASSWORD" | sed 's/[\\"]/\\&/g')"
    for ev in sms:sent sms:delivered sms:failed sms:received; do
      printf 'user = "%s"\n' "$cred" | curl -fsS --config - -H 'Content-Type: application/json' \
        -d "{\"url\":\"$url\",\"event\":\"$ev\"}" "http://$phone/webhooks" >/dev/null && echo "registered $ev"
    done
    ;;
  run)
    [ -f "$dir/wg0.conf" ] || die "no keys yet: run 'init <endpoint-host>' once (see the runbook)"
    ip link show wg0 >/dev/null 2>&1 || ip link add wg0 type wireguard
    wg setconf wg0 "$dir/wg0.conf"
    ip address replace "$net.1/24" dev wg0
    ip link set wg0 up
    echo "tunnel: wg0 up, forwarding :8085 to the phone at $phone"
    exec socat TCP-LISTEN:8085,fork,reuseaddr,max-children=8 "TCP:$phone,connect-timeout=10"
    ;;
  *)
    die "unknown command $1"
    ;;
esac
