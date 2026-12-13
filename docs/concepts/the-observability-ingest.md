# The observability ingest

One cluster, the observability cluster, receives the metrics, logs and traces of every cluster and every host. The ingest is its address. [Observability](../capabilities/observability.md) builds the cluster; [design/observability/observability.md](../../design/observability/observability.md#5-authentication-of-writers) says how writers are authenticated.

## Where it is

The ingest is `observability.base_remote_url` of `autark8s.yaml`, else `https://observability.<DNS_DOMAIN>`. The project sets it once for every host and cluster, so they can be set up before the cluster behind it exists ([the project's settings](../project/topology.md#autark8syaml-the-projects-settings)).

## Tenants and passwords

- **A tenant is one writer's share of the stack,** with its own alerts. Each cluster is a tenant named after it; all hosts share the tenant `hosts`.
- **A writer has a user and a password.** The user is its tenant. A cluster's pair is a Secret in its own folder, `alloy-ingest`. The hosts' password is `alloy_ingest_password`.
- **The ingest keeps only hashes,** in the Secret `ingest-htpasswd` of the observability cluster. It checks a request's password, then takes the tenant from the user, so a writer can write only to its own.

## Why a host needs its password first

The host's setup installs Alloy with the ingest's address and password, and refuses a host that has no `alloy_ingest_password` in `ansible/inventory/group_vars/hosts.sops.yaml`. The observability cluster is built on hosts, so the first host has to be set up before it exists.

With no observability cluster yet, set a random password. Nothing receives until it exists, and that is fine. When you build it, put that password's hash in `ingest-htpasswd` under the user `hosts`.

## Where to go next

- [Observability](../capabilities/observability.md#6-what-sends-to-the-ingest): the commands for clusters and hosts.
- [Adding an observability tenant](../runbooks/add-an-observability-tenant.md): a cluster that comes later.
