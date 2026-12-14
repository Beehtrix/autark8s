# The libvirt exporter's metrics

What the metrics of `prometheus-libvirt-exporter` mean on the hosts. Each host runs the exporter, Alloy scrapes it, and the series land in the tenant `hosts` under the job `libvirt` ([docs/project/hosts.md](../../docs/project/hosts.md#host-configure) says what `autark8s host configure` sets up).

This page holds only what has been checked, against the exporter's source (v2.6.2) and libvirt's API reference. A metric that isn't here hasn't been looked at.

## Storage pools

One series per pool and metric, labelled `storage_pool`. The exporter lists every pool, running or not, and asks libvirt for its info ([`virStoragePoolGetInfo`](https://libvirt.org/html/libvirt-libvirt-storage.html#virStoragePoolGetInfo)). The three sizes come from that one answer, so `capacity = allocation + available` always holds.

What the sizes mean depends on the pool's type. A host has two:

| Pool type                       | The host's pools                                                               | Capacity                                       | Allocation                                 | Available                     |
| ------------------------------- | ------------------------------------------------------------------------------ | ---------------------------------------------- | ------------------------------------------ | ----------------------------- |
| `logical` (an LVM volume group) | each volume group of the host file's `storage` block, such as `vms` and `data` | The volume group's size                        | The sizes of its logical volumes, added up | The volume group's free space |
| `dir` (a directory)             | `images`                                                                       | The size of the filesystem the directory is on | That filesystem's used space               | That filesystem's free space  |

### `libvirt_storage_pool_allocation_bytes`

- **In a `logical` pool, it is space promised, not space used.** A VM's disk is a logical volume, and it counts in full from the moment it is created, however little the VM has written.
  - So the number moves only when a VM or a disk is added, removed or resized, which is a change to the topology: it is the sum of the `system_disk_gib` and `data_disks` of the VMs that sit in the pool, in `topology/clusters/`. `autark8s-host-capacity` checks that plan before anything is created.
  - How full a VM's disk really is shows only from inside the VM: the node's filesystem metrics and TopoLVM's, in the clusters' own metrics.
  - An alert on "pool almost full" would fire for good on a host that is planned full, and say nothing.
- **In a `dir` pool, it is the used space of the whole filesystem,** not of the pool's directory, and it lags: it reads a little less than `df`. For `images`, read the root filesystem from the node exporter instead.

### `libvirt_storage_pool_capacity_bytes`

- **`logical`:** the volume group's size. It is slightly under the `size_gib` in the host file, because LVM keeps a little for its own metadata.
- **`dir`:** the size of the filesystem the directory is on. For `images` that is the root filesystem, whose size is about `storage.system.root_gib`.
- It changes only when the host's storage does.

### `libvirt_storage_pool_available_bytes`

- **`logical`:** the volume group's free space, which is what is left to give to a new VM disk on that host. This is the number to read before adding a VM or growing a disk.
- **`dir`:** the filesystem's free space, lagging like its allocation.
- `available / capacity` is the pool's free share.

### `libvirt_storage_pool_state`

The pool's state as a number, from libvirt's [`virStoragePoolState`](https://libvirt.org/html/libvirt-libvirt-storage.html#virStoragePoolState):

| Value | State        | Meaning                          |
| ----- | ------------ | -------------------------------- |
| 0     | inactive     | Not running                      |
| 1     | building     | Being initialised, not available |
| 2     | running      | Running normally                 |
| 3     | degraded     | Running degraded                 |
| 4     | inaccessible | Running, but not accessible      |

- Every pool reads 2. Anything else on a pool that VMs use is a fault: a VM whose disk is in a pool that isn't running can't start.
- A pool that is defined but not started still has a series, with the value 0, because the exporter lists inactive pools too.

### `libvirt_storage_pool_timed_out`

- **0:** libvirt answered for this pool within the exporter's timeout, 3 seconds by default (`--exporter.timeout`).
- **1:** it didn't. In that scrape the pool's other four series are missing.
- **No series at all for a pool:** libvirt answered with an error. The exporter then writes neither this series nor the other four, and logs `failed to collect storage pool`.
- It says something about libvirt's responsiveness, not about the pool's contents.

## Metrics Alloy drops

Alloy drops these before they leave the host (`prometheus.relabel "libvirt"` in the Alloy role's config, `ansible/ansible_collections/autark8s/host/roles/alloy/templates/config.alloy.j2`).

### `libvirt_domain_vcpu_*`

Every one of them repeats something already sent:

| Metric                                                       | What it is                                                                                                                    | Use instead                                                                       |
| ------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| `libvirt_domain_vcpu_delay_seconds_total`                    | The time a vCPU's thread waited in the host's run queue. libvirt exposes the same time to the VM as steal time.               | The node's `node_cpu_seconds_total{mode="steal"}`, in the cluster's own metrics   |
| `libvirt_domain_vcpu_wait_seconds_total`                     | The same wait from another kernel counter, which needs scheduler statistics turned on. It reads 0 on every vCPU without them. | The same                                                                          |
| `libvirt_domain_vcpu_time_seconds_total`                     | The host CPU time a vCPU's thread used.                                                                                       | `container_cpu_usage_seconds_total{vm="<name>"}`, the whole VM's cost to its host |
| `libvirt_domain_vcpu_state`                                  | 1 for a running vCPU.                                                                                                         | `libvirt_domain_info_state`                                                       |
| `libvirt_domain_vcpu_current`, `libvirt_domain_vcpu_maximum` | How many vCPUs the VM has.                                                                                                    | The topology                                                                      |

- **Delay and steal are the same number:** totals since boot, read at the same moment, agree closely.
- **A VM costs its host more CPU than the node reports as busy:** the cgroup metric shows the host's side of that.

### `libvirt_domain_job_info_*` and `libvirt_domain_openstack_info`

- **`job_info`:** the progress of a migration, a save or a backup run through libvirt. Nothing here runs one, so they stay at zero.
- **`openstack_info`:** the instance details OpenStack writes into a VM's definition. Nothing here runs OpenStack.
