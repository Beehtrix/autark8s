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
- **A host gets its proxy** from `autark8s host configure <host> --apply`, once the cluster that lists it has a control plane there. A host that runs none has no proxy.

## What a cluster reaches outside

- **The rule:** a cluster's nodes need outgoing connections to public addresses. Each host passes any VM's traffic to any public IPv4 address, on any port, and blocks the private ranges. The host filters by address only, never by name.
- **Nodes pull images and install Talos themselves.** containerd and Talos make those connections, not a pod, so no pod policy applies to them.
- **A pod is held to its policies.** Every pod is in default deny ([network policies](../../design/networking/network-policies.md#4-what-pods-may-reach-outside)). A component that calls out has an allow beside it: by name on 443 where its hosts are fixed, and to any public address on 80 and 443 where they are open-ended, such as CI runners and the DNS provider you choose.
- **Every cluster reaches these hosts,** whatever its components:
  - `factory.talos.dev`: nodes install Talos from its image factory.
  - `registry.k8s.io`: Talos pulls etcd, CoreDNS and the Kubernetes control plane images from it, as no registry mirror is configured.
  - `ghcr.io`: the kubelet image Talos pulls, the platform's Kubernetes artifact, Flux's controller images (`ghcr.io/fluxcd`), and the Flux Operator's chart and image (`ghcr.io/controlplaneio-fluxcd`).
  - `quay.io`: Cilium's agent, operator and Envoy images.
  - `helm.cilium.io`: Cilium's chart.
  - `rekor.sigstore.dev`: Flux checks the artifact's signature there.
  - `github.com`: Flux fetches your project's repository over SSH (port 22), with the cluster's deploy key.
- **That list is the fixed part, not all of it.** The Talos and Kubernetes images come from the Talos and Kubernetes versions in your cluster's topology file, and the Cilium and Flux ones from the chart and Flux versions in `kubernetes/`, so a version bump can change the hosts. `talosctl image default` prints Talos's list for its version.
- **The rest follows the components your project takes:** the hosts their charts are fetched from, the registries of the images those charts run, and providers such as an ACME server and your DNS provider's API.
- **To allow-list by name,** build the list from your project's manifests: `kustomize build` a cluster's layer for the chart sources and the policy hosts, and `helm template` each chart for the images it runs. Check the list again after each release or chart bump you take.

## Where to go next

- [Topology](../project/topology.md): every field of the three files.
- [Hosts, clusters and nodes](hosts-clusters-and-nodes.md).
