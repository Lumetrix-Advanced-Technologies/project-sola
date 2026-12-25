#!/bin/sh
# Renders the Asterisk configuration of one role (gateway | softphone) from the environment into a tmpfs and runs
# Asterisk in the foreground (services/telephony-gateway/asterisk/Dockerfile; kb/runbooks/voice.md §3).
#
# Templates: /usr/share/owletly-voice/conf/{common,<role>}/*.conf with @NAME@ placeholders, filled from the variables
# below. Every value is checked first: a newline or a stray character in a password must never become a new line of
# Asterisk configuration. Secrets land only in /run/asterisk/etc (tmpfs, mode 0600) and are never printed.
#
# gateway:    OWLETLY_SIP_HOST (host, host:port or [ipv6]:port; empty = no trunk: every call fails "trunk not
#             configured"), OWLETLY_SIP_USERNAME, OWLETLY_SIP_PASSWORD, OWLETLY_SIP_REGISTER (1 = register to the trunk),
#             OWLETLY_VOICE_ARI_PASSWORD (required), OWLETLY_VOICE_EXTERNAL_ADDRESS (the public address in SDP and
#             Contact, when the trunk needs one), OWLETLY_VOICE_MAX_CHANNELS (default 8),
#             OWLETLY_VOICE_RTP_START / _END (default 10000-10199)
# softphone:  OWLETLY_SIP_USERNAME, OWLETLY_SIP_PASSWORD (the login it demands of the gateway)
# both:       OWLETLY_VOICE_ASTERISK_VERBOSE (0-5, default 0: notices, warnings and errors only)
set -eu

role="${OWLETLY_VOICE_ROLE:-gateway}"
src=/usr/share/owletly-voice/conf
etc=/run/asterisk/etc

die() { echo "owletly-voice-asterisk: $*" >&2; exit 2; }

case "$role" in gateway|softphone) ;; *) die "OWLETLY_VOICE_ROLE must be gateway or softphone, not '$role'" ;; esac

# matches <value> <extended regex>
matches() { printf '%s' "$1" | grep -Eq "^($2)\$"; }
# one line, no control characters (a value spanning lines would add configuration)
one_line() { [ "$(printf '%s' "$1" | wc -l)" -eq 0 ] && ! printf '%s' "$1" | grep -q '[[:cntrl:]]'; }

host="${OWLETLY_SIP_HOST:-}"
user="${OWLETLY_SIP_USERNAME:-}"
pass="${OWLETLY_SIP_PASSWORD:-}"
verbose="${OWLETLY_VOICE_ASTERISK_VERBOSE:-0}"
matches "$verbose" '[0-5]' || die "OWLETLY_VOICE_ASTERISK_VERBOSE must be 0-5"

if [ -n "$host" ] || [ "$role" = softphone ]; then
  matches "$user" '[A-Za-z0-9._@+-]{1,64}' || die "OWLETLY_SIP_USERNAME must be 1-64 of A-Z a-z 0-9 . _ @ + -"
  if [ -z "$pass" ] || ! one_line "$pass"; then die "OWLETLY_SIP_PASSWORD must be set, on one line"; fi
fi
if [ -n "$host" ]; then
  matches "$host" '([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?' || die "OWLETLY_SIP_HOST must be host, host:port or [ipv6]:port"
fi
# ';' starts a comment in Asterisk configuration: escaped, the password keeps it
pass_conf="$(printf '%s' "$pass" | sed 's/;/\\;/g')"

T_SIP_HOST="$host"
T_SIP_DOMAIN="$(printf '%s' "$host" | sed -E 's/^\[([^]]*)\].*$/\1/; t; s/:[0-9]+$//')"
T_SIP_USERNAME="$user"
T_SIP_PASSWORD="$pass_conf"
T_VERBOSE="$verbose"
T_MAX_CHANNELS="${OWLETLY_VOICE_MAX_CHANNELS:-8}"
T_RTP_START="${OWLETLY_VOICE_RTP_START:-10000}"
T_RTP_END="${OWLETLY_VOICE_RTP_END:-10199}"
T_SIP_QUALIFY="${OWLETLY_SIP_QUALIFY:-0}"
T_ARI_PASSWORD=""
T_EXTERNAL=""
for v in "$T_MAX_CHANNELS" "$T_RTP_START" "$T_RTP_END" "$T_SIP_QUALIFY"; do matches "$v" '[0-9]{1,5}' || die "channel and RTP settings are numbers"; done

if [ "$role" = gateway ]; then
  T_ARI_PASSWORD="${OWLETLY_VOICE_ARI_PASSWORD:-}"
  matches "$T_ARI_PASSWORD" '[A-Za-z0-9._~-]{16,128}' || die "OWLETLY_VOICE_ARI_PASSWORD must be 16-128 of A-Z a-z 0-9 . _ ~ - (openssl rand -hex 32)"
  ext="${OWLETLY_VOICE_EXTERNAL_ADDRESS:-}"
  if [ -n "$ext" ]; then
    matches "$ext" '[A-Za-z0-9.:-]{1,253}' || die "OWLETLY_VOICE_EXTERNAL_ADDRESS must be an address or host name"
    T_EXTERNAL="external_media_address=$ext
external_signaling_address=$ext"
  fi
fi
export T_SIP_QUALIFY T_SIP_HOST T_SIP_DOMAIN T_SIP_USERNAME T_SIP_PASSWORD T_VERBOSE T_MAX_CHANNELS T_RTP_START T_RTP_END T_ARI_PASSWORD T_EXTERNAL

umask 077
mkdir -p "$etc" /var/lib/asterisk /var/spool/asterisk/tmp /var/log/asterisk /var/cache/asterisk /run/asterisk
[ "$role" = softphone ] && mkdir -p /run/softphone/rec
rm -f "$etc"/*.conf

# @NAME@ → $T_NAME, in one pass (a value containing @...@ is copied, never expanded again)
render() { # template output
  awk '{
    out = ""; line = $0
    while (match(line, /@[A-Z_]+@/)) {
      name = substr(line, RSTART + 1, RLENGTH - 2)
      out = out substr(line, 1, RSTART - 1) ENVIRON["T_" name]
      line = substr(line, RSTART + RLENGTH)
    }
    print out line
  }' "$1" >"$2"
}

for f in "$src"/common/*.conf "$src/$role"/*.conf; do
  render "$f" "$etc/$(basename "$f")"
done
# the trunk section only when a trunk is configured: without it no outbound call can leave
if [ "$role" = gateway ] && [ -n "$host" ]; then
  render "$src/gateway/trunk.conf.in" "$etc/pjsip_trunk.conf"
  if [ "${OWLETLY_SIP_REGISTER:-0}" = 1 ]; then
    render "$src/gateway/registration.conf.in" "$etc/pjsip_registration.conf"
  else
    : >"$etc/pjsip_registration.conf"
  fi
elif [ "$role" = gateway ]; then
  : >"$etc/pjsip_trunk.conf"
  : >"$etc/pjsip_registration.conf"
  echo "owletly-voice-asterisk: OWLETLY_SIP_HOST is empty: no trunk, every call will fail (trunk not configured)" >&2
fi

echo "owletly-voice-asterisk: role $role, trunk ${host:-none}" >&2
exec asterisk -f -n -C "$etc/asterisk.conf" "$@" # -n: no colour codes in the container log
