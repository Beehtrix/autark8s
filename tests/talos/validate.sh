#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Renders every cluster's machine configs (fixture-projects/forgejo/topology/clusters/*.yaml) from a
# throwaway secrets bundle, through the test-only root tofu/tests/render, and
# checks each cluster's configs:
#   - `talosctl validate --mode metal --strict` on every config;
#   - the secrets mapping, against talosctl's own bundle: the OS CA, the
#     Kubernetes CA and the secretbox key in the control-plane config are the
#     bundle's;
#   - the API server's authentication config, with kube-apiserver itself, run
#     offline in a container (podman or docker): talosctl doesn't compile CEL.
#     This runs for every config with a JWT authenticator, and skips with a note
#     when neither podman nor docker is installed.
# Then renders the first cluster once more with a test OIDC provider
# (https://issuer.example.com), so the authenticator is checked too.
# Nothing here touches a cluster or a real secret.
set -euo pipefail
root=$(cd "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd -P)
source "$root/autark8s-tools/lib/lib.sh"

work=$(mktemp -d)
cid=""
# kill first: podman's `rm -f` waits 10s for kube-apiserver to stop on SIGTERM.
remove_container() {
  [[ -n $cid ]] || return 0
  "$runtime" kill "$cid" >/dev/null 2>&1 || true
  "$runtime" rm -f "$cid" >/dev/null 2>&1 || true
  cid=""
}
trap 'remove_container; rm -rf -- "$work"' EXIT
render=$root/tofu/tests/render
# kube-apiserver compiles its authentication config at start. It passes once
# the OIDC authenticator is built from it, which then fails to reach the issuer
# offline. It dials etcd before compiling, so the dial proves nothing.
apiserver_image=registry.k8s.io/kube-apiserver:v1.37.4@sha256:f5047cb8d8f62ba5839d6bdff81857c87674f456f32137c98d7e76265b3ed62f
runtime=$(command -v podman || command -v docker) || runtime=""

if ! tofu -chdir="$render" init -backend=false -input=false -no-color >"$work/tofu.log" 2>&1; then
  cat "$work/tofu.log" >&2
  die "FAIL: tofu init in ${render#"$root"/}"
fi

# same <description> <rendered value> <bundle value>
same() {
  [[ -n $2 && $2 == "$3" ]] || die "FAIL: $1 differs from the bundle"
  echo "matches bundle: $1"
}

# authn_compiles <name> <control-plane config> <bundle> <work dir>
authn_compiles() {
  local c=$1 cp=$2 b=$3 dir=$4 log="" verdict=""
  if [[ -z $runtime ]]; then
    echo "skipped: kube-apiserver check of $c's authentication config, as neither podman nor docker is installed"
    return 0
  fi
  yq 'select(.kind == "KubeAuthenticationConfig") | .configuration |
    {"apiVersion": "apiserver.config.k8s.io/v1", "kind": "AuthenticationConfiguration"} * .' "$cp" >"$dir/authn.yaml"
  # --decode: GNU and every macOS base64 take it; older macOS has no -d.
  yq '.certs.k8sserviceaccount.key' "$b" | base64 --decode >"$dir/sa.key"
  # Files go in with `cp`, not a bind mount: CI's Docker daemon runs in another
  # container and can't see this one's files.
  cid=$("$runtime" create --network none "$apiserver_image" kube-apiserver \
    --advertise-address=127.0.0.1 --authorization-mode=RBAC --authentication-config=/authn.yaml \
    --etcd-servers=http://127.0.0.1:1 --service-account-issuer=https://validate.invalid \
    --service-account-key-file=/sa.key --service-account-signing-key-file=/sa.key)
  "$runtime" cp "$dir/authn.yaml" "$cid:/authn.yaml"
  "$runtime" cp "$dir/sa.key" "$cid:/sa.key"
  "$runtime" start "$cid" >/dev/null
  for _ in $(seq 60); do
    log=$("$runtime" logs "$cid" 2>&1)
    if grep -q 'invalid authentication configuration' <<<"$log"; then
      verdict=rejected
    elif grep -q 'oidc authenticator: initializing plugin' <<<"$log"; then
      verdict=accepted
    elif [[ $("$runtime" inspect -f '{{.State.Running}}' "$cid") != true ]]; then
      verdict=exited
    fi
    [[ -n $verdict ]] && break
    sleep 1
  done
  remove_container
  case $verdict in
    accepted) echo "kube-apiserver accepts the authentication config of $c" ;;
    rejected)
      grep -A3 'invalid authentication configuration' <<<"$log" >&2
      die "FAIL: kube-apiserver rejects the authentication config of $c"
      ;;
    *)
      tail -20 <<<"$log" >&2
      die "FAIL: kube-apiserver never built the OIDC authenticator for $c (${verdict:-timed out})"
      ;;
  esac
}

# validate_cluster <cluster> [<name> <OIDC settings file>]: the name labels the
# output and the work folder; the file replaces talos/oidc.yaml.
validate_cluster() {
  local c=$1 name=${2:-$1} file=$root/fixture-projects/forgejo/topology/clusters/$1.yaml cp="" k8s_version contract
  local dir=$work/$name oidc=()
  [[ -z ${3:-} ]] || oidc=(-var "oidc_file=$3")
  mkdir -p "$dir"
  contract=$(yq '.talos_version' "$file" | grep -oE '^v[0-9]+\.[0-9]+') || die "FAIL: $c has no talos_version"
  talosctl gen secrets --talos-version "$contract" -o "$dir/secrets.yaml" >/dev/null
  if ! tofu -chdir="$render" apply -auto-approve -input=false -no-color -state="$dir/terraform.tfstate" \
    -var "cluster=$c" -var "bundle_file=$dir/secrets.yaml" -var "out_dir=$dir/configs" "${oidc[@]}" >"$dir/tofu.log" 2>&1; then
    cat "$dir/tofu.log" >&2
    die "FAIL: rendering the $name configs"
  fi

  local configs=("$dir"/configs/*.yaml)
  ((${#configs[@]} > 0)) || die "FAIL: no $name configs rendered"
  for f in "${configs[@]}"; do
    talosctl validate --mode metal --strict -c "$f" >/dev/null || die "FAIL: talosctl validate $name/${f##*/}"
    echo "valid: $name/${f##*/}"
    [[ $(yq 'select(.version == "v1alpha1") | .machine.type' "$f") == controlplane ]] && cp=${cp:-$f}
  done
  [[ -n $cp ]] || die "FAIL: no $name control-plane config"

  local b=$dir/secrets.yaml
  same "$name machine.ca.crt (OS CA)" \
    "$(yq 'select(.version == "v1alpha1") | .machine.ca.crt' "$cp")" "$(yq '.certs.os.crt' "$b")"
  same "$name KubeAPIServerCAConfig issuingCA (Kubernetes CA)" \
    "$(yq 'select(.kind == "KubeAPIServerCAConfig") | .issuingCA.cert' "$cp")" "$(yq '.certs.k8s.crt' "$b" | base64 --decode)"
  same "$name KubeEtcdEncryptionConfig secretbox key" \
    "$(yq 'select(.kind == "KubeEtcdEncryptionConfig") | .config.resources[0].providers[0].secretbox.keys[0].secret' "$cp")" \
    "$(yq '.secrets.secretboxencryptionsecret' "$b")"

  k8s_version=$(yq '.kubernetes_version' "$file")
  [[ $apiserver_image == *":$k8s_version@"* ]] \
    || die "FAIL: the $c cluster runs Kubernetes $k8s_version; bump apiserver_image in ${BASH_SOURCE[0]##*/}"
  if [[ $(yq 'select(.kind == "KubeAuthenticationConfig") | .configuration | has("jwt")' "$cp") == true ]]; then
    authn_compiles "$name" "$cp" "$b" "$dir"
  fi
  rendered=$((rendered + ${#configs[@]}))
}

shopt -s nullglob
clusters=()
for f in "$root"/fixture-projects/forgejo/topology/clusters/*.yaml; do
  clusters+=("$(basename "$f" .yaml)")
done
((${#clusters[@]} > 0)) || die "FAIL: no cluster files in fixture-projects/forgejo/topology/clusters/"
rendered=0
for c in "${clusters[@]}"; do
  validate_cluster "$c"
done
cat >"$work/oidc.yaml" <<'OIDC'
issuer_url: https://issuer.example.com
client_id: test-client
username_claim: email
required_claims:
  email_verified: true
  tid: test-directory
OIDC
validate_cluster "${clusters[0]}" "${clusters[0]}-oidc" "$work/oidc.yaml"
echo "PASS: ${#clusters[@]} clusters (${clusters[*]}) and ${clusters[0]} with a test OIDC provider, $rendered configs valid, secrets mapping matches talosctl"
