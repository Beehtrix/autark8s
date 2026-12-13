#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for selinux/verify-repo, run in the AlmaLinux build-tools image on a tree that selinux/sign-repo
# signed with a key made for the run.

setup_file() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  command -v podman >/dev/null || command -v docker >/dev/null || return 0
  # The image mounts the checkout only, so the fixture lives under it.
  fixture=$(mktemp -d "$repo/selinux/build/verify-repo-test.XXXXXX" 2>/dev/null || { mkdir -p "$repo/selinux/build" && mktemp -d "$repo/selinux/build/verify-repo-test.XXXXXX"; })
  echo "$fixture" >"$BATS_FILE_TMPDIR/fixture"
  # shellcheck disable=SC2016
  "$repo/images/alma-build-tools/run" bash -c '
    set -euo pipefail
    fixture=${1#/src/}
    export GNUPGHOME=$(mktemp -d)
    gpg --batch --quiet --passphrase "" --quick-generate-key "verify-repo test" ed25519 cert never
    primary=$(gpg --list-keys --with-colons | awk -F: "\$1 == \"fpr\" { print \$10; exit }")
    gpg --batch --quiet --passphrase "" --quick-add-key "$primary" ed25519 sign never
    gpg --armor --export >"$fixture/key.pub"
    export RPM_SIGNING_KEY=$(gpg --armor --export-secret-subkeys)
    cat >"$fixture/pkg.spec" <<SPEC
Name: verify-repo-test
Version: 1
Release: 1
Summary: a package for the verify-repo test
License: MPL-2.0
BuildArch: noarch
%description
A package for the verify-repo test.
%files
SPEC
    rpmbuild -bb --define "_topdir $fixture/rpmbuild" "$fixture/pkg.spec" >/dev/null
    mkdir -p "$fixture/tree"
    cp "$fixture"/rpmbuild/RPMS/noarch/*.rpm "$fixture/tree/"
    selinux/sign-repo "$fixture/tree" "$fixture"/tree/*.rpm
  ' bash "/src/${fixture#"$repo"/}" >"$BATS_FILE_TMPDIR/fixture.log" 2>&1 || {
    cat "$BATS_FILE_TMPDIR/fixture.log" >&2
    return 1
  }
}

teardown_file() {
  [[ -f $BATS_FILE_TMPDIR/fixture ]] || return 0
  rm -rf "$(cat "$BATS_FILE_TMPDIR/fixture")"
}

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  [[ -f $BATS_FILE_TMPDIR/fixture ]] || skip "podman or docker is not installed"
  fixture=$(cat "$BATS_FILE_TMPDIR/fixture")
  tree=$fixture/tree-$BATS_TEST_NUMBER
  cp -a "$fixture/tree" "$tree"
}

verify() { # TREE KEY, as paths under the checkout
  run "$repo/images/alma-build-tools/run" selinux/verify-repo "${1#"$repo"/}" "${2#"$repo"/}"
}

@test "a tree signed with the key is accepted, and the check leaves nothing in the tree" {
  before=$(cd "$tree" && find . | sort)
  verify "$tree" "$fixture/key.pub"
  [ "$status" -eq 0 ]
  [[ $(cd "$tree" && find . | sort) == "$before" ]]
}

@test "a package whose bytes changed after signing is refused, naming the tree" {
  printf 'x' >>"$tree"/*.rpm
  verify "$tree" "$fixture/key.pub"
  [ "$status" -eq 1 ]
  [[ "$output" == *"verify-repo: /src/${tree#"$repo"/}: rpm refuses a package's signature"* ]]
}

@test "a repomd.xml.asc that doesn't match repomd.xml is refused, naming the tree" {
  printf 'x' >>"$tree/repodata/repomd.xml"
  verify "$tree" "$fixture/key.pub"
  [ "$status" -eq 1 ]
  [[ "$output" == *"verify-repo: /src/${tree#"$repo"/}: dnf refuses the metadata"* ]]
}

@test "a key that is not a key is refused" {
  echo "not a key" >"$fixture/bad-$BATS_TEST_NUMBER.pub"
  verify "$tree" "$fixture/bad-$BATS_TEST_NUMBER.pub"
  [ "$status" -eq 1 ]
  [[ "$output" == *"verify-repo: /src/${tree#"$repo"/}: rpm refuses the key"* ]]
}
