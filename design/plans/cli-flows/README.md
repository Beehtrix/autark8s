# One `autark8s` command: plan

A plan, not a description of the repo: nothing here is built yet.

**Goal:** an adopter acts on their project, hosts and clusters through `autark8s` alone, with commands shaped around what they do and in what order, not one command per script.

**Tracked by:** [#313](https://github.com/a-h-i/autark8s/issues/313), and [#429](https://github.com/a-h-i/autark8s/issues/429) for the repository on any Git host. The iterations: [iterations.md](iterations.md).

**Guided by:** [the project model](../../the-project-model.md): what you state, what follows from it, and what acts. Each rule below applies it to the CLI.

**State:** decided in outline (below); the open questions are at the end.

## The problem

- **Two kinds of command.** `autark8s` edits the project's files. Everything that acts on a host, a cluster or a provider is one of 23 scripts in `autark8s-tools/bin/`, each with its own usage, flags and errors. The runbooks send an adopter between the two several times in one flow: bringing up a cluster runs four `autark8s add cluster:*` commands, four `*-init` scripts, `autark8s-secret-skeleton`, two render scripts, `autark8s-tofu` three times and `autark8s-cluster-bootstrap`.
- **Three naming shapes.** `add host` (verb, noun), `host pull` (noun, verb), and colon forms on either side: `add cluster:talos`, `admin add:age`.
- **Steps that always go together are typed apart.** `add component infra:topolvm` and `autark8s-render-storage`; after a topology edit, `autark8s-render-cluster-vars` and `autark8s-ansible host --apply`; `autark8s-tofu plan`, `show` and `apply`.
- **No common rules** for prompts, dry runs and confirmation: `--apply`, `--yes` and `--confirm` each mean something in some scripts.
- **GitHub is assumed** for a project's repository: the bootstrap trusts only GitHub's SSH host keys ([#415](https://github.com/a-h-i/autark8s/issues/415)).

## The outcome

- An adopter reads one runbook and types only `autark8s …`; each command names the next step.
- **Signals:** no runbook and not the quickstart names an `autark8s-*` script; someone new brings up a first cluster from `autark8s --help` and the commands' next-step hints.
- **Demo:** `autark8s init` to a first cluster syncing from Git, with no detour to a script or a raw tool.

## The design

### Noun first

Every command is `autark8s <noun> <verb>`. `autark8s <noun> --help` lists what can be done to one thing, as a flow reads. The project is the root noun: its verbs sit at the top.

```text
autark8s
  init | update | check | doctor | sync
  repo       set | trust
  admin      add | remove | check
  host       add | pull | install | configure | update | reboot | unlock | sync | capacity | prove
  vswitch    add
  cluster    add | sync | bootstrap | kubeconfig | talosconfig | tofu | patch | component | ca | prove
  secret     new
  hetzner    host … | vswitch … | keys
```

- **No colon command shapes.** `add cluster:talos`, `admin add:age` and the like go. A component's id keeps its colon (`infra:topolvm`): it is a value, not a command.
- **A verb that makes a thing makes all of it.** `cluster add` writes every part of a cluster in one run: what the four `add cluster:*` commands, the four `*-init` scripts and the secret skeletons write today. `host add` makes the host's LUKS passphrase.
- **A change to a thing that exists is its own verb.** For example `cluster patch add <cluster> <name> [--example <kind>]` writes an empty Talos patch file, or a commented example to start from.
- **Render steps are not commands.** `cluster sync` renders what the topology entails ([below](#what-the-topology-entails)), and `component add` what it needs; a command that changes an age key rewrites `.sops.yaml` and, from iteration 3, re-encrypts the secrets itself.
- **An old name goes with the iteration that replaces it.** No alias is kept: the iteration that brings a command removes the old command or script it replaces, and changes every caller, test and doc in the same change.
- **A proof is `<noun> prove <proof>`.** A proof tests the live host or cluster, where `check` reads the project's files: `host prove mirror <host>`, `cluster prove public-reply <cluster> <hostname>`. `autark8s <noun> prove --help` lists a noun's proofs, and a new one is another subcommand.
- **Escape hatches stay.** `cluster tofu <cluster> -- <args>` runs tofu with the cluster's state, credentials and Talos certificate, for what `cluster sync` doesn't cover. The docs use `sync`.
- **A provider's API is its own noun.** `autark8s-robot` becomes `autark8s hetzner`; another provider gets its own noun when one is added.

### Prompts, flags and confirmation

Every command follows these rules:

1. **Every value has a flag.** A prompt only fills a flag that is missing.
2. **Prompts only in a terminal.** When stdin is not a TTY and a required value is missing, the command fails with an error naming every missing flag at once. A CI job or a script never hangs.
3. **Show first, then change.** A command that changes a machine or a cluster (`host install`, `cluster sync`, `cluster bootstrap`) shows what it would do. In a terminal it then asks; outside one, it needs `--apply`.
4. **A destructive step needs nothing beyond `--apply`.** The dry run names each destructive action, such as wiping a disk, stopping a VM or cancelling a vSwitch, with the host, cluster or vSwitch it touches. `--apply`, or the yes in a terminal, carries out all of it, on every target. No command asks for a typed name or takes `--confirm`: one command acts on several hosts, and one flag says go.
5. **A command that only writes project files** writes them and prints what changed. Git is the undo.

- **One helper serves every command.** It collects every missing flag before it asks for any, so the error outside a terminal names them all; the command prints its plan, and the helper asks for the yes. A test gives it the terminal or not.
- **`--yes` goes.** `update --yes`, which installs the new tools, becomes `--apply`.

### The project's settings

- **The repository** is a `repo:` block of `autark8s.yaml`, set by `autark8s repo set` and `repo trust` or by hand:

  ```yaml
  repo:
    url: ssh://git@forgejo.example.com:2222/org/project
    known_hosts:
      - "[forgejo.example.com]:2222 ssh-ed25519 AAAA…"
  ```

  - `kubernetes/settings/repo-vars.yaml` is rendered from it and never edited by hand.
  - `cluster bootstrap` writes `known_hosts` into Flux's `flux-system` Secret. With a `github.com` URL and no `known_hosts`, it uses the GitHub keys the release ships. With another host and no entry for it (`[host]:port` when the port isn't 22), it stops before it changes the cluster.
  - `repo set` fetches the host's keys, prints their fingerprints and asks before writing them: GitHub's from `api.github.com/meta` over HTTPS, others with `ssh-keyscan`, which trusts the first key it sees. `repo trust` fetches them again and shows what differs; `--check` fails on a difference. Either edits only its host's lines.

- **A cluster's OpenTofu state** is the cluster's own, as each cluster's tofu root already holds it. `autark8s.yaml` keeps an optional project default, so a second cluster isn't asked again:

  ```yaml
  state:
    default:
      s3:
        bucket: example-tofu-state
        endpoint: https://s3.region-1.example.com
        region: region-1
  ```

  - A backend is one key named after it, its fields under it. `s3` is built; another (`pg`, `http`) is added beside it when a project needs it.
  - The backend's credentials stay in the cluster's `backend.sops.yaml`, their keys per backend.
  - Moving an existing cluster's state to another backend needs `tofu init -migrate-state`; no command does it yet.

### Sync

`cluster sync <cluster>` brings a cluster in line with its files: it renders the cluster's variables and storage files, runs `tofu plan`, shows the plan, and applies on the operator's yes (or `--apply`). Syncing hosts, and the whole project, is designed when it is built ([iterations.md](iterations.md)): a host runs VMs of several clusters, so a host's changes are not one cluster's alone.

### What the topology entails

- **The topology is the source.** What follows from a cluster's topology files is derived by `cluster sync`, on every run, not once when the cluster is made. A changed cluster is another sync: its dry run shows what the change entails, and `--apply` writes it.
- **A local data disk means TopoLVM.** A cluster with a node that has `data_disks` runs TopoLVM: `sync` lists it and renders its storage files, renders them again when the disks change, and removes both when the last disk goes. No command adds TopoLVM by hand. Network storage, such as Ceph, is designed when it comes.
- **What is derived lives in a generated file.** Each cluster has one generated kustomization, listed once by its own `controllers/kustomization.yaml`. `sync` rewrites only that file, and `check` fails when it is stale. The cluster's own kustomization stays the adopter's. v0.2.0's snapshot moves TopoLVM's entries out of a project's kustomization into it.
- **Removing TopoLVM is destructive.** The dry run names it, `--apply` runs it, and `sync` refuses it while the cluster holds TopoLVM volumes.
- **The topology is written by hand.** `cluster add` and `host add` write their starter files; commands that shape it further, a VM carved from a host and edited or removed, come after these iterations ([#464](https://github.com/a-h-i/autark8s/issues/464)) and work beside hand edits.

### Where the tools come from

- A project's `mise.toml` keeps its `include` of the release's tool list, a `mise.toml` in this repository at the release's tag, so `mise lock` covers every tool `autark8s` runs.
- The `autark8s-tools` archive goes: once the scripts are commands it has nothing to deliver. The tool list moves out of the `autark8s-tools/` folder.
- `autark8s` puts the project's mise-pinned tools on its PATH when it runs them, as `lib.sh` does today.
- `autark8s check` embeds the checks of `autark8s-tools/lib/check.d/` and runs them as scripts, as `host pull` embeds `hardware.sh`.

### Secrets

The rules the scripts keep move into Go unchanged:

- A decrypted value is written only under the runtime folder (`XDG_RUNTIME_DIR`, on tmpfs or the macOS RAM disk), mode 0600 in a 0700 folder, and removed when the command ends.
- A value reaches a tool on stdin, never on a command line. A Secret is applied server-side, so no value lands in a `last-applied-configuration` annotation.
- A command that makes a secrets file refuses to replace one that exists, and writes a temporary file beside it before moving it into place.

### One release

Every iteration ships in one release, **v0.2.0**. Each iteration removes the commands and scripts it replaces, so `main` mixes old and new flows until the last one; its checks and tests pass at every commit. An adopter only ever sees a release, cut from its own release branch.

- **`update` moves a project across.** Each iteration that changes a file an adopter holds adds its step to v0.2.0's snapshot, in order: the old command names in the starter files (the `admin check:*` tasks in `mise.toml`, the header comments of `autark8s.yaml` and `.sops.yaml`), the `autark8s-render-storage` comment `component add` writes, TopoLVM's entries into the generated kustomization, the `state:` block, `REPO_SYNC_URL` into `repo:`, the `include` and the archive.
- **A release candidate** runs v0.2.0's snapshot, so a project can try an iteration before the release.
- **Breaking:** every renamed command and every removed script gets its line in the release's `## Breaking`.

## What must keep holding

- A project stays editable by hand.
- Root and secrets stay at least as strict as they are now. A destructive step is shown in the dry run before `--apply` runs it.
- Flux verifies the Git host's key; nothing turns host-key checking off.
- The cluster's own Git source stays read-only.

## Out of scope

- **Image automation pushing over SSH** ([#430](https://github.com/a-h-i/autark8s/issues/430)), and whether a push URL survives beside `repo.url`: settled when #430 is shaped.
- **A `cluster state move` command** for moving state between backends.
- **`autark8s-hetzner-auction-watch`**: not a step of any flow; it leaves the CLI's release.
- **Commands that shape the topology** ([#464](https://github.com/a-h-i/autark8s/issues/464)): a VM declared in a cluster and carved from a host's resources, edited and removed, beside hand edits.
- **A desktop app that drives the CLI** ([#131](https://github.com/a-h-i/autark8s/issues/131)).

## Alternatives

- **One command per script:** rejected. It moves the scripts' names into the CLI and keeps the flows as long as they are.
- **Verb first (`autark8s add cluster`, `autark8s sync cluster`):** rejected. The verbs multiply as the scripts move in, and nothing lists what can be done to one cluster.
- **The Git host's keys in a file of their own (`kubernetes/settings/git-known-hosts`) beside a hand-edited `repo-vars.yaml`:** rejected. Two files, and no single owner of the repository's settings.
- **`init` writing GitHub's keys into the project:** rejected. A rotation of GitHub's keys would break every project until each is edited; the release's copy stays current.
- **A state backend as a `backend:` field beside flat fields:** rejected. Which fields are valid would depend on another field's value.
- **State only per cluster, with no project default:** rejected. Most projects use one bucket, and every cluster would ask again.
- **The tool list embedded in the CLI, or the CLI checking the tools' versions itself:** rejected. The first rebuilds what mise does; the second loses `mise.lock`.
- **The scripts kept as scripts the CLI runs:** rejected. Their dependencies, flags and errors stay separate from the CLI's.

## Open questions

- **`autark8s-ramdisk`:** a fix `doctor` offers, or a `workstation` noun.
- **`generate`:** whether it goes, now that `update` adds and merges starter files.
- **`unlock`:** a PTY library in Go, or the CLI keeps running `unlock.py`.
