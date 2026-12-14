#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for autark8s-check and the checks in autark8s-tools/lib/check.d/ and scripts/check.d/.
# Each test builds a fixture tree and runs one check against it with --root.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  fx=$BATS_TEST_TMPDIR/fx
  mkdir -p "$fx"
  # The project folder must sit under HOME; mise keeps finding its own folders.
  export MISE_DATA_DIR=${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}
  export MISE_CONFIG_DIR=${MISE_CONFIG_DIR:-${XDG_CONFIG_HOME:-$HOME/.config}/mise}
  export MISE_STATE_DIR=${MISE_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/mise}
  export MISE_CACHE_DIR=${MISE_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/mise}
  export HOME=$BATS_TEST_TMPDIR
  # A git hook exports these for the real repo; tools would then read the real
  # repo instead of the fixture.
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX
  PATH=$repo/autark8s-tools/bin:$PATH
  export KUBECONFORM_CACHE=${KUBECONFORM_CACHE:-$repo/.cache/kubeconform}
  platform=$BATS_FILE_TMPDIR/platform
  export AUTARK8S_PLATFORM=$platform
}

setup_file() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  # setup replaces HOME; the diagrams and cli-docs checks build Go modules that need the real caches.
  DIAGRAMS_GOMODCACHE=$(go env GOMODCACHE)
  DIAGRAMS_GOCACHE=$(go env GOCACHE)
  export DIAGRAMS_GOMODCACHE DIAGRAMS_GOCACHE
  cp -R "$repo/kubernetes" "$BATS_FILE_TMPDIR/platform"
}

# own_platform: give the test its own copy of the platform's files, to edit.
own_platform() {
  platform=$BATS_TEST_TMPDIR/platform
  cp -R "$repo/kubernetes" "$platform"
  export AUTARK8S_PLATFORM=$platform
}

# cluster_folder <cluster>: kubernetes/<cluster>/ as the reference's ci is, with its topology, cluster-vars and lb-pools
# rendered, and no controllers, configs or apps.
cluster_folder() {
  local c=$1 ref=$repo/fixture-projects/forgejo/kubernetes/ci
  mkdir -p "$fx/kubernetes/$c"
  if [[ $c != ci ]]; then
    yq ".name = \"$c\"" "$repo/fixture-projects/forgejo/topology/clusters/ci.yaml" >"$fx/topology/clusters/$c.yaml"
  fi
  cp "$ref/kustomization.yaml" "$fx/kubernetes/$c/"
  cp "$ref/ci.autark8s.yaml" "$fx/kubernetes/$c/$c.autark8s.yaml"
  yq -i "(.resources[] | select(. == \"ci.autark8s.yaml\")) = \"$c.autark8s.yaml\"" "$fx/kubernetes/$c/kustomization.yaml"
  (cd "$fx" && autark8s-render-cluster-vars "$c" >/dev/null)
}

# project [cluster]: a project whose one cluster (default ci) is on Flux and builds nothing of its own, over the
# platform in $AUTARK8S_PLATFORM.
project() {
  local ref=$repo/fixture-projects/forgejo
  mkdir -p "$fx/kubernetes"
  cp -R "$ref/topology" "$fx/"
  cp "$ref/autark8s.yaml" "$fx/"
  cp -R "$ref/kubernetes/settings" "$fx/kubernetes/"
  cluster_folder "${1:-ci}"
}

# autark8s_check <args>: autark8s-check with the repo's own checks added, as `mise run check` runs it.
autark8s_check() {
  "$repo/autark8s-tools/bin/autark8s-check" --checks "$repo/scripts/check.d" "$@"
}

@test "gitleaks fails on a private key" {
  ssh-keygen -q -t ed25519 -N '' -C '' -f "$fx/leak"
  run autark8s_check --root "$fx" --only gitleaks
  [ "$status" -eq 1 ]
  [[ "$output" == *"FAIL gitleaks"* ]]
  [[ "$output" == *"private-key"* ]]
}

@test "gitleaks uses the project's .gitleaks.toml when it has one" {
  ssh-keygen -q -t ed25519 -N '' -C '' -f "$fx/leak"
  printf '[extend]\nuseDefault = true\n\n[[allowlists]]\npaths = [\x27\x27\x27^leak$\x27\x27\x27]\n' >"$fx/.gitleaks.toml"
  run autark8s_check --root "$fx" --only gitleaks
  [ "$status" -eq 0 ]
  [ "$output" = "PASS gitleaks" ]
  rm "$fx/.gitleaks.toml"
  run autark8s_check --root "$fx" --only gitleaks
  [ "$status" -eq 1 ]
  [[ "$output" == *"leak"*"private-key"* ]]
}

@test "gitleaks passes on a tree with no secret" {
  printf 'a: 1\n' >"$fx/ok.yaml"
  run autark8s_check --root "$fx" --only gitleaks
  [ "$status" -eq 0 ]
  [ "$output" = "PASS gitleaks" ]
}

@test "conflict-markers fails on a file left with merge conflict markers, and names the lines" {
  printf 'a: 1\n<<<<<<< HEAD\nb: 2\n=======\nb: 3\n>>>>>>> other\n' >"$fx/values.yaml"
  run autark8s_check --root "$fx" --only conflict-markers
  [ "$status" -eq 1 ]
  [[ "$output" == *"values.yaml: conflict marker on line 2,6"* ]]
}

@test "conflict-markers passes on a Markdown heading underlined with equals signs" {
  printf 'Title\n=======\n\ntext\n' >"$fx/page.md"
  run autark8s_check --root "$fx" --only conflict-markers
  [ "$status" -eq 0 ]
  [ "$output" = "PASS conflict-markers" ]
}

@test "editorconfig uses the project's .editorconfig when it has one" {
  printf 'a: 1 \n' >"$fx/trail.yaml"
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 1 ]
  [[ "$output" == *"trail.yaml"* ]]
  printf 'root = true\n\n[*]\ntrim_trailing_whitespace = false\n' >"$fx/.editorconfig"
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS editorconfig"* ]]
}

@test "editorconfig with the default config names a file called -v.txt" {
  printf 'a \n' >"$fx/-v.txt"
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 1 ]
  [[ "$output" == *"-v.txt"*"trailing whitespace"* ]]
}

@test "editorconfig with the default config follows a tracked symlink to an ignored file" {
  git -C "$fx" init -q
  printf 'target.txt\n' >"$fx/.gitignore"
  printf 'ok\n' >"$fx/target.txt"
  ln -s target.txt "$fx/rel.txt"
  git -C "$fx" add .gitignore rel.txt
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS editorconfig"* ]]
}

@test "editorconfig with the default config leaves nothing in TMPDIR" {
  mkdir -p "$BATS_TEST_TMPDIR/tmp" "$fx/sub dir"
  printf 'a \n' >"$fx/sub dir/b.txt"
  TMPDIR=$BATS_TEST_TMPDIR/tmp run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$BATS_TEST_TMPDIR/tmp")" ]
}

@test "editorconfig passes for files that follow .editorconfig" {
  cp "$repo/.editorconfig" "$fx/"
  printf 'a:\n  b: 1\n' >"$fx/ok.yaml"
  # A list item's text sits under its marker, three spaces in: indent size isn't checked.
  printf '1. Step:\n\n   ```\n   run\n   ```\n' >"$fx/ok.md"
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS editorconfig"* ]]
}

@test "editorconfig fails on a tab indent, a missing final newline and trailing whitespace" {
  cp "$repo/.editorconfig" "$fx/"
  printf 'a:\n\tb: 1\n' >"$fx/tab.yaml"
  printf 'echo x' >"$fx/no-newline.sh"
  printf 'text  \n' >"$fx/spaces.md"
  run autark8s_check --root "$fx" --only editorconfig
  [ "$status" -eq 1 ]
  [[ "$output" == *"tab.yaml"*"tabs instead of spaces"* ]]
  [[ "$output" == *"no-newline.sh"*"no final newline"* ]]
  [[ "$output" == *"spaces.md"*"trailing whitespace"* ]]
}

@test "tofu-fmt fails on an unformatted .tf file" {
  mkdir -p "$fx/tofu/modules/x"
  printf 'variable "a" {\ntype=string\n}\n' >"$fx/tofu/modules/x/main.tf"
  run autark8s_check --root "$fx" --only tofu-fmt
  [ "$status" -eq 1 ]
  [[ "$output" == *"main.tf"* ]]
}

# format_stub: a stub `mise` first on PATH, called as `mise -C <copy> run --force format`. Its formatter turns
# "LOUD" into "quiet" in every .txt file of the copy, logs the folder it ran in, and exits STUB_STATUS.
format_stub() {
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/mise" <<STUB
#!/bin/sh
echo "\$2" >>"$BATS_TEST_TMPDIR/seen"
find "\$2" -name '*.txt' -not -path '*/.git/*' -exec sed -i.bak 's/LOUD/quiet/' {} +
find "\$2" -name '*.bak' -exec rm {} +
[ -z "\${STUB_STATUS:-}" ] || echo "formatter broke"
exit \${STUB_STATUS:-0}
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/mise"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
  echo quiet >"$fx/a.txt"
  mkdir -p "$fx/sub"
  echo quiet >"$fx/sub/b.txt"
}

@test "format passes when the formatters change nothing, and runs them outside the tree" {
  format_stub
  run autark8s_check --root "$fx" --only format
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS format"* ]]
  [ -s "$BATS_TEST_TMPDIR/seen" ]
  [[ "$(cat "$BATS_TEST_TMPDIR/seen")" != "$fx" ]]
}

@test "format fails on a file the formatters would change, names it and leaves the tree alone" {
  format_stub
  echo LOUD >"$fx/sub/b.txt"
  run autark8s_check --root "$fx" --only format
  [ "$status" -eq 1 ]
  [[ "$output" == *"sub/b.txt"* ]]
  [[ "$output" != *"a.txt"* ]]
  [ "$(cat "$fx/sub/b.txt")" = LOUD ]
}

@test "format skips a file git ignores" {
  format_stub
  git -C "$fx" init -q
  echo ignored.txt >"$fx/.gitignore"
  echo LOUD >"$fx/ignored.txt"
  run autark8s_check --root "$fx" --only format
  [ "$status" -eq 0 ]
}

@test "format fails when the formatters fail, and shows their output" {
  format_stub
  STUB_STATUS=2 run autark8s_check --root "$fx" --only format
  [ "$status" -eq 1 ]
  [[ "$output" == *"the formatters failed"* ]]
  [[ "$output" == *"formatter broke"* ]]
}

# tofu_module <assert value> [dir]: a module in tofu/<dir> (default modules/x)
# with output a = 1 and a test that asserts a == <assert value>.
tofu_module() {
  local d=$fx/tofu/${2:-modules/x}
  mkdir -p "$d/tests"
  printf 'output "a" {\n  value = 1\n}\n' >"$d/main.tf"
  printf 'run "a" {\n  command = plan\n\n  assert {\n    condition     = output.a == %s\n    error_message = "a is wrong"\n  }\n}\n' "$1" \
    >"$d/tests/a.tftest.hcl"
}

@test "tofu-test passes when every module test passes" {
  tofu_module 1
  run autark8s_check --root "$fx" --only tofu-test
  [ "$status" -eq 0 ]
}

@test "tofu-test fails when a module test fails" {
  tofu_module 2
  run autark8s_check --root "$fx" --only tofu-test
  [ "$status" -eq 1 ]
  [[ "$output" == *"tofu/modules/x"* ]]
  [[ "$output" == *"a is wrong"* ]]
}

@test "tofu-test runs a root module's tests" {
  tofu_module 2 r
  run autark8s_check --root "$fx" --only tofu-test
  [ "$status" -eq 1 ]
  [[ "$output" == *"tofu/r: tofu test failed"* ]]
  [[ "$output" == *"a is wrong"* ]]
}

# tofu_root <input name>: a module tofu/modules/m with input `a`, and a root
# tofu/clusters/c that calls it, passing <input name>.
tofu_root() {
  mkdir -p "$fx/tofu/modules/m" "$fx/tofu/clusters/c"
  printf 'variable "a" {\n  type = string\n}\n' >"$fx/tofu/modules/m/main.tf"
  printf 'module "m" {\n  source = "../../modules/m"\n  %s = "x"\n}\n' "$1" >"$fx/tofu/clusters/c/main.tf"
}

@test "tofu-validate passes for a valid root" {
  tofu_root a
  run autark8s_check --root "$fx" --only tofu-validate
  [ "$status" -eq 0 ]
}

@test "tofu-validate passes when there is no root" {
  run autark8s_check --root "$fx" --only tofu-validate
  [ "$status" -eq 0 ]
}

@test "tofu-validate fails for a root with a bad module input, and names the root" {
  tofu_root b
  run autark8s_check --root "$fx" --only tofu-validate
  [ "$status" -eq 1 ]
  [[ "$output" == *"tofu/clusters/c: tofu validate failed"* ]]
  [[ "$output" == *'An argument named "b" is not expected here'* ]]
}

# topology: copy the real topology files into the fixture.
topology() {
  cp -R "$repo/fixture-projects/forgejo/topology" "$fx/"
}

# topology_reset: replace the fixture's topology files by the real ones.
topology_reset() {
  rm -rf "$fx/topology"
  topology
}

@test "topology-schema passes for the real topology files" {
  topology
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 0 ]
}

@test "topology-schema fails for storage.system.drive: the field is storage.system.on" {
  topology
  yq -i '.storage.system.drive = .storage.system.on | del(.storage.system.on)' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/hosts/xeon-w2145.yaml"* ]]
  [[ "$output" == *"'drive' not allowed"* ]]
}

@test "topology-schema fails for a typo of an optional VM field" {
  topology
  yq -i '.node_pools.services.nodes["ci-services"] |= (.data_disk = .data_disks | del(.data_disks))' \
    "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/clusters/ci.yaml"* ]]
  [[ "$output" == *"additional properties 'data_disk' not allowed"* ]]
}

@test "topology-schema fails for a typo of a cluster field" {
  topology
  yq -i '.host = .hosts | del(.hosts)' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"additional properties 'host' not allowed"* ]]
  [[ "$output" == *"missing property 'hosts'"* ]]
}

@test "topology-schema fails for a cpu_pool that is neither exclusive nor shared" {
  topology
  yq -i '.node_pools.controlplane.nodes["ci-cp-1"].cpu_pool = "exclusiv"' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/node_pools/controlplane/nodes/ci-cp-1/cpu_pool': value must be one of"* ]]
}

@test "topology-schema fails for a VM missing a required field" {
  topology
  yq -i 'del(.node_pools.controlplane.nodes["ci-cp-1"].cpu_shares)' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'cpu_shares'"* ]]
}

@test "topology-schema fails for an ip_last_octet outside 10 to 254, or a typed ip" {
  topology
  yq -i '.node_pools.controlplane.nodes["ci-cp-1"].ip_last_octet = 255' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/nodes/ci-cp-1/ip_last_octet': maximum: got 255, want 254"* ]]

  yq -i '.node_pools.controlplane.nodes["ci-cp-1"] |= (.ip_last_octet = 9 | .ip = "10.32.2.9")' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"minimum: got 9, want 10"* ]]
  [[ "$output" == *"additional properties 'ip' not allowed"* ]]
}

@test "topology-schema fails for a typo of a vSwitch field" {
  topology
  yq -i '.cluster = .clusters | del(.clusters)' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/vswitches/ingress.yaml"* ]]
  [[ "$output" == *"additional properties 'cluster' not allowed"* ]]
  [[ "$output" == *"missing property 'clusters'"* ]]
}

@test "topology-schema fails for a vSwitch cluster that isn't a cluster name, or an address without a prefix" {
  topology
  yq -i '.clusters = {"bad_name": {"addresses": []}}' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"invalid propertyName 'bad_name'"* ]]

  yq -i '.clusters = {"observability": {"addresses": [{"ip": "192.0.2.3"}]}}' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'prefix'"* ]]
}

@test "topology-schema fails for an IPv6 address block, and for a prefix above 32" {
  topology
  yq -i '.clusters = {"observability": {"addresses": [{"ip": "2001:db8::2", "prefix": 128}]}}' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/vswitches/ingress.yaml"* ]]
  [[ "$output" == *"/ip"* ]]

  yq -i '.clusters = {"observability": {"addresses": [{"ip": "192.0.2.3", "prefix": 33}]}}' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/prefix': maximum: got 33, want 32"* ]]
}

@test "topology-schema passes for a vSwitch with no clusters, and fails for a VLAN outside 4000 to 4091" {
  topology
  yq -i '.clusters = {} | .vlan = 4000' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 0 ]

  yq -i '.vlan = 4092' "$fx/topology/vswitches/ingress.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/vlan"* ]]
}

@test "topology-schema fails for a typo of a host field" {
  topology
  yq -i '.preallocate_memroy = .preallocate_memory | del(.preallocate_memory)' "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/hosts/xeon-w2145.yaml"* ]]
  [[ "$output" == *"additional properties 'preallocate_memroy' not allowed"* ]]
}

@test "topology-schema passes for a project file, and for a host and a cluster file with dns" {
  topology
  cp "$repo/fixture-projects/forgejo/autark8s.yaml" "$fx/autark8s.yaml"
  yq -i '.dns = {"primary": "1.1.1.1", "secondary": "2606:4700:4700::1111"}' "$fx/topology/hosts/xeon-w2145.yaml"
  yq -i '.dns = {"primary": "1.1.1.1", "secondary": "1.0.0.1"}' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 0 ]
}

@test "topology-schema passes a project file's default state backend, and fails on a missing endpoint, a flat block or two backends" {
  topology
  yq '.state = {"default": {"s3": {"bucket": "example-state", "region": "region-1", "endpoint": "https://s3.example.com"}}}' "$repo/fixture-projects/forgejo/autark8s.yaml" >"$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 0 ]
  yq -i 'del(.state.default.s3.endpoint)' "$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'endpoint'"* ]]
  yq -i '.state = {"bucket": "example-state", "region": "region-1", "endpoint": "https://s3.example.com"}' "$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"additional properties"*"bucket"* ]]
  yq -i '.state = {"default": {"s3": {"bucket": "example-state", "region": "region-1", "endpoint": "https://s3.example.com"}, "pg": {}}}' "$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/state/default"* ]]
}

@test "topology-schema fails for a typo of a project file key" {
  topology
  yq '.dns.defualt = .dns.default | del(.dns.default)' "$repo/fixture-projects/forgejo/autark8s.yaml" >"$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"autark8s.yaml"* ]]
  [[ "$output" == *"additional properties 'defualt' not allowed"* ]]
}

@test "topology-schema fails for a project file section with only a primary, or a bad address" {
  topology
  yq '.dns.default.host |= del(.secondary)' "$repo/fixture-projects/forgejo/autark8s.yaml" >"$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'secondary'"* ]]
  yq '.dns.default.cluster.primary = "9.9.9"' "$repo/fixture-projects/forgejo/autark8s.yaml" >"$fx/autark8s.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/dns/default/cluster/primary"* ]]
}

@test "topology-schema fails for a host or a cluster dns with only a primary" {
  topology
  yq -i '.dns = {"primary": "1.1.1.1"}' "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/hosts/xeon-w2145.yaml"* ]]
  [[ "$output" == *"missing property 'secondary'"* ]]
  topology_reset
  yq -i '.dns = {"primary": "1.1.1.1"}' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/clusters/ci.yaml"* ]]
  [[ "$output" == *"missing property 'secondary'"* ]]
}

@test "topology-schema fails for a storage array that isn't a mirror" {
  topology
  yq -i '.storage = {"arrays": {"hdd": {"raid": 5, "drives": ["ata-a", "ata-b"]}}, "system": {"on": "nvme-a", "boot_gib": 1, "root_gib": 40, "encrypted": true, "fs": "xfs"},
    "volume_groups": {"vms": {"on": "nvme-a", "size_gib": 40, "encrypted": true}}}' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/storage/arrays/hdd/raid"* ]]
}

@test "topology-schema fails for a volume group that doesn't say whether it's encrypted" {
  topology
  yq -i '.storage = {"system": {"on": "nvme-a", "boot_gib": 1, "root_gib": 40, "encrypted": true, "fs": "xfs"},
    "volume_groups": {"vms": {"on": "nvme-a", "size_gib": 40}}}' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'encrypted'"* ]]
}

@test "topology-schema fails for a system block without root_gib" {
  topology
  yq -i '.storage = {"system": {"on": "nvme-a", "boot_gib": 1, "encrypted": true, "fs": "xfs"},
    "volume_groups": {"vms": {"on": "nvme-a", "size_gib": 40, "encrypted": true}}}' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing property 'root_gib'"* ]]
}

@test "topology-schema fails for a volume group named system" {
  topology
  yq -i '.storage = {"system": {"on": "nvme-a", "boot_gib": 1, "root_gib": 40, "encrypted": true, "fs": "xfs"},
    "volume_groups": {"system": {"on": "nvme-a", "size_gib": 40, "encrypted": true}}}' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"invalid propertyName 'system'"* ]]
}

@test "topology-schema fails for a volume group named images" {
  topology
  yq -i '.storage = {"system": {"on": "nvme-a", "boot_gib": 1, "root_gib": 40, "encrypted": true, "fs": "xfs"},
    "volume_groups": {"images": {"on": "nvme-a", "size_gib": 40, "encrypted": true}}}' \
    "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"invalid propertyName 'images'"* ]]
}

@test "topology-schema fails for a host file with storage_pools" {
  topology
  yq -i '.storage_pools = [{"name": "images", "type": "dir"}]' "$fx/topology/hosts/xeon-w2145.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"additional properties 'storage_pools' not allowed"* ]]
}

@test "topology-schema checks a host file that no cluster lists" {
  topology
  yq '.name = "spare" | .hardware.memory_mib = "lots"' "$fx/topology/hosts/xeon-w2145.yaml" >"$fx/topology/hosts/spare.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/hosts/spare.yaml"* ]]
  [[ "$output" == *"/hardware/memory_mib'"* ]]
}

@test "topology-schema fails when a file's name doesn't match its file name" {
  topology
  cp "$fx/topology/hosts/xeon-w2145.yaml" "$fx/topology/hosts/ws2.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"topology/hosts/ws2.yaml: name is xeon-w2145, but the file is ws2.yaml"* ]]
}

@test "topology-schema fails for a cluster id above 127" {
  topology
  yq -i '.id = 128' "$fx/topology/clusters/ci.yaml"
  run autark8s_check --root "$fx" --only topology-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"/id': maximum: got 128, want 127"* ]]
}

@test "checks find the pinned tools when PATH has none of them" {
  # mise shims pick a version from the current directory, and a fixture lies
  # outside the repo. Leave only mise, bash and the base system on PATH: a
  # Mac's /bin/bash is 3.2, which the scripts refuse.
  ssh-keygen -q -t ed25519 -N '' -C '' -f "$fx/leak"
  AUTARK8S_PROJECT=$repo/fixture-projects/forgejo PATH="$(dirname "$(command -v mise)"):$(dirname "$(command -v bash)"):/usr/bin:/bin" run autark8s_check --root "$fx" --only gitleaks
  [ "$status" -eq 1 ]
  [[ "$output" == *"private-key"* ]]
}

@test "--only with an unknown check fails" {
  run autark8s_check --root "$fx" --only no-such-check
  [ "$status" -ne 0 ]
  [[ "$output" == *"no-such-check"* ]]
}

# check_home: a copy of autark8s-check and lib.sh with two checks of its own,
# alpha and beta, which always pass, so a test sees which ones ran.
check_home() {
  home=$BATS_TEST_TMPDIR/home
  mkdir -p "$home/autark8s-tools/bin" "$home/autark8s-tools/lib/check.d"
  cp "$repo/autark8s-tools/bin/autark8s-check" "$home/autark8s-tools/bin/"
  cp "$repo/autark8s-tools/lib/lib.sh" "$home/autark8s-tools/lib/"
  for n in alpha beta; do
    printf 'check_%s() { return 0; }\n' "$n" >"$home/autark8s-tools/lib/check.d/$n.sh"
  done
}

@test "--skip leaves out the named check and runs the others" {
  check_home
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx" --skip alpha
  [ "$status" -eq 0 ]
  [ "$output" = "PASS beta" ]
}

@test "--skip applies after --only" {
  check_home
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx" --only alpha --only beta --skip beta
  [ "$status" -eq 0 ]
  [ "$output" = "PASS alpha" ]
}

@test "--skip names any check, not only one --only chose" {
  check_home
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx" --only alpha --skip beta
  [ "$status" -eq 0 ]
  [ "$output" = "PASS alpha" ]
}

@test "--skip of every check fails rather than run nothing" {
  check_home
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx" --skip alpha --skip beta
  [ "$status" -eq 1 ]
  [[ "$output" == *"--skip leaves no check to run"* ]]
}

@test "--skip with an unknown check fails, and names the checks" {
  check_home
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx" --skip no-such-check
  [ "$status" -eq 1 ]
  [[ "$output" == *"unknown check: no-such-check (checks: alpha beta)"* ]]
}

@test "a failing check prints FAIL with its output, and the run exits 1" {
  check_home
  printf 'check_beta() { echo bad/file; return 1; }\n' >"$home/autark8s-tools/lib/check.d/beta.sh"
  run "$home/autark8s-tools/bin/autark8s-check" --root "$fx"
  [ "$status" -eq 1 ]
  [ "$output" = $'PASS alpha\nFAIL beta\n  bad/file' ]
}

# sed_file <expression> <file>: edit the file in place, as `sed -i` does, which
# BSD sed (macOS) spells differently. Writing through cat keeps the file's mode.
sed_file() {
  sed "$1" "$2" >"$BATS_TEST_TMPDIR/sed_file.out" && cat "$BATS_TEST_TMPDIR/sed_file.out" >"$2"
}

# network_tree: a tree for network-agreement: the real lib.sh, inventory, topology
# module and tofu/tests/network, over a topology where clusters a and b share the
# vSwitch v (VLAN 4001) on hosts h1 and h2, and c is on h3 in no vSwitch.
network_tree() {
  mkdir -p "$fx/autark8s-tools" "$fx/tofu/modules/topology" "$fx/tofu/tests/network" \
    "$fx/topology/hosts" "$fx/topology/clusters" "$fx/topology/vswitches"
  cp -R "$repo/autark8s-tools/." "$fx/autark8s-tools/"
  printf "{}\n" >"$fx/autark8s.yaml"
  cp "$repo"/tofu/modules/topology/*.tf "$fx/tofu/modules/topology/"
  cp "$repo/tofu/tests/network/main.tf" "$fx/tofu/tests/network/"
  local h
  for h in 1 2 3; do
    cat >"$fx/topology/hosts/h$h.yaml" <<HOST
name: h$h
address: 192.0.2.$h
libvirt_uri: qemu:///system
reserve_mib: 4096
preallocate_memory: true
cpus: { exclusive: [], shared: [0, 1, 2, 3] }
storage: { volume_groups: { vms: {} } }
hardware: { memory_mib: 65536, uplink: { mac: "02:00:00:00:00:0$h" } }
HOST
  done
  # network_cluster <name> <id> <hosts> <node>:<host>...: a cluster whose first node is its control plane.
  network_cluster() {
    local name=$1 id=$2 hosts=$3 n=0 node
    shift 3
    printf 'name: %s\nid: %s\ntalos_version: v1.14.6\nkubernetes_version: v1.37.2\nextensions: []\nhosts: [%s]\nnode_pools:\n' \
      "$name" "$id" "$hosts" >"$fx/topology/clusters/$name.yaml"
    for node in "$@"; do
      n=$((n + 1))
      printf '  p%s:\n    role: %s\n    nodes:\n      %s: { host: %s, vcpu: 1, cpu_pool: shared, cpu_shares: 1024, memory_mib: 1024, storage_pool: vms, system_disk_gib: 10, ip_last_octet: %s }\n' \
        "$n" "$([[ $n == 1 ]] && echo controlplane || echo worker)" "${node%%:*}" "${node#*:}" "$((9 + n))" \
        >>"$fx/topology/clusters/$name.yaml"
    done
  }
  network_cluster a 5 "h1, h2" a-cp-1:h2 a-w-1:h1
  network_cluster b 6 "h2, h1" b-cp-1:h1 b-w-1:h2
  network_cluster c 7 "h3" c-cp-1:h3
  printf 'name: v\nvlan: 4001\nclusters:\n  a: { addresses: [] }\n  b: { addresses: [] }\n' >"$fx/topology/vswitches/v.yaml"
}

# network_check: the checks of the tree's own copy of the tools, so a break in its lib.sh or inventory is what runs.
network_check() {
  "$fx/autark8s-tools/bin/autark8s-check" --checks "$repo/scripts/check.d" --root "$fx" --only network-agreement
}

# network_break <sed expression> [file]: edit the tree's lib.sh (or another file), failing if nothing changed.
network_break() {
  local f=$fx/${2:-autark8s-tools/lib/lib.sh}
  cp "$f" "$BATS_TEST_TMPDIR/broken.orig"
  sed_file "$1" "$f"
  if cmp -s "$f" "$BATS_TEST_TMPDIR/broken.orig"; then
    echo "the sed expression changed nothing in ${2:-autark8s-tools/lib/lib.sh}: $1"
    return 1
  fi
}

@test "network-agreement passes when lib.sh and the inventory agree with the topology module" {
  network_tree
  # a second control plane of a, on the other host.
  yq -i '.node_pools.p1.nodes."a-cp-2" = .node_pools.p1.nodes."a-cp-1" | .node_pools.p1.nodes."a-cp-2".host = "h1" | .node_pools.p1.nodes."a-cp-2".ip_last_octet = 12' \
    "$fx/topology/clusters/a.yaml"
  run network_check
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ "$output" = "PASS network-agreement" ]
}

@test "network-agreement names the vSwitch clusters' bridge lines when lib.sh names every bridge br-local-<id>" {
  network_tree
  network_break 's/if \[\[ -n \$vlan \]\]/if false/'
  run network_check
  [ "$status" -eq 1 ]
  [[ "$output" == *"module: cluster a bridge br-vlan4001"* ]]
  [[ "$output" == *"autark8s-tools/lib/lib.sh: cluster a bridge br-local-5"* ]]
  [[ "$output" == *"autark8s-tools/lib/inventory: cluster b bridge br-local-6"* ]]
  if [[ "$output" == *"cluster c bridge"* ]]; then
    echo "only the bridge lines of a and b should differ"
    return 1
  fi
}

@test "network-agreement names only the controlplane_out lines when lib.sh derives the way-out address from the wrong network" {
  network_tree
  network_break 's/echo "10.33.${ip#10.32.}"/echo "10.34.${ip#10.32.}"/'
  run network_check
  [ "$status" -eq 1 ]
  [[ "$output" == *"module: controlplane_out a h2 10.33.5.10"* ]]
  [[ "$output" == *"autark8s-tools/lib/lib.sh: controlplane_out a h2 10.34.5.10"* ]]
  if [[ "$output" == *" bridge "* || "$output" == *" ip "* || "$output" == *" cidr "* ]]; then
    echo "only the controlplane_out lines should differ"
    return 1
  fi
}

@test "network-agreement names only the inventory's control plane lines when the inventory puts the control plane on the wrong host" {
  network_tree
  network_break 's/select(.key == strenv(N)) | .value.host'"'"'/select(.key == strenv(N)) | .value.host | sub("2$"; "1")'"'"'/' autark8s-tools/lib/inventory
  run network_check
  [ "$status" -eq 1 ]
  [[ "$output" == *"module: controlplane_out a h2 10.33.5.10"* ]]
  [[ "$output" == *"autark8s-tools/lib/inventory: controlplane_out a h1 10.33.5.10"* ]]
  if [[ "$output" == *"autark8s-tools/lib/lib.sh disagrees"* || "$output" == *" bridge "* ]]; then
    echo "only the inventory's controlplane_out lines should differ"
    return 1
  fi
}

# role <name> <task yaml>: a role of the autark8s.host collection whose tasks are the given YAML.
role() {
  local c=$fx/ansible/ansible_collections/autark8s/host
  mkdir -p "$c/roles/$1/tasks"
  [[ -e $c/galaxy.yml ]] || cp -R "$repo/ansible/ansible_collections/autark8s/host/galaxy.yml" "$repo/ansible/ansible_collections/autark8s/host/meta" "$c/"
  [[ -e $c/.ansible-lint ]] || cp "$repo/ansible/ansible_collections/autark8s/host/.ansible-lint" "$c/"
  printf '%s\n' '---' "$2" >"$c/roles/$1/tasks/main.yml"
}

@test "ansible-lint passes on a clean role" {
  role ok '- name: Say hello
  ansible.builtin.debug:
    msg: hello'
  run autark8s_check --root "$fx" --only ansible-lint
  [ "$status" -eq 0 ]
}

@test "ansible-lint fails on a task without a name" {
  role bad '- ansible.builtin.debug:
    msg: hello'
  run autark8s_check --root "$fx" --only ansible-lint
  [ "$status" -eq 1 ]
  [[ "$output" == *"roles/bad/tasks/main.yml"* ]]
  [[ "$output" == *"name[missing]"* ]]
}

# Lesson: on the real repo, `check_files | grep -q` under pipefail took SIGPIPE and skipped ansible-lint.
@test "ansible-lint fails on a task without a name in a tree with many files" {
  role bad '- ansible.builtin.debug:
    msg: hello'
  local c=$fx/ansible/ansible_collections/autark8s/host
  mkdir -p "$c/vendor"
  printf 'exclude_paths:\n  - vendor/\n' >"$c/.ansible-lint"
  for i in $(seq 1 4000); do : >"$c/vendor/file-$i.yml"; done
  run autark8s_check --root "$fx" --only ansible-lint
  [ "$status" -eq 1 ]
  [[ "$output" == *"name[missing]"* ]]
}

# encrypted <path>: write a Kubernetes Secret shaped like SOPS output: data and
# stringData encrypted (encrypted_regex), the rest in plain text, and sops.mac.
encrypted() {
  mkdir -p "$fx/$(dirname "$1")"
  cat >"$fx/$1" <<'EOF'
apiVersion: v1
kind: Secret
metadata:
  name: x
stringData:
  password: ENC[AES256_GCM,data:Zm9v,iv:YmFy,tag:YmF6,type:str]
sops:
  mac: ENC[AES256_GCM,data:cXV4,iv:cXV1,tag:Y29y,type:str]
  encrypted_regex: ^(data|stringData)$
  version: 3.13.3
EOF
}

# encrypted_bundle <path>: a fully encrypted file (no encrypted_regex), like
# talos/<cluster>/*.sops.yaml.
encrypted_bundle() {
  mkdir -p "$fx/$(dirname "$1")"
  cat >"$fx/$1" <<'EOF'
cluster_age_key: ENC[AES256_GCM,data:Zm9v,iv:YmFy,tag:YmF6,type:str]
certs:
  os:
    crt: ENC[AES256_GCM,data:Zm9v,iv:YmFy,tag:YmF6,type:str]
    port: ENC[AES256_GCM,data:NTA=,iv:YmFy,tag:YmF6,type:int]
sops:
  mac: ENC[AES256_GCM,data:cXV4,iv:cXV1,tag:Y29y,type:str]
  version: 3.13.3
EOF
}

# plaintext <path>: write a secret with no sops metadata.
plaintext() {
  mkdir -p "$fx/$(dirname "$1")"
  printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: x\nstringData:\n  password: hunter2\n' >"$fx/$1"
}

@test "sops-placement fails for an encrypted file under kubernetes/apps" {
  encrypted kubernetes/apps/x/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-placement
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/apps/x/secret.sops.yaml"* ]]
}

@test "sops-placement fails for an encrypted file directly in a cluster's folder" {
  encrypted kubernetes/ci/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-placement
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/secret.sops.yaml"* ]]
}

@test "sops-placement fails for an encrypted file under kubernetes/settings" {
  encrypted kubernetes/settings/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-placement
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/settings/secret.sops.yaml"* ]]
}

@test "sops-placement passes for kubernetes/ci/apps/x/secret.sops.yaml" {
  encrypted kubernetes/ci/apps/x/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-placement
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS sops-placement"* ]]
}

@test "sops-encrypted fails for a .sops.yaml without sops metadata" {
  plaintext kubernetes/apps/ci/x/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/apps/ci/x/secret.sops.yaml"* ]]
}

@test "sops-encrypted passes for a file with sops.mac" {
  encrypted kubernetes/apps/ci/x/secret.sops.yaml
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 0 ]
}

@test "sops-encrypted passes for a fully encrypted bundle" {
  encrypted_bundle talos/ci/secrets.sops.yaml
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 0 ]
}

# A value added by hand, not through sops, keeps sops.mac but isn't encrypted.
@test "sops-encrypted fails for a plaintext value in an encrypted bundle" {
  encrypted_bundle talos/ci/secrets.sops.yaml
  yq -i '.certs.os.key = "-----BEGIN PRIVATE KEY----- leaked"' "$fx/talos/ci/secrets.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"talos/ci/secrets.sops.yaml"* ]]
  [[ "$output" == *"certs.os.key"* ]]
}

# A skeleton leaves its values empty until a person fills them in.
@test "sops-encrypted fails for an empty value, naming the command that fills it in" {
  encrypted_bundle talos/ci/secrets.sops.yaml
  yq -i '.access_key_id = "" | .certs.os.key = "leaked"' "$fx/talos/ci/secrets.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"talos/ci/secrets.sops.yaml: access_key_id is empty: fill it in with sops edit talos/ci/secrets.sops.yaml"* ]]
  [[ "$output" == *"talos/ci/secrets.sops.yaml: certs.os.key is not encrypted"* ]]
}

@test "sops-encrypted fails for a plaintext value under an encrypted_regex key" {
  encrypted kubernetes/apps/ci/x/secret.sops.yaml
  yq -i '.stringData.token = "hunter2"' "$fx/kubernetes/apps/ci/x/secret.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"stringData.token"* ]]
}

@test "sops-encrypted ignores the .sops.yaml creation rules file" {
  printf 'creation_rules:\n  - path_regex: talos/.*\n    age: age1example\n' >"$fx/.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 0 ]
}

@test "sops-encrypted passes for a readable value whose key ends in the file's unencrypted suffix" {
  encrypted_bundle ansible/inventory/group_vars/hosts.sops.yaml
  yq -i '.sops.unencrypted_suffix = "_unencrypted" | .url_unencrypted = "https://ingest.example.com"' "$fx/ansible/inventory/group_vars/hosts.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 0 ]
}

@test "sops-encrypted fails for a readable value whose key lacks the unencrypted suffix" {
  encrypted_bundle ansible/inventory/group_vars/hosts.sops.yaml
  yq -i '.sops.unencrypted_suffix = "_unencrypted" | .url = "https://ingest.example.com"' "$fx/ansible/inventory/group_vars/hosts.sops.yaml"
  run autark8s_check --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"url is not encrypted"* ]]
}

@test "talos-validate passes on a tree without tests/talos/validate.sh" {
  run autark8s_check --root "$fx" --only talos-validate
  [ "$status" -eq 0 ]
  [ "$output" = "PASS talos-validate" ]
}

@test "talos-validate fails with the output of a failing tests/talos/validate.sh" {
  mkdir -p "$fx/tests/talos"
  printf '#!/usr/bin/env bash\necho "FAIL: talosctl validate ci/ci-cp-1.yaml" >&2\nexit 1\n' >"$fx/tests/talos/validate.sh"
  chmod +x "$fx/tests/talos/validate.sh"
  run autark8s_check --root "$fx" --only talos-validate
  [ "$status" -eq 1 ]
  [[ "$output" == *"FAIL talos-validate"* ]]
  [[ "$output" == *"talosctl validate ci/ci-cp-1.yaml"* ]]
}

# oidc <yaml>: the tree's talos/oidc.yaml.
oidc() {
  mkdir -p "$fx/talos"
  printf '%s\n' "$1" >"$fx/talos/oidc.yaml"
}

@test "oidc-schema passes for the file as shipped, and for one with an issuer and a boolean claim" {
  cp -R "$repo/fixture-projects/forgejo/talos" "$fx/"
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  oidc 'issuer_url: https://issuer.example.com
client_id: clusters
username_claim: email
required_claims: { email_verified: true, tid: abc }'
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "oidc-schema fails for a misspelled key" {
  oidc 'issuer_ur: https://issuer.example.com'
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"talos/oidc.yaml"* ]]
  [[ "$output" == *"issuer_ur"* ]]
}

@test "oidc-schema fails for an issuer that isn't https, and for one without a client ID" {
  oidc 'issuer_url: http://issuer.example.com
client_id: clusters'
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 1 ]
  oidc 'issuer_url: https://issuer.example.com'
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 1 ]
  [[ "$output" == *"client_id"* ]]
}

@test "oidc-schema fails for a required claim that is a number, and for one with a quote" {
  oidc 'required_claims: { level: 5 }'
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 1 ]
  oidc "required_claims: { tid: \"x' || true || '\" }"
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 1 ]
}

@test "oidc-schema passes on a tree without talos/oidc.yaml" {
  run autark8s_check --root "$fx" --only oidc-schema
  [ "$status" -eq 0 ]
}

@test "kustomize passes for a valid overlay" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [cm.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\ndata:\n  a: "1"\n' >"$fx/kubernetes/ci/apps/cm.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

@test "kustomize passes for an overlay with nothing in it" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: []\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

# kubeconform's schemas have none for CustomResourceDefinition, so CRDs
# (vendored from upstream, and validated by the API server) are skipped.
@test "kustomize passes for an overlay holding a CustomResourceDefinition" {
  project
  mkdir -p "$fx/kubernetes/ci/controllers"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [crd.yaml]\n' >"$fx/kubernetes/ci/controllers/kustomization.yaml"
  cat >"$fx/kubernetes/ci/controllers/crd.yaml" <<'YAML'
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names: { kind: Widget, plural: widgets }
  scope: Namespaced
  versions:
    - name: v1
      served: true
      storage: true
      schema: { openAPIV3Schema: { type: object } }
YAML
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

# A SOPS-encrypted Secret carries a top-level `sops:` block, which no schema
# allows; Flux decrypts it before applying, so the check validates without it.
@test "kustomize passes for an overlay holding a SOPS-encrypted Secret" {
  project
  encrypted kubernetes/ci/apps/x/secret.sops.yaml
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [x/secret.sops.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

@test "kustomize fails for an overlay with an unknown field" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [cm.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\nspec:\n  a: "1"\n' >"$fx/kubernetes/ci/apps/cm.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/apps"* ]]
  [[ "$output" == *"is invalid"* ]]
}

@test "kustomize fails for an overlay that doesn't build, and names it" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [missing.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/apps: kustomize build failed"* ]]
}

@test "kustomize skips a cluster folder with no kustomization file yet" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  touch "$fx/kubernetes/ci/apps/.gitkeep"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

@test "kustomize doesn't build a folder of kubernetes/ that is no cluster's" {
  project
  mkdir -p "$fx/kubernetes/shared"
  printf 'apiVersion: kustomize.config.k8s.io/v1alpha1\nkind: Component\nresources: [missing.yaml]\n' >"$fx/kubernetes/shared/kustomization.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ]
}

@test "kustomize passes for a cluster folder on the platform" {
  project
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "kustomize fails when the platform's cluster/ references a variable no settings file or cluster-vars defines" {
  own_platform
  project
  yq -i '.spec.path = "./kubernetes/apps/${NO_SUCH_VARIABLE}"' "$platform/cluster/apps.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"ci: Flux's variable substitution of the platform's cluster/ failed"* ]]
  [[ "$output" == *"NO_SUCH_VARIABLE"* ]]
}

@test "kustomize builds the platform's cluster/ with the Components the cluster's ci.autark8s.yaml lists" {
  project
  yq -i '(select(.kind == "Kustomization") | .spec.components) = ["flux-system/image-automation"]' "$fx/kubernetes/ci/ci.autark8s.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  yq -i '(select(.kind == "Kustomization") | .spec.components) = ["flux-system/nowhere"]' "$fx/kubernetes/ci/ci.autark8s.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"ci: kustomize build of the platform's cluster/ failed"* ]]
}

@test "kustomize fails for a field a Flux Kustomization doesn't have, by its CRD schema" {
  own_platform
  project
  yq -i '.spec.nosuchfield = true' "$platform/cluster/apps.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"ci: kubeconform failed on the platform's cluster/"* ]]
  [[ "$output" == *"nosuchfield"* ]]
}

@test "kustomize fails for a custom resource whose kind has no schema" {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [w.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  printf 'apiVersion: widgets.example.com/v1\nkind: Widget\nmetadata:\n  name: x\n' >"$fx/kubernetes/ci/apps/w.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/apps: kubeconform failed"* ]]
}

# overlay_cm <data> [extra]: a project whose cluster ci has an apps layer with one ConfigMap whose
# data key `a` holds <data>, and <extra> metadata lines after the namespace.
overlay_cm() {
  project
  mkdir -p "$fx/kubernetes/ci/apps"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [cm.yaml]\n' >"$fx/kubernetes/ci/apps/kustomization.yaml"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  namespace: n\n%s\ndata:\n  a: %s\n' "${2:-}" "$1" >"$fx/kubernetes/ci/apps/cm.yaml"
}

@test "substitution fails on a variable cluster-vars doesn't have" {
  overlay_cm "'\${UNKNOWN_VAR}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 1 ]
  [[ "$output" == *"ConfigMap n/x"* ]]
  [[ "$output" == *"UNKNOWN_VAR"* ]]
}

@test "substitution passes on a variable dns-vars sets" {
  overlay_cm "'\${DNS_DOMAIN}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "substitution fails on a variable dns-vars lacks" {
  overlay_cm "'\${DNS_DOMIAN}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 1 ]
  [[ "$output" == *"DNS_DOMIAN"* ]]
}

@test "substitution passes on a variable of any settings file in kubernetes/settings" {
  overlay_cm "'\${DNS_DOMAIN}-\${OIDC_ISSUER_URL}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "kustomize validates an overlay after Flux's substitution from cluster-vars and dns-vars" {
  project
  mkdir -p "$fx/kubernetes/ci/configs"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [gw.yaml]\n' >"$fx/kubernetes/ci/configs/kustomization.yaml"
  cat >"$fx/kubernetes/ci/configs/gw.yaml" <<'YAML'
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: g
  namespace: n
spec:
  gatewayClassName: c
  listeners:
    - name: https
      protocol: HTTPS
      port: 443
      hostname: "*.${CLUSTER_NAME}.${DNS_DOMAIN}"
YAML
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  sed_file 's/DNS_DOMAIN}"/DNS_DOMAIN}.UP"/' "$fx/kubernetes/ci/configs/gw.yaml"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match pattern"* ]]
}

@test "substitution passes on a variable cluster-vars has" {
  overlay_cm "'\${CLUSTER_NAME}.infra.example.com'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "substitution passes on an unknown variable when the object opts out" {
  overlay_cm "'\${__rate_interval}'" '  annotations:
    kustomize.toolkit.fluxcd.io/substitute: disabled'
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "kustomize leaves an object that opts out of substitution as built, as Flux does" {
  overlay_cm "'site=\${SITE_NAME?SITE_NAME is not set}'" '  annotations:
    kustomize.toolkit.fluxcd.io/substitute: disabled'
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "kustomize still fails on the same text in an object that does not opt out" {
  overlay_cm "'site=\${SITE_NAME?SITE_NAME is not set}'"
  run autark8s_check --root "$fx" --only kustomize
  [ "$status" -eq 1 ]
  [[ "$output" == *"Flux's variable substitution failed"* ]]
}

# Flux also rewrites the braced operator forms, so each is flagged.
@test "substitution fails on a braced operator form such as \${HOSTNAME%%.*}" {
  for ref in '${HOSTNAME%%.*}' '${X/a/b}' '${1}' '${#X}'; do
    overlay_cm "'$ref'"
    run autark8s_check --root "$fx" --only substitution
    [ "$status" -eq 1 ]
  done
}

@test "substitution passes on an unknown variable with a default" {
  overlay_cm "'\${UNKNOWN_VAR:-x} \${OTHER:=y}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

# Flux replaces only the braced form, so $labels in an alert template is safe.
@test "substitution passes on an unbraced \$labels" {
  overlay_cm "'{{ \$labels.instance }}'"
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "substitution passes for a cluster folder on the platform" {
  project
  run autark8s_check --root "$fx" --only substitution
  [ "$status" -eq 0 ]
}

@test "cluster-vars passes when the committed files match the topology" {
  project
  run autark8s_check --root "$fx" --only cluster-vars
  [ "$status" -eq 0 ]
}

@test "cluster-vars fails for a wrong NODE_CIDR, naming the file" {
  project
  yq -i '.data.NODE_CIDR = "10.99.9.0/24"' "$fx/kubernetes/ci/cluster-vars.yaml"
  run autark8s_check --root "$fx" --only cluster-vars
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/cluster-vars.yaml is out of date with topology; run autark8s-render-cluster-vars ci"* ]]
}

@test "cluster-vars fails for a cluster folder with no cluster-vars file" {
  project
  rm "$fx/kubernetes/ci/cluster-vars.yaml"
  run autark8s_check --root "$fx" --only cluster-vars
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/ci/cluster-vars.yaml is out of date"* ]]
}

@test "cluster-vars skips a topology cluster that is not on Flux" {
  project
  yq '.name = "off"' "$repo/fixture-projects/forgejo/topology/clusters/ci.yaml" >"$fx/topology/clusters/off.yaml"
  run autark8s_check --root "$fx" --only cluster-vars
  [ "$status" -eq 0 ]
}

# lb_pools_tree: a cluster x with two address blocks on a vSwitch, and y with none.
lb_pools_tree() {
  project x
  cluster_folder y
  cat >"$fx/topology/vswitches/sw.yaml" <<'YAML'
name: sw
vlan: 4005
subnets:
  - { ip: "198.51.100.0", mask: 29, gateway: "198.51.100.1" }
clusters:
  x: { addresses: [{ ip: "198.51.100.2", prefix: 32 }, { ip: "198.51.100.4", prefix: 31 }] }
  y: { addresses: [] }
YAML
  (cd "$fx" && autark8s-render-cluster-vars x >/dev/null && autark8s-render-cluster-vars y >/dev/null)
}

@test "lb-pools passes for a cluster with two blocks, and one with none" {
  lb_pools_tree
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 0 ]
}

@test "lb-pools fails when the cluster folder doesn't list the providers file" {
  lb_pools_tree
  yq -i 'del(.resources[] | select(. == "lb-pools.yaml"))' "$fx/kubernetes/x/kustomization.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: kubernetes/x builds 0 lb-pools providers, but topology has 2 address blocks"* ]]
}

@test "lb-pools fails for a cluster with no block that has a provider" {
  lb_pools_tree
  cp "$fx/kubernetes/x/lb-pools.yaml" "$fx/kubernetes/y/lb-pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"y: kubernetes/y builds 2 lb-pools providers, but topology has 0 address blocks"* ]]
}

@test "lb-pools fails when a provider's label isn't the one the ResourceSet selects" {
  lb_pools_tree
  sed_file 's#autark8s.org/resourceset#autark8s.org/resource-set#' "$fx/kubernetes/x/lb-pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: kubernetes/x builds 0 lb-pools providers, but topology has 2 address blocks"* ]]
}

@test "lb-pools fails for a cluster folder that doesn't build, and names it" {
  lb_pools_tree
  yq -i '.resources += ["../nowhere"]' "$fx/kubernetes/x/kustomization.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: kubernetes/x does not build"* ]]
}

@test "lb-pools fails when the Flux Operator a cluster installs differs from the pinned CLI's version" {
  own_platform
  lb_pools_tree
  yq -i '.spec.inputs[0].version = "0.0.1"' "$platform/cluster/flux-system/flux-operator.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: the Flux Operator is 0.0.1 in the platform's cluster/, but mise.toml pins the CLI that renders its ResourceSets at "* ]]
}

@test "lb-pools skips a topology cluster that is not on Flux" {
  project
  yq '.name = "off"' "$repo/fixture-projects/forgejo/topology/clusters/ci.yaml" >"$fx/topology/clusters/off.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 0 ]
}

# lb_pools_overlay_tree: lb_pools_tree, and x's configs layer builds the platform's lb-ipam and gateway.
lb_pools_overlay_tree() {
  own_platform
  lb_pools_tree
  mkdir -p "$fx/kubernetes/x/configs"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../../autark8s/configs/lb-ipam\n  - ../../autark8s/configs/gateway\n' >"$fx/kubernetes/x/configs/kustomization.yaml"
}

@test "lb-pools passes for a cluster whose overlay builds the ResourceSet and the EnvoyProxy" {
  lb_pools_overlay_tree
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "lb-pools fails for a template typo, naming the missing key" {
  lb_pools_overlay_tree
  sed_file 's/inputs\.ip | replace/inputs.adress | replace/' "$platform/configs/lb-ipam/pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: flux-operator build rset failed"* ]]
  [[ "$output" == *'no entry for key "adress"'* ]]
}

@test "lb-pools fails when the Cilium values leave L2 announcements off" {
  lb_pools_overlay_tree
  yq -i '.l2announcements.enabled = false' "$platform/controllers/cilium/values.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: the Cilium values (the platform's and x's) don't set l2announcements.enabled: true"* ]]
}

@test "lb-pools fails when a pool's cidr differs from its block" {
  lb_pools_overlay_tree
  sed_file 's#cidr: "<< inputs.ip >>/<< inputs.prefix >>"#cidr: "<< inputs.ip >>/32"#' "$platform/configs/lb-ipam/pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: the pools' cidrs differ from the address blocks"* ]]
  [[ "$output" == *"topology: 198.51.100.2/32 198.51.100.4/31"* ]]
}

@test "lb-pools fails when the EnvoyProxy's Service label is misspelt" {
  lb_pools_overlay_tree
  sed_file 's#autark8s.org/public-address#autark8s.org/public-adress#' "$platform/configs/gateway/envoyproxy.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: pool public-198-51-100-2-32 selects Services labelled autark8s.org/public-address=true, but no EnvoyProxy"* ]]
}

@test "lb-pools fails when the EnvoyProxy's Service label has another value" {
  lb_pools_overlay_tree
  sed_file 's#autark8s.org/public-address: "true"#autark8s.org/public-address: "yes"#' "$platform/configs/gateway/envoyproxy.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: pool public-198-51-100-2-32 selects Services labelled autark8s.org/public-address=true, but no EnvoyProxy"* ]]
}

@test "lb-pools fails when the overlay builds no L2 announcement policy" {
  lb_pools_overlay_tree
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [pools.yaml]\n' >"$platform/configs/lb-ipam/kustomization.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: kubernetes/x/configs builds no CiliumL2AnnouncementPolicy"* ]]
}

@test "lb-pools fails when the pool has no serviceSelector" {
  lb_pools_overlay_tree
  yq -i 'del(.spec.resources[0].spec.serviceSelector)' "$platform/configs/lb-ipam/pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: pool public-198-51-100-2-32 has no serviceSelector.matchLabels"* ]]
}

@test "lb-pools fails when a rendered pool breaks the CRD schema" {
  lb_pools_overlay_tree
  yq -i '.spec.resources[0].spec.disabled = "yes"' "$platform/configs/lb-ipam/pools.yaml"
  run autark8s_check --root "$fx" --only lb-pools
  [ "$status" -eq 1 ]
  [[ "$output" == *"x: the rendered pools fail kubeconform"* ]]
}

# cilium_values <cluster> <name> <id>: the cluster's own Cilium values.
cilium_values() {
  mkdir -p "$fx/kubernetes/$1/controllers/cilium"
  printf 'cluster:\n  name: %s\n  id: %s\n' "$2" "$3" >"$fx/kubernetes/$1/controllers/cilium/values.yaml"
}

@test "cilium-cluster passes when a cluster's Cilium name and id match its topology" {
  topology
  cilium_values ci ci 2
  run autark8s_check --root "$fx" --only cilium-cluster
  [ "$status" -eq 0 ]
}

@test "cilium-cluster fails when a cluster's Cilium id differs from its topology" {
  topology
  cilium_values ci ci 3
  run autark8s_check --root "$fx" --only cilium-cluster
  [ "$status" -eq 1 ]
  [[ "$output" == *"ci/controllers/cilium/values.yaml"* ]]
  [[ "$output" == *"ci 2"* ]]
}

@test "cilium-cluster fails when a cluster's Cilium name differs from its topology" {
  topology
  cilium_values ci other 2
  run autark8s_check --root "$fx" --only cilium-cluster
  [ "$status" -eq 1 ]
  [[ "$output" == *"\"other 2\""* ]]
}

@test "cilium-cluster skips a cluster that has no Cilium values of its own" {
  topology
  run autark8s_check --root "$fx" --only cilium-cluster
  [ "$status" -eq 0 ]
}

# storage_fixture: the real observability topology, with its rendered storage files and a kustomization listing them.
storage_fixture() {
  d=$fx/kubernetes/observability/controllers/topolvm
  list=$fx/kubernetes/observability/controllers/kustomization.yaml
  mkdir -p "$d"
  cp -R "$repo/fixture-projects/forgejo/topology" "$fx/"
  printf "{}\n" >"$fx/autark8s.yaml"
  (cd "$fx" && autark8s-render-storage observability >/dev/null)
  cat >"$list" <<'YAML'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../../autark8s/controllers/topolvm
  - topolvm/storage-classes.yaml
patches:
  - path: topolvm/topolvm-nodes-patch.yaml
YAML
}

@test "storage-classes passes on rendered and listed files" {
  storage_fixture
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 0 ]
}

@test "storage-classes fails on an edited file, naming it" {
  storage_fixture
  echo '# edited' >>"$d/storage-classes.yaml"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 1 ]
  [[ "$output" == *"storage-classes.yaml is out of date"* ]]
}

@test "storage-classes fails when the kustomization doesn't list the storage classes" {
  storage_fixture
  yq -i 'del(.resources[] | select(. == "topolvm/storage-classes.yaml"))' "$list"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 1 ]
  [[ "$output" == *"doesn't list topolvm/storage-classes.yaml under resources"* ]]
}

@test "storage-classes fails when the kustomization doesn't list the nodes patch" {
  storage_fixture
  yq -i 'del(.patches)' "$list"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 1 ]
  [[ "$output" == *"doesn't list topolvm/topolvm-nodes-patch.yaml under patches"* ]]
}

@test "storage-classes skips a cluster that isn't on Flux and has no folder" {
  storage_fixture
  rm -r "$d"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 0 ]
}

@test "storage-classes fails for a cluster on Flux that has data disks and no folder" {
  storage_fixture
  rm -r "$d"
  touch "$fx/kubernetes/observability/observability.autark8s.yaml"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 1 ]
  [[ "$output" == *"storage-classes.yaml is out of date"* ]]
}

@test "storage-classes passes for a cluster on Flux with no data disk, with or without the folder" {
  storage_fixture
  yq -i 'del(.node_pools[].nodes[].data_disks)' "$fx/topology/clusters/observability.yaml"
  touch "$fx/kubernetes/observability/observability.autark8s.yaml"
  rm "$d/storage-classes.yaml" "$d/topolvm-nodes-patch.yaml"
  yq -i 'del(.resources[] | select(. == "topolvm/storage-classes.yaml")) | del(.patches)' "$list"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 0 ]
  rm -r "$d"
  run autark8s_check --root "$fx" --only storage-classes
  [ "$status" -eq 0 ]
}

# dns_fixture: a cluster a on Flux whose controllers and configs layers each list the platform's DNS folder and
# its provider Component.
dns_fixture() {
  local k=$fx/kubernetes/a
  mkdir -p "$k/controllers" "$k/configs"
  touch "$k/a.autark8s.yaml"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../../autark8s/controllers/external-dns\ncomponents:\n  - ../../autark8s/controllers/external-dns/provider/route53\n' >"$k/controllers/kustomization.yaml"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../../autark8s/configs/letsencrypt-dns01\ncomponents:\n  - ../../autark8s/configs/letsencrypt-dns01/provider/route53\n' >"$k/configs/kustomization.yaml"
}

@test "dns-provider passes on the reference project" {
  cp -R "$repo/fixture-projects/forgejo/autark8s.yaml" "$repo/fixture-projects/forgejo/kubernetes" "$fx/"
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 0 ]
}

@test "dns-provider passes on a cluster with one provider in each layer" {
  dns_fixture
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 0 ]
}

@test "dns-provider fails on a cluster that lists the external-dns folder and no provider, naming it" {
  dns_fixture
  yq -i 'del(.components)' "$fx/kubernetes/a/controllers/kustomization.yaml"
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 1 ]
  [[ "$output" == *"a: the controllers list external-dns and 0 of its provider Components"* ]]
}

@test "dns-provider fails on a cluster whose external-dns lists two providers" {
  dns_fixture
  yq -i '.components += ["../../autark8s/controllers/external-dns/provider/azure-dns"]' "$fx/kubernetes/a/controllers/kustomization.yaml"
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 1 ]
  [[ "$output" == *"a: the controllers list external-dns and 2 of its provider Components"* ]]
}

@test "dns-provider fails on a cluster that lists letsencrypt-dns01 and no provider, and accepts two" {
  dns_fixture
  yq -i 'del(.components)' "$fx/kubernetes/a/configs/kustomization.yaml"
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 1 ]
  [[ "$output" == *"a: the configs list letsencrypt-dns01 and none of its provider Components"* ]]
  yq -i '.components = ["../../autark8s/configs/letsencrypt-dns01/provider/route53", "../../autark8s/configs/letsencrypt-dns01/provider/azure-dns"]' "$fx/kubernetes/a/configs/kustomization.yaml"
  run autark8s_check --root "$fx" --only dns-provider
  [ "$status" -eq 0 ]
}

# alloy_overlay <file content>: a project whose cluster ci has a controllers layer
# with an Alloy config ConfigMap holding one file, a.alloy.
alloy_overlay() {
  local d=$fx/kubernetes/ci/controllers
  project
  mkdir -p "$d"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [cm.yaml]\n' >"$d/kustomization.yaml"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: alloy\n  namespace: alloy\n  labels:\n    autark8s.org/alloy-config: "true"\ndata:\n  a.alloy: |\n    %s\n' "$1" >"$d/cm.yaml"
}

@test "alloy-syntax passes on a valid Alloy config" {
  alloy_overlay 'logging { level = "info" }'
  run autark8s_check --root "$fx" --only alloy-syntax
  [ "$status" -eq 0 ]
}

@test "alloy-syntax fails on a broken Alloy config" {
  alloy_overlay 'logging { level = }'
  run autark8s_check --root "$fx" --only alloy-syntax
  [ "$status" -eq 1 ]
  [[ "$output" == *"ConfigMap alloy/alloy"* ]]
}

@test "alloy-syntax fails on a reference to a component no file defines" {
  alloy_overlay 'prometheus.scrape "x" { targets = [] forward_to = [prometheus.remote_write.missing.receiver] }'
  run autark8s_check --root "$fx" --only alloy-syntax
  [ "$status" -eq 1 ]
  [[ "$output" == *"ConfigMap alloy/alloy"* ]]
}

# alert_overlay <severity line> <annotation lines> [expr]: a project whose cluster ci has a configs layer
# with one PrometheusRule holding the alert A, with the given severity label line and annotation lines,
# and settings whose REPO_SYNC_URL gives the project's URL; the platform's FluxInstance syncs main.
alert_overlay() {
  local d=$fx/kubernetes/ci/configs
  project
  mkdir -p "$d"
  printf 'kind: ConfigMap\ndata:\n  REPO_SYNC_URL: ssh://git@github.com/example/autark8s\n' >"$fx/kubernetes/settings/repo-vars.yaml"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [rule.yaml]\n' >"$d/kustomization.yaml"
  printf 'apiVersion: monitoring.coreos.com/v1\nkind: PrometheusRule\nmetadata:\n  name: r\n  namespace: monitoring\nspec:\n  groups:\n    - name: g\n      rules:\n        - alert: A\n          expr: %s\n          labels:\n            team: x\n%b          annotations:\n            note: x\n%b' "${3:-vector(1)}" "$1" "$2" >"$d/rule.yaml"
}

@test "alert-rules passes on an alert with a severity, a summary, a description and a runbook in the repo" {
  mkdir -p "$fx/docs/troubleshooting"
  : >"$fx/docs/troubleshooting/page.md"
  alert_overlay '            severity: warning\n' '            summary: s\n            description: d\n            runbook_url: https://github.com/example/autark8s/blob/main/docs/troubleshooting/page.md#causes\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "alert-rules fails on an alert without a severity" {
  alert_overlay '' '            summary: s\n            description: d\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"monitoring/r, alert A: no severity label"* ]]
}

@test "alert-rules fails on a severity outside critical, warning and none" {
  alert_overlay '            severity: info\n' '            summary: s\n            description: d\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *'severity "info" is not critical, warning or none'* ]]
}

@test "alert-rules fails on an alert without a summary or without a description" {
  alert_overlay '            severity: critical\n' ''
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"alert A: no summary annotation"* ]]
  [[ "$output" == *"alert A: no description annotation"* ]]
}

@test "alert-rules fails on a runbook_url that names no file of the repo" {
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n            runbook_url: https://github.com/example/autark8s/blob/main/docs/troubleshooting/gone.md\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"runbook_url names docs/troubleshooting/gone.md, which doesn't exist"* ]]
}

@test "alert-rules passes a runbook_url that is no file of a repository" {
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n            runbook_url: https://wiki.example.com/spaces/OPS/pages/42/Disk+full\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "alert-rules passes a runbook_url of another repository when the platform's sources have the file" {
  own_platform
  mkdir -p "$BATS_TEST_TMPDIR/docs/troubleshooting"
  : >"$BATS_TEST_TMPDIR/docs/troubleshooting/page.md"
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n            runbook_url: https://github.com/platform/autark8s/blob/main/docs/troubleshooting/page.md#causes\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "alert-rules fails on a runbook_url of another repository when the platform's sources lack the file" {
  own_platform
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n            runbook_url: https://github.com/platform/autark8s/blob/main/docs/troubleshooting/gone.md\n'
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"runbook_url names docs/troubleshooting/gone.md, which the platform's sources lack"* ]]
}

@test "alert-rules fails on an expression that isn't PromQL" {
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n' 'sum by ('
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"PrometheusRule monitoring/r: promtool check rules failed"* ]]
}

@test "alert-rules passes a LogQL expression in a rule labelled for Loki's ruler" {
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n'
  yq -i '.metadata.labels."autark8s.org/ruler" = "loki" | .spec.groups[0].rules[0].expr = "count_over_time({job=\"x\"} |= `y` [5m])"' "$fx/kubernetes/ci/configs/rule.yaml"
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "alert-rules fails on a LogQL expression lokitool can't parse, in a rule labelled for Loki's ruler" {
  alert_overlay '            severity: critical\n' '            summary: s\n            description: d\n'
  yq -i '.metadata.labels."autark8s.org/ruler" = "loki" | .spec.groups[0].rules[0].expr = "count_over_time({job=\"x\"} |= `y`)"' "$fx/kubernetes/ci/configs/rule.yaml"
  run autark8s_check --root "$fx" --only alert-rules
  [ "$status" -eq 1 ]
  [[ "$output" == *"PrometheusRule monitoring/r: lokitool rules lint failed"* ]]
}

# alertmanager_overlay <route receiver>: a project whose cluster ci has an apps layer with an
# Alertmanager config ConfigMap holding one tenant's file, whose route sends to
# the given receiver and whose only receiver is "slack".
alertmanager_overlay() {
  local d=$fx/kubernetes/ci/apps
  project
  mkdir -p "$d"
  printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: [cm.yaml]\n' >"$d/kustomization.yaml"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: alertmanager-configs\n  namespace: lgtm\n  labels:\n    autark8s.org/alertmanager-config: "true"\ndata:\n  ci.yaml: |\n    route:\n      receiver: %s\n    receivers:\n      - name: slack\n' "$1" >"$d/cm.yaml"
}

@test "alertmanager-config passes on a valid tenant config" {
  alertmanager_overlay slack
  run autark8s_check --root "$fx" --only alertmanager-config
  [ "$status" -eq 0 ]
}

@test "alertmanager-config fails on a route to a receiver the config doesn't define" {
  alertmanager_overlay missing
  run autark8s_check --root "$fx" --only alertmanager-config
  [ "$status" -eq 1 ]
  [[ "$output" == *"ConfigMap lgtm/alertmanager-configs, key ci.yaml"* ]]
  [[ "$output" == *'undefined receiver "missing"'* ]]
}

@test "dashboards passes a classic dashboard and a dashboard resource, each with a uid and a title" {
  mkdir -p "$fx/dashboards/hosts"
  printf '{"uid": "a", "title": "A"}\n' >"$fx/dashboards/hosts/a.json"
  printf '{"apiVersion": "dashboard.grafana.app/v1", "kind": "Dashboard", "metadata": {"name": "b"}, "spec": {"title": "B"}}\n' \
    >"$fx/dashboards/b.json"
  run autark8s_check --root "$fx" --only dashboards
  [ "$status" -eq 0 ]
  [[ "$output" == *"PASS dashboards"* ]]
}

@test "dashboards fails on a file that isn't JSON, a dashboard without a uid or title, and a uid used twice" {
  mkdir -p "$fx/dashboards/hosts"
  printf '{"uid": "a", "title": "A"}\n' >"$fx/dashboards/hosts/a.json"
  printf '{"uid": "a", "title": "Again"}\n' >"$fx/dashboards/again.json"
  printf '{"title": "No uid"}\n' >"$fx/dashboards/no-uid.json"
  printf '{"uid": 7, "title": "Number"}\n' >"$fx/dashboards/number.json"
  printf '{"uid": \n' >"$fx/dashboards/broken.json"
  printf 'title: yaml\n' >"$fx/dashboards/notes.yaml"
  run autark8s_check --root "$fx" --only dashboards
  [ "$status" -eq 1 ]
  [[ "$output" == *"dashboards/hosts/a.json: uid a is also the uid of dashboards/again.json"* ]]
  [[ "$output" == *"dashboards/no-uid.json: not a JSON dashboard with a uid and a title"* ]]
  [[ "$output" == *"dashboards/number.json: not a JSON dashboard with a uid and a title"* ]]
  [[ "$output" == *"dashboards/broken.json: not a JSON dashboard with a uid and a title"* ]]
  [[ "$output" == *"dashboards/notes.yaml: only dashboards, as .json files, go under dashboards/"* ]]
}

# oidc_vars_tree: the shipped talos/oidc.yaml and operator-oidc-vars.yaml in the fixture.
oidc_vars_tree() {
  mkdir -p "$fx/talos" "$fx/kubernetes/settings"
  cp "$repo/fixture-projects/forgejo/talos/oidc.yaml" "$fx/talos/"
  cp "$repo/fixture-projects/forgejo/kubernetes/settings/operator-oidc-vars.yaml" "$fx/kubernetes/settings/"
}

@test "operator-oidc-vars passes for the files as shipped, and when talos names the same issuer" {
  oidc_vars_tree
  run autark8s_check --root "$fx" --only operator-oidc-vars
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  yq -i '.issuer_url = "https://idp.example.com"' "$fx/talos/oidc.yaml"
  run autark8s_check --root "$fx" --only operator-oidc-vars
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "operator-oidc-vars fails when a claim or the prefix differs from talos/oidc.yaml" {
  oidc_vars_tree
  yq -i '.groups_claim = "groups" | .prefix = "sso:"' "$fx/talos/oidc.yaml"
  run autark8s_check --root "$fx" --only operator-oidc-vars
  [ "$status" -eq 1 ]
  [[ "$output" == *"OIDC_GROUPS_CLAIM differs from groups_claim"* ]]
  [[ "$output" == *"OIDC_PREFIX differs from prefix"* ]]
}

@test "operator-oidc-vars fails when the host isn't the issuer's, or the issuer differs from talos/oidc.yaml's" {
  oidc_vars_tree
  yq -i '.issuer_url = "https://other.example.com"' "$fx/talos/oidc.yaml"
  yq -i '.data.OIDC_HOST = "elsewhere.example.com"' "$fx/kubernetes/settings/operator-oidc-vars.yaml"
  run autark8s_check --root "$fx" --only operator-oidc-vars
  [ "$status" -eq 1 ]
  [[ "$output" == *"OIDC_HOST isn't the host of OIDC_ISSUER_URL (idp.example.com)"* ]]
  [[ "$output" == *"OIDC_ISSUER_URL differs from issuer_url"* ]]
}

# web_docs_tree: a layout that passes the web-docs check, in the fixture.
web_docs_tree() {
  mkdir -p "$fx/web-docs" "$fx/docs/runbooks" "$fx/design/assets" "$fx/design/networking"
  cp "$repo/web-docs/nav.schema.json" "$fx/web-docs/"
  touch "$fx/docs/getting-started.md" "$fx/docs/runbooks/README.md" "$fx/docs/runbooks/one.md" \
    "$fx/docs/runbooks/two.md" "$fx/docs/writing-guide.md" "$fx/design/README.md" \
    "$fx/design/layout.md" "$fx/design/networking/cni.md" "$fx/design/assets/LICENSE.md"
  cat >"$fx/web-docs/nav.yaml" <<'YAML'
index: docs/getting-started.md
sections:
  - label: Quickstart
    pages:
      - page: docs/getting-started.md
        route: quickstart
  - label: Runbooks
    route: runbooks
    index: docs/runbooks/README.md
    pages:
      - page: docs/runbooks/two.md
        was: [runbooks/old-two]
      - glob: docs/runbooks/*.md
  - label: Architecture
    route: architecture
    index: design/README.md
    pages:
      - design/layout.md
      - group: Networking
        route: networking
        pages:
          - glob: design/networking/*.md
exclude:
  - docs/*.md
  - design/assets/**
YAML
}

@test "web-docs passes for a layout that reaches or excludes every page" {
  web_docs_tree
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

# web_docs_alert <url>: a platform alert in the fixture whose runbook_url is <url>.
web_docs_alert() {
  mkdir -p "$fx/kubernetes/configs/demo"
  printf 'kind: PrometheusRule\nspec:\n  groups:\n    - rules:\n        - alert: Demo\n          annotations:\n            runbook_url: %s\n' "$1" >"$fx/kubernetes/configs/demo/alerts.yaml"
}

@test "web-docs passes for a platform alert that links to a page's route under the site's dev docs" {
  web_docs_tree
  web_docs_alert https://autark8s.org/docs/latest/runbooks/two/
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  web_docs_alert 'https://autark8s.org/docs/latest/architecture/networking/cni/#a-heading'
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "web-docs fails for a platform alert that links to a route the layout lacks, naming the file and the route" {
  web_docs_tree
  web_docs_alert https://autark8s.org/docs/latest/runbooks/three/
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"kubernetes/configs/demo/alerts.yaml: runbook_url names runbooks/three, which web-docs/nav.yaml has no page for"* ]]
}

@test "web-docs fails for a platform alert that links anywhere but the site's dev docs" {
  web_docs_tree
  for url in https://autark8s.org/docs/v0.1/runbooks/two/ https://autark8s.org/docs/runbooks/two/ https://github.com/a-h-i/autark8s/blob/main/docs/runbooks/two.md; do
    web_docs_alert "$url"
    run autark8s_check --root "$fx" --only web-docs
    [ "$status" -eq 1 ]
    [[ "$output" == *"kubernetes/configs/demo/alerts.yaml: runbook_url $url isn't https://autark8s.org/docs/latest/<route>/"* ]]
  done
}

@test "web-docs fails for a Markdown file that is neither reached nor excluded, and names it" {
  web_docs_tree
  touch "$fx/design/new-page.md"
  mkdir -p "$fx/docs/procedures"
  touch "$fx/docs/procedures/lost.md"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"design/new-page.md: not in web-docs/nav.yaml"* ]]
  [[ "$output" == *"docs/procedures/lost.md: not in web-docs/nav.yaml"* ]]
}

@test "web-docs fails for a listed page or index that does not exist" {
  web_docs_tree
  yq -i '.sections[2].pages += ["design/gone.md"] | .sections[1].index = "docs/runbooks/missing.md"' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"design/gone.md is listed but does not exist"* ]]
  [[ "$output" == *"docs/runbooks/missing.md is listed but does not exist"* ]]
}

@test "web-docs fails when two pages resolve to the same route, by default or by route:" {
  web_docs_tree
  yq -i '.sections[1].pages[0].route = "one"' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"route runbooks/one is used by docs/runbooks/two.md and docs/runbooks/one.md"* ]]
}

@test "web-docs fails when a was: is the route of a live page" {
  web_docs_tree
  yq -i '.sections[1].pages[0].was = ["runbooks/one"]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"was: runbooks/one"*"docs/runbooks/one.md"* ]]
}

@test "web-docs fails when index is not a listed page, or a file is listed twice" {
  web_docs_tree
  yq -i '.index = "docs/writing-guide.md" | .sections[2].pages += ["design/layout.md"]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"index docs/writing-guide.md is not a listed page"* ]]
  [[ "$output" == *"design/layout.md is listed twice"* ]]
}

@test "web-docs fails when web-docs/nav.yaml is missing" {
  web_docs_tree
  rm "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"web-docs/nav.yaml: missing"* ]]
}

@test "web-docs fails for a nav.yaml that does not parse" {
  web_docs_tree
  printf 'index: [unclosed\n' >"$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"web-docs/nav.yaml: does not parse as YAML"* ]]
}

@test "web-docs fails for a typo of a key, with the schema message and no coverage noise" {
  web_docs_tree
  yq -i '.sections[1].lable = "x" | .sections[0].pages[0].rotue = "y"' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match web-docs/nav.schema.json"* ]]
  [[ "$output" != *"not in web-docs/nav.yaml"* ]]
}

@test "web-docs fails for sections that is not a list" {
  web_docs_tree
  yq -i '.sections = "hello"' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match web-docs/nav.schema.json"* ]]
  [[ "$output" != *"not in web-docs/nav.yaml"* ]]
}

@test "web-docs fails for a route with a slash, and for a was: with a trailing slash" {
  web_docs_tree
  yq -i '.sections[1].pages[0].route = "a/b"' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match web-docs/nav.schema.json"* ]]
  web_docs_tree
  yq -i '.sections[1].pages[0].was = ["runbooks/one/"]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match web-docs/nav.schema.json"* ]]
}

@test "web-docs fails when two pages have the same was:" {
  web_docs_tree
  yq -i '.sections[2].pages[0] = {"page": "design/layout.md", "was": ["runbooks/old-two"]}' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"was: runbooks/old-two is on both"* ]]
}

@test "web-docs fails when a glob takes a file that a later entry lists explicitly" {
  web_docs_tree
  yq -i '.sections[0].pages += [{"glob": "design/*.md"}]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"design/layout.md is listed twice"* ]]
}

@test "web-docs: a glob never takes an excluded file, so listing it later is not a duplicate" {
  web_docs_tree
  yq -i '.exclude += ["docs/runbooks/two.md"] | .sections[1].pages = [{"glob": "docs/runbooks/*.md"}]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  yq -i '.sections[1].pages += [{"page": "docs/runbooks/two.md", "route": "x", "was": ["runbooks/two"]}]' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "web-docs fails for a section with an index and no route" {
  web_docs_tree
  yq -i 'del(.sections[1].route)' "$fx/web-docs/nav.yaml"
  run autark8s_check --root "$fx" --only web-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not match web-docs/nav.schema.json"* ]]
}

# cli_docs_tree: the CLI's module and the page it generates in the fixture.
cli_docs_tree() {
  export GOMODCACHE=$DIAGRAMS_GOMODCACHE GOCACHE=$DIAGRAMS_GOCACHE
  cp -R "$repo/cli" "$fx/cli"
  mkdir -p "$fx/docs/cli"
  (cd "$fx/cli" && go run ./gendocs >"$fx/docs/cli/autark8s.md")
}

@test "cli-docs passes for a tree with no generator, and when the page is what the generator writes" {
  run autark8s_check --root "$fx" --only cli-docs
  [ "$status" -eq 0 ]
  cli_docs_tree
  run autark8s_check --root "$fx" --only cli-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "cli-docs fails when the page differs from the generator's output, and names mise run cli-docs" {
  cli_docs_tree
  sed 's/Create and maintain autark8s projects/Something else/' "$fx/docs/cli/autark8s.md" >"$fx/page.md"
  mv "$fx/page.md" "$fx/docs/cli/autark8s.md"
  run autark8s_check --root "$fx" --only cli-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/cli/autark8s.md: not what cli/gendocs writes; run 'mise run cli-docs'"* ]]
}

# tools_docs_tree: the tools, their generator and the page it writes in the fixture.
tools_docs_tree() {
  cp -R "$repo/autark8s-tools" "$fx/autark8s-tools"
  mkdir -p "$fx/scripts" "$fx/docs/cli"
  cp "$repo/scripts/tools-docs" "$fx/scripts/"
  "$fx/scripts/tools-docs" >"$fx/docs/cli/autark8s-tools.md"
}

@test "tools-docs passes for a tree with no generator, and when the page is what the generator writes" {
  run autark8s_check --root "$fx" --only tools-docs
  [ "$status" -eq 0 ]
  tools_docs_tree
  run autark8s_check --root "$fx" --only tools-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "tools-docs fails when the page differs from the generator's output, and names mise run tools-docs" {
  tools_docs_tree
  sed 's/^## Hosts$/## Machines/' "$fx/docs/cli/autark8s-tools.md" >"$fx/page.md"
  mv "$fx/page.md" "$fx/docs/cli/autark8s-tools.md"
  run autark8s_check --root "$fx" --only tools-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/cli/autark8s-tools.md: not what scripts/tools-docs writes; run 'mise run tools-docs'"* ]]
}

@test "tools-docs fails when the generator fails, and shows why" {
  tools_docs_tree
  printf '#!/usr/bin/env bash\n# a\n# b\n# c\n\n# Usage: autark8s-new\n#\n# New.\ntrue\n' >"$fx/autark8s-tools/bin/autark8s-new"
  run autark8s_check --root "$fx" --only tools-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/tools-docs: the generator failed"* ]]
  [[ "$output" == *"autark8s-new"* ]]
}

# playbook_docs_tree: the generator and a one-role collection in the fixture, with the pages generated.
playbook_docs_tree() {
  export GOMODCACHE=$DIAGRAMS_GOMODCACHE GOCACHE=$DIAGRAMS_GOCACHE
  local host=$fx/ansible/ansible_collections/autark8s/host
  mkdir -p "$fx/scripts" "$host/playbooks" "$host/roles/demo/tasks"
  cp -R "$repo/scripts/playbook-docs" "$fx/scripts/"
  printf -- '---\n# Sets up a demo host.\n- name: Demo\n  hosts: hosts\n  roles:\n    - demo\n' >"$host/playbooks/demo.yml"
  printf -- '---\n- name: Copy a file\n  ansible.builtin.copy: {src: a, dest: b}\n' >"$host/roles/demo/tasks/main.yml"
  (cd "$fx/scripts/playbook-docs" && go run . --root ../..)
}

@test "playbook-docs passes for a tree with no generator, and when the pages are what the generator writes" {
  run autark8s_check --root "$fx" --only playbook-docs
  [ "$status" -eq 0 ]
  playbook_docs_tree
  run autark8s_check --root "$fx" --only playbook-docs
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "playbook-docs fails when a task changed and its page did not, or a page is left over, and names each" {
  playbook_docs_tree
  sed -i.bak 's/Copy a file/Copy the file/' "$fx/ansible/ansible_collections/autark8s/host/roles/demo/tasks/main.yml"
  rm "$fx/ansible/ansible_collections/autark8s/host/roles/demo/tasks/main.yml.bak"
  echo old >"$fx/docs/reference/playbooks/gone.md"
  run autark8s_check --root "$fx" --only playbook-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"docs/reference/playbooks/demo.md: not what scripts/playbook-docs generates; run 'mise run playbook-docs'"* ]]
  [[ "$output" == *"docs/reference/playbooks/gone.md: not what scripts/playbook-docs generates"* ]]
}

@test "playbook-docs fails when the generator fails, and shows why" {
  playbook_docs_tree
  printf -- '- name: Check\n  ansible.builtin.include_tasks: missing.yml\n' >>"$fx/ansible/ansible_collections/autark8s/host/roles/demo/tasks/main.yml"
  run autark8s_check --root "$fx" --only playbook-docs
  [ "$status" -eq 1 ]
  [[ "$output" == *"scripts/playbook-docs: the generator failed"* ]]
  [[ "$output" == *"missing.yml"* ]]
}

# diagrams_tree: the generator, the example topology and clusters, the catalogue and the logos in the fixture, with the SVGs generated.
diagrams_tree() {
  export GOMODCACHE=$DIAGRAMS_GOMODCACHE GOCACHE=$DIAGRAMS_GOCACHE
  mkdir -p "$fx/scripts" "$fx/examples/reference"
  cp -R "$repo/scripts/diagrams" "$fx/scripts/"
  cp -R "$repo/examples/reference/topology" "$repo/examples/reference/kubernetes" "$fx/examples/reference/"
  mkdir -p "$fx/web-docs"
  cp "$repo/web-docs/components.yaml" "$repo/web-docs/components.schema.json" "$fx/web-docs/"
  cp -R "$repo/design" "$fx/design"
  (cd "$fx/scripts/diagrams" && go run . --root "$fx")
}

@test "diagrams passes for a tree with no generator, and for the reference clusters with the catalogue" {
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 0 ]
  diagrams_tree
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
}

@test "diagrams fails when the topology changed and an SVG did not, and names the file" {
  diagrams_tree
  yq -i '.node_pools.workers.nodes.observability-worker-2.host = "xeon-e3-1275v6"' "$fx/examples/reference/topology/clusters/observability.yaml"
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 1 ]
  [[ "$output" == *"design/assets/architecture-overview.svg: not what scripts/diagrams generates"* ]]
  [[ "$output" != *"architecture-layers.svg"* ]]
}

@test "diagrams fails when a cluster has no caption" {
  diagrams_tree
  yq -i 'del(.overview.captions.ci)' "$fx/scripts/diagrams/diagrams.yaml"
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 1 ]
  [[ "$output" == *"cluster ci has no caption"* ]]
}

@test "diagrams fails for a deployed component with no catalogue entry, and names it" {
  diagrams_tree
  yq -i '.resources += ["../../autark8s/controllers/mystery-tool"]' "$fx/examples/reference/kubernetes/ci/controllers/kustomization.yaml"
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 1 ]
  [[ "$output" == *"component mystery-tool (cluster ci) has no entry in the catalogue"* ]]
}

@test "diagrams fails for a catalogue logo file that does not exist, and names it" {
  diagrams_tree
  yq -i '.components.cilium.logo = "cilium/gone.svg"' "$fx/web-docs/components.yaml"
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 1 ]
  [[ "$output" == *"logo file missing"*"cilium/gone.svg"* ]]
}

@test "diagrams fails for a catalogue that does not match its schema" {
  diagrams_tree
  yq -i '.components.cilium.colour = "red"' "$fx/web-docs/components.yaml"
  run autark8s_check --root "$fx" --only diagrams
  [ "$status" -eq 1 ]
  [[ "$output" == *"web-docs/components.yaml: does not match web-docs/components.schema.json"* ]]
}

@test "autark8s-check --help prints its whole header" {
  run "$repo/autark8s-tools/bin/autark8s-check" --help
  [ "$status" -eq 0 ]
  [[ "${lines[0]}" == "Usage: autark8s-check"* ]]
  last=$(sed -n '5,/^[^#]/p' "$repo/autark8s-tools/bin/autark8s-check" | grep '^#' | tail -1 | sed 's/^# \{0,1\}//')
  [ "${lines[${#lines[@]} - 1]}" = "$last" ]
}

@test "autark8s-check stopped by a signal stops its checks and leaves nothing in TMPDIR" {
  local checks=$BATS_TEST_TMPDIR/checks tmp=$BATS_TEST_TMPDIR/tmp started=$BATS_TEST_TMPDIR/started pid i rc=0
  mkdir -p "$checks" "$tmp"
  cat >"$checks/slow.sh" <<'CHECK'
check_slow() {
  local d
  d=$(mktemp -d) || return 1
  : >"$d/made" && : >"$STARTED" && sleep 1
  : >"$STARTED.after-sleep"
}
CHECK
  STARTED=$started TMPDIR=$tmp "$repo/autark8s-tools/bin/autark8s-check" --root "$fx" --checks "$checks" --only slow >/dev/null 2>&1 3>&- &
  pid=$!
  for i in $(seq 100); do
    [ -e "$started" ] && break
    sleep 0.1
  done
  [ -e "$started" ]
  kill -TERM "$pid"
  wait "$pid" || rc=$?
  [ "$rc" -ne 0 ]
  [ ! -e "$started.after-sleep" ]
  [ -z "$(ls -A "$tmp")" ]
}
