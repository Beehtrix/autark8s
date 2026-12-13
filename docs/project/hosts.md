# Hosts

Ansible installs the hosts that run the clusters' VMs and sets them up, with the playbooks of the platform's host collection, `autark8s.host`. Every playbook runs through one script, from the project's root, against the hosts it names:

```sh
autark8s-ansible <playbook> <host>...                              # a dry run: nothing changes
autark8s-ansible <playbook> <host>... --apply                      # the real run
autark8s-ansible <playbook> <host>... --apply --yes                # the real run, a warning answered ahead
autark8s-ansible <playbook> <host>... [--apply] -- <arguments>     # arguments for ansible-playbook
```

- Without `--apply` it is always a dry run.
- Every named host needs its host file, and the run is limited to those hosts.
- `--yes` reaches a playbook as the variable `autark8s_yes`. A playbook that halts for a warning says so; today that is `install`, on a server with running VMs.
- `autark8s_yes` set in a `group_vars` or `host_vars` file answers every warning of every run for those hosts, with no `--yes` on the command line. That is yours to choose; the flag is meant for the command line.
- Everything after `--` goes to `ansible-playbook` as it is, such as `--diff` or `-e name=value`.
- Before the first run on a machine, `mise run ansible-deps` installs the collections the playbooks use, pinned in `ansible/requirements.yml`.
- A host is named by its file in `topology/hosts/`. The inventory is built from [the topology](topology.md): there is no inventory file to keep.

## `host`

Sets a host up to run VMs, or brings it back in line after a change: its packages, its DNS resolvers, SSH, its drives, libvirt and its pools, the bridges its clusters' VMs attach to, the firewall, diagnosis tools, the exporters for libvirt's and the drives' metrics, and Alloy, which sends the host's metrics and logs to the observability cluster.

```sh
autark8s-ansible host <host> --apply
autark8s-ansible host <host> -- --diff      # a dry run that shows what each file would become
```

- A second run reports `changed=0`.
- **Packages:** the playbook first installs the newest `autark8s-host` from `rpm.autark8s.org`, the package that requires every distribution package a host needs. It installs the packages new to that list, and they may upgrade packages the host already has. [Updating a host](../procedures/update-a-host.md) upgrades every package. The install puts the package on a new host.
- On a host that was just installed, the dry run shows each role up to the first download or unit it only pretends to install, says so, and goes on to the next role. The `storage` dry run is complete there.
- On a host that lacks a package `autark8s-host` requires, the dry run of `host` names the packages and shows nothing more: the roles can't show what they would do without them. Look at the `storage` dry run first, which is complete on any host, then run `autark8s-ansible host <host> --apply`. A host that has every one of them, and lacks only `autark8s-host` itself, gets one line and the whole dry run.
- **Resolvers:** the host asks the resolvers the inventory gives it as `resolvers_servers`, for every name. They come from its host file's `dns`, else `dns.default.host` in `autark8s.yaml`, else Quad9's `9.9.9.9` and `149.112.112.112` ([topology.md](topology.md#autark8syaml-the-projects-settings)).
- **Telemetry:** Alloy sends to the [ingest](../concepts/the-observability-ingest.md), `observability.base_remote_url` of [`autark8s.yaml`](topology.md#autark8syaml-the-projects-settings), else `https://observability.<DNS_DOMAIN>`, and needs `alloy_ingest_password` in the project's `ansible/inventory/group_vars/hosts.sops.yaml`. An `alloy_ingest_url_unencrypted` in that file takes the place of the address. [Observability](../capabilities/observability.md#the-hosts) says how to create the file.
- **The host OS is AlmaLinux 10:** the roles use `dnf`, NetworkManager and `grubby`.

## `storage`

Only the parts of `host` that install a host's packages and make its drives match what is declared for it.

```sh
autark8s-ansible storage <host>             # prints the plan and changes nothing
autark8s-ansible storage <host> --apply
```

- The dry run prints `actions`, what it would erase, resize and create, and `refusals`, why it won't. Read it before a `host` run that touches drives.
- An encrypted volume needs the host's `luks_passphrase`, in the project's `ansible/inventory/host_vars/<host>.sops.yaml`.

## `install`

Installs a server from whatever Linux it runs, its installed system or a provider's rescue system: it jumps into AlmaLinux's installer with `kexec`, and the installer follows a kickstart written from the host file. **It erases every drive of the server:** the system drives for the new system, the others so no earlier install on them boots.

```sh
autark8s-ansible install <host>...
autark8s-ansible install <host>... --apply [--yes]
```

- The dry run prints the kickstart, the drives it would erase, what they hold, and the other drives, which are erased too. It lists what it found as refusals, warnings and information.
- The real run refuses unless the server matches its host file, and nothing overrides a refusal. On a server with running VMs it halts before any change, unless `--yes` is given. It ends by rebooting into the new system and recording its SSH key.
- Several hosts are installed in one run, each by itself: one that is refused, halts or fails leaves the others to finish. The playbook run without a host named installs nothing.
- `autark8s-ansible` is the way to run it: it names hosts by their host files and is a dry run unless told otherwise. `ansible-playbook autark8s.host.install --limit <limit>` run directly, without `--check`, is a real run: it installs every host the limit matches, `all`, a group or a pattern included, with no dry run first and no confirmation beyond `autark8s_yes` for running VMs.
- It works on UEFI and on BIOS, with the system on one drive or on a RAID 1 mirror. The server needs a kernel that allows `kexec`, `lsblk`, `findmnt`, `ip` and `wipefs`, and a way to reach `install_tree`, AlmaLinux's public mirror by default. It needs `kexec`, `curl`, `cpio`, `sha256sum` and `ssh-keygen` too; where one is missing and the system has `apt-get` or `dnf`, the install adds its package first, as `kexec-tools` in Hetzner's rescue system.

## `update`

Updates every package on a host.

```sh
autark8s-ansible update <host>              # lists what would be updated
autark8s-ansible update <host> --apply
```

- It doesn't reboot the host. A new kernel takes effect at the next reboot.

## `reboot`

Reboots a host, unlocks its encrypted root, and waits until it answers again. A dry run does nothing.

```sh
autark8s-ansible reboot <host> --apply
```

- The unlock is `autark8s-unlock <host>`: it answers the passphrase prompt of the initramfs's SSH server with the host's `luks_passphrase`, from `ansible/inventory/host_vars/<host>.sops.yaml`.
- One host at a time.
