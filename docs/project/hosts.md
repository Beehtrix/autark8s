# Hosts

Ansible installs the hosts that run the clusters' VMs and sets them up, with the playbooks of the platform's host collection, `autark8s.host`. Each playbook runs through an `autark8s host` command, from inside the project, against the hosts it names:

```sh
autark8s host <verb> <host>...                              # a dry run, then a yes in a terminal
autark8s host <verb> <host>... --apply                      # the real run, without asking
autark8s host <verb> <host>... [--apply] -- <arguments>     # arguments for ansible-playbook
```

| Command          | Playbook  |
| ---------------- | --------- |
| `host install`   | `install` |
| `host configure` | `host`    |
| `host update`    | `update`  |
| `host reboot`    | `reboot`  |

- Without `--apply` it shows the dry run first. In a terminal it then asks whether to make the change; outside one it changes nothing.
- Every named host needs its host file, and the run is limited to those hosts.
- A broken inventory, such as a host file that doesn't parse, fails the command before any host is reached.
- Everything after `--` goes to `ansible-playbook` as it is, such as `--diff` or `-e name=value`.
- Before the first run on a machine, `mise run ansible-deps` installs the collections the playbooks use, pinned in `ansible/requirements.yml`.
- A host is named by its file in `topology/hosts/`. The inventory is built from [the topology](topology.md): there is no inventory file to keep.

## `host configure`

Sets a host up to run VMs, or brings it back in line after a change: its packages, its DNS resolvers, SSH, its drives, libvirt and its pools, the bridges its clusters' VMs attach to, the firewall, diagnosis tools, the exporters for libvirt's and the drives' metrics, and Alloy, which sends the host's metrics and logs to the observability cluster.

```sh
autark8s host configure <host>...
autark8s host configure <host> -- --diff     # a dry run that shows what each file would become
```

- **The storage plan comes first** in the dry run, per host: `erases` lists every action that loses data (a drive wiped, LUKS erased, a volume group or a partition removed, or something replaced), `actions` everything it would erase, resize and create, and `refusals` why it won't. Read it before applying: making the drives match the `storage` block can erase them.
- An encrypted volume needs the host's `luks_passphrase`, in the project's `ansible/inventory/host_vars/<host>.sops.yaml`; `autark8s host add` and `autark8s host install` make it.

- A second run reports `changed=0`.
- **Packages:** the playbook first installs the newest `autark8s-host` from `rpm.autark8s.org`, the package that requires every distribution package a host needs. It installs the packages new to that list, and they may upgrade packages the host already has. [Updating a host](../procedures/update-a-host.md) upgrades every package. The install puts the package on a new host.
- On a host that was just installed, the dry run shows each role up to the first download or unit it only pretends to install, says so, and goes on to the next role. The storage plan is complete there.
- On a host that lacks a package `autark8s-host` requires, the dry run names the packages and shows nothing after the storage plan: the other roles can't show what they would do without them. A host that has every one of them, and lacks only `autark8s-host` itself, gets one line and the whole dry run.
- **Resolvers:** the host asks the resolvers the inventory gives it as `resolvers_servers`, for every name. They come from its host file's `dns`, else `dns.default.host` in `autark8s.yaml`, else Quad9's `9.9.9.9` and `149.112.112.112` ([topology.md](topology.md#autark8syaml-the-projects-settings)).
- **Telemetry:** Alloy sends to the [ingest](../concepts/the-observability-ingest.md), `observability.base_remote_url` of [`autark8s.yaml`](topology.md#autark8syaml-the-projects-settings), else `https://observability.<DNS_DOMAIN>`, and needs `alloy_ingest_password` in the project's `ansible/inventory/group_vars/hosts.sops.yaml`. An `alloy_ingest_url_unencrypted` in that file takes the place of the address. [Observability](../capabilities/observability.md#the-hosts) says how to create the file.
- **The host OS is AlmaLinux 10:** the roles use `dnf`, NetworkManager and `grubby`.

## `host install`

Installs a server from whatever Linux it runs, its installed system or a provider's rescue system: it jumps into AlmaLinux's installer with `kexec`, and the installer follows a kickstart written from the host file. **It erases every drive of the server:** the system drives for the new system, the others so no earlier install on them boots.

```sh
autark8s host install <host>...
autark8s host install <host>... --apply
```

- The dry run prints, per host, the kickstart, the drives it would erase, what they hold, and the other drives, which are erased too. It lists what it found as refusals, warnings, such as the VMs that run on the server, and information. It names each host whose LUKS passphrase it would make, in `ansible/inventory/host_vars/<host>.sops.yaml`.
- The real run makes the missing passphrases first. It refuses unless the server matches its host file, and nothing overrides a refusal. The yes, or `--apply`, also answers the warnings: a server with running VMs is installed over them. It ends by rebooting into the new system and recording its SSH key.
- Several hosts are installed in one run, each by itself: one that is refused, halts or fails leaves the others to finish. The playbook run without a host named installs nothing.
- `autark8s host install` is the way to run it: it names hosts by their host files and shows a dry run unless told otherwise. `ansible-playbook autark8s.host.install --limit <limit>` run directly, without `--check`, is a real run: it installs every host the limit matches, `all`, a group or a pattern included, with no dry run first. It halts on a server with running VMs unless `autark8s_yes` is set.
- It works on UEFI and on BIOS, with the system on one drive or on a RAID 1 mirror. The server needs a kernel that allows `kexec`, `lsblk`, `findmnt`, `ip` and `wipefs`, and a way to reach `install_tree`, AlmaLinux's public mirror by default. It needs `kexec`, `curl`, `cpio`, `sha256sum` and `ssh-keygen` too; where one is missing and the system has `apt-get` or `dnf`, the install adds its package first, as `kexec-tools` in Hetzner's rescue system.

## `host update`

Updates every package on a host.

```sh
autark8s host update <host>...              # lists what would be updated, then asks
autark8s host update <host>... --apply
```

- It doesn't reboot the host. A new kernel takes effect at the next reboot.

## `host reboot`

Reboots a host, unlocks it when its `storage` says the system is encrypted, and waits until it answers again. The dry run lists, per host, the VMs that would stop and whether it would unlock the host.

```sh
autark8s host reboot <host>...
autark8s host reboot <host>... --apply
```

- The unlock is `autark8s host unlock <host>`: it answers the passphrase prompt of the initramfs's SSH server with the host's `luks_passphrase`, from `ansible/inventory/host_vars/<host>.sops.yaml`.
- One host at a time: each is back and unlocked before the next goes down.
- It knows the host is down, and back, by its SSH host key, read with `ssh-keyscan` from `ansible_host` on port 22: a port that stays open while the host is down, as behind a NAT or a port forward, still reads as down. `-e reboot_ssh_port=<port>` reads another port, and `-e '{"reboot_ssh_args": ["-o", "ProxyJump=admin@bastion.example.com"]}'` gives the unlock extra ssh options.
