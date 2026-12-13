# Quickstart

From an empty folder to a first cluster that [Flux](concepts/flux-and-the-three-layers.md) keeps in line with your repository. Each step is short, and names the page that has the details. The Project pages describe each folder of a project, and the Capabilities pages add what a cluster can do beyond the base.

A project is your own repository ([a project and the platform](concepts/project-and-platform.md)). It holds what is yours: the hosts, the clusters, the settings and the secrets. The platform's parts arrive by version: the `autark8s` CLI and tools, the host collection for Ansible, the [OpenTofu](concepts/opentofu-roots-and-state.md) modules, and the Kubernetes artifact Flux applies. [examples/reference/](../examples/reference/README.md) is a whole project to read beside this page.

## What you need

- **One or more servers** you can reinstall, that meet [what the install needs](procedures/install-a-host.md#1-a-system-to-start-from). A [host](concepts/hosts-clusters-and-nodes.md) runs AlmaLinux 10, which the install playbook puts on it from whatever Linux it runs.
- **A workstation** with Linux or macOS, bash 5 or later, git and [mise](https://mise.jdx.dev/).
- **A repository on GitHub** for the project. Flux reads it with a deploy key.
- **An S3-compatible bucket** for the OpenTofu state, such as AWS S3, MinIO or Hetzner Object Storage.
- **A DNS zone** at AWS Route 53 or Azure DNS, for each cluster's API name and for the names its apps answer on.
- **Access to `ghcr.io` from your machine and your clusters.** Each release publishes the platform's Kubernetes artifact and its OpenTofu module package there, under the release's tag, such as `@AUTARK8S_TAG@`.
  - **Your machine also reaches `api.github.com` and `tuf-repo-cdn.sigstore.dev`,** to check a release's signature and that its tag is on `main`.
  - **Your clusters also reach `rekor.sigstore.dev`,** where Flux checks the release's signature ([project/kubernetes.md](project/kubernetes.md#how-the-platform-and-your-files-meet)), and more hosts as they take components ([what a cluster reaches outside](concepts/networks.md#what-a-cluster-reaches-outside)).
- **Access from your hosts to their package sources:** `rpm.autark8s.org`, `rpm.grafana.com`, `github.com`, and AlmaLinux's and EPEL's mirrors. dnf picks those mirrors from a list that changes, so they can't be allowed by name.

## 1. Start a project

1. Get the CLI:

   <!-- tabs -->

   **mise** (default)

   ```sh
   mise use -g github:a-h-i/autark8s
   ```

   This installs the latest release's CLI and puts `autark8s` on your `PATH`, with mise activated in your shell (`mise activate`, from [mise's install page](https://mise.jdx.dev/installing-mise.html)). The `autark8s-*` tools need it too.

   **Release archive**

   Get the archive `autark8s-<version>-<os>-<arch>.tar.gz` from [the release](https://github.com/a-h-i/autark8s/releases/tag/@AUTARK8S_TAG@), where `<version>` is the tag without its `v`; it holds `bin/autark8s`. Put it on your `PATH`.
   <!-- /tabs -->

2. Make the project and install its tools:

   ```sh
   autark8s init my-infra
   cd my-infra
   mise trust && mise install && mise lock
   ```

   `init` writes `autark8s.yaml` (the project's settings), `mise.toml` (the tools of the CLI's release, pinned), `AGENTS.md` (the rules for coding agents working in the project), the settings under `kubernetes/settings/` and `talos/oidc.yaml` with placeholder values, and makes the folder a git repository. `mise install` brings the `autark8s-*` commands and every tool they call.

3. Set your domain, `DNS_DOMAIN`, and the certificates' contact address in `kubernetes/settings/dns-vars.yaml`. Hosts and clusters send their metrics and logs to `https://observability.<your domain>`, the observability cluster, which you build later with [Observability](capabilities/observability.md); until then nothing receives them, and that is fine. If your [ingest](concepts/the-observability-ingest.md) is elsewhere, set `observability.base_remote_url` in `autark8s.yaml` ([the project's settings](project/topology.md#autark8syaml-the-projects-settings)).
4. Check the machine:

   ```sh
   autark8s-doctor admin
   ```

   It checks the `admin` [role](concepts/admin-and-repo-roles.md), and says what is missing to decrypt secrets and run OpenTofu: your age key (its line fails until step 2 makes it), `XDG_RUNTIME_DIR` in memory, `xorriso`. On macOS, `autark8s-ramdisk` makes the in-memory folder. [Setting up a workstation](runbooks/set-up-a-workstation.md) has the commands for each: [`xorriso`](runbooks/set-up-a-workstation.md#2-the-root-step-admin), [bash 5 on macOS](runbooks/set-up-a-workstation.md#3-the-tools) and [the folder in memory](runbooks/set-up-a-workstation.md#5-a-folder-in-memory-admin).

## 2. Add yourself as an admin

An admin can decrypt the project's [secrets](concepts/secrets.md) and log in to its hosts.

1. Make your age key, and keep the file private and backed up:

   ```sh
   mkdir -p ~/.config/sops/age
   age-keygen -o ~/.config/sops/age/keys.txt
   ```

   It prints your public key, which starts with `age1`.

2. Add both of your public keys to the project:

   ```sh
   autark8s admin add:age <your name> <age1...>
   autark8s admin add:ssh <your name> ~/.ssh/id_ed25519.pub
   ```

   They go into `autark8s.yaml`, and the CLI writes `.sops.yaml` from it: who can decrypt what, by path. Never edit `.sops.yaml` by hand.

[design/secrets.md](../design/secrets.md) says which key opens which file. [Adding an admin](procedures/add-an-admin.md) is the same step for the next person.

## 3. Describe and install a host

1. Write the host's file:

   ```sh
   autark8s add host host-1 --address <public IPv4> --region <region> --read-hardware
   ```

   `--region` is a name of your choosing for where the server is, such as `fsn1.hetzner`; the nodes on the host get it as `topology.kubernetes.io/region`. The command reads the server over SSH as `root` and writes `topology/hosts/host-1.yaml` with its memory, its drives and every CPU shared, and no storage. Edit it to say which CPUs VMs may pin and how the drives are used. [Topology](project/topology.md) explains every field, and [describing a host](procedures/describe-a-host.md) has the steps.

2. Give the host its disk passphrase:

   ```sh
   autark8s-host-luks-init
   ```

   It writes `ansible/inventory/host_vars/<host>.sops.yaml`. Commit it: a lost passphrase loses the host's encrypted drives.

3. Give the hosts their password for the ingest, once for all hosts. [Observability](capabilities/observability.md#the-hosts) has the command. With no observability cluster yet, set a random one: it goes into that cluster's `ingest-htpasswd` once you build it.
4. Install the host and set it up:

   ```sh
   mise run ansible-deps
   autark8s-ansible install host-1
   autark8s-ansible install host-1 --apply
   autark8s-unlock host-1                  # with an encrypted root
   autark8s host pull host-1
   autark8s-ansible host host-1 --apply
   autark8s-ansible reboot host-1 --apply
   ```

   The first `install` is a dry run that prints what it would erase. **The real run erases every drive of the server.** With an encrypted root, the new system waits for its passphrase at every boot: `autark8s-unlock` gives it ([an encrypted root](concepts/encrypted-root.md)), and `reboot` unlocks for you. `host pull` compares the installed host with its file; commit what it changes. [Hosts](project/hosts.md) describes each playbook, and [Installing a host](procedures/install-a-host.md) the whole procedure.

## 4. Describe a cluster

1. Write the cluster's file:

   ```sh
   autark8s add cluster:topology <cluster> --host host-1 --api-hostname k8s.<cluster>.<DNS_DOMAIN>
   ```

   `<DNS_DOMAIN>` is the domain you set in step 1.3. The cluster starts with one control plane node on the first host. Edit `topology/clusters/<cluster>.yaml` to add nodes, node pools and data disks ([Topology](project/topology.md)). A cluster on several hosts, or with public addresses, also needs a [vSwitch](concepts/networks.md): [putting a cluster on a vSwitch](procedures/put-a-cluster-on-a-vswitch.md).

   Then run the host's setup again: now that the cluster lists the host, it makes the cluster's bridge and, for a control plane, the API proxy the apply in step 6 goes through:

   ```sh
   autark8s-ansible host host-1 --apply
   ```

2. Make the cluster's [Talos](concepts/talos-linux.md) folder, its key and its Talos secrets:

   ```sh
   autark8s add cluster:talos <cluster>
   autark8s-cluster-key-init <cluster>
   autark8s-talos-secrets-init <cluster>
   ```

   The cluster's key lets it decrypt its own secrets and nobody else's. [Talos](project/talos.md) covers the folder, patches of the machine configs, and sign-in to the API through your identity provider.

3. Make the cluster's OpenTofu root:

   ```sh
   autark8s state set --bucket <bucket> --endpoint <https URL> --region <region>
   ```

   Then the root, with the DNS provider that holds your zone, and a file for that provider's credentials:

   <!-- tabs -->

   **Route 53** (default)

   ```sh
   autark8s add cluster:tofu <cluster> --dns route53 --dns-zone-id <zone ID>
   autark8s-secret-skeleton tofu/clusters/<cluster>/dns.sops.yaml access_key_id secret_access_key
   ```

   **Azure DNS**

   ```sh
   autark8s add cluster:tofu <cluster> --dns azure-dns --dns-zone <zone> --dns-resource-group <resource group>
   autark8s-secret-skeleton tofu/clusters/<cluster>/dns.sops.yaml tenant_id subscription_id client_id client_secret
   ```

   <!-- /tabs -->

   Then the state's passphrase, and the bucket's keys if your store needs them:

   ```sh
   autark8s-tofu-state-init <cluster>
   autark8s-secret-skeleton tofu/clusters/<cluster>/backend.sops.yaml access_key_id secret_access_key
   ```

   Fill in each `autark8s-secret-skeleton` file with the `sops edit` command it prints ([the credentials](project/opentofu.md#the-credentials)).

   `add cluster:tofu` takes the CLI's own release of the modules; `--modules` picks another. `state set` is once per project. `autark8s-tofu-state-init` makes the passphrase that encrypts the cluster's state: commit `state.sops.yaml`, because **a lost passphrase loses the state**. [OpenTofu](project/opentofu.md) has the bucket's and the DNS provider's credentials, and other DNS providers.

## 5. Say what the cluster runs

1. Make the cluster's Kubernetes folder, pinned to the CLI's own release of the platform (`--tag` picks another):

   ```sh
   autark8s add cluster:kubernetes <cluster>
   autark8s-render-cluster-vars <cluster>
   ```

   Every cluster gets Cilium, cert-manager, metrics and Alloy. The second command writes the cluster's name, node network and address pools from the topology, and the ingest every cluster sends to into `kubernetes/settings/observability-vars.yaml`; run it again after you change them, the domain or `observability.base_remote_url`.

2. Set your repository's two URLs, once, in `kubernetes/settings/repo-vars.yaml`.
3. Add the optional parts the cluster needs:

   ```sh
   autark8s add component <cluster> <component>
   ```

   | To get                                              | Add                                                                                        |
   | --------------------------------------------------- | ------------------------------------------------------------------------------------------ |
   | Volumes from the nodes' data disks                  | `infra:topolvm`, then `autark8s-render-storage <cluster>`                                  |
   | HTTPS routes, DNS records and public certificates   | `infra:envoy-gateway`, `infra:external-dns:<provider>` and `infra:cert-manager:<provider>` |
   | Metrics and logs sent to your observability cluster | `infra:alloy:write-remote`                                                                 |
   | Postgres                                            | `infra:cloudnative-pg`                                                                     |
   | A secret store, with a path per namespace           | `infra:external-secrets`, then `infra:openbao`                                             |

   `autark8s add component --help` lists them all. Each prints the secrets it needs and the values to change. [Kubernetes](project/kubernetes.md) explains the folder.

4. Check, commit and push:

   ```sh
   mise run check
   git add -A && git commit -m "Add the <cluster> cluster" && git push
   ```

## 6. Build the cluster

```sh
autark8s-tofu <cluster> init
autark8s-tofu <cluster> plan
autark8s-tofu <cluster> apply
```

The wrapper decrypts the state's passphrase and the bucket's keys, and mints a short-lived Talos certificate. The apply creates the VMs on the hosts, boots Talos, forms the cluster and writes the API's DNS record.

## 7. Hand the cluster to Flux

Flux can't install itself, and nothing schedules on a new cluster until it has a network. The bootstrap does what comes in between, once per cluster.

1. Make the cluster's deploy key, and add the public key it prints to your GitHub repository (Settings, Deploy keys), read-only, with the title `flux-<cluster>`:

   ```sh
   autark8s-deploy-key-init <cluster>
   ```

   Commit `talos/<cluster>/bootstrap.sops.yaml`.

2. Run the bootstrap:

   ```sh
   autark8s-cluster-bootstrap <cluster>
   ```

   It installs Cilium, applies the cluster-wide network policies, then installs Flux with the deploy key and the cluster's age key. A second run changes nothing. [design/bootstrap.md](../design/bootstrap.md#3-the-order-and-why) explains the order.

3. Watch Flux take over:

   ```sh
   eval "$(autark8s-kubeconfig <cluster>)"
   kubectl -n flux-system get kustomizations
   ```

   `infra-controllers` becomes Ready first, then `infra-configs`, then `apps`. If a layer stays unready, `kubectl -n flux-system describe kustomization <name>` says why. A fetch error usually means the deploy key isn't on the repository, or `REPO_SYNC_URL` is wrong.

From here, a push to `main` is a deploy.

## Where to go next

| You want                                               | Read                                                                      |
| ------------------------------------------------------ | ------------------------------------------------------------------------- |
| HTTPS for your apps, with DNS records and certificates | [DNS and certificates](capabilities/dns-and-certificates.md)              |
| Dashboards, logs, traces and alerts for every cluster  | [Observability](capabilities/observability.md)                            |
| GitHub Actions runners on your own hardware            | [CI runners](capabilities/ci-runners.md)                                  |
| People signing in with your identity provider          | [Talos](project/talos.md#oidcyaml-sign-in-to-the-api-servers)             |
| Your first app                                         | [Adding an app](runbooks/add-an-app.md)                                   |
| One more cluster, host or admin                        | [Runbooks](runbooks/README.md) and [procedures](procedures/README.md)     |
| To find out what is wrong                              | [Troubleshooting](troubleshooting/README.md)                              |
| A server to rent, when you use Hetzner                 | [`autark8s-hetzner-auction-watch`](cli/autark8s-hetzner-auction-watch.md) |
