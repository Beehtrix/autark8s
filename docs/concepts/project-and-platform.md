# A project and the platform

autark8s comes in two parts: your project, which you own and change, and the platform, which you take by release and don't edit.

## The project

- Your own Git repository, made by `autark8s init`.
- It holds what is yours: the hosts and clusters in `topology/`, the settings, each cluster's folders and the secrets, encrypted.
- [examples/reference/](../../examples/reference/README.md) is a whole one to read.
- Some of its files you write, and others commands derive from them: [the project model](../../design/the-project-model.md).

## The platform

The parts autark8s releases, each under the release's tag, such as `@AUTARK8S_TAG@`:

- **The `autark8s` CLI and the `autark8s-*` tools,** which mise installs from the release's archives.
- **The host collection,** the Ansible playbooks and roles that install and set up a host.
- **The OpenTofu modules,** which create a cluster's VMs and boot Talos on them.
- **The Kubernetes artifact,** the platform's manifests, which Flux applies to each cluster with your own files on top.

## Pins

A pin is the place in your project that names the release a part comes from:

- `mise.toml`: the CLI and the tools.
- `ansible/requirements.yml`: the host collection.
- Each cluster's OpenTofu root: the modules' `source`.
- Each cluster's `OCIRepository`: the Kubernetes artifact.

Every pin names the same release. `autark8s update` moves them all together, one commit per release, and pushes nothing: the release reaches your hosts and clusters when you merge and run what its notes say ([updating a project](../runbooks/update-a-project.md)).

## Where to go next

- [The quickstart](../quickstart.md): a first project and cluster.
- [kubernetes.md](../project/kubernetes.md#how-the-platform-and-your-files-meet): how the artifact and your files meet in a cluster.
