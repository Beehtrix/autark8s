# The install playbook refuses, or the install fails

`autark8s-ansible install <host>` is the dry run: it reads the server, prints the plan with every refusal, warning and line of information, and changes nothing. Start there.

## Healthy

- The dry run's plan has an empty `refusals` list, a `warnings` list that is empty unless VMs run on the server, `targets` that are the host file's system drives (one, or each drive of the system array, in the host file's order), and a `kickstart` whose `%pre` names those drives in `system_drives` and every other drive of the host in `other_drives`.
- The real run jumps into the installer, waits for the install, lets the installer reboot, and ends with "`<host>` is installed" and the next commands.
- The installed host has, on each system drive, an EFI partition (UEFI) or a BIOS boot partition (BIOS), then `/boot` and the root's partition. On a mirror these are RAID 1 arrays named `<host>:esp` (UEFI only), `<host>:boot` and `<host>:root`. An encrypted root is one LUKS2 volume under the volume group `system`.

## A refusal

The play lists every reason at once, and has changed nothing. Nothing overrides a refusal, `--yes` included. With several hosts named, a refused host leaves the others to be installed.

| The play says                                                                                                                        | Look at                                                                                                                                                                                                                                                                                                                                                                 |
| ------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| "No host is named"                                                                                                                   | Bare `ansible-playbook` was run with no `--limit`. `autark8s-ansible install <host>...` names the hosts                                                                                                                                                                                                                                                                 |
| `G2 running system`: "the kernel has kexec switched off", "loads no other kernel" or "has no kexec"                                  | `sysctl kernel.kexec_load_disabled kernel.kexec_load_limit_reboot` on the server. Neither can be set back while the system runs: boot the server again, or boot its rescue system; at Hetzner, `autark8s-robot host rescue <host> --reset --confirm <host>`                                                                                                             |
| `G2 running system`: "`<tool>` isn't on the server"                                                                                  | The running system lacks `kexec`, `curl`, `cpio`, `sha256sum` or `ssh-keygen`, and has no `apt-get` or `dnf` to install it with. Install it there, or boot another system                                                                                                                                                                                               |
| `G3 hardware`: a drive "isn't on the server", or a disk "isn't in the host file's hardware.drives"                                   | `ls -l /dev/disk/by-id/` on the server against `hardware.drives` in the host file. Every drive of the server is listed, and nothing else. A replaced drive has a new id. A disk that is the medium the running system booted from, such as a USB stick or virtual media, doesn't belong in the host file: boot the server from the network or its rescue system instead |
| `G3 hardware`: no NIC, or several, "have the permanent MAC", or the NIC "doesn't hold the host's address"                            | `ip -br link` and `ip -br addr` on the server against `hardware.uplink.mac` and `address` in the host file                                                                                                                                                                                                                                                              |
| `G3 hardware`: "no default route goes through ..." or "names no resolver the installer could reach"                                  | `ip route` and `/etc/resolv.conf` on the server. The installer gets the address and gateway the running system has, and its resolvers; where those are only its loopback, such as `127.0.0.53`, it gets the host's own from the project. This message means neither is there: set `install_nameservers`                                                                 |
| `G4 target`: "the system drive `<id>` isn't on the server", "isn't in hardware.drives" or "not a whole disk"                         | `storage.system.on` is one of `hardware.drives`, or an array of them                                                                                                                                                                                                                                                                                                    |
| `G4 target`: "the system array `<name>` lists the drive `<id>` twice", or "has `<n>` drive(s); a mirror needs two or more"           | `storage.arrays.<name>.drives` in the host file: each system drive once, and at least two of them                                                                                                                                                                                                                                                                       |
| `G4 target`: "the system drive `<id>` holds ... MiB, and its partitions need ... MiB"                                                | `boot_gib` and `root_gib` in `storage.system` against the smallest system drive                                                                                                                                                                                                                                                                                         |
| `G4 target`: "luks_passphrase ..."                                                                                                   | `luks_passphrase` is one line of at least 20 characters                                                                                                                                                                                                                                                                                                                 |
| `G4 target`: "the root is encrypted and luks_passphrase isn't set", although `ansible/inventory/host_vars/<host>.sops.yaml` holds it | `ls ansible/collections/`: a fresh worktree or checkout has no collections, so the sops vars plugin doesn't load and no `*.sops.yaml` host variable is read. `mise run ansible-deps` installs them                                                                                                                                                                      |
| "observation `<name>` isn't in its format", "failed with exit code", "printed nothing" or "is missing"                               | The refusal names the command. Run it by hand over SSH and read its error; a tool the running system lacks, such as `lsblk` or `wipefs`, shows here                                                                                                                                                                                                                     |

## The server answers with another host key

"`<host>` (`<ip>`) answered with a host key other than the one `<file>` holds for `<ip>`. Nothing was sent to it.": the run stopped for that host before it read the server.

- The server runs a rescue system or a network boot: its key is its own. Run the install again with `-- -e install_accept_new_host_key=true`.
- The server should be running its installed system: its key changed, or something else answers in its place. Find out which before you install it, from the server's console or the provider. Don't remove its line from `known_hosts` to get the run through.

## A halt for a warning

"`<n>` VMs run on the server ...: the install ends them. Nothing was changed.": the real run stops for that host before any change. `virsh list` on the server shows the VMs, or `qm list` on Proxmox. Only QEMU's VMs are seen: no warning does not mean no VM of another hypervisor. Run the same command again with `--yes` to install all the same; the dry run shows the warning without halting.

## The jump fails

No drive of the server was erased, and the play removed the kickstart from the server's memory. Packages the plan named may have been added to the running system; on an installed system they are on its drives. Likely causes, none seen on a real server:

- **"The jump was not prepared":** the message carries the failed step's error. "`apt-get` could not install `<packages>`", or the same with `dnf`: the running system lacks a tool the plan named, and its package sources did not answer or do not have the package; install the tool there by hand. The server could not download the installer's kernel or initrd from `install_tree` (`curl -sI <install_tree>/.treeinfo` on the server), a download didn't match the tree's checksum, or `kexec` refused to load the installer: `cat /proc/sys/kernel/kexec_load_disabled` prints `1` on a system that disables it.
- **"The server did not jump: the connection ended, but its old system still answers", or "kexec did not start the installer (exit code `<n>`)":** the installer was loaded and not started. `dmesg | tail` on the server.
- **"The connection was refused before the server ran the jump (exit code 255), and its old system still answers":** nothing reached `kexec`, and the old system answered the check, so it did not jump. A rate limit (`PerSourcePenalties`, `MaxStartups`) or the network between you and the server is the usual cause: wait a minute, then run the play again.
- **"this play cannot tell whether the server jumped":** the connection ended without the marker, and the old system did not answer either, so the play stops rather than guess. Look at the server: its console, or `dmesg | tail` once it answers. If it is still its old system, `rm -rf /run/autark8s-install` there: the play tried this, and the message says if it could not.
- **"The kickstart could not be removed from `<address>`":** the play could not reach the server to remove it, because the same refusal it just saw covers this connection too. Run `rm -rf /run/autark8s-install` on the server once it answers; until then the kickstart, without the passphrase, is in its memory.
- **"the installer's SSH server did not answer in 600 seconds":** the server jumped and the installer didn't come up on the network. Look at the server's console. The installer takes its address from the kernel arguments the plan shows as `installer_arguments`; a wrong gateway, or a NIC the installer's kernel has no driver for, shows there.

## The install fails

The play prints the installer's last lines, and the server stays in the installer. Every drive of the host may already be erased.

**Logging in to the installer:** it takes the admins' keys. Its host key was made for that run and is in no file of yours, so check nothing against it: `ssh -o UserKnownHostsFile=/dev/null -o StrictHostKeyChecking=no root@<ip>`, and enter no secret there. The logs are `/tmp/anaconda.log`, `/tmp/packaging.log` and `/tmp/ks-script-*.log`.

Causes seen, in a test VM:

- **"The installer will now terminate" at the end of `anaconda.log`:** the installer could not read the kickstart, and no script of it ran after `%pre`. The lines above it name the command.

Likely causes:

- **A `%post` script failed:** "The install failed", and `/mnt/sysroot/tmp/autark8s-post.log` in the installer has the script's output.
- **`dnf` fails in that log:** the new system installs `epel-release` and `autark8s-host` there, and `dracut-sshd` on a host with an encrypted root. It names the package it can't find, the repository it can't reach among `rpm.autark8s.org` and AlmaLinux's and EPEL's mirrors, or the signature it refuses. Once the server reaches them, install again.
- **"The install ended and the installer no longer answers":** the installer went away before the play could read it. The lines shown are the last ones the play streamed from the installer's logs while it ran.
- **"The installer stopped answering before the new system's host key was read":** the same, a step later. The play tries each read of the installer again for a minute (`install_read_wait`) before it gives up, and the server was not told to reboot.
- **"install: the drive `<id>` isn't on the server", or "the drives `<id>` and `<id>` are both ...":** the installer's kernel sees the drives differently from the system the play observed. No drive was changed. `ls -l /dev/disk/by-id/` in the installer shows its names.
- **`mdadm` or `wipefs` fails in `ks-script-*.log`:** an array or a volume of an earlier install still holds a drive. `cat /proc/mdstat` and `lsblk` in the installer show which.
- **A package or the repository can't be read:** the installer can't reach `install_tree`, or the tree changed during the install. Run the install again.
- **"The install had not ended after ... seconds":** the installer is still working or hangs. Its console and `/tmp/anaconda.log` show where.

Running the install again is safe once the cause is fixed. A server that stays in the installer, or answers nothing, starts again from its rescue system.

## After the install

Likely causes, none seen on a real server:

- **"The installer holds no ed25519 host key for the new system":** the install ended, and the new system has no `/etc/ssh/ssh_host_ed25519_key.pub` the play can read. The play did not let the installer reboot; `ls /mnt/sysroot/etc/ssh/` in the installer.
- **The installed system doesn't answer in time:** the play read the new system's key from the installer and accepts no other. Look at the server's console: a boot that stops before the network is up, or a firmware that started something else. On UEFI the install keeps the boot order it found, with the new system in the old system's place, so a server that boots from the network first still does.
- **The play was stopped on your machine after the jump:** the installer finishes and reboots by itself ten minutes later. No file of yours has the new host's key: install again.
