# shellcheck shell=sh
# This Source Code Form is subject to the terms of the Mozilla Public
# License, v. 2.0. If a copy of the MPL was not distributed with this
# file, You can obtain one at https://mozilla.org/MPL/2.0/.

# Prints a server's hardware in sections that each start with `== <name>`; run on the server as `sh -s` over SSH.
echo '== meminfo'
cat /proc/meminfo
echo '== cpus'
lscpu -p=CPU,CORE
echo '== drives'
lsblk -dbJ -e 1,7,11 -o NAME,SIZE,ROTA,MODEL,TYPE,TRAN
echo '== by-id'
for l in /dev/disk/by-id/*; do
  case ${l##*/} in *-part* | dm-* | md-* | lvm-* | nvme-eui.* | nvme-nvme.* | *_[0-9]) continue ;; esac
  printf '%s %s\n' "${l##*/}" "$(basename "$(readlink -f "$l")")"
done
echo '== route'
ip -j route show default
echo '== links'
ip -j link show
