#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for the host VM tests' package repository (tests/host-vm/repo.sh), with a stub tree: its build-tools image makes
# numbered keys, and its publish signs with the key it is given and refuses, as selinux/verify-repo does, a key or a
# signing that $STATE/refuse lists.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  export HOST_VM_STATE=$BATS_TEST_TMPDIR/vm STATE=$BATS_TEST_TMPDIR/state
  tree=$HOST_VM_STATE/tree-head
  mkdir -p "$tree/images/alma-build-tools" "$tree/selinux" "$STATE/bin"
  : >"$STATE/refuse"
  # The build itself is not under test, and make is not on every machine that runs these tests.
  printf '#!/bin/sh\n' >"$STATE/bin/make"
  chmod +x "$STATE/bin/make"
  PATH=$STATE/bin:$PATH
  # The image: a key is "key <n>".
  cat >"$tree/images/alma-build-tools/run" <<'STUB'
#!/usr/bin/env bash
n=$(($(cat "$STATE/keys" 2>/dev/null || echo 0) + 1))
echo "$n" >"$STATE/keys"
printf -- '-----BEGIN PGP PUBLIC KEY BLOCK-----\nkey %s\n-----END PGP PUBLIC KEY BLOCK-----\n' "$n"
printf -- '-----BEGIN PGP PRIVATE KEY BLOCK-----\nkey %s\n-----END PGP PRIVATE KEY BLOCK-----\n' "$n"
STUB
  cat >"$tree/selinux/publish" <<'STUB'
#!/usr/bin/env bash
[[ $PUBLISH_KEY == selinux/build/run-key.pub && -f $PUBLISH_KEY ]] || { echo "no key to verify against" >&2; exit 1; }
n=$(($(cat "$STATE/signings" 2>/dev/null || echo 0) + 1))
echo "$n" >"$STATE/signings"
key=$(sed -n 2p <<<"$RPM_SIGNING_KEY")
if grep -qxF "$key" "$STATE/refuse"; then
  echo "verify-repo: tree: rpm refuses the key $key" >&2
  exit 1
fi
if grep -qxF "signing $n" "$STATE/refuse"; then
  echo "verify-repo: tree: dnf refuses the metadata" >&2
  exit 1
fi
mkdir -p "$PUBLISH_TARGET/almalinux/10/x86_64/repodata"
echo "$key" >"$PUBLISH_TARGET/almalinux/10/x86_64/repodata/repomd.xml.asc"
STUB
  chmod +x "$tree/images/alma-build-tools/run" "$tree/selinux/publish"
}

# build: repo_build head, as a test's script calls it.
build() {
  run bash -c '
    vm_say() { echo "$*"; }
    vm_die() { echo "died: $*"; exit 1; }
    source "$1/tests/host-vm/repo.sh"
    repo_build head
  ' bash "$repo"
}

signed_with() {
  cat "$HOST_VM_STATE/rpm/head/almalinux/10/x86_64/repodata/repomd.xml.asc"
}

@test "a key and a signing that rpm and dnf take are used as made" {
  build
  [ "$status" -eq 0 ]
  [[ $(sed -n 2p "$HOST_VM_STATE/rpm-key.pub") == "key 1" ]]
  [[ $(signed_with) == "key 1" ]]
  [[ $(cat "$STATE/signings") == 1 ]]
}

@test "a key that rpm refuses is made again, and the repository is signed with the key rpm takes" {
  echo "key 1" >"$STATE/refuse"
  build
  [ "$status" -eq 0 ]
  [[ "$output" == *"rpm refuses the key gpg made: making another"* ]]
  [[ $(sed -n 2p "$HOST_VM_STATE/rpm-key.pub") == "key 2" ]]
  [[ $(signed_with) == "key 2" ]]
}

@test "a repository that rpm or dnf refuses is signed again with the same key" {
  echo "signing 1" >"$STATE/refuse"
  build
  [ "$status" -eq 0 ]
  [[ "$output" == *"refuses a signature gpg made for the tree head: signing again"* ]]
  [[ $(cat "$STATE/keys") == 1 ]]
  [[ $(cat "$STATE/signings") == 2 ]]
  [[ $(signed_with) == "key 1" ]]
}

@test "five refused keys in a row stop the run" {
  printf 'key %s\n' 1 2 3 4 5 >"$STATE/refuse"
  build
  [ "$status" -eq 1 ]
  [[ "$output" == *"died: rpm or dnf refused the signed packages of the tree head five times in a row"* ]]
  [[ $(cat "$STATE/keys") == 5 ]]
}

@test "five refused signings in a row stop the run" {
  printf 'signing %s\n' 1 2 3 4 5 >"$STATE/refuse"
  build
  [ "$status" -eq 1 ]
  [[ "$output" == *"died: rpm or dnf refused the signed packages of the tree head five times in a row"* ]]
}
