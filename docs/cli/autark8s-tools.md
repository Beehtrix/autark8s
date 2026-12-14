# autark8s-tools

The commands that come with autark8s beside the `autark8s` command. `autark8s init` adds them to the project's `mise.toml`, so they are on the path in the project's folder. Each entry here is the header at the top of the tool's script.

## This machine

### autark8s-doctor

```sh
autark8s-doctor [repo]
autark8s-doctor admin
```

Checks that this machine is ready for a role:

- `repo` (the default): edit the project and run `autark8s-check`
- `admin`: also decrypt secrets, run OpenTofu and the credential scripts

Each role includes the ones before it. Prints a header per group and one
indented OK/FAIL line per check. Exits 1 if a check failed, 2 on bad usage.
Read-only, apart from `mise install --locked`, which installs nothing that is
already present.

### autark8s-ramdisk

```sh
autark8s-ramdisk [SIZE_MIB]
```

macOS only. Makes a RAM disk for decrypted files, which macOS can't keep on
tmpfs (`design/secrets.md`): `diskutil image attach --noMount ram://`,
erased as HFS+ `autark8s-runtime`, mounted at `/Volumes/autark8s-runtime` with mode
0700. No root needed. `SIZE_MIB` is 64 by default. It lasts until
`diskutil eject /Volumes/autark8s-runtime` or a reboot. Point `XDG_RUNTIME_DIR`
at it; `runtime_dir` (`lib/lib.sh`) refuses anything else on macOS.
`RAMDISK_VOLUMES` replaces `/Volumes`, for the tests.

## Hosts

### autark8s-robot

```sh
autark8s-robot host list
autark8s-robot host status <name> [--no-ssh]
autark8s-robot host probe <ip> --name <name> [--write]
autark8s-robot host probe <name> [--write --force]
autark8s-robot host verify <name>
autark8s-robot host name [--apply]
autark8s-robot host rescue <ip|name> [--reset [--confirm <name>] | --off]
autark8s-robot keys [--apply]
autark8s-robot vswitch list
autark8s-robot vswitch status <vswitch>
autark8s-robot vswitch pull <vswitch> [--force]
autark8s-robot vswitch sync <vswitch> [--apply]
autark8s-robot vswitch create <vswitch> --vlan <4000-4091>
autark8s-robot vswitch add|remove <vswitch> <host>...
autark8s-robot vswitch delete <vswitch> --confirm <vswitch>
```

Works on Hetzner Robot through its webservice
(https://robot.hetzner.com/doc/webservice/en.html), with the credentials in
`accounts/hetzner-robot.sops.yaml`. A host is named by its file in `topology/hosts/`, a
vSwitch by its Robot name.

- `host list`: every Robot server against the host files, by main IP: known,
  new, or cancelled (not in topology); and each Hetzner host
  file Robot doesn't have: gone. LAST-PAYMENT is Robot's
  `paid_until` date. SYSTEM is what answers SSH there now: rescue,
  installed or unreachable.
- `host status`: one server's state in Robot, found from its host file: its
  status, whether it is cancelled, whether the rescue system
  is armed for its next boot, and what answers SSH there now.
  `--no-ssh` reads Robot only.
- `host probe`: reads a server's hardware over SSH and prints its host
  file: a draft for a new server in the rescue system, or the existing
  file with what the probe owns replaced: `provider_id`, `region`,
  `address` and the `hardware` block. `--write` writes a
  new `topology/hosts/<name>.yaml`, and refuses an existing one
  without `--force`. It is the only command that writes host files.
- `host verify`: reads the host's hardware again and compares it with the
  `hardware` block in its file, memory excepted: exits 1 and shows
  the difference when they differ. It writes nothing.
- `host name`: sets each known server's name in Robot to its host file's
  name. Without `--apply`, it shows the changes and makes none.
- `host rescue`: turns on the rescue system with the admins' keys, for the next
  boot. `--reset` also resets the server; a server with a host
  file needs `--confirm <its name>`. `--off` turns rescue off.
- `keys`: adds the admins' SSH keys in `autark8s.yaml` to Robot's key
  store, and lists keys only Robot has. Without `--apply`, it
  changes nothing.
- `vswitch list`: every vSwitch in Robot: VLAN, whether it is cancelled, subnets,
  and its servers by host file name.
- `vswitch status`: each server on the vSwitch, with Robot's status for it.
- `vswitch pull`: writes `topology/vswitches/<vswitch>.yaml` with what Robot owns:
  `provider_id`, `vlan` and `subnets`. Refuses an existing file
  without `--force`, which replaces those three and keeps the rest.
- `vswitch sync`: pulls into the existing file, then makes the vSwitch's servers
  the hosts of the file's clusters. Without `--apply`, it shows
  the changes and makes none.
- `vswitch create`: a vSwitch with this name and VLAN; refuses a name or VLAN an
  active vSwitch has.
- `vswitch add`, `vswitch remove`: connects or disconnects the hosts in one call; skips hosts
  already on it, or not on it.
- `vswitch delete`: cancels the vSwitch now; needs `--confirm <its name>`.

The credentials are decrypted into memory only, and reach `curl` on stdin.

### autark8s-host-capacity

```sh
autark8s-host-capacity
```

Prints one block per host in `topology/hosts/`: its memory, its CPU threads and
each storage pool, against what the VMs in `topology/clusters/` are allocated,
each with a bar of the share allocated. Sizes are in GiB from 1 GiB up, else
in MiB. Shared vCPUs show as vCPUs per thread, and may pass 100%. A pool whose
capacity the host file's `storage` block doesn't give shows as unknown. A line
over 100% is overcommitted, and shows in orange on a terminal unless `NO_COLOR`
is set. Memory or a pool over 100% fails the `host-capacity` check.

### autark8s-host-luks-init

```sh
autark8s-host-luks-init
```

Gives every host in `topology/hosts/` that has no `luks_passphrase` a random one,
in `ansible/inventory/host_vars/<host>.sops.yaml`, encrypted by the rules in
`.sops.yaml`. It never replaces a passphrase: one can't be recovered once lost.
Plain text goes to `sops` on its standard input or as an argument, never to a file.

### autark8s-ansible

```sh
autark8s-ansible <playbook> <host>... [--apply] [--yes] [-- <ansible-playbook args...>]
```

Runs the playbook `autark8s.host.<playbook>` against the named hosts, each named by its file in
`topology/hosts/`. It is a dry run (`--check`) unless `--apply` is given. `--yes` answers a
playbook's warning ahead of time: it reaches the playbook as the variable `autark8s_yes`, and
a playbook that halts for a warning says so. Arguments after `--` go to `ansible-playbook` as
they are.

The hosts of one run are worked on at the same time, five at once (Ansible's forks), each task
on every host before the next. The reboot playbook is the exception: it reboots a run's hosts one
after another, each back and unlocked before the next goes down. Two runs at once are
not coordinated (two installs both write `~/.ssh/known_hosts`): name every host in one run.

Ansible's settings are set here, each only when the caller's environment leaves it unset, so a
project's own `ansible/ansible.cfg` or environment can replace one:

- the inventory: the tools' own, from `topology/`, beside the project's
  `ansible/inventory/group_vars` and `host_vars`
- the collections path: `ansible/` (a checkout of the platform holds the collection's source
  there), then `ansible/collections/`, where `ansible-galaxy collection install -r
  ansible/requirements.yml -p ansible/collections` puts them
- the vars plugins: `host_group_vars` and `community.sops.sops`, which decrypts `*.sops.yaml`
- the remote user: `root`
- SSH pipelining: on, which keeps module arguments, such as a LUKS passphrase, off the host's disk

### autark8s-unlock

```sh
autark8s-unlock <host> [-- <ssh options...>]
```

Unlocks a rebooted host's encrypted root: answers the passphrase prompt of its
initramfs over SSH with `luks_passphrase` from the host's SOPS host vars. The
passphrase is held in memory only, and is typed after the prompt appears: an
initramfs that answers before it asks is waited for, up to a minute. It
fails when the initramfs still asks for a passphrase afterwards. The host must
answer with a key in `known_hosts`: a host with an unknown key gets no
passphrase. Options after `--` go to `ssh` as they are.

### autark8s-prove-mirror

```sh
autark8s-prove-mirror <host> [--degraded <drive id>]
```

Proves that a mirrored host (`storage.system.on` names an array) keeps its
system on the mirror. Reads the host over one SSH connection and prints
PASS when:

- every array on the system drives is RAID1, running, with a member up on
  every system drive and no rebuild under way;
- the root, `/boot`, `/boot/efi` and each volume group on the system array sit
  on those arrays;
- the boot loader is on every system drive: GRUB's boot code in the first
  440 bytes, pointing at the start of the drive's BIOS boot partition, which
  holds a core image (each drive on its own), and the core image is the same
  on every drive. A used drive's old core image differs from this system's,
  so a skipped `grub2-install` on such a drive is caught;
- `/etc/mdadm.conf` names every array and `mdmonitor` is active.

Otherwise it prints one line, `FAIL:` and what is wrong, and exits 1.

`--degraded <drive id>` proves the host after that drive of the system array
was failed, removed or replaced by a blank one: every array lacks exactly its
member on that drive, runs, and the boot loader is checked on the other
drives only. The drive may be gone from the host, or on it and blank.

Nothing is found by an array's name or a kernel name (`md2`, `sda`): the drives
are the host file's ids, and the rest is followed from the mounts. Only a
BIOS boot loader is checked: a UEFI host is refused. The host is read, never
changed, and no secret is needed.

### autark8s-hetzner-auction-watch

Watch the Hetzner Server Auction for servers that are good value by your own measure.

Its guide: [autark8s-hetzner-auction-watch](autark8s-hetzner-auction-watch.md).

## A cluster's keys and secrets

### autark8s-kubernetes-ca

```sh
autark8s-kubernetes-ca <cluster>
```

Writes the cluster's Kubernetes CA certificate, from its Talos secrets bundle,
to `talos/<cluster>/kubernetes-ca.crt`. The certificate is public.
Run it after a CA rotation. Only the certificate is decrypted, never the key.

### autark8s-secret-skeleton

```sh
autark8s-secret-skeleton [--secret NAMESPACE/NAME] [--type TYPE] <path> <key>...
```

Creates a new encrypted file at `<path>`, a `*.sops.yaml` in this repo, holding
the given keys with empty values. A person then fills in the values with the
`sops edit` command it prints. No secret value passes through this script.

- `--secret NAMESPACE/NAME`: write a Kubernetes Secret with the keys under
  `stringData`. Needed under `kubernetes/`, and only there.
- `--type TYPE`: the Secret's type (default `Opaque`), such as
  `kubernetes.io/dockerconfigjson` with the key `.dockerconfigjson`.

Without `--secret` the keys sit at the top level of the file.
Refuses if the file exists, or sits where no cluster's key applies.
SOPS leaves an empty value as it is, so the `sops-encrypted` check fails on the
file until every key has a value.

## Creating a cluster

### autark8s-tofu

```sh
autark8s-tofu <cluster> <tofu args...>
```

Runs OpenTofu in `tofu/clusters/<cluster>` with:

- client-side state and plan encryption (`TF_ENCRYPTION`), keyed by the
  passphrase in the root's `state.sops.yaml`;
- the state bucket's credentials (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`)
  from the root's `backend.sops.yaml`, when it has one;
- a 2-hour Talos client certificate (`TF_VAR_talos_client`), minted fresh on
  every run and never written to disk;
- the build folder for config ISOs on tmpfs (`TF_VAR_build_dir`).

### autark8s-render-cluster-vars

```sh
autark8s-render-cluster-vars <cluster> [--check]
```

Writes two files in `kubernetes/<cluster>/`, and one every cluster shares:

- `cluster-vars.yaml`: the ConfigMap every Flux layer substitutes `${VARS}` from,
  generated from `topology/clusters/<cluster>.yaml`;
- `lb-pools.yaml`: one ResourceSetInputProvider per address block of the
  cluster's vSwitch file, labelled for the ResourceSet `lb-pools`;
- `kubernetes/settings/observability-vars.yaml`: the ConfigMap with the ingest's
  `OBSERVABILITY_REMOTE_URL` and `OBSERVABILITY_REMOTE_HOST`, from
  `observability.base_remote_url` of `autark8s.yaml`, else `https://observability.<DNS_DOMAIN>`.

With `--check`, writes nothing and exits 1 if a file is missing or out of date.

### autark8s-render-storage

```sh
autark8s-render-storage <cluster> [--check]
```

Writes two files in `kubernetes/<cluster>/controllers/topolvm/`,
from the cluster's data disks (`topology/clusters/<cluster>.yaml`) and the host
volume groups they sit on (`topology/hosts/`):

- `storage-classes.yaml`: one StorageClass per type of storage, named after it
  (such as `nvme-encrypted`), with the type as labels;
  a data disk key on types that differ only in RAID
  has a class named after what all of them offer,
  and one per RAID level, limited to its nodes;
  and `any-disk`, which names no type: a volume comes
  from its node's best data disk;
- `topolvm-nodes-patch.yaml`: a patch of the topolvm HelmRelease: one lvmd per
  group of nodes with the same data disk keys, and
  the node plugin, each pinned to its nodes by name
  and tolerating every taint.

A node's best data disk is its first by drive type (nvme, then ssd, then hdd), and
by name among disks of one type. It is the node's default device class.
A cluster with no data disk renders nothing, and loses its two files if they exist.
The script marks no StorageClass as the cluster's default and doesn't touch `kustomization.yaml`.
With `--check`, writes nothing and exits 1 if a file is missing or out of date.

### autark8s-cluster-bootstrap

```sh
autark8s-cluster-bootstrap <cluster> [--only cni|security|flux] [--force]
```

One-off install of what must exist before Flux can run. Flux then adopts
all of it. Every phase can be re-run; a re-run changes nothing. Every phase
first waits up to 5 minutes for the API's `/readyz`.

- `cni`: Cilium with the chart version and values from the Flux manifests,
  then wait until every node is Ready.
- `security`: the cluster's security policies, which give pods DNS and the API
  server under default deny: the cluster's `configs/security`, or the
  platform's, with `cluster-vars` and the settings of
  `kubernetes/settings/*-vars.yaml` substituted as Flux does.
  Skipped once Flux's `infra-configs` exists, unless `--force`: the
  recovery for a cluster whose policies Flux can't apply.
- `flux`: the Flux Operator, its secrets and the FluxInstance, as built from
  the platform's `cluster/` folder (with the Components the cluster's
  `<cluster>.autark8s.yaml` lists), with `cluster-vars` and the settings
  substituted as Flux does. From then on Flux applies the
  FluxInstance from git.

The platform's files are the release `kubernetes/<cluster>/<cluster>.autark8s.yaml` pins,
pulled once into the cache, or the folder in `$AUTARK8S_PLATFORM`.

### autark8s-prove-public-reply

```sh
autark8s-prove-public-reply <cluster> <hostname>
```

Proves that a public address answers on the node NIC. Finds the Cilium L2
lease holder of the address `<hostname>` resolves to and the nodes that run the
Service's ready endpoints, which reply directly under Cilium's DSR. Captures
10 s on each one's `enp1s0` (node NIC) and `enp2s0` (way-out NIC) with
`talosctl pcap` while curling the hostname, and prints PASS when the SYN
reaches the lease holder, every reply on an `enp1s0` goes to the MAC the SYN
came from, and no `enp2s0` saw the address. Otherwise it prints one line naming
what failed and exits 1. Changes nothing on the cluster.

## Reaching a cluster

### autark8s-kubeconfig

```sh
autark8s-kubeconfig <cluster> [--oidc]
```

Without `--oidc`: fetches an admin kubeconfig with a fresh talosconfig and
writes it to `$XDG_RUNTIME_DIR/autark8s/<cluster>/kubeconfig` (mode 0600). Its
certificate lasts as long as the cluster's `adminKubeconfig.certLifetime`: 12 h.
The fetch goes through the hosts' API proxy, and is retried for up to 5 minutes
while the proxy or the Talos API behind it does not answer.

With `--oidc`: writes a kubeconfig that signs in through the OpenID Connect
provider in `talos/oidc.yaml`, with kubelogin, to
`${XDG_CONFIG_HOME:-~/.config}/autark8s/<cluster>/kubeconfig-oidc`. It holds no
secret: the API's address, the cluster's public CA certificate
(`talos/<cluster>/kubernetes-ca.crt`) and the issuer and client ID.

Prints the line to export, so `eval "$(autark8s-kubeconfig ci)"` works.

### autark8s-talosconfig

```sh
autark8s-talosconfig <cluster> [--hours N] [--role ROLE] [--print-client-json]
```

Mints a short-lived Talos client certificate from the cluster's OS CA (in
`talos/<cluster>/secrets.sops.yaml`) and writes a talosconfig to
`$XDG_RUNTIME_DIR/autark8s/<cluster>/talosconfig` (mode 0600). Prints its path.

- `--hours N`: certificate lifetime (default 12)
- `--role ROLE`: Talos role (default `os:admin`)
- `--print-client-json`: print `{"ca_certificate","client_certificate","client_key"}`
  (base64 PEM) for OpenTofu instead of writing a talosconfig

Every intermediate file (the CA key included) lives in a private folder on
tmpfs and is deleted on exit.

## Checks

### autark8s-check

```sh
autark8s-check [--root DIR] [--checks DIR]... [--only NAME]... [--skip NAME]...
```

Runs the static checks. `--only` runs only the named checks; `--skip` then leaves the named ones out.

Sources every `<name>.sh` in the tools tree's `lib/check.d` and in each `--checks DIR`.
Each defines `check_<name>` (`-` becomes `_`), which runs from the root of the
tree being checked, prints the offending paths, and returns non-zero when the
check fails. A name in two folders is an error. To add a check, add a file.
