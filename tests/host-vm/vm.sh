#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Sourced by the host VM test: starts, reaches and stops one QEMU VM.
# The caller sets HOST_VM_STATE, a folder for this VM's disks, keys and logs.
#   vm_variant <name>          the VM's shape: uefi (the default) and uefi-mirror have UEFI firmware and NVMe
#                              drives, bios and bios-mirror have BIOS and virtio drives; a mirror has two system drives
#   vm_drive_id <serial>       the name a drive with that serial has under /dev/disk/by-id on the VM
#   vm_prepare <qcow2...>      the VM's drives: those system drives and two blank data drives
#   vm_launch [qemu args...]   starts QEMU in the background on VM_PORT
#   vm_boot_image <image dir>  a copy-on-write copy of a built image, launched
#   vm_unlock <tree>           opens the encrypted root over SSH with that tree's `autark8s host unlock`
#   vm_wait_ssh <seconds>      waits for the installed system's SSH server
#   vm_reboot <tree>           reboots the installed system with that tree's `autark8s host reboot`, which opens its root again,
#                              and waits until its boot has ended well
#   vm_ssh <command...>        runs a command on the VM as root
#   vm_stop                    stops the VM, if one runs
#   vm_repo_files <root> [path...]  the files of a repo under those paths, NUL-separated: git's list in a
#                                   checkout, every file in a plain copy of one
# The repo's tools (mise) come from $HOST_VM_TOOLS, by default the repo this file is in.
# Every connection to an installed system checks its key against $HOST_VM_STATE/known_hosts.

HOST_VM_NAME=vm-1
# shellcheck disable=SC2034 # read by the scripts that source this file
HOST_VM_PASSPHRASE=host-vm-test-passphrase
HOST_VM_MAC=52:54:00:00:53:01
HOST_VM_DATA_SERIALS=(VMDATA0001 VMDATA0002)
# shellcheck disable=SC2034 # read by the scripts that source this file
HOST_VM_SYSTEM_GIB=14
HOST_VM_DATA_GIB=2
host_vm_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
export HOST_VM_TOOLS=${HOST_VM_TOOLS:-$(cd -- "$host_vm_dir/../.." && pwd -P)}

vm_say() {
  echo "host-vm: $*" >&2
}

vm_die() {
  echo "host-vm: $*" >&2
  exit 1
}

vm_variant() {
  HOST_VM_VARIANT=$1
  case $1 in
    uefi) HOST_VM_FIRMWARE=uefi HOST_VM_BUS=nvme HOST_VM_SYSTEM_SERIALS=(VMSYS0001) ;;
    uefi-mirror) HOST_VM_FIRMWARE=uefi HOST_VM_BUS=nvme HOST_VM_SYSTEM_SERIALS=(VMSYS0001 VMSYS0002) ;;
    bios) HOST_VM_FIRMWARE=bios HOST_VM_BUS=virtio HOST_VM_SYSTEM_SERIALS=(VMSYS0001) ;;
    bios-mirror) HOST_VM_FIRMWARE=bios HOST_VM_BUS=virtio HOST_VM_SYSTEM_SERIALS=(VMSYS0001 VMSYS0002) ;;
    *) vm_die "no variant $1: uefi, uefi-mirror, bios or bios-mirror" ;;
  esac
}
vm_variant uefi

vm_drive_id() {
  if [[ $HOST_VM_BUS == nvme ]]; then
    echo "nvme-QEMU_NVMe_Ctrl_$1"
  else
    echo "virtio-$1"
  fi
}

# vm_fail <message>: the message, the end of the console log, and where the rest is.
vm_fail() {
  echo "host-vm: $*" >&2
  if [[ -s $HOST_VM_STATE/console.log ]]; then
    echo "--- the last lines of the console ($HOST_VM_STATE/console.log):" >&2
    tail -n 25 "$HOST_VM_STATE/console.log" >&2
  fi
  exit 1
}

vm_require() {
  local tool pair
  [[ -r /dev/kvm && -w /dev/kvm ]] \
    || vm_die "/dev/kvm is missing or not usable by $(id -un): the test needs KVM and never falls back to emulation"
  for tool in qemu-system-x86_64 qemu-img ssh ssh-keygen python3; do
    command -v "$tool" >/dev/null || vm_die "$tool is not installed"
  done
  # OVMF's code and its variables, as Fedora and as Debian and Ubuntu package them.
  for pair in /usr/share/edk2/ovmf/OVMF_CODE.fd:/usr/share/edk2/ovmf/OVMF_VARS.fd \
    /usr/share/OVMF/OVMF_CODE_4M.fd:/usr/share/OVMF/OVMF_VARS_4M.fd; do
    if [[ -r ${pair%%:*} && -r ${pair##*:} ]]; then
      VM_OVMF_CODE=${pair%%:*} VM_OVMF_VARS=${pair##*:}
      return
    fi
  done
  vm_die "no UEFI firmware for QEMU: install OVMF (the package edk2-ovmf, or ovmf)"
}

vm_free_port() {
  python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}

# vm_add_drive <name> <qcow2> <serial>: one more drive of the VM, on the variant's bus.
vm_add_drive() {
  local device=nvme
  [[ $HOST_VM_BUS == nvme ]] || device=virtio-blk-pci
  vm_drives+=(-drive "file=$2,if=none,id=$1,format=qcow2" -device "$device,drive=$1,serial=$3")
}

vm_prepare() {
  local n
  vm_require
  mkdir -p "$HOST_VM_STATE"
  [[ $# -eq ${#HOST_VM_SYSTEM_SERIALS[@]} ]] || vm_die "the variant $HOST_VM_VARIANT has ${#HOST_VM_SYSTEM_SERIALS[@]} system drives, not $#"
  [[ $HOST_VM_FIRMWARE == bios || -e $HOST_VM_STATE/vars.fd ]] || cp "$VM_OVMF_VARS" "$HOST_VM_STATE/vars.fd"
  vm_drives=()
  for ((n = 1; n <= $#; n++)); do
    vm_add_drive "system$n" "${!n}" "${HOST_VM_SYSTEM_SERIALS[n - 1]}"
  done
  for n in "${!HOST_VM_DATA_SERIALS[@]}"; do
    qemu-img create -q -f qcow2 "$HOST_VM_STATE/data$n.qcow2" "${HOST_VM_DATA_GIB}G"
    vm_add_drive "data$n" "$HOST_VM_STATE/data$n.qcow2" "${HOST_VM_DATA_SERIALS[n]}"
  done
  VM_PORT=$(vm_free_port)
}

# No drive has a bootindex: UEFI firmware keeps the boot order the install leaves in its variables.
# shellcheck disable=SC2120 # callers may pass QEMU options
vm_launch() {
  local firmware=()
  [[ $HOST_VM_FIRMWARE == bios ]] || firmware=(-drive "if=pflash,format=raw,unit=0,readonly=on,file=$VM_OVMF_CODE"
    -drive "if=pflash,format=raw,unit=1,file=$HOST_VM_STATE/vars.fd")
  qemu-system-x86_64 -name "host-vm-$HOST_VM_NAME" -machine q35,accel=kvm -cpu host -smp 2 -m 4096 \
    -display none -nodefaults -no-user-config "${firmware[@]}" \
    "${vm_drives[@]}" \
    -netdev "user,id=uplink,hostfwd=tcp:127.0.0.1:$VM_PORT-:22" \
    -device "virtio-net-pci,netdev=uplink,mac=$HOST_VM_MAC" \
    -chardev "file,id=console,path=$HOST_VM_STATE/console.log,append=on" -serial chardev:console \
    -daemonize -pidfile "$HOST_VM_STATE/qemu.pid" "$@" \
    || vm_die "QEMU did not start"
}

vm_boot_image() {
  local image=$1
  qemu-img create -q -f qcow2 -b "$image/base.qcow2" -F qcow2 "$HOST_VM_STATE/system.qcow2"
  cp "$image/vars.fd" "$image/known_hosts" "$image/id_ed25519" "$image/id_ed25519.pub" "$HOST_VM_STATE/"
  vm_prepare "$HOST_VM_STATE/system.qcow2"
  # shellcheck disable=SC2119 # no extra QEMU options
  vm_launch
}

# vm_ssh_options: the options every SSH connection to the installed system uses, one per line.
vm_ssh_options() {
  printf '%s\n' -F /dev/null -i "$HOST_VM_STATE/id_ed25519" -p "$VM_PORT" -o HostName=127.0.0.1 \
    -o IdentitiesOnly=yes -o IdentityAgent=none -o HostKeyAlias="$HOST_VM_NAME" \
    -o UserKnownHostsFile="$HOST_VM_STATE/known_hosts" -o GlobalKnownHostsFile=/dev/null -o LogLevel=ERROR
}

vm_ssh() {
  local options
  mapfile -t options < <(vm_ssh_options)
  ssh "${options[@]}" -o StrictHostKeyChecking=yes -o BatchMode=yes -o ConnectTimeout=5 root@127.0.0.1 "$@"
}

vm_unlock() {
  local tree=$1 options deadline=$((SECONDS + 180))
  mapfile -t options < <(vm_ssh_options)
  until vm_ssh test -e /etc/initrd-release 2>/dev/null; do
    ((SECONDS < deadline)) || vm_fail "the VM's initramfs did not answer SSH on port $VM_PORT within 180 seconds"
    sleep 2
  done
  SOPS_AGE_KEY_FILE=$HOST_VM_STATE/age.key tree_exec "$tree" unlock "$HOST_VM_NAME" -- "${options[@]}" >&2 \
    || vm_fail "autark8s host unlock did not open the VM's root"
}

vm_repo_files() {
  local root=$1
  shift
  if [[ $(git -C "$root" rev-parse --show-toplevel 2>/dev/null) == "$root" ]]; then
    git -C "$root" ls-files -z --cached --others --exclude-standard -- "$@"
  elif (($#)); then
    (cd "$root" && find "$@" -type f -print0 2>/dev/null)
  else
    (cd "$root" && find . -path ./.cache -prune -o -type f -printf '%P\0')
  fi
}

vm_wait_ssh() {
  local deadline=$((SECONDS + $1))
  until vm_ssh test ! -e /etc/initrd-release 2>/dev/null; do
    ((SECONDS < deadline)) || vm_fail "the VM's system did not answer SSH on port $VM_PORT within $1 seconds"
    sleep 2
  done
}

vm_reboot() {
  local tree=$1 state options
  vm_say "rebooting the host with autark8s host reboot"
  mapfile -t options < <(vm_ssh_options)
  tree_connection
  python3 -c 'import json, sys; print(json.dumps({"ansible_host": "127.0.0.1", "reboot_ssh_port": int(sys.argv[1]), "reboot_ssh_args": sys.argv[2:]}))' \
    "$VM_PORT" "${options[@]}" >"$HOST_VM_STATE/reboot.json"
  tree_exec "$tree" ansible reboot "$HOST_VM_NAME" --apply -- -e "@$(tree_fixture "$tree")/vars.yml" \
    -e "@$HOST_VM_STATE/connection.yml" -e "@$HOST_VM_STATE/reboot.json" >"$HOST_VM_STATE/reboot.log" 2>&1 || {
      tail -n 40 "$HOST_VM_STATE/reboot.log" >&2
      vm_fail "autark8s host reboot failed ($HOST_VM_STATE/reboot.log)"
    }
  vm_wait_ssh 300
  # SSH answers before the boot has opened the other volumes.
  state=$(vm_ssh systemctl is-system-running --wait 2>/dev/null || true)
  if [[ $state != running ]]; then
    vm_ssh systemctl --failed --no-legend >&2 || true
    vm_die "after the reboot the host's state is '$state', not 'running'"
  fi
}

vm_stop() {
  local pid n
  [[ -n ${HOST_VM_STATE:-} ]] || return 0
  touch "$HOST_VM_STATE/stopping" 2>/dev/null || return 0
  [[ -s $HOST_VM_STATE/qemu.pid ]] || return 0
  pid=$(<"$HOST_VM_STATE/qemu.pid")
  rm -f "$HOST_VM_STATE/qemu.pid"
  [[ $(tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null) == *"host-vm-$HOST_VM_NAME"* ]] || return 0
  kill "$pid" 2>/dev/null || return 0
  for ((n = 0; n < 50; n++)); do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.2
  done
  kill -9 "$pid" 2>/dev/null || true
}
