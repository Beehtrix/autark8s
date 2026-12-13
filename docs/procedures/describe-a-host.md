# Describing a host

Reads a server's hardware over SSH and writes what the repo needs to install it.

- **Needs:** the server running a Linux, any distribution, that you reach over SSH as `root` with your key, and its main IPv4 address on the NIC that carries its default route. A provider's image, an installed system or a rescue system all do.
- **Leaves:** `topology/hosts/<host>.yaml` with a `storage` block, the host's passphrase, and your `~/.ssh/known_hosts` holding the server's key.

Run every command from the repo root. `<host>` is the host's name, `<ip>` its main IPv4 address and `<region>` where it is, such as `fsn1.hetzner`.

## 1. The first connection

```sh
ssh root@<ip> true
```

- `ssh` shows the server's key and asks whether to trust it. Compare the fingerprint with the one your provider shows, on its console or in its panel, where it shows one. Answer `yes`: `ssh` keeps the key in `~/.ssh/known_hosts`, and the install checks the server against it ([install-a-host.md](install-a-host.md#1-a-system-to-start-from)).
- It returns without output. `Permission denied` means the server lacks your key for `root`: add it with whatever the provider offers, such as cloud-init's `ssh_authorized_keys` or its panel. The install needs `root` too; a login with `sudo` isn't enough.

## 2. The host file

```sh
autark8s add host <host> --address <ip> --region <region> --read-hardware
```

It reads the server over SSH and changes nothing there. It writes `topology/hosts/<host>.yaml`: the address, every CPU, the memory, the uplink's MAC and every drive by its stable name. A CD-ROM, such as a cloud-init seed, is not a drive. [docs/project/topology.md](../project/topology.md) has every field.

- Review `reserve_mib` and `cpus.exclusive`: the starter gives 8192 and no exclusive cores.
- A drive without a name under `/dev/disk/by-id/` gets its kernel name, such as `vda`, which can change between boots. On a VM, give each drive a serial: its stable name carries it.

Add the `storage` block: the system drive (or, for a mirrored system, the array) and the volume groups ([docs/project/topology.md](../project/topology.md#storage-the-disk-layout)).

```yaml
storage:
  system: { on: <one of hardware.drives, by its id>, boot_gib: 1, root_gib: 40, encrypted: true, fs: xfs }
  volume_groups:
    vms: { on: <the same drive>, size_gib: <what's left>, encrypted: true }
```

For a system on a mirror of two or more drives, name the array in `system.on` and list its drives. The volume groups for VMs can sit on the same array:

```yaml
storage:
  arrays:
    system: { raid: 1, drives: [<first drive's id>, <second drive's id>] }
  system: { on: system, boot_gib: 1, root_gib: 40, encrypted: true, fs: xfs }
  volume_groups:
    vms: { on: system, encrypted: true }
```

Other drives get a volume group each, or a `storage.arrays` entry with a volume group on it, as `xeon-w2145.yaml`'s `data`. **The install and the setup wipe every drive `storage` doesn't use, and everything on a used drive that `storage` doesn't declare,** the drive the server's present system runs from included.

Check it: `autark8s-check --only topology-schema --only host-capacity`.

## 3. The passphrase (person)

Every host has one, even with nothing encrypted:

```sh
autark8s-host-luks-init
```

It gives every host in `topology/hosts/` that has none a random `luks_passphrase`, in `ansible/inventory/host_vars/<host>.sops.yaml`, and never replaces one. By hand, `sops edit ansible/inventory/host_vars/<host>.sops.yaml` with the one key `luks_passphrase`: one line, at least 20 characters, and without `PASSWD` anywhere in it. The install, the `storage` role and `autark8s-unlock` all read it from there.

## On Hetzner

`autark8s-robot` does steps 1 and 2 through Robot, and names the server there:

```sh
autark8s-robot keys --apply                         # adds the admins' SSH keys in autark8s.yaml that Robot lacks
autark8s-robot host rescue <ip> --reset             # boots the rescue system, with those keys
autark8s-robot host probe <ip> --name <host> --write
```

- `host probe` writes the same host file as step 2, with the region from Robot's datacenter and Robot's number as `provider_id`. It trusts the rescue system's key for its own connection only: install from it with `install_accept_new_host_key=true` ([install-a-host.md](install-a-host.md#1-a-system-to-start-from)).
- Robot shows the server by number until it has a name. Once the host file is committed, `autark8s-robot host name` shows the change and `autark8s-robot host name --apply` makes it.
