# `autark8s update`: plan

A plan, not a description of the repo: nothing here is built yet.

**Goal:** `autark8s update` moves a project from the release it pins to a newer one, one release at a time, as commits on a branch the adopter merges when they choose.

**State:** decided in outline (below); the open question is at the end. The iterations: [iterations.md](iterations.md).

**Built for what releases need now, designed to extend.** A snapshot is an ordered list of steps behind one interface. Moving the pins, adding a missing file from content the snapshot carries, writing a block into a file in place, ending an update at a version that deploys on its own, a stop for the operator, and the three-way merge of a file whose base and new content the snapshot carries are built now; the merge of a file rendered from a template, from an older template the snapshot carries, is built when a release first needs it.

## The problem

- **The release is pinned in many places,** each written once by `autark8s init` or an `autark8s add cluster:*` command:
  - `mise.toml`: the tools' `include` (`?ref=<release>`) and the versions of `autark8s` and `autark8s-tools`;
  - `ansible/requirements.yml`: the URL of the host collection's tarball;
  - each cluster's `tofu/clusters/<cluster>/main.tf`: the modules' `source` (`?tag=<release>`, or on `ghcr.io` from v0.1.0 `?digest=<the release's digest>`, [below](#what-update-verifies));
  - each cluster's `kubernetes/<cluster>/<cluster>.autark8s.yaml`: the OCIRepository's `tag` and `digest`. Its header already says `autark8s update` changes it.
- **Moving them is by hand.** An adopter edits each pin, and nothing checks they all name the same release.
- **A release can need more than new pins.** A file it adds never reaches a project made before it: `.gitleaks.toml` ships with the CLI after v0.0.2, and a v0.0.2 project has none. A setting can move, or a default can become required.
- **`autark8s generate` replaces a whole file.** It loses the adopter's edits, and nothing says which files changed between two releases.
- **The release notes' `## Breaking` steps are for a person,** followed by hand.

## The design

- **The adopter owns every file of the project.** `update` changes only what a release requires, and leaves the rest as it is. It never touches a cluster or a host: it edits files and commits them.
- **The steps are versions.** From v0.1.0 to v0.4.0, `update` takes v0.2.0, then v0.3.0, then v0.4.0, each in turn.
- **Each version has a snapshot.** A snapshot is what it takes to reach that version: Go code in the CLI, registered under the version, and never changed once the version is released. Most versions have a pseudo snapshot, which only moves the pins. A release candidate, `vX.Y.Z-rc.N`, gets the snapshot of `vX.Y.Z`, so the candidate surfaces the release's update problems first.
- **A step changes nothing its change is already in.** Each step leaves a file alone when it holds what the step writes: a pin already on the version, a file the project has, a block, setting or digest already written, a host setting already renamed, a merged file equal to theirs. So a project on a candidate that moves to a later candidate or to the release gets only its pins moved, as long as the snapshot is the same; a step the later one adds or changes still runs.
- **The release's author decides what its snapshot holds,** when the change is made, as they decide its release notes today.
- **A snapshot changes a file only when the release needs it:**
  - **Pins:** every snapshot moves every pin above to its version. A pin is edited through the keys of the file that holds it, never by replacing text: the `autark8s` and `autark8s-tools` versions and the `include` in `mise.toml`, the platform's entry under `collections` in `ansible/requirements.yml` (its URL carries the release twice, as `v0.0.2/autark8s-host-0.0.2.tar.gz`), each module's `source` and each OCIRepository's `ref`. A digest is read from the address the pin names, verified ([below](#what-update-verifies)), and written only where the pin already has one. `mise lock` runs after `mise.toml` changes. A project with any pin on a folder is refused, a single cluster's included.
  - **A missing file is added** from the content the snapshot carries, frozen with it, such as `.gitleaks.toml`.
  - **A changed default is written in place.** A default that changes, or becomes required and explicit, is written into the file that holds it: a key added to a structured file, with `yq`.
  - **A file whose shape changed is merged three ways** ([below](#the-three-way-merge)). The base is the file as the release before shipped it, "theirs" as the version ships it, "ours" the adopter's file. `git merge-file` merges them. What it can't merge is left as a merge conflict, in the file, with git's markers, and the update stops.
  - **A step the operator must do:** the snapshot stops and says what to do ([below](#stop-continue-and-abort)).
- **A snapshot carries the older templates it merges from.** A merge step carries the base and the new content of each file it merges, as it carries a file it adds: that works for a file that is the same in every project, such as a starter file with no template. A file rendered from a template differs per project, so its base is rendered with the project's values from the older release's template, which the snapshot carries, embedded in the CLI and frozen with it. Nothing is fetched from a tag: an update needs no network to merge, and a carried template can't change after its release. Only the templates a merge step needs are carried, not every release's. The new CLI renders an old template, so the data a template reads (fields like `.Release`, functions like `.Module`) becomes a contract: a field or function is only ever added, never renamed or changed in meaning. Each family of templates has its own data and delimiters (`starter/` uses `[[ ]]` on `Tools`, `tofu/` uses `{{ }}` on `TofuRoot`), and the contract holds per family.
- **Every pin names one release before `update` starts.** It reads every pin above; when they name different releases, it refuses and lists each pin with the release it names.
- **The CLI moves itself first.** It reads the release the project pins from `mise.toml`'s `autark8s` version, and finds the newest full release from GitHub's releases; `--to <tag>` names another, newer one. The versions between are the full releases on GitHub between the pin and the target, then the target; release candidates are taken only as the target, by `--to`. A version with no snapshot in the registry gets its release's when it is a candidate, else the pseudo snapshot. A release in the range that GitHub no longer lists stops `update` before it changes anything, with an error naming the missing release and the two it falls between. When it is not the target's CLI, it verifies the target's CLI ([below](#what-update-verifies)), runs it (`autark8s update …`) and leaves the rest to it, so every snapshot up to the target is there. It runs inside the project, where `mise.toml`'s `[tool_alias]` names the CLI (spike, below). The run it starts carries an environment variable that marks it as the target's run: one so marked never starts another, and fails if it is not the target's CLI. Every `update`, `--continue` and `--abort` does the same.
- **The work goes on a branch.** `update` refuses a tree with uncommitted changes to tracked files; untracked files don't count. It makes `deps/autark8s` from `HEAD`, or `deps/autark8s-1`, `-2`, … when that name is taken, and checks it out.
- **One commit per version.** A version's snapshot either ends in one commit, or stops the update with nothing committed for that version. The message is a Conventional Commit naming the version: `chore(deps): update autark8s to vX.Y.Z`. An adopter with another convention rewords the commits on the branch before merging.
- **A stop works like `git rebase`.** On a conflict, or a step for the operator, `update` stops with the version's changes in the working tree, uncommitted, and prints what to do. The operator fixes the files and runs `autark8s update --continue`, which commits the version and goes on; there is nothing to stage. `autark8s update --abort` checks out where it started and deletes the branch. The state of an update in progress is in `.git/autark8s-update/`. The details are [below](#stop-continue-and-abort).
- **Every cluster moves together.** Each commit moves every cluster's pins. The clusters' Flux follows `main`, so merging the branch moves every cluster's Kubernetes release at once; the OpenTofu modules move at each cluster's next apply.
- **A version that must be deployed on its own ends the update.** Merging a branch moves the clusters from the release `main` pins straight to the branch's last version, skipping those between. A snapshot marks its version as deployed on its own when its release can't be skipped: a Kubernetes migration the next release builds on, or a layer that must move before another (`tofu apply` before Flux). `update` commits that version and ends there, even when the target is later, and says why: merge the branch, deploy that release by its notes, then run `update` again for the rest. A candidate takes its release's mark, and the release still ends an update from its candidate: the release's own files may differ from the candidate's, and it is deployed alone again.
- **What happens to the branch is the adopter's:** merge it, squash it, open a pull request, or leave it. `update` pushes nothing.
- **The dependencies are installed at the end.** Once the last version is committed, `update` asks to run `mise install` and `mise run ansible-deps`, which install the tools and collections the new pins name; `--yes` runs them without asking. A refusal leaves the commits as they are, and prints both commands.
- **At the end,** `update` prints, for each version it took, the link to its release notes: what to run on clusters and hosts is there.

## Stop, continue and abort

- **A step can stop the update.** It returns the files it changed and, for each file it can't settle, why: a merge conflict, or a step for the operator with what to do. The snapshot's other steps still run, so one stop names everything the version needs from the operator, and `--continue` never resumes halfway through a snapshot.
- **A stop leaves the version uncommitted.** The versions before it are committed on the branch; the stopped version's changes are in the working tree. `update` exits with status 1, as `git rebase` does on a conflict, so a script with `--yes` doesn't take a stop for a finished update. It neither installs the dependencies nor prints the release notes: those come when the update ends.
- **What the stop prints:**
  - the version it stopped at, the branch, and the versions committed before it;
  - each file to fix, and why: `conflict` for a merge it couldn't do, or the step's own words;
  - the command to go on and the command to give up, each naming the CLI that started the update, so it runs the same CLI the operator ran:

    ```text
    stopped at v0.1.2 on branch deps/autark8s; committed: v0.1.1
    fix these files, then go on or give up:
      kubernetes/observability/apps/lgtm/alertmanager-patch.yaml: conflict
    go on:   mise exec autark8s@v0.1.0 -- autark8s update --continue
    give up: mise exec autark8s@v0.1.0 -- autark8s update --abort
    ```

    The handed-off run learns the starting CLI's release from the variable that marks it: its value is that release, not `1`. A dev build that started it prints `autark8s update --continue`.
- **The state is a file in `.git/autark8s-update/`:** the ref `update` started from (a branch name, or a commit when `HEAD` was detached), the branch it made, the target, the versions still to take, the versions taken, the verified digests, the clusters on a mirror, the stopped version and the files its stop named, and the files its steps changed. It lives under `.git` so no commit carries it, and is removed when the update ends or is aborted. Only the target's CLI reads `state.json`, and its format is free to change between releases. The one thing any CLI reads is `.git/autark8s-update/target`, whose whole content is the target's tag.
- **`--continue` and `--abort` run in the target's CLI.** As `update` does, a CLI that is not the target's verifies the target's and hands off to it, marked; it takes the target from the `target` file, not from GitHub and not from `state.json`. **The `target` file is a contract between releases: it is never renamed or reshaped,** so a CLI of any release that finds it hands `update`, `--continue` and `--abort` to that tag's CLI, the refusal of a second `update` included.
- **`--continue` trusts the operator, and checks two things.** It refuses while `HEAD` is not the update's branch, and while a file the stop named still has a line that starts with git's conflict markers (`<<<<<<<`, `=======`, `>>>>>>>`, `|||||||`), or, for a `.yaml` or `.yml` file, doesn't parse as YAML; it names each such file. Then it commits the files the version's steps changed and every other change to a tracked file, as the version's commit, and goes on with the versions still to take. It doesn't verify the versions again: they were verified before the branch was made, and the digests are in the state.
- **A version deployed on its own ends the update after `--continue` too.** When the stopped version is marked deployed on its own and is not the target, `--continue` commits it and ends there, as `update` does; the next `update` takes the rest. A later version can stop again, and `--continue` takes it the same way.
- **The end of a continued update is the end of any update:** the dependencies asked for or installed with `--yes`, the release notes of every version taken, both runs' included, and the warning for each cluster on a mirror.
- **`--abort` returns to where the update started.** It refuses, naming them, while a tracked file that no step of the stopped version changed differs from `HEAD`. Then it checks out the ref it started from, discarding the stopped version's changes to tracked files, removes the files its steps created (`update` records the untracked files there were before the steps ran, so it never removes one it didn't create), deletes the branch with its commits, and removes the state. A file the operator made that no step created is left, untracked.
- **A second `update` while one is stopped is refused,** before anything else is checked: it names the branch and the stopped version, and prints the two commands above. `--continue` or `--abort` with no update in progress is refused too. `--continue` and `--abort` take no `--to`.

## The three-way merge

- **A merge step names a file of the project and carries its contents:** "theirs", the file as the version ships it, and one base per release that shipped it differently. Both are embedded in the CLI and frozen with the snapshot.
- **The base is the file as the release the project comes from shipped it.** A step gets that release, the version before its own in the update, and takes the base of the newest release at or before it. From a candidate of the step's release, whose snapshot merged the file already, the base is theirs, unless the step carries a base for an earlier candidate that shipped the file differently: the project's edits since are kept, and only a change to theirs comes in. A step for a release works on a project at any patch level of the release before it: patch releases are cut from release branches, and one that ships the file differently, or ships the fix itself, adds its base to the step.
- **Per file, in order:**
  - no file: the project doesn't use it, and the step leaves it alone;
  - ours equals theirs: nothing to do, as in a project that took the change by hand or from a patch release;
  - ours equals the base: ours becomes theirs;
  - `git merge-file` (ours, the base, theirs, into a temporary copy): when it merges cleanly, and the merge of a YAML file parses with no key twice in a map, the result is ours. It keeps every comment and the file's layout;
  - otherwise the file gets `git merge-file`'s output, with git's conflict markers in the diff3 style, labelled `ours`, the base's release and the version, and the update stops ([above](#stop-continue-and-abort)). A clean merge refused for a duplicate key, such as one both sides added at different places, has no markers of its own: the file gets each side whole between them.
- **A key both sides changed to different values is a conflict, never a choice.** `git merge-file` conflicts on it.
- **`--continue` refuses a named YAML file with a key twice in a map,** as it refuses one that doesn't parse.
- **A key twice in a map is the only duplicate refused.** One value silently wins over the other. A list entry's `name` may repeat in valid files (two mounts of one volume), and a merge that repeats one where it must not fails loudly when Flux applies it.
- **Not kyaml's `merge3`.** It was built as a structural merge after `git merge-file`, and its review found three silent wrong merges of HelmRelease values: an entry or a map the adopter deleted came back, an explicit `null` was dropped so a chart's default came back, and a list with two entries of one `name` lost the adopter's change. It may come back only if real updates stop often, and only behind tests of those three.
- **Not yq, not kustomize's strategic merge.** yq has no three-way merge: it overlays one file on another. A strategic merge needs a schema to merge a list by key; without one, as in `spec.values`, a list is replaced whole.

## The first merge: the Alertmanager fix

- **v0.1.0's snapshot merges two files of #183's fix** with the merge step, one pair of base and theirs each:
  - each cluster's `kubernetes/<cluster>/apps/lgtm/alertmanager-patch.yaml`, to the shape of the fix: a sidecar that renders the tenants' configs, since Mimir rejects a setting that reads a file;
  - each cluster's `kubernetes/<cluster>/configs/platform-monitoring/lgtm/mimir.yaml`, which gains the alert `MimirTenantWithoutAlertmanager`.
- **One base for each file, keyed v0.0.1,** since v0.0.1 to v0.0.3 ship each alike. Theirs is each file as v0.1.0 ships it, from `main`. `mimir.yaml`'s theirs carries the alert `MimirTenantNearSeriesLimit` too, which `main` added after v0.0.3: a project takes it with the merge, as a release ships it.
- **Both are starter files, not templates,** so the carried bases and theirs are the same for every project.
- **A cluster without lgtm has neither file,** and is left alone. A cluster with lgtm but without its monitoring has no `mimir.yaml`, and only its patch is merged.
- **A project that took the fix by hand,** from the release note of #183 or from v0.0.4, has ours equal to theirs, and nothing changes. A project that comes from v0.0.4, a patch release of an older line, merges against the same base: v0.0.4 is not a base, since an update to v0.1.0 skips it.

## What `update` verifies

`update` runs the target release's CLI and writes the digests every cluster deploys, on the operator's machine, with their kubeconfig and secrets, before Flux checks anything. It verifies a release before it trusts it.

- **Every check runs before a file changes.** Before it makes the branch, `update` checks every version in the range: the platform's Kubernetes artifact of each, and the target's CLI. A failed check stops `update` with no branch made and every file as it was. It names the version, what failed and what cosign or GitHub said. No flag skips a check.
- **The platform's artifact is verified before its digest is pinned.** For each version, `update` reads the digest that `ghcr.io/a-h-i/autark8s/kubernetes:<version>` names, then verifies the cosign signature on that digest, not on the tag, so the tag can't move between the check and the pin. The identity is the one the tools' `verify_platform` checks: keyless, issued by GitHub Actions, the release workflow `.github/workflows/release.yaml` of `a-h-i/autark8s` run on `refs/tags/<version>`, at a commit on `main`, or on `release/vX.Y` for the version's own minor line. `update` runs `cosign`, a tool every project already pins, as `verify_platform` does. The digest written into each cluster's OCIRepository is the one verified.
- **The OpenTofu modules are verified before their digest is pinned (#213).** For each version, and for the release the project pins, `update` verifies `ghcr.io/a-h-i/autark8s/tofu:<version>` as it does the Kubernetes artifact. A module `source` on `ghcr.io` carries the verified digest alone, `?digest=sha256:…`: OpenTofu 1.13 refuses a source with both `?tag=` and `?digest=` ("cannot set both"), even when they match, so the source can't name its release. Such a pin names no release; `update` reads it as naming the release the project's other pins name, and refuses it, listing it, unless its digest is that release's verified digest. Then it writes each version's verified digest. Chosen over a comment naming the release beside each source, which would be edited as text and can be wrong after a hand edit, and over checking the signature before each `tofu init`, which pins nothing. The v0.1.0 snapshot replaces each `?tag=` on `ghcr.io` with the verified `?digest=`; `autark8s add cluster:tofu` writes it from the start. A source on a mirror keeps its `?tag=`, is checked as a mirror of the Kubernetes artifact is, and warned about.
- **A cluster on a mirror gets the verified digest, or `update` stops.** Its OCIRepository has no `verify` block, so its Flux verifies nothing. `update` reads the digest the mirror's tag names, and writes it only when it equals the digest verified on `ghcr.io`; when they differ, or the mirror can't be read, it stops before any file changes. It writes no `verify` block, and warns, at the start and in the summary at the end, that the cluster's Flux deploys the release unverified, naming the cluster and its artifact address.
- **The target's CLI is verified before it runs.** `[tool_alias]` names `github:a-h-i/autark8s`. mise's `github:` backend checks a release's GitHub artifact attestation when there is one, and installs a release with none, so it can't refuse a forged release. Immutable releases, on for the repository, keep a published asset from being replaced, but not a release from being published by hand; and GitHub's own release attestation, which every asset of an immutable release gets, names only the repository. So the check requires the build attestation the release workflow makes with `actions/attest-build-provenance`, against the same workflow identity as the artifact. Only a CLI that passes it runs; how it is checked and run is settled by a spike (below). The run it starts, marked as the target's run, doesn't verify itself again.
- **The two tools skip mise's minimum release age.** mise waits a day after a release before it installs it, by default. `mise.toml` lists `autark8s` and `autark8s-tools` in `minimum_release_age_excludes`, because `update` verifies their attestation itself: the target's CLI before it runs, and the `autark8s-tools` archive of the version the branch ends on before the branch is made. `init` writes the setting, and the v0.1.0 snapshot writes it into a project that lacks it.
- **The tag's signature is checked by the release workflow.** It builds nothing from a tag that isn't signed by a key in `main`'s `.github/release-signing-keys/` (`scripts/verify-release-tag`), so an artifact or a CLI with the workflow's identity at `refs/tags/<version>` comes from a signed tag. `update` checks no key itself.
- **What `update` can't verify:**
  - **The first update.** v0.0.2's CLI has no `update`, so the operator starts the new CLI by hand with `mise exec`, and only mise checks it, which accepts a release without an attestation. Its release notes give the command to verify the archive first (`gh attestation verify`). For a day after a release, its project doesn't exempt the tools from mise's minimum release age yet, so the command, run after `gh attestation verify`, needs `MISE_MINIMUM_RELEASE_AGE=0`; the docs iteration writes this into the procedure.
  - **The host collection.** `ansible-galaxy` fetches the collection's tarball at `mise run ansible-deps`, and checks no signature.
  - **Modules on a mirror,** at apply time: their source keeps its tag, and OpenTofu fetches whatever it names then.
  - **A cluster on a mirror,** at deploy time: `update` checks the digest once, and Flux deploys it with no check of its own.
  - **The signing workflow itself.** A signature proves the release workflow of `a-h-i/autark8s` made the artifact, not that the commit it built was meant to ship.

## The first update

- **A v0.0.2 project's CLI has no `update`.** The first one is started with the new CLI by hand, from the project: `mise exec autark8s@<release> -- autark8s update`. Its release notes say so.
- **It ships with the platform's signature check (#107).** #107 merges into `main` before the stack, and `main`'s next release, v0.1.0, is the one that brings `update`: the first whose cluster files verify the platform's cosign signature. A release needed before then is cut from a hotfix tag, with the fixes cherry-picked and without #107.
- **Its snapshot adds `.gitleaks.toml`, and writes #107's `verify` block into each cluster's OCIRepository,** both carried in the snapshot. The block goes only where `init` would write it today: an OCIRepository at `oci://ghcr.io/<owner>/<repo>/kubernetes` with no `verify` yet; one at a mirror is left without one, as `autark8s add cluster:kubernetes` leaves it, and `update` warns about it ([below](#what-update-verifies)). Its release notes say that Flux's source-controller must reach `rekor.sigstore.dev`. Nothing else: the other starter changes since v0.0.2 (the admin key checks' tasks and `task.output` in `mise.toml`) are left to the adopter.

## Out of scope

- **Moving one cluster at a time.** Every cluster moves together.
- **A `verify` block for a cluster on a mirror,** even one that holds the signatures: its cluster gets the digest check above and a warning.
- **A project that pins a folder** (`--tools <folder>`): it follows the checkout, and `update` refuses it.
- **Going back to an older release,** and undoing a merged update.
- **A project whose releases come from a mirror.** `update` finds the releases on GitHub (`github.com/a-h-i/autark8s`), and a project that can't reach it can't update. An option to name another repository URL comes later.

## Alternatives

- **Files the platform owns, rewritten whole by `update`,** with an extension point for the adopter's additions: rejected. The adopter owns every file, and the platform forces nothing on them.
- **Merging the branch as is, when a release in it can't be skipped:** rejected. The clusters would jump over that release.
- **Every release's templates inside the CLI:** rejected. The binary would grow with each release; a snapshot carries only the templates its merges need.
- **The older templates fetched from the release's tag:** rejected. An update would need GitHub to merge a file, and a tag can change after its release.
- **The old release's CLI rendering the base:** rejected. v0.0.1 and v0.0.2 can't render a file without writing it into a project.
- **Regenerating every file at each version:** rejected. A file changes only when its release needs it; the rest is the adopter's.
- **Merging the files once, from the first release to the last:** rejected. A snapshot is written against its own version's files, so each version's files are settled before the next runs.
- **`update --cluster <name>`, to move one cluster at a time:** rejected for now. The project would pin two releases at once.
- **Staging the fixed files before `--continue`, as `git rebase` asks:** rejected. Staging adds a step and proves nothing a check of the markers and the YAML doesn't; the commit shows what the operator wrote.
- **`--continue` and `--abort` run by any CLI that reads the state:** rejected. The state's format would become a contract between releases; handing off to the target's CLI keeps one reader of `state.json`, and the frozen `target` file is the only thing any CLI reads.

## Open questions

- **A value a three-way merge needs to render an old template** that the project no longer holds: whether `update` stops and asks the operator, or the snapshot supplies it.

## Spike: `mise exec` for the target's CLI

Checked with mise 2026.12.5, in a copy of `examples/reference/` with an empty mise data folder: `mise exec autark8s@v0.0.1` and `@v0.0.2` each installed the CLI's archive (`autark8s-0.0.x-linux-amd64.tar.gz`), not `autark8s-tools`, and the CLI ran. Outside a project, `mise` doesn't know the `autark8s` alias and fails: `update`, and the first update's command, run from the project.

## Spike: how the target's CLI is verified and run

To settle before the verify iteration is built. mise's `github:` backend takes `slsa_signer_identity` and `slsa_signer_issuer`, which refuse a release without verifiable provenance from that workflow. Check whether, set on `autark8s` in a project's `mise.toml`, they accept the build attestation of a real release and refuse one without it, and whether `mise lock` keeps them.

- **If they do,** `init` and the v0.1.0 snapshot write them, and `update` keeps `mise exec autark8s@<target>`: one install path, and `mise install` refuses an unattested CLI too.
- **If not,** `update` checks the archive itself (`gh attestation verify` or `cosign verify-blob-attestation` with the workflow identity), unpacks it into its cache by its checksum, and runs it from there.

**Result: they don't; `update` checks the archive itself, with `cosign`.** Checked with mise 2026.12.5 and v0.0.3, in a copy of `examples/reference/` with empty mise data, cache and state folders. With both options set to the release workflow, `mise exec autark8s@v0.0.3` installed and ran the CLI, but it did so too with the identity of another workflow (`ci.yaml`) and of another repository: mise verifies the release's GitHub artifact attestations first, which name only the repository, and checks the signer only on SLSA provenance, which the release doesn't publish. With the attestations check off, the options refuse every release, the real one too. `mise lock` keeps the options in `mise.toml`, and records only `provenance = "github-attestations"`. `cosign verify-blob-attestation`, given the archive and the provenance bundle GitHub's attestations API holds for its checksum, verifies v0.0.3's with the workflow's identity and refuses the identity of `ci.yaml`. `update` runs it the way it runs `cosign verify` on the platform's artifact: `cosign` is pinned by every project, and `gh` isn't. It unpacks the verified CLI into a temporary folder and runs it from there, and removes the folder once the run exits: it downloads and verifies the archive on every run anyway, so it keeps no cache.
