# The release flow

For the people who release autark8s: what a release is made of, the script that prepares one, the workflow that publishes it, the gate a tag has to pass, and the release branches that patches are tagged on.

A release is a tag, `vX.Y.Z`, or `vX.Y.Z-rc.N` for a candidate. A candidate is a candidate for a version: it uses that version's notes, goes everywhere a release does, and its GitHub release is marked as a pre-release.

## 1. What a release publishes

| Part                    | Where it goes                                                                                                                       | Built by                  |
| ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------- | ------------------------- |
| The `autark8s` CLI      | `autark8s-<version>-<os>-<arch>.tar.gz` on the GitHub release                                                                       | `scripts/build-release`   |
| The tools               | `autark8s-tools-<version>.tar.gz` on the GitHub release                                                                             | `scripts/build-release`   |
| The host collection     | `autark8s-host-<version>.tar.gz` on the GitHub release                                                                              | `scripts/build-release`   |
| The checksums           | `SHA256SUMS` on the GitHub release                                                                                                  | `scripts/build-release`   |
| The Kubernetes artifact | `ghcr.io/a-h-i/autark8s/kubernetes:<tag>`, a Flux artifact of `kubernetes/`, its links to `docs/latest/` pointed at the tag's minor | `scripts/publish-oci`     |
| The OpenTofu modules    | `ghcr.io/a-h-i/autark8s/tofu:<tag>`, one module package of `tofu/modules/`                                                          | `scripts/publish-oci`     |
| The notes               | The GitHub release's description, from `docs/releases/vX.Y.Z.md`                                                                    | `scripts/prepare-release` |

## 2. The notes, and `scripts/prepare-release`

The notes tell an adopter what a release changes for them. They are not a history of changes: git holds that.

- **A change gets a line when** an adopter must do something to take the release, or their project, hosts or clusters behave differently once they have.
- **A change gets no line when** an adopter would never meet it: tests, fixtures and CI, a refactor, the wording of a page, what a failure prints, a fix to something no release has shipped, the tooling of this repository.
- **In doubt, ask what the adopter would do with the line.** If the answer is nothing, leave it out.
- **A sponsor's thanks is the one exception.** A sponsor whose tier promises a thanks in the notes gets a line under `## Notes` of the next release.

The line goes into `docs/releases/next.md` in the same change, under one of five headings:

| Heading       | What goes under it                                                              |
| ------------- | ------------------------------------------------------------------------------- |
| `## Breaking` | Something the adopter must do before or after the upgrade, with the step        |
| `## Added`    | A component, command, setting or check they can now use                         |
| `## Changed`  | A default, a behaviour or a check's rule they will meet, different from before  |
| `## Fixed`    | A fault of a published release that they could have hit, and what happens now   |
| `## Notes`    | Anything else about the release the adopter should know, and a sponsor's thanks |

A line says what changes for the adopter and what to do about it, in their terms: the command, the setting, the file in their project. It does not say how the change was made.

```sh
scripts/prepare-release vX.Y.Z
```

- **What it writes:** `docs/releases/vX.Y.Z.md`, from the sections of `next.md` as written, plus a Dependencies section: the pins added, removed or changed since the highest published full release below the version, or `First release.` when there is none. It then empties `next.md`.
- **Run again for the same version,** it appends the new lines of `next.md` to the file's sections and rebuilds Dependencies. That is how notes written between two candidates reach the version's file.
- **What it refuses:** a version that is already tagged, uncommitted changes, and a `next.md` with a heading other than the five, or with none of them on the first run.
- **What it leaves to you:** it commits and tags nothing. It prints the `git add`, `git commit` and `git tag -s` commands, the tag signed, with the next candidate's number.

The commit goes to `main` like any other, and its CI runs. The tag goes on that commit or a later one of `main`, whose CI is green: the workflow reads the notes from the tag's commit.

A patch is prepared the same way on its line's branch, `release/vX.Y` ([section 7](#7-release-branches)):

- **The branch keeps its own `next.md`.** A cherry-pick brings the fix's line with it, and `scripts/prepare-release` runs on the branch.
- **The patch's notes also land on `main`,** so `main` holds every release's notes. The release workflow opens the pull request ([section 4](#4-the-release-workflow)). On it, the `next.md` lines the patch carries are dropped from `main`'s.
- **The next minor's notes and Dependencies are relative to the last patch,** not to the line's first release: `prepare-release` compares against the highest release below the version.

## 3. The gate

The release workflow first checks that the tag's commit was tested, with [scripts/release-gate](../../scripts/release-gate), on the tag's branch:

- **`main`** when the commit is on `main`;
- **else `release/vX.Y`,** for the tag's own minor, when the commit is on that branch;
- **else none:** the tag is refused. A tag `v0.1.2` on `release/v0.0` is refused.

It refuses the release unless all of these hold, counting only runs on the tag's branch:

- **The workflow runs on the tag.** A run started by hand must be started on the tag itself.
- **The tag is signed by a release signing key.** It is an annotated tag, signed with OpenPGP by a key in `.github/release-signing-keys/` on `main` (see [Release signing keys](#release-signing-keys)).
- **Every push run on the tag's commit succeeded,** whatever the workflow.
- **`check` ran on that commit.** It has no path filter, so every commit has a run.
- **For `bsd-userland`, `host-vm` and `install-vm`, the newest run at or before the tag's commit succeeded.** Their path filters skip most commits, so the run that counts is often on an earlier commit.

"Newest" means the last run started, and only that one run is judged. A failed run on the tag's commit is not rescued by a green run on the commit before it. What replaces a failed newest run is a newer one that passes:

- a later push that starts the workflow;
- a rerun of the failed run that turns it green;
- for `bsd-userland`, `host-vm` and `install-vm`, a run started by hand on the tag's branch, which counts like a push run:

  ```sh
  gh workflow run host-vm.yaml --ref main
  ```

  Start it with no inputs. `host-vm` takes a `base` input, and the gate cannot see a base chosen by hand.

A run on `main` never stands in for a release branch's. The release workflow starts the three on a branch it cuts ([section 7](#7-release-branches)). On a branch cut by hand, start them by hand, or a tag whose branch no push has run them on is refused:

```sh
gh workflow run bsd-userland.yaml --ref release/vX.Y
gh workflow run host-vm.yaml --ref release/vX.Y
gh workflow run install-vm.yaml --ref release/vX.Y
```

### Release signing keys

Each `*.asc` file in `.github/release-signing-keys/` is the public key of one person who may tag a release. The gate reads the folder, and `scripts/verify-release-tag`, as they stand on `main`, not at the tag's commit.

- **Adding a signer:** commit their exported public key as `.github/release-signing-keys/<github-login>.asc`:

  ```sh
  gpg --armor --export --export-options export-minimal <key-id> > .github/release-signing-keys/<github-login>.asc
  ```

- **Removing a signer:** delete their file. From then on their key counts for no new release, whatever commit the tag is on.
- **Checking a tag before pushing it:** the same check the gate runs, with no key of your own needed:

  ```sh
  scripts/verify-release-tag vX.Y.Z .github/release-signing-keys
  ```

## 4. The release workflow

`.github/workflows/release.yaml` starts when a tag `v*` is pushed. Its jobs run in this order, and each needs the one before it:

| Job                | What it does                                                                                                                                                                                                                    |
| ------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `commit-ci`        | The gate of section 3.                                                                                                                                                                                                          |
| `host-vm`          | The upgrade test from the highest published full release below the tag to the tag. With no full release yet, it runs nothing.                                                                                                   |
| `notes`            | Fails if the tag is not a version, or `docs/releases/vX.Y.Z.md` is missing.                                                                                                                                                     |
| `build`            | Builds the release's archives and checksums from the tag.                                                                                                                                                                       |
| `smoke`            | Uses what was built as an adopter would: the tools and the CLI in a fresh project, the collection installed from a URL. Pushes both OCI artifacts to a throwaway registry and pulls them back.                                  |
| `release`          | Attests the archives, creates a draft GitHub release with them, pushes the two OCI artifacts under `sha-<commit>` and signs each digest with cosign as this workflow. Then it gives them the version and publishes the release. |
| `website`          | Tells the website's repository that a release was published.                                                                                                                                                                    |
| `release-branch`   | For a published `vX.Y.0` whose gate branch is `main`: creates `release/vX.Y` at the tag's commit, and starts `bsd-userland`, `host-vm` and `install-vm` on it.                                                                  |
| `notes-to-main`    | For a published patch whose gate branch is a `release/vX.Y`: opens a pull request into `main` that adds the patch's notes.                                                                                                      |
| `reference-update` | For a published release or candidate not below the highest published full release: opens a pull request into `main` that moves `examples/reference` to it with its own `autark8s update`.                                       |

- **The Latest marker stays on the highest release.** A tag below the highest published full release is created and published with `--latest=false` ([scripts/release-latest](../../scripts/release-latest)), so a patch to an older line doesn't take the marker from a newer one.
- **`release-branch` cuts each minor's branch.** [scripts/cut-release-branch](../../scripts/cut-release-branch) creates `release/vX.Y` through GitHub's API with the release GitHub App's token, made for this repository only, with `contents: write`. The `release-branches` ruleset lets only the app and admins create a `release/*` branch. It starts the VM workflows with the workflow's own token, with `actions: write`: a `workflow_dispatch` made with it starts a run. It cuts none for a candidate or a patch.
  - **When the branch exists at the tag's commit,** it creates nothing, and starts only the VM workflows with no run on the branch, so a rerun of a job that failed after the cut repairs it.
  - **If the branch exists at another commit,** the job fails and says so. The branch is left as it is: [Cutting a branch](#cutting-a-branch) says what to do.
  - **A failure of `release-branch` leaves the release published.**
- **`notes-to-main` never merges.** [scripts/notes-to-main](../../scripts/notes-to-main) pushes a branch `release-notes/vX.Y.Z` from `main`'s tip, with one commit that adds `docs/releases/vX.Y.Z.md` as it is at the tag, and opens the pull request. It opens none for a candidate or when `main` already has the file. When the branch exists it pushes nothing, and opens its pull request if it has none, so a rerun of a job that failed after the push repairs it. The pull request goes through `main`'s ruleset like any other.
- **`notes-to-main` uses the release GitHub App's token,** made for this repository only, with `contents: write` and `pull-requests: write`. A pull request opened with the workflow's own token would start no workflow, so `main`'s required CI would never run on it.
- **A failure of `notes-to-main` leaves the release published.** Open the pull request by hand ([Cutting a release](cut-a-release.md#6-cutting-a-patch)).
- **`reference-update` moves the reference project as an adopter's project moves.** [scripts/update-reference](../../scripts/update-reference) downloads the tag's CLI from the release, verifies its build attestation by this workflow on the tag, and runs its `autark8s update --to <tag>` in `examples/reference`, on `main`'s tip. It pushes the commits `update` made as a branch `reference-update/<tag>` and opens the pull request, with the same app token as `notes-to-main`, and never merges it. The pull request's CI is the first run of `update` on a real project with a real release.
  - **A candidate's pull request is not merged.** It is for its CI, and for fixing `update` before the release. The full release's pull request is the one that merges, so `main`'s reference project pins only releases.
  - **If `update` stops** for a file it could not merge or a step for the operator, the job commits what `update` left, conflict markers included, and opens the pull request as a draft with `update`'s output in its body. The same when `update` ends before the tag, at a version deployed on its own.
  - **A failure of `update` that is not a stop** pushes nothing and fails the job, with `update`'s output in its log. So does a failed attestation.
  - **It opens none** when the reference project is already on the tag. When the branch exists, it pushes nothing, and opens its pull request, as a draft, if it has none.
  - **A patch below the highest full release** gets no pull request: `main`'s reference project is already on a newer release.

- **The order of the last step is deliberate.** The OCI artifacts get their version only after they are signed, and the GitHub release is published last. A failure before that is fixed by running the workflow again.
- **A published release is never withdrawn.** A broken release is followed by a patch release.

### The website's docs

The website builds its docs from published full releases only: one set per minor line, from the line's newest patch. The newest line is `latest`. A candidate never reaches it, and neither does `main`: a docs change shows on the website with the first release that holds it.

- **A patch to an older line rebuilds that line's docs.** With v1.0.2 out, v0.0.5 replaces the v0.0 docs with v0.0.5's; `latest` stays v1.0.2.
- **Each set is built from its own tag:** its pages and its `@AUTARK8S_TAG@`.
- **The releases page is not part of a set.** It lists every published full release and links each to its GitHub release.
- **The `website` job starts the rebuild,** and the website also rebuilds once a day, so a release whose job failed still reaches it.

### A dry run

```sh
gh workflow run release.yaml --ref <tag> -f tag=<tag>
```

Started by hand with `publish` off, the workflow runs the gate, builds, runs the smoke test and makes the draft release, then deletes the draft. It pushes nothing to the registry and tells the website nothing.

## 5. Releasing, step by step

1. `scripts/prepare-release vX.Y.Z`, review the file it wrote, commit and push.
2. Wait for that commit's CI. If the newest `host-vm` or `install-vm` run is not green, start one by hand, as in section 3. A push to `main` cancels the push runs still going on the commits before it, and a cancelled run fails the gate: tag a commit whose runs finished, which after merging several pull requests at once is the last one.
   Check that the last `host-vm-nightly` run on `main` is green. It tests the host upgrade from the last release, which the gate tests only after the tag; if it is red or predates a host change, start one with `gh workflow run host-vm-nightly.yaml --ref main` and wait for it.
3. Tag the commit with a signed tag, using a key in `.github/release-signing-keys/`, and push the tag: `git tag -s vX.Y.Z-rc.1 -m vX.Y.Z-rc.1 && git push origin vX.Y.Z-rc.1`.
4. Watch the `release` workflow. If it fails, after a fix make a new tag.
5. Once the release is published, `reference-update` opens its pull request into `main`.
   - **A candidate's:** read its CI. A failure there, or a stop, is a problem of `update` or of the release: fix it on `main` and tag the next candidate. Then close the pull request, unmerged.
   - **A release's:** if it is a draft, make the fix on its branch, as the body's output says, then mark it ready. Merge it once its CI passes, like any other.
   - **If the job failed,** open the pull request by hand, from a checkout of `main` signed in with `gh`: `scripts/update-reference vX.Y.Z`.

A patch follows the same steps on `release/vX.Y`: [Cutting a release](cut-a-release.md#6-cutting-a-patch) gives the order.

## 6. A snapshot for `autark8s update`

`autark8s update` takes a project through each release between its pin and the target. A release that needs more than its pins moved has a snapshot: the steps `update` runs for that version, in `cli/internal/update/snapshot.go`.

- **Most releases have none.** A version with no snapshot gets the pseudo snapshot, which moves the pins and nothing else. Add one when an adopter's project needs a change to a file it owns, and the release notes would otherwise tell them to make it by hand.
- **A snapshot is registered under its version,** in `registered`, and is never changed once that version is released: it is what reaching that version meant. A later fix is a step in a later version's snapshot.
- **The steps available:**

  | Step             | What it does                                                                                                                                                           |
  | ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
  | `PinStep`        | Moves every pin to the version. Every snapshot starts with it.                                                                                                         |
  | `AddFile`        | Adds a file the project lacks, from content the snapshot carries; a project that has the file keeps it.                                                                |
  | `SignatureCheck` | The model for a block written in place: it adds a missing block to a structured file by its keys, and leaves everything else alone.                                    |
  | `MiseSetting`    | Adds a missing key to `mise.toml`'s `[settings]`, with its comment; a project that has the key keeps it.                                                               |
  | `Merge`          | Merges a file three ways, from the base of the release the project comes from to the file as the version ships it, both carried; a merge it can't do stops the update. |

  A new kind of step is added when none of these fits, with its own tests: an `Apply` that changes only what the release needs, returns the files it changed, and changes nothing in a project that already has the change.

- **A `Merge` carries a base for every release before its version:** the base of a release is the newest at or before it. A base is only for a release in the version's own line: a patch release on another branch never gets one: an update to a newer line skips it, and a project pinned at it merges like one that took its fix by hand. A test over the registered snapshots fails if a release in `docs/releases/` before the version has none, so a missing base stops the pull request, not an adopter's update.
- **The next minor brings every change of the patches before it.** An update to a newer minor line skips the older line's patches, so:
  - **A patch's step is written on `main` first,** in the next minor's snapshot, in the same pull request as the fix. The release branch carries a copy, registered under the patch's version; only an update to that patch runs it, with the patch's own CLI, built on the branch.
  - **Every such step works whether or not the patch was applied:** `AddFile`, `SignatureCheck`, `MiseSetting`, or a `Merge`, which finds the file already equal or stops. Never a step that assumes the patch ran.
  - **A patch marked `DeployAlone` gives the next minor the same mark.**
- **A version deployed on its own** is marked `DeployAlone: true` in its snapshot. Mark it when its release can't be skipped: a Kubernetes migration the next release builds on, or a layer that must move before another, such as `tofu apply` before Flux. `update` commits that version and ends there, even when the target is later, and tells the adopter to merge the branch, deploy by the notes and run `update` again. The release's notes say what to deploy.
- **Content a snapshot carries is frozen with it,** and ships with a test that compares it to what `autark8s init` or `autark8s add` writes at that release: a file, or the block in a cluster's `OCIRepository`. A pull request that changes such a template also changes the unreleased snapshot, or the test fails.
- **The notes and the snapshot agree.** A change a snapshot makes for the adopter is a line in `docs/releases/next.md` that says `autark8s update` makes it, and for whom.

## 7. Release branches

A fix reaches the adopters of the newest released minor line as a patch release, `vX.Y.Z`, tagged on that line's branch, `release/vX.Y`, while `main` moves on to the next minor.

- **One branch per minor line,** `release/vX.Y`. The release workflow cuts it at `vX.Y.0` when that release is published ([section 4](#4-the-release-workflow)). `release/v0.0` was cut by hand from v0.0.3.
- **What is tagged where:** a minor's first release, `vX.Y.0`, and its candidates are tagged on `main`. Every patch, `vX.Y.Z` with `Z` above 0, is tagged on `release/vX.Y`.
- **A fix lands on `main` first,** and is copied to the branch with `git cherry-pick -x` ([section 8](#8-backporting-a-fix)). A `main` pull request is squash-merged, so it is cherry-picked as its one `main` commit.
- **If `main` has rewritten the code,** the fix is made on the branch, in a pull request that names the `main` pull request or issue.
- **A patch carries** fixes, security fixes and dependency bumps for a CVE. No feature, nothing breaking, nothing an adopter must do beyond a step in the notes.
- **The label `backport/vX.Y`** on a `main` pull request marks it as a candidate for that line, and has the backport workflow cherry-pick it.
- **Only the newest released minor line gets patches.** A line ends when the next minor ships: v0.0 ends with v0.1.0.
- **Cherry-picks are made by the backport workflow,** and by hand if it can't make one, by the steps of section 8.
- **CI runs on `release/**`** from the first push, as on `main`, and the gate counts only the branch's runs ([section 3](#3-the-gate)).
- **What stays on `main` only:** Renovate, the SELinux RPM publish and the scheduled image scans. A CVE bump on the branch is a cherry-pick of `main`'s.
- **The notes:** the branch keeps its own `next.md`, and each patch's notes land on `main` too ([section 2](#2-the-notes-and-scriptsprepare-release)): by the release workflow's `notes-to-main` job, or by hand if it fails.

### Cutting a branch

The release workflow's `release-branch` job cuts the branch. Cut it by hand only if that job failed:

- **It failed before creating the branch,** for a token or a ruleset: fix the cause and re-run the job.
- **It failed because `release/vX.Y` exists at another commit:** find out why the branch is there. When it should start at the tag, an admin deletes it and re-runs the job. Otherwise leave it, and start the three workflows on it if they have not run.
- **Re-running is not possible:** an admin cuts it by hand:

  ```sh
  git fetch origin --tags
  git push origin vX.Y.0^{commit}:refs/heads/release/vX.Y
  gh workflow run bsd-userland.yaml --ref release/vX.Y
  gh workflow run host-vm.yaml --ref release/vX.Y
  gh workflow run install-vm.yaml --ref release/vX.Y
  ```

The three runs started by hand give the gate a run of each VM workflow on the branch: a run on `main` never stands in for one ([section 3](#3-the-gate)).

## 8. Backporting a fix

1. **Label the `main` pull request** `backport/vX.Y` when its fix belongs in the line's next patch, before or after it is merged.
2. **Once it is merged, the backport workflow opens the pull request into `release/vX.Y`.** `.github/workflows/backport.yaml` cherry-picks the `main` commit with `git cherry-pick -x`, onto a branch `backport/<number>-to-release/vX.Y` from `release/vX.Y`, and opens the pull request under the same title. It comments on the `main` pull request with a link to it.
   - **It uses the release GitHub App's token,** with `contents: write` and `pull-requests: write`, so the pull request's CI runs as on a pull request into `main`.
   - **A label added after the merge** backports to that label's line only.
   - **A pull request from a fork gets no backport:** its run has no secrets. Backport it by hand.
3. **Squash-merge the backport pull request** once its CI passes, with the cherry-pick's message, which keeps the `(cherry picked from commit …)` line.
4. **If the workflow comments that it could not cherry-pick,** or its run failed, make the cherry-pick by hand, onto a branch from `release/vX.Y`, named `<type>/<summary>` like any other:

   ```sh
   git fetch origin
   git switch -c fix/<summary> origin/release/vX.Y
   git cherry-pick -x <main-commit>
   ```

   `-x` adds `(cherry picked from commit <main-commit>)` to the message. If a hunk of `docs/releases/next.md` conflicts, the branch's `next.md` takes the fix's line. Then open the pull request into `release/vX.Y`:

   ```sh
   git push -u origin fix/<summary>
   gh pr create --base release/vX.Y --fill
   ```

   A backport that changes a file in `.github/workflows/` is always made by hand: the app has no `workflows` permission, and GitHub refuses its push.

5. **If the cherry-pick doesn't apply** because `main` has rewritten the code, make the fix on the branch instead, in a pull request into `release/vX.Y` that names the `main` pull request or issue.
