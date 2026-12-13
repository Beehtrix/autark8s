# Hosts, clusters and nodes

autark8s runs Kubernetes in VMs on servers you rent or own. Three words name the pieces.

## A host

- A server, rented or owned, that autark8s installs with AlmaLinux 10 and sets up to run VMs, with libvirt and KVM.
- It runs no workloads itself: only the VMs, their bridges and disks, a firewall, and Alloy for its own metrics and logs.

## A node

- A VM on a host, running Talos Linux: a system for Kubernetes only, managed through its API, with no SSH.
- A node belongs to one cluster, and is a control plane or a worker.

## A cluster

- A Kubernetes cluster made of nodes.
- Its nodes can sit on several hosts, and a host can carry nodes of several clusters, each with its own cores, memory and disks.
- Nodes on different hosts reach each other through a vSwitch, a provider's private network between servers. Without one, a cluster's nodes sit on one host ([the node network](../project/topology.md#the-node-network)).

## What `topology/` records

| File                          | Records                                                                                                     |
| ----------------------------- | ----------------------------------------------------------------------------------------------------------- |
| `topology/hosts/<host>.yaml`  | One host: its address and region, its hardware (CPUs, memory, drives), and how its drives are used          |
| `topology/clusters/<c>.yaml`  | One cluster: its ID, the hosts it may use, its Talos and Kubernetes versions, and its nodes, each on a host |
| `topology/vswitches/<v>.yaml` | One vSwitch: its VLAN, its subnets, and the clusters on it, with their public addresses                     |

[topology.md](../project/topology.md) has every field.

## Where to go next

- [describe-a-host.md](../procedures/describe-a-host.md): a host's file.
- [create-a-cluster.md](../runbooks/create-a-cluster.md): a cluster's file, and the cluster.
