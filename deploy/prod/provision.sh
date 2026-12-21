#!/usr/bin/env bash
# Provisions a fresh Ubuntu LTS VPS (24.04 or 26.04) for the Owletly stack (kb/runbooks/deploy.md §1). Idempotent: run
# it again after any change; every step checks before it acts. Run as root, once the provider's console shows the box:
#
#   sudo ./provision.sh --deploy-keys keys.pub [--admin NAME --admin-keys NAME.pub]... [--ssh-from 203.0.113.7/32,...]
#                       [--mail] [--swap 4G] [--dry-run]
#
#   --deploy-keys FILE   public keys of the `deploy` user (the CI deploy key and the key holders): it owns /opt/owletly
#                        and runs docker (docker group = root-equivalent: protect these keys)
#   --admin NAME --admin-keys FILE   a key holder's personal sudo account (A-16); repeatable
#   --ssh-from CIDRS     allow SSH only from these networks (default: anywhere, with keys only and fail2ban)
#   --mail               also open the mail ports (25, 465, 587, 993) for the mail slot (P2-12)
#   --swap SIZE          swap file size when the server has none (default 2G)
#   --dry-run            print what would be done, change nothing
#
# What it does: apt upgrade; unattended security upgrades (reboot at 03:30 Asia/Dhaka when one needs it, outside the
# on-call window); time sync; the deploy user and admin users; SSH keys only, no root login, no passwords (refused
# unless a non-root user with a key exists, so you cannot lock yourself out); ufw (22, 80, 443 and optionally the mail
# ports); fail2ban for sshd; Docker CE from Docker's own repository with log rotation and live-restore; swap;
# sysctls for Redis and Postgres; /opt/owletly and /var/backups/owletly. Docker publishes ports through its own
# iptables chain, ahead of ufw: the stack publishes only Caddy's 80/443 (and the mail slot's ports), by design.
set -euo pipefail

DRY=0
deploy_keys=""
admins=()
admin_keys=()
ssh_from=""
mail=0
swap_size="2G"

while [ $# -gt 0 ]; do
  case "$1" in
    --deploy-keys) deploy_keys="$2"; shift 2 ;;
    --admin) admins+=("$2"); shift 2 ;;
    --admin-keys) admin_keys+=("$2"); shift 2 ;;
    --ssh-from) ssh_from="$2"; shift 2 ;;
    --mail) mail=1; shift ;;
    --swap) swap_size="$2"; shift 2 ;;
    --dry-run) DRY=1; shift ;;
    -h|--help) sed -n '2,25p' "$0"; exit 0 ;;
    *) echo "provision.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

say() { printf '\n== %s\n' "$*"; }
run() { if [ "$DRY" = 1 ]; then printf '+ %s\n' "$*"; else "$@"; fi; }
write() { # path mode content-on-stdin: writes only when the content changed
  local path="$1" mode="$2" tmp
  tmp="$(mktemp)"; cat >"$tmp"
  if [ -f "$path" ] && cmp -s "$tmp" "$path"; then rm -f "$tmp"; return 1; fi
  if [ "$DRY" = 1 ]; then printf '+ write %s (mode %s)\n' "$path" "$mode"; sed 's/^/    /' "$tmp"; rm -f "$tmp"; return 0; fi
  install -D -m "$mode" "$tmp" "$path"; rm -f "$tmp"; return 0
}
die() { echo "provision.sh: $*" >&2; exit 1; }

[ "$DRY" = 1 ] || [ "$(id -u)" = 0 ] || die "run as root (sudo)"
[ "${#admins[@]}" = "${#admin_keys[@]}" ] || die "every --admin needs its --admin-keys"
[ -z "$deploy_keys" ] || [ -s "$deploy_keys" ] || die "--deploy-keys $deploy_keys is empty or missing"
for f in "${admin_keys[@]}"; do [ -s "$f" ] || die "--admin-keys $f is empty or missing"; done
for n in "${admins[@]}"; do [[ "$n" =~ ^[a-z][a-z0-9_-]{1,30}$ ]] || die "bad admin name $n"; done
if [ -f /etc/os-release ]; then
  # shellcheck disable=SC1091
  . /etc/os-release
  [ "${ID:-}" = ubuntu ] || echo "provision.sh: WARNING written for Ubuntu LTS, this is ${PRETTY_NAME:-unknown}" >&2
fi
export DEBIAN_FRONTEND=noninteractive

say "packages and upgrades"
run apt-get update -q
run apt-get -y -q -o Dpkg::Options::=--force-confold upgrade
run apt-get install -y -q ca-certificates curl gnupg ufw fail2ban unattended-upgrades apt-listchanges \
  chrony jq rsync git openssl python3 dnsutils qrencode iproute2

say "unattended security upgrades (reboot 03:30 Asia/Dhaka = 21:30 UTC, outside the on-call window)"
write /etc/apt/apt.conf.d/20auto-upgrades 0644 <<'EOF' || true
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
APT::Periodic::AutocleanInterval "7";
EOF
write /etc/apt/apt.conf.d/52owletly-unattended 0644 <<'EOF' || true
// Owletly (deploy/prod/provision.sh): security updates only, reboot when needed outside the on-call window
Unattended-Upgrade::Allowed-Origins { "${distro_id}:${distro_codename}-security"; "${distro_id}ESMApps:${distro_codename}-apps-security"; "${distro_id}ESM:${distro_codename}-infra-security"; };
Unattended-Upgrade::Remove-Unused-Kernel-Packages "true";
Unattended-Upgrade::Remove-Unused-Dependencies "true";
Unattended-Upgrade::Automatic-Reboot "true";
Unattended-Upgrade::Automatic-Reboot-Time "21:30";
EOF

say "time: UTC clock, chrony"
run timedatectl set-timezone UTC
run systemctl enable --now chrony

say "users"
ensure_user() { # name groups keyfile
  local name="$1" groups="$2" keys="$3"
  if ! id "$name" >/dev/null 2>&1; then run useradd --create-home --shell /bin/bash "$name"; fi
  [ -n "$groups" ] && run usermod -aG "$groups" "$name"
  run passwd -l "$name" >/dev/null
  if [ -n "$keys" ]; then
    run install -d -m 700 -o "$name" -g "$name" "/home/$name/.ssh"
    if [ "$DRY" = 1 ]; then echo "+ authorized_keys of $name from $keys"
    else install -m 600 -o "$name" -g "$name" "$keys" "/home/$name/.ssh/authorized_keys"; fi
  fi
}
getent group docker >/dev/null || run groupadd docker
ensure_user deploy docker "$deploy_keys"
for i in "${!admins[@]}"; do ensure_user "${admins[$i]}" sudo "${admin_keys[$i]}"; done
if [ "${#admins[@]}" -gt 0 ]; then
  write /etc/sudoers.d/90-owletly-admins 0440 <<EOF || true
# key holders (A-16): sudo without a password (their accounts have none; SSH keys only)
$(for n in "${admins[@]}"; do echo "$n ALL=(ALL) NOPASSWD:ALL"; done)
EOF
  [ "$DRY" = 1 ] || visudo -cf /etc/sudoers.d/90-owletly-admins >/dev/null
fi

say "SSH: keys only, no root login"
has_key_user=0
for home in /home/*; do [ -s "$home/.ssh/authorized_keys" ] && has_key_user=1; done
[ "$DRY" = 1 ] && [ -n "$deploy_keys" ] && has_key_user=1
if [ "$has_key_user" = 0 ]; then
  echo "provision.sh: NOT hardening SSH: no non-root user has an authorized key yet (pass --deploy-keys / --admin-keys)" >&2
else
  allow="deploy ${admins[*]:-}"
  if write /etc/ssh/sshd_config.d/10-owletly.conf 0644 <<EOF; then
# Owletly (deploy/prod/provision.sh)
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
AuthenticationMethods publickey
MaxAuthTries 3
LoginGraceTime 20
X11Forwarding no
AllowAgentForwarding no
AllowTcpForwarding local
ClientAliveInterval 300
ClientAliveCountMax 2
AllowUsers ${allow% }
EOF
    if [ "$DRY" = 0 ]; then sshd -t && systemctl reload ssh; fi
  fi
fi

say "firewall (ufw): deny in, allow out; 22, 80, 443$([ $mail = 1 ] && echo ', mail ports')"
run ufw default deny incoming
run ufw default allow outgoing
if [ -n "$ssh_from" ]; then
  IFS=',' read -r -a nets <<<"$ssh_from"
  for n in "${nets[@]}"; do run ufw allow from "$n" to any port 22 proto tcp comment 'ssh (key holders)'; done
else
  run ufw limit 22/tcp comment 'ssh'
fi
run ufw allow 80/tcp comment 'caddy http (ACME, redirect)'
run ufw allow 443/tcp comment 'caddy https'
run ufw allow 443/udp comment 'caddy http/3'
if [ "$mail" = 1 ]; then
  for p in 25 465 587 993; do run ufw allow "$p/tcp" comment 'mail slot'; done
fi
run ufw --force enable

say "fail2ban (sshd)"
write /etc/fail2ban/jail.d/owletly.local 0644 <<'EOF' && run systemctl restart fail2ban || true
[DEFAULT]
bantime = 1h
findtime = 10m
maxretry = 5
[sshd]
enabled = true
EOF
run systemctl enable --now fail2ban

say "Docker CE (Docker's repository)"
if ! command -v docker >/dev/null 2>&1; then
  run install -m 0755 -d /etc/apt/keyrings
  if [ "$DRY" = 1 ]; then echo "+ fetch https://download.docker.com/linux/ubuntu/gpg into /etc/apt/keyrings/docker.asc"
  else curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc; chmod a+r /etc/apt/keyrings/docker.asc; fi
  codename="${VERSION_CODENAME:-noble}"
  write /etc/apt/sources.list.d/docker.list 0644 <<EOF || true
deb [arch=$(dpkg --print-architecture 2>/dev/null || echo amd64) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu $codename stable
EOF
  run apt-get update -q
  run apt-get install -y -q docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
fi
write /etc/docker/daemon.json 0644 <<'EOF' && { [ "$DRY" = 1 ] || systemctl restart docker; } || true
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "20m", "max-file": "5" },
  "live-restore": true,
  "no-new-privileges": true
}
EOF
run systemctl enable --now docker

# deploy.sh verifies every release image's keyless signature before it runs it (security.md §11, review 2026-12-08):
# a pinned cosign release, checked against its published sha256
say "cosign (image signature verification for deploy.sh)"
cosign_version=v2.5.3
case "$(dpkg --print-architecture 2>/dev/null || echo amd64)" in
  amd64) cosign_arch=amd64; cosign_sha=783b5d6c74105401c63946c68d9b2a4e1aab3c8abce043e06b8510b02b623ec9 ;;
  arm64) cosign_arch=arm64; cosign_sha=bffabe4cf183122b7de3111257a863c99e7dc6cf1093bfd7bf961de1795589b8 ;;
  *) die "no pinned cosign for $(dpkg --print-architecture)" ;;
esac
if ! { command -v cosign >/dev/null 2>&1 && grep -qF "$cosign_version" <<<"$(cosign version 2>/dev/null)"; }; then
  if [ "$DRY" = 1 ]; then
    echo "+ install cosign $cosign_version (linux-$cosign_arch, sha256 $cosign_sha) as /usr/local/bin/cosign"
  else
    cosign_tmp="$(mktemp)"
    curl -fsSL -o "$cosign_tmp" "https://github.com/sigstore/cosign/releases/download/$cosign_version/cosign-linux-$cosign_arch"
    echo "$cosign_sha  $cosign_tmp" | sha256sum -c --quiet - || { rm -f "$cosign_tmp"; die "the cosign download does not match its pinned sha256"; }
    install -m 0755 "$cosign_tmp" /usr/local/bin/cosign
    rm -f "$cosign_tmp"
  fi
fi

say "swap ($swap_size when none) and kernel settings"
if [ -z "$(swapon --show --noheadings 2>/dev/null)" ]; then
  run fallocate -l "$swap_size" /swapfile
  run chmod 600 /swapfile
  run mkswap /swapfile
  run swapon /swapfile
  if ! grep -q '^/swapfile ' /etc/fstab 2>/dev/null; then
    if [ "$DRY" = 1 ]; then echo "+ add /swapfile to /etc/fstab"; else echo '/swapfile none swap sw 0 0' >>/etc/fstab; fi
  fi
fi
write /etc/sysctl.d/90-owletly.conf 0644 <<'EOF' && run sysctl --system >/dev/null || true
# Owletly (deploy/prod/provision.sh)
vm.swappiness = 10
# Redis (background saves are off, but it warns without it)
vm.overcommit_memory = 1
net.core.somaxconn = 1024
EOF
write /etc/systemd/journald.conf.d/owletly.conf 0644 <<'EOF' && run systemctl restart systemd-journald || true
[Journal]
SystemMaxUse=500M
EOF

say "directories"
run install -d -m 0755 -o deploy -g deploy /opt/owletly
run install -d -m 0700 -o root -g root /var/backups/owletly

say "done"
# the guided installer (setup.sh) goes on by itself
[ -n "${OWLETLY_PROVISION_FROM_SETUP:-}" ] && exit 0
cat <<EOF
Next (kb/runbooks/deploy.md §1): deploy/prod/setup.sh, the guided installer, runs this script and everything after it.
By hand instead:
  1. as deploy: put the repository's deploy/ directory in /opt/owletly (the deploy workflow syncs it), then
     cd /opt/owletly && deploy/prod/gen-secrets.sh --domain owletly.com   (copy the secrets to the password manager)
  2. log in to the registry: echo "\$GHCR_READ_TOKEN" | docker login ghcr.io -u <user> --password-stdin
  3. the DNS records of deploy/prod/dns.sh at the DNS host (Spaceship) → this server
  4. deploy/prod/deploy.sh <version>
EOF
