# OpenTofu

A project's `tofu/clusters/` holds one folder per cluster: the [OpenTofu root](../concepts/opentofu-roots-and-state.md) that builds it. A root is thin. The work is in the platform's modules, which the root takes by version.

## Making a cluster's root

`autark8s cluster add` writes the root with the rest of the cluster, and its state passphrase in `state.sops.yaml`. Any S3-compatible store keeps the state:

```sh
autark8s cluster add <cluster> --host <host> --api-hostname <name> --dns <route53|azure-dns> \
  --state-s3-bucket <bucket> --state-s3-endpoint <https URL> --state-s3-region <region>
```

The first cluster's bucket becomes the project's default, `state.default.s3` in `autark8s.yaml`; a later cluster without the `--state-s3-*` flags takes it.

| Flag                                                            | Meaning                                                                                                                                                                                              |
| --------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--modules`                                                     | Where the platform's modules are, by default the CLI's own release: the `oci://` address of the module package, with `?tag=@AUTARK8S_TAG@` for one release (`autark8s update` moves it), or a folder |
| `--dns route53`, `--dns-zone-id`                                | The cluster's API record goes into this Route 53 hosted zone                                                                                                                                         |
| `--dns azure-dns`, `--dns-zone`, `--dns-resource-group`         | The record goes into this Azure DNS zone, in this resource group                                                                                                                                     |
| no `--dns`                                                      | The root only outputs the records, for a DNS provider you add yourself (below)                                                                                                                       |
| `--state-s3-bucket`, `--state-s3-endpoint`, `--state-s3-region` | This root's state bucket, all three together; without them, the project's default                                                                                                                    |

## What a root holds

| File                | Holds                                                                                                                                               |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `versions.tf`       | The S3 backend (bucket, endpoint, region and the state's key) and the pinned providers                                                              |
| `providers.tf`      | The cluster's name, and one libvirt provider per host in the `hosts` list of `topology/clusters/<cluster>.yaml`, with the URI from each host's file |
| `main.tf`           | The `cluster` module once, and the `cluster-host` module once per host that runs VMs                                                                |
| `dns.tf`            | The root's DNS: a DNS provider, and one record set per name and type of the `cluster` module's `dns_records` output, in a zone that exists          |
| `outputs.tf`        | The API endpoint, the node addresses, the Image Factory schematic and installer image, and the DNS records                                          |
| `state.sops.yaml`   | The passphrase that encrypts the state and plans, made by `autark8s cluster add`                                                                    |
| `backend.sops.yaml` | The state bucket's S3 keys, written empty by `autark8s cluster add`; deleted when the store needs none                                              |
| `dns.sops.yaml`     | The DNS provider's credentials, written empty by `autark8s cluster add` with `--dns`                                                                |

- **Commit `state.sops.yaml`.** State and plans are encrypted before they leave your machine, and `cluster add` never replaces the file: a lost passphrase loses the state. [design/secrets.md](../../design/secrets.md) says how state is encrypted.
- **The modules on `ghcr.io` are pinned by digest.** Given `oci://ghcr.io/a-h-i/autark8s/tofu?tag=@AUTARK8S_TAG@`, the command reads the digest the tag names, verifies its cosign signature from the platform's release workflow, and writes each `source` as `oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:…`. OpenTofu then fetches only what was verified, even if the tag is moved later. OpenTofu takes a `?tag=` or a `?digest=`, not both, so the `source` doesn't name the release: the project's other pins do, and `autark8s update` checks that the digest is that release's before it moves it. A mirror or a folder is written as given, and a mirror's modules are fetched by tag, unverified.
- **`cluster add` refuses a cluster that has any part already.** After the cluster gains a host, add that host's libvirt provider to `providers.tf` and its `cluster-host` module to `main.tf`, beside the ones there.

## The credentials

Each file is made with empty values, then filled in with the `sops edit` command the script prints:

```sh
autark8s-secret-skeleton tofu/clusters/<cluster>/backend.sops.yaml access_key_id secret_access_key
autark8s-secret-skeleton tofu/clusters/<cluster>/dns.sops.yaml access_key_id secret_access_key
```

- **`backend.sops.yaml`:** skip it if your store needs no keys from the wrapper.
- **`dns.sops.yaml`, with Route 53:** the access key of an IAM user that may change the zone. It needs `route53:ChangeResourceRecordSets`, `route53:ListResourceRecordSets` and `route53:GetHostedZone` on the zone, and `route53:GetChange`. The state bucket's keys are never used for DNS.
- **`dns.sops.yaml`, with Azure DNS:** a service principal's `tenant_id`, `subscription_id`, `client_id` and `client_secret`.
- **The API's name** is the cluster's `api_hostname` in its topology file, by [convention](../../design/ingress.md#5-names) `k8s.<cluster>.<DNS_DOMAIN>`, in a zone that must already exist.

## Running a root

Run every command through the wrapper, which supplies the state's encryption, the bucket's credentials, a short-lived Talos client certificate and the build folder for the config ISOs:

```sh
autark8s-tofu <cluster> init
autark8s-tofu <cluster> plan
autark8s-tofu <cluster> apply
```

Anything after the cluster's name goes to `tofu`. It needs your age key, the cluster's Talos secrets ([Talos](talos.md)) and `XDG_RUNTIME_DIR` in memory.

`mise run check` runs `tofu validate` on every root. It uses `init -backend=false`, so it needs neither the bucket nor any secret.

## Providers

The lock file in each root (`.terraform.lock.hcl`) is committed: it pins the providers' checksums. After you change a provider's version, run `tofu init -backend=false` in the root, and `tofu providers lock` with the platforms your team uses (`-platform=linux_amd64`, `-platform=darwin_arm64`, and so on), and commit the file.

## Using another DNS provider

`dns.tf` is the only DNS code in a root. Make the root without `--dns`: the `cluster` module outputs the records it needs (`dns_records`), and `dns.tf` creates them. To use another provider, replace `dns.tf` and the provider's entry in `required_providers` in `versions.tf`, then run `tofu init -backend=false` and `tofu providers lock` in the root and commit the new lock file. The modules stay as they are. Each entry of `dns_records` is `{name, type, value, ttl}`, with `name` a fully qualified name. Several entries share a name and type when the cluster runs control planes on several hosts: a provider that holds several values in one record set gets one resource per name and type; one that holds one value per record gets one resource per entry. An example follows. It has not been run against a real zone.

**INWX**, from the provider's documentation. The zone must exist at INWX. Credentials are not in the repo: export `INWX_USERNAME`, `INWX_PASSWORD` and, with two-factor login, `INWX_SHARED_SECRET` where you run the wrapper.

```hcl
# This file is the root's DNS: replace it to use another DNS provider.

variable "dns_zone" {
  description = "The zone at INWX that holds the cluster's API name; it must exist."
  type        = string
  default     = "example.com"
}

provider "inwx" {}

# One record per entry: an INWX record holds one value.
resource "inwx_nameserver_record" "cluster" {
  for_each = { for r in module.cluster.dns_records : "${r.name} ${r.type} ${r.value}" => r }

  domain  = var.dns_zone
  name    = each.value.name
  type    = each.value.type
  content = each.value.value
  ttl     = each.value.ttl

  lifecycle {
    precondition {
      condition     = each.value.name == var.dns_zone || endswith(each.value.name, ".${var.dns_zone}")
      error_message = "The record name ${each.value.name} is not in the zone ${var.dns_zone}: set dns_zone to the zone that holds it."
    }
  }
}
```

In `required_providers`:

```hcl
inwx = {
  source  = "inwx/inwx"
  version = "1.7.1"
}
```
