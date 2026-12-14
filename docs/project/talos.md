# Talos

A project's `talos/` folder: the settings the [Talos](../concepts/talos-linux.md) machine configs are rendered from, beyond `topology/`. The module [`tofu/modules/talos-config`](../../tofu/modules/talos-config/README.md) renders one config per VM; its README lists what every node gets.

- `oidc.yaml`: the OpenID Connect provider every cluster's API server trusts, for signing in with your identity provider.
- `<cluster>/patches/`: the cluster's own patches, on top of what the module renders.
- `<cluster>/bootstrap.sops.yaml`, `<cluster>/secrets.sops.yaml` and `<cluster>/kubernetes-ca.crt`: the cluster's secrets, made by two scripts (below).

## `oidc.yaml`: sign-in to the API servers

With `issuer_url` empty, as shipped, the API servers trust no OIDC tokens. Fill in the file to let your identity provider's users in:

| Key               | Meaning                                                                                                 |
| ----------------- | ------------------------------------------------------------------------------------------------------- |
| `issuer_url`      | The issuer, an `https://` URL with no query or fragment. Empty: no OIDC sign-in.                        |
| `client_id`       | The token audience: the client ID your provider gave the clusters. Required with `issuer_url`.          |
| `username_claim`  | The claim the user name comes from. Default `preferred_username`.                                       |
| `groups_claim`    | The claim the groups come from, a list of strings. Default `roles`. A token without a group is refused. |
| `prefix`          | Put before every user name and group, so RBAC names them as `oidc:<name>`. Default `oidc:`.             |
| `required_claims` | Claims a token must carry, each with an exact value: text, or `true` or `false`. Default none.          |

The `oidc-schema` check in `autark8s-check` holds the file to `autark8s-tools/share/schemas/oidc.schema.json`: no unknown key, so a typo fails; claim names of letters, digits and underscores; no single quote or backslash in a value.

[design/sign-in-and-roles.md](../../design/sign-in-and-roles.md) says how sign-in is designed, and has examples of the file for two kinds of provider.

## `<cluster>/patches/`: the cluster's own patches

Each file is a Talos config patch: one or more config documents, separated by `---`. A document is merged into the rendered document of the same kind and name, or added when there is none. Patches apply in this order, so a later one wins:

1. the module's `common` patch, on every node;
2. the module's patch for the node's role, `controlplane` or `worker`;
3. `all/*.yaml`: every node of the cluster;
4. `controlplane/*.yaml` or `worker/*.yaml`: every node of that role;
5. `pools/<pool>/*.yaml`: every node of the node pool `<pool>` in `topology/clusters/<cluster>.yaml`;
6. `nodes/<vm>.yaml`: the one VM of that name.

Within a folder, files apply in name order. A missing folder means no patches.

For example, a label on one node of `ci`, in `talos/ci/patches/nodes/ci-services.yaml`:

```yaml
apiVersion: v1alpha1
kind: KubeNodeConfig
labels:
  example.com/rack: a
```

Labels and taints that a whole node pool shares belong in `topology/clusters/<cluster>.yaml` instead, as the pool's `labels` and `taints`.

`mise run check` renders every cluster's configs with its patches and runs `talosctl validate` on each, so a patch Talos rejects fails the check.

## `<cluster>/`: the cluster's secrets

| File                  | What                                                                                                                                                                                                |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `bootstrap.sops.yaml` | The cluster's age key and Flux deploy key, encrypted to the admins, and the deploy key's public half in plain text. `autark8s cluster add` writes it and adds the age recipient to `autark8s.yaml`. |
| `secrets.sops.yaml`   | The Talos secrets bundle, encrypted to the admins. `autark8s cluster add` writes it, for the Talos version in `topology/clusters/<cluster>.yaml`.                                                   |
| `kubernetes-ca.crt`   | The Kubernetes CA's certificate, public. `autark8s cluster add` writes it, and `autark8s-kubernetes-ca <cluster>` writes it again from the bundle, after a CA rotation.                             |

`cluster add` never replaces a file that exists. [design/secrets.md](../../design/secrets.md) says who can decrypt them.

## Reaching a cluster

- **Talos:** `autark8s-talosconfig <cluster>` mints a client certificate from the cluster's OS CA, valid 12 hours unless `--hours` says otherwise, and prints the path of a talosconfig on tmpfs.
- **Kubernetes, as an admin:** `eval "$(autark8s-kubeconfig <cluster>)"` fetches an admin kubeconfig with a fresh talosconfig. Its certificate lasts 12 hours. It needs your age key.
- **Kubernetes, signed in through your provider:** `eval "$(autark8s-kubeconfig <cluster> --oidc)"` writes a kubeconfig that signs in with [kubelogin](https://github.com/int128/kubelogin) through the provider in `oidc.yaml`. It holds no secret, only the API's address, the cluster's public CA certificate and the issuer and client ID, so it needs no age key.
