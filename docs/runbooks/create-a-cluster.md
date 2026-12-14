# Creating a cluster

- **The goal:** a new cluster that Flux manages.
- **Triggered by:** a new environment or workload that needs a cluster of its own.

This is one more cluster in a repo that is already your own: the keys, the state bucket, the DNS zone and the settings Flux syncs from are set up as [the quickstart](../quickstart.md) says (sections 2, 4 and 5), and `autark8s-doctor admin` passes. The facts the steps below share with it are there; this page is the order in which a new cluster uses them.

Run every command from the repo root. Steps marked **(person)** create or decrypt [secrets](../concepts/secrets.md), or change an outside account, so a person runs them.

## 1. The topology and the hosts

The cluster's file says which hosts its VMs run on, and that decides what each host is given ([hosts, clusters and nodes](../concepts/hosts-clusters-and-nodes.md)).

1. **The cluster:** `autark8s add cluster:topology <cluster> --host <host> --api-hostname k8s.<cluster>.<DNS_DOMAIN>` writes `topology/clusters/<cluster>.yaml` with the next free cluster ID, each `--host` under `hosts`, and one control plane node on the first. Edit it to add the nodes ([docs/project/topology.md](../project/topology.md)).
2. **A host the repo doesn't know:** [describe-a-host.md](../procedures/describe-a-host.md) writes its host file.
3. **A cluster on more than one host, or with a public address,** on a [vSwitch](../concepts/networks.md): [put-a-cluster-on-a-vswitch.md](../procedures/put-a-cluster-on-a-vswitch.md).
4. **The generated files:**
   1. `autark8s-render-cluster-vars <cluster>` writes `cluster-vars.yaml` and `lb-pools.yaml` into `kubernetes/<cluster>/`, and `kubernetes/settings/observability-vars.yaml`, the ingest every cluster sends to.
   2. `autark8s-render-storage <cluster>`. For a cluster without data disks it writes nothing, and the rest of this step is skipped. Otherwise it writes `storage-classes.yaml` and `topolvm-nodes-patch.yaml` into `kubernetes/<cluster>/controllers/topolvm/`. A refusal names the node and the disk.
   3. Once step 5 has made the cluster's folder, `autark8s add component <cluster> infra:topolvm` lists TopoLVM and those two files in `kubernetes/<cluster>/controllers/kustomization.yaml`. The default class is a patch that sets `storageclass.kubernetes.io/is-default-class: "true"` on one class, or each app sets a class.
5. **The cluster's folders,** as [docs/project/kubernetes.md](../project/kubernetes.md#making-a-clusters-folder) says for the Flux side, and [docs/project/opentofu.md](../project/opentofu.md#making-a-clusters-root) for the OpenTofu root. The root also takes the state bucket and the DNS zone: [the OpenTofu page](../project/opentofu.md#the-credentials).
6. Check that the VMs fit, and that the generated files are current: `autark8s-check --only topology-schema --only host-capacity --only cluster-vars --only storage-classes --only kustomize`, and `autark8s-host-capacity` shows how much of each host the VMs take. Commit.
7. **Each host:** a new one is installed with [install-a-host.md](../procedures/install-a-host.md). One that already runs gets the cluster's bridge, and its API proxy the cluster's API name, with `autark8s host configure <host> --apply`. The apply below reaches the new control planes through that proxy.

## 2. The cluster's secrets

1. **Its keys and [Talos](../concepts/talos-linux.md) secrets (person),** with your age key in place and `XDG_RUNTIME_DIR` in memory, in this order:

   ```
   autark8s-cluster-key-init <cluster>
   autark8s-talos-secrets-init <cluster>
   autark8s-deploy-key-init <cluster>
   ```

   `cluster-key-init` adds the cluster's age recipient to `autark8s.yaml`, which gives the cluster its rule in `.sops.yaml`. Without the `autark8s` CLI installed it prints the `autark8s cluster add:age <cluster> <recipient>` command instead: run it. [design/secrets.md](../../design/secrets.md) says what each file holds.

2. **The deploy key (person),** which [Flux](../concepts/flux-and-the-three-layers.md#the-deploy-key) reads the repository with: add the public key `deploy-key-init` printed to your GitHub repository as a read-only deploy key named `flux-<cluster>` ([the quickstart](../quickstart.md#7-hand-the-cluster-to-flux), section 7).
3. **The [state's](../concepts/opentofu-roots-and-state.md) secrets (person):** `autark8s-tofu-state-init <cluster>` writes `tofu/clusters/<cluster>/state.sops.yaml`; write `backend.sops.yaml` and `dns.sops.yaml` beside it as [the OpenTofu page](../project/opentofu.md#the-credentials) says.
4. **Its telemetry credential (person),** for a cluster that sends its metrics and logs to the observability cluster's [ingest](../concepts/the-observability-ingest.md): the Secret `alloy-ingest` in `kubernetes/<cluster>/controllers/alloy/`, with the cluster's name as the user ([the observability page](../capabilities/observability.md#6-what-sends-to-the-ingest), section 6). The ingest has to know the same pair: [add-an-observability-tenant.md](add-an-observability-tenant.md) adds the cluster's tenant to the observability cluster as well.
5. **The workloads' secrets (person):** each `*.sops.yaml` the cluster's overlays list gets its values with `sops edit`. List them with `find kubernetes -path '*/<cluster>/*' -name '*.sops.yaml'`.

Commit and push them: Flux reads its secrets from git.

## 3. The apply (person)

From `main`:

```
autark8s-tofu <cluster> init
autark8s-tofu <cluster> plan -out="$XDG_RUNTIME_DIR/autark8s/<cluster>/plan.tfplan"
autark8s-tofu <cluster> apply "$XDG_RUNTIME_DIR/autark8s/<cluster>/plan.tfplan"
```

- `init` sets up the S3 backend, with no lock.
- The plan only adds:
  - the cluster's network, and its VMs as the topology sizes them;
  - the API's A records, one per host that runs a control plane, in the hosted zone of `dns.tf`.
- The plan's path is absolute, because `autark8s-tofu` runs tofu in the root's folder. The plan is encrypted like the state.
- Apply within 2 hours. The plan holds the Talos client certificate `autark8s-tofu` minted for it, which lasts that long.

Check: `dig +short <api_hostname>` gives the address of each host that runs a control plane.

## 4. The bootstrap

```
autark8s-cluster-bootstrap <cluster>
```

It waits for the API, installs Cilium and waits for every node to be Ready. Then it applies the security policies, installs the Flux Operator, its secrets and the FluxInstance ([design/bootstrap.md](../../design/bootstrap.md#3-the-order-and-why) says what each phase does). From then on Flux applies `kubernetes/<cluster>/` from `main`.

## 5. Check

```
eval "$(autark8s-kubeconfig <cluster>)"
kubectl get nodes
flux get kustomizations -A
flux get helmreleases -A
kubectl get pvc -A
kubectl -n kube-system rollout status ds/cilium
kubectl -n kube-system rollout status deploy/cilium-operator
```

For a cluster with `app:arc-runners`, also `kubectl get autoscalingrunnersets -A`: `autark8s-ci-lite` and `autark8s-ci-heavy`, `Running`.

Expected:

- Every node `Ready`.
- Every Kustomization and HelmRelease `True`, the Kustomizations at `main`'s latest commit.
- Every PVC `Bound`.
- Cilium and its operator rolled out.

For a cluster with `infra:envoy-gateway`, also:

- `kubectl get gateway -A`: the Gateway `public` is programmed, with an address from the vSwitch.
- `kubectl get clusterissuer letsencrypt-dns01`: ready.

For the cluster with `app:lgtm`, also:

- `kubectl get certificate -A`: every certificate ready, and each name resolves to the Gateway's address.
- `curl -sI https://grafana.<cluster>.<DNS_DOMAIN>/`: the response redirects to your provider's sign-in or serves its page, over a certificate from `letsencrypt-dns01`.
- Grafana: sign in through your OpenID Connect provider; the Mimir, Loki and Tempo data sources test green.
- Radar, with `app:radar`: `https://radar.<cluster>.<DNS_DOMAIN>/` signs you in through the same provider.
- The dead man's switch URL in `alertmanager-dead-mans-switch` receives a ping about every minute.
