# Networks

A cluster has networks of its own, and its API and its public addresses reach the outside in two further ways. [design/networking/cni.md](../../design/networking/cni.md) says how they are built and why.

## The node network and the node bridge

- **Every cluster has a node network,** `10.32.<id>.0/24`, derived from its `id`: a VM's address is in it, from its `ip_last_octet`. A cluster file has no network settings of its own ([the node network](../project/topology.md#the-node-network)).
- **Each host has a bridge for it,** the node bridge, which the VMs plug into:
  - `br-vlan<vlan>` for a cluster on a vSwitch.
  - `br-local-<id>` for a cluster on none. It doesn't reach other hosts, so that cluster's VMs sit on one host.
- **A vSwitch** is a provider's private layer-2 network between servers, such as Hetzner's. It carries a cluster's nodes across hosts. It is described in `topology/vswitches/<vswitch>.yaml` ([putting a cluster on a vSwitch](../procedures/put-a-cluster-on-a-vswitch.md)).
- **A way-out network,** `10.33.<id>.0/24`, on the bridge `br-out-<id>` on each host, carries each VM's default route through its host. Every cluster has one, on a vSwitch or not.

## Public addresses and load-balancer pools

- **A public address block** is a range of addresses from a vSwitch's subnets, listed under `clusters.<cluster>.addresses` in the vSwitch file. A cluster with none takes no public address.
- **Each block becomes a load-balancer pool,** a Cilium address pool. `autark8s-render-cluster-vars <cluster>` writes the blocks into `kubernetes/<cluster>/lb-pools.yaml`.
- **Only a Service labelled `autark8s.org/public-address: "true"`** takes an address from a pool. The worker nodes answer for it on the vSwitch; the control planes don't.

## The API name and the API proxy

- **`api_hostname`** is the DNS name of a cluster's Kubernetes and Talos APIs, by convention `k8s.<cluster>.<DNS_DOMAIN>`. It has one A record for each host that runs one of the cluster's control planes, which the cluster's OpenTofu root creates.
- **The API proxy** runs on each of those hosts, on ports 6443 (Kubernetes) and 50000 (Talos). It reads the name the client asked for and passes the connection to a control plane of that cluster, or to another host while its own are down. The API is therefore reached before the cluster has a pod network ([design/networking/api-proxy.md](../../design/networking/api-proxy.md)).
- **A host gets its proxy** from `autark8s-ansible host <host> --apply`, once the cluster that lists it has a control plane there. A host that runs none has no proxy.

## Where to go next

- [Topology](../project/topology.md): every field of the three files.
- [Hosts, clusters and nodes](hosts-clusters-and-nodes.md).
