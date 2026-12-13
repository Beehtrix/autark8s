# Cutting a release

- **The goal:** a tag `vX.Y.Z` marks a release, and `docs/releases/vX.Y.Z.md` says what changed in it and which pins moved.
- **Triggered by:** you decide that what is on `main` is ready to publish, or that the fixes on a release branch are ready to ship as a patch.

Run every command from the repo root, on `main`, or on `release/vX.Y` for a patch ([section 6](#6-cutting-a-patch)), with everything committed and `gh` signed in.

## 1. While you work

A change an adopter needs to know about adds a line to `docs/releases/next.md`, under one of five headings: `## Breaking`, `## Added`, `## Changed`, `## Fixed` or `## Notes`. [The release flow](release-flow.md#2-the-notes-and-scriptsprepare-release) says which changes those are. Leave out a heading with nothing under it. No other heading is allowed.

## 2. Prepare the release

```
scripts/prepare-release vX.Y.Z
```

It writes `docs/releases/vX.Y.Z.md`: the title, the sections of `next.md` in the order Breaking, Added, Changed, Fixed, Notes, and a `## Dependencies` table of the pins added, removed or changed since the highest published full release below the version. It then empties `next.md`. It refuses a version that is not `vX.Y.Z`, a version already tagged `vX.Y.Z` (a `-rc.N` tag is fine), a `next.md` with a wrong or no heading, and uncommitted changes.

Read `vX.Y.Z.md` and edit it if a line is unclear. Then run the commands it prints:

```
git add docs/releases/next.md docs/releases/vX.Y.Z.md
git commit -m "Prepare vX.Y.Z"
git tag -s vX.Y.Z-rc.1 -m vX.Y.Z-rc.1
```

When it changed nothing (a later candidate with an empty `next.md`), there is nothing to commit: tag the current head of `main`.

## 3. Test the candidate

Push `main`, wait until its CI is green, then push the tag. The tag's run stops if the commit's CI has not finished or has failed.

```
git push origin main
gh run watch    # or: gh run list --commit "$(git rev-parse HEAD)"
git push origin vX.Y.Z-rc.1
```

A tag pushed too early is fixed by re-running its `release` run once CI is green (`gh run rerun <id>`).

Commits keep landing on `main` as usual, and their notes go in `next.md`. There is one notes file per version, none per candidate.

To tag another candidate, run `scripts/prepare-release vX.Y.Z` again, commit its output, and tag that commit `vX.Y.Z-rc.2`, and so on. A run for a version whose notes exist adds the lines of `next.md` to the sections of `vX.Y.Z.md`, and refreshes its `## Dependencies` table. An empty `next.md` is fine then.

## 4. Tag the release

Run `scripts/prepare-release vX.Y.Z` once more, commit its output (or, when it changed nothing, use the current head of `main`), and tag that commit. Push `main`, wait until its CI is green, then push the tag.

```
git tag -s vX.Y.Z -m vX.Y.Z
git push origin main
gh run watch    # or: gh run list --commit "$(git rev-parse HEAD)"
git push origin vX.Y.Z
```

The tag is the only version.

## 5. Watch the release

- Watch the `release` workflow of the tag. On success there is a GitHub release for it, marked prerelease for a `-rc.N` tag.
- A failure before publishing: fix the cause and re-run the workflow. A published release never changes: a mistake in it ships as a patch.
- The `website` job sends the release event to the website, only for a published release. If it fails, run the website's own workflow by hand.
- For `vX.Y.0`, the `release-branch` job cuts `release/vX.Y` at the tag and starts the VM workflows on it, so the line's patches have a branch. If it fails: [Cutting a branch](release-flow.md#cutting-a-branch).
- The `reference-update` job opens a pull request into `main` that moves `examples/reference` to the release with its own `autark8s update`. What to do with it: [Release flow](release-flow.md#5-releasing-step-by-step), step 5.
- A release below the highest published full release is not marked Latest on GitHub: the marker stays on the highest.
- Once only: the variable `RELEASE_APP_CLIENT_ID` and the secret `RELEASE_APP_PRIVATE_KEY` of the GitHub App `autark8s-release` must be set on this repo, and the app installed on it with `contents: write` and `pull-requests: write`.

## 6. Cutting a patch

A patch, `vX.Y.Z` with `Z` above 0, is always tagged on its line's branch, `release/vX.Y`, which the release workflow cut when `vX.Y.0` was published. [The release flow](release-flow.md#7-release-branches) says what a patch carries and how a fix reaches the branch.

1. **The cherry-picks are merged** into `release/vX.Y`, each by its pull request, which the backport workflow opens for a `main` pull request labelled `backport/vX.Y` ([Backporting a fix](release-flow.md#8-backporting-a-fix)).
2. **Prepare it on the branch:** sections 2 to 4, with `release/vX.Y` in place of `main`. `scripts/prepare-release` takes the branch's own `next.md`.

   ```sh
   git switch release/vX.Y
   git pull
   scripts/prepare-release vX.Y.Z
   ```

3. **Tag on the branch,** and push the branch and the tag as in sections 3 and 4. The gate counts only the branch's runs: if it names a workflow with no run on the branch, start it there by hand (`gh workflow run <workflow>.yaml --ref release/vX.Y`) and re-run the release once it is green.
4. **Merge the notes into `main`.** Once the release is published, its `notes-to-main` job opens a pull request into `main` from `release-notes/vX.Y.Z` that adds `docs/releases/vX.Y.Z.md`. Before merging it, add a commit to its branch that drops from `main`'s `docs/releases/next.md` the lines the patch carries.

If `notes-to-main` failed, open the pull request by hand, from a checkout with the tag fetched:

```sh
git fetch origin --tags
scripts/notes-to-main vX.Y.Z
```

It makes `release-notes/vX.Y.Z` as the job would. If the job pushed that branch but opened no pull request, it pushes nothing and opens the pull request for it. Re-running the failed job does the same.
