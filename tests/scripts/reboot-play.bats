#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for ansible/ansible_collections/autark8s/host/playbooks/reboot.yml, run by Ansible on this machine: a stub
# systemctl "reboots" by starting an SSH banner on a free port, and a stub autark8s records the unlock.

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
  REBOOT_PORT=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
  export REBOOT_PORT
  cat >"$stubs/systemctl" <<'EOF'
#!/usr/bin/env bash
echo "systemctl $*" >>"$STUB_LOG"
[[ $1 == reboot ]] || exit 0
nohup python3 -c '
import socket, sys
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1])))
s.listen()
while True:
    c, _ = s.accept()
    c.sendall(b"SSH-2.0-stub\r\n")
    c.close()
' "$REBOOT_PORT" >/dev/null 2>&1 </dev/null &
echo $! >"$STUB_LOG.server"
EOF
  cat >"$stubs/autark8s" <<'EOF'
#!/usr/bin/env bash
echo "autark8s $*" >>"$STUB_LOG"
EOF
  chmod +x "$stubs/systemctl" "$stubs/autark8s"
  export PATH=$stubs:$PATH
}

teardown() {
  if [[ -s $STUB_LOG.server ]]; then kill "$(<"$STUB_LOG.server")" 2>/dev/null || true; fi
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
  run ansible-playbook -i "$BATS_TEST_TMPDIR/inventory.yml" autark8s.host.reboot -e reboot_ssh_port="$REBOOT_PORT" "$@"
}

@test "a host whose system is not encrypted reboots and answers, and is never unlocked" {
  reboot false
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  grep -qx 'systemctl reboot' "$STUB_LOG"
  if grep -q '^autark8s' "$STUB_LOG"; then
    cat "$STUB_LOG"; return 1
  fi
}

@test "a host whose system is encrypted is unlocked after the reboot" {
  reboot true
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  grep -qx 'systemctl reboot' "$STUB_LOG"
  grep -q '^autark8s --project .* host unlock host-1$' "$STUB_LOG"
}

@test "the dry run says whether each host would be unlocked, and reboots none" {
  reboot false --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *'"unlock": false'* ]]
  reboot true --check
  [[ "$output" == *'"unlock": true'* ]]
  [ ! -e "$STUB_LOG" ] || ! grep -q 'reboot\|^autark8s' "$STUB_LOG"
}
