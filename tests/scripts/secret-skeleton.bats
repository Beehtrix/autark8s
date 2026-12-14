#!/usr/bin/env bats
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Tests for autark8s-secret-skeleton. Each test runs a copy of the script in a
# small tree with the repo's .sops.yaml, whose example keys can encrypt.

setup() {
  repo=$(cd "$BATS_TEST_DIRNAME/../.." && pwd -P)
  fx=$BATS_TEST_TMPDIR/fx
  mkdir -p "$fx"
  cp "$repo/fixture-projects/forgejo/.sops.yaml" "$fx/"
  touch "$fx/autark8s.yaml"
  mkdir -p "$fx/topology/clusters" && touch "$fx/topology/clusters/ci.yaml"
  export HOME=$BATS_TEST_TMPDIR
  cd "$fx"
}

@test "writes a Kubernetes Secret with empty values, readable metadata and SOPS's integrity check" {
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" --secret my-app/db kubernetes/ci/apps/my-app/db.sops.yaml user password
  [ "$status" -eq 0 ]
  [[ "$output" == *"sops edit kubernetes/ci/apps/my-app/db.sops.yaml"* ]]
  f=$fx/kubernetes/ci/apps/my-app/db.sops.yaml
  [ "$(yq '.kind + " " + .metadata.namespace + "/" + .metadata.name + " " + .type' "$f")" = "Secret my-app/db Opaque" ]
  [ "$(yq '.stringData | keys | join(",")' "$f")" = "user,password" ]
  [ "$(yq '.stringData.password' "$f")" = "" ]
  yq -e '.sops.mac' "$f"
}

@test "--type sets the Secret's type" {
  "$repo/autark8s-tools/bin/autark8s-secret-skeleton" --secret my-app/pull --type kubernetes.io/dockerconfigjson kubernetes/ci/apps/my-app/pull.sops.yaml .dockerconfigjson
  f=$fx/kubernetes/ci/apps/my-app/pull.sops.yaml
  [ "$(yq '.type' "$f")" = "kubernetes.io/dockerconfigjson" ]
  [ "$(yq '.stringData | keys | .[0]' "$f")" = ".dockerconfigjson" ]
}

@test "outside kubernetes/ the keys sit at the top level" {
  "$repo/autark8s-tools/bin/autark8s-secret-skeleton" tofu/clusters/ci/dns.sops.yaml access_key secret_key
  [ "$(yq 'keys | join(",")' "$fx/tofu/clusters/ci/dns.sops.yaml")" = "access_key,secret_key,sops" ]
}

@test "the sops-encrypted check fails on the file until its keys have values" {
  "$repo/autark8s-tools/bin/autark8s-secret-skeleton" --secret my-app/db kubernetes/ci/apps/my-app/db.sops.yaml password
  run "$repo/autark8s-tools/bin/autark8s-check" --root "$fx" --only sops-encrypted
  [ "$status" -eq 1 ]
  [[ "$output" == *"db.sops.yaml: stringData.password is empty: fill it in with sops edit kubernetes/ci/apps/my-app/db.sops.yaml"* ]]
}

@test "refuses a file that exists, and leaves it as it is" {
  mkdir -p "$fx/tofu/clusters/ci"
  echo kept >"$fx/tofu/clusters/ci/dns.sops.yaml"
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" tofu/clusters/ci/dns.sops.yaml access_key
  [ "$status" -eq 1 ]
  [[ "$output" == *"exists"* ]]
  [ "$(cat "$fx/tofu/clusters/ci/dns.sops.yaml")" = kept ]
}

@test "refuses a path under a base, where no cluster's key applies" {
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" --secret my-app/db kubernetes/apps/my-app/db.sops.yaml password
  [ "$status" -eq 1 ]
  [[ "$output" == *"no cluster's key applies"* ]]
}

@test "refuses a path no rule in .sops.yaml matches, and writes nothing" {
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" docs/x.sops.yaml password
  [ "$status" -eq 1 ]
  [[ "$output" == *"does a rule in .sops.yaml match"* ]]
  [ -z "$(find "$fx/docs" -type f)" ]
}

@test "under kubernetes/ it asks for --secret" {
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" kubernetes/ci/apps/my-app/db.sops.yaml password
  [ "$status" -eq 1 ]
  [[ "$output" == *"--secret NAMESPACE/NAME"* ]]
}

@test "autark8s-secret-skeleton --help prints its whole header" {
  run "$repo/autark8s-tools/bin/autark8s-secret-skeleton" --help
  [ "$status" -eq 0 ]
  [[ "${lines[0]}" == "Usage: autark8s-secret-skeleton"* ]]
  last=$(sed -n '5,/^[^#]/p' "$repo/autark8s-tools/bin/autark8s-secret-skeleton" | grep '^#' | tail -1 | sed 's/^# \{0,1\}//')
  [ "${lines[${#lines[@]} - 1]}" = "$last" ]
}
