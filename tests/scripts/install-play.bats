#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for ansible/ansible_collections/autark8s/host/playbooks/install.yml in a TEST-NET fixture repo, with a stub ssh answering from scenarios.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  gfx=$repo/tests/scripts/fixtures/install-guard
  # The repo's pinned tools stay on PATH when HOME moves to the test's folder.
  if command -v mise >/dev/null 2>&1; then eval "$(mise -C "$repo" env -s bash 2>/dev/null)" || true; fi
  fx=$BATS_TEST_TMPDIR/repo
  mkdir -p "$fx"
  cp -R "$repo/fixture-projects/forgejo/topology" "$fx/"
  # The two hosts these tests use are the reference's xeon-w2145 and ryzen-8700, under the names host-1 and host-2.
  rm "$fx/topology/hosts/epyc-7502.yaml" "$fx/topology/hosts/xeon-e3-1275v6.yaml"
  mv "$fx/topology/hosts/xeon-w2145.yaml" "$fx/topology/hosts/host-1.yaml"
  mv "$fx/topology/hosts/ryzen-8700.yaml" "$fx/topology/hosts/host-2.yaml"
  yq -i '.name = "host-1"' "$fx/topology/hosts/host-1.yaml"
  yq -i '.name = "host-2"' "$fx/topology/hosts/host-2.yaml"
  for f in "$fx"/topology/clusters/*.yaml; do
    sed -E -e 's/xeon-w2145|xeon-e3-1275v6/host-1/g' -e 's/ryzen-8700|epyc-7502/host-2/g' "$f" >"$f.new"
    mv "$f.new" "$f"
    yq -i '.hosts |= unique' "$f"
  done
  ln -s "$repo/autark8s-tools" "$fx/autark8s-tools"
  K=$(yq '.admins[].ssh_key' "$repo/fixture-projects/forgejo/autark8s.yaml") yq -n '.admins.example-admin.ssh_key = strenv(K)' >"$fx/autark8s.yaml"
  export AUTARK8S_PROJECT=$fx
  mkdir -p "$fx/ansible"
  (cd "$repo/ansible" && tar --exclude=./collections --exclude='*.sops.yaml' -cf - .) | tar -C "$fx/ansible" -xf -
  ln -s "$repo/ansible/collections" "$fx/ansible/collections"
  mkdir -p "$fx/ansible/inventory/host_vars"
  # TEST-NET addresses (RFC 5737): no real server answers, even without the stub.
  local n=10 f
  for f in "$fx"/topology/hosts/*.yaml; do
    A=192.0.2.$n yq -i '.address = strenv(A) | .libvirt_uri = "qemu+ssh://root@" + strenv(A) + "/system"' "$f"
    n=$((n + 1))
  done
  yq -i '.provider_id = 1234567' "$fx/topology/hosts/host-1.yaml"
  addr1=$(yq '.address' "$fx/topology/hosts/host-1.yaml")

  export HOME=$BATS_TEST_TMPDIR/home TMPDIR=$BATS_TEST_TMPDIR/tmp
  mkdir -p "$HOME/.ssh" "$TMPDIR"
  printf 'operator-known-hosts-line\n' >"$HOME/.ssh/known_hosts"
  export ANSIBLE_LOCAL_TEMP=$BATS_TEST_TMPDIR/ansible-tmp
  unset ANSIBLE_CONFIG ANSIBLE_LOG_PATH
  mkdir -p "$fx/inventory"
  ln -s "$repo/autark8s-tools/lib/inventory" "$fx/inventory/hosts"
  ln -s "$fx/ansible/inventory/host_vars" "$fx/inventory/host_vars"
  ln -s "$fx/ansible/inventory/group_vars" "$fx/inventory/group_vars"
  export ANSIBLE_INVENTORY=$fx/inventory ANSIBLE_COLLECTIONS_PATH=$fx/ansible:$fx/ansible/collections
  export ANSIBLE_VARS_ENABLED=host_group_vars,community.sops.sops ANSIBLE_REMOTE_USER=root ANSIBLE_PIPELINING=True
  export ANSIBLE_FORCE_COLOR=0 ANSIBLE_NOCOLOR=1

  stubs=$BATS_TEST_TMPDIR/stubs
  log=$BATS_TEST_TMPDIR/log
  mkdir -p "$stubs" "$log"
  export STUB_LOG=$log STUB_SSH=unreachable
  cat >"$stubs/ssh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/ssh"
export STUB_SSH_ARGS="$*"
# With $STUB_HOSTS, each server answers from its own scenario, keeps its own state, and has its own settings.
dest=${*: -2:1}
if [[ -d ${STUB_HOSTS:-/nonexistent}/$dest ]]; then
  export STUB_SERVER=$STUB_HOSTS/$dest/server STUB_OBSERVED=$STUB_HOSTS/$dest/obs.json STUB_COMMANDS=$STUB_HOSTS/$dest/commands.json
  # shellcheck disable=SC1091
  [[ ! -f $STUB_HOSTS/$dest/env ]] || source "$STUB_HOSTS/$dest/env"
fi
case $STUB_SSH in
  local) exec /bin/sh -c "${@: -1}" ;;
  scenario)
    # A pty (-tt) merges the remote's stderr into its stdout, as a real ssh does.
    if [[ " $* " == *" -tt "* ]]; then exec python3 -I "$STUB_ANSWER" "$STUB_OBSERVED" "$STUB_COMMANDS" "${@: -1}" 2>&1; fi
    exec python3 -I "$STUB_ANSWER" "$STUB_OBSERVED" "$STUB_COMMANDS" "${@: -1}" ;;
  *) echo "ssh: connect to host port 22: Network is unreachable" >&2; exit 255 ;;
esac
EOF
  for t in scp sftp kexec; do
    printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$*" >> "$STUB_LOG/%s"\nexit 1\n' "$t" >"$stubs/$t"
  done
  chmod +x "$stubs"/*
  export PATH=$stubs:$PATH

  # The play must never call autark8s-robot: this one records a call and fails.
  printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$*" >> "$STUB_LOG/robot"\nexit 1\n' >"$stubs/autark8s-robot"
  chmod +x "$stubs/autark8s-robot"

  # The scenario stub answers each observation command exactly as the play sends it, and refuses anything else.
  export STUB_SERVER=$BATS_TEST_TMPDIR/server
  mkdir -p "$STUB_SERVER"
  export STUB_ANSWER=$BATS_TEST_TMPDIR/answer.py STUB_OBSERVED=$BATS_TEST_TMPDIR/obs.json STUB_COMMANDS=$BATS_TEST_TMPDIR/commands.json
  cat >"$STUB_ANSWER" <<'EOF'
import json, os, re, subprocess, sys
observed, commands, cmd = json.load(open(sys.argv[1]))["commands"], json.load(open(sys.argv[2])), sys.argv[3]
for c in commands:
    if c["cmd"] == cmd:
        out = observed[c["key"]]
        sys.stderr.write(out.get("stderr", ""))
        sys.stderr.flush()
        sys.stdout.write(out["stdout"])
        sys.exit(out["rc"])

# Past the observation: the server as the install changes it. Its state is files in $STUB_SERVER.
server, args, env = os.environ["STUB_SERVER"], os.environ.get("STUB_SSH_ARGS", ""), os.environ.get
state = lambda name: os.path.join(server, name)


def closes(what, limit):
    """Counts a call of one command, and says whether the server closes it: the first $limit calls."""
    path = state(what)
    n = int(open(path).read()) + 1 if os.path.exists(path) else 1
    open(path, "w").write(str(n))
    return n <= int(env(limit, "0"))

mark = lambda name: open(state(name), "a").close()
INSTALLER, NEW, RUNNING = "ssh-ed25519 AAAAinstaller", "ssh-ed25519 AAAAnewsystem", "ssh-ed25519 AAAArunning"

# ssh takes the first StrictHostKeyChecking it is given. Before the jump the old system answers anything
# but a strict check. A connection that checks reaches whatever runs now only when the run's file holds that
# system's key, and one that doesn't check after the jump is recorded.
checking = re.search(r"StrictHostKeyChecking=(\S+)", args)
checking = checking.group(1) if checking else "no"
jumped = os.path.exists(state("jumped"))
if jumped and checking == "no":
    with open(os.path.join(os.environ["STUB_LOG"], "ssh-unchecked"), "a") as f:
        f.write(cmd + "\n")
elif jumped or checking == "yes":
    answers = env("STUB_SYSTEM_KEY", NEW) if os.path.exists(state("released")) else INSTALLER
    answers = answers if jumped else env("STUB_RUNNING_KEY", RUNNING)
    known = re.search(r"UserKnownHostsFile=(\S+)", args)
    try:
        trusted = open(known.group(1)).read()
    except (AttributeError, OSError):
        trusted = ""
    if "autark8s-install %s\n" % answers not in trusted:
        sys.stderr.write("Host key verification failed.\n")
        sys.exit(255)

if cmd == "umask 077; rm -rf /run/autark8s-install; mkdir /run/autark8s-install && cat > /run/autark8s-install/ks.in":
    open(state("ks.in"), "w").write(sys.stdin.read())
elif cmd.startswith("cd /run/autark8s-install && sh -s -- "):
    open(state("prepare.cmd"), "w").write(cmd)
    open(state("prepare.sh"), "w").write(sys.stdin.read())
    if env("STUB_PREPARE") == "fail":
        sys.stderr.write("install: images/pxeboot/vmlinuz does not match its checksum in the tree's .treeinfo\n")
        sys.exit(1)
    if env("STUB_PREPARE") != "nokey":
        print("AUTARK8S-INSTALLER-HOSTKEY " + INSTALLER)
elif " install -y -q " in cmd:
    open(state("packages.cmd"), "a").write(cmd + "\n")
    if os.path.exists(state("ks.in")):
        mark("packages-after-kickstart")
    if env("STUB_PACKAGES") == "fail":
        # The package manager fails, and the command's own fallback runs as the server's shell would run it.
        sys.stderr.write("E: Unable to locate package kexec-tools\n")
        sys.stderr.flush()
        sys.exit(subprocess.call(["sh", "-c", "false " + cmd[cmd.index(" || {"):]]))
elif cmd in ("kexec -e", "echo autark8s-jumped; sleep 1; kexec -e"):
    if env("STUB_JUMP") == "refused":
        # The server refuses the connection before its shell runs: no marker, exit 255.
        sys.stderr.write("ssh: connect to host port 22: Connection refused\n")
        sys.exit(255)
    if cmd.startswith("echo "):
        print("autark8s-jumped")
    if env("STUB_JUMP") == "fail":
        sys.stderr.write("kexec: Nothing has been loaded!\n")
        sys.exit(1)
    if env("STUB_JUMP") != "dropped":
        mark("jumped")
    sys.exit(255)
elif cmd == "kexec -u; rm -rf /run/autark8s-install":
    if env("STUB_REFUSE_CLEANUP") == "1":
        sys.stderr.write("ssh: connect to host port 22: Connection refused\n")
        sys.exit(255)
    mark("removed")
elif cmd == "true":
    if env("STUB_REFUSE_TRUE") == "1":
        # The old system refuses this connection too: the play cannot ask it anything.
        sys.stderr.write("ssh: connect to host port 22: Connection refused\n")
        sys.exit(255)
elif cmd.startswith("test -e /tmp/autark8s-installed -o "):
    # The play's own command runs here, against an installer's files under $STUB_SERVER/installer.
    root, how = state("installer"), env("STUB_INSTALL", "installed")
    for d in ("tmp", "sysroot-tmp", "run"):
        os.makedirs(os.path.join(root, d), exist_ok=True)
    open(os.path.join(root, "run/anaconda.pid"), "w").write("999999999" if how == "terminated" else str(os.getppid()))
    if how in ("installed", "failed", "gone"):
        open(os.path.join(root, "tmp/autark8s-" + how.replace("gone", "failed")), "w").close()
    local = cmd.replace("/mnt/sysroot/tmp/", root + "/sysroot-tmp/").replace("/tmp/autark8s", root + "/tmp/autark8s")
    sys.exit(subprocess.call(["sh", "-c", local.replace("/run/anaconda.pid", root + "/run/anaconda.pid")]))
elif cmd.startswith("if [ -e /tmp/autark8s-installed ]; then echo installed; else echo failed;"):
    if env("STUB_INSTALL") == "gone" or closes("reads", "STUB_CLOSED_READS"):
        sys.exit(255)
    elif env("STUB_INSTALL") == "failed":
        print("failed\n==> /tmp/ks-script-pre.log <==\ninstall: the drive nvme-GONE isn't on the server\n"
              "a line with %s in it\npart pv.system --passphrase=%s" % (env("STUB_LEAK", "nothing"), env("STUB_QUOTED", "nothing")))
    elif env("STUB_INSTALL") == "never":
        print("failed\n==> /tmp/packaging.log <==\nError: nothing provides a-package-the-tree-lacks")
    elif env("STUB_INSTALL") == "terminated":
        print("failed\n==> /tmp/anaconda.log <==\nERR kickstart.parsing: Unknown command: a-word-the-installer-rejects")
    else:
        print("installed")
elif cmd.startswith("tail -n 200 -F /tmp/anaconda.log "):
    # One stream of the installer's logs, which ends at once.
    print("==> /tmp/packaging.log <==\nInstalling a-package-the-stream-saw\na streamed line with %s in it\n"
          "part pv.system --passphrase=%s" % (env("STUB_LEAK", "nothing"), env("STUB_QUOTED", "nothing")))
elif cmd == "cat /mnt/sysroot/etc/ssh/ssh_host_ed25519_key.pub":
    if closes("key-reads", "STUB_CLOSED_KEY_READS"):
        sys.exit(255)
    sys.stdout.write("" if env("STUB_NEW_KEY") == "none" else NEW + " root@host-1\n")
elif cmd == "touch /tmp/autark8s-release":
    mark("released")
    if env("STUB_RELEASE") == "cut":
        sys.exit(255)
elif cmd.startswith("if [ -e /etc/initrd-release ]; then echo initramfs;"):
    print(env("STUB_ANSWERS", "initramfs"))
else:
    with open(os.path.join(os.environ["STUB_LOG"], "ssh-unexpected"), "a") as f:
        f.write(cmd + "\n")
    sys.exit(255)
EOF
}

# scenario <name> [yq expression]: the stub ssh answers from this rendered scenario for the fixture host-1.
scenario() {
  cp "$gfx/$1.json" "$BATS_TEST_TMPDIR/sc.json"
  A=$addr1 yq -i -p json -o json '.nics[0].addrs = [strenv(A) + "/26"] | .gateway = "192.0.2.1"' "$BATS_TEST_TMPDIR/sc.json"
  [ -z "${2:-}" ] || yq -i -p json -o json "$2" "$BATS_TEST_TMPDIR/sc.json"
  python3 -I "$gfx/render.py" "$BATS_TEST_TMPDIR/sc.json" >"$STUB_OBSERVED"
  python3 -I "$repo/ansible/ansible_collections/autark8s/host/plugins/filter/install_guard.py" --commands "$gfx/host-1.declared.json" >"$STUB_COMMANDS"
  export STUB_SSH=scenario
}

# scenario_mirror: the stub ssh answers from the rendered host-2-rescue scenario, and the fixture repo's host-2
# becomes the mirrored host of host-2.declared.json: its system on an array of two HDDs.
scenario_mirror() {
  local host=host-2 file=$fx/topology/hosts/host-2.yaml
  addr_mirror=192.0.2.50
  cp "$fx/topology/hosts/host-1.yaml" "$file"
  A=$addr_mirror yq -i '.name = "host-2" | .provider_id = 2345678 | .address = strenv(A)
    | .libvirt_uri = "qemu+ssh://root@" + strenv(A) + "/system" | .hardware.uplink.mac = "00:00:5e:00:53:02"
    | .hardware.drives = [] | del(.storage)' "$file"
  yq -p json -o yaml '{"storage": .storage, "hardware": {"drives": [.hardware_drives[] | {"id": ., "capacity_gib": 5589, "type": "hdd", "model": "HDD"}]}}' \
    "$gfx/host-2.declared.json" >"$BATS_TEST_TMPDIR/mirror-parts.yaml"
  P=$BATS_TEST_TMPDIR/mirror-parts.yaml yq -i '. *= load(strenv(P))' "$file"
  cp "$gfx/host-2-rescue.json" "$BATS_TEST_TMPDIR/sc.json"
  A=$addr_mirror yq -i -p json -o json '.nics[0].addrs = [strenv(A) + "/26"] | .gateway = "192.0.2.1"' "$BATS_TEST_TMPDIR/sc.json"
  python3 -I "$gfx/render.py" "$BATS_TEST_TMPDIR/sc.json" >"$STUB_OBSERVED"
  python3 -I "$repo/ansible/ansible_collections/autark8s/host/plugins/filter/install_guard.py" --commands "$gfx/host-2.declared.json" >"$STUB_COMMANDS"
  printf 'luks_passphrase: correct-horse-battery-staple\n' >"$fx/ansible/inventory/host_vars/$host.yml"
  export STUB_SSH=scenario
}

# passphrase <value>: the fixture host-1's luks_passphrase, as a plain host variable.
passphrase() {
  V=$1 yq -n -o yaml '.luks_passphrase = strenv(V)' >"$fx/ansible/inventory/host_vars/host-1.yml"
}

# snapshot: every file under HOME except Ansible's own folder, with its checksum.
snapshot() { (cd "$HOME" && find . -path ./.ansible -prune -o -type f -print0 | sort -z | xargs -0 -r sha256sum); }

# play <args>...: runs the real install playbook of the fixture's collection.
play() {
  cd "$fx/ansible" || return
  run ansible-playbook autark8s.host.install "$@"
  cd - >/dev/null
}

# untouched: no ssh connection was attempted, and autark8s-robot was never called.
untouched() {
  if [ -s "$log/ssh" ]; then
    echo "ssh was called:"
    cat "$log/ssh"; return 1
  fi
  if [ -s "$log/robot" ]; then
    echo "robot was called:"
    cat "$log/robot"; return 1
  fi
}

# refused_no_host: the run failed because it names no host, before any connection.
refused_no_host() {
  set -- "No host is named"
  [ "$status" -ne 0 ] || {
    echo "the run passed"
    echo "$output"; return 1
  }
  [[ "$output" == *"$1"* ]] || {
    echo "expected: $1"
    echo "$output"; return 1
  }
  [[ "$output" == *"Nothing was contacted."* ]] || {
    echo "not refused for naming no host"
    echo "$output"; return 1
  }
  untouched
}

# nothing_destructive: no task of the jump started, nothing was sent to the server, and autark8s-robot was never called.
nothing_destructive() {
  if [[ $output == *"TASK [autark8s.host.install : Refuse to jump without this run's guard verdict]"* ]]; then
    echo "a task past the guard ran:"
    echo "$output"; return 1
  fi
  if [ -s "$log/ssh-unexpected" ]; then
    echo "a command beyond the observation was sent:"
    cat "$log/ssh-unexpected"; return 1
  fi
  if [ -s "$log/scp" ] || [ -s "$log/sftp" ]; then
    echo "a file was sent"; return 1
  fi
  if [ -s "$log/robot" ]; then
    echo "robot was called:"
    cat "$log/robot"; return 1
  fi
}

@test "no host: a run with no limit refuses every host before any connection, as a dry run too" {
  play
  refused_no_host
  play --check
  refused_no_host
}

@test "limit: an unreachable host goes no further than the observation" {
  play --limit host-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"UNREACHABLE"* ]]
  [[ "$output" == *"observation root failed with exit code 255: findmnt -n -o SOURCE,FSTYPE /"* ]]
  [[ "$output" == *"Nothing was changed."* ]]
  grep -q "$addr1" "$log/ssh"
  nothing_destructive
}

@test "limit: only the hosts the limit names are contacted" {
  play --limit host-1 --check
  [ "$status" -ne 0 ]
  [[ "$output" == *"UNREACHABLE"* ]]
  grep -q "$addr1" "$log/ssh"
  if grep -v "$addr1" "$log/ssh" | grep -q .; then
    echo "another host was contacted"
    cat "$log/ssh"; return 1
  fi
  nothing_destructive
}

@test "a host with no key in the operator's known_hosts: the observation trusts the running system's key for this run only" {
  play --limit host-1 --check
  [[ "$(cat "$log/ssh")" == *"GlobalKnownHostsFile=/dev/null"* ]]
  [[ "$(cat "$log/ssh")" == *"StrictHostKeyChecking=accept-new"* ]]
  if grep -q -- "UserKnownHostsFile=$HOME/.ssh/known_hosts" "$log/ssh"; then
    echo "used the operator's file"; return 1
  fi
  [ "$(cat "$HOME/.ssh/known_hosts")" = operator-known-hosts-line ]
  file=$(grep -o 'UserKnownHostsFile=[^ ]*' "$log/ssh" | head -1 | cut -d= -f2)
  [[ $file == "$TMPDIR"/* ]]
  [ ! -e "$file" ]
}

@test "start-at: starting at the include gathers facts on every host first, then refuses a run that names no host" {
  play --start-at-task "Install the named hosts"
  [ "$status" -ne 0 ]
  [[ "$output" == *"TASK [Gathering Facts]"*"UNREACHABLE"* ]]
  nothing_destructive
  # The stub ssh runs fact gathering on this machine.
  : >"$log/ssh"
  STUB_SSH=local play --start-at-task "Install the named hosts" -e ansible_python_interpreter="$(command -v python3)"
  [ "$status" -ne 0 ]
  [[ "$output" == *"No host is named"*"Nothing was contacted."* ]]
  [ ! -s "$log/robot" ]
  nothing_destructive
}

@test "start-at: naming a task inside the include runs nothing, on any host" {
  for task in "Jump into the installer" "Observe the server, read only" "Refuse before any change"; do
    : >"$log/ssh"
    play --start-at-task "$task" --limit host-1
    [[ "$output" == *"No matching task \"$task\" found. Note: --start-at-task can only follow static includes."* ]]
    nothing_destructive
    untouched
  done
}

@test "tags: --tags skips the whole include; --skip-tags runs it whole, the check for a named host first" {
  play --tags x --limit host-1
  untouched
  nothing_destructive
  play --skip-tags always
  refused_no_host
  play --tags untagged
  refused_no_host
  play --tags all --skip-tags x
  refused_no_host
}

@test "check changes nothing: the dry run reads the server, prints the plan with the kickstart, and writes nothing" {
  scenario host-1-rescue-with-signatures
  passphrase correct-horse-battery-staple
  before=$(snapshot)
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ "$(snapshot)" = "$before" ]
  [ ! -s "$log/ssh-unexpected" ] || {
    echo "unexpected remote commands:"
    cat "$log/ssh-unexpected"; return 1
  }
  [ "$(wc -l <"$log/ssh")" -eq "$(yq -p json 'length' "$STUB_COMMANDS")" ]
  [[ "$output" == *'"device": "/dev/nvme1n1"'* ]]
  [[ "$output" == *'"installer": "https://repo.almalinux.org/almalinux/10/BaseOS/x86_64/os"'* ]]
  [[ "$output" == *"ifname=inst0:00:00:5e:00:53:01 ip=$addr1::192.0.2.1:255.255.255.192:host-1:inst0:none nameserver=192.0.2.53 nameserver=192.0.2.54 systemd.gpt_auto=0"* ]]
  [[ "$output" == *"\"rootpw --iscrypted '*'\""* ]]
  [[ "$output" == *'"system_drives=(nvme-EXAMPLE_NVME_960GB_S0000001)"'* ]]
  [[ "$output" == *'"firmware=uefi"'* ]]
  [[ "$output" == *'"host_name=host-1"'* ]]
  [[ "$output" == *'"other_drives=(nvme-EXAMPLE_NVME_960GB_S0000002)"'* ]]
  [[ "$output" == *"luks_options='--encrypted --luks-version=luks2 --passphrase="*"<luks_passphrase, not shown>"* ]]
  [[ "$output" == *'"earlier_order=0004,0002"'* ]]
  [[ "$output" == *"listed by the clusters: ci, observability, production"* ]]
  [[ "$output" == *"signature on the system drive: LVM2_member on /dev/nvme1n1p3"* ]]
  [[ "$output" == *"volume group system on /dev/nvme1n1p3: destroyed"* ]]
  [[ "$output" == *"vms is declared on this drive: what it holds now is erased, and the storage role makes vms after the install"* ]]
  [[ "$output" == *"erased: nvme-EXAMPLE_NVME_960GB_S0000002 (/dev/nvme0n1)"* ]]
  [[ "$output" == *"Dry run: nothing was changed."* ]]
  [[ "$output" != *"correct-horse-battery-staple"* ]]
  nothing_destructive
}

@test "the kickstart carries the collection's autark8s key and repository; a test's repository and key take their place" {
  scenario host-1-rescue-with-signatures
  passphrase correct-horse-battery-staple
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *"autark8s_key='-----BEGIN PGP PUBLIC KEY BLOCK-----"* ]]
  [[ "$output" == *'baseurl=https://rpm.autark8s.org/almalinux/$releasever/$basearch/'* ]]
  [[ "$output" == *'"gpgcheck=1"'*'"repo_gpgcheck=1"'* ]]
  echo "a key made for a test" >"$BATS_TEST_TMPDIR/test.key"
  play --limit host-1 --check -e autark8s_repo_url=http://192.0.2.80:8000 -e "autark8s_repo_key=$BATS_TEST_TMPDIR/test.key"
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *"autark8s_key='a key made for a test'"* ]]
  [[ "$output" == *'baseurl=http://192.0.2.80:8000/almalinux/$releasever/$basearch/'* ]]
  [[ "$output" != *"rpm.autark8s.org"* ]]
}

@test "the dry run of a host running its installed system with VMs passes: the root and mounts are information, the VMs a warning" {
  scenario host-1-installed
  passphrase correct-horse-battery-staple
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *'"refusals": []'* ]]
  [[ "$output" == *'"warnings": ['*"2 VMs run on the server (qemu-system-x86): the install ends them"* ]]
  [[ "$output" == *'"information": ['*"/ is /dev/mapper/system-root, a block device: the server runs an installed system"* ]]
  [[ "$output" == *'"information": ['*"/dev/nvme1n1p2 is mounted at /boot"* ]]
  [[ "$output" == *"Dry run: nothing was changed. To install host-1, run again with --apply and, for the warning, --yes."* ]]
  [ ! -s "$log/ssh-unexpected" ]
  nothing_destructive
}

@test "the dry run prints every refusal together, under refusals" {
  scenario host-1-rescue '.kexec_disabled = true | .tools_missing = ["curl"]'
  passphrase correct-horse-battery-staple
  play --limit host-1 --check
  [ "$status" -ne 0 ]
  [[ "$output" == *'"refusals": ['*"G2 running system: curl isn't on the server"*"G2 running system: the kernel has kexec switched off: kernel.kexec_load_disabled is 1"*'"warnings": []'* ]]
  [[ "$output" == *"Nothing was changed."* ]]
  [ ! -s "$log/ssh-unexpected" ]
  nothing_destructive
}

@test "the dry run refuses a missing or invalid passphrase as the real run does" {
  scenario host-1-rescue
  play --limit host-1 --check
  [ "$status" -ne 0 ]
  [[ "$output" == *"G4 target: the root is encrypted and luks_passphrase isn't set"* ]]
  passphrase "short-secret"
  play --limit host-1 --check
  [ "$status" -ne 0 ]
  [[ "$output" == *"G4 target: luks_passphrase is shorter than 20 characters"* ]]
  [[ "$output" != *"short-secret"* ]]
  passphrase "correct-horse-battery-staple"
  play --limit host-1 -e luks_passphrase=short-secret
  [ "$status" -ne 0 ]
  [[ "$output" == *"G4 target: luks_passphrase is shorter than 20 characters"* ]]
  nothing_destructive
}

@test "the dry run of a server that booted with BIOS shows a kickstart for BIOS, with no change to boot entries" {
  scenario host-1-rescue '.firmware = "bios" | .boot_order = null'
  passphrase correct-horse-battery-staple
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *'"firmware=bios"'* ]]
  [[ "$output" != *"earlier_order="* ]]
  [[ "$output" != *"efibootmgr"* ]]
  [[ "$output" == *"Dry run: nothing was changed."* ]]
  nothing_destructive
}

@test "a tool's warning on stderr doesn't refuse the dry run: the observation runs without a pty" {
  scenario host-1-rescue-with-signatures '.stderr = {"pvs": "  WARNING: File descriptor 3 (pipe:[1]) leaked on pvs invocation.\n", "lsblk": "lsblk: warning\n"}'
  passphrase correct-horse-battery-staple
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *"volume group system on /dev/nvme1n1p3: destroyed"* ]]
}

@test "the dry run of a mirrored host shows both target drives, and a kickstart that names both in the host file's order" {
  scenario_mirror
  play --limit host-2 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ ! -s "$log/ssh-unexpected" ] || {
    echo "unexpected remote commands:"
    cat "$log/ssh-unexpected"; return 1
  }
  [[ "$output" == *'"targets"'* ]]
  [[ "$output" == *'"id": "ata-EXAMPLE_HDD_6TB_S0000001"'* ]]
  [[ "$output" == *'"device": "/dev/sdb"'* ]]
  [[ "$output" == *'"id": "ata-EXAMPLE_HDD_6TB_S0000002"'* ]]
  [[ "$output" == *'"device": "/dev/sda"'* ]]
  [[ "$output" == *'"system_drives=(ata-EXAMPLE_HDD_6TB_S0000001 ata-EXAMPLE_HDD_6TB_S0000002)"'* ]]
  [[ "$output" == *'"other_drives=()"'* ]]
  [[ "$output" == *"Dry run: nothing was changed."* ]]
  nothing_destructive
}

sentinel=correct-horse-battery-staple

# yes: what autark8s-ansible passes for --yes.
yes='{"autark8s_yes": true}'

# real_run [args]: the install of host-1 for real, against the stub server, with one-second waits.
real_run() { real_run_of host-1 "$@"; }

# real_run_of <limit> [args]: the install of the hosts the limit names, for real.
real_run_of() {
  local limit=$1
  shift
  play --limit "$limit" -e install_installer_wait=1 -e install_install_wait=1 \
    -e install_reboot_wait=1 -e install_read_wait=1 "$@"
}

# not_installed: the run failed, the installer was never told to reboot, and the operator's known_hosts is as it was.
not_installed() {
  [ "$status" -ne 0 ] || {
    echo "the run passed"
    echo "$output"; return 1
  }
  [ ! -e "$STUB_SERVER/released" ] || {
    echo "the installer was released"; return 1
  }
  [ "$(cat "$HOME/.ssh/known_hosts")" = operator-known-hosts-line ]
  [[ "$output" != *"$sentinel"* ]]
}

@test "a real run sends the kickstart to the server's memory, jumps, follows the install, and writes the new host's key to known_hosts" {
  scenario host-1-rescue
  passphrase "$sentinel"
  real_run
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ ! -s "$log/ssh-unexpected" ] || {
    echo "unexpected remote commands:"
    cat "$log/ssh-unexpected"; return 1
  }
  ks=$STUB_SERVER/ks.in
  grep -qx "rootpw --iscrypted '\*'" "$ks"
  grep -q '^sshpw --username=root --sshkey "ssh-' "$ks"
  grep -q '^sshkey --username=root "ssh-' "$ks"
  grep -qx '@INSTALLER_HOST_KEY@' "$ks"
  grep -qx "luks_options='--encrypted --luks-version=luks2 --passphrase=$sentinel'" "$ks"
  grep -qx 'system_drives=(nvme-EXAMPLE_NVME_960GB_S0000001)' "$ks"
  grep -qx 'earlier_order=0004,0002' "$ks"
  grep -qx 'logvol / --vgname=system --name=root --fstype=xfs --percent=100' "$ks"
  [[ "$(cat "$STUB_SERVER/prepare.cmd")" == *"sh -s -- https://repo.almalinux.org/almalinux/10/BaseOS/x86_64/os 'ifname=inst0:00:00:5e:00:53:01 ip=$addr1::192.0.2.1:255.255.255.192:host-1:inst0:none nameserver=192.0.2.53 nameserver=192.0.2.54 systemd.gpt_auto=0'" ]]
  cmp -s "$STUB_SERVER/prepare.sh" "$repo/ansible/ansible_collections/autark8s/host/roles/install/files/prepare-jump.sh" || [ "$(cat "$STUB_SERVER/prepare.sh")" = "$(cat "$repo/ansible/ansible_collections/autark8s/host/roles/install/files/prepare-jump.sh")" ]
  [ -e "$STUB_SERVER/jumped" ]
  [ -e "$STUB_SERVER/released" ]
  [ ! -e "$STUB_SERVER/packages.cmd" ] || {
    echo "a package was installed on a server that has every tool:"
    cat "$STUB_SERVER/packages.cmd"; return 1
  }
  [ "$(cat "$HOME/.ssh/known_hosts")" = "operator-known-hosts-line
$addr1 ssh-ed25519 AAAAnewsystem" ]
  [[ "$output" == *"host-1 is installed, and its initramfs waits for the passphrase"*"autark8s-unlock host-1"* ]]
  [[ "$output" != *"$sentinel"* ]]
  [ ! -s "$log/robot" ]
  [ ! -s "$log/scp" ]
  [ ! -s "$log/sftp" ]
  if ls "$TMPDIR"/*.known_hosts* >/dev/null 2>&1; then
    echo "the run's known_hosts file is left"; return 1
  fi
}

@test "a real run on a mirrored host jumps with a kickstart that names every drive of the mirror" {
  scenario_mirror
  play --limit host-2 -e "luks_passphrase=$sentinel" -e install_installer_wait=1 \
    -e install_install_wait=1 -e install_reboot_wait=1
  [ "$status" -eq 0 ] || {
    echo "$output" | tail -n 30; return 1
  }
  grep -qx 'system_drives=(ata-EXAMPLE_HDD_6TB_S0000001 ata-EXAMPLE_HDD_6TB_S0000002)' "$STUB_SERVER/ks.in"
  [ -e "$STUB_SERVER/jumped" ]
  [ -e "$STUB_SERVER/released" ]
}

@test "secret never in output: at -vvvv --diff, the passphrase is in no output and in no file but the kickstart in the server's memory" {
  scenario host-1-rescue
  passphrase "$sentinel"
  real_run -vvvv --diff
  [ "$status" -eq 0 ] || {
    echo "$output" | tail -n 30; return 1
  }
  [[ "$output" != *"$sentinel"* ]]
  hits=$(grep -rlF -- "$sentinel" "$BATS_TEST_TMPDIR" | grep -v -e "^$fx/ansible/inventory/host_vars/" -e "^$STUB_SERVER/ks.in$" || true)
  [ -z "$hits" ] || {
    echo "the passphrase is in: $hits"; return 1
  }
  # A module sent as a file holds its arguments; the kickstart's goes down a pipe.
  sent=$(awk '/^TASK \[autark8s\.host\.install : Send the kickstart/ { on = 1; next } /^TASK \[/ { on = 0 } on' <<<"$output")
  [ -n "$sent" ]
  [[ "$sent" != *AnsiballZ* ]] || {
    echo "the task that sends the kickstart wrote its module to the controller's disk"; return 1
  }
}

@test "a real run on a host with running VMs halts before any change, and says to run again with --yes" {
  scenario host-1-installed
  passphrase "$sentinel"
  real_run
  not_installed
  [[ "$output" == *"2 VMs run on the server (qemu-system-x86): the install ends them. Nothing was changed. To install host-1 all the same, run the same command again with --yes."* ]]
  [ ! -e "$STUB_SERVER/ks.in" ]
  nothing_destructive
}

@test "with --yes, a host running its installed system with VMs is installed" {
  scenario host-1-installed
  passphrase "$sentinel"
  real_run -e "$yes"
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ -e "$STUB_SERVER/jumped" ]
  [ -e "$STUB_SERVER/released" ]
  [[ "$output" == *"host-1 is installed"* ]]
}

@test "--yes overrides no refusal: a kernel with kexec switched off is not installed" {
  scenario host-1-rescue '.kexec_disabled = true'
  passphrase "$sentinel"
  real_run -e "$yes"
  not_installed
  [[ "$output" == *"G2 running system: the kernel has kexec switched off: kernel.kexec_load_disabled is 1"*"Nothing was changed."* ]]
  nothing_destructive
}

# two_hosts [yq expression]: host-1, its scenario changed by the expression, and the mirrored host-2 each answer
# from their own scenario and keep their own state, under $STUB_HOSTS/<address>.
two_hosts() {
  export STUB_HOSTS=$BATS_TEST_TMPDIR/hosts
  scenario host-1-rescue "${1:-}"
  mkdir -p "$STUB_HOSTS/$addr1/server"
  mv "$STUB_OBSERVED" "$STUB_COMMANDS" "$STUB_HOSTS/$addr1/"
  scenario_mirror
  mkdir -p "$STUB_HOSTS/$addr_mirror/server"
  mv "$STUB_OBSERVED" "$STUB_COMMANDS" "$STUB_HOSTS/$addr_mirror/"
  passphrase "$sentinel"
}

# only_host_2_installed: the run failed, host-1 never jumped or was not released, and host-2 was installed and proven.
only_host_2_installed() {
  [ "$status" -ne 0 ] || {
    echo "the run passed"
    echo "$output"; return 1
  }
  [ ! -e "$STUB_HOSTS/$addr1/server/released" ] || {
    echo "host-1's installer was released"; return 1
  }
  [ -e "$STUB_HOSTS/$addr_mirror/server/jumped" ] && [ -e "$STUB_HOSTS/$addr_mirror/server/released" ] || {
    echo "host-2 was not installed"
    echo "$output"; return 1
  }
  [ "$(cat "$HOME/.ssh/known_hosts")" = "operator-known-hosts-line
$addr_mirror ssh-ed25519 AAAAnewsystem" ]
  [[ "$output" == *"host-2 is installed"* ]]
  [[ "$output" != *"host-1 is installed"* ]]
  [[ "$output" != *"$sentinel"* ]]
}

@test "two hosts in one run are each installed, and each host's key is written to known_hosts" {
  two_hosts
  real_run_of host-1,host-2
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ ! -s "$log/ssh-unexpected" ] || {
    echo "unexpected remote commands:"
    cat "$log/ssh-unexpected"; return 1
  }
  for a in "$addr1" "$addr_mirror"; do
    [ -e "$STUB_HOSTS/$a/server/jumped" ]
    [ -e "$STUB_HOSTS/$a/server/released" ]
  done
  grep -qx 'system_drives=(nvme-EXAMPLE_NVME_960GB_S0000001)' "$STUB_HOSTS/$addr1/server/ks.in"
  grep -qx 'system_drives=(ata-EXAMPLE_HDD_6TB_S0000001 ata-EXAMPLE_HDD_6TB_S0000002)' "$STUB_HOSTS/$addr_mirror/server/ks.in"
  [ "$(sort "$HOME/.ssh/known_hosts")" = "$(printf '%s\n' "$addr1 ssh-ed25519 AAAAnewsystem" "$addr_mirror ssh-ed25519 AAAAnewsystem" operator-known-hosts-line | sort)" ]
  [[ "$output" == *"host-1 is installed"* ]]
  [[ "$output" == *"host-2 is installed"* ]]
  [[ "$output" != *"$sentinel"* ]]
  if ls "$TMPDIR"/*.known_hosts* "$TMPDIR"/*.install-log* >/dev/null 2>&1; then
    echo "a file of the run is left"; return 1
  fi
}

@test "a host that is refused leaves the other host of the run to be installed" {
  two_hosts '.kexec_disabled = true'
  real_run_of host-1,host-2
  only_host_2_installed
  [[ "$output" == *"the kernel has kexec switched off"* ]]
  [ ! -e "$STUB_HOSTS/$addr1/server/ks.in" ]
}

@test "a host that halts for its running VMs leaves the other host of the run to be installed" {
  two_hosts '.processes = ["qemu-kvm"]'
  real_run_of host-1,host-2
  only_host_2_installed
  [[ "$output" == *"1 VM runs on the server (qemu-kvm): the install ends it. Nothing was changed. To install host-1 all the same"* ]]
  [ ! -e "$STUB_HOSTS/$addr1/server/ks.in" ]
}

@test "a host whose install fails leaves the other host of the run to be installed" {
  two_hosts
  echo 'export STUB_INSTALL=failed' >"$STUB_HOSTS/$addr1/env"
  real_run_of host-1,host-2
  only_host_2_installed
  [[ "$output" == *"The install failed, and the server stays in the installer"* ]]
}

@test "a real run installs the packages of the missing tools first, with the server's package manager, and then jumps" {
  scenario host-1-rescue '.tools_missing = ["kexec", "ssh-keygen"] | .package_managers = ["apt-get"]'
  passphrase "$sentinel"
  real_run
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *"kexec, ssh-keygen aren't on the server: the install adds kexec-tools, openssh-client with apt-get"* ]]
  [ "$(wc -l <"$STUB_SERVER/packages.cmd")" -eq 1 ]
  [[ "$(cat "$STUB_SERVER/packages.cmd")" == "export DEBIAN_FRONTEND=noninteractive; apt-get update -q && apt-get install -y -q kexec-tools openssh-client ||"* ]]
  [ ! -e "$STUB_SERVER/packages-after-kickstart" ]
  [ -e "$STUB_SERVER/jumped" ]
  rm -rf "$STUB_SERVER" && mkdir "$STUB_SERVER"
  scenario host-1-rescue '.tools_missing = ["cpio"] | .package_managers = ["dnf"]'
  # The first run wrote the installed system's key to known_hosts; this one starts from a rescue system.
  real_run -e install_accept_new_host_key=true
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$(cat "$STUB_SERVER/packages.cmd")" == "dnf install -y -q cpio ||"* ]]
  [ -e "$STUB_SERVER/jumped" ]
}

@test "packages that can't be installed stop the run before the kickstart is sent, and the drives are left alone" {
  scenario host-1-rescue '.tools_missing = ["kexec"] | .package_managers = ["apt-get"]'
  passphrase "$sentinel"
  STUB_PACKAGES=fail real_run
  not_installed
  [[ "$output" == *"The jump was not prepared:"*"Unable to locate package kexec-tools"*"apt-get could not install kexec-tools"* ]]
  [[ "$output" == *"No drive of the server was erased. The running system may have got the packages the plan named."* ]]
  [ ! -e "$STUB_SERVER/ks.in" ]
  [ ! -e "$STUB_SERVER/jumped" ]
}

@test "the dry run of a server that lacks a tool names the packages in the plan and installs nothing" {
  scenario host-1-rescue '.tools_missing = ["kexec"] | .package_managers = ["apt-get"]'
  passphrase "$sentinel"
  play --limit host-1 --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$output" == *"kexec isn't on the server: the install adds kexec-tools with apt-get"* ]]
  [ "$(wc -l <"$log/ssh")" -eq "$(yq -p json 'length' "$STUB_COMMANDS")" ]
  [ ! -e "$STUB_SERVER/packages.cmd" ]
  nothing_destructive
}

@test "a jump that can't be prepared leaves the drives alone: the kickstart is removed from the server, and nothing jumps" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_PREPARE=fail real_run
  not_installed
  [[ "$output" == *"does not match its checksum"* ]]
  [[ "$output" == *"No drive of the server was erased."* ]]
  [[ "$output" != *"the packages the plan named"* ]]
  [ -e "$STUB_SERVER/removed" ]
  [ ! -e "$STUB_SERVER/jumped" ]
  STUB_PREPARE=nokey real_run
  not_installed
  [[ "$output" == *"no AUTARK8S-INSTALLER-HOSTKEY line"* ]]
  [ ! -e "$STUB_SERVER/jumped" ]
}

@test "a jump that doesn't happen is cleaned up: the kickstart is removed and the installer unloaded, at once" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_JUMP=fail real_run
  not_installed
  [[ "$output" == *"kexec did not start the installer (exit code 1)"*"Nothing has been loaded"* ]]
  [ -e "$STUB_SERVER/removed" ]
  rm "$STUB_SERVER/removed"
  # The connection ends as after a jump, but the old system still answers.
  STUB_JUMP=dropped real_run -e install_installer_wait=600
  not_installed
  [[ "$output" == *"The server did not jump"* ]]
  [ -e "$STUB_SERVER/removed" ]
  [[ "$output" != *"Wait for the installer's SSH server"* ]]
}

@test "a connection refused before the shell runs is not read as a jump, and says so" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_JUMP=refused real_run -e install_installer_wait=600
  not_installed
  [[ "$output" == *"The connection was refused before the server ran the jump (exit code 255), and its old system still answers: kexec never ran and the server did not jump."* ]]
  [[ "$output" != *"Wait for the installer's SSH server"* ]]
  [[ "$output" != *"Host key for autark8s-install has changed"* ]]
  [ ! -e "$STUB_SERVER/jumped" ]
  [ -e "$STUB_SERVER/removed" ]
}

@test "a refusal whose old system does not answer either is not read as a jump: the play says it cannot tell" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_JUMP=refused STUB_REFUSE_TRUE=1 real_run -e install_installer_wait=600
  not_installed
  [[ "$output" == *"this play cannot tell whether the server jumped"* ]]
  [[ "$output" != *"No drive of the server was erased."* ]]
  [[ "$output" != *"Wait for the installer's SSH server"* ]]
  [ ! -e "$STUB_SERVER/jumped" ]
}

@test "a cleanup that is refused too says the kickstart is still on the server, and names the command" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_JUMP=dropped STUB_REFUSE_CLEANUP=1 real_run -e install_installer_wait=600
  not_installed
  [[ "$output" == *"The kickstart could not be removed from"*"rm -rf /run/autark8s-install"* ]]
  [[ "$output" != *"The kickstart was removed from its memory"* ]]
  [ ! -e "$STUB_SERVER/removed" ]
}

@test "the checks of the installer's and the new system's key hold when the environment turns host key checking off" {
  scenario host-1-rescue
  passphrase "$sentinel"
  ANSIBLE_HOST_KEY_CHECKING=False real_run
  [ "$status" -eq 0 ] || {
    echo "$output" | tail -n 30; return 1
  }
  [ ! -s "$log/ssh-unchecked" ] || {
    echo "unchecked after the jump:"
    cat "$log/ssh-unchecked"; return 1
  }
}

@test "a failed install is not rebooted: the installer's last lines are shown, without a line that holds the passphrase" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_INSTALL=failed STUB_LEAK=$sentinel STUB_QUOTED=another-form-of-it real_run -vvv
  not_installed
  [[ "$output" == *"The install failed, and the server stays in the installer."* ]]
  [[ "$output" == *"install: the drive nvme-GONE isn't on the server"* ]]
  [[ "$output" != *another-form-of-it* ]]
}

@test "an installer that is gone when the install has ended: the lines streamed until then are shown, without a line that holds the passphrase" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_INSTALL=gone STUB_LEAK=$sentinel STUB_QUOTED=another-form-of-it real_run -vvv
  not_installed
  [[ "$output" == *"The install ended and the installer no longer answers."* ]]
  [[ "$output" == *"Installing a-package-the-stream-saw"* ]]
  [[ "$output" != *another-form-of-it* ]]
}

@test "a connection the installer closes once the install has ended is tried again, and the install goes on" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_CLOSED_READS=1 STUB_CLOSED_KEY_READS=1 real_run -e install_read_wait=2
  [ "$status" -eq 0 ] || {
    echo "$output" | tail -n 30; return 1
  }
  [ -e "$STUB_SERVER/released" ]
}

@test "an installer that stops answering before its host key is read is not rebooted, and the lines streamed are shown" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_CLOSED_KEY_READS=99 STUB_LEAK=$sentinel real_run -vvv
  not_installed
  [[ "$output" == *"the installer stopped answering before the new system's host key was read"* ]]
  [[ "$output" == *"Installing a-package-the-stream-saw"* ]]
}

@test "an install that doesn't end by its deadline fails, and is not rebooted" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_INSTALL=never real_run
  not_installed
  [[ "$output" == *"The install had not ended after 1 seconds, and the server stays in the installer."* ]]
  [[ "$output" == *"Error: nothing provides a-package-the-tree-lacks"* ]]
  [[ "$output" != *"did not answer"* ]]
}

@test "an installer that ends without finishing fails the install at once, with the end of its log" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_INSTALL=terminated real_run -e install_install_wait=20
  not_installed
  [[ "$output" == *"The install failed, and the server stays in the installer."* ]]
  [[ "$output" == *"Unknown command: a-word-the-installer-rejects"* ]]
}

@test "an install that shows no host key for the new system is not rebooted" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_NEW_KEY=none real_run
  not_installed
  [[ "$output" == *"The installer holds no ed25519 host key for the new system."* ]]
}

@test "a reboot that cuts the connection of the release is not a failure: the new system's answer decides" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_RELEASE='cut' real_run
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ -e "$STUB_SERVER/released" ]
  [[ "$output" == *"host-1 is installed"* ]]
}

@test "a host whose key is in the operator's known_hosts is checked against it from the first connection, and installed" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '%s ssh-ed25519 AAAArunning\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  real_run -e "$yes"
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  if grep -q "StrictHostKeyChecking=accept-new" "$log/ssh"; then
    echo "a connection trusted the running system's key on first use:"
    cat "$log/ssh"; return 1
  fi
  [ -e "$STUB_SERVER/released" ]
  [ "$(cat "$HOME/.ssh/known_hosts")" = "operator-known-hosts-line
$addr1 ssh-ed25519 AAAAnewsystem" ]
}

# refused_for_key <known_hosts before> [name]: the run stopped at the key check, before the observation, and changed nothing.
refused_for_key() {
  [ "$status" -ne 0 ]
  [[ "$output" == *"answered with a host key other than the one $HOME/.ssh/known_hosts holds for ${2:-$addr1}"* ]]
  [[ "$output" == *"-- -e install_accept_new_host_key=true"* ]]
  [[ "$output" != *"Observe the server, read only"* ]]
  [ "$(cat "$HOME/.ssh/known_hosts")" = "$1" ]
  [ ! -e "$STUB_SERVER/ks.in" ]
  nothing_destructive
}

@test "a host that answers with another key than the operator's known_hosts holds is refused before the observation, as a dry run too" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '%s ssh-ed25519 AAAAknown\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  before=$(cat "$HOME/.ssh/known_hosts")
  real_run --check
  refused_for_key "$before"
  real_run -e "$yes"
  refused_for_key "$before"
}

@test "a host on another port than 22 is checked against the key known_hosts holds for [address]:port" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '[%s]:2222 ssh-ed25519 AAAAknown\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  before=$(cat "$HOME/.ssh/known_hosts")
  real_run --check -e ansible_port=2222
  refused_for_key "$before" "[$addr1]:2222"
}

@test "a host on another port than 22 is not checked against a line for the bare address, and its new key is written for [address]:port" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '%s ssh-ed25519 AAAAknown\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  real_run -e "$yes" -e ansible_port=2222
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$(cat "$log/ssh")" == *"StrictHostKeyChecking=accept-new"* ]]
  [ "$(cat "$HOME/.ssh/known_hosts")" = "operator-known-hosts-line
$addr1 ssh-ed25519 AAAAknown
[$addr1]:2222 ssh-ed25519 AAAAnewsystem" ]
}

@test "a certificate authority's line in known_hosts is not taken for the host's key" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '@cert-authority * ssh-ed25519 AAAAca\n' >>"$HOME/.ssh/known_hosts"
  real_run --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$(cat "$log/ssh")" == *"StrictHostKeyChecking=accept-new"* ]]
}

@test "a known_hosts line separated by a tab is the host's key" {
  scenario host-1-installed
  passphrase "$sentinel"
  printf '%s\tssh-ed25519 AAAArunning\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  real_run --check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  if grep -q "StrictHostKeyChecking=accept-new" "$log/ssh"; then
    echo "a connection trusted the running system's key on first use:"
    cat "$log/ssh"; return 1
  fi
}

@test "install_accept_new_host_key: a server in a rescue system is trusted on first use whatever key known_hosts holds, and installed" {
  scenario host-1-rescue
  passphrase "$sentinel"
  printf '%s ssh-ed25519 AAAAknown\n' "$addr1" >>"$HOME/.ssh/known_hosts"
  real_run -e install_accept_new_host_key=true
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [[ "$(cat "$log/ssh")" == *"StrictHostKeyChecking=accept-new"* ]]
  [ -e "$STUB_SERVER/released" ]
  [ "$(cat "$HOME/.ssh/known_hosts")" = "operator-known-hosts-line
$addr1 ssh-ed25519 AAAAnewsystem" ]
}

@test "a system that answers with another key after the reboot is refused, and known_hosts is left alone" {
  scenario host-1-rescue
  passphrase "$sentinel"
  STUB_SYSTEM_KEY="ssh-ed25519 AAAAsomethingelse" real_run
  [ "$status" -ne 0 ]
  [ -e "$STUB_SERVER/released" ]
  [[ "$output" == *"a provider's rescue system"*"did not answer in 1 seconds"* ]]
  [[ "$output" == *"Host key verification failed"* ]]
  [ "$(cat "$HOME/.ssh/known_hosts")" = operator-known-hosts-line ]
}

@test "an unencrypted root needs no passphrase: the kickstart has no LUKS option, and the system answers after the reboot" {
  scenario host-1-rescue
  yq -i '.storage.system.encrypted = false' "$fx/topology/hosts/host-1.yaml"
  STUB_ANSWERS=system real_run
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  grep -qx "luks_options=''" "$STUB_SERVER/ks.in"
  grep -qx 'encrypted=no' "$STUB_SERVER/ks.in"
  [[ "$output" == *"host-1 is installed, and its system answers"* ]]
  [[ "$output" != *"autark8s-unlock host-1"* ]]
}

@test "the jump refuses without this run's guard verdict, and with a warning the run was not told yes to" {
  cat >"$BATS_TEST_TMPDIR/jump.yml" <<EOF
- hosts: host-1
  gather_facts: false
  tasks:
    - ansible.builtin.include_role: { name: autark8s.host.install, tasks_from: jump }
EOF
  cd "$fx/ansible"
  for vars in '{}' '{"install_verdict": {"ok": false, "errors": ["G2 running system: x"], "warnings": [], "targets": []}, "install_kickstart_problems": []}' \
    '{"install_verdict": {"ok": true, "warnings": ["1 VM runs"], "targets": [{"id": "a", "device": "/dev/a"}]}, "install_kickstart_problems": []}' \
    '{"install_verdict": {"ok": true, "warnings": [], "targets": [{"id": "a", "device": "/dev/a"}]}}'; do
    run ansible-playbook "$BATS_TEST_TMPDIR/jump.yml" -e "$vars"
    [ "$status" -ne 0 ] || {
      echo "jumped with $vars"; return 1
    }
    [[ "$output" == *"The jump runs only after this run's guard."* ]]
    untouched
  done
}
