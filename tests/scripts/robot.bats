#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for autark8s-robot. Robot, SSH and SOPS are stubs: curl answers
# from fixtures and records its arguments and stdin, ssh prints a fixture
# server's hardware, and sops prints fake credentials.

# sed_i <script> <file>...: edits each file in place, as GNU `sed -i` does; BSD sed's -i takes a suffix.
sed_i() {
  local script=$1 file
  shift
  for file in "$@"; do
    sed "$script" "$file" >"$file.sed-tmp" && mv "$file.sed-tmp" "$file"
  done
}

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  fx=$BATS_TEST_TMPDIR/repo
  mkdir -p "$fx/accounts"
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
  mkdir -p "$fx" && cp "$repo/fixture-projects/forgejo/autark8s.yaml" "$fx/" && yq -i 'del(.admins)' "$fx/autark8s.yaml" && export HOME=$BATS_TEST_TMPDIR && cd "$fx" || return
  # The stub Robot has its own server numbers, so hosts are found by address unless a test sets a provider_id.
  sed_i '/^provider_id:/d' "$fx"/topology/hosts/*.yaml
  printf 'username: ENC\npassword: ENC\n' >"$fx/accounts/hetzner-robot.sops.yaml"

  # Two admins' public keys, and their fingerprints as Robot shows them.
  local who
  for who in alice bob; do
    ssh-keygen -q -t ed25519 -N '' -C "$who@example.com" -f "$BATS_TEST_TMPDIR/$who"
    W="$who@example.com" K=$(cut -d' ' -f1,2 "$BATS_TEST_TMPDIR/$who.pub") yq -i '.admins[strenv(W)].ssh_key = strenv(K)' "$fx/autark8s.yaml"
  done
  alice_fp=$(ssh-keygen -E md5 -lf "$BATS_TEST_TMPDIR/alice.pub" | awk '{print substr($2, 5)}')
  bob_fp=$(ssh-keygen -E md5 -lf "$BATS_TEST_TMPDIR/bob.pub" | awk '{print substr($2, 5)}')

  stubs=$BATS_TEST_TMPDIR/stubs
  log=$BATS_TEST_TMPDIR/log
  mkdir -p "$stubs" "$log"
  export STUB_LOG=$log
  export STUB_SERVERS=$BATS_TEST_TMPDIR/servers.json
  export STUB_SSH_OUTPUT=$BATS_TEST_TMPDIR/hardware.txt
  export STUB_KEYS=$BATS_TEST_TMPDIR/keys.json
  export STUB_RESCUE=$BATS_TEST_TMPDIR/rescue.json
  export STUB_VSWITCHES=$BATS_TEST_TMPDIR/vswitches.json
  export STUB_VSWITCH_DIR=$BATS_TEST_TMPDIR/vswitch
  export STUB_CURL_CODE=200
  export STUB_CURL_BODY=

  cat >"$stubs/sops" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/sops"
case $* in
  *'"username"'*) printf 'ws-user' ;;
  *'"password"'*) printf '%s' 'p@ss"wo\rd' ;;
  *) exit 1 ;;
esac
EOF
  # curl: records each call's arguments (one line) and its stdin config, then
  # answers like Robot: the body, a newline, and the HTTP code (-w).
  cat >"$stubs/curl" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/curl-args"
cat >> "$STUB_LOG/curl-stdin"
url=${*: -1}
path=${url#https://robot-ws.your-server.de}
method=GET
[[ $* == *--data-urlencode* ]] && method=POST
[[ $* == *'-X DELETE'* ]] && method=DELETE
if [[ $STUB_CURL_CODE != 200 ]]; then
  printf '%s\n%s' "$STUB_CURL_BODY" "$STUB_CURL_CODE"
  exit
fi
case "$method $path" in
  'GET /server') printf '%s\n200' "$(cat "$STUB_SERVERS")" ;;
  'GET /server/'*) printf '%s\n200' "$(N=${path##*/} yq -p json -o json -I0 '.[] | select(.server.server_number == env(N))' "$STUB_SERVERS")" ;;
  'GET /boot/'*/rescue) printf '{"rescue":{"active":%s,"password":"rescue-pw-123"}}\n200' "${STUB_RESCUE_ACTIVE:-false}" ;;
  'GET /key')
    if [[ -s $STUB_KEYS ]]; then printf '%s\n200' "$(cat "$STUB_KEYS")"
    else printf '%s\n404' '{"error":{"status":404,"code":"NOT_FOUND","message":"No keys found"}}'
    fi ;;
  'POST /key') printf '{"key":{}}\n201' ;;
  'POST /server/'*) printf '{"server":{"server_number":%s}}\n200' "${path##*/}" ;;
  'POST /boot/'*/rescue) printf '%s\n200' "$(cat "$STUB_RESCUE")" ;;
  'DELETE /boot/'*/rescue) printf '{"rescue":{"active":false}}\n200' ;;
  'POST /reset/'*) printf '{"reset":{"type":"hw"}}\n200' ;;
  'GET /vswitch') printf '%s\n200' "$(cat "$STUB_VSWITCHES")" ;;
  'GET /vswitch/'*) printf '%s\n200' "$(cat "$STUB_VSWITCH_DIR/${path##*/}.json")" ;;
  'POST /vswitch') printf '{"id":14,"name":"x","vlan":4003,"cancelled":false,"server":[],"subnet":[],"cloud_network":[]}\n201' ;;
  'POST /vswitch/'*/server | 'DELETE /vswitch/'*) printf '\n200' ;;
  *) printf '{"error":{"status":404,"code":"NOT_FOUND","message":"stub: no route %s"}}\n404' "$method $path" ;;
esac
EOF
  cat >"$stubs/ssh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/ssh"
# A hostname read answers with the stub name, and fails for an unreachable server.
if [[ $* == *" hostname" ]]; then
  [[ ${STUB_HOSTNAME:-rescue} != unreachable ]] || exit 255
  echo "${STUB_HOSTNAME:-rescue}"
  exit
fi
# A drive lookup answers with the stub device, and fails without one. STUB_DEVICES
# ("<id>=<device> ..." ) answers per drive, for a system array.
if [[ $* == *"readlink -e /dev/disk/by-id/"* ]]; then
  if [[ -n ${STUB_DEVICES:-} ]]; then
    call=$*
    for pair in $STUB_DEVICES; do
      [[ ${pair%%=*} == "${call##*/dev/disk/by-id/}" ]] && { echo "${pair#*=}"; exit; }
    done
    exit 1
  fi
  [[ -n ${STUB_DEVICE:-} ]] || exit 1
  echo "$STUB_DEVICE"
  exit
fi
cat "$STUB_SSH_OUTPUT"
EOF
  chmod +x "$stubs"/*
  export PATH=$stubs:$PATH

  # Robot knows host-1 (unnamed), a new server, and a cancelled one.
  # host-2 is in topology but not in Robot.
  cat >"$STUB_SERVERS" <<'EOF'
[
  {"server": {"server_ip": "198.51.100.10", "server_number": 101, "server_name": "", "product": "Server Auction", "dc": "FSN1-DC14", "status": "ready", "cancelled": false, "paid_until": "2026-12-17"}},
  {"server": {"server_ip": "203.0.113.11", "server_number": 202, "server_name": "", "product": "AX102", "dc": "FSN1-DC18", "status": "ready", "cancelled": false}},
  {"server": {"server_ip": "203.0.113.12", "server_number": 303, "server_name": "", "product": "EX44", "dc": "NBG1-DC3", "status": "ready", "cancelled": true}}
]
EOF

  # Robot's key store has alice's key and an old one that isn't an admin's.
  cat >"$STUB_KEYS" <<EOF
[
  {"key": {"name": "alice@example.com", "fingerprint": "$alice_fp", "type": "ED25519", "size": 256, "data": "x"}},
  {"key": {"name": "old-laptop", "fingerprint": "00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff", "type": "RSA", "size": 4096, "data": "y"}}
]
EOF
  # Robot's vSwitches: public-ingress holds the new server (still connecting) and a
  # subnet, empty holds nothing, and old is cancelled.
  mkdir -p "$STUB_VSWITCH_DIR"
  cat >"$STUB_VSWITCHES" <<'EOF'
[
  {"id": 11, "name": "vswitch-public-ingress", "vlan": 4000, "cancelled": false},
  {"id": 12, "name": "vswitch-empty", "vlan": 4001, "cancelled": false},
  {"id": 13, "name": "vswitch-old", "vlan": 4002, "cancelled": true}
]
EOF
  cat >"$STUB_VSWITCH_DIR/11.json" <<'EOF'
{"id": 11, "name": "vswitch-public-ingress", "vlan": 4000, "cancelled": false,
 "server": [{"server_ip": "203.0.113.11", "server_ipv6_net": "2001:db8::", "server_number": 202, "status": "in process"}],
 "subnet": [{"ip": "203.0.113.48", "mask": 29, "gateway": "203.0.113.49"}], "cloud_network": []}
EOF
  cat >"$STUB_VSWITCH_DIR/12.json" <<'EOF'
{"id": 12, "name": "vswitch-empty", "vlan": 4001, "cancelled": false, "server": [], "subnet": [], "cloud_network": []}
EOF
  cat >"$STUB_VSWITCH_DIR/13.json" <<'EOF'
{"id": 13, "name": "vswitch-old", "vlan": 4002, "cancelled": true, "server": [], "subnet": [], "cloud_network": []}
EOF
  cat >"$STUB_RESCUE" <<'EOF'
{"rescue": {"server_ip": "203.0.113.11", "server_number": 202, "os": "linux", "active": true, "password": "rescue-pw-123", "authorized_key": [], "host_key": []}}
EOF

  # Four cores of two threads (CPU n and n+4), and three drives: one NVMe and two empty HDDs.
  cat >"$STUB_SSH_OUTPUT" <<'EOF'
== meminfo
MemTotal:       65619156 kB
MemFree:        64000000 kB
== cpus
# The following is the parsable format, which can be fed to other
# CPU,Core
0,0
1,1
2,2
3,3
4,0
5,1
6,2
7,3
== drives
{"blockdevices": [
  {"name": "sda", "size": 2000398934016, "rota": true, "model": "EXAMPLE HDD 2TB", "type": "disk", "tran": "sata"},
  {"name": "sdb", "size": 2000398934016, "rota": true, "model": "EXAMPLE HDD 2TB B", "type": "disk", "tran": "sata"},
  {"name": "nvme0n1", "size": 512110190592, "rota": false, "model": "EXAMPLE NVME 512GB", "type": "disk", "tran": "nvme"},
  {"name": "md0", "size": 2000263643136, "rota": true, "model": null, "type": "raid1", "tran": null}
]}
== by-id
ata-EXAMPLE_HDD_2TB_S0000001 sda
ata-EXAMPLE_HDD_2TB_S0000002 sdb
nvme-EXAMPLE_NVME_512GB_S0000001 nvme0n1
== route
[{"dst":"default","gateway":"203.0.113.1","dev":"enp0s31f6","protocol":"static","flags":[]}]
== links
[{"ifindex":1,"ifname":"lo","address":"00:00:00:00:00:00"},
 {"ifindex":2,"ifname":"enp0s31f6","link_type":"ether","address":"00:00:5e:00:53:54"}]
EOF
}

@test "host list sorts Robot's servers against topology: known, new, cancelled, gone" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [ "$status" -eq 0 ]
  [[ "$output" == *"known"*"198.51.100.10"*"host-1"* ]]
  [[ "$output" == *"new"*"203.0.113.11"*"AX102"* ]]
  [[ "$output" == *"cancelled"*"203.0.113.12"* ]]
  [[ "$output" == *"gone"*"198.51.100.11"*"host-2"* ]]
}

@test "host list shows each server's last payment date, or - when Robot gives none" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [[ "$output" =~ known[^$'\n']*FSN1-DC14\ +2026-12-17\ +-\ +host-1 ]]
  [[ "$output" =~ new[^$'\n']*FSN1-DC18\ +-\ +-\ +- ]]
}

@test "host list shows what answers SSH on each server: rescue, installed or unreachable" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [[ "$output" =~ known[^$'\n']*host-1\ +rescue ]]
  [[ "$output" =~ cancelled[^$'\n']*\ -$'\n' ]]

  STUB_HOSTNAME=host-1 run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [[ "$output" =~ known[^$'\n']*host-1\ +installed ]]
  STUB_HOSTNAME=unreachable run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [[ "$output" =~ known[^$'\n']*host-1\ +unreachable ]]
}

@test "the password reaches curl only on stdin, quoted for curl's config" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [ "$status" -eq 0 ]
  if grep -q 'p@ss' "$log/curl-args"; then
    echo "password on curl's command line"; return 1
  fi
  grep -qxF 'user = "ws-user:p@ss\"wo\\rd"' "$log/curl-stdin"
  grep -q '"password"' "$log/sops"
}

@test "a Robot error stops the script with Robot's code and message" {
  export STUB_CURL_CODE=401
  export STUB_CURL_BODY='{"error":{"status":401,"code":"UNAUTHORIZED","message":"Unauthorized"}}'
  run "$repo/autark8s-tools/bin/autark8s-robot" host list
  [ "$status" -ne 0 ]
  [[ "$output" == *"401"*"UNAUTHORIZED"*"Unauthorized"* ]]
}

@test "robot writes a \$schema link only inside the project" {
  cp -R "$repo/autark8s-tools" "$fx/"
  run "$fx/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9 --write
  [ "$status" -eq 0 ]
  f=$fx/topology/hosts/host-9.yaml
  link=$(sed -n 's/^# yaml-language-server: \$schema=//p' "$f")
  [[ -n $link ]]
  [ -f "$fx/topology/hosts/$link" ]
  [ "$(cd "$fx/topology/hosts/$(dirname "$link")" && pwd -P)/$(basename "$link")" = "$(cd "$fx" && pwd -P)/autark8s-tools/share/schemas/host.schema.json" ]
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.12 --name host-8 --write
  [ "$status" -eq 0 ]
  if grep -q 'yaml-language-server' "$fx/topology/hosts/host-8.yaml"; then
    echo "unexpected match in $fx/topology/hosts/host-8.yaml"; return 1
  fi
}

@test "host probe prints the host file and writes nothing without --write" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9
  [ "$status" -eq 0 ]
  [ "$(yq '.name' <<<"$output")" = host-9 ]
  [ "$(yq -o json -I0 '.hardware.uplink' <<<"$output")" = '{"mac":"00:00:5e:00:53:54"}' ]
  [ ! -e "$fx/topology/hosts/host-9.yaml" ]
}

@test "host probe --write writes a host file from the hardware and Robot's datacenter" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9 --write
  [ "$status" -eq 0 ]
  f=$fx/topology/hosts/host-9.yaml
  [ "$(yq '.name' "$f")" = host-9 ]
  [ "$(yq '.address' "$f")" = 203.0.113.11 ]
  [ "$(yq '.region' "$f")" = fsn1.hetzner ]
  [ "$(yq '.libvirt_uri' "$f")" = "qemu+ssh://root@203.0.113.11/system" ]
  [ "$(yq '.hardware.memory_mib' "$f")" -eq 64081 ]
  [ "$(yq 'has("memory_mib")' "$f")" = false ]
  [ "$(yq -o json -I0 '.cpus' "$f")" = '{"exclusive":[],"shared":[0,1,2,3,4,5,6,7]}' ]
  [ "$(yq 'has("storage_pools")' "$f")" = false ]
  grep -q 'CPU n and n+4 are one core' "$f"
  [ "$(yq '.provider_id' "$f")" -eq 202 ]
  [ "$(yq -o json -I0 '.hardware.uplink' "$f")" = '{"mac":"00:00:5e:00:53:54"}' ]
  # Drives by their by-id names, sorted, sizes in GiB; the RAID device isn't a drive.
  [ "$(yq -o json -I0 '[.hardware.drives[] | [.id, .capacity_gib, .type] | join(" ")]' "$f")" = '["ata-EXAMPLE_HDD_2TB_S0000001 1863 hdd","ata-EXAMPLE_HDD_2TB_S0000002 1863 hdd","nvme-EXAMPLE_NVME_512GB_S0000001 476 nvme"]' ]
  [ "$(yq '.hardware.drives[2].model' "$f")" = "EXAMPLE NVME 512GB" ]
  grep -q 'root@203.0.113.11 ' "$log/ssh"
  # The file passes the schema check the script ran.
  [[ "$output" == *"topology-schema"* ]]
  "$repo/autark8s-tools/bin/autark8s-check" --root "$fx" --only topology-schema
}

@test "host probe names a disk by its wwn- link, else its scsi- link, when it has no other" {
  sed_i 's/^ata-EXAMPLE_HDD_2TB_S0000001 sda$/scsi-35000c500a0000001 sda\nwwn-0x5000c500a0000001 sda/; s/^ata-EXAMPLE_HDD_2TB_S0000002 sdb$/scsi-35000c500a0000002 sdb/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9
  [ "$status" -eq 0 ]
  [ "$(yq -o json -I0 '[.hardware.drives[].id]' <<<"$output")" = '["nvme-EXAMPLE_NVME_512GB_S0000001","scsi-35000c500a0000002","wwn-0x5000c500a0000001"]' ]
}

@test "host probe prefers a link other than wwn- and scsi- when a disk has one" {
  sed_i 's/^ata-EXAMPLE_HDD_2TB_S0000001 sda$/wwn-0x5000c500a0000001 sda\nscsi-35000c500a0000001 sda\nata-EXAMPLE_HDD_2TB_S0000001 sda/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9
  [ "$status" -eq 0 ]
  [ "$(yq '.hardware.drives[0].id' <<<"$output")" = ata-EXAMPLE_HDD_2TB_S0000001 ]
}

@test "host probe fails naming a disk that has no link, and writes nothing" {
  sed_i '/^ata-EXAMPLE_HDD_2TB_S0000002 sdb$/d' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9 --write
  [ "$status" -ne 0 ]
  [[ "$output" == *"disk sdb has no link in /dev/disk/by-id"* ]]
  [ ! -e "$fx/topology/hosts/host-9.yaml" ]
}

@test "host probe trusts the rescue system's host key for its own connection only" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9
  [ "$status" -eq 0 ]
  first=$(head -1 "$log/ssh")
  [[ "$first" == *"-o StrictHostKeyChecking=accept-new"* ]]
  known=$(sed -n 's/.*-o UserKnownHostsFile=\([^ ]*\).*/\1/p' <<<"$first")
  [ -n "$known" ]
  [[ "$known" != "$HOME/.ssh/"* ]]
  [ ! -e "$known" ]
}

@test "host probe refuses a name whose host file has another address" {
  before=$(cat "$fx/topology/hosts/host-1.yaml")
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-1 --write --force
  [ "$status" -ne 0 ]
  [[ "$output" == *"host-1.yaml exists, with another address"* ]]
  [ "$(cat "$fx/topology/hosts/host-1.yaml")" = "$before" ]
  [ ! -e "$log/ssh" ]
}

@test "host probe refuses an address another host file has" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 198.51.100.10 --name host-5
  [ "$status" -ne 0 ]
  [[ "$output" == *"198.51.100.10 is already host-1"* ]]
  [ ! -e "$fx/topology/hosts/host-5.yaml" ]
}

@test "host probe refuses an address Robot doesn't know" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.99 --name host-5
  [ "$status" -ne 0 ]
  [[ "$output" == *"203.0.113.99 isn't a server in Robot"* ]]
  [ ! -e "$fx/topology/hosts/host-5.yaml" ]
  [ ! -e "$log/ssh" ]
}

@test "host probe refuses a name the schema wouldn't accept" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name Bad_Name
  [ "$status" -ne 0 ]
  [[ "$output" == *"Bad_Name"* ]]
  [ ! -e "$log/curl-args" ]
}

@test "host name without --apply shows the renames and changes nothing" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host name
  [ "$status" -eq 0 ]
  [[ "$output" == *"101"*"198.51.100.10"*"host-1"* ]]
  [[ "$output" == *"--apply"* ]]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "posted without --apply"; return 1
  fi
}

@test "host name --apply sets each known server's Robot name, and skips one already right" {
  yq -i -o json '.[0].server.server_name = "old-name"' "$STUB_SERVERS"
  run "$repo/autark8s-tools/bin/autark8s-robot" host name --apply
  [ "$status" -eq 0 ]
  grep -q -- '--data-urlencode server_name=host-1 .*/server/101$' "$log/curl-args"
  [ "$(grep -c -- '--data-urlencode' "$log/curl-args")" -eq 1 ]

  yq -i -o json '.[0].server.server_name = "host-1"' "$STUB_SERVERS"
  : >"$log/curl-args"
  run "$repo/autark8s-tools/bin/autark8s-robot" host name --apply
  [ "$status" -eq 0 ]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "renamed a server already named"; return 1
  fi
}

# Robot's key store gets bob's key too, so it holds every admin key.
store_every_admin_key() {
  yq -i -o json ". += [{\"key\": {\"name\": \"bob@example.com\", \"fingerprint\": \"$bob_fp\"}}]" "$STUB_KEYS"
}

@test "keys shows the admins' keys Robot lacks and the keys only Robot has, and changes nothing" {
  run "$repo/autark8s-tools/bin/autark8s-robot" keys
  [ "$status" -eq 0 ]
  [[ "$output" == *"would add bob@example.com ($bob_fp)"* ]]
  if [[ "$output" == *"add alice"* ]]; then
    echo "would add a key Robot has"; return 1
  fi
  [[ "$output" == *"old-laptop"* ]]
  [[ "$output" == *"--apply"* ]]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "posted without --apply"; return 1
  fi
}

@test "keys --apply adds each admin key Robot lacks, with its name and data" {
  run "$repo/autark8s-tools/bin/autark8s-robot" keys --apply
  [ "$status" -eq 0 ]
  [[ "$output" == *"added bob@example.com"* ]]
  bob_key=$(cut -d' ' -f1,2 "$BATS_TEST_TMPDIR/bob.pub")
  grep -qF -- "--data-urlencode name=bob@example.com --data-urlencode data=$bob_key https://robot-ws.your-server.de/key" "$log/curl-args"
  [ "$(grep -c -- '--data-urlencode' "$log/curl-args")" -eq 1 ]
}

@test "keys --apply adds every admin key when Robot's key store is empty" {
  : >"$STUB_KEYS"
  run "$repo/autark8s-tools/bin/autark8s-robot" keys --apply
  [ "$status" -eq 0 ]
  [ "$(grep -c -- '--data-urlencode name=' "$log/curl-args")" -eq 2 ]
}

@test "host rescue turns the rescue system on with every admin key, and doesn't reset or show the password" {
  store_every_admin_key
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue 203.0.113.11
  [ "$status" -eq 0 ]
  grep -qF -- "--data-urlencode os=linux --data-urlencode authorized_key[]=$alice_fp --data-urlencode authorized_key[]=$bob_fp https://robot-ws.your-server.de/boot/202/rescue" "$log/curl-args"
  if grep -q '/reset/' "$log/curl-args"; then
    echo "reset without --reset"; return 1
  fi
  if [[ "$output" == *"rescue-pw-123"* ]]; then
    echo "printed the rescue password"; return 1
  fi
  [[ "$output" == *"--reset"* ]]
}

@test "host rescue refuses while an admin key is missing from Robot, and names it" {
  store_every_admin_key
  yq -i -o json 'del(.[0])' "$STUB_KEYS"
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue 203.0.113.11
  [ "$status" -ne 0 ]
  [[ "$output" == *"alice@example.com"*"keys --apply"* ]]
  if grep -q '/boot/' "$log/curl-args"; then
    echo "turned rescue on anyway"; return 1
  fi
}

@test "host rescue --reset resets a new server after turning rescue on" {
  store_every_admin_key
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue 203.0.113.11 --reset
  [ "$status" -eq 0 ]
  boot=$(grep -n '/boot/202/rescue$' "$log/curl-args" | cut -d: -f1)
  reset=$(grep -n -- '--data-urlencode type=hw https://robot-ws.your-server.de/reset/202$' "$log/curl-args" | cut -d: -f1)
  [ -n "$boot" ] && [ -n "$reset" ] && [ "$boot" -lt "$reset" ]
}

@test "host rescue --reset refuses a server with a host file unless --confirm names it" {
  store_every_admin_key
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue host-1 --reset
  [ "$status" -ne 0 ]
  [[ "$output" == *"--confirm host-1"* ]]
  [ ! -e "$log/curl-args" ]

  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue host-1 --reset --confirm host-2
  [ "$status" -ne 0 ]
  [ ! -e "$log/curl-args" ]

  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue host-1 --reset --confirm host-1
  [ "$status" -eq 0 ]
  grep -q '/boot/101/rescue$' "$log/curl-args"
  grep -q '/reset/101$' "$log/curl-args"
}

@test "host rescue refuses a name that has no host file" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue host-nope-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"host-nope-1"* ]]
  [ ! -e "$log/curl-args" ]
}

@test "host rescue --off turns the rescue system off" {
  store_every_admin_key
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue 203.0.113.11 --off
  [ "$status" -eq 0 ]
  grep -q -- '-X DELETE https://robot-ws.your-server.de/boot/202/rescue$' "$log/curl-args"
  if grep -q '/reset/' "$log/curl-args"; then
    echo "reset with --off"; return 1
  fi
}

@test "host rescue prints the host keys Robot returns, to check on the first SSH connection" {
  store_every_admin_key
  yq -i -o json '.rescue.host_key = ["ssh-ed25519 AAAAC3host root@rescue"]' "$STUB_RESCUE"
  run "$repo/autark8s-tools/bin/autark8s-robot" host rescue 203.0.113.11
  [ "$status" -eq 0 ]
  [[ "$output" == *"ssh-ed25519 AAAAC3host root@rescue"* ]]
}

@test "keys stops when no admin has an SSH key" {
  yq -i 'del(.admins)' "$fx/autark8s.yaml"
  run "$repo/autark8s-tools/bin/autark8s-robot" keys
  [ "$status" -ne 0 ]
  [[ "$output" == *"no admin has an SSH key"* ]]
}

# The new server (203.0.113.11, Robot 202) gets a host file, host-4.
add_ax_host() {
  sed -e 's/^name: .*/name: host-4/' -e 's/^address: .*/address: 203.0.113.11/' \
    "$fx/topology/hosts/host-1.yaml" >"$fx/topology/hosts/host-4.yaml"
}

@test "vswitch list shows each vSwitch's VLAN, subnets and servers, by host file name where there is one" {
  add_ax_host
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch list
  [ "$status" -eq 0 ]
  [[ "$output" == *"CANCELLED"* ]]
  [[ "$output" == *"vswitch-public-ingress"*"11"*"4000"*"false"*"203.0.113.48/29"*"host-4"* ]]
  [[ "$output" != *"in process"* ]]
  [[ "$output" == *"vswitch-empty"*"12"*"4001"*"false"*"-"* ]]
  [[ "$output" == *"vswitch-old"*"13"*"4002"*"true"* ]]
}

@test "vswitch create makes a vSwitch with the name and VLAN" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-ci --vlan 4003
  [ "$status" -eq 0 ]
  [[ "$output" == *"vswitch-ci"*"id 14"*"VLAN 4003"* ]]
  grep -q -- '--data-urlencode name=vswitch-ci --data-urlencode vlan=4003 .*/vswitch$' "$log/curl-args"
}

@test "vswitch create refuses a name or VLAN an active vSwitch has, and takes a cancelled one's" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-empty --vlan 4003
  [ "$status" -ne 0 ]
  [[ "$output" == *"already has a vSwitch named vswitch-empty"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-ci --vlan 4001
  [ "$status" -ne 0 ]
  [[ "$output" == *"VLAN 4001"*"vswitch-empty"* ]]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "created a vSwitch"; return 1
  fi

  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-old --vlan 4002
  [ "$status" -eq 0 ]
}

@test "vswitch create refuses a VLAN outside 4000 to 4091, or a name the topology wouldn't take, before calling Robot" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-ci --vlan 4092
  [ "$status" -ne 0 ]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create vswitch-ci
  [ "$status" -ne 0 ]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch create "My vSwitch" --vlan 4003
  [ "$status" -ne 0 ]
  [ ! -e "$log/curl-args" ]
}

@test "vswitch add connects several hosts in one call, by their Robot numbers" {
  add_ax_host
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-empty host-1 host-4
  [ "$status" -eq 0 ]
  [ "$(grep -c -- '--data-urlencode' "$log/curl-args")" -eq 1 ]
  grep -q -- '--data-urlencode server\[\]=101 --data-urlencode server\[\]=202 .*/vswitch/12/server$' "$log/curl-args"
}

@test "vswitch add skips a host already on the vSwitch" {
  add_ax_host
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-public-ingress host-4 host-1
  [ "$status" -eq 0 ]
  [[ "$output" == *"Already on vswitch-public-ingress: host-4"* ]]
  grep -q -- '--data-urlencode server\[\]=101 .*/vswitch/11/server$' "$log/curl-args"
  if grep -q 'server\[\]=202' "$log/curl-args"; then
    echo "added a server already on it"; return 1
  fi

  : >"$log/curl-args"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-public-ingress host-4
  [ "$status" -eq 0 ]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "called Robot with nothing to add"; return 1
  fi
}

@test "vswitch add refuses a host without a host file, or one Robot doesn't have, and changes nothing" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-empty host-1 host-nope-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no host file named host-nope-1"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-empty host-1 host-2
  [ "$status" -ne 0 ]
  [[ "$output" == *"host-2"*"isn't a server in Robot"* ]]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "changed a vSwitch"; return 1
  fi
}

@test "vswitch add refuses a vSwitch Robot doesn't have, or has only cancelled" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-nope host-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no vSwitch named vswitch-nope"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-old host-1
  [ "$status" -ne 0 ]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "changed a vSwitch"; return 1
  fi
}

@test "vswitch remove disconnects the hosts on it in one call, and skips the others" {
  add_ax_host
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch remove vswitch-public-ingress host-4 host-1
  [ "$status" -eq 0 ]
  [[ "$output" == *"Not on vswitch-public-ingress: host-1"* ]]
  [ "$(grep -c -- '--data-urlencode' "$log/curl-args")" -eq 1 ]
  grep -q -- '-X DELETE --data-urlencode server\[\]=202 .*/vswitch/11/server$' "$log/curl-args"
}

@test "vswitch delete cancels the vSwitch now, only with --confirm naming it" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch delete vswitch-empty
  [ "$status" -ne 0 ]
  [[ "$output" == *"--confirm vswitch-empty"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch delete vswitch-empty --confirm vswitch-public-ingress
  [ "$status" -ne 0 ]
  [ ! -e "$log/curl-args" ]

  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch delete vswitch-empty --confirm vswitch-empty
  [ "$status" -eq 0 ]
  grep -q -- '-X DELETE --data-urlencode cancellation_date=now .*/vswitch/12$' "$log/curl-args"
}

@test "vswitch list shows a vSwitch without servers as -, and lines up names longer than the header" {
  yq -i -o json '.[1].name = "example-observability-vswitch"' "$STUB_VSWITCHES"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch list
  [ "$status" -eq 0 ]
  if [[ "$output" == *"bad array subscript"* || "$output" == *"()"* ]]; then
    echo "an empty server list broke the row"; return 1
  fi
  [[ "$output" =~ example-observability-vswitch\ +12\ +4001\ +false\ +-\ +-$'\n' ]]
  local header row
  header=$(sed -n 1p <<<"$output")
  row=$(grep '^vswitch-public-ingress ' <<<"$output")
  [ "$(awk '{print index($0, "ID")}' <<<"$header")" -eq "$(awk '{print index($0, "11")}' <<<"$row")" ]
}

# probed: a host file for the new server, as host probe writes it.
probed() {
  "$repo/autark8s-tools/bin/autark8s-robot" host probe 203.0.113.11 --name host-9 --write >/dev/null
  f=$fx/topology/hosts/host-9.yaml
  : >"$log/ssh"
}

@test "host verify passes when the server matches the hardware block, over the host's own address" {
  probed
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9
  [ "$status" -eq 0 ]
  [[ "$output" == *"matches"* ]]
  grep -q 'root@203.0.113.11 ' "$log/ssh"
}

@test "host verify fails and shows the difference when a drive was replaced, and leaves the file alone" {
  probed
  before=$(cat "$f")
  sed_i 's/ata-EXAMPLE_HDD_2TB_S0000001/ata-EXAMPLE_HDD_2TB_S0000000/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9
  [ "$status" -eq 1 ]
  [[ "$output" == *"-    - id: ata-EXAMPLE_HDD_2TB_S0000001"* ]]
  [[ "$output" == *"+    - id: ata-EXAMPLE_HDD_2TB_S0000000"* ]]
  [ "$(cat "$f")" = "$before" ]
}

@test "host verify passes when only the memory differs" {
  probed
  sed_i 's/^  memory_mib: .*/  memory_mib: 1/' "$f"
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9
  [ "$status" -eq 0 ]
  [[ "$output" == *"matches"* ]]
}

@test "host verify writes nothing, and points at host probe" {
  probed
  before=$(cat "$f")
  sed_i 's/ata-EXAMPLE_HDD_2TB_S0000001/ata-EXAMPLE_HDD_2TB_S0000000/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9
  [ "$status" -eq 1 ]
  [[ "$output" == *"host probe host-9 --write --force"* ]]
  [ "$(cat "$f")" = "$before" ]
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9 --write
  [ "$status" -ne 0 ]
  [ "$(cat "$f")" = "$before" ]
}

@test "host probe --write refuses an existing host file without --force, and leaves it alone" {
  probed
  before=$(cat "$f")
  sed_i 's/ata-EXAMPLE_HDD_2TB_S0000001/ata-EXAMPLE_HDD_2TB_S0000000/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe host-9 --write
  [ "$status" -ne 0 ]
  [[ "$output" == *"host-9.yaml exists, and nothing was written"*"--force"* ]]
  [ "$(cat "$f")" = "$before" ]
  [ ! -s "$log/ssh" ]
}

@test "host probe on an existing host prints the file with its facts replaced, and writes nothing" {
  probed
  before=$(cat "$f")
  sed_i 's/ata-EXAMPLE_HDD_2TB_S0000001/ata-EXAMPLE_HDD_2TB_S0000000/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe host-9
  [ "$status" -eq 0 ]
  [ "$(yq '.hardware.drives[0].id' <<<"$output")" = ata-EXAMPLE_HDD_2TB_S0000000 ]
  [ "$(cat "$f")" = "$before" ]
}

@test "host probe --write --force replaces what the probe owns and nothing else in the file" {
  probed
  # The operator's parts, laid out by hand, and facts that have since changed or gone missing.
  sed_i 's|^reserve_mib: .*|reserve_mib: 4096 # the operator set this|' "$f"
  sed_i 's|^  memory_mib: .*|  memory_mib: 1|; s|^region: .*|region: old.hetzner|; /^provider_id:/d' "$f"
  operator=$(sed '/^hardware:/,$d' "$f" | grep -v '^region:')
  sed_i 's/ata-EXAMPLE_HDD_2TB_S0000001/ata-EXAMPLE_HDD_2TB_S0000000/' "$STUB_SSH_OUTPUT"
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe host-9 --write --force
  [ "$status" -eq 0 ]
  [ "$(yq '.hardware.drives[0].id' "$f")" = ata-EXAMPLE_HDD_2TB_S0000000 ]
  [ "$(yq '[.provider_id, .region, .hardware.memory_mib] | join(" ")' "$f")" = "202 fsn1.hetzner 64081" ]
  [ "$(sed '/^hardware:/,$d' "$f" | grep -v -e '^region:' -e '^provider_id:')" = "$operator" ]
  # An installed host is reached with the saved host keys, not a throwaway file.
  [[ "$(cat "$log/ssh")" != *"UserKnownHostsFile"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-9
  [ "$status" -eq 0 ]
  "$repo/autark8s-tools/bin/autark8s-check" --root "$fx" --only topology-schema
}

@test "host probe --force needs --write" {
  probed
  run "$repo/autark8s-tools/bin/autark8s-robot" host probe host-9 --force
  [ "$status" -ne 0 ]
  [ ! -s "$log/ssh" ]
}

@test "host verify refuses a name that has no host file" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host verify host-nope-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no host file named host-nope-1"* ]]
  [ ! -e "$log/ssh" ]
}

@test "vswitch add finds a server by its host file's provider_id before its address" {
  yq -i '.provider_id = 202' "$fx/topology/hosts/host-1.yaml"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-empty host-1
  [ "$status" -eq 0 ]
  grep -q -- '--data-urlencode server\[\]=202 .*/vswitch/12/server$' "$log/curl-args"
}

@test "vswitch add refuses a host whose provider_id Robot doesn't have" {
  yq -i '.provider_id = 999' "$fx/topology/hosts/host-1.yaml"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch add vswitch-empty host-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"host-1 (provider_id 999) isn't a server in Robot"* ]]
  if grep -q -- '--data-urlencode' "$log/curl-args"; then
    echo "changed a vSwitch"; return 1
  fi
}

@test "host status --no-ssh reads Robot only, makes no SSH connection, and says the system wasn't checked" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host status host-1 --no-ssh
  [ "$status" -eq 0 ]
  [[ "$output" == *"ADDRESS       198.51.100.10"* ]]
  [[ "$output" == *"RESCUE        not armed"* ]]
  [[ "$output" == *"SYSTEM        not checked"* ]]
  [ ! -s "$log/ssh" ]
  run "$repo/autark8s-tools/bin/autark8s-robot" host status host-1 --ssh
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage:"* ]]
}

@test "vswitch status shows each server on the vSwitch with Robot's status" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch status vswitch-public-ingress
  [ "$status" -eq 0 ]
  [[ "$output" == *"202"*"203.0.113.11"*"in process"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch status vswitch-empty
  [[ "$output" == *"No server is on vswitch-empty"* ]]
}

@test "vswitch pull writes a new file with Robot's id, VLAN and subnets, and no clusters" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress
  [ "$status" -eq 0 ]
  f=$fx/topology/vswitches/vswitch-public-ingress.yaml
  [ "$(yq -o json -I0 'del(.name)' "$f")" = '{"provider_id":11,"vlan":4000,"subnets":[{"ip":"203.0.113.48","mask":29,"gateway":"203.0.113.49"}],"clusters":{}}' ]
  run "$repo/autark8s-tools/bin/autark8s-check" --root "$fx" --only topology-schema
  [ "$status" -eq 0 ]
}

@test "vswitch pull refuses an existing file, and with --force replaces only what Robot owns" {
  f=$fx/topology/vswitches/vswitch-public-ingress.yaml
  printf '%s\n' '# kept' 'name: vswitch-public-ingress' 'vlan: 4050' 'subnets:' '  - { ip: "10.0.0.0", mask: 24, gateway: "10.0.0.1" }' \
    '# also kept' 'clusters: { ci: { addresses: [] } }' >"$f"
  before=$(<"$f")
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress
  [ "$status" -eq 1 ]
  [[ "$output" == *"Warning: topology/vswitches/vswitch-public-ingress.yaml exists"*"--force"* ]]
  [ "$(<"$f")" = "$before" ]

  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress --force
  [ "$status" -eq 0 ]
  [ "$(<"$f")" = '# kept
name: vswitch-public-ingress
provider_id: 11
vlan: 4000
# Keep the order of subnets: the position of a subnet sets its routing table on the nodes. autark8s-robot adds new ones at the end.
subnets:
  - { ip: "203.0.113.48", mask: 29, gateway: "203.0.113.49" }
# also kept
clusters: { ci: { addresses: [] } }' ]
}

# subnets <file>: the file's subnets in order, as "ip ip ...".
subnets() {
  yq '[.subnets[].ip] | join(" ")' "$1"
}

@test "vswitch pull keeps the file's subnet order, adds new subnets at the end and drops the ones Robot lost" {
  f=$fx/topology/vswitches/vswitch-public-ingress.yaml
  "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress
  yq -i -o json '.subnet += [{"ip": "198.51.100.8", "mask": 29, "gateway": "198.51.100.9"}, {"ip": "192.0.2.0", "mask": 29, "gateway": "192.0.2.1"}]' "$STUB_VSWITCH_DIR/11.json"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress --force
  [ "$status" -eq 0 ]
  [ "$(subnets "$f")" = "203.0.113.48 192.0.2.0 198.51.100.8" ]
  [ "$(grep -c '^# Keep the order of subnets' "$f")" -eq 1 ]

  yq -i -o json '.subnet |= map(select(.ip != "192.0.2.0"))' "$STUB_VSWITCH_DIR/11.json"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-public-ingress --force
  [ "$status" -eq 0 ]
  [ "$(subnets "$f")" = "203.0.113.48 198.51.100.8" ]
  [ "$(grep -c '^# Keep the order of subnets' "$f")" -eq 1 ]
}

@test "vswitch pull and sync refuse a cancelled vSwitch, and a file with another vSwitch's provider_id" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch pull vswitch-old
  [ "$status" -eq 1 ]
  [[ "$output" == *"vswitch-old is cancelled in Robot"* ]]
  [ ! -e "$fx/topology/vswitches/vswitch-old.yaml" ]

  printf 'name: vswitch-empty\nprovider_id: 99\nclusters: {}\n' >"$fx/topology/vswitches/vswitch-empty.yaml"
  for verb in "pull vswitch-empty --force" "sync vswitch-empty --apply"; do
    # shellcheck disable=SC2086 # the verb and its arguments are one word list
    run "$repo/autark8s-tools/bin/autark8s-robot" vswitch $verb
    [ "$status" -eq 1 ]
    [[ "$output" == *"has provider_id 99, and Robot's vSwitch vswitch-empty has id 12"* ]]
  done
  [ "$(yq '.provider_id' "$fx/topology/vswitches/vswitch-empty.yaml")" = 99 ]
}

# sync_fixture: vswitch-public-ingress, which holds server 202, declares the cluster c1 on host-1 (server 101).
sync_fixture() {
  yq -i '.provider_id = 101' "$fx/topology/hosts/host-1.yaml"
  printf 'name: c1\nhosts: [host-1]\n' >"$fx/topology/clusters/c1.yaml"
  printf 'name: vswitch-public-ingress\nclusters: { c1: { addresses: [] } }\n' >"$fx/topology/vswitches/vswitch-public-ingress.yaml"
}

@test "vswitch sync shows the file's difference and the servers it would add, keep and remove, and changes nothing" {
  sync_fixture
  before=$(<"$fx/topology/vswitches/vswitch-public-ingress.yaml")
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-public-ingress
  [ "$status" -eq 0 ]
  [[ "$output" == *"+provider_id: 11"*"+vlan: 4000"* ]]
  [[ "$output" == *"adds host-1 (101)"* ]]
  [[ "$output" == *"removes a server without a host file (202)"* ]]
  [[ "$output" == *"Dry run: nothing was changed"* ]]
  [ "$(<"$fx/topology/vswitches/vswitch-public-ingress.yaml")" = "$before" ]
  if grep -q -e '--data-urlencode' -e '-X DELETE' "$log/curl-args"; then
    echo "unexpected match in $log/curl-args"; return 1
  fi
}

@test "vswitch sync --apply writes the file, then removes and adds the servers in one call each" {
  sync_fixture
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-public-ingress --apply
  [ "$status" -eq 0 ]
  [ "$(yq -o json -I0 '[.provider_id, .vlan, .clusters]' "$fx/topology/vswitches/vswitch-public-ingress.yaml")" = '[11,4000,{"c1":{"addresses":[]}}]' ]
  [ "$(grep -c -e '--data-urlencode' "$log/curl-args")" -eq 2 ]
  [ "$(grep -n -- '-X DELETE --data-urlencode server\[\]=202 .*/vswitch/11/server$' "$log/curl-args" | cut -d: -f1)" -lt \
    "$(grep -n -- '--data-urlencode server\[\]=101 .*/vswitch/11/server$' "$log/curl-args" | grep -v DELETE | cut -d: -f1)" ]
}

@test "vswitch sync keeps a server that is wanted and on it, and skips the calls it doesn't need" {
  sync_fixture
  yq -i -o json '.server[0].server_number = 101 | .server[0].server_ip = "198.51.100.10"' "$STUB_VSWITCH_DIR/11.json"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-public-ingress --apply
  [ "$status" -eq 0 ]
  [[ "$output" == *"keeps host-1 (101)"* ]]
  if grep -q -e '--data-urlencode' -e '-X DELETE' "$log/curl-args"; then
    echo "unexpected match in $log/curl-args"; return 1
  fi
}

@test "vswitch sync with no clusters removes every server" {
  sync_fixture
  yq -i '.clusters = {}' "$fx/topology/vswitches/vswitch-public-ingress.yaml"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-public-ingress --apply
  [ "$status" -eq 0 ]
  grep -q -- '-X DELETE --data-urlencode server\[\]=202 .*/vswitch/11/server$' "$log/curl-args"
  [ "$(grep -c -e '--data-urlencode' "$log/curl-args")" -eq 1 ]
}

@test "vswitch sync fails without a vSwitch file, a cluster file, or a probed host file, and changes nothing" {
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-empty --apply
  [ "$status" -eq 1 ]
  [[ "$output" == *"no topology/vswitches/vswitch-empty.yaml"* ]]

  sync_fixture
  yq -i 'del(.provider_id)' "$fx/topology/hosts/host-1.yaml"
  yq -i '.clusters = {"nope": {"addresses": []}, "ci": {"addresses": []}}' "$fx/topology/vswitches/vswitch-public-ingress.yaml"
  run "$repo/autark8s-tools/bin/autark8s-robot" vswitch sync vswitch-public-ingress --apply
  [ "$status" -eq 1 ]
  [[ "$output" == *"the cluster nope has no file in topology/clusters/"* ]]
  [[ "$output" == *"the host host-1 of the cluster ci has no host file with a provider_id and a hardware block"* ]]
  if grep -q -e '--data-urlencode' -e '-X DELETE' "$log/curl-args"; then
    echo "unexpected match in $log/curl-args"; return 1
  fi
  [ "$(yq '.provider_id' "$fx/topology/vswitches/vswitch-public-ingress.yaml")" = null ]
}

@test "host status shows one server's state in Robot, and whether rescue is on, without the rescue password" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host status host-1
  [ "$status" -eq 0 ]
  [[ "$output" == *"HOST          host-1"* ]]
  [[ "$output" == *"SERVER        101 (Server Auction, FSN1-DC14)"* ]]
  [[ "$output" == *"STATUS        ready"* ]]
  [[ "$output" == *"CANCELLED     false"* ]]
  [[ "$output" == *"RESCUE        not armed"* ]]
  [[ "$output" == *"SYSTEM        rescue"* ]]

  STUB_RESCUE_ACTIVE=true STUB_HOSTNAME=host-1 run "$repo/autark8s-tools/bin/autark8s-robot" host status host-1
  [[ "$output" == *"RESCUE        armed for the next boot"* ]]
  [[ "$output" == *"SYSTEM        installed"* ]]
  [[ "$output" != *"rescue-pw-123"* ]]
}

@test "host status refuses a name without a host file, or a host Robot doesn't have" {
  run "$repo/autark8s-tools/bin/autark8s-robot" host status host-nope-1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no host file named host-nope-1"* ]]
  run "$repo/autark8s-tools/bin/autark8s-robot" host status host-2
  [ "$status" -ne 0 ]
  [[ "$output" == *"isn't a server in Robot"* ]]
}
