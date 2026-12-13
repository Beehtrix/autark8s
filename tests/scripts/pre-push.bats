#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/pre-push. Each test runs a copy of the script in a small
# git checkout, with a stub `mise` that records the tree it is asked to check,
# and the hook's lock in the test's own folder.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX TF_PLUGIN_CACHE_DIR ANSIBLE_COLLECTIONS_PATH
  export AUTARK8S_PRE_PUSH_LOCK_DIR=$BATS_TEST_TMPDIR
  lock=$BATS_TEST_TMPDIR/autark8s-pre-push-hook.lock
  # Git reads only the checkout's config: an off switch on this machine doesn't reach the tests.
  export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
  co=$BATS_TEST_TMPDIR/checkout
  seen=$BATS_TEST_TMPDIR/seen
  mkdir -p "$co/scripts" "$co/autark8s-tools/lib" "$BATS_TEST_TMPDIR/bin"
  cp "$repo/scripts/pre-push" "$co/scripts/"
  cp "$repo/autark8s-tools/lib/lib.sh" "$co/autark8s-tools/lib/"
  git -C "$co" init -q -b main
  git -C "$co" config user.name test
  git -C "$co" config user.email test@example.com
  echo committed >"$co/a.txt"
  git -C "$co" add -A
  git -C "$co" commit -q -m first
  head=$(git -C "$co" rev-parse HEAD)
  # The stub is called as: mise -C <tree> run pre-push, or mise -C <checkout> run ansible-deps.
  # With STUB_BLOCK, a FIFO, the check waits until the test writes to it.
  cat >"$BATS_TEST_TMPDIR/bin/mise" <<STUB
#!/bin/sh
if [ "\$4" = ansible-deps ]; then
  echo "deps \$2" >> "$seen"
  exit \${STUB_DEPS_STATUS:-0}
fi
echo "tree \$2" >> "$seen"
(cd "\$2" && find . -type f | sort) >> "$seen"
cat "\$2/a.txt" >> "$seen"
[ -z "\${STUB_BLOCK:-}" ] || cat "\$STUB_BLOCK" >/dev/null
echo "providers \$TF_PLUGIN_CACHE_DIR" >> "$seen"
: > "\$TMPDIR/left-by-a-task"
exit \${STUB_STATUS:-0}
STUB
  chmod +x "$BATS_TEST_TMPDIR/bin/mise"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH
}

# A failed test leaves no hook running, nor a check waiting on its FIFO.
teardown() {
  local pid w
  for pid in ${first_pid:-} ${second_pid:-} ${hook_pid:-}; do
    kill "$pid" 2>/dev/null || true
  done
  if [ -p "$BATS_TEST_TMPDIR/block" ]; then
    exec {w}<>"$BATS_TEST_TMPDIR/block"
    exec {w}>&-
  fi
}

push() { printf 'refs/heads/main %s refs/heads/main %s\n' "$1" "$2" | (cd "$co" && "$co/scripts/pre-push"); }
zero=0000000000000000000000000000000000000000

# start_hook <name> [env...]: starts the hook on HEAD in the background, as git would; its pid in last_pid.
start_hook() {
  local name=$1
  shift
  printf 'refs/heads/main %s refs/heads/main %s\n' "$head" "$zero" >"$BATS_TEST_TMPDIR/$name.in"
  env "$@" bash -c 'cd "$1" && exec scripts/pre-push' _ "$co" <"$BATS_TEST_TMPDIR/$name.in" >"$BATS_TEST_TMPDIR/$name.out" 2>&1 3>&- &
  last_pid=$!
}

# wait_for <command...>: true once the command is, within 20 seconds.
wait_for() {
  local _
  for _ in $(seq 200); do
    "$@" && return
    sleep 0.1
  done
  return 1
}

running() { kill -0 "$1" 2>/dev/null; }
needs_flock() { command -v flock >/dev/null || skip "flock is not installed"; }

@test "checks the pushed commit's files, not an uncommitted change or an untracked file" {
  echo changed >"$co/a.txt"
  echo junk >"$co/untracked.txt"
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  grep -qx committed "$seen"
  grep -qx ./a.txt "$seen"
  if grep -q untracked "$seen"; then
    echo "checked the untracked file"; return 1
  fi
}

@test "the hook checks a commit outside \$HOME, in its own folder" {
  mkdir -p "$BATS_TEST_TMPDIR/home"
  HOME=$BATS_TEST_TMPDIR/home run push "$head" "$zero"
  [ "$status" -eq 0 ]
  grep -qE "^tree .*/$head\$" "$seen"
}

@test "a push from a worktree caches OpenTofu's providers in the main checkout" {
  git -C "$co" worktree add -q "$BATS_TEST_TMPDIR/wt"
  run bash -c 'printf "refs/heads/wt %s refs/heads/wt %s\n" "$1" "$2" | (cd "$3" && scripts/pre-push)' _ "$head" "$zero" "$BATS_TEST_TMPDIR/wt"
  [ "$status" -eq 0 ]
  grep -qx "providers $(cd "$co" && pwd -P)/.cache/tofu-providers" "$seen"
  [ -d "$co/.cache/tofu-providers" ]
}

@test "fails when the checks fail on the pushed commit, and removes what they left in TMPDIR" {
  mkdir "$BATS_TEST_TMPDIR/tmp"
  STUB_STATUS=1 TMPDIR=$BATS_TEST_TMPDIR/tmp run push "$head" "$zero"
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$BATS_TEST_TMPDIR/tmp")" ]
}

@test "checks nothing when the push only deletes a branch" {
  run push "$zero" "$head"
  [ "$status" -eq 0 ]
  [ ! -e "$seen" ]
}

@test "--install writes the hook, keeps it on a second run, and moves a different hook aside" {
  hook=$co/.git/hooks/pre-push
  echo other >"$hook"
  cd "$co" && "$co/scripts/pre-push" --install
  [ "$(cat "$hook.old")" = other ]
  [ -x "$hook" ]
  grep -q 'scripts/pre-push' "$hook"
  cd "$co" && "$co/scripts/pre-push" --install
  [ "$(cat "$hook.old")" = other ]
}

@test "installs the Ansible collections in the checkout before the checks, once" {
  mkdir -p "$co/ansible"
  echo 'collections: []' >"$co/ansible/requirements.yml"
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^deps ' "$seen")" -eq 1 ]
  [ "$(sed -n 1p "$seen")" = "deps $co" ]
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^deps ' "$seen")" -eq 1 ]
}

@test "installing the Ansible collections leaves the checkout clean" {
  mkdir -p "$co/ansible"
  echo 'collections: []' >"$co/ansible/requirements.yml"
  cp "$repo/.gitignore" "$co/"
  git -C "$co" add -A
  git -C "$co" commit -q -m deps
  run push "$(git -C "$co" rev-parse HEAD)" "$zero"
  [ "$status" -eq 0 ]
  [ -e "$co/ansible/collections/.installed" ]
  [ -z "$(git -C "$co" status --porcelain)" ]
}

@test "installs the Ansible collections again when ansible/requirements.yml changes" {
  mkdir -p "$co/ansible"
  echo 'collections: []' >"$co/ansible/requirements.yml"
  run push "$head" "$zero"
  touch -t 200001010000 "$co/ansible/collections/.installed"
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^deps ' "$seen")" -eq 2 ]
}

@test "leaves the collections alone when ANSIBLE_COLLECTIONS_PATH names others" {
  mkdir -p "$co/ansible"
  echo 'collections: []' >"$co/ansible/requirements.yml"
  ANSIBLE_COLLECTIONS_PATH=$BATS_TEST_TMPDIR/elsewhere run push "$head" "$zero"
  [ "$status" -eq 0 ]
  if grep -q '^deps ' "$seen"; then
    echo "installed the collections"; return 1
  fi
}

@test "fails and checks nothing when installing the collections fails" {
  mkdir -p "$co/ansible"
  echo 'collections: []' >"$co/ansible/requirements.yml"
  STUB_DEPS_STATUS=1 run push "$head" "$zero"
  [ "$status" -ne 0 ]
  [[ "$output" == *"mise run ansible-deps failed"* ]]
  if grep -qs '^tree ' "$seen"; then
    echo "checked a commit"; return 1
  fi
}

@test "a push of three commits is checked once, on the tip's files" {
  for n in 2 3 4; do
    echo "commit $n" >"$co/a.txt"
    git -C "$co" commit -q -am "commit $n"
  done
  tip=$(git -C "$co" rev-parse HEAD)
  run push "$tip" "$head"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^tree ' "$seen")" -eq 1 ]
  grep -qE "^tree .*/$tip\$" "$seen"
  grep -qx 'commit 4' "$seen"
}

@test "two refs with the same tip are checked once, two with different tips each once" {
  git -C "$co" commit -q --allow-empty -m second
  second=$(git -C "$co" rev-parse HEAD)
  printf 'refs/heads/a %s refs/heads/a %s\nrefs/heads/b %s refs/heads/b %s\n' "$head" "$zero" "$head" "$zero" >"$BATS_TEST_TMPDIR/same"
  run bash -c 'cd "$1" && scripts/pre-push <"$2"' _ "$co" "$BATS_TEST_TMPDIR/same"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^tree ' "$seen")" -eq 1 ]
  rm "$seen"
  printf 'refs/heads/a %s refs/heads/a %s\nrefs/heads/b %s refs/heads/b %s\n' "$head" "$zero" "$second" "$zero" >"$BATS_TEST_TMPDIR/two"
  run bash -c 'cd "$1" && scripts/pre-push <"$2"' _ "$co" "$BATS_TEST_TMPDIR/two"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^tree ' "$seen")" -eq 2 ]
  grep -qE "^tree .*/$head\$" "$seen"
  grep -qE "^tree .*/$second\$" "$seen"
}

@test "a second hook on the machine waits for the first, says so, then runs" {
  needs_flock
  mkfifo "$BATS_TEST_TMPDIR/block"
  start_hook first STUB_BLOCK="$BATS_TEST_TMPDIR/block"
  first_pid=$last_pid
  wait_for grep -qs '^tree ' "$seen"
  start_hook second
  second_pid=$last_pid
  wait_for grep -q 'waiting for another pre-push hook' "$BATS_TEST_TMPDIR/second.out"
  [ "$(grep -c '^tree ' "$seen")" -eq 1 ]
  echo go >"$BATS_TEST_TMPDIR/block"
  wait "$first_pid"
  wait "$second_pid"
  [ "$(grep -c '^tree ' "$seen")" -eq 2 ]
  [ "$(grep -c 'waiting for another pre-push hook' "$BATS_TEST_TMPDIR/second.out")" -eq 1 ]
}

@test "a hook started by a push that holds autark8s-pre-push.lock around git push runs" {
  needs_flock
  # As `flock -o /tmp/autark8s-pre-push.lock git push` does: the lock is held, its descriptor closed for git.
  exec {wrapper}<>"$BATS_TEST_TMPDIR/autark8s-pre-push.lock"
  flock -n "$wrapper"
  start_hook hook {wrapper}<&-
  hook_pid=$last_pid
  wait_for bash -c '! kill -0 "$1" 2>/dev/null' _ "$hook_pid" || {
    kill "$hook_pid"
    echo "the hook waited for the push's own lock"
    return 1
  }
  wait "$hook_pid"
  grep -qs '^tree ' "$seen"
}

@test "a killed hook leaves the lock free, also while the checks it started run on" {
  needs_flock
  mkfifo "$BATS_TEST_TMPDIR/block"
  start_hook first STUB_BLOCK="$BATS_TEST_TMPDIR/block"
  first_pid=$last_pid
  wait_for grep -qs '^tree ' "$seen"
  exec {probe}<"$lock"
  run flock -n "$probe"
  [ "$status" -ne 0 ]
  kill -KILL "$first_pid"
  wait "$first_pid" || true
  flock -n "$probe"
  echo go >"$BATS_TEST_TMPDIR/block"
}

@test "autark8s.prePush off skips the hook with one line and exit 0" {
  git -C "$co" config autark8s.prePush off
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$output" = "pre-push: skipped: autark8s.prePush is off in the local git config; CI checks the pull request" ]
  [ ! -e "$seen" ]
}

@test "autark8s.prePush on, or unset, runs the hook" {
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^tree ' "$seen")" -eq 1 ]
  git -C "$co" config autark8s.prePush on
  run push "$head" "$zero"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^tree ' "$seen")" -eq 2 ]
}
