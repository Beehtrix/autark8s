# Putting a cluster on a vSwitch

Connects a cluster's hosts through a vSwitch, a provider's private network between servers, so its nodes on different hosts share one network, and so it can hold public addresses from the vSwitch's subnets.

- **Needs:** each of the cluster's hosts has a host file ([describe-a-host.md](describe-a-host.md)) and is listed in `topology/clusters/<cluster>.yaml`.
- **Leaves:** `topology/vswitches/<vswitch>.yaml` naming the cluster, every host of the cluster connected to the vSwitch, and, for a running cluster, its VMs on the vSwitch's bridge.
- **A new cluster** stops after step 3: each host's bridge appears with its next `autark8s host configure <host> --apply`, before any VM exists. **A running cluster** also takes step 4, which moves its VMs off their old bridge, and is down for about a minute in it.

Run every command from the repo root. `<cluster>` is the cluster, `<id>` its ID, `<vswitch>` the vSwitch and `<vlan>` its VLAN. [docs/project/topology.md](../project/topology.md#vswitchesnameyaml-one-per-vswitch) has every field of the file. What the `host` playbook does, step by step: [host](../reference/playbooks/host.md).

## 1. The vSwitch

<!-- tabs -->

**At Hetzner**

For a new one:

```sh
autark8s-robot vswitch create <vswitch> --vlan <4000-4091>
autark8s-robot vswitch pull <vswitch>
```

`pull` writes `topology/vswitches/<vswitch>.yaml` with what Robot owns: its ID, its VLAN and its subnets. A public subnet is ordered in Robot; `pull --force` reads it into the file afterwards.

**Elsewhere**

Create the private network in the provider's panel or API, on a VLAN from 4000 to 4091, then write its file:

```sh
autark8s vswitch add <vswitch> --vlan <vlan>
```

When the provider routes a public subnet to it, add the subnet under `subnets` in the file, with its gateway.

<!-- /tabs -->

## 2. The cluster

Add the cluster under `clusters` in the file, with the public addresses it may hand out, or none:

```yaml
clusters:
  <cluster>: { addresses: [{ ip: "<address>", prefix: 32 }] }
```

Check it: `autark8s-check --only topology-schema`. For a cluster already in the repo, run `mise run check` too.

For a cluster with public addresses, run `autark8s-render-cluster-vars <cluster>` and commit its `lb-pools.yaml`: the `cluster-vars` check fails while it is out of date.

## 3. The hosts

<!-- tabs -->

**At Hetzner**

```sh
autark8s-robot vswitch sync <vswitch>            # shows the changes
autark8s-robot vswitch sync <vswitch> --apply    # makes the vSwitch's servers the hosts of its clusters
autark8s-robot vswitch status <vswitch>
```

`status` shows every server `ready`; Robot takes a minute or two to connect one. In Robot, the firewall must be off for each server: it applies to vSwitch packets too.

**Elsewhere**

In the provider's panel or API, connect each host of the vSwitch's clusters to the private network, on the uplink in its host file. A provider firewall must pass the VLAN's packets.

<!-- /tabs -->

## 4. A running cluster's VMs

1. **The new bridges:** `autark8s host configure <each host> --apply`.
   - Expected: `br-vlan<vlan>` exists, with the port `vlan<vlan>` on the uplink, MTU 1400.
   - The old bridge, such as `br-local-<id>`, stays: the role keeps a bridge the topology dropped while VMs have ports on it, and only removes its addresses. It has none, so the running VMs and the forwarded API ports are untouched.
2. **(person)** Tell the cluster's users that it goes down for a few minutes.
3. **The NICs:** `autark8s-tofu <cluster> plan -out="$XDG_RUNTIME_DIR/autark8s/<cluster>/plan.tfplan"`, and read it: `autark8s-tofu <cluster> show "$XDG_RUNTIME_DIR/autark8s/<cluster>/plan.tfplan"`.
   - Expected: each VM changes in place, and only its node NIC's bridge, from the old bridge to `br-vlan<vlan>`. `terraform_data.vms` changes in place too. Any other change to the cluster in the same commit, such as new VMs, shows up beside them.
   - **Stop** if a volume is destroyed or replaced, or a VM is on another host's provider.

   Then `autark8s-tofu <cluster> apply "$XDG_RUNTIME_DIR/autark8s/<cluster>/plan.tfplan"`.

4. **The check:** on each host, `ssh root@<ip> virsh domiflist <vm>` shows each VM's node NIC on `br-vlan<vlan>`. The running VMs move without a restart. When one still shows the old bridge, restart the VMs one at a time, the control plane first.
5. **The nodes:**

   ```
   eval "$(autark8s-kubeconfig <cluster>)"
   kubectl wait node --all --for=condition=Ready --timeout=10m
   kubectl -n kube-system rollout status ds/cilium
   kubectl -n kube-system rollout status ds/cilium-envoy
   ```

   - Expected: every node `Ready` and both DaemonSets rolled out. The workers showed `NotReady` for about a minute while their NICs moved; that is the downtime.
   - `kubectl -n kube-system exec <cilium pod> -c cilium-agent -- cilium-dbg status` shows WireGuard with one peer for each other node.

6. **The old bridge:** `autark8s host configure <each host> --apply` deletes it, as no VM uses it any more. Without this, it stays, empty.
7. **Public addresses,** when the cluster takes them from the vSwitch: `autark8s-prove-public-reply <cluster> <hostname>` prints `PASS` for each; [public-address-not-answering.md](../troubleshooting/public-address-not-answering.md) says what a healthy address looks like and how to read a capture.

When it doesn't work: [cross-vswitch-connectivity.md](../troubleshooting/cross-vswitch-connectivity.md).
