#!/usr/bin/env bash
# Rehearses the guided installer (deploy/prod/setup.sh) end to end on a workstation, in a throwaway "VM": a privileged
# Ubuntu 24.04 container running systemd, capped at 8 GB of memory (the small profile's server, D-1122), with its own
# Docker inside. Nothing touches the workstation's own stack: the VM has its own network namespace, its own Docker and
# volumes, and /proc/sys/{vm,kernel,fs} read-only inside (provision.sh's sysctls would otherwise reach the host
# kernel); chrony runs with -x in a container (it never sets the host clock). kb/runbooks/deploy.md §7.2.
#
#   deploy/prod/tests/installer-vm.sh up        build the VM image, start it (8 GB cap), copy deploy/ and two key holders' keys
#   deploy/prod/tests/installer-vm.sh install   run setup.sh inside (owletly.test, Caddy's own CA, local images); it
#                                               stops at the images step until `images` loaded them, then resumes
#   deploy/prod/tests/installer-vm.sh images    load the stack's images into the VM's Docker (docker save | load)
#   deploy/prod/tests/installer-vm.sh check     smoke test, doctor, status, and the idle memory under the cap
#   deploy/prod/tests/installer-vm.sh shell     a root shell in the VM
#   deploy/prod/tests/installer-vm.sh down      remove the VM and its volumes
#   deploy/prod/tests/installer-vm.sh all       up, install (to the images step), images, install, check
#
# The images: owletly-{core,brain,backup} of the workstation rehearsal (deploy/prod/rehearse.sh, prefix
# owletly-rehearsal, tag rehearsal) retagged, and owletly-web with the CURRENT Caddyfile layered on it — the installer,
# the compose files and the scripts are what is under test here, not the application. OWLETLY_VM_SOURCE_PREFIX and
# OWLETLY_VM_SOURCE_TAG pick other images. Third-party images come from the workstation's Docker (pulled when missing).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"
repo="$(cd "$prod/../.." && pwd)"
vm="${OWLETLY_VM_NAME:-owletly-installer-vm}"
image="owletly-installer-vm:24.04"
mem="${OWLETLY_VM_MEMORY:-8g}"
src_prefix="${OWLETLY_VM_SOURCE_PREFIX:-owletly-rehearsal}"
src_tag="${OWLETLY_VM_SOURCE_TAG:-rehearsal}"
work="${OWLETLY_VM_WORK:-${TMPDIR:-/tmp}/owletly-installer-vm}"
domain=owletly.test

log() { printf '\n== installer-vm: %s\n' "$*"; }
in_vm() { docker exec "$vm" "$@"; }

build_image() {
  local d="$work/image"
  mkdir -p "$d"
  cat >"$d/Dockerfile" <<'EOF'
FROM ubuntu:24.04
ENV container=docker DEBIAN_FRONTEND=noninteractive
# what a provider's fresh Ubuntu image has: systemd, sshd, sudo, iproute2, curl; nothing of Owletly's. The container
# image's policy-rc.d (services never start during apt) goes: on a VPS, installed services start
RUN apt-get update -q && apt-get install -y -q --no-install-recommends systemd systemd-sysv dbus openssh-server \
      openssh-client sudo iproute2 ca-certificates curl rsync less \
 && rm -rf /var/lib/apt/lists/* /usr/sbin/policy-rc.d \
 && systemctl mask systemd-udevd.service systemd-udevd-kernel.socket systemd-udevd-control.socket getty.target \
      console-getty.service systemd-logind.service systemd-timesyncd.service \
 && systemctl enable ssh
COPY guard.sh /usr/local/sbin/guard.sh
STOPSIGNAL SIGRTMIN+3
ENTRYPOINT ["/usr/local/sbin/guard.sh"]
EOF
  # the host kernel's global settings stay out of reach: provision.sh writes vm.* and kernel.* sysctls
  cat >"$d/guard.sh" <<'EOF'
#!/bin/sh
for p in vm kernel fs; do mount --bind "/proc/sys/$p" "/proc/sys/$p" && mount -o remount,bind,ro "/proc/sys/$p"; done
# as on a real machine, where systemd makes / shared at boot (node-exporter mounts it rslave)
mount --make-rshared /
exec /sbin/init
EOF
  chmod +x "$d/guard.sh"
  docker build -q -t "$image" "$d" >/dev/null
}

up() {
  mkdir -p "$work"
  log "the VM image (Ubuntu 24.04 with systemd)"
  build_image
  if docker inspect "$vm" >/dev/null 2>&1; then log "$vm already runs"; else
    log "starting $vm with a $mem memory cap"
    docker run -d --name "$vm" --hostname core-sg1 --privileged --cgroupns=private \
      --memory "$mem" --memory-swap "$mem" --tmpfs /run --tmpfs /run/lock \
      -v "$vm-docker:/var/lib/docker" -v "$vm-containerd:/var/lib/containerd" "$image" >/dev/null
    local _
    for _ in $(seq 60); do grep -qE 'running|degraded' <<<"$(in_vm systemctl is-system-running 2>/dev/null || true)" && break; sleep 1; done
  fi
  log "the repository's deploy/ (as a clone would have it, without model files) and two key holders' keys"
  [ -f "$work/ana" ] || ssh-keygen -q -t ed25519 -N '' -C ana@lumetrix.example -f "$work/ana"
  [ -f "$work/rafi" ] || ssh-keygen -q -t ed25519 -N '' -C rafi@lumetrix.example -f "$work/rafi"
  in_vm mkdir -p /root/owletly
  tar -C "$repo" --exclude='deploy/ai/models' --exclude='*.gguf*' --exclude='deploy/prod/.env*' --exclude='deploy/prod/.setup' \
    --exclude='deploy/prod/rehearsal' --exclude='deploy/prod/gate/accounts' -cf - deploy | docker exec -i "$vm" tar -C /root/owletly -xf -
  docker cp "$work/ana.pub" "$vm:/root/ana.pub" && docker cp "$work/rafi.pub" "$vm:/root/rafi.pub"
}

stack_images() { # every image the stack (with the mail slot) runs, from the compose model
  local f="$work/model.env"
  rm -f "$f"; "$prod/gen-secrets.sh" --env-file "$f" --domain "$domain" --image-prefix owletly-vm >/dev/null
  printf 'OWLETLY_VERSION=vm\n' >>"$f"
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" --profile mail config --images | sort -u
}

images() {
  log "owletly images: $src_prefix/*:$src_tag retagged owletly-vm/*:vm, the web image with the current Caddyfile"
  local s
  for s in core brain backup; do docker tag "$src_prefix/owletly-$s:$src_tag" "owletly-vm/owletly-$s:vm"; done
  mkdir -p "$work/web"
  cp "$prod/caddy/Caddyfile" "$work/web/Caddyfile"
  printf 'FROM %s/owletly-web:%s\nCOPY Caddyfile /etc/caddy/Caddyfile\nRUN caddy fmt --diff /etc/caddy/Caddyfile >/dev/null && OWLETLY_ACME_EMAIL=ops@example.com caddy adapt --config /etc/caddy/Caddyfile >/dev/null\n' \
    "$src_prefix" "$src_tag" >"$work/web/Dockerfile"
  docker build -q -t owletly-vm/owletly-web:vm "$work/web" >/dev/null
  mapfile -t imgs < <(stack_images)
  for s in "${imgs[@]}"; do docker image inspect "$s" >/dev/null 2>&1 || docker pull -q "$s" >/dev/null; done
  log "loading ${#imgs[@]} images into the VM's Docker (docker save | docker load)"
  docker save "${imgs[@]}" | docker exec -i "$vm" docker load -q
}

install() {
  local ip
  ip="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$vm")"
  log "setup.sh inside the VM (it asks nothing: every answer is an option; the relay-less own mail server, no port 25 checks)"
  docker exec -e OWLETLY_SETUP_TELEGRAM_TOKEN= "$vm" /root/owletly/deploy/prod/setup.sh --yes --domain "$domain" \
    --local-certs --skip-mail-checks --ipv4 "$ip" --holder ana@lumetrix.example=/root/ana.pub \
    --holder rafi@lumetrix.example=/root/rafi.pub --images local --image-prefix owletly-vm --version vm \
    --alert-email oncall@lumetrix.example
}

check() {
  log "status"
  in_vm /opt/owletly/deploy/prod/setup.sh status
  log "smoke test through Caddy (Caddy's own CA)"
  in_vm sh -c "/opt/owletly/deploy/prod/compose.sh exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >/root/caddy-root.crt"
  in_vm runuser -u deploy -- env OWLETLY_SMOKE_CACERT=/root/caddy-root.crt /opt/owletly/deploy/prod/smoke.sh || true
  log "doctor (as root)"
  in_vm /opt/owletly/deploy/prod/doctor.sh --ipv4 "$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$vm")" || true
  log "idle memory under the $mem cap (after 2 minutes)"
  sleep "${OWLETLY_VM_SETTLE:-120}"
  in_vm sh -c 'docker stats --no-stream --format "{{.Name}}\t{{.MemUsage}}" | sed "s/^owletly-//" | sort' | tee "$work/memory.txt"
  in_vm sh -c 'echo "the VM cgroup: $(( $(cat /sys/fs/cgroup/memory.current) / 1048576 )) MiB used of $(( $(cat /sys/fs/cgroup/memory.max) / 1048576 )) MiB; anon $(( $(awk "/^anon / {print \$2}" /sys/fs/cgroup/memory.stat) / 1048576 )) MiB, page cache $(( $(awk "/^file / {print \$2}" /sys/fs/cgroup/memory.stat) / 1048576 )) MiB"' | tee -a "$work/memory.txt"
  echo "memory report: $work/memory.txt"
}

down() {
  log "removing $vm and its volumes"
  docker rm -f "$vm" >/dev/null 2>&1 || true
  docker volume rm "$vm-docker" "$vm-containerd" >/dev/null 2>&1 || true
}

case "${1:-}" in
  up) up ;;
  images) images ;;
  install) install ;;
  check) check ;;
  shell) docker exec -it "$vm" bash ;;
  down) down ;;
  all) up; install || true; images; install; check ;;
  *) sed -n '2,22p' "$0"; exit 2 ;;
esac
