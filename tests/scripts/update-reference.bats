#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/update-reference, in a clone of a bare origin whose main holds examples/reference.
# A stub `gh` answers `gh release download` with an archive whose bin/autark8s is a stub CLI, and
# `gh attestation verify` with success unless ATTEST_FAIL is set; it answers `gh pr list` with the
# JSON of $GH_PRS (none by default), and for `gh pr create` records its arguments in $GH_LOG and
# prints a pull request's URL. The stub CLI records its arguments, folder and mise variables in
# $CLI_LOG, and does what $UPDATE says: `finish` commits the target's pin on a branch deps/autark8s as
# `update` does, `alone` commits an earlier version only, `stop` commits one version and leaves a
# conflict uncommitted with a stop's state, `fail` changes a file and fails, `current` changes nothing.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GITHUB_ACTIONS GIT_CONFIG_COUNT
  export GH_REPO=a-h-i/autark8s GH_LOG=$BATS_TEST_TMPDIR/gh.log CLI_LOG=$BATS_TEST_TMPDIR/cli.log UPDATE=finish
  mkdir -p "$BATS_TEST_TMPDIR/bin" "$BATS_TEST_TMPDIR/archive/bin"
  cat >"$BATS_TEST_TMPDIR/archive/bin/autark8s" <<'STUB'
#!/usr/bin/env bash
{ printf '%s\n' "$*" "$PWD" "${MISE_CEILING_PATHS:-}" "${MISE_TRUSTED_CONFIG_PATHS:-}"; read -r -t 1 line && echo "stdin: $line"; } >"$CLI_LOG"
to=$3
pin() { sed "s/^version = .*/version = \"$1\"/" mise.toml >mise.toml.new && mv mise.toml.new mise.toml; }
case $UPDATE in
  current) echo "already on $to"; exit 0 ;;
  fail) pin "$to"; echo "cosign does not verify ghcr.io/a-h-i/autark8s/kubernetes:$to" >&2; exit 1 ;;
esac
git checkout --quiet -b deps/autark8s
echo "updating v0.0.4 to $to on branch deps/autark8s"
case $UPDATE in
  finish) pin "$to"; git commit --quiet -am "chore(deps): update autark8s to $to" ;;
  alone) pin v0.1.0; git commit --quiet -am "chore(deps): update autark8s to v0.1.0" ;;
  stop)
    pin v0.1.0
    git commit --quiet -am "chore(deps): update autark8s to v0.1.0"
    pin "$to"
    printf '<<<<<<< ours\na\n=======\nb\n>>>>>>> %s\n' "$to" >patch.yaml
    state=$(git rev-parse --path-format=absolute --git-path autark8s-update/state.json)
    mkdir -p "$(dirname "$state")" && echo '{}' >"$state"
    echo "stopped at $to on branch deps/autark8s; committed: v0.1.0"
    echo "  patch.yaml: conflict"
    exit 1
    ;;
esac
STUB
  chmod +x "$BATS_TEST_TMPDIR/archive/bin/autark8s"
  cat >"$BATS_TEST_TMPDIR/bin/gh" <<'STUB'
#!/usr/bin/env bash
case "$1 $2" in
  "release download")
    tag=$3
    while (($#)); do
      case $1 in --pattern) pattern=$2 ;; --dir) dir=$2 ;; esac
      shift
    done
    [[ $pattern == "autark8s-${tag#v}-linux-amd64.tar.gz" ]] || { echo "no assets match $pattern" >&2; exit 1; }
    tar -czf "$dir/$pattern" -C "$ARCHIVE" bin
    ;;
  "attestation verify")
    printf '%s\n' "${@:3}" >"$GH_LOG.attest"
    [[ -z ${ATTEST_FAIL:-} ]] || { echo "no attestations found" >&2; exit 1; }
    echo "Verification succeeded!"
    ;;
  "pr list")
    jq_expr=.
    while (($#)); do [[ $1 == --jq ]] && jq_expr=$2; shift; done
    jq -r "$jq_expr" <<<"${GH_PRS:-[]}"
    ;;
  "pr create")
    printf '%s\n' "${@:3}" >"$GH_LOG"
    echo https://github.com/a-h-i/autark8s/pull/400
    ;;
  *) echo "unknown command \"$1 $2\" for \"gh\"" >&2; exit 1 ;;
esac
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  export ARCHIVE=$BATS_TEST_TMPDIR/archive
  printf '#!/usr/bin/env bash\n[[ $1 == -m ]] && echo x86_64 || echo Linux\n' >"$BATS_TEST_TMPDIR/bin/uname"
  chmod +x "$BATS_TEST_TMPDIR/bin/uname"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
  export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com

  git init --quiet --bare --initial-branch=main "$BATS_TEST_TMPDIR/origin.git"
  git clone --quiet "$BATS_TEST_TMPDIR/origin.git" "$BATS_TEST_TMPDIR/seed" 2>/dev/null
  cd "$BATS_TEST_TMPDIR/seed" || return 1
  mkdir -p examples/reference
  printf '[tools.autark8s]\nversion = "v0.0.4"\n' >examples/reference/mise.toml
  git add examples
  git commit --quiet -m base
  git push --quiet origin main

  git clone --quiet "$BATS_TEST_TMPDIR/origin.git" "$BATS_TEST_TMPDIR/work" 2>/dev/null
  cd "$BATS_TEST_TMPDIR/work" || return 1
}

# origin <git args>: runs git in the bare origin.
origin() { git -C "$BATS_TEST_TMPDIR/origin.git" "$@"; }

@test "pushes the commits update made on main's tip, and opens a pull request into main" {
  run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = https://github.com/a-h-i/autark8s/pull/400 ]
  [ "$(origin rev-parse reference-update/v0.1.0^)" = "$(origin rev-parse main)" ]
  [ "$(origin log -1 --format=%s reference-update/v0.1.0)" = "chore(deps): update autark8s to v0.1.0" ]
  [ "$(sed -n 1,6p "$GH_LOG" | paste -sd' ' -)" = "--base main --head reference-update/v0.1.0 --title chore(example): update the reference project to v0.1.0" ]
  [ "$(grep -cx -- --draft "$GH_LOG")" -eq 0 ]
  [ "$(grep -cF "not to be merged" "$GH_LOG")" -eq 0 ]
}

@test "runs the release's own update to the tag in the reference project, with mise reading its config only" {
  run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [ "$(sed -n 1p "$CLI_LOG")" = "update --to v0.1.0" ]
  [[ $(sed -n 2p "$CLI_LOG") == */examples/reference ]]
  [ "$(sed -n 3p "$CLI_LOG")" = "$(dirname "$(sed -n 2p "$CLI_LOG")")" ]
  [ "$(sed -n 4p "$CLI_LOG")" = "$(sed -n 2p "$CLI_LOG")" ]
  [ "$(sed -n 5p "$CLI_LOG")" = "" ]
}

@test "verifies the CLI's archive against the release workflow on the tag" {
  run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [[ $(sed -n 1p "$GH_LOG.attest") == */autark8s-0.1.0-linux-amd64.tar.gz ]]
  [ "$(sed -n '2,$p' "$GH_LOG.attest" | paste -sd' ' -)" = "--repo a-h-i/autark8s --signer-workflow a-h-i/autark8s/.github/workflows/release.yaml --source-ref refs/tags/v0.1.0" ]
}

@test "runs no CLI whose attestation fails, and pushes nothing" {
  ATTEST_FAIL=1 run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"is not attested by a-h-i/autark8s's release workflow on v0.1.0"* ]]
  [ ! -e "$CLI_LOG" ]
  [ -z "$(origin branch --list 'reference-update/*')" ]
}

@test "starts from main as origin has it now, and leaves the checkout and its branches as they are" {
  git clone --quiet "$BATS_TEST_TMPDIR/origin.git" "$BATS_TEST_TMPDIR/other" 2>/dev/null
  git -C "$BATS_TEST_TMPDIR/other" commit --quiet --allow-empty -m "merged since"
  git -C "$BATS_TEST_TMPDIR/other" push --quiet origin main
  before=$(git rev-parse HEAD)
  run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [ "$(origin log -1 --format=%s reference-update/v0.1.0^)" = "merged since" ]
  [ "$(git rev-parse HEAD)" = "$before" ]
  [ -z "$(git status --porcelain)" ]
  [ "$(git branch --format='%(refname:short)')" = main ]
  [ "$(git worktree list | wc -l)" -eq 1 ]
}

@test "a candidate's pull request says it is not to be merged" {
  run "$repo/scripts/update-reference" v0.1.0-rc.2
  [ "$status" -eq 0 ]
  [ "$(origin log -1 --format=%s reference-update/v0.1.0-rc.2)" = "chore(deps): update autark8s to v0.1.0-rc.2" ]
  grep -qF 'v0.1.0-rc.2 is a release candidate' "$GH_LOG"
  grep -qF 'not to be merged' "$GH_LOG"
}

@test "a stop commits what update left as it is, and opens a draft with update's output" {
  UPDATE=stop run "$repo/scripts/update-reference" v0.1.1
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = https://github.com/a-h-i/autark8s/pull/400 ]
  [ "$(origin log --format=%s main..reference-update/v0.1.1 | paste -sd'|' -)" = "chore(example): what autark8s update left at its stop|chore(deps): update autark8s to v0.1.0" ]
  [ "$(origin show reference-update/v0.1.1:examples/reference/patch.yaml | head -1)" = "<<<<<<< ours" ]
  origin show reference-update/v0.1.1:examples/reference/mise.toml | grep -qx 'version = "v0.1.1"'
  grep -qx -- --draft "$GH_LOG"
  grep -qF 'stopped at v0.1.1 on branch deps/autark8s; committed: v0.1.0' "$GH_LOG"
  grep -qF 'patch.yaml: conflict' "$GH_LOG"
}

@test "an update that ends before the tag opens a draft that says so" {
  UPDATE=alone run "$repo/scripts/update-reference" v0.2.0
  [ "$status" -eq 0 ]
  [ "$(origin log -1 --format=%s reference-update/v0.2.0)" = "chore(deps): update autark8s to v0.1.0" ]
  grep -qx -- --draft "$GH_LOG"
  grep -qF 'ended before v0.2.0' "$GH_LOG"
}

@test "a failure of update that is not a stop pushes nothing and opens none" {
  UPDATE=fail run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"cosign does not verify"* ]]
  [[ $output == *"autark8s update failed"* ]]
  [ -z "$(origin branch --list 'reference-update/*')" ]
  [ ! -e "$GH_LOG" ]
  [ "$(git worktree list | wc -l)" -eq 1 ]
}

@test "opens none when the reference project is already on the tag" {
  UPDATE=current run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [[ $output == *"examples/reference is already on v0.1.0"* ]]
  [ -z "$(origin branch --list 'reference-update/*')" ]
  [ ! -e "$GH_LOG" ]
}

@test "opens none again when the branch has a pull request, and prints it" {
  origin branch reference-update/v0.1.0 main
  GH_PRS='[{"url": "https://github.com/a-h-i/autark8s/pull/399"}]' run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = https://github.com/a-h-i/autark8s/pull/399 ]
  [ "$(origin rev-parse reference-update/v0.1.0)" = "$(origin rev-parse main)" ]
  [ ! -e "$CLI_LOG" ]
  [ ! -e "$GH_LOG" ]
}

@test "a rerun opens a draft for a branch pushed without a pull request, pushing nothing" {
  origin branch reference-update/v0.1.0 main
  run "$repo/scripts/update-reference" v0.1.0
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = https://github.com/a-h-i/autark8s/pull/400 ]
  [ "$(origin rev-parse reference-update/v0.1.0)" = "$(origin rev-parse main)" ]
  [ ! -e "$CLI_LOG" ]
  grep -qx -- --draft "$GH_LOG"
}

@test "refuses a tag that is not a version" {
  run "$repo/scripts/update-reference" main
  [ "$status" -eq 2 ]
  [[ $output == *"not vX.Y.Z or vX.Y.Z-rc.N"* ]]
}
