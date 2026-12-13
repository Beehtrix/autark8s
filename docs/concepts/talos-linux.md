# Talos Linux

Every node of a cluster is a VM that runs Talos Linux: an operating system for Kubernetes and nothing else. [design/control-plane.md](../../design/control-plane.md#2-what-runs-there) says what runs on a control plane.

## No SSH

- A node has no shell and no SSH. It is managed through the Talos API, on port 50000.
- `talosctl` is the client. `autark8s-talosconfig <cluster>` makes it a talosconfig: a client certificate from the cluster's OS CA, valid 12 hours (`--hours` changes it), written under `$XDG_RUNTIME_DIR/autark8s/<cluster>/`. The command prints its path.
- It needs your age key, because the CA is in `talos/<cluster>/secrets.sops.yaml`. A certificate can't be revoked, so the short life is how access ends ([design/sign-in-and-roles.md](../../design/sign-in-and-roles.md#4-admins)).
- The API's name, `api_hostname`, reaches a host's proxy first ([networks](networks.md#the-api-name-and-the-api-proxy)).

## The machine config

- A node's settings are its machine config. You don't edit it on the node: OpenTofu renders one per VM from the topology and the cluster's Talos secrets, and the apply gives each VM its config.
- To change a node, add a patch under `talos/<cluster>/patches/` and apply the root again ([Talos](../project/talos.md#clusterpatches-the-clusters-own-patches), [OpenTofu roots and state](opentofu-roots-and-state.md)).
- The Talos and Kubernetes versions are the cluster's file, `talos_version` and `kubernetes_version` ([Topology](../project/topology.md)).
- The Talos secrets bundle is made once per cluster, by `autark8s-talos-secrets-init <cluster>`, and is encrypted to the admins.

## Where to go next

- [Talos](../project/talos.md): the folder, the patches, and reaching a cluster.
- [Hosts, clusters and nodes](hosts-clusters-and-nodes.md): where a node sits.
