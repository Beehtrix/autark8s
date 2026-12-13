# OpenTofu roots and state

OpenTofu creates a cluster's VMs and boots Talos on them. [design/opentofu.md](../../design/opentofu.md) says why autark8s uses OpenTofu and not Terraform.

## One root per cluster

- A root is a folder, `tofu/clusters/<cluster>/`, that holds one cluster. Its files are thin: the work is in the platform's modules, which the root takes by release.
- `autark8s add cluster:tofu <cluster>` makes it. It refuses a root that exists.
- Applying a root changes that cluster and no other.

## State

State is OpenTofu's record of what it made. It lives in an S3-compatible bucket, one object per root. `autark8s state set` names the bucket once for the project.

State holds the cluster's keys. So OpenTofu encrypts it, and every plan, on your machine, before it reaches the bucket ([design/secrets.md](../../design/secrets.md#5-opentofu-state)).

- **The state passphrase** is in `tofu/clusters/<cluster>/state.sops.yaml`, made by `autark8s-tofu-state-init <cluster>`. Commit it. A lost passphrase loses the state, and the script refuses to replace the file.
- **The bucket's keys** are in `backend.sops.yaml`, when the store needs them.

## `autark8s-tofu`

Run `tofu` through it, never directly:

```sh
autark8s-tofu <cluster> plan
```

It decrypts the passphrase and the bucket's keys, turns on state and plan encryption, and mints a Talos client certificate valid for 2 hours. Anything after the cluster's name goes to `tofu`. It needs your age key and `XDG_RUNTIME_DIR` in memory ([secrets](secrets.md)).

## Where to go next

- [OpenTofu](../project/opentofu.md): the root's files, the credentials and the DNS provider.
- [Creating a cluster](../runbooks/create-a-cluster.md): the apply, in order.
