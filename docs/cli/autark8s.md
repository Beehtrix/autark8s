# autark8s CLI

## autark8s

Create and maintain autark8s projects

**Synopsis**

Creates an autark8s project and adds its parts to it: hosts, clusters, vSwitches, components and admins. Starter files pass their schemas, and a command never replaces a file that exists: it stops instead. `autark8s generate` is the one exception, and asks first. The project's shared files, such as `autark8s.yaml`, `.sops.yaml` and a cluster's `kustomization.yaml` files, it edits in place.

A command works on the nearest folder, from the working folder upwards, that holds `autark8s.yaml`. `--project` starts the search in another folder.

`autark8s init` pins this command and the autark8s tools in the project's `mise.toml`, so `mise install` gives everyone on the project the same versions.

**Examples**

```text
  autark8s init infra
  autark8s --project infra add host epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144
```

**Options**

```text
  -h, --help             help for autark8s
      --project string   a folder inside the project to work on (default ".")
  -v, --version          version for autark8s
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project
* [autark8s admin](#autark8s-admin)	 - Manage the project's admins
* [autark8s cluster](#autark8s-cluster)	 - Manage a cluster's settings in the project
* [autark8s generate](#autark8s-generate)	 - Write one of init's starter files again
* [autark8s host](#autark8s-host)	 - Keep a host file in step with its server
* [autark8s init](#autark8s-init)	 - Make a folder an autark8s project
* [autark8s sops](#autark8s-sops)	 - Manage the project's SOPS configuration
* [autark8s state](#autark8s-state)	 - Manage where the clusters' OpenTofu state is kept
* [autark8s update](#autark8s-update)	 - Move the project to a newer release of autark8s

## autark8s add

Add a part to the project

**Options**

```text
  -h, --help   help for add
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s add cluster:kubernetes](#autark8s-add-clusterkubernetes)	 - Add a cluster's folder under kubernetes/
* [autark8s add cluster:talos](#autark8s-add-clustertalos)	 - Add a cluster's folder for its Talos machine config patches
* [autark8s add cluster:tofu](#autark8s-add-clustertofu)	 - Add a cluster's OpenTofu root
* [autark8s add cluster:topology](#autark8s-add-clustertopology)	 - Add a cluster's starter file to the topology
* [autark8s add component](#autark8s-add-component)	 - Add an optional part of the platform to a cluster
* [autark8s add host](#autark8s-add-host)	 - Add a host's starter file to the topology
* [autark8s add vswitch](#autark8s-add-vswitch)	 - Add a vSwitch's starter file to the topology

## autark8s add cluster:kubernetes

Add a cluster's folder under kubernetes/

**Synopsis**

Writes `kubernetes/<name>/`: the cluster's Flux entry, `<name>.autark8s.yaml` with the platform's release, and `controllers/`, `configs/` and `apps/` with the parts every cluster runs. The cluster must be in the topology.

`cluster-vars.yaml` and `lb-pools.yaml` are not written: `autark8s-render-cluster-vars` makes them.

```text
autark8s add cluster:kubernetes <name> [flags]
```

**Examples**

```text
  autark8s add cluster:kubernetes production
  autark8s add cluster:kubernetes production --tag @AUTARK8S_TAG@
```

**Options**

```text
      --artifact string   the oci:// address of the platform's Kubernetes artifact; by default this CLI's release, on ghcr.io
      --digest string     the release's digest (sha256:...), to pin it
  -h, --help              help for cluster:kubernetes
      --insecure          the registry has no TLS
      --tag string        the release's tag; by default this CLI's
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add cluster:talos

Add a cluster's folder for its Talos machine config patches

**Synopsis**

Writes `talos/<name>/patches/`, with an empty folder for each place a patch of the cluster can go: `all`, `controlplane`, `worker`, one per node pool of the topology, and `nodes`. The cluster must be in the topology.

The cluster's secrets are not written: the command names the scripts that make them.

```text
autark8s add cluster:talos <name> [flags]
```

**Examples**

```text
  autark8s add cluster:talos production
```

**Options**

```text
  -h, --help   help for cluster:talos
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add cluster:tofu

Add a cluster's OpenTofu root

**Synopsis**

Writes `tofu/clusters/<name>/`: the state's backend, a libvirt provider per host of the cluster, and the autark8s modules. The cluster must be in the topology.

Without `--modules` it takes this CLI's release. Given the modules on `ghcr.io` by `?tag=`, it reads the digest the tag names, verifies its signature with `cosign` as `autark8s update` does, and writes the sources by `?digest=`: OpenTofu then fetches only what was verified. A folder, a mirror or a `?digest=` is written as given.

With `--dns` it also writes `dns.tf`, which creates the cluster's records at that provider from the credentials in the root's `dns.sops.yaml`; without it the root only outputs the records.

```text
autark8s add cluster:tofu <name> [flags]
```

**Examples**

```text
  autark8s add cluster:tofu production
  autark8s add cluster:tofu ci --modules "oci://ghcr.io/a-h-i/autark8s/tofu?tag=@AUTARK8S_TAG@" --dns route53 --dns-zone-id Z0123456789ABCDEFGHIJ
```

**Options**

```text
      --dns string                  the DNS provider that holds the cluster's records: route53 or azure-dns; without it the root only outputs the records
      --dns-resource-group string   with --dns azure-dns: the zone's resource group, written as the default of dns_resource_group
      --dns-zone string             with --dns azure-dns: the zone's name, written as the default of dns_zone_name
      --dns-zone-id string          with --dns route53: the hosted zone's ID, written as the default of dns_zone_id
  -h, --help                        help for cluster:tofu
      --modules string              where the autark8s modules are: an oci:// address of the module package, with ?tag=<release> for one release, or a folder; by default this CLI's release, on ghcr.io
      --state-bucket string         the S3-compatible bucket that holds the state (default: state.bucket in autark8s.yaml)
      --state-endpoint string       the https URL of the bucket's S3 endpoint (default: state.endpoint)
      --state-region string         the bucket's region (default: state.region)
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add cluster:topology

Add a cluster's starter file to the topology

**Synopsis**

Writes `topology/clusters/<name>.yaml` with one control plane node on the first host. Edit it to add nodes and pools.

```text
autark8s add cluster:topology <name> [flags]
```

**Examples**

```text
  autark8s add cluster:topology production --host xeon-w2145 --host ryzen-8700 --host epyc-7502 --api-hostname k8s.production.infra.example.com
  autark8s add cluster:topology ci --host xeon-w2145 --api-hostname k8s.ci.infra.example.com
```

**Options**

```text
      --api-hostname string         the DNS name of the cluster's API
      --data string                 the data the cluster may hold: internal or customer (default "internal")
  -h, --help                        help for cluster:topology
      --host strings                a host the cluster may run VMs on; repeat it, the first gets the control plane node
      --id int                      the cluster's ID, 1 to 127 (default: the lowest no cluster has)
      --kubernetes-version string   the Kubernetes version (default "v1.37.3")
      --storage-pool string         the first host's volume group for the node's disk (default "vms")
      --talos-version string        the Talos version (default "v1.14.7")
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add component

Add an optional part of the platform to a cluster

**Synopsis**

Adds the component's entries to the cluster's `kustomization.yaml` files under `kubernetes/<cluster>/`, keeping what is there. An app also gets a folder of starter files under `kubernetes/<cluster>/apps/`, which the cluster owns from then on. A cluster that already has the component is left as it is.

Secrets are not written: the command says which files to add and which values to change.

Components:

- `app:arc-runners`: GitHub Actions runner scale sets, a lite and a heavy one
- `app:buildkit`: BuildKit: image builds for the runners, with a cache on a volume
- `app:forgejo`: Forgejo: a git forge, with its Postgres database and the database's backups
- `app:lgtm`: LGTM: Mimir, Loki, Tempo, Grafana and Alertmanager, for the cluster that holds every cluster's signals
- `app:radar`: Radar: a view of the cluster's resources and their health, behind single sign-on
- `app:zot`: Zot: a pull-through cache of the registries the cluster pulls from
- `infra:actions-runner-controller`: Actions Runner Controller: the controller for GitHub Actions runner sets, with its metrics
- `infra:alloy:traces`: Alloy takes OpenTelemetry traces and logs from the cluster's pods, on each node
- `infra:alloy:write-local`: Alloy writes metrics and logs to the backends in this cluster: for the cluster that runs them
- `infra:alloy:write-remote`: Alloy writes metrics and logs to the observability cluster's ingest address, with a credential
- `infra:cert-manager:azure-dns`: The issuer letsencrypt-dns01: Let's Encrypt certificates, proven through Azure DNS
- `infra:cert-manager:route53`: The issuer letsencrypt-dns01: Let's Encrypt certificates, proven through AWS Route 53
- `infra:cert-manager:selfsigned`: A self-signed issuer, for a cluster that serves nothing to the outside
- `infra:cloudnative-pg`: CloudNativePG: the Postgres operator, with its clusters' metrics and alerts
- `infra:envoy-gateway`: Envoy Gateway: the cluster's Gateway for HTTPS routes, on addresses from its load-balancer pool
- `infra:external-dns:azure-dns`: external-dns writes the cluster's DNS records to Azure DNS
- `infra:external-dns:route53`: external-dns writes the cluster's DNS records to AWS Route 53
- `infra:external-secrets`: External Secrets Operator, with its alerts
- `infra:image-automation`: Flux image automation: Flux commits new image tags to the project's repository
- `infra:openbao`: OpenBao: a secret store on Raft, unsealed through KMIP, with daily snapshots and its alerts
- `infra:topolvm`: TopoLVM: volumes from the data disks the topology gives the cluster's nodes

```text
autark8s add component <cluster> <component> [flags]
```

**Examples**

```text
  autark8s add component production infra:envoy-gateway
  autark8s add component production app:zot
```

**Options**

```text
  -h, --help   help for component
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add host

Add a host's starter file to the topology

**Synopsis**

Writes `topology/hosts/<name>.yaml` with every CPU shared and no storage. Edit it to say which CPUs are exclusive and how the drives are used.

With `--read-hardware` it reads the server's memory, CPUs, uplink and drives over SSH as `root@<address>`, with your `ssh` and its settings, and changes nothing on the server. The first time `ssh` meets the server it asks you to accept its host key and keeps it in `~/.ssh/known_hosts`, where the install checks it. Without it, give `--cpus` and `--memory-mib`, and add the uplink and the drives by hand.

```text
autark8s add host <name> [flags]
```

**Examples**

```text
  autark8s add host epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --read-hardware
  autark8s add host epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144
```

**Options**

```text
      --address string   the host's public IPv4 address
      --cpus int         how many CPUs the host has, counting threads
  -h, --help             help for host
      --memory-mib int   the host's memory in MiB
      --read-hardware    read the CPUs, memory, uplink and drives over SSH as root, instead of taking --cpus and --memory-mib
      --region string    where the host is, such as fsn1.hetzner
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s add vswitch

Add a vSwitch's starter file to the topology

**Synopsis**

Writes `topology/vswitches/<name>.yaml` with the clusters on it and no public addresses. Edit it to add the subnets and each cluster's addresses.

```text
autark8s add vswitch <name> [flags]
```

**Examples**

```text
  autark8s add vswitch ingress --cluster ci
```

**Options**

```text
      --cluster strings   a cluster whose nodes are on the vSwitch; repeat it
  -h, --help              help for vswitch
      --vlan int          the vSwitch's VLAN ID, 4000 to 4091 (default: the lowest no vSwitch has)
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s add](#autark8s-add)	 - Add a part to the project

## autark8s admin

Manage the project's admins

**Options**

```text
  -h, --help   help for admin
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s admin add:age](#autark8s-admin-addage)	 - Let an admin decrypt the project's secrets
* [autark8s admin add:ssh](#autark8s-admin-addssh)	 - Add an admin's SSH public key to the project
* [autark8s admin check:age](#autark8s-admin-checkage)	 - Check the admins' and the clusters' age keys in the project
* [autark8s admin check:ssh](#autark8s-admin-checkssh)	 - Check the admins' SSH public keys in the project
* [autark8s admin remove](#autark8s-admin-remove)	 - Remove an admin from the project

## autark8s admin add:age

Let an admin decrypt the project's secrets

**Synopsis**

Sets `admins.<name>.age_key` in `autark8s.yaml` to the admin's age recipient, the public key `age-keygen -y` prints, and rewrites `.sops.yaml` from it.

The secrets that exist are re-encrypted by a person, with the command this prints.

```text
autark8s admin add:age <name> <age recipient> [flags]
```

**Examples**

```text
  autark8s admin add:age ada age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p
```

**Options**

```text
  -h, --help   help for add:age
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s admin add:ssh

Add an admin's SSH public key to the project

**Synopsis**

Sets `admins.<name>.ssh_key` in `autark8s.yaml`. The key is given itself, as a `.pub` file holds it, or as the path of that file: a path that does not end in `.pub` gets it, so the private key is never read.

The key's comment is dropped; the name says whose it is. An admin has one key: a second key of the same person gets a name of its own.

```text
autark8s admin add:ssh <name> <public key | path to its file> [flags]
```

**Examples**

```text
  autark8s admin add:ssh ada ~/.ssh/id_ed25519
  autark8s admin add:ssh bob "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
```

**Options**

```text
  -h, --help   help for add:ssh
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s admin check:age

Check the admins' and the clusters' age keys in the project

**Synopsis**

Reads every `admins.<name>.age_key` and `clusters.<name>.age_key` in `autark8s.yaml` and prints each admin or cluster whose key is not one `add:age` would write: a key that does not parse as an age recipient, or another admin or cluster has. It changes nothing, and fails when a key is wrong.

```text
autark8s admin check:age [flags]
```

**Examples**

```text
  autark8s admin check:age
```

**Options**

```text
  -h, --help   help for check:age
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s admin check:ssh

Check the admins' SSH public keys in the project

**Synopsis**

Reads every `admins.<name>.ssh_key` in `autark8s.yaml` and prints each admin whose key is not one `add:ssh` would write: a key that does not parse as its kind, has a comment, or another admin has. It changes nothing, and fails when a key is wrong.

```text
autark8s admin check:ssh [flags]
```

**Examples**

```text
  autark8s admin check:ssh
```

**Options**

```text
  -h, --help   help for check:ssh
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s admin remove

Remove an admin from the project

**Synopsis**

Removes `admins.<name>` from `autark8s.yaml`, with the admin's SSH key and age key, and rewrites `.sops.yaml` when the admin had an age key. The last admin with an age key is not removed.

```text
autark8s admin remove <name> [flags]
```

**Examples**

```text
  autark8s admin remove bob
```

**Options**

```text
  -h, --help   help for remove
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s cluster

Manage a cluster's settings in the project

**Options**

```text
  -h, --help   help for cluster
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s cluster add:age](#autark8s-cluster-addage)	 - Let a cluster decrypt its own secrets

## autark8s cluster add:age

Let a cluster decrypt its own secrets

**Synopsis**

Sets `clusters.<cluster>.age_key` in `autark8s.yaml` to the cluster's age recipient, which `autark8s-cluster-key-init` prints, and rewrites `.sops.yaml` from it: secrets under `kubernetes/<cluster>/` are then encrypted to the admins and the cluster.

Check every age key in the project with `autark8s admin check:age`.

```text
autark8s cluster add:age <cluster> <age recipient> [flags]
```

**Examples**

```text
  autark8s cluster add:age production age1q6p36q69rash3ay9dm5gukxpzfdwwq9y7dwkl0e8eez2qq40kd5scwkn92
```

**Options**

```text
  -h, --help   help for add:age
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s cluster](#autark8s-cluster)	 - Manage a cluster's settings in the project

## autark8s generate

Write one of init's starter files again

**Synopsis**

Writes each named starter file, by its path in the project, as `autark8s init` does: `mise.toml`, `ansible/requirements.yml`, `AGENTS.md`, `.gitignore`, `.editorconfig`, `.prettierrc.yaml`, `.prettierignore`, `.gitleaks.toml`, `talos/oidc.yaml`, `kubernetes/settings/kustomization.yaml`, `kubernetes/settings/dns-vars.yaml`, `kubernetes/settings/azure-dns-vars.yaml`, `kubernetes/settings/operator-oidc-vars.yaml`, `kubernetes/settings/repo-vars.yaml`.

A file already there is replaced only once you answer yes, or with `--yes`; what it held is lost, so commit it first. Without a terminal to ask on and without `--yes`, it is kept.

```text
autark8s generate <file>... [flags]
```

**Examples**

```text
  autark8s generate AGENTS.md .gitleaks.toml
  autark8s generate mise.toml --yes
```

**Options**

```text
  -h, --help           help for generate
      --tools string   the autark8s tools to pin: a release's tag, or a folder that holds the tree (default "@AUTARK8S_TAG@")
  -y, --yes            replace a file already there without asking
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects

## autark8s host

Keep a host file in step with its server

**Options**

```text
  -h, --help   help for host
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s host pull](#autark8s-host-pull)	 - Replace a host file's hardware block with what its server has

## autark8s host pull

Replace a host file's hardware block with what its server has

**Synopsis**

Reads the memory, CPUs, uplink and drives of the server at the host file's `address` over SSH as `root`, with your `ssh` and its settings, and changes nothing on the server. It replaces the `hardware` block of `topology/hosts/<name>.yaml`, comments in it included, and keeps every other line, and prints each line it took out (`-`) and put in (`+`). It writes nothing when the block already matches.

It never edits the `storage` block: when a drive it names has gone or changed, edit it yourself. Nor does it edit `cpus`: it compares the server's CPUs with `cpus.exclusive` and `cpus.shared`, names the CPUs a pool holds that the server lacks and the server's CPUs that no pool holds, and then exits non-zero.

```text
autark8s host pull <name> [flags]
```

**Examples**

```text
  autark8s host pull epyc-7502
```

**Options**

```text
  -h, --help   help for pull
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Keep a host file in step with its server

## autark8s init

Make a folder an autark8s project

**Synopsis**

Makes the folder a git repository if it is not in one, and writes:

- `autark8s.yaml`, which marks it as a project's root;
- `mise.toml`, with the autark8s tools;
- `AGENTS.md`, the rules for coding agents working in the project;
- `.gitignore`, `.editorconfig`, `.gitleaks.toml` and Prettier's two files;
- `talos/oidc.yaml`, `ansible/requirements.yml` and `kubernetes/settings/`, with placeholder values.

The folder is created if it does not exist. A file already there is kept; a project file already there stops it. `autark8s generate` writes a starter file again.

```text
autark8s init [directory] [flags]
```

**Examples**

```text
  autark8s init infra
  autark8s init --tools @AUTARK8S_TAG@
```

**Options**

```text
  -h, --help           help for init
      --tools string   the autark8s tools to pin: a release's tag, or a folder that holds the tree (default "@AUTARK8S_TAG@")
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects

## autark8s sops

Manage the project's SOPS configuration

**Options**

```text
  -h, --help   help for sops
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s sops render](#autark8s-sops-render)	 - Write .sops.yaml from autark8s.yaml

## autark8s sops render

Write .sops.yaml from autark8s.yaml

**Synopsis**

Writes `.sops.yaml` from the admins' and the clusters' age keys in `autark8s.yaml`: a rule per cluster that has a key, and one for what only admins read.

With `--check` it writes nothing and fails when the file is not what it would write.

```text
autark8s sops render [flags]
```

**Examples**

```text
  autark8s sops render
  autark8s sops render --check
```

**Options**

```text
      --check   write nothing; fail when .sops.yaml is not current
  -h, --help    help for render
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s sops](#autark8s-sops)	 - Manage the project's SOPS configuration

## autark8s state

Manage where the clusters' OpenTofu state is kept

**Options**

```text
  -h, --help   help for state
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s state set](#autark8s-state-set)	 - Set the bucket that holds every cluster's OpenTofu state

## autark8s state set

Set the bucket that holds every cluster's OpenTofu state

**Synopsis**

Writes `state` in `autark8s.yaml`: an S3-compatible bucket, its region and its endpoint. `autark8s add cluster:tofu` writes them into each root it adds; a root already there keeps what it has. The bucket is not created.

```text
autark8s state set [flags]
```

**Examples**

```text
  autark8s state set --bucket example-tofu-state --region region-1 --endpoint https://s3.region-1.example.com
```

**Options**

```text
      --bucket string     the bucket's name
      --endpoint string   the https URL of the bucket's S3 endpoint
  -h, --help              help for set
      --region string     the bucket's region
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s state](#autark8s-state)	 - Manage where the clusters' OpenTofu state is kept

## autark8s update

Move the project to a newer release of autark8s

**Synopsis**

Moves the project from the release it pins to the newest full release GitHub lists, or to `--to`, one release at a time, on a new branch `deps/autark8s` (`deps/autark8s-1`, … when the name is taken) made from HEAD, with one commit per release: `chore(deps): update autark8s to vX.Y.Z`. It changes only files, never a cluster or a host, and pushes nothing.

Moving to a newer minor line, it skips a patch release of an older line made on that line's branch `release/vX.Y`: a fix lands on `main` first, so the newer line already holds it.

Each commit moves every pin of the release: `mise.toml`, `ansible/requirements.yml`, each cluster's OpenTofu modules and each cluster's OCIRepository. It refuses a project with uncommitted changes to tracked files, with a pin on a folder, or whose pins name different releases.

Before it makes the branch, it verifies each release's Kubernetes artifact and OpenTofu modules on `ghcr.io` with `cosign`: signed by the release workflow of a-h-i/autark8s, run on the release's tag at a commit on `main`, or on `release/vX.Y` for the release's own minor line; a release on any other branch is refused. It pins the digest it verified. For a cluster whose artifact is on a mirror, the digest the mirror's tag names must be the same, whether or not the cluster pins one; the cluster gets a warning: its Flux deploys the release unverified. The modules on `ghcr.io` are pinned by `?digest=` alone, as OpenTofu takes no tag with a digest: a source by digest must name the modules of the release the project pins, verified the same way, or `update` refuses it. A cluster whose modules are on a mirror keeps its `?tag=`, checked like a mirror of the Kubernetes artifact, and gets a warning: OpenTofu fetches them unverified. It verifies the build attestation of the `autark8s-tools` archive it moves to the same way. A check that fails stops the update before it changes anything; no flag skips one.

When this is not the CLI of the release it moves to, it downloads that release's CLI, verifies its build attestation with `cosign` against the same workflow, and runs it from a temporary folder, removed once it exits, to do the update. A CLI that fails the check is not run.

A release whose notes say it must be deployed on its own ends the update: `update` commits it, stops, and says to merge the branch, deploy that release by its notes, and run `update` again for the rest. `--to` names a newer release GitHub lists, a release candidate too; an older one is refused. A release candidate makes the changes of its release, so from a candidate a later one, or the release, moves only the pins unless its changes differ.

A v0.0 project's CLI has no `update`: its first update is started by hand with v0.1's or a newer CLI, as https://autark8s.org/docs/latest/runbooks/update-a-project/ says.

A step of a release can stop the update, for a file it could not merge or something for you to do: the release is left uncommitted in the working tree, the releases before it committed on the branch, and `update` exits with status 1, printing each file to fix and why, and the two commands that follow. Fix the files, then `autark8s update --continue` refuses while a file the stop named still has conflict markers or, for a YAML file, does not parse; otherwise it commits the release, with every other change to a tracked file, and goes on. `autark8s update --abort` refuses while a tracked file no step changed differs from HEAD; otherwise it checks out where the update started, discards the release's changes, removes the files its steps created, and deletes the branch. Both run in the CLI of the release the update moves to, and print their commands naming the CLI you started it with. Another `update` is refused while one is stopped.

At the end it asks to run `mise install` and `mise run ansible-deps`, and prints each release's notes: what to run on clusters and hosts is there.

```text
autark8s update [flags]
```

**Examples**

```text
  autark8s update
  autark8s update --to v0.2.0 --yes
  MISE_MINIMUM_RELEASE_AGE=0 mise exec autark8s@<release> -- autark8s update
```

**Options**

```text
      --abort       give up a stopped update: back to where it started, its branch deleted
      --continue    commit the stopped release, once the files it named are fixed, and go on
  -h, --help        help for update
      --to string   the release to move to, a release candidate too (default: the newest full release)
      --yes         run mise install and mise run ansible-deps without asking
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
