# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Installs and removes the network daemon for a live proof, as dev-platform/README.md says. Sourced by a run script
# that sets `module` (the dev-platform folder) and `state` (its files, where `autark8s-dev-netd` is built).
# shellcheck shell=bash

group=autark8s-dev
# shellcheck disable=SC2034 # read by the scripts that source this file
socket=/run/autark8s-dev/net.sock
binary=/usr/local/bin/autark8s-dev-netd
units=/etc/systemd/system
wildcard=a8s+
# shellcheck disable=SC2034 # read by the scripts that source this file
made_group=false joined_group=false installed=false
# Whether installing binds the daemon's interfaces to firewalld's zone; a run that makes no network sets it to false.
bind_zone=${bind_zone:-true}
# What installing added to firewalld's zone trusted: at runtime, and permanently. A file in `marks` records each before
# it is added, so a run cut off after it, or one that leaves the daemon installed, does not pass it to the next run as
# something that was there before.
# shellcheck disable=SC2034 # read by the scripts that source this file
bound_runtime=false bound_permanent=false
# shellcheck disable=SC2154 # set by the script that sources this file
marks=$module/../.cache/netd-install

# in_group [user]: whether this session, or a user's next one, has the group.
in_group() {
  [[ " $(id -Gn "$@") " == *" $group "* ]]
}

# as_member <command...>: runs a command as this user with the group, which a session older than the group lacks.
as_member() {
  if in_group; then
    "$@"
  else
    sudo -u "$USER" -- "$@"
  fi
}

# sudo_fresh: asks for sudo once, and keeps it fresh while the run lasts so that the cleanup does not ask again.
# `sudo -v` would ask for a password wherever any sudoers rule needs one, even beside NOPASSWD: ALL.
sudo_fresh() {
  sudo true || return 1
  (
    # The live proofs' lock is not this loop's to hold.
    [[ -z ${live_lock_fd:-} ]] || exec {live_lock_fd}<&-
    while kill -0 $$ 2>/dev/null && sudo -n true 2>/dev/null; do sleep 50; done
  ) </dev/null >/dev/null 2>&1 &
  sudo_keeper=$!
}

# sudo_fresh_stop: stops keeping sudo fresh.
sudo_fresh_stop() {
  if [[ -n ${sudo_keeper:-} ]]; then kill "$sudo_keeper" 2>/dev/null; fi
}

# refuse_installed: ends the run when a daemon is already installed, which the run would replace and remove.
refuse_installed() {
  local file
  for file in "$binary" "$units/autark8s-dev-netd.socket" "$units/autark8s-dev-netd.service"; do
    [[ ! -e $file ]] || die "a daemon is already installed ($file): this run would install its own build over it and remove it at the end. Remove it as dev-platform/README.md says, or pass --replace"
  done
}

# scope_args <scope>: firewall-cmd's arguments for the zone trusted, at runtime or permanently.
scope_args() {
  if [[ $1 == permanent ]]; then echo "--permanent --zone=trusted"; else echo "--zone=trusted"; fi
}

# bind_interfaces: puts the daemon's interfaces in firewalld's zone trusted at runtime and permanently, where firewalld
# runs, and says what was there already, which it leaves.
bind_interfaces() {
  local scope args status
  sudo firewall-cmd --state >/dev/null 2>&1
  status=$?
  if ((status == 252)); then
    echo "firewalld does not run: the daemon's interfaces are put in no zone"
    return
  fi
  ((status == 0)) || return 1
  mkdir -p "$marks" || return 1
  for scope in runtime permanent; do
    read -ra args <<<"$(scope_args "$scope")"
    if [[ -e $marks/$scope ]]; then
      echo "an earlier run added $wildcard to firewalld's zone trusted ($scope): this run removes it"
    elif sudo firewall-cmd "${args[@]}" --query-interface="$wildcard" >/dev/null; then
      echo "firewalld's zone trusted already held $wildcard ($scope): left as it is"
      continue
    else
      : >"$marks/$scope" || return 1
    fi
    printf -v "bound_$scope" true
    sudo firewall-cmd "${args[@]}" --query-interface="$wildcard" >/dev/null \
      || sudo firewall-cmd "${args[@]}" --add-interface="$wildcard" >/dev/null || return 1
  done
}

# unbind_interfaces: takes out of firewalld's zone trusted what installing added.
unbind_interfaces() {
  local scope args ok=true
  for scope in runtime permanent; do
    [[ -e $marks/$scope ]] || continue
    read -ra args <<<"$(scope_args "$scope")"
    if { ! sudo firewall-cmd "${args[@]}" --query-interface="$wildcard" >/dev/null \
      || sudo firewall-cmd "${args[@]}" --remove-interface="$wildcard" >/dev/null; } && rm "$marks/$scope"; then
      printf -v "bound_$scope" false
    else
      ok=false
    fi
  done
  $ok
}

# binding_left: what installing added to firewalld's zone that is still there, each with the command that removes it.
binding_left() {
  local scope
  for scope in runtime permanent; do
    if [[ -e $marks/$scope ]]; then
      echo "$wildcard in firewalld's zone trusted ($scope): sudo firewall-cmd $(scope_args "$scope") --remove-interface=$wildcard && rm $marks/$scope"
    fi
  done
}

# shellcheck disable=SC2034,SC2154 # shares its state with the script that sources this file
install_daemon() {
  if ! getent group "$group" >/dev/null; then
    sudo groupadd --system "$group" || return 1
    made_group=true
  fi
  if ! in_group "$USER"; then
    sudo usermod -aG "$group" "$USER" || return 1
    joined_group=true
  fi
  installed=true
  if $bind_zone; then bind_interfaces || return 1; fi
  sudo systemctl reset-failed autark8s-dev-netd.socket autark8s-dev-netd.service 2>/dev/null
  sudo install -m 0755 "$state/autark8s-dev-netd" "$binary" || return 1
  if command -v restorecon >/dev/null; then sudo restorecon "$binary"; fi
  sudo install -m 0644 "$module/systemd/autark8s-dev-netd.socket" "$module/systemd/autark8s-dev-netd.service" "$units/" || return 1
  sudo systemctl daemon-reload || return 1
  sudo systemctl enable --now autark8s-dev-netd.socket
}

# remove_daemon: removes the network daemon, and every root it put in the system trust store; it fails when a step did.
remove_daemon() {
  local ok=true
  sudo systemctl disable --now autark8s-dev-netd.socket || ok=false
  if [[ -x $binary ]]; then sudo "$binary" --remove-roots || ok=false; fi
  sudo systemctl stop autark8s-dev-netd.service || ok=false
  sudo rm -f "$units/autark8s-dev-netd.socket" "$units/autark8s-dev-netd.service" "$binary" || ok=false
  sudo systemctl daemon-reload || ok=false
  sudo systemctl reset-failed autark8s-dev-netd.socket autark8s-dev-netd.service 2>/dev/null
  unbind_interfaces || ok=false
  $ok
}

# remove_group: undoes what this run did to the group.
remove_group() {
  if $joined_group; then sudo gpasswd -d "$USER" "$group" >/dev/null; fi
  if $made_group; then sudo groupdel "$group"; fi
}
