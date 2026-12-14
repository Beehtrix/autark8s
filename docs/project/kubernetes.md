# Kubernetes

A project's `kubernetes/` folder says what each cluster runs. The platform's own manifests are not in it: they come as an OCI artifact at a pinned release, and each cluster's folder names the parts it takes and holds what is the cluster's own.

```text
kubernetes/
├── settings/                    the project's settings, the same for every cluster
│   ├── repo-vars.yaml           this repository's two URLs
│   ├── dns-vars.yaml            your domain, the DNS region, the certificates' contact address
│   ├── azure-dns-vars.yaml      only when a cluster's DNS is at Azure
│   ├── operator-oidc-vars.yaml  the sign-in of Grafana, Radar and OpenBao
│   └── observability-vars.yaml  generated: the ingest every cluster sends to
└── <cluster>/
    ├── kustomization.yaml       the cluster's entry: the files below, and ../settings
    ├── <cluster>.autark8s.yaml  the platform's release, and what applies it
    ├── cluster-vars.yaml        generated: the cluster's name and node network
    ├── lb-pools.yaml            generated: one entry per public address block of the cluster
    ├── controllers/             CRDs, operators and controllers
    ├── configs/                 cluster-wide resources: issuers, the Gateway, alerts, RBAC
    └── apps/                    the apps the cluster runs
```

## Making a cluster's folder

`autark8s cluster add` writes the folder with the rest of the cluster. Then write the cluster's variables:

```sh
autark8s-render-cluster-vars <cluster>
```

- `cluster add` pins the CLI's own release. `--tag @AUTARK8S_TAG@` pins another; `--artifact <oci:// address>` takes the same release from a mirror.
- `--digest sha256:...` pins the release's content as well as its tag.
- `autark8s-render-cluster-vars` writes `cluster-vars.yaml` and `lb-pools.yaml` from the cluster's topology file and its vSwitch file, and `kubernetes/settings/observability-vars.yaml` from `observability.base_remote_url` of `autark8s.yaml` or `DNS_DOMAIN`. Run it again after you change the cluster's name, its `id`, its vSwitch addresses, `observability.base_remote_url` or `DNS_DOMAIN`. The `cluster-vars` check fails while they are out of date.

## How the platform and your files meet

`<cluster>.autark8s.yaml` holds three [Flux](../concepts/flux-and-the-three-layers.md) objects, and is managed by the CLI: don't edit it by hand. `autark8s update` moves the release of its `OCIRepository` and nothing else in it.

1. An `OCIRepository` fetches the platform's artifact at the pinned release. For an artifact at `oci://ghcr.io/<owner>/<repo>/kubernetes`, its `verify` block makes Flux take the release only with a valid keyless cosign signature from that repository's release workflow, `.github/workflows/release.yaml`, run on a release tag, `vX.Y.Z` or `vX.Y.Z-rc.N`. Flux's source-controller then needs to reach `rekor.sigstore.dev`. An artifact at any other address, such as a mirror, gets no `verify` block, and `autark8s cluster add` warns.
2. An `ArtifactGenerator` lays the platform under `kubernetes/autark8s/`, beside your repository's `kubernetes/` folder, as one tree.
3. A Flux `Kustomization` applies the platform's cluster entry from that tree, which starts the three layers below.

So a line such as `../../autark8s/controllers/cilium` in a cluster's `kustomization.yaml` names a part of the platform, and a path without `autark8s/` names a file of yours. The checks build the same tree on your machine: `mise run check` fetches the pinned artifact, verifies it with `cosign` against the same `verify` block when the file has one, builds every cluster and validates the result. For an artifact on `ghcr.io`, it also asks `api.github.com` which commit the pinned tag names, refuses the release unless that commit is on the repository's `main` branch, and takes only a signature from the workflow run on that tag at that commit. Flux cannot check either: it checks only the workflow and the tag's name. Set `GITHUB_TOKEN` if GitHub's limit for anonymous requests is in the way.

## The three layers

| Layer               | Folder                             | Holds                                                                                              |
| ------------------- | ---------------------------------- | -------------------------------------------------------------------------------------------------- |
| `infra-controllers` | `kubernetes/<cluster>/controllers` | CRDs, operators and controllers. It is ready before the next layer starts.                         |
| `infra-configs`     | `kubernetes/<cluster>/configs`     | Cluster-wide resources: issuers, the Gateway, the address pool, platform alerts, RBAC.             |
| `apps`              | `kubernetes/<cluster>/apps`        | Workloads and what each app owns. An app that is slow to become ready doesn't hold the layer back. |

Each layer is a `kustomization.yaml` that lists parts of the platform, then the cluster's own files, secrets and patches. Every layer decrypts the cluster's secrets with the cluster's key, and fills in `${NAME}` from `cluster-vars` and the settings.

## Adding a part

```sh
autark8s add component <cluster> <component>
```

It adds the part's lines to the cluster's layers, keeping what is there. `autark8s add component --help` lists the parts.

- **`infra:<name>`** is a controller or a cluster-wide config, such as `infra:cloudnative-pg`. Some have variants, such as `infra:external-dns:route53`.
- **`app:<name>`** is an app of the platform, such as `app:lgtm`. It also gets a folder of starter files under `apps/<name>/`, which are yours to change.
- The command prints the secrets the part needs and the values to change. Make each secret's file with `autark8s-secret-skeleton --secret <namespace>/<name> <file> <key>...`, and fill it in with the `sops edit` command it prints.
- **Storage:** after `infra:topolvm`, run `autark8s-render-storage <cluster>`. It writes the cluster's storage classes from the data disks of its nodes, and the `storage-classes` check fails while they are out of date.

Your own app goes into `apps/` the same way as a platform app's folder: [Adding an app](../runbooks/add-an-app.md).

## Making one cluster differ

A cluster changes a part of the platform with a patch in its own layer, never in the platform:

- **Helm values of a chart:** a patch of the part's `HelmRelease`, listed under `patches` in the layer's `kustomization.yaml`. Cilium's are in `controllers/cilium/values.yaml`.
- **A resource of its own:** a file in the layer's folder, listed under `resources`.
- **A secret:** a `*.sops.yaml` file in the layer's folder, listed under `resources`. It is encrypted to the admins and this cluster's key.

## See what a cluster applies

```sh
mise run check
```

It builds every cluster as Flux would, validates the result against its schemas, and checks that the generated files are current. `autark8s-check --only kustomize` runs the build alone.

## The repository Flux syncs from

`settings/repo-vars.yaml` holds the Git URL Flux syncs from, `REPO_SYNC_URL`, and the repository's HTTPS URL, `REPO_URL`, for what commits to it from a cluster ([image automation](../capabilities/image-automation.md)). Flux follows the branch `main`. The Git host is GitHub: Flux fetches over SSH with the cluster's deploy key ([Quickstart](../quickstart.md#7-hand-the-cluster-to-flux)).
