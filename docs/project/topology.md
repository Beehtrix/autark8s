# Topology

A project's `topology/` folder: what each host offers, and what each cluster runs on it.

- **Readers:** [OpenTofu](../concepts/opentofu-roots-and-state.md) reads `hosts/`, `clusters/` and `vswitches/` through the module [`tofu/modules/topology`](../../tofu/modules/topology/README.md), which derives each cluster's networks and each VM's settings.
  - Ansible reads the same files through its inventory: every host file is a host, with the bridge, VLAN and MTU of each cluster that lists it.
  - The module [`tofu/modules/talos-config`](../../tofu/modules/talos-config/README.md) renders each VM's [Talos](../concepts/talos-linux.md) machine config from the topology module's outputs, with the cluster's own patches from `talos/<cluster>/patches/` ([docs/project/talos.md](talos.md)).
  - `autark8s-render-cluster-vars <cluster>` writes the cluster's name and node network, and one entry per address block of its [vSwitch](../concepts/networks.md) file, into `kubernetes/<cluster>/`, and the ingest every cluster sends to into `kubernetes/settings/observability-vars.yaml` ([kubernetes.md](kubernetes.md)). The `cluster-vars` check fails when those files are out of date.
  - `autark8s-render-storage <cluster>` writes the cluster's TopoLVM storage classes and node placement into `kubernetes/<cluster>/controllers/topolvm/`, from the `data_disks` of its VMs and the host volume groups they sit on (`storage`, and each drive's `type` in `hardware.drives`). The `storage-classes` check fails when those files are out of date ([design/storage/topolvm.md](../../design/storage/topolvm.md)).
- **Validation,** in two parts:
  - **Shape:** the `topology-schema` check in `autark8s-check` validates every file against `autark8s-tools/share/schemas/host.schema.json`, `autark8s-tools/share/schemas/cluster.schema.json` or `autark8s-tools/share/schemas/vswitch.schema.json`, and the root `autark8s.yaml` against `autark8s-tools/share/schemas/project.schema.json`: required fields, types, allowed values, and no unknown keys. A file's `name` must match its file name.
  - **Rules:** the module checks the rules below, across fields and files, when OpenTofu plans.
- **Every field is required** unless its table says optional.
- **Editors:** each file's first line names its schema (`# yaml-language-server: $schema=…`), so an editor with the YAML language server checks the file as you type. Start a new file with the same line.
- **The files in [examples/reference/topology/](../../examples/reference/topology/) are examples:** four made-up hosts, `xeon-e3-1275v6`, `xeon-w2145`, `ryzen-8700` and `epyc-7502`, one vSwitch, and the clusters `observability`, `ci` and `production`. Their addresses are documentation addresses. Replace them with your own.

## `autark8s.yaml`: the project's settings

The file sits at the project's root, beside `topology/`. `autark8s init` writes it, and the CLI's commands change it. It is optional, and so is each section in it.

```yaml
dns:
  default:
    host: { primary: 9.9.9.9, secondary: 149.112.112.112 }
    cluster: { primary: 9.9.9.9, secondary: 149.112.112.112 }
```

The resolvers are a tiered setting, with one chain for hosts and one for clusters. A later tier wins, and a tier always gives both addresses, never one.

| Tier | A host                                            | A cluster, for all its nodes                            |
| ---- | ------------------------------------------------- | ------------------------------------------------------- |
| 1    | Quad9: `9.9.9.9` and `149.112.112.112`            | The same                                                |
| 2    | `dns.default.host` in `autark8s.yaml`             | `dns.default.cluster` in `autark8s.yaml`                |
| 3    | `dns` in the host's own file, `hosts/<name>.yaml` | `dns` in the cluster's own file, `clusters/<name>.yaml` |

A cluster never takes anything from a host, nor a host from a cluster. Ansible reads the host chain, and the topology module the cluster chain. `primary` and `secondary` are each an IPv4 or IPv6 address.

`observability.base_remote_url` is optional: the base URL every host and cluster sends its metrics, logs and traces to, as `https://<host>` or `https://<host>/<path>`, with no port, query or trailing slash. Without it, they send to `https://observability.<DNS_DOMAIN>`, with `DNS_DOMAIN` from `kubernetes/settings/dns-vars.yaml`: the ingest of the [Observability](../capabilities/observability.md) capability. Hosts read it from the inventory; clusters read it from `kubernetes/settings/observability-vars.yaml`, which `autark8s-render-cluster-vars` writes.

`state.default` is optional: where a new cluster keeps its OpenTofu state when `autark8s cluster add` is given no other place. It holds one key, the backend's name: `s3`, with `bucket`, `endpoint` (an `https` URL) and `region`, all three together. `cluster add` writes it into the cluster's root, and sets it from the first cluster's `--state-s3-*` flags when the project has none.

## `hosts/<name>.yaml`: one per host

| Field                | Meaning                                                                                                                                                                                                                 |
| -------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`               | The host's name. VMs refer to it.                                                                                                                                                                                       |
| `provider_id`        | Optional. The host's ID at its provider.                                                                                                                                                                                |
| `region`             | The host's region, such as `fsn1.hetzner`.                                                                                                                                                                              |
| `address`            | The host's main IP.                                                                                                                                                                                                     |
| `libvirt_uri`        | How libvirt on the host is reached: `qemu:///system` on a workstation, `qemu+ssh://…/system` on a host.                                                                                                                 |
| `reserve_mib`        | Memory kept for the host itself, and for each VM's QEMU process beyond the guest's memory: about 1 to 2 GiB per VM, more for a larger one.                                                                              |
| `preallocate_memory` | Optional, `true` when left out: whether VMs on this host take all their memory when they start. Turn it off on a workstation.                                                                                           |
| `cpus.exclusive`     | Cores for pinned VMs. Each exclusive vCPU gets one core of its own.                                                                                                                                                     |
| `cpus.shared`        | Cores that shared VMs float over. Every VM's emulator and I/O threads also run here.                                                                                                                                    |
| `dns`                | Optional. The resolvers this host asks: `primary` and `secondary`, both IPv4 or IPv6 addresses. Without it, `dns.default.host` of [`autark8s.yaml`](#autark8syaml-the-projects-settings) applies.                       |
| Pools                | Not written: derived from `storage`. `images` is a `dir` pool, a folder on the root (qcow2 disks, and the ISOs), and every host has it. Each `storage.volume_groups` key is a `logical` pool of its name (raw volumes). |

### `hardware`: what the host is made of

Required. These are facts read from the host; the rest of the file holds what you want from them.

| Field                     | Meaning                                                                                                                                                            |
| ------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `memory_mib`              | The host's memory, in MiB: what the VMs and `reserve_mib` share.                                                                                                   |
| `uplink.mac`              | Optional. The permanent MAC of the NIC that carries the default route. The NIC's name isn't recorded: it can differ between a rescue system and the installed one. |
| `drives[]`                | Optional. Every drive, sorted by `id`.                                                                                                                             |
| `drives[].id`             | The drive's name under `/dev/disk/by-id`.                                                                                                                          |
| `drives[].capacity_gib`   | Its size in GiB, rounded down.                                                                                                                                     |
| `drives[].type`, `.model` | `nvme`, `ssd` or `hdd`, and the model the drive reports.                                                                                                           |

### `storage`: the disk layout

Optional. The host's storage pools derive from it.

| Field                                  | Meaning                                                                                                                                                                                                           |
| -------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `arrays.<name>`                        | Optional. A mirror of drives: `raid`, which is `1`, and `drives`, two or more of `hardware.drives` by their `id`. An array is used whole, with one volume group and no `size_gib`, unless it is the system array. |
| `system.on`, `.boot_gib`               | What the system sits on, as a volume group's `on` does: a drive's `id`, or an array's name. And the size of `/boot` on it. `/boot` is outside every volume group.                                                 |
| `system.root_gib`, `.encrypted`, `.fs` | The root: the size of the volume group `system` that holds it, on `system.on`, whether it is inside LUKS, and its file system, `xfs` or `ext4`.                                                                   |
| `volume_groups.<name>`                 | A volume group for VMs. No name may be `system` (the root's volume group) or `images` (the dir pool).                                                                                                             |
| `volume_groups.<name>.on`              | What the volume group sits on, exactly one of: an array's name, or a drive's `id`.                                                                                                                                |
| `volume_groups.<name>.size_gib`        | Optional. The slice of the drive it takes. Without it, the volume group takes the whole drive or array; on the system drive or the system array, the rest of it after `/boot`, the root and the slices.           |
| `volume_groups.<name>.encrypted`       | Whether the volume group is inside LUKS. Always said.                                                                                                                                                             |

**The system array** is the array `system.on` names. It is partitioned, not used whole:

- Every drive of it gets the same partitions, and each set is a mirror of its own: one for `/boot`, one for the root, one per volume group on it.
- A volume group on it follows the rules of one on a system drive: a `size_gib` slice, or, for one volume group at most, the rest.
- It needs no volume group of its own. Every other array still needs one.
- Its size is its smallest drive. The storage classes of its volume groups, and of the `images` pool, have its drive type and RAID level, such as `hdd-raid1-encrypted`.

## `clusters/<name>.yaml`: one per cluster

| Field                | Meaning                                                                                                                                                                                                                            |
| -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`               | The cluster's name.                                                                                                                                                                                                                |
| `id`                 | The cluster's number, 1 to 127, unique across clusters: Cilium's cluster ID. Its pods get `10.(128+id).0.0/16`, which is why it stops at 127, and its node network comes from it too, below. Never change it on a running cluster. |
| `requirements`       | What the cluster needs from what runs it, one class per dimension.                                                                                                                                                                 |
| `requirements.data`  | `customer` or `internal`: whose data the cluster holds.                                                                                                                                                                            |
| `talos_version`      | Talos version, such as `v1.14.4`. Its first two parts (`v1.14`) are the config contract.                                                                                                                                           |
| `kubernetes_version` | Kubernetes version, pinned to a patch.                                                                                                                                                                                             |
| `extensions`         | Official Talos extensions for the Image Factory schematic.                                                                                                                                                                         |
| `api_hostname`       | DNS name of the Kubernetes and Talos APIs: by convention `k8s.<cluster>.<DNS_DOMAIN>`, such as `k8s.ci.infra.example.com`.                                                                                                         |
| `hosts`              | Every host the cluster may run VMs on. Keep a host listed until its last VM has moved off.                                                                                                                                         |
| `dns`                | Optional. The resolvers of every node: `primary` and `secondary`, both IPv4 or IPv6 addresses. Without it, `dns.default.cluster` of [`autark8s.yaml`](#autark8syaml-the-projects-settings) applies.                                |
| `max_pods`           | Optional. The kubelet's `maxPods` for every node; a pool's `max_pods` overrides it. Without either, the kubelet's default (110) applies.                                                                                           |
| `node_pools.<pool>`  | One entry per node pool, described below.                                                                                                                                                                                          |

### The node network

A cluster file has no network settings: they come from the cluster's `id`, its `hosts` and the vSwitch file that lists it.

| Setting         | Value                                                                                                                                                                                                                     |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Node network    | `10.32.<id>.0/24`. Every VM's address is in it, from its `ip_last_octet`.                                                                                                                                                 |
| Way-out network | `10.33.<id>.0/24`, on the bridge `br-out-<id>` on each host. The host is `.1` and a VM is `.<ip_last_octet>`. Each VM's second NIC is on it and carries the default route; its MAC is `52:54:00:21:<id hex>:<octet hex>`. |
| Nameservers     | The cluster's `dns`, else `dns.default.cluster` of `autark8s.yaml`, else Quad9's `9.9.9.9` and `149.112.112.112`. Every node of the cluster has the same two.                                                             |
| Node bridge     | `br-vlan<vlan>` for a cluster on a vSwitch, from the vSwitch file's `vlan`. Otherwise `br-local-<id>`, which doesn't reach across hosts, so such a cluster has its VMs on one host.                                       |
| MTU             | 1400, in every cluster.                                                                                                                                                                                                   |

### `node_pools.<pool>`

A pool holds what its nodes share. Each node also gets three labels: `autark8s.org/pool`, the pool's name; `topology.kubernetes.io/zone`, its host's name; and `topology.kubernetes.io/region`, its host's region ([labelling convention](../../design/labelling-convention.md)).

| Field          | Meaning                                                                                                        |
| -------------- | -------------------------------------------------------------------------------------------------------------- |
| `role`         | `controlplane` or `worker`, for every node in the pool.                                                        |
| `labels`       | Optional. Kubernetes labels for every node in the pool.                                                        |
| `taints`       | Optional. A list of `{key, value, effect}`, where `effect` is `NoSchedule`, `PreferNoSchedule` or `NoExecute`. |
| `max_pods`     | Optional. Overrides the cluster's `max_pods` for this pool.                                                    |
| `nodes.<name>` | One entry per VM, described below. A VM name is unique across pools.                                           |

A change to `taints` does not reach a node that is already running: Kubernetes lets a node set its taints only when it registers. After the apply, set the new taint on each node with `kubectl taint node <node> <key>=<value>:<effect>` and remove the old one with `kubectl taint node <node> <old key>-`. A node that is rebuilt registers with the new taints.

### `node_pools.<pool>.nodes.<name>`

| Field               | Meaning                                                                                                                                                                                                                                                                  |
| ------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `host`              | Which host it runs on: one of `hosts`.                                                                                                                                                                                                                                   |
| `vcpu`              | Number of vCPUs.                                                                                                                                                                                                                                                         |
| `cpu_pool`          | `exclusive`: pinned to the host's next free exclusive cores, in VM-name order. `shared`: floats over the shared cores.                                                                                                                                                   |
| `cpu_shares`        | CPU weight against other VMs on the shared cores.                                                                                                                                                                                                                        |
| `memory_mib`        | Memory, in MiB.                                                                                                                                                                                                                                                          |
| `storage_pool`      | Pool for the system disk, and the default for data disks.                                                                                                                                                                                                                |
| `system_disk_gib`   | System disk size, in GiB.                                                                                                                                                                                                                                                |
| `data_disks.<name>` | Optional. `gib` and an optional `storage_pool`. A node may have several, on different types of storage. The name is the disk's virtio serial, and the name of its LVM volume group and TopoLVM device class, so it matches `^[a-z][a-z0-9-]*$` and isn't `system`.       |
| `ip_last_octet`     | The last number of the VM's address, 10 to 254, unique in the cluster: its address is `10.32.<id>.<ip_last_octet>`. Its MAC is `52:54:00` plus the address's last three numbers in hex, such as `52:54:00:20:02:0a` for `10.32.2.10`. Never change it on a running node. |

## `vswitches/<name>.yaml`: one per vSwitch

A vSwitch is a provider's private layer-2 network between servers, reached on a VLAN of each server's uplink. Hetzner calls it a vSwitch.

| Field                       | Meaning                                                                                                                                                                                                   |
| --------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`                      | The vSwitch's name.                                                                                                                                                                                       |
| `provider_id`               | Optional. The provider's ID for the vSwitch.                                                                                                                                                              |
| `vlan`                      | Optional. Its VLAN ID, 4000 to 4091.                                                                                                                                                                      |
| `subnets`                   | Optional. The subnets the provider routes to it, each `{ip, mask, gateway}`. Keep their order.                                                                                                            |
| `clusters.<name>`           | A cluster on it: every node of that cluster is on this vSwitch. `clusters` may be empty. A cluster in no vSwitch file keeps a bridge on its host.                                                         |
| `clusters.<name>.addresses` | The public addresses the cluster may hand out, each a block `{ip, prefix}` inside one of `subnets`: `prefix: 32` is one address. It may be empty: the cluster is on the vSwitch without a public address. |

## Rules the module checks

Each broken rule fails the plan, with a message naming the VM, host or cluster at fault:

- no other cluster has the same `id`;
- the cluster is in at most one vSwitch file, and that vSwitch has a `vlan`;
- no two vSwitch files have the same `vlan`: their clusters would share one host bridge;
- every VM's host is in `hosts`, and every host in `hosts` has a file in `hosts/`;
- `hosts` lists at most 9 hosts, none twice;
- a cluster in no vSwitch file has its VMs on one host: `br-local-<id>` doesn't reach across hosts;
- the cluster has at least one control-plane VM;
- on each host, the VMs' memory plus `reserve_mib` fits in `hardware.memory_mib`;
- on each host, exclusive vCPUs don't outnumber exclusive cores, and exclusive and shared cores don't overlap;
- no two VMs share an `ip_last_octet`;
- every storage pool a VM uses is one its host offers;
- data disk names are valid serials, and none is `system`;
- the vSwitch file's address blocks (a block is a real IPv4 address and prefix):
  - A1 a block is a real IPv4 block, A2 aligned to its prefix, A3 inside one of the vSwitch's IPv4 subnets;
  - A4 it holds none of its subnet's network, gateway or broadcast address;
  - A5 no two blocks in the file overlap, whichever cluster they belong to;
  - A6 a cluster's blocks hold at most 31 addresses in all (Hetzner allows 32 IPs per MAC, and the node's own address uses one);
  - A7 every IPv4 subnet has a mask of 24 to 29, is aligned to it, and holds its gateway, which is neither its network nor its broadcast address;
  - A8 the vSwitch has at most 43 IPv4 subnets, so the Talos routing table `210 + index` stays within 1 to 252. `index` is the subnet's position among the file's IPv4 subnets, so keep their order and add a new subnet at the end. Removing one that isn't last renumbers every later subnet, and their clusters' nodes need a new config applied;
  - A9 Hetzner's per-port limit: a host's vSwitch port carries at most 32 MACs (the uplink, the bridge and one per VM of the file's clusters). The way-out NICs are not on the vSwitch.

The rules count one cluster at a time: the module doesn't check that clusters sharing a host fit its memory and exclusive cores together. The `host-capacity` check counts the VMs of every cluster for memory and storage pools; exclusive cores across clusters are only shown by `autark8s-host-capacity`.

## Rules the checks enforce

Two checks in `autark8s-check` read these files without OpenTofu, and name the file at fault:

- **`host-capacity`:**
  - on each host, the VMs' memory plus `reserve_mib` fits in `hardware.memory_mib`, and the VMs' disks fit in each pool whose size the `storage` block gives: a volume group's, or `images`;
  - the `storage` block describes a layout that can be built: every drive and array it names is in `hardware.drives`, none is used twice, every array carries a volume group (the system array needs none), and `/boot`, the root and the slices fit on their drive, or on the smallest drive of the system array.
  - `autark8s-host-capacity` prints the same figures for every host, with the share of each taken.
- **`requirement-data`:** a host with an encrypted volume group has an encrypted system, which holds the volume groups' keyfiles; and every host of a cluster with `requirements.data: customer` has a `storage` block, an encrypted system and no volume group with `encrypted: false`. The whole host is judged, because customer data lands where nobody picks a volume: pod logs and etcd on the nodes' system disks, and the VMs' Talos config ISOs on the host's root.
