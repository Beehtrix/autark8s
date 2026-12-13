#!/usr/bin/env bash
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Sourced by the host VM test after vm.sh and tree.sh: the VM gets a host's packages (autark8s-host and
# the policy's) as a tree of the run builds them, not as rpm.autark8s.org has them.
# The caller sets HOST_VM_STATE, and calls repo_serve and repo_build from its own shell, never from a subshell.
#   repo_serve             serves $HOST_VM_STATE/rpm over HTTP on a free port of the loopback, which the VM
#                          reaches at 10.0.2.2; the server ends when the calling script does, however it ends
#   repo_build <name>      builds the packages of $HOST_VM_STATE/tree-<name> (make -C selinux rpm), and makes
#                          rpm/<name> a repository of them, signed with the run's key (selinux/publish)
#   repo_use <name>        the server now gives that tree's packages, and prints the options that point a
#                          playbook at them (autark8s_repo_url and autark8s_repo_key); for a tree
#                          repo_build built nothing for, it prints nothing. Every tree's packages are at
#                          one address, as a host's repository stays where it is while its packages change
#   repo_point_host        on a VM whose repository file names the server of the run that installed it,
#                          which is gone: this run's server and key
#   repo_evidence          writes repo-evidence.log: the run's public key, each repository's signature, and
#                          what the VM holds of them with its clock, for a signature dnf refused on the VM
#   repo_stop              stops the server and forgets the key
# The key is made for the run in the build-tools image: an ed25519 signing subkey, as the real one is. Its
# secret part is only ever in this shell's memory; its public part is $HOST_VM_STATE/rpm-key.pub.
# gpg now and then writes a key or a signature that rpm and dnf on AlmaLinux refuse and gpg accepts. selinux/publish
# checks them with selinux/verify-repo; when it refuses, the key (if this call made it) and the signing are made again.
# Needs make, setpriv, and podman or docker (images/alma-build-tools/run).

repo_key=''
repo_pid=''

repo_serve() {
  local tool log=$HOST_VM_STATE/repo-server.log deadline=$((SECONDS + 20))
  for tool in make setpriv python3; do
    command -v "$tool" >/dev/null || vm_die "$tool is not installed"
  done
  command -v podman >/dev/null || command -v docker >/dev/null || vm_die "building a host's packages needs podman or docker"
  mkdir -p "$HOST_VM_STATE/rpm"
  # Port 0: the kernel picks a free one, so two runs never share one.
  setpriv --pdeathsig TERM python3 -I -u -m http.server 0 --bind 127.0.0.1 --directory "$HOST_VM_STATE/rpm" >"$log" 2>&1 &
  repo_pid=$!
  until REPO_PORT=$(sed -n 's/^Serving HTTP on 127\.0\.0\.1 port \([0-9]*\) .*/\1/p' "$log") && [[ -n $REPO_PORT ]]; do
    if ! kill -0 "$repo_pid" 2>/dev/null || ((SECONDS >= deadline)); then
      vm_die "the packages' HTTP server did not start ($log)"
    fi
    sleep 0.2
  done
}

# repo_make_key <tree>: sets repo_key and writes rpm-key.pub, with the gpg of that tree's build-tools image.
repo_make_key() {
  local keys
  # shellcheck disable=SC2016
  keys=$("$1/images/alma-build-tools/run" bash -c '
    set -euo pipefail
    GNUPGHOME=$(mktemp -d)
    export GNUPGHOME
    gpg --batch --quiet --passphrase "" --quick-generate-key "autark8s host VM test" ed25519 cert never
    primary=$(gpg --list-keys --with-colons | awk -F: "\$1 == \"fpr\" { print \$10; exit }")
    gpg --batch --quiet --passphrase "" --quick-add-key "$primary" ed25519 sign never
    gpg --armor --export
    gpg --armor --export-secret-subkeys
  ' 2>"$HOST_VM_STATE/repo-key.log") || vm_die "can't make the run's signing key ($HOST_VM_STATE/repo-key.log)"
  sed -n '/BEGIN PGP PUBLIC KEY BLOCK/,/END PGP PUBLIC KEY BLOCK/p' <<<"$keys" >"$HOST_VM_STATE/rpm-key.pub"
  repo_key=$(sed -n '/BEGIN PGP PRIVATE KEY BLOCK/,/END PGP PRIVATE KEY BLOCK/p' <<<"$keys")
  [[ -s $HOST_VM_STATE/rpm-key.pub && -n $repo_key ]] || vm_die "the build-tools image made no signing key ($HOST_VM_STATE/repo-key.log)"
}

repo_build() {
  local name=$1 tree=$HOST_VM_STATE/tree-$1 target=$HOST_VM_STATE/rpm/$1 log=$HOST_VM_STATE/repo-$1.log attempt=$HOST_VM_STATE/repo-$1.attempt made=''
  vm_say "building a host's packages from the tree $name, signed with a key made for this run"
  [[ -n $repo_key ]] || made=1
  if ! make -C "$tree/selinux" rpm DIST=alma >"$log" 2>&1; then
    tail -n 40 "$log" >&2
    vm_die "can't build the packages of the tree $name ($log)"
  fi
  mkdir -p "$tree/selinux/build"
  for _ in 1 2 3 4 5; do
    [[ -n $repo_key ]] || repo_make_key "$tree"
    cp "$HOST_VM_STATE/rpm-key.pub" "$tree/selinux/build/run-key.pub"
    rm -rf "$target" "$tree/selinux/build/publish"
    mkdir -p "$target"
    if (cd "$tree" && RPM_SIGNING_KEY=$repo_key PUBLISH_KEY=selinux/build/run-key.pub PUBLISH_TARGET=$target selinux/publish alma) >"$attempt" 2>&1; then
      cat "$attempt" >>"$log"
      compgen -G "$target/almalinux/*/x86_64/repodata/repomd.xml.asc" >/dev/null \
        || vm_die "the tree $name made no signed repository ($log)"
      # publish also writes the run's key and a repository file that names rpm.autark8s.org; nothing here reads them.
      rm -f "$target/RPM-GPG-KEY-autark8s" "$target/almalinux/autark8s.repo"
      return 0
    fi
    cat "$attempt" >>"$log"
    if ! grep -q '^verify-repo: ' "$attempt"; then
      tail -n 40 "$log" >&2
      vm_die "can't sign the packages of the tree $name ($log)"
    fi
    if grep -q '^verify-repo: .*: rpm refuses the key' "$attempt" && [[ -n $made ]]; then
      vm_say "rpm refuses the key gpg made: making another"
      repo_key=''
    else
      vm_say "rpm or dnf refuses a signature gpg made for the tree $name: signing again"
    fi
  done
  tail -n 40 "$log" >&2
  vm_die "rpm or dnf refused the signed packages of the tree $name five times in a row ($log)"
}

repo_use() {
  [[ -d $HOST_VM_STATE/rpm/$1 ]] || return 0
  ln -sfn "$1" "$HOST_VM_STATE/rpm/now"
  printf '%s\n' -e "autark8s_repo_url=http://10.0.2.2:$REPO_PORT/now" -e "autark8s_repo_key=$HOST_VM_STATE/rpm-key.pub"
}

repo_point_host() {
  local script
  # shellcheck disable=SC2016
  script=$(
    cat <<'HOST'
set -euo pipefail
file=/etc/yum.repos.d/autark8s.repo
grep -q '^baseurl=http://10\.0\.2\.2:' "$file" 2>/dev/null || exit 0
sed -i "s|^baseurl=http://10\.0\.2\.2:[0-9]*/[^/]*/|baseurl=$1/|" "$file"
base64 -d <<<"$2" >/etc/pki/rpm-gpg/RPM-GPG-KEY-autark8s
HOST
  )
  # The script goes as an argument, not on stdin, where a command it runs would read the rest of it.
  vm_ssh "bash -c $(printf '%q' "$script") point-host http://10.0.2.2:$REPO_PORT/now $(base64 -w0 <"$HOST_VM_STATE/rpm-key.pub")" </dev/null \
    || vm_die "can't point the host at this run's packages"
}

repo_evidence() {
  local log=$HOST_VM_STATE/repo-evidence.log repomd
  [[ -s $HOST_VM_STATE/rpm-key.pub ]] || return 0
  {
    echo "# this machine's clock: $(date -u +%FT%T.%NZ)"
    echo "# the run's public key (rpm-key.pub), sha256 $(sha256sum <"$HOST_VM_STATE/rpm-key.pub" | cut -d' ' -f1)"
    cat "$HOST_VM_STATE/rpm-key.pub"
    for repomd in "$HOST_VM_STATE"/rpm/*/almalinux/*/x86_64/repodata/repomd.xml; do
      [[ -f $repomd.asc && ! -L ${repomd%/almalinux/*} ]] || continue
      echo "# ${repomd#"$HOST_VM_STATE"/}, sha256 $(sha256sum <"$repomd" | cut -d' ' -f1), and its signature"
      cat "$repomd.asc"
    done
    echo "# rpm/now is $(readlink "$HOST_VM_STATE/rpm/now" 2>/dev/null || echo unset)"
    echo "# the VM"
    # shellcheck disable=SC2016
    vm_ssh 'date -u +"clock: %FT%T.%NZ"
      chronyc tracking 2>&1 | head -n 8
      journalctl --no-pager -o short-iso-precise -u chronyd 2>&1 | tail -n 12
      cat /etc/yum.repos.d/autark8s.repo
      sha256sum /etc/pki/rpm-gpg/RPM-GPG-KEY-autark8s
      for key in /var/cache/dnf/autark8s-*/pubring/*; do
        [ -f "$key" ] || continue
        echo "$key, base64:"; base64 "$key"
      done' 2>&1 || echo "the VM did not answer"
  } >"$log" 2>&1 || true
}

repo_stop() {
  local pid=$repo_pid
  repo_key='' repo_pid=''
  [[ -n $pid ]] || return 0
  [[ $(tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null) == *"http.server 0 --bind 127.0.0.1 --directory ${HOST_VM_STATE:-}/rpm"* ]] || return 0
  kill "$pid" 2>/dev/null || true
}
