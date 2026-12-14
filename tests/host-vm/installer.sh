#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Sourced by tests/host-vm/image and tests/host-vm/install after vm.sh, tree.sh and repo.sh: installs the fixture's
# host on the VM with the install playbook, as a person installs a server.
# The caller sets root, here, cache and HOST_VM_STATE, and picks the VM's shape with vm_variant.
#   install_tree_info           sets installer_tree (AlmaLinux's BaseOS tree, or $HOST_VM_TREE) and treeinfo (its .treeinfo)
#   install_setup               the run's key pair and known_hosts, the VM's blank drives, the tree the playbook runs from,
#                               and that tree's packages, served to the VM (repo.sh)
#   install_host <alma|debian>  starts the VM in that system, run from memory as a rescue system is, runs the install
#                               playbook against it with install_accept_new_host_key, and opens the installed system's root with `autark8s host unlock`;
#                               alma is AlmaLinux's installer, debian the system tests/host-vm/standin-debian builds
#   install_play <log> [options...] [-- ansible-playbook args...]  the install playbook through `autark8s host install`,
#                               with those options, against whatever system the VM runs now
#   install_check               tests/host-vm/check-install, on the VM
#   install_power_off           shuts the installed system down and waits for QEMU to end
# The install's log is $HOST_VM_STATE/install.log. Meanwhile a login as root with an empty password is tried
# every few seconds, and the install fails if one is ever taken.

# shellcheck disable=SC2154 # set by the script that sources this file
install_tree_info() {
  installer_tree=${HOST_VM_TREE:-https://repo.almalinux.org/almalinux/10/BaseOS/x86_64/os}
  treeinfo=$(curl -fsS --retry 3 "$installer_tree/.treeinfo") || vm_die "can't download $installer_tree/.treeinfo"
}

# installer_files: prints the folder with the tree's installer kernel and initrd, downloaded once and checked against .treeinfo.
installer_files() {
  local dir name want
  dir=$cache/installer/$(sha256sum <<<"$installer_tree $treeinfo" | cut -c1-16)
  mkdir -p "$dir"
  for name in vmlinuz initrd.img; do
    want=$(sed -n "s|^images/pxeboot/$name = sha256:||p" <<<"$treeinfo")
    [[ -n $want ]] || vm_die "$installer_tree/.treeinfo has no sha256 for images/pxeboot/$name"
    # Some builds of sha256sum print a missing file's failure on stdout even with --status.
    echo "$want  $dir/$name" | sha256sum --check --status >/dev/null 2>&1 && continue
    curl -fsS --retry 3 -o "$dir/$name.$$" "$installer_tree/images/pxeboot/$name" \
      || vm_die "can't download $installer_tree/images/pxeboot/$name"
    mv "$dir/$name.$$" "$dir/$name"
    echo "$want  $dir/$name" | sha256sum --check --status >/dev/null 2>&1 \
      || vm_die "images/pxeboot/$name does not match its checksum in $installer_tree/.treeinfo"
  done
  find "$cache/installer" -mindepth 1 -maxdepth 1 ! -path "$dir" -mmin +60 -exec rm -rf {} +
  echo "$dir"
}

install_setup() {
  local n files=()
  for tool in curl cpio gzip sha256sum setsid; do
    command -v "$tool" >/dev/null || vm_die "$tool is not installed"
  done
  ssh-keygen -q -t ed25519 -N '' -C host-vm-test -f "$HOST_VM_STATE/id_ed25519"
  : >"$HOST_VM_STATE/known_hosts"
  printf '#!/bin/sh\necho\n' >"$HOST_VM_STATE/askpass"
  chmod +x "$HOST_VM_STATE/askpass"
  for n in "${!HOST_VM_SYSTEM_SERIALS[@]}"; do
    qemu-img create -q -f qcow2 "$HOST_VM_STATE/system$((n + 1)).qcow2" "${HOST_VM_SYSTEM_GIB}G"
    files+=("$HOST_VM_STATE/system$((n + 1)).qcow2")
  done
  vm_prepare "${files[@]}"
  make_tree head WORKTREE
  repo_serve
  repo_build head
}

# standin_alma: the installer's own kernel and initrd, with a kickstart that only waits and takes the run's key.
standin_alma() {
  local dir
  dir=$(installer_files)
  cat >"$HOST_VM_STATE/ks.cfg" <<STANDIN
text
sshpw --username=root --sshkey "$(<"$HOST_VM_STATE/id_ed25519.pub")"
url --url=$installer_tree
%pre
sleep infinity
%end
STANDIN
  # Compressed, because the kernel reads an uncompressed archive only at an offset that is a multiple of four.
  (cd "$HOST_VM_STATE" && echo ks.cfg | cpio --quiet -o -H newc | gzip -1 >ks.cpio.gz && cat "$dir/initrd.img" ks.cpio.gz >standin.img && rm -f ks.cfg ks.cpio.gz)
  standin_kernel=$dir/vmlinuz
  standin_append="inst.ks=file:/ks.cfg inst.repo=$installer_tree inst.sshd inst.text ip=dhcp console=ttyS0,115200"
}

# standin_debian: Debian run from an initramfs, with the run's key and QEMU's resolver added to it.
standin_debian() {
  local dir extra=$HOST_VM_STATE/standin-extra
  dir=$("$here/standin-debian")
  rm -rf "$extra"
  mkdir -p "$extra/root/.ssh" "$extra/etc"
  chmod 700 "$extra/root" "$extra/root/.ssh"
  cp "$HOST_VM_STATE/id_ed25519.pub" "$extra/root/.ssh/authorized_keys"
  chmod 600 "$extra/root/.ssh/authorized_keys"
  echo "nameserver 10.0.2.3" >"$extra/etc/resolv.conf"
  # Compressed, as in standin_alma: the Debian initramfs has whatever length gzip gave it.
  (cd "$extra" && find root etc/resolv.conf | cpio --quiet -o -H newc -R 0:0 | gzip -1 >"$HOST_VM_STATE/extra.cpio.gz")
  cat "$dir/initrd.img" "$HOST_VM_STATE/extra.cpio.gz" >"$HOST_VM_STATE/standin.img"
  rm -rf "$extra" "$HOST_VM_STATE/extra.cpio.gz"
  standin_kernel=$dir/vmlinuz
  standin_append="console=ttyS0,115200"
}

# standin_ssh <command...>: runs a command on the system the VM first boots, which makes a new host key at every boot.
standin_ssh() {
  ssh -F /dev/null -i "$HOST_VM_STATE/id_ed25519" -p "$VM_PORT" -o IdentitiesOnly=yes -o IdentityAgent=none \
    -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o BatchMode=yes \
    -o ConnectTimeout=5 root@127.0.0.1 "$@"
}

# empty_password_login: tries to log in as root with an empty password, and prints a line if that works.
empty_password_login() {
  SSH_ASKPASS=$HOST_VM_STATE/askpass SSH_ASKPASS_REQUIRE=force DISPLAY=none setsid -w ssh -F /dev/null -p "$VM_PORT" \
    -o PubkeyAuthentication=no -o PreferredAuthentications=none,password,keyboard-interactive \
    -o NumberOfPasswordPrompts=1 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
    -o IdentityAgent=none -o ConnectTimeout=5 -o LogLevel=ERROR root@127.0.0.1 'echo EMPTY-PASSWORD-LOGIN' \
    2>/dev/null </dev/null || true
}

install_play() {
  local log=$1 state=$HOST_VM_STATE options=() packages
  shift
  while (($#)) && [[ $1 != -- ]]; do
    options+=("$1")
    shift
  done
  (($# == 0)) || shift
  mapfile -t packages < <(repo_use head)
  cat >"$state/install-connection.yml" <<VARS
ansible_port: $VM_PORT
ansible_ssh_private_key_file: $state/id_ed25519
install_ssh_args: -F /dev/null -o HostName=127.0.0.1 -o IdentitiesOnly=yes -o IdentityAgent=none
install_known_hosts_file: $state/known_hosts
install_known_hosts_name: $HOST_VM_NAME
install_tree: $installer_tree
install_installer_args: console=ttyS0,115200
install_system_args: console=ttyS0,115200 plymouth.enable=0
VARS
  tree_exec "$state/tree-head" ansible install "$HOST_VM_NAME" "${options[@]}" -- \
    -e "@$here/fixture/vars.yml" -e "@$state/install-connection.yml" "${packages[@]}" "$@" >"$log" 2>&1
}

install_host() {
  local standin=$1 state=$HOST_VM_STATE deadline started
  rm -f "$state/stopping" "$state/install.ended"
  "standin_$standin"
  vm_say "starting the VM in $standin, run from memory, which stands in for a rescue system"
  vm_launch -no-reboot -kernel "$standin_kernel" -initrd "$state/standin.img" -append "$standin_append"
  # QEMU would start that kernel again at a reset, so it exits at the install's reboot, and this starts the VM from its drives.
  (
    pid=$(<"$state/qemu.pid")
    while kill -0 "$pid" 2>/dev/null; do sleep 1; done
    [[ ! -d $state || -e $state/stopping ]] || vm_launch
  ) &
  deadline=$((SECONDS + 300))
  until standin_ssh true 2>"$state/standin-ssh.err"; do
    ((SECONDS < deadline)) \
      || vm_fail "the VM's first system did not answer SSH on port $VM_PORT within 300 seconds: $(tail -n 1 "$state/standin-ssh.err")"
    sleep 3
  done
  (
    while [[ -d $state && ! -e $state/install.ended ]]; do
      [[ $(empty_password_login) != *EMPTY-PASSWORD-LOGIN* ]] || touch "$state/empty-password-accepted"
      # sshd's PerSourcePenalties refuse the host's one address once failed logins add up to 15 s, 5 s each: each must lapse first.
      sleep 10
    done
  ) &
  vm_say "running the install playbook"
  started=$SECONDS
  if ! install_play "$state/install.log" --apply -- -e install_accept_new_host_key=true; then
    touch "$state/install.ended"
    tail -n 60 "$state/install.log" >&2
    vm_fail "the install playbook failed (install.log)"
  fi
  touch "$state/install.ended"
  vm_say "the install playbook: done in $((SECONDS - started)) seconds"
  [[ ! -e $state/empty-password-accepted ]] || vm_die "the installer took a login as root with an empty password"
  vm_say "opening the root with autark8s host unlock"
  vm_unlock "$state/tree-head" 2>"$state/unlock.log" || {
    cat "$state/unlock.log" >&2; exit 1
  }
  vm_wait_ssh 300
}

install_check() {
  local ids=() serial
  for serial in "${HOST_VM_SYSTEM_SERIALS[@]}"; do
    ids+=("$(vm_drive_id "$serial")")
  done
  # The script goes as an argument, not on stdin, where a command it runs would read the rest of it.
  vm_ssh "bash -c $(printf '%q' "$(<"$here/check-install")") check-install $HOST_VM_FIRMWARE $(printf '%q' "$HOST_VM_PASSPHRASE") ${ids[*]}" </dev/null >&2 \
    || vm_die "the installed system is not what the install must leave"
}

install_power_off() {
  local qemu n
  touch "$HOST_VM_STATE/stopping"
  qemu=$(<"$HOST_VM_STATE/qemu.pid")
  vm_ssh poweroff || true
  for ((n = 0; n < 150; n++)); do
    kill -0 "$qemu" 2>/dev/null || break
    sleep 0.2
  done
  vm_stop
}
