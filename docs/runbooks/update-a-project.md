# Updating a project to a newer release

- **The goal:** the project, its clusters and its hosts run a newer release of autark8s.
- **Triggered by:** a new release, which its notes in `docs/releases/` announce, or a fix the project needs.

`autark8s update` moves the project's files; it never touches a cluster or a host and pushes nothing. The deploy is the merge of its branch and the steps the release notes give. Run every command from the project's root. A release's notes: <https://github.com/a-h-i/autark8s/releases>.

A v0.0 project's CLI has no `update`: its first update needs v0.1's or a newer CLI, so start with [section 1](#1-the-first-update-of-an-older-project). Any other project starts at [section 2](#2-the-update).

> The first update's steps, and an update that reaches a release with its own snapshot (v0.0.3, v0.1.0), have not been run on a real project yet.

## 1. The first update of an older project

It needs the GitHub CLI (`gh`), installed and logged in. A v0.0 project's CLI doesn't know `update`, so the CLI of the release these docs describe, `@AUTARK8S_TAG@`, is started by hand. From then on, the project's own CLI runs `update`. mise installs it without checking who built it, so check the archive first.

1. **Download the CLI's archive** of `@AUTARK8S_TAG@` for your machine:

   ```sh
   gh release download @AUTARK8S_TAG@ --repo a-h-i/autark8s --pattern 'autark8s-*-<os>-<arch>.tar.gz' --dir /tmp/autark8s-cli
   ```

2. **Verify it** against the release workflow and the release's tag:

   ```sh
   gh attestation verify /tmp/autark8s-cli/autark8s-*-<os>-<arch>.tar.gz --repo a-h-i/autark8s \
     --signer-workflow a-h-i/autark8s/.github/workflows/release.yaml --source-ref refs/tags/@AUTARK8S_TAG@
   ```

   - Expected: it exits with status 0 (in a terminal it prints `Verification succeeded!`). Anything else, stop: the archive isn't the release's.

3. **Run the update with that release's CLI,** from the project's root:

   ```sh
   MISE_MINIMUM_RELEASE_AGE=0 mise exec autark8s@@AUTARK8S_TAG@ -- autark8s update
   ```

   - `MISE_MINIMUM_RELEASE_AGE=0` is needed because mise waits a day after a release before it installs it, and the project doesn't exempt `autark8s` from that wait until this update writes the setting. It is safe here because step 2 checked the archive.
   - It must run in the project: outside it, mise doesn't know the `autark8s` name.
   - That run is `update` itself: what section 2 says from its step 2 on is what it does.

## 2. The update

1. **A clean tree:** commit or stash the changes to tracked files. Untracked files don't count.
2. **Run it:**

   ```sh
   autark8s update
   ```

   - It moves the project to the newest full release GitHub lists. `--to <release>` names another, newer one, a release candidate too. `--apply` runs the two installs at the end without asking; a v0.1.0 CLI, which starts the update to v0.2.0, calls it `--yes`.
   - It takes each full release between the pinned one and the target, then the target: from v0.1.0 to v0.4.0, it takes v0.2.0, v0.3.0 and v0.4.0.
   - It runs the target's CLI when the running one isn't it, after it has verified that CLI ([what it verifies](#what-update-verifies)).

3. **What it refuses,** before it makes the branch or changes a file:
   - uncommitted changes to tracked files, which it lists;
   - a pin on a folder (`--tools <folder>`, or a cluster's modules at a path): the project follows that checkout and can't be updated;
   - pins that name different releases: it lists each pin with its release. Make them name one, then run it again;
   - `--to` naming a release GitHub doesn't list, or an older one;
   - a release in the range that GitHub no longer lists: it names that release and the two it falls between.
4. **The branch:** `deps/autark8s`, made from `HEAD` and checked out; `deps/autark8s-1`, `-2`, … when the name is taken.
5. **One commit per version,** `chore(deps): update autark8s to vX.Y.Z`. Each commit moves every pin of its release, in every cluster: `mise.toml`, `ansible/requirements.yml`, each cluster's OpenTofu modules and each cluster's `OCIRepository`. A version whose release needs more also adds a file, writes a block or a setting into a file, as its notes say. Everything else in a file stays as it is. An adopter with another commit convention rewords the commits before merging.
6. **A version deployed on its own ends the update.** The merge moves the clusters straight to the branch's last version, skipping those between. A release that can't be skipped says so in its notes. `update` commits it and stops there, even when the target is later, and says why. Then:
   1. Merge the branch ([section 3](#3-merging-and-what-moves-when)).
   2. Deploy that release as its notes say.
   3. Run `autark8s update` again: it goes on from the merged state to the target.
7. **A stop:** a step of a version can need you. `update` then stops, and [When `update` stops](#when-update-stops) says what to do.
8. **A step that fails** is not a stop: it leaves the version's changes in the working tree and says why.
   - **During `--continue`,** run `--continue` again once the cause is fixed, or `--abort`.
   - **During `update`,** nothing is stopped, so `--abort` has nothing to abort: `git status` shows what the step left. Switch back to your branch with `git checkout --force <branch>`, which discards those changes, delete `deps/autark8s` with `git branch -D`, and run `update` again.
9. **The end:** `update` asks to run `mise install` and `mise run ansible-deps`, which install the tools and collections the new pins name; `--apply` answers for you (`--yes` in a v0.1.0 CLI). A refusal leaves the commits as they are and prints both commands. Then it prints each version's release-notes link.
10. **Read each version's notes.** What to run on clusters and hosts, and what a release changes for you, is there.

### Special cases

- **A release candidate** is taken only as the target, and makes every change its release makes. From a candidate, a later candidate or the release moves only the pins, unless it changes something the candidate didn't.
- **A patch of an older line:** moving to a newer minor line, `update` skips a patch release of an older line, made on that line's branch: from v0.0.3 to v0.1.0, it takes v0.1.0 alone, though v0.0.4 is out. A fix lands on `main` first, so v0.1.0 already holds v0.0.4's. From v0.1 on, `--to` takes such a patch: with v0.2.0 out, `--to v0.1.1` takes v0.1.1. A v0.0.x patch is taken by hand, as its release notes say: v0.0.x's CLI has no `update`.

## When `update` stops

A step of a version can need you: a file it could not merge, or something to do by hand. `update` then stops with that version's changes in the working tree, uncommitted, and the versions before it committed on the branch. It exits with status 1, installs nothing and prints no release notes. It prints the version, the branch, each file to fix with why (`conflict` for a merge it could not do, or the step's own words), and two commands, naming the CLI you started the update with:

```text
stopped at v0.1.2 on branch deps/autark8s; committed: v0.1.1
fix these files, then go on or give up:
  kubernetes/observability/apps/lgtm/alertmanager-patch.yaml: conflict
how to settle a conflict: https://autark8s.org/docs/latest/runbooks/update-a-project/
go on:   mise exec autark8s@v0.1.0 -- autark8s update --continue
give up: mise exec autark8s@v0.1.0 -- autark8s update --abort
```

1. **Fix the files.** In a file with a conflict, git's markers hold three versions of each part it could not merge: `<<<<<<< ours` is yours, `||||||| <release>` is the file as the release you came from shipped it, and `>>>>>>> <version>` as the version ships it. Keep what you need of both and delete the markers.
2. **Go on** with the first command. There is nothing to stage, and don't commit: it commits the version, with every other change to a tracked file, and goes on. It names any file still unfixed, and refuses when `HEAD` has moved since the stop; `git reset --soft <commit>`, the one it names, undoes your commits. A later version can stop again, and a version deployed on its own ends the update after `--continue` as it does after `update` (section 2, step 6).
3. **Or give up** with the second command. It discards the stopped version's changes: every file a step of that version changed, and your fixes to them, go back to what the last commit holds. It removes the files the version's steps created, checks out where the update started, and deletes the branch with its commits. It refuses, naming them, while a tracked file that no step of the version changed differs from `HEAD`: commit, stash or undo your change first. An untracked file stays, even one a step edited, unless a step created it.

- **Another `update` is refused** while one is stopped: it names the branch and the version, and prints the two commands. `--continue` and `--abort` with no update stopped are refused too, and take no `--to`.
- **Both run in the CLI of the release the update moves to,** as `update` does: an older CLI verifies the target's and hands the command to it.

## 3. Merging, and what moves when

What happens to the branch is yours: merge it, squash it, open a pull request, or leave it. `update` pushes nothing.

| What                               | Moves when                                                                                                   |
| ---------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Every cluster's Kubernetes release | The branch is merged to the branch Flux follows (`main`): Flux fetches the new artifact on its next interval |
| Each cluster's OpenTofu modules    | After the merge, run `autark8s-tofu <cluster> init`, `plan` and `apply`, as the notes say                    |
| The hosts' collection              | `mise run ansible-deps` installs it; the hosts follow at their next `autark8s-ansible` run                   |
| The tools                          | `mise install` installs them                                                                                 |

Check: `mise run check`, then the release notes' own steps for each version.

## What `update` verifies

`update` writes the digests every cluster deploys, and runs a CLI, on your machine, before Flux checks anything. So it verifies a release first, and every check runs before a file changes.

- **The platform's artifact,** of every version in the range: the cosign signature on the digest `ghcr.io/a-h-i/autark8s/kubernetes:<version>` names, by the release workflow of `a-h-i/autark8s` run on that version's tag, at a commit GitHub shows on `main`, or on `release/vX.Y` for the version's own minor line. The digest written into each cluster's `OCIRepository` is the verified one.
- **The platform's OpenTofu modules,** of every version in the range and of the release the project pins: the cosign signature on the digest `ghcr.io/a-h-i/autark8s/tofu:<version>` names, by the same workflow. A module `source` on `ghcr.io` is pinned by that digest alone, `?digest=sha256:…`: OpenTofu refuses a source with both `?tag=` and `?digest=`. A source by digest must be the verified digest of the release the project pins, or `update` refuses it and lists it. A project made before v0.1.0 has its sources by `?tag=`; v0.1.0's commit replaces each with the verified `?digest=`.
- **The target's CLI,** before it runs, and **the `autark8s-tools` archive** of the version the branch ends on: their build attestation, by the same workflow.
- **A failed check** stops `update` with no branch made and every file as it was. It names the version, what failed and what cosign or GitHub said. No flag skips a check. A network that can't reach `ghcr.io` or `api.github.com` fails it too. Don't go on with a release whose signature or attestation is refused: ask the maintainers.
- **A cluster on a mirror:** its `OCIRepository` has no `verify` block, so its Flux checks nothing. `update` reads the digest the mirror's tag names, and writes it only when it equals the verified one on `ghcr.io`; when they differ, or the mirror can't be read, it stops before any file changes. It warns at the start and at the end, naming the cluster and its artifact address: that cluster's Flux deploys each release unverified.
- **Modules on a mirror** keep their `?tag=`. `update` checks the mirror's tag the same way, and warns that OpenTofu fetches that cluster's modules unverified.
- **What it doesn't verify:** the host collection, which `ansible-galaxy` fetches later and checks no signature of, and, on a mirror, what Flux deploys and OpenTofu fetches later.
