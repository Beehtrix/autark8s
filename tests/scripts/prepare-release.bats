#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/prepare-release. Each test runs a copy of the script in a git
# repo whose `outdated` and `last-release` are fixtures: outdated prints the
# pins.txt of the tree it is asked about, last-release prints the tag in $LAST_BELOW_<version> (dots as underscores) for the version
# --before names, else $LAST_TAG.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX
  co=$BATS_TEST_TMPDIR/checkout
  mkdir -p "$co/scripts" "$co/autark8s-tools/lib" "$co/docs/releases"
  cp "$repo/scripts/prepare-release" "$co/scripts/"
  cp "$repo/autark8s-tools/lib/lib.sh" "$co/autark8s-tools/lib/"
  cat >"$co/scripts/outdated" <<'STUB'
#!/usr/bin/env bash
[[ $1 == --pins ]] || exit 2
cat "$AUTARK8S_PROJECT/pins.txt"
STUB
  cat >"$co/scripts/last-release" <<'STUB'
#!/usr/bin/env bash
[[ -z ${LAST_FAIL:-} ]] || { echo "gh: HTTP 401" >&2; exit 1; }
[[ $1 == --before ]] || exit 2
var=LAST_BELOW_${2//./_}
echo "${!var-${LAST_TAG:-}}"
STUB
  chmod +x "$co"/scripts/*
  git -C "$co" init -q -b main
  git -C "$co" config user.name test
  git -C "$co" config user.email test@example.com
  printf 'chart-a\t1.0.0\nchart-b\t2.0.0\nchart-c\t3.0.0\ntalos\tv1.0.0\ntalos\tv1.1.0\n' >"$co/pins.txt"
  git -C "$co" add -A
  git -C "$co" commit -q -m first
  git -C "$co" tag v0.1.0
  printf 'chart-a\t1.1.0\nchart-b\t2.0.0\nchart-d\tsha256:abc\ntalos\tv1.0.0\ntalos\tv1.2.0\n' >"$co/pins.txt"
  cat >"$co/docs/releases/next.md" <<'MD'
## Fixed

- A fix.

## Added

- A feature.
MD
  git -C "$co" add -A
  git -C "$co" commit -q -m second
  export LAST_TAG=v0.1.0
}

prepare() { (cd "$co" && scripts/prepare-release "$@"); }

# refused <args...>: the run fails with the message in $want and changes no file.
refused() {
  before=$(cd "$co" && find . -path ./.git -prune -o -type f -print | sort | xargs sha256sum)
  run prepare "$@"
  [ "$status" -eq 1 ]
  # shellcheck disable=SC2154 # the caller sets want
  [[ $output == *"$want"* ]] || {
    echo "$output"; return 1
  }
  after=$(cd "$co" && find . -path ./.git -prune -o -type f -print | sort | xargs sha256sum)
  [ "$before" = "$after" ]
}

@test "writes the notes, then a table of exactly the pins that changed since the last release" {
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(cat "$co/docs/releases/v0.2.0.md")" = "$(cat <<'MD'
# v0.2.0

## Added

- A feature.

## Fixed

- A fix.

## Dependencies

| Pin | From | To |
| --- | --- | --- |
| chart-a | 1.0.0 | 1.1.0 |
| chart-c | 3.0.0 | - |
| chart-d | - | sha256:abc |
| talos | v1.0.0, v1.1.0 | v1.0.0, v1.2.0 |
MD
  )" ]
}

@test "leaves out of the table the pins under examples/ and fixture-projects/, a project's pins" {
  printf 'cluster\tv0.1.0\texamples/reference/tofu/clusters/ci/main.tf\ntalos\tv1.3.0\tfixture-projects/forgejo/topology/clusters/x.yaml\n' >>"$co/pins.txt"
  git -C "$co" add -A && git -C "$co" commit -q -m projects
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(sed -n '/^## Dependencies/,$p' "$co/docs/releases/v0.2.0.md")" = "$(cat <<'MD'
## Dependencies

| Pin | From | To |
| --- | --- | --- |
| chart-a | 1.0.0 | 1.1.0 |
| chart-c | 3.0.0 | - |
| chart-d | - | sha256:abc |
| talos | v1.0.0, v1.1.0 | v1.0.0, v1.2.0 |
MD
  )" ]
}

@test "leaves next.md empty and commits nothing" {
  head=$(git -C "$co" rev-parse HEAD)
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ ! -s "$co/docs/releases/next.md" ]
  [ "$(git -C "$co" rev-parse HEAD)" = "$head" ]
}

@test "prints the commands that commit and tag" {
  run prepare v0.2.0
  [[ $output == *"git add docs/releases/next.md docs/releases/v0.2.0.md"* ]]
  [[ $output == *'git commit -m "docs: prepare v0.2.0 release notes"'* ]]
  [[ $output == *"git tag -s v0.2.0-rc.1 -m v0.2.0-rc.1"* ]]
}

@test "says so when no pin changed" {
  git -C "$co" tag v0.1.1
  LAST_TAG=v0.1.1 run prepare v0.2.0
  [ "$status" -eq 0 ]
  grep -qx 'No pin changed.' "$co/docs/releases/v0.2.0.md"
  if grep -q '| Pin' "$co/docs/releases/v0.2.0.md"; then
    echo "unexpected match in $co/docs/releases/v0.2.0.md"; return 1
  fi
}

@test "compares the dependencies against the release --before names" {
  printf 'chart-a\t1.0.5\nchart-b\t2.0.0\nchart-c\t3.0.0\ntalos\tv1.0.0\ntalos\tv1.1.0\n' >"$co/pins.txt"
  git -C "$co" add -A && git -C "$co" commit -q -m patch && git -C "$co" tag v0.1.1
  printf 'chart-a\t1.1.0\nchart-b\t2.0.0\nchart-c\t3.0.0\ntalos\tv1.0.0\ntalos\tv1.1.0\n' >"$co/pins.txt"
  git -C "$co" add -A && git -C "$co" commit -q -m third
  LAST_BELOW_v0_1_2=v0.1.1 run prepare v0.1.2
  [ "$status" -eq 0 ]
  grep -qx '| chart-a | 1.0.5 | 1.1.0 |' "$co/docs/releases/v0.1.2.md"
  if grep -q 'chart-c' "$co/docs/releases/v0.1.2.md"; then
    echo "unexpected match in $co/docs/releases/v0.1.2.md"; return 1
  fi
}

@test "with no last release, the dependencies section is First release." {
  LAST_TAG='' run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(sed -n '/^## Dependencies/,$p' "$co/docs/releases/v0.2.0.md")" = "$(printf '## Dependencies\n\nFirst release.')" ]
}

@test "leaves no worktree behind" {
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(git -C "$co" worktree list | wc -l)" -eq 1 ]
}

@test "refuses a version that is not vX.Y.Z" {
  want="vX.Y.Z" refused 0.2.0
  want="vX.Y.Z" refused v0.2.0-rc.1
}

@test "refuses when the release is already tagged" {
  git -C "$co" tag v0.2.0
  want="v0.2.0 is already tagged" refused v0.2.0
}

@test "a candidate tag does not stop it" {
  git -C "$co" tag v0.2.0-rc.1
  run prepare v0.2.0
  [ "$status" -eq 0 ]
}

# prepare_twice: a first run, committed, then new pins and the next.md given.
prepare_twice() {
  prepare v0.2.0 >/dev/null
  printf '%s\n' "$1" >"$co/docs/releases/next.md"
  printf 'chart-a\t1.2.0\nchart-b\t2.0.0\nchart-d\tsha256:abc\ntalos\tv1.0.0\ntalos\tv1.2.0\n' >"$co/pins.txt"
  git -C "$co" add -A && git -C "$co" commit -q -m rc1
  run prepare v0.2.0
}

@test "run again, it merges next.md into the file's sections, in order, and refreshes dependencies" {
  prepare_twice "$(printf '## Fixed\n\n- Another fix.\n\n## Changed\n\n- A change.\n\n## Added\n\n- Another feature.')"
  [ "$status" -eq 0 ]
  [ "$(cat "$co/docs/releases/v0.2.0.md")" = "$(cat <<'MD'
# v0.2.0

## Added

- A feature.
- Another feature.

## Changed

- A change.

## Fixed

- A fix.
- Another fix.

## Dependencies

| Pin | From | To |
| --- | --- | --- |
| chart-a | 1.0.0 | 1.2.0 |
| chart-c | 3.0.0 | - |
| chart-d | - | sha256:abc |
| talos | v1.0.0, v1.1.0 | v1.0.0, v1.2.0 |
MD
  )" ]
  [ ! -s "$co/docs/releases/next.md" ]
}

@test "run again with an empty next.md, only the dependencies change" {
  prepare_twice ""
  [ "$status" -eq 0 ]
  grep -qx '| chart-a | 1.0.0 | 1.2.0 |' "$co/docs/releases/v0.2.0.md"
  [ "$(sed -n '1,/^## Dependencies/p' "$co/docs/releases/v0.2.0.md")" = "$(printf '# v0.2.0\n\n## Added\n\n- A feature.\n\n## Fixed\n\n- A fix.\n\n## Dependencies')" ]
}

@test "a first run with an empty next.md is refused" {
  : >"$co/docs/releases/next.md"
  git -C "$co" commit -qam empty
  want="none of ## Breaking" refused v0.2.0
}

@test "refuses a next.md with none of the four headings" {
  printf '\n' >"$co/docs/releases/next.md"
  git -C "$co" commit -qam empty
  want="none of ## Breaking, ## Added, ## Changed, ## Fixed" refused v0.2.0
}

@test "refuses a next.md that is empty" {
  : >"$co/docs/releases/next.md"
  git -C "$co" commit -qam empty
  want="none of ## Breaking, ## Added, ## Changed, ## Fixed" refused v0.2.0
}

@test "keeps a Notes section last, before the dependencies" {
  printf '\n## Notes\n\n- A note.\n' | cat - "$co/docs/releases/next.md" >"$BATS_TEST_TMPDIR/n" && cp "$BATS_TEST_TMPDIR/n" "$co/docs/releases/next.md"
  git -C "$co" commit -qam notes
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(sed -n '/^## Fixed/,/^## Dependencies/p' "$co/docs/releases/v0.2.0.md")" = "$(printf '## Fixed\n\n- A fix.\n\n## Notes\n\n- A note.\n\n## Dependencies')" ]
}

@test "refuses an unknown heading" {
  printf '\n## Other\n\n- x\n' >>"$co/docs/releases/next.md"
  git -C "$co" commit -qam other
  want='has the heading "## Other"' refused v0.2.0
}

@test "refuses a Dependencies heading" {
  printf '\n## Dependencies\n\n- x\n' >>"$co/docs/releases/next.md"
  git -C "$co" commit -qam deps
  want="## Dependencies" refused v0.2.0
}

@test "refuses a title line in next.md" {
  printf '# v0.2.0\n\n' | cat - "$co/docs/releases/next.md" >"$BATS_TEST_TMPDIR/n" && cp "$BATS_TEST_TMPDIR/n" "$co/docs/releases/next.md"
  git -C "$co" commit -qam title
  want='line 1 is not a ## heading with a space after it: "# v0.2.0"' refused v0.2.0
}

@test "refuses a heading with no space after the hashes" {
  printf '\n##Added\n\n- x\n' >>"$co/docs/releases/next.md"
  git -C "$co" commit -qam nospace
  want='"##Added"' refused v0.2.0
}

@test "refuses text above the first heading in next.md" {
  printf 'Stray text.\n\n' | cat - "$co/docs/releases/next.md" >"$BATS_TEST_TMPDIR/n" && cp "$BATS_TEST_TMPDIR/n" "$co/docs/releases/next.md"
  git -C "$co" commit -qam stray
  want='docs/releases/next.md line 1 is not allowed: "Stray text."' refused v0.2.0
}

@test "run again, refuses an unknown heading or stray text in the existing notes" {
  prepare v0.2.0 >/dev/null
  git -C "$co" add -A && git -C "$co" commit -q -m rc1
  printf '\n## Other\n\n- x\n' >>"$co/docs/releases/v0.2.0.md"
  git -C "$co" commit -qam other
  want='docs/releases/v0.2.0.md line 20 is not allowed: "## Other"' refused v0.2.0
  git -C "$co" reset -q --hard HEAD~1
  notes=$co/docs/releases/v0.2.0.md
  { sed -n 1p "$notes" && echo 'Stray text.' && sed 1d "$notes"; } >"$notes.new" && mv "$notes.new" "$notes"
  git -C "$co" commit -qam stray
  want='docs/releases/v0.2.0.md line 2 is not allowed: "Stray text."' refused v0.2.0
}

@test "run again, a section ending in a paragraph gets a blank line before the new lines" {
  printf '## Added\n\nA paragraph.\n' >"$co/docs/releases/next.md"
  git -C "$co" commit -qam para
  prepare v0.2.0 >/dev/null
  printf '## Added\n\n- New.\n' >"$co/docs/releases/next.md"
  git -C "$co" add -A && git -C "$co" commit -q -m rc1
  run prepare v0.2.0
  [ "$status" -eq 0 ]
  [ "$(sed -n '/^## Added/,/^## Dependencies/p' "$co/docs/releases/v0.2.0.md")" = "$(printf '## Added\n\nA paragraph.\n\n- New.\n\n## Dependencies')" ]
}

@test "prints the next candidate tag after the highest existing one" {
  git -C "$co" tag v0.2.0-rc.1
  run prepare v0.2.0
  [[ $output == *"git tag -s v0.2.0-rc.2 -m v0.2.0-rc.2"* ]]
}

@test "refuses uncommitted changes" {
  echo x >>"$co/docs/releases/next.md"
  want="uncommitted changes" refused v0.2.0
}

@test "refuses an untracked file" {
  echo x >"$co/stray"
  want="uncommitted changes" refused v0.2.0
}

@test "fails with gh's message when the last release cannot be found" {
  LAST_FAIL=1 want="gh: HTTP 401" refused v0.2.0
}
