#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/release-gate, in a git repo whose origin/main and origin/release/v0.0
# share a base commit. A stub `gh` answers `gh run list` from the runs the test records
# with `run_of`, newest last, filtered and shaped as gh does; it fails as gh does on an HTTP
# error when its arguments contain GH_FAIL_ON.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX GITHUB_SHA GITHUB_ACTIONS
  mkdir -p "$BATS_TEST_TMPDIR/bin"
  export RUNS=$BATS_TEST_TMPDIR/runs.jsonl
  : >"$RUNS"
  cat >"$BATS_TEST_TMPDIR/bin/gh" <<'STUB'
#!/usr/bin/env bash
[[ $1 == run && $2 == list ]] || { echo "unknown command \"$1 $2\" for \"gh\"" >&2; exit 1; }
shift 2
if [[ -n $GH_FAIL_ON && " $* " == *" $GH_FAIL_ON "* ]]; then
  echo "HTTP 502: Bad Gateway (https://api.github.com/repos/a-h-i/autark8s/actions/runs)" >&2
  exit 1
fi
filter='reverse' limit=20 fields= jq_expr=
while (($#)); do
  case $1 in
    --commit) filter+=" | map(select(.headSha == \"$2\"))" ;;
    --event) filter+=" | map(select(.event == \"$2\"))" ;;
    --branch) filter+=" | map(select(.headBranch == \"$2\"))" ;;
    --workflow) filter+=" | map(select(.workflowName == \"${2%.yaml}\"))" ;;
    --limit) limit=$2 ;;
    --json) fields=$2 ;;
    --jq) jq_expr=$2 ;;
    *) echo "unknown flag: $1" >&2; exit 1 ;;
  esac
  shift 2
done
out=$(jq -s --arg fields "$fields" \
  "$filter | .[:$limit] | map(with_entries(select(.key as \$k | \$fields | split(\",\") | index(\$k))))" "$RUNS")
if [[ -n $jq_expr ]]; then jq -r "$jq_expr" <<<"$out"; else echo "$out"; fi
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH

  git init --quiet --initial-branch=main "$BATS_TEST_TMPDIR/work"
  cd "$BATS_TEST_TMPDIR/work" || return 1
  git config user.email test@example.com
  git config user.name test
  git commit --quiet --allow-empty -m base
  base=$(git rev-parse HEAD)
  git commit --quiet --allow-empty -m "main after the base"
  main_tip=$(git rev-parse HEAD)
  git switch --quiet -c release/v0.0 "$base"
  git commit --quiet --allow-empty -m "a cherry-pick"
  branch_tip=$(git rev-parse HEAD)
  git switch --quiet -c other "$base"
  git commit --quiet --allow-empty -m "on no line"
  stray=$(git rev-parse HEAD)
  git update-ref refs/remotes/origin/main "$main_tip"
  git update-ref refs/remotes/origin/release/v0.0 "$branch_tip"
}

# run_of <workflow> <branch> <sha> <event> <conclusion> [status]: records a run, completed unless
# a status is given, newer than those before it. gh prints an empty conclusion until a run completes.
run_of() {
  local id
  id=$(($(wc -l <"$RUNS") + 100))
  jq -nc --arg w "$1" --arg b "$2" --arg s "$3" --arg e "$4" --arg c "$5" --arg st "${6:-completed}" --argjson id "$id" \
    '{databaseId: $id, workflowName: $w, headBranch: $b, headSha: $s, event: $e, status: $st, conclusion: $c}' >>"$RUNS"
}

# green <branch> <sha>: a green push run of check and of each VM workflow on the commit.
green() {
  local workflow
  for workflow in check bsd-userland host-vm install-vm; do
    run_of "$workflow" "$1" "$2" push success
  done
}

@test "a tag on a main commit counts main's runs and prints main" {
  green main "$base"
  git tag v0.1.0 "$main_tip"
  run_of check main "$main_tip" push success
  run "$repo/scripts/release-gate" v0.1.0
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = main ]
}

@test "a failed push run on a branch tag's commit fails it, naming the workflow" {
  green main "$base"
  git tag v0.0.4 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run_of python-unit release/v0.0 "$branch_tip" push failure
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"not a success on $branch_tip on release/v0.0: python-unit"* ]]
}

@test "a tag on the branch's base commit counts main's runs and prints main" {
  green main "$base"
  git tag v0.0.4 "$base"
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = main ]
}

@test "a newest branch run of host-vm still in progress fails it" {
  green main "$base"
  git tag v0.0.4 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run_of host-vm release/v0.0 "$branch_tip" workflow_dispatch "" in_progress
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"the newest run of host-vm on release/v0.0 at or before $branch_tip is run 108 (workflow_dispatch, on ${branch_tip:0:7}): in_progress "* ]]
}

@test "a failed nightly run on the tag's commit is not judged" {
  green main "$base"
  git tag v0.1.0 "$main_tip"
  run_of check main "$main_tip" push success
  run_of host-vm main "$main_tip" schedule failure
  run_of host-vm-nightly main "$main_tip" workflow_dispatch failure
  run "$repo/scripts/release-gate" v0.1.0
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = main ]
}

@test "a tag on a branch commit counts the branch's runs and prints the branch" {
  green main "$base"
  git tag v0.0.4 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = release/v0.0 ]
}

@test "a failed newest branch run of host-vm fails it, naming the run, though main's is green" {
  green main "$base"
  git tag v0.0.4-rc.1 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run_of host-vm release/v0.0 "$branch_tip" workflow_dispatch failure
  run_of host-vm main "$base" workflow_dispatch success
  run "$repo/scripts/release-gate" v0.0.4-rc.1
  [ "$status" -eq 1 ]
  [[ $output == *"the newest run of host-vm on release/v0.0 at or before $branch_tip is run 108 (workflow_dispatch, on ${branch_tip:0:7}): completed failure"* ]]
}

@test "a branch tag with no run of install-vm on the branch is refused, though main's is green" {
  green main "$base"
  git tag v0.0.4 "$branch_tip"
  for workflow in check bsd-userland host-vm; do
    run_of "$workflow" release/v0.0 "$branch_tip" push success
  done
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"no run of install-vm on release/v0.0 at or before $branch_tip; start it on the branch: gh workflow run install-vm.yaml --ref release/v0.0"* ]]
}

@test "a run of bsd-userland started by hand on the branch counts" {
  git tag v0.0.4 "$branch_tip"
  for workflow in check host-vm install-vm; do
    run_of "$workflow" release/v0.0 "$branch_tip" push success
  done
  run_of bsd-userland release/v0.0 "$branch_tip" workflow_dispatch success
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = release/v0.0 ]
}

@test "a branch commit with no run of check is refused, even with one on main" {
  green main "$base"
  run_of check main "$branch_tip" push success
  git tag v0.0.4 "$branch_tip"
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"no push run of check on $branch_tip on release/v0.0; tag a commit whose push ran CI"* ]]
}

@test "a tag on neither main nor its line's branch is refused, naming the branches" {
  git tag v0.0.4 "$stray"
  run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"v0.0.4 ($stray) is on neither main nor release/v0.0"* ]]
}

@test "a tag on another line's branch is refused, naming the branches" {
  git tag v0.1.2 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run "$repo/scripts/release-gate" v0.1.2
  [ "$status" -eq 1 ]
  [[ $output == *"v0.1.2 ($branch_tip) is on neither main nor release/v0.1"* ]]
}

@test "a run on another commit than the tag's is refused" {
  git tag v0.1.0 "$main_tip"
  GITHUB_SHA=$base run "$repo/scripts/release-gate" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"this run is on $base, not on v0.1.0 ($main_tip)"* ]]
}

@test "a gh failure on the branch's runs of host-vm is refused" {
  green main "$base"
  git tag v0.0.4 "$branch_tip"
  green release/v0.0 "$branch_tip"
  run_of host-vm release/v0.0 "$branch_tip" workflow_dispatch failure
  GH_FAIL_ON="--workflow host-vm.yaml --branch release/v0.0" run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"gh run list failed for host-vm on release/v0.0"* ]]
}

@test "a gh failure on the commit's push runs is refused" {
  git tag v0.1.0 "$main_tip"
  GH_FAIL_ON="--commit $main_tip" run "$repo/scripts/release-gate" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"gh run list failed for the push runs on $main_tip"* ]]
}

@test "a refusal is an error annotation in GitHub Actions" {
  git tag v0.0.4 "$stray"
  GITHUB_ACTIONS=true run "$repo/scripts/release-gate" v0.0.4
  [ "$status" -eq 1 ]
  [[ $output == *"::error::release-gate: v0.0.4 ($stray) is on neither main nor release/v0.0"* ]]
}

@test "a run of check on an earlier commit doesn't count for the tagged one" {
  green main "$base"
  git tag v0.1.0 "$main_tip"
  run "$repo/scripts/release-gate" v0.1.0
  [ "$status" -eq 1 ]
  [[ $output == *"no push run of check on $main_tip on main; tag a commit whose push ran CI"* ]]
}
