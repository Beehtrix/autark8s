#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for scripts/outdated, with a stub npx that writes a Renovate report,
# and records its arguments and Renovate's config, instead of running Renovate.

setup() {
  # A git hook exports these for the real repo; git init would then re-initialise it, not the fixture.
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  fx=$BATS_TEST_TMPDIR/repo
  mkdir -p "$fx" "$BATS_TEST_TMPDIR/bin"
  mkdir -p "$fx" && touch "$fx/autark8s.yaml" && export HOME=$BATS_TEST_TMPDIR && cd "$fx" || return
  echo '{"extends": ["config:recommended"], "packageRules": [{"matchPackageNames": ["own/**"], "enabled": false}]}' >"$fx/renovate.json"
  git -C "$fx" init -q
  git -C "$fx" remote add origin git@github.com:org/repo.git
  cat >"$BATS_TEST_TMPDIR/report.json" <<'JSON'
{"repositories": {"local": {"packageFiles": {
  "flux": [
    {"packageFile": "kubernetes/a/ocirepository.yaml", "deps": [
      {"depName": "chart-a", "currentValue": "1.0.0", "updates": [{"updateType": "minor", "newValue": "1.1.0"}, {"updateType": "major", "newValue": "2.0.0"}]},
      {"depName": "chart-current", "currentValue": "3.0.0", "updates": []},
      {"depName": "Deployment", "currentValue": "apps/v1", "datasource": "kubernetes-api", "updates": []},
      {"depName": "pinned/image", "currentDigest": "sha256:abc", "updates": []}
    ]}
  ],
  "regex": [
    {"packageFile": "topology/clusters/x.yaml", "deps": [{"depName": "siderolabs/talos", "currentValue": "v1.0.0", "updates": [{"updateType": "patch", "newValue": "v1.0.1"}]}]},
    {"packageFile": "topology/clusters/y.yaml", "deps": [{"depName": "siderolabs/talos", "currentValue": "v1.0.0", "updates": [{"updateType": "patch", "newValue": "v1.0.1"}]}]}
  ],
  "kubernetes": [
    {"packageFile": "kubernetes/b/deployment.yaml", "deps": [{"depName": "own/image", "skipReason": "invalid-value", "updates": [{"updateType": "major", "newValue": "9"}]}]}
  ]
}}}}
JSON
  # The stub records its arguments, config and token, copies the report to the
  # path in --report-path=, or fails when told to.
  cat >"$BATS_TEST_TMPDIR/bin/npx" <<SH
#!/usr/bin/env bash
[[ -z \${NPX_FAIL:-} ]] || { echo "renovate broke"; exit 1; }
printf '%s\\n' "\$@" >"$BATS_TEST_TMPDIR/args"
cp "\$RENOVATE_CONFIG_FILE" "$BATS_TEST_TMPDIR/config.json"
echo "\${RENOVATE_TOKEN:-}" >"$BATS_TEST_TMPDIR/token"
for a; do [[ \$a == --report-path=* ]] && cp "$BATS_TEST_TMPDIR/report.json" "\${a#--report-path=}"; done
exit 0
SH
  chmod +x "$BATS_TEST_TMPDIR/bin/npx"
  export GITHUB_COM_TOKEN=test
}

@test "outdated lists each pin with a newer version, once, with every file that pins it" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated"
  [ "$status" -eq 0 ]
  [ "${#lines[@]}" -eq 2 ]
  [[ ${lines[0]} =~ ^chart-a\ +1\.0\.0\ +minor\ 1\.1\.0,\ major\ 2\.0\.0\ +kubernetes/a/ocirepository\.yaml$ ]]
  [[ ${lines[1]} =~ ^siderolabs/talos\ +v1\.0\.0\ +patch\ v1\.0\.1\ +topology/clusters/x\.yaml\ topology/clusters/y\.yaml$ ]]
}

@test "outdated runs in a checkout that is not a project" {
  rm "$fx/autark8s.yaml"
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated"
  [ "$status" -eq 0 ] || {
    echo "$output"; return 1
  }
  [ "${#lines[@]}" -eq 2 ]
}

@test "outdated leaves out pins Renovate skips and pins that are current" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated"
  [ "$status" -eq 0 ]
  [[ $output != *own/image* ]]
  [[ $output != *chart-current* ]]
}

@test "outdated fails with Renovate's log when Renovate fails" {
  NPX_FAIL=1 PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated"
  [ "$status" -eq 1 ]
  [[ $output == *"renovate broke"* ]]
  [[ $output == *"renovate failed"* ]]
}

@test "outdated takes no arguments" {
  run "$repo/scripts/outdated" extra
  [ "$status" -eq 1 ]
  [[ $output == *"usage: scripts/outdated"* ]]
}

@test "outdated --open-prs runs Renovate on the GitHub repo with the token, for the named pins only" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --open-prs cilium loki
  [ "$status" -eq 0 ]
  grep -qx -- --platform=github "$BATS_TEST_TMPDIR/args"
  grep -qx org/repo "$BATS_TEST_TMPDIR/args"
  [ "$(cat "$BATS_TEST_TMPDIR/token")" = test ]
  # The named pins only, over the repo's own rules, which stay.
  [ "$(jq -c '.force.packageRules' "$BATS_TEST_TMPDIR/config.json")" = '[{"matchDepNames":["*"],"enabled":false},{"matchDepNames":["cilium","loki"],"enabled":true,"dependencyDashboardApproval":false}]' ]
  [ "$(jq -c '.packageRules' "$BATS_TEST_TMPDIR/config.json")" = '[{"matchPackageNames":["own/**"],"enabled":false}]' ]
  [ "$(jq -c '.force | [.dependencyDashboard, .prHourlyLimit, .prConcurrentLimit]' "$BATS_TEST_TMPDIR/config.json")" = '[false,0,0]' ]
}

@test "outdated --open-prs with no names opens PRs for every pin" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --open-prs
  [ "$status" -eq 0 ]
  [ "$(jq '.force.packageRules' "$BATS_TEST_TMPDIR/config.json")" = null ]
}

@test "outdated --scheduled runs Renovate on the GitHub repo with renovate.json as it stands" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --scheduled
  [ "$status" -eq 0 ]
  grep -qx -- --platform=github "$BATS_TEST_TMPDIR/args"
  grep -qx org/repo "$BATS_TEST_TMPDIR/args"
  [ "$(cat "$BATS_TEST_TMPDIR/token")" = test ]
  # Nothing is forced over the repo's config: the dashboard and the PR limits are renovate.json's.
  [ "$(jq '.force' "$BATS_TEST_TMPDIR/config.json")" = null ]
  [ "$(jq -c '.packageRules' "$BATS_TEST_TMPDIR/config.json")" = '[{"matchPackageNames":["own/**"],"enabled":false}]' ]
}

@test "outdated --scheduled takes no names" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --scheduled cilium
  [ "$status" -eq 1 ]
  [[ $output == *"usage: scripts/outdated"* ]]
  [ ! -e "$BATS_TEST_TMPDIR/args" ]
}

@test "outdated --open-prs refuses to run without a GitHub token" {
  printf '#!/usr/bin/env bash\nexit 1\n' >"$BATS_TEST_TMPDIR/bin/gh"
  chmod +x "$BATS_TEST_TMPDIR/bin/gh"
  GITHUB_COM_TOKEN='' PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --open-prs cilium
  [ "$status" -eq 1 ]
  [[ $output == *"needs a GitHub token"* ]]
  [ ! -e "$BATS_TEST_TMPDIR/args" ]
}

@test "outdated takes names only with --open-prs" {
  run "$repo/scripts/outdated" cilium
  [ "$status" -eq 1 ]
  [[ $output == *"usage: scripts/outdated"* ]]
}

@test "outdated --pins prints every pin with each file that pins it, sorted, with a digest where there is no version" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --pins
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf 'chart-a\t1.0.0\tkubernetes/a/ocirepository.yaml\nchart-current\t3.0.0\tkubernetes/a/ocirepository.yaml\npinned/image\tsha256:abc\tkubernetes/a/ocirepository.yaml\nsiderolabs/talos\tv1.0.0\ttopology/clusters/x.yaml\nsiderolabs/talos\tv1.0.0\ttopology/clusters/y.yaml')" ]
}

@test "outdated --pins runs Renovate on extraction only" {
  PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --pins
  [ "$status" -eq 0 ]
  grep -qx -- --dry-run=extract "$BATS_TEST_TMPDIR/args"
}

@test "outdated --pins takes no names" {
  run "$repo/scripts/outdated" --pins chart-a
  [ "$status" -eq 1 ]
  [[ $output == *usage:* ]]
}

@test "outdated --pins fails with Renovate's log when Renovate fails" {
  NPX_FAIL=1 PATH=$BATS_TEST_TMPDIR/bin:$PATH run "$repo/scripts/outdated" --pins
  [ "$status" -eq 1 ]
  [[ $output == *"renovate failed"* ]]
}
