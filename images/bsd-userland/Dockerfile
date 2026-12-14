# syntax=docker/dockerfile:1.29
# A BSD userland, to run the static checks and the script tests with BSD tools,
# as they run on macOS, and Chimera's bash 5. Chimera Linux's userland is
# FreeBSD's (chimerautils); its libc is musl.
# Built and run by images/bsd-userland/run (`mise run check-bsd`, and CI).

# Chimera publishes only `latest`; the digest pins it.
ARG CHIMERA=docker.io/chimeralinux/chimera:latest@sha256:b58ec2b8c80561ba8f41d8852463585d22299b38737ce36d7d926cabf9c94174

# --- glibc's loader and libc, for the two tools mise installs as glibc builds ---
# alloy and jv link glibc on every Linux platform; gcompat crashes Alloy.
# musl's loader never reads these folders.
FROM debian:trixie-20261123-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS glibc
# Chimera's /lib and /lib64 both lead to /usr/lib, where the loader goes.
RUN set -e; \
  multiarch="$(uname -m)-linux-gnu"; \
  mkdir -p "/out/usr/lib/$multiarch"; \
  for f in libc.so.6 libdl.so.2 libpthread.so.0; do cp -L "/usr/lib/$multiarch/$f" "/out/usr/lib/$multiarch/"; done; \
  find /usr/lib /usr/lib64 -maxdepth 1 -name 'ld-linux-*.so.*' -exec cp -L {} /out/usr/lib/ \; ; \
  ls /out/usr/lib/ld-linux-*

# --- mise, its musl build, by architecture ---
FROM scratch AS mise-amd64
ADD --checksum=sha256:439de81e1c603643c144cb74b81bf5655b5211086e9480470c236d341bf0f070 --chmod=755 \
  https://github.com/jdx/mise/releases/download/v2026.12.6/mise-v2026.12.6-linux-x64-musl /mise
FROM scratch AS mise-arm64
ADD --checksum=sha256:c237cae3e6b80e310c89783236d9855df75d07316962613f634e4781cc773658 --chmod=755 \
  https://github.com/jdx/mise/releases/download/v2026.12.6/mise-v2026.12.6-linux-arm64-musl /mise
ARG TARGETARCH
# A stage of this file, picked by architecture, not an image to tag.
# hadolint ignore=DL3006
FROM mise-${TARGETARCH} AS mise

# --- the image ---
FROM ${CHIMERA}
# findmnt (util-linux-mount): runtime_dir and the tests that need tmpfs.
# libarchive-progs: tar. curl: macOS ships it, and the auction watcher's test
# posts to its listener with it. gnupg: verify-release-tag and its tests.
RUN apk add --no-cache --no-interactive bash curl git gnupg libarchive-progs openssh util-linux-mount
COPY --from=glibc /out/ /
COPY --from=mise /mise /usr/local/bin/mise

# The tools of mise.toml, from mise.lock. Readable by any user, so the suite
# runs as the caller (images/bsd-userland/run); mise's cache and state, and
# HOME, are under /tmp. /etc/passwd is writable so the suite can name the
# caller's uid: ssh-keygen refuses a uid with no entry. `mise install --locked`
# (autark8s-doctor) rewrites the shims, so their folder is writable too. No node:
# its musl build needs GNU libstdc++, and only scripts/outdated runs it.
# Go's caches are under /tmp: the image build leaves HOME's .cache owned by root.
ENV MISE_DATA_DIR=/opt/mise \
    MISE_CACHE_DIR=/tmp/mise/cache \
    MISE_STATE_DIR=/tmp/mise/state \
    MISE_TRUSTED_CONFIG_PATHS=/opt/tools:/tmp/home/src \
    MISE_YES=1 \
    MISE_DISABLE_TOOLS=node \
    GOCACHE=/tmp/go/cache \
    GOMODCACHE=/tmp/go/mod \
    HOME=/tmp/home
WORKDIR /opt/tools
COPY mise.toml mise.lock ./
COPY autark8s-tools/mise.toml autark8s-tools/mise.toml
COPY .mise/ .mise/
# One layer, with no chmod -R after it: that would copy every file into a
# second layer.
RUN umask 022 \
  && MISE_CACHE_DIR=/var/tmp/mise-cache MISE_STATE_DIR=/var/tmp/mise-state mise install --locked \
  && MISE_CACHE_DIR=/var/tmp/mise-cache MISE_STATE_DIR=/var/tmp/mise-state mise cache clear \
  && mkdir -p /tmp/home /tmp/mise \
  && chmod 1777 /tmp/home /tmp/mise \
  && chmod 777 /opt/mise/shims \
  && chmod 666 /etc/passwd

COPY images/bsd-userland/suite.sh /usr/local/libexec/bsd-userland-suite
WORKDIR /tmp/home/src
ENTRYPOINT ["/usr/local/libexec/bsd-userland-suite"]
