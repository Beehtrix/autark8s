# Installing a host

Installs a server from its host file and sets it up to run VMs. It is a step of the runbooks that give a cluster its hosts, not a goal by itself.

- **Needs:** the host's host file with a `storage` block ([describe-a-host.md](describe-a-host.md)). The Ansible collections on your machine: `mise run ansible-deps`, once, and again after an update. For the bridges its clusters' VMs attach to: the clusters list the host, and a cluster on a vSwitch has the host on it ([put-a-cluster-on-a-vswitch.md](put-a-cluster-on-a-vswitch.md)).
- **Leaves:** a running host. AlmaLinux 10 with the root in the volume group `system`; every volume group the `storage` block declares; libvirt with its pools; a bridge for each cluster network, with no host address, and the daemon for the libvirt networks OpenTofu creates on it; the firewall. With an [encrypted root](../concepts/encrypted-root.md), everything but `/boot` is LUKS under one passphrase, and the root is unlocked over SSH at every boot.

Run every command from inside the project. `<host>` is the host's name and `<ip>` its main IPv4 address. Steps marked **(encrypted)** are only for a host with an encrypted root.

`autark8s host install`, `configure` and `reboot` show a dry run, of one host or several, then ask in a terminal whether to make the change. `--apply` makes it without asking, and arguments after `--` go to `ansible-playbook` ([hosts.md](../project/hosts.md)). What each playbook does, step by step, and where it can stop: [install](../reference/playbooks/install.md), [host](../reference/playbooks/host.md) (run by `configure`), [reboot](../reference/playbooks/reboot.md).

When a step fails or refuses, the pages in [docs/troubleshooting/](../troubleshooting/README.md) say what to look at.

## 1. A system to start from

The install starts from whatever Linux the server runs: the system installed on its drives, VMs and all, or one that runs from memory, as a provider's [rescue system](../concepts/rescue-system.md) or a network boot does. No drive is erased until the server has jumped into the installer. Before the jump the install changes one thing: it adds the packages the plan names to the running system, which is in memory on a rescue system and on the drives on an installed one.

**Needs:**

- Root over SSH with your key.
- `lsblk`, `findmnt`, `ip` and `wipefs`; the dry run says when one is missing. Without `pvs` it names no volume group on the drives it erases, and says so.
- `kexec`, `curl`, `cpio`, `sha256sum` and `ssh-keygen`: where one is missing and the system has `apt-get` or `dnf`, the install adds its package first, as `kexec-tools` in Hetzner's rescue system, and the dry run names the packages. A host autark8s installed has them all already.
- A kernel that allows [`kexec`](../concepts/kexec.md): the install refuses a system that has it switched off (`kernel.kexec_load_disabled`).
- No disks but the ones its host file lists: a system booted from a USB stick or from virtual media shows that medium as a disk, and the install refuses it.

How it behaves:

- The installer and the new system take the address and gateway the running system has on its uplink, as static settings: the network needs no DHCP. They ask the resolvers the running system's `/etc/resolv.conf` names, or the host's resolvers from the project ([topology.md](../project/topology.md)) where it names only its loopback, as systemd-resolved's `127.0.0.53`; `information` says so.
- A server that is stuck, or whose system the install refuses, starts from a rescue system, where the provider has one. Without one, see [the way back](../troubleshooting/host-boot-and-unlock.md#the-way-back).

To start from a rescue system instead:

<!-- tabs -->

**At Hetzner**

```sh
autark8s-robot host rescue <host> --reset --confirm <host>
```

It boots the rescue system with the admins' keys. `--confirm` is needed because the host has a host file: the reset stops whatever runs on it.

**Anywhere else**

Boot the provider's rescue system, or a Linux from the network, with your SSH key for root.

<!-- /tabs -->

The server's host key:

- When your `~/.ssh/known_hosts` holds a key for `<ip>` (`[<ip>]:<port>` when SSH listens on another port than 22), the install checks the server against it before it sends anything, and stops when the server answers with another key.
- It reads only that file and that name, not `/etc/ssh/ssh_known_hosts`, the files or the host names your `~/.ssh/config` sets, or `@cert-authority` lines: a key held only there is not checked.
- A rescue system or a network boot has a key of its own. Install from one with `-- -e install_accept_new_host_key=true` added to the command of step 2: the run then trusts the key the server first answers with, as it does for a server with no key in `known_hosts`.
- A host that may be compromised is installed from a rescue system: an install from its running system trusts that system, which prepares the jump into the installer and could keep the passphrase.

Your own SSH options:

- The install sets its own SSH options for every connection of its run, so that each is checked against the host key above. They replace `ansible_ssh_args` and `ansible_ssh_common_args` from your project's `ansible.cfg` or inventory. Your `~/.ssh/config` still applies, except for host keys.
- To add options, such as a jump host or a key, pass them as `install_ssh_args`, as JSON when they hold a space:

  ```sh
  autark8s host install <host> -- -e '{"install_ssh_args": "-o ProxyJump=admin@bastion.example.com"}'
  ```

A server whose only console is a serial port ([a screen or a serial port](../concepts/consoles.md)):

- The installer's kernel and the new system's get no `console=` argument, so a serial console shows nothing after GRUB, the passphrase prompt at boot included. The passphrase is still asked over SSH (step 3).
- To see them on the serial port, add the arguments to the command of step 2, with the port and speed of your server:

  ```sh
  autark8s host install <host> -- \
    -e 'install_installer_args=console=ttyS0,115200n8' \
    -e '{"install_system_args": "console=tty0 console=ttyS0,115200n8"}'
  ```

- `install_installer_args` is added to the installer's kernel line, for this install only. `install_system_args` is added to the new system's, which keeps it.
- A value with a space is passed as JSON, as `install_system_args` is above: in the `key=value` form, Ansible splits it at the space and keeps only the first argument.
- The last `console=` is where the kernel and the boot's prompts go; the others get the kernel's messages too.

## 2. The install

`ansible/ansible_collections/autark8s/host/playbooks/install.yml` jumps from that system into AlmaLinux's installer with `kexec`, and the installer installs the host from a kickstart, the file of answers to the installer's questions, which the play writes from the host file. **It erases every drive of the host:** the system drives for the new system, the others so no earlier install on them boots. A system on an array has every drive of the array as its target, as a RAID 1 mirror. It installs only a server that matches its host file. Several hosts can be named: each is judged and installed by itself, and one that is refused or fails leaves the others to finish.

1. The dry run reads the server and changes nothing:

   ```sh
   autark8s host install <host>
   ```

   It first names the host's LUKS passphrase file when the host has none: `would create ansible/inventory/host_vars/<host>.sops.yaml`. The real run makes it, encrypted to the admins' age keys, and never prints it. Then "Show the plan" prints the `targets` (every system drive: one, or each drive of the system array, in the order of the host file), everything `destroyed` on them, the `installer` it would download, and the `kickstart`, with the passphrase left out. What it found is in three lists:

   - `refusals`: why the install can't go on. It must be empty, and nothing overrides one.
   - `warnings`: VMs run on the server, and the install ends them. The real run installs over them. Only QEMU's VMs are seen, by their process's name (`qemu-system-*`, `qemu-kvm`, or `kvm` as on Proxmox); a VM of another hypervisor gives no warning.
   - `information`: what else the server holds, such as the other drives it erases, the system it runs from its drives and what is mounted.

2. The install: answer `y` after the dry run, or outside a terminal:

   ```sh
   autark8s host install <host> --apply
   ```

   - The server downloads the installer from `install_tree`, AlmaLinux's public mirror unless you set another, checks it against the tree's checksums, and jumps into it. Nothing on a drive has changed until then.
   - The new system then installs its packages itself, with `autark8s-host` from `rpm.autark8s.org` and what that requires from AlmaLinux's and EPEL's mirrors: the server must reach them during the install.
   - It takes about five minutes. The play follows the installer over SSH and prints nothing meanwhile; when the install fails it prints the installer's last lines, and the server stays in the installer.
   - Don't stop it with Ctrl-C after the jump: the installer carries on without the play and reboots into the new system by itself, and nothing has recorded the new host's SSH key. Install again in that case.
   - It ends by letting the installer reboot, checking that what answers has the key the installer made for the new system, and replacing the host's line in your `~/.ssh/known_hosts`. Its last task says what to run next.

## 3. The unlock (encrypted)

The install ends when the new system's initramfs asks for the passphrase over SSH ([an encrypted root, and its unlock](../concepts/encrypted-root.md)):

```sh
autark8s host unlock <host>
```

- It prints `<ip>: passphrase accepted`. For about a minute afterwards port 22 refuses connections, until the system's own SSH starts.
- After every reboot after the install, run it once. Nothing unlocks a host unattended.
- `autark8s host reboot <host>` reboots a host and runs the unlock for you.

## 4. The comparison

Compare the installed host with its host file, encrypted or not:

```sh
autark8s host pull <host>
```

It prints each line of the `hardware` block it changed. `memory_mib` changes by a few MiB when the new kernel counts the memory differently from the system the host file was read from; a changed drive means the host file named the wrong one. When the server's CPUs differ from `cpus.exclusive` and `cpus.shared`, it names the CPUs that differ and exits non-zero: move them into or out of the pools yourself. Commit the host file. At Hetzner, `autark8s-robot host verify <host>` compares without writing, and leaves `memory_mib` out.

## 5. The setup

```sh
autark8s host configure <host>
```

1. The dry run comes first and changes nothing. Its storage plan is complete on a new host: read `erases`, every action that loses data, and `actions`, what is erased, resized and created so the host matches the host file's `storage` block. `refusals` must be empty. After the storage plan, the dry run shows each role up to the first download or unit the run only pretends to install, says so, and goes on to the next role.

2. Answer `y`, or run it with `--apply`. It installs any package the host lacks, restricts SSH to the admins' keys, makes the drives match the `storage` block, sets up libvirt and its pools, a bridge for each cluster network that lists the host, the firewall, the API proxy when the host runs a control plane, the libvirt exporter, and Alloy, which sends the host's metrics and logs to the observability cluster. Alloy needs `alloy_ingest_password` in `ansible/inventory/group_vars/hosts.sops.yaml`, and sends to `observability.base_remote_url` of `autark8s.yaml` or its default ([the observability page](../capabilities/observability.md#6-what-sends-to-the-ingest)); it doesn't need the observability cluster to run, and retries until it does. The ingest is where that cluster receives every host's and cluster's telemetry; with no observability cluster yet, set a random password: it goes into that cluster's `ingest-htpasswd` once you build it. A second run reports `changed=0`.

The same command applies a change to the host file or to the clusters that list the host.

## 6. The reboot

The setup opened the volumes itself; only a boot uses the boot wiring it wrote. Reboot once, before any VM depends on the host:

```sh
autark8s host reboot <host>      # lists the VMs that stop, then reboots, unlocks an encrypted root, and waits until the host answers
ssh root@<ip> systemctl is-system-running
```

It prints `running`. Anything else: [host-storage.md](../troubleshooting/host-storage.md) and [host-network.md](../troubleshooting/host-network.md).
