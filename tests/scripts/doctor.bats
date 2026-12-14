#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for autark8s-doctor. Most checks depend on the machine, so these pin the
# groups, the output contract and the exit status; `autark8s-doctor` itself is
# the live check.

load macos-stubs

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  export SOPS_AGE_KEY_FILE=$BATS_TEST_TMPDIR/no-such-keys.txt
  export AUTARK8S_PROJECT=$repo/fixture-projects/forgejo
  mkdir -p "$BATS_TEST_TMPDIR/bin"
}

@test "doctor without a group checks only the repo group" {
  run "$repo/autark8s-tools/bin/autark8s-doctor"
  [[ "${lines[0]}" == "repo: "* ]]
  if [[ "$output" == *"admin: "* ]]; then
    echo "ran more than repo"; return 1
  fi
  if [[ "$output" == *"age key"* ]]; then
    echo "checked the age key"; return 1
  fi
}

# A tool in the user's own mise config isn't the repo's: doctor neither checks
# it nor makes `mise install --locked` fail because mise.lock lacks it.
@test "doctor ignores tools from the user's own mise config" {
  printf '[tools]\nhyperfine = "1.19.0"\n' >"$BATS_TEST_TMPDIR/config.toml"
  MISE_CONFIG_DIR=$BATS_TEST_TMPDIR run "$repo/autark8s-tools/bin/autark8s-doctor"
  if [[ "$output" == *"hyperfine"* ]]; then
    echo "checked hyperfine"; return 1
  fi
  [[ "$output" == *"  OK    mise install --locked"* ]]
}

# A project may pin a tool as its release is tagged, with a leading v, and mise resolves some without it.
@test "doctor accepts a tool pinned with a leading v" {
  run "$repo/autark8s-tools/bin/autark8s-doctor"
  if [[ "$output" == *"resolves to"* ]]; then
    echo "$output"; return 1
  fi
}

# A project includes the tree's mise.toml, so most of its pins sit in the included file.
@test "doctor checks the tools pinned in an included mise file" {
  mkdir -p "$BATS_TEST_TMPDIR/project"
  touch "$BATS_TEST_TMPDIR/project/autark8s.yaml"
  printf 'include = ["./tools.toml"]\n' >"$BATS_TEST_TMPDIR/project/mise.toml"
  printf '[tools]\njq = "0.0.1"\n' >"$BATS_TEST_TMPDIR/project/tools.toml"
  AUTARK8S_PROJECT=$BATS_TEST_TMPDIR/project MISE_TRUSTED_CONFIG_PATHS=$BATS_TEST_TMPDIR \
    MISE_CONFIG_DIR=$BATS_TEST_TMPDIR/none run "$repo/autark8s-tools/bin/autark8s-doctor"
  [[ "$output" == *"  FAIL  jq 0.0.1 is not installed"* ]]
}

# The scripts need bash 5 or later. A stub bash on PATH answers the
# version check as bash 4 would, and runs everything else with the real one.
@test "doctor reports a bash older than 5 on PATH, and says how to get bash 5" {
  printf '#!/bin/sh\ncase "$*" in *BASH_VERSINFO*) exit 1 ;; esac\nexec %s "$@"\n' "$(command -v bash)" >"$BATS_TEST_TMPDIR/bin/bash"
  chmod +x "$BATS_TEST_TMPDIR/bin/bash"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor"
  [ "$status" -eq 1 ]
  [[ "$output" == *$'\n'"  FAIL  bash on PATH is 5 or later (brew install bash)"* ]]
}

@test "doctor passes the bash that runs the tests" {
  run "$repo/autark8s-tools/bin/autark8s-doctor"
  [[ "$output" == *$'\n'"  OK    bash on PATH is 5 or later (brew install bash)"* ]]
}

# On macOS, decrypted files go on a RAM disk.
@test "doctor admin on macOS checks that XDG_RUNTIME_DIR is on a RAM disk" {
  macos_stubs
  export STUB_RAM_MOUNT=$BATS_TEST_TMPDIR/ram
  mkdir -p "$STUB_RAM_MOUNT"
  XDG_RUNTIME_DIR=$STUB_RAM_MOUNT PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [[ "$output" == *$'\n'"  FAIL  XDG_RUNTIME_DIR is on a RAM disk (autark8s-ramdisk)"* ]]
  "$BATS_TEST_TMPDIR/bin/diskutil" image attach --noMount ram://131072 >/dev/null
  XDG_RUNTIME_DIR=$STUB_RAM_MOUNT PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [[ "$output" == *$'\n'"  OK    XDG_RUNTIME_DIR is on a RAM disk (autark8s-ramdisk)"* ]]
  if [[ "$output" == *"tmpfs"* ]]; then
    echo "checked tmpfs on macOS"; return 1
  fi
}

@test "doctor admin on Linux checks that XDG_RUNTIME_DIR is on tmpfs" {
  printf '#!/bin/sh\necho Linux\n' >"$BATS_TEST_TMPDIR/bin/uname"
  chmod +x "$BATS_TEST_TMPDIR/bin/uname"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [[ "$output" == *"XDG_RUNTIME_DIR is on tmpfs"* ]]
  if [[ "$output" == *"RAM disk"* ]]; then
    echo "checked a RAM disk on Linux"; return 1
  fi
}

@test "doctor exits 1 exactly when a check fails" {
  run "$repo/autark8s-tools/bin/autark8s-doctor"
  if [[ "$output" == *"  FAIL  "* ]]; then [ "$status" -eq 1 ]; else [ "$status" -eq 0 ]; fi
}

@test "doctor admin reports a missing admin age key and exits 1" {
  run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [ "$status" -eq 1 ]
  [[ "$output" == *$'\n'"  FAIL  admin age key"* ]]
}

@test "doctor admin runs the repo and admin groups in that order" {
  run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  headers=$(printf '%s\n' "${lines[@]}" | grep -E '^[a-z]+: ' | cut -d: -f1 | paste -sd ' ' -)
  [ "$headers" = "repo admin" ]
}

@test "doctor prints group headers flush left and every check indented" {
  run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [ "${#lines[@]}" -gt 3 ]
  for line in "${lines[@]}"; do
    [[ $line =~ ^[a-z]+:\  || $line == "  OK    "* || $line == "  FAIL  "* ]] || {
      echo "bad line: $line"; return 1
    }
  done
}

@test "doctor with an unknown group exits 2" {
  run "$repo/autark8s-tools/bin/autark8s-doctor" nope
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage: autark8s-doctor [repo|admin]"* ]]
}

# The project's checks need no container runtime.
@test "doctor does not require a container runtime" {
  printf '#!/bin/sh\nexit 1\n' >"$BATS_TEST_TMPDIR/bin/podman"
  chmod +x "$BATS_TEST_TMPDIR/bin/podman"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor"
  if [[ "$output" == *"podman"* || "$output" == *"docker"* ]]; then
    echo "checked a container runtime"; return 1
  fi
}

@test "doctor outside a project exits 1 with one error line" {
  mkdir -p "$BATS_TEST_TMPDIR/home/empty"
  cd "$BATS_TEST_TMPDIR/home/empty"
  HOME=$BATS_TEST_TMPDIR/home run env -u AUTARK8S_PROJECT "$repo/autark8s-tools/bin/autark8s-doctor"
  [ "$status" -eq 1 ]
  [ "${#lines[@]}" -eq 1 ]
}

# The install playbook and autark8s-robot read keys with ssh-keygen.
@test "doctor admin reports a broken ssh-keygen" {
  printf '#!/bin/sh\nexit 1\n' >"$BATS_TEST_TMPDIR/bin/ssh-keygen"
  chmod +x "$BATS_TEST_TMPDIR/bin/ssh-keygen"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/autark8s-tools/bin/autark8s-doctor" admin
  [ "$status" -eq 1 ]
  [[ "$output" == *$'\n'"  FAIL  ssh-keygen works"* ]]
}
