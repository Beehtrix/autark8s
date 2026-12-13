#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/cut-release-branch, in a clone of a bare origin whose main carries the tags
# v0.1.0-rc.1, v0.1.0 and v0.1.1. A stub `gh` creates the ref that `gh api` posts in the bare origin,
# or fails as gh does when GH_API_FAIL is set; answers `gh run list` with a run for each workflow
# named in $GH_RUNS; and records each `gh workflow run` in $GH_LOG, failing when GH_RUN_FAIL is set.
# Each call that creates or starts something records its command and GH_TOKEN in $GH_TOKENS.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GITHUB_ACTIONS
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  export GH_LOG=$BATS_TEST_TMPDIR/gh.log GH_TOKENS=$BATS_TEST_TMPDIR/tokens.log ORIGIN=$BATS_TEST_TMPDIR/origin.git
  cat >"$BATS_TEST_TMPDIR/bin/gh" <<'STUB'
#!/usr/bin/env bash
case "$1 $2" in
  "api --method")
    if [[ -n ${GH_API_FAIL:-} ]]; then
      echo "gh: Resource not accessible by integration (HTTP 403)" >&2
      exit 1
    fi
    echo "api ${GH_TOKEN:-}" >>"$GH_TOKENS"
    ref=${6#ref=} sha=${8#sha=}
    git -C "$ORIGIN" update-ref "$ref" "$sha"
    ;;
  "run list")
    [[ " ${GH_RUNS:-} " == *" $4 "* ]] && echo 1 || echo 0
    ;;
  "workflow run")
    if [[ -n ${GH_RUN_FAIL:-} ]]; then
      echo "HTTP 403: Resource not accessible by integration" >&2
      exit 1
    fi
    echo "$3 $4 $5" >>"$GH_LOG"
    echo "$3 ${GH_TOKEN:-}" >>"$GH_TOKENS"
    ;;
  *)
    echo "unknown command \"$1 $2\" for \"gh\"" >&2
    exit 1
    ;;
esac
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
  export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.com GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.com

  git init --quiet --bare --initial-branch=main "$ORIGIN"
  git clone --quiet "$ORIGIN" "$BATS_TEST_TMPDIR/work" 2>/dev/null
  cd "$BATS_TEST_TMPDIR/work" || return 1
  git commit --quiet --allow-empty -m "Prepare v0.1.0"
  git tag v0.1.0-rc.1
  git tag -a -m v0.1.0 v0.1.0
  git commit --quiet --allow-empty -m "after the release"
  git tag v0.1.1
  git push --quiet origin main --tags
}

# origin <git args>: runs git in the bare origin.
origin() { git -C "$ORIGIN" "$@"; }

@test "creates release/vX.Y at the tag's commit and starts the three VM workflows on it" {
  run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 0 ]
  [ "$(origin rev-parse release/v0.1)" = "$(git rev-parse 'v0.1.0^{commit}')" ]
  [ "$(cat "$GH_LOG")" = "bsd-userland.yaml --ref release/v0.1
host-vm.yaml --ref release/v0.1
install-vm.yaml --ref release/v0.1" ]
}

@test "creates the branch with BRANCH_TOKEN, and starts the workflows with GH_TOKEN" {
  BRANCH_TOKEN=app GH_TOKEN=workflow run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 0 ]
  [ "$(cat "$GH_TOKENS")" = "api app
bsd-userland.yaml workflow
host-vm.yaml workflow
install-vm.yaml workflow" ]
}

@test "a candidate cuts none" {
  run "$repo/scripts/cut-release-branch" v0.1.0-rc.1
  [ "$status" -eq 0 ]
  [[ $output == *"v0.1.0-rc.1 is a candidate"* ]]
  [ -z "$(origin branch --list 'release/*')" ]
  [ ! -e "$GH_LOG" ]
}

@test "a patch cuts none" {
  run "$repo/scripts/cut-release-branch" v0.1.1
  [ "$status" -eq 0 ]
  [[ $output == *"v0.1.1 is a patch"* ]]
  [ -z "$(origin branch --list 'release/*')" ]
  [ ! -e "$GH_LOG" ]
}

@test "does nothing when the branch exists at the tag's commit and each workflow has a run on it" {
  origin branch release/v0.1 'v0.1.0^{commit}'
  GH_RUNS="bsd-userland.yaml host-vm.yaml install-vm.yaml" run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 0 ]
  [[ $output == *"release/v0.1 already exists at v0.1.0"* ]]
  [ ! -e "$GH_LOG" ]
}

@test "a rerun starts the workflows that have no run on a branch it created" {
  GH_RUN_FAIL=1 run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 1 ]
  GH_RUNS=bsd-userland.yaml run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 0 ]
  [ "$(cat "$GH_LOG")" = "host-vm.yaml --ref release/v0.1
install-vm.yaml --ref release/v0.1" ]
}

@test "refuses when the branch exists at another commit, and leaves it there" {
  origin branch release/v0.1 v0.1.1
  run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"release/v0.1 already exists at $(git rev-parse v0.1.1), not at v0.1.0"* ]]
  [ "$(origin rev-parse release/v0.1)" = "$(git rev-parse v0.1.1)" ]
  [ ! -e "$GH_LOG" ]
}

@test "fails with gh's message when the branch can't be created, and starts nothing" {
  GH_API_FAIL=1 run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"HTTP 403"* ]]
  [[ $output == *"could not create release/v0.1 at v0.1.0; cut it by hand"* ]]
  [ ! -e "$GH_LOG" ]
}

@test "fails naming the command to run when a workflow can't be started" {
  GH_RUN_FAIL=1 run "$repo/scripts/cut-release-branch" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"start it by hand: gh workflow run bsd-userland.yaml --ref release/v0.1"* ]]
}

@test "fails when the tag is not in the repo" {
  run "$repo/scripts/cut-release-branch" v0.2.0
  [ "$status" -eq 1 ]
  [[ $output == *"no tag v0.2.0"* ]]
}

@test "refuses a tag that is not a version" {
  run "$repo/scripts/cut-release-branch" main
  [ "$status" -eq 2 ]
  [[ $output == *"not vX.Y.Z or vX.Y.Z-rc.N"* ]]
}
