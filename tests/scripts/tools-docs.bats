#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/tools-docs, against a copy of the real tools.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  bin=$BATS_TEST_TMPDIR/bin
  cp -R "$repo/autark8s-tools/bin" "$bin"
}

tools_docs() {
  "$repo/scripts/tools-docs" --bin "$bin"
}

@test "the page has a section per group, in order, and every tool under its group" {
  run tools_docs
  [ "$status" -eq 0 ]
  groups=$(grep '^## ' <<<"$output")
  [ "$groups" = "$(printf '## This machine\n## Hosts\n## A cluster'"'"'s keys and secrets\n## Creating a cluster\n## Reaching a cluster\n## Checks')" ]
  # Every tool in bin/ has a heading.
  for f in "$bin"/*; do
    grep -qx "### $(basename "$f")" <<<"$output"
  done
  # A tool's heading follows its group's heading.
  [ "$(awk '/^## /{g=$0} /^### autark8s-doctor$/{print g}' <<<"$output")" = "## This machine" ]
  [ "$(awk '/^## /{g=$0} /^### autark8s-secret-skeleton$/{print g}' <<<"$output")" = "## A cluster's keys and secrets" ]
}

@test "a tool's usage lines are a sh block, and its body follows as written" {
  run tools_docs
  [ "$status" -eq 0 ]
  section=$(awk '/^### autark8s-talosconfig$/{f=1; next} f && /^##/{exit} f' <<<"$output")
  [[ "$section" == *'```sh'$'\n''autark8s-talosconfig <cluster> [--hours N] [--role ROLE] [--print-client-json]'$'\n''```'* ]]
  [[ "$section" != *"Usage:"* ]]
  [[ "$section" == *'`$XDG_RUNTIME_DIR/autark8s/<cluster>/talosconfig` (mode 0600)'* ]]
  [[ "$section" == *'- `--hours N`: certificate lifetime (default 12)'* ]]
}

@test "a tool with several forms has one usage line per form in one block" {
  run tools_docs
  section=$(awk '/^### autark8s-doctor$/{f=1; next} f && /^##/{exit} f' <<<"$output")
  [[ "$section" == *'```sh'$'\n''autark8s-doctor [repo]'$'\n''autark8s-doctor admin'$'\n''```'* ]]
}

@test "the auction watcher is its first docstring line and a link to its page" {
  run tools_docs
  section=$(awk '/^### autark8s-hetzner-auction-watch$/{f=1; next} f && /^##/{exit} f' <<<"$output")
  first=$(sed -n '/^"""/{s/^"""//;p;q;}' "$bin/autark8s-hetzner-auction-watch")
  [[ "$section" == *"$first"* ]]
  [[ "$section" == *"](autark8s-hetzner-auction-watch.md)"* ]]
}

@test "fails naming a tool in bin/ that is not in the list" {
  printf '#!/usr/bin/env bash\n# a\n# b\n# c\n\n# Usage: autark8s-new\n#\n# New.\ntrue\n' >"$bin/autark8s-new"
  run tools_docs
  [ "$status" -ne 0 ]
  [[ "$output" == *"autark8s-new"* ]]
}

@test "fails naming a tool the list names that is not in bin/" {
  rm "$bin/autark8s-ramdisk"
  run tools_docs
  [ "$status" -ne 0 ]
  [[ "$output" == *"autark8s-ramdisk"* ]]
}

@test "fails naming a tool whose header has no Usage line" {
  sed 's/^# Usage: autark8s-doctor/# Use: autark8s-doctor/' "$bin/autark8s-doctor" >"$BATS_TEST_TMPDIR/u"
  cat "$BATS_TEST_TMPDIR/u" >"$bin/autark8s-doctor"
  run tools_docs
  [ "$status" -ne 0 ]
  [[ "$output" == *"autark8s-doctor"* ]]
}

@test "two runs give the same bytes" {
  tools_docs >"$BATS_TEST_TMPDIR/a.md"
  tools_docs >"$BATS_TEST_TMPDIR/b.md"
  cmp "$BATS_TEST_TMPDIR/a.md" "$BATS_TEST_TMPDIR/b.md"
}

@test "fails naming a tool whose Usage lines are not followed by a # line" {
  awk '{print} /^# Usage: autark8s-ramdisk/{getline; if ($0 != "#") print}' "$bin/autark8s-ramdisk" >"$BATS_TEST_TMPDIR/r"
  cat "$BATS_TEST_TMPDIR/r" >"$bin/autark8s-ramdisk"
  if grep -qx '#' <(sed -n '6,7p' "$bin/autark8s-ramdisk"); then
    echo "the comment line is a bare #"; return 1
  fi
  run tools_docs
  [ "$status" -ne 0 ]
  [[ "$output" == *"autark8s-ramdisk"* ]]
}
