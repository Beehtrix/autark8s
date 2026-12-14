#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for ansible/ansible_collections/autark8s/host/playbooks/reboot.yml, run by Ansible on this machine: a stub
# systemctl "reboots", a stub ssh-keyscan answers as the host goes down and comes back, and a stub autark8s records the unlock.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  export BATS_TEST_TIMEOUT=120
  ANSIBLE_PYTHON_INTERPRETER=$(command -v python3)
  export ANSIBLE_CONFIG=$BATS_TEST_TMPDIR/ansible.cfg ANSIBLE_LOCAL_TEMP=$BATS_TEST_TMPDIR/tmp ANSIBLE_PYTHON_INTERPRETER
  export ANSIBLE_COLLECTIONS_PATH=$repo/ansible:$repo/ansible/collections ANSIBLE_NOCOLOR=1
  : >"$ANSIBLE_CONFIG"
  stubs=$BATS_TEST_TMPDIR/stubs
  mkdir -p "$stubs"
  export STUB_LOG=$BATS_TEST_TMPDIR/calls
  cat >"$stubs/systemctl" <<'EOF'
#!/usr/bin/env bash
echo "systemctl $*" >>"$STUB_LOG"
[[ $1 == reboot ]] && echo down >"$STUB_LOG.state"
exit 0
EOF
  # The host's key until the reboot, none once, then the key again: the host went down and came back.
  cat >"$stubs/ssh-keyscan" <<'EOF'
#!/usr/bin/env bash
echo "ssh-keyscan $*" >>"$STUB_LOG"
if [[ $(cat "$STUB_LOG.state" 2>/dev/null) == down ]]; then
  echo up >"$STUB_LOG.state"
  exit 0
fi
echo "127.0.0.1 ssh-ed25519 AAAAstub"
EOF
  cat >"$stubs/autark8s" <<'EOF'
#!/usr/bin/env bash
echo "autark8s $*" >>"$STUB_LOG"
EOF
  chmod +x "$stubs/systemctl" "$stubs/ssh-keyscan" "$stubs/autark8s"
  export PATH=$stubs:$PATH
}

# reboot <encrypted: true|false> [ansible-playbook args]: the reboot playbook on one local host whose storage says so.
reboot() {
  local encrypted=$1
  shift
  cat >"$BATS_TEST_TMPDIR/inventory.yml" <<EOF
hosts:
  hosts:
    host-1:
      ansible_connection: local
      ansible_host: 127.0.0.1
      storage: {system: {drives: [d1], encrypted: $encrypted}}
EOF
  run ansible-playbook -i "$BATS_TEST_TMPDIR/inventory.yml" autark8s.host.reboot \
    -e reboot_ssh_port=2222 -e '{"reboot_ssh_args": ["-o", "ProxyJump=bastion"]}' "$@"
}

@test "a host whose system is not encrypted reboots and answers, and is never unlocked" {
  reboot false
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  grep -qx 'systemctl reboot' "$STUB_LOG"
  grep -qx 'ssh-keyscan -T 5 -p 2222 127.0.0.1' "$STUB_LOG"
  if grep -q '^autark8s' "$STUB_LOG"; then
    cat "$STUB_LOG"; return 1
  fi
}

@test "a host whose system is encrypted is unlocked after the reboot, with the extra ssh options" {
  reboot true
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  grep -qx 'systemctl reboot' "$STUB_LOG"
  grep -q '^autark8s --project .* host unlock host-1 -- -o ProxyJump=bastion$' "$STUB_LOG"
}

@test "the dry run says whether each host would be unlocked, and reboots none" {
  reboot false --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *'"unlock": false'* ]]
  reboot true --check
  [[ "$output" == *'"unlock": true'* ]]
  [ ! -e "$STUB_LOG" ] || ! grep -q 'reboot\|^autark8s\|keyscan' "$STUB_LOG"
}
