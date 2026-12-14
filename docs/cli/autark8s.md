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
  autark8s --project infra host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144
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
* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts
* [autark8s init](#autark8s-init)	 - Make a folder an autark8s project
* [autark8s sops](#autark8s-sops)	 - Manage the project's SOPS configuration
* [autark8s update](#autark8s-update)	 - Move the project to a newer release of autark8s
* [autark8s vswitch](#autark8s-vswitch)	 - Manage the project's vSwitches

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
* [autark8s add component](#autark8s-add-component)	 - Add an optional part of the platform to a cluster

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
* [autark8s admin add](#autark8s-admin-add)	 - Add an admin's keys to the project
* [autark8s admin check](#autark8s-admin-check)	 - Check the admins' and the clusters' keys in the project
* [autark8s admin remove](#autark8s-admin-remove)	 - Remove an admin from the project

## autark8s admin add

Add an admin's keys to the project

**Synopsis**

Sets `admins.<name>.ssh_key` and `admins.<name>.age_key` in `autark8s.yaml`, as many as are given, and rewrites `.sops.yaml` when an age key is given. Give at least one of `--ssh` and `--age`; both keys are checked before either is written.

`--ssh` takes the key itself, as a `.pub` file holds it, or the path of that file: a path that does not end in `.pub` gets it, so the private key is never read. The key's comment is dropped; the name says whose it is. An admin has one key of each kind: a second key of the same person gets a name of its own.

`--age` takes the admin's age recipient, the public key `age-keygen -y` prints. The secrets that exist are re-encrypted to it, with the age key of the admin who runs the command; a file that admin cannot decrypt is named, with the command to re-encrypt it.

In a terminal, what is missing is asked for. Elsewhere the command fails and names everything that is missing.

```text
autark8s admin add <name> [flags]
```

**Examples**

```text
  autark8s admin add ada --ssh ~/.ssh/id_ed25519 --age age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p
  autark8s admin add bob --ssh "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
```

**Options**

```text
      --age string   the admin's age recipient
  -h, --help         help for add
      --ssh string   the admin's SSH public key, or the path of its file
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s admin](#autark8s-admin)	 - Manage the project's admins

## autark8s admin check

Check the admins' and the clusters' keys in the project

**Synopsis**

Reads the keys in `autark8s.yaml` and prints each admin or cluster whose key is not one `admin add` would write: a key that does not parse, has a comment (SSH), or another admin or cluster has. `--ssh` checks the admins' SSH keys, `--age` the admins' and clusters' age keys; with neither it checks both. It changes nothing, and fails when a key is wrong.

```text
autark8s admin check [flags]
```

**Examples**

```text
  autark8s admin check
  autark8s admin check --age
```

**Options**

```text
      --age    check the admins' and clusters' age keys
  -h, --help   help for check
      --ssh    check the admins' SSH keys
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

Removes `admins.<name>` from `autark8s.yaml`, with the admin's SSH key and age key, and rewrites `.sops.yaml` and re-encrypts every secret without the admin's key, with a new data key, when the admin had one. The last admin with an age key is not removed.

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
* [autark8s cluster add](#autark8s-cluster-add)	 - Add a cluster: its files, its keys and its secrets

## autark8s cluster add

Add a cluster: its files, its keys and its secrets

**Synopsis**

Writes every part of a new cluster: `topology/clusters/<name>.yaml` with one control plane node on the first host; `talos/<name>/` with its patch folders, its Talos secrets and the Kubernetes CA certificate; `tofu/clusters/<name>/`, the OpenTofu root, with its state passphrase; and `kubernetes/<name>/`, the cluster's Flux entry pinned to the platform's release. It makes the cluster's age key and Flux deploy key into `talos/<name>/bootstrap.sops.yaml`, sets `clusters.<name>.age_key` in `autark8s.yaml` and rewrites `.sops.yaml`, so the cluster can decrypt its own secrets under `kubernetes/<name>/`.

Every secret is made in memory and encrypted to the admins; none is printed. A cluster that has any part already is refused, and a run that fails leaves nothing behind.

The OpenTofu state is kept where the `--state-s3-*` flags say, all three together, or else where `state.default` in `autark8s.yaml` says. The first cluster's state becomes the default when the project has none.

The credentials a person fills in are written with empty values: the state bucket's in `backend.sops.yaml`, and with `--dns` the DNS provider's in `dns.sops.yaml`. The command prints how to fill them in.

Without `--modules` and `--tag` it takes this CLI's release. Given the modules on `ghcr.io` by `?tag=`, it verifies their signature with `cosign` and writes the sources by `?digest=`. With `--dns` the root's `dns.tf` creates the cluster's records at that provider; without it the root only outputs them.

In a terminal, what is missing is asked for. Elsewhere the command fails and names everything that is missing.

```text
autark8s cluster add <name> [flags]
```

**Examples**

```text
  autark8s cluster add production --host xeon-w2145 --host ryzen-8700 --api-hostname k8s.production.infra.example.com
  autark8s cluster add ci --host xeon-w2145 --api-hostname k8s.ci.infra.example.com --dns route53 --dns-zone-id Z0123456789ABCDEFGHIJ \
    --state-s3-bucket example-tofu-state --state-s3-endpoint https://s3.region-1.example.com --state-s3-region region-1
```

**Options**

```text
      --api-hostname string         the DNS name of the cluster's API
      --artifact string             the oci:// address of the platform's Kubernetes artifact; by default this CLI's release, on ghcr.io
      --data string                 the data the cluster may hold: internal or customer (default "internal")
      --digest string               the platform release's digest (sha256:...), to pin it
      --dns string                  the DNS provider that holds the cluster's records: route53 or azure-dns; without it the root only outputs the records
      --dns-resource-group string   with --dns azure-dns: the zone's resource group, written as the default of dns_resource_group
      --dns-zone string             with --dns azure-dns: the zone's name, written as the default of dns_zone_name
      --dns-zone-id string          with --dns route53: the hosted zone's ID, written as the default of dns_zone_id
  -h, --help                        help for add
      --host strings                a host the cluster may run VMs on; repeat it, the first gets the control plane node
      --id int                      the cluster's ID, 1 to 127 (default: the lowest no cluster has)
      --insecure                    the platform's registry has no TLS
      --kubernetes-version string   the Kubernetes version (default "v1.37.3")
      --modules string              where the autark8s modules are: an oci:// address of the module package, with ?tag=<release> for one release, or a folder; by default this CLI's release, on ghcr.io
      --state-s3-bucket string      the S3-compatible bucket that holds the cluster's OpenTofu state (default: state.default.s3 in autark8s.yaml)
      --state-s3-endpoint string    the https URL of the bucket's S3 endpoint
      --state-s3-region string      the bucket's region
      --storage-pool string         the first host's volume group for the node's disk (default "vms")
      --tag string                  the platform release's tag; by default this CLI's
      --talos-version string        the Talos version (default "v1.14.7")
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

A file already there is replaced only once you answer yes, or with `--apply`; what it held is lost, so commit it first. Without a terminal to ask on and without `--apply`, it is kept.

```text
autark8s generate <file>... [flags]
```

**Examples**

```text
  autark8s generate AGENTS.md .gitleaks.toml
  autark8s generate mise.toml --apply
```

**Options**

```text
      --apply          make the change without asking; outside a terminal the change is made only with it
  -h, --help           help for generate
      --tools string   the autark8s tools to pin: a release's tag, or a folder that holds the tree (default "@AUTARK8S_TAG@")
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects

## autark8s host

Describe, install and run the project's hosts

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
* [autark8s host add](#autark8s-host-add)	 - Add a host's starter file to the topology
* [autark8s host configure](#autark8s-host-configure)	 - Set up hosts as their files describe them, their drives included
* [autark8s host install](#autark8s-host-install)	 - Install hosts from scratch, erasing every drive
* [autark8s host pull](#autark8s-host-pull)	 - Replace a host file's hardware block with what its server has
* [autark8s host reboot](#autark8s-host-reboot)	 - Reboot hosts one after another, unlocking each
* [autark8s host unlock](#autark8s-host-unlock)	 - Unlock the encrypted root of rebooted hosts
* [autark8s host update](#autark8s-host-update)	 - Update every package of hosts

## autark8s host add

Add a host's starter file to the topology

**Synopsis**

Writes `topology/hosts/<name>.yaml` with every CPU shared and no storage. Edit it to say which CPUs are exclusive and how the drives are used.

It gives the host a random LUKS passphrase in `ansible/inventory/host_vars/<name>.sops.yaml`, encrypted to the admins' age keys by `.sops.yaml`, unless that file holds one; it never prints it.

With `--read-hardware` it reads the server's memory, CPUs, uplink and drives over SSH as `root@<address>`, with your `ssh` and its settings, and changes nothing on the server. The first time `ssh` meets the server it asks you to accept its host key and keeps it in `~/.ssh/known_hosts`, where the install checks it. Without it, give `--cpus` and `--memory-mib`, and add the uplink and the drives by hand.

```text
autark8s host add <name> [flags]
```

**Examples**

```text
  autark8s host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --read-hardware
  autark8s host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144
```

**Options**

```text
      --address string   the host's public IPv4 address
      --cpus int         how many CPUs the host has, counting threads
  -h, --help             help for add
      --memory-mib int   the host's memory in MiB
      --read-hardware    read the CPUs, memory, uplink and drives over SSH as root, instead of taking --cpus and --memory-mib
      --region string    where the host is, such as fsn1.hetzner
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

## autark8s host configure

Set up hosts as their files describe them, their drives included

**Synopsis**

Installs each host's packages, makes its drives match its `storage` block, and sets up SSH, libvirt, the bridges and VLANs of its clusters, the firewall, the API proxy and the exporters. The dry run shows the storage plan first, what it would erase, resize and create, then what each role would change.

Read the storage plan before applying: making the drives match can erase them. In a terminal it then asks; outside one it changes the hosts only with `--apply`.

Each host is named by its file in `topology/hosts/`. Arguments after `--` go to `ansible-playbook` as they are.

```text
autark8s host configure <host>... [-- <ansible-playbook args>] [flags]
```

**Examples**

```text
  autark8s host configure host-1 host-2
  autark8s host configure host-1 -- --diff
  autark8s host configure host-1 --apply
```

**Options**

```text
      --apply   make the change without asking; outside a terminal the change is made only with it
  -h, --help    help for configure
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

## autark8s host install

Install hosts from scratch, erasing every drive

**Synopsis**

Installs AlmaLinux on each host from whatever Linux it runs, its installed system or a provider's rescue system, as its host file describes it. **It erases every drive of the server.**

The dry run prints, per host, the kickstart, the drives it would erase and what they hold, the VMs that run there, and what it found as refusals, warnings and information, and says which host gets its LUKS passphrase made, in `ansible/inventory/host_vars/<host>.sops.yaml`. In a terminal it then asks; outside one it installs only with `--apply`, which makes the missing passphrases and installs over running VMs. A host that is refused, or fails, leaves the others to finish.

Each host is named by its file in `topology/hosts/`. Arguments after `--` go to `ansible-playbook` as they are.

```text
autark8s host install <host>... [-- <ansible-playbook args>] [flags]
```

**Examples**

```text
  autark8s host install host-1
  autark8s host install host-1 host-2 --apply
```

**Options**

```text
      --apply   make the change without asking; outside a terminal the change is made only with it
  -h, --help    help for install
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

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

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

## autark8s host reboot

Reboot hosts one after another, unlocking each

**Synopsis**

Reboots each host, unlocks it with `autark8s host unlock` when its system is encrypted, and waits until it answers, before the next goes down. Every VM on a host stops while it reboots.

The dry run lists, per host, the VMs that will stop. In a terminal it then asks; outside one it reboots only with `--apply`.

Each host is named by its file in `topology/hosts/`. Arguments after `--` go to `ansible-playbook` as they are.

```text
autark8s host reboot <host>... [-- <ansible-playbook args>] [flags]
```

**Examples**

```text
  autark8s host reboot host-1
  autark8s host reboot host-1 host-2 --apply
```

**Options**

```text
      --apply   make the change without asking; outside a terminal the change is made only with it
  -h, --help    help for reboot
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

## autark8s host unlock

Unlock the encrypted root of rebooted hosts

**Synopsis**

Answers the passphrase prompt of each host's initramfs over SSH with `luks_passphrase` from `ansible/inventory/host_vars/<host>.sops.yaml`, one host after another. The passphrase is held in memory only, and is typed after the prompt appears: an initramfs that answers before it asks is waited for, up to a minute. It fails when the initramfs still asks for a passphrase afterwards.

The host must answer with a key in `known_hosts`: a host with an unknown key gets no passphrase. Options after `--` go to `ssh` as they are.

```text
autark8s host unlock <host>... [-- <ssh options>] [flags]
```

**Examples**

```text
  autark8s host unlock host-1
  autark8s host unlock host-1 host-2
```

**Options**

```text
  -h, --help   help for unlock
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

## autark8s host update

Update every package of hosts

**Synopsis**

Updates every package on each host to the newest its repositories have. The dry run lists what would change; in a terminal it then asks, outside one it updates only with `--apply`.

Each host is named by its file in `topology/hosts/`. Arguments after `--` go to `ansible-playbook` as they are.

```text
autark8s host update <host>... [-- <ansible-playbook args>] [flags]
```

**Examples**

```text
  autark8s host update host-1
  autark8s host update host-1 host-2 --apply
```

**Options**

```text
      --apply   make the change without asking; outside a terminal the change is made only with it
  -h, --help    help for update
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s host](#autark8s-host)	 - Describe, install and run the project's hosts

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

Writes `.sops.yaml` from the admins' and the clusters' age keys in `autark8s.yaml`: a rule per cluster that has a key, and one for what only admins read. When a rule's recipients change, it re-encrypts every secret to them, with the age key of the admin who runs it; it names each file it could not re-encrypt.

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
  autark8s update --to v0.2.0 --apply
  MISE_MINIMUM_RELEASE_AGE=0 mise exec autark8s@<release> -- autark8s update
```

**Options**

```text
      --abort       give up a stopped update: back to where it started, its branch deleted
      --apply       run mise install and mise run ansible-deps without asking
      --continue    commit the stopped release, once the files it named are fixed, and go on
  -h, --help        help for update
      --to string   the release to move to, a release candidate too (default: the newest full release)
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects

## autark8s vswitch

Manage the project's vSwitches

**Options**

```text
  -h, --help   help for vswitch
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s](#autark8s)	 - Create and maintain autark8s projects
* [autark8s vswitch add](#autark8s-vswitch-add)	 - Add a vSwitch's starter file to the topology

## autark8s vswitch add

Add a vSwitch's starter file to the topology

**Synopsis**

Writes `topology/vswitches/<name>.yaml` with the clusters on it and no public addresses. Edit it to add the subnets and each cluster's addresses.

```text
autark8s vswitch add <name> [flags]
```

**Examples**

```text
  autark8s vswitch add ingress --cluster ci
```

**Options**

```text
      --cluster strings   a cluster whose nodes are on the vSwitch; repeat it
  -h, --help              help for add
      --vlan int          the vSwitch's VLAN ID, 4000 to 4091 (default: the lowest no vSwitch has)
```

**Options inherited from parent commands**

```text
      --project string   a folder inside the project to work on (default ".")
```

**SEE ALSO**

* [autark8s vswitch](#autark8s-vswitch)	 - Manage the project's vSwitches
