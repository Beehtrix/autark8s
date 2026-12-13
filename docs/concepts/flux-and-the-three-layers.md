# Flux and the three layers

Flux runs in each cluster and applies what is in your repository's `kubernetes/<cluster>/` folder, from the branch `main`. A push to `main` is a deploy. [design/bootstrap.md](../../design/bootstrap.md) says why a cluster is handed to Flux the way it is.

## The three layers

Flux applies a cluster in three layers, in order. Each layer is a Flux Kustomization that reads one folder under `kubernetes/<cluster>/`:

| Layer               | Folder        | Holds                                              | Flux waits to start the next |
| ------------------- | ------------- | -------------------------------------------------- | ---------------------------- |
| `infra-controllers` | `controllers` | CRDs, operators and controllers                    | until it is ready            |
| `infra-configs`     | `configs`     | Cluster-wide resources: issuers, the Gateway, RBAC | until it is ready            |
| `apps`              | `apps`        | Workloads, yours and the platform's                | no: it is last               |

A layer's resources need the ones before it: a resource of a CRD can't be applied until the controller that installs the CRD is ready.

## Components

A component is a part of the platform that a cluster takes, such as `infra:envoy-gateway` or `app:lgtm`. `autark8s add component <cluster> <component>` adds its lines to the layers. The platform's manifests arrive as a release; your own files and patches sit beside them ([Kubernetes](../project/kubernetes.md#how-the-platform-and-your-files-meet)).

## The deploy key

Flux reads your repository with a read-only deploy key, one per cluster. `autark8s-deploy-key-init <cluster>` makes it and prints the public half, which you add to the GitHub repository as `flux-<cluster>`. The private half is in `talos/<cluster>/bootstrap.sops.yaml`, encrypted to the admins.

## The bootstrap, once

Flux can't install itself, and a new cluster has no pod network, so nothing schedules. `autark8s-cluster-bootstrap <cluster>` does what comes in between, once per cluster:

1. Installs Cilium, the pod network.
2. Applies the cluster-wide network policies.
3. Installs Flux, with the deploy key and the cluster's age key.

Flux then takes over everything, the three things above included. A second run changes nothing that Flux manages.

## Where to go next

- [Kubernetes](../project/kubernetes.md): the folder.
- [Creating a cluster](../runbooks/create-a-cluster.md#4-the-bootstrap): the bootstrap in order.
