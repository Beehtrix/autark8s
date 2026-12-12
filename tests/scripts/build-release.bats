#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/build-release, with a stub `go` that writes a file at its -o, and a stub
# `ansible-galaxy` that writes the collection's tarball at the version in its galaxy.yml.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  out=$BATS_TEST_TMPDIR/out
  seen=$BATS_TEST_TMPDIR/go-args
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  cat >"$BATS_TEST_TMPDIR/bin/go" <<STUB
#!/bin/sh
echo "\$GOOS/\$GOARCH CGO=\$CGO_ENABLED \$*" >> "$seen"
while [ \$# -gt 0 ]; do
  if [ "\$1" = -o ]; then echo "binary \$GOOS \$GOARCH" > "\$2"; fi
  shift
done
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/go"
  cat >"$BATS_TEST_TMPDIR/bin/ansible-galaxy" <<'STUB'
#!/bin/sh
version=$(sed -n 's/^version: //p' "$3/galaxy.yml")
echo "collection $version" >"$5/autark8s-host-$version.tar.gz"
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/ansible-galaxy"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
}

@test "writes a CLI archive per os and arch, the tools archive and the checksums" {
  run "$repo/scripts/build-release" v0.1.0-rc.1 "$out"
  [ "$status" -eq 0 ]
  for t in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
    [ -f "$out/autark8s-0.1.0-rc.1-$t.tar.gz" ]
    [ "$(tar -tzf "$out/autark8s-0.1.0-rc.1-$t.tar.gz" | sed 's|/$||' | grep -v '^bin$')" = bin/autark8s ]
  done
  [ -f "$out/autark8s-tools-0.1.0-rc.1.tar.gz" ]
  [ -f "$out/autark8s-host-0.1.0-rc.1.tar.gz" ]
  # shellcheck disable=SC2012 # the names are plain
  [ "$(ls "$out" | wc -l)" -eq 7 ]
}

@test "builds statically with the version and the cosign the tools pin set" {
  "$repo/scripts/build-release" v0.1.0-rc.1 "$out"
  [ "$(wc -l <"$seen")" -eq 4 ]
  grep -q 'linux/arm64 CGO=0' "$seen"
  grep -q 'darwin/amd64 CGO=0' "$seen"
  grep -q -- '-X main.version=0.1.0-rc.1' "$seen"
  cosign=$(sed -n 's/^cosign = "\(.*\)"$/\1/p' "$repo/autark8s-tools/mise.toml")
  [ "$(grep -c -- "-X github.com/a-h-i/autark8s/cli/internal/release.CosignVersion=$cosign " "$seen")" -eq 4 ]
  grep -q ' ./autark8s$' "$seen"
}

@test "each CLI archive holds the binary built for its target" {
  "$repo/scripts/build-release" v1.2.3 "$out"
  tar -xzOf "$out/autark8s-1.2.3-darwin-arm64.tar.gz" bin/autark8s | grep -qx 'binary darwin arm64'
}

@test "the tools archive has bin, lib, share and mise.toml at its root, dotfiles included" {
  "$repo/scripts/build-release" v1.2.3 "$out"
  list=$(tar -tzf "$out/autark8s-tools-1.2.3.tar.gz" | sed 's|^\./||')
  grep -qx share/.editorconfig <<<"$list"
  grep -qx bin/autark8s-check <<<"$list"
  grep -qx mise.toml <<<"$list"
  if grep -q '^autark8s-tools' <<<"$list"; then
    echo "archive is not rooted at the folder's contents"; return 1
  fi
}

@test "SHA256SUMS verifies every asset" {
  "$repo/scripts/build-release" v1.2.3 "$out"
  [ "$(wc -l <"$out/SHA256SUMS")" -eq 6 ]
  cd "$out"
  if command -v sha256sum >/dev/null; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi
}

@test "two builds of one tag give identical tools archives" {
  "$repo/scripts/build-release" v1.2.3 "$out"
  "$repo/scripts/build-release" v1.2.3 "$out.2"
  cmp "$out/autark8s-tools-1.2.3.tar.gz" "$out.2/autark8s-tools-1.2.3.tar.gz"
}

@test "a tag that is not vX.Y.Z or vX.Y.Z-rc.N exits 1 and writes nothing" {
  for tag in 0.1.0 v0.1 v1.2.3-beta.1 v1.2.3-rc; do
    run "$repo/scripts/build-release" "$tag" "$out"
    [ "$status" -eq 1 ]
    [ ! -e "$out" ]
    [ ! -e "$seen" ]
  done
}

@test "without arguments it prints the usage and exits 1" {
  run "$repo/scripts/build-release"
  [ "$status" -eq 1 ]
  [[ "$output" == usage:* ]]
}

@test "builds the collection at the tag's version and leaves its source at 0.0.0" {
  "$repo/scripts/build-release" v1.2.3-rc.4 "$out"
  grep -qx 'collection 1.2.3-rc.4' "$out/autark8s-host-1.2.3-rc.4.tar.gz"
  grep -qx 'version: 0.0.0' "$repo/ansible/ansible_collections/autark8s/host/galaxy.yml"
  grep -q ' autark8s-host-1.2.3-rc.4.tar.gz$' "$out/SHA256SUMS"
}
