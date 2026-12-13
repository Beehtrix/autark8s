# Contributing

Everyone who takes part in autark8s follows its [Code of Conduct](CODE_OF_CONDUCT.md).

## Setting up

A machine for autark8s itself needs what a project's `repo` role needs ([setting up a workstation](docs/runbooks/set-up-a-workstation.md), steps 3 and 6), from this repo's root, and:

- **podman or Docker,** for the `talos-validate` check, which runs kube-apiserver in a container. The doctor doesn't check for it.
- **The hooks:** entering the repo in a shell with `mise activate` installs the pre-commit and pre-push hooks. A different existing hook is moved to `<hook>.old`.
  - The pre-commit hook refuses a commit whose staged files `mise run format` would change, or that lacks a file it generates from them, such as a playbook's reference page, and writes them.
  - The `format` check fails CI and the pre-push hook on any file `mise run format` would change, so a commit made without the hook doesn't get through.
  - The pre-push hook (`scripts/pre-push`) runs `mise run pre-push` on a copy of the tip of each pushed branch, once. An uncommitted change or an untracked file does not count. One hook runs at a time on a machine: a second waits, and says so.
  - A shared machine that relies on CI turns the pre-push hook off with `git config autark8s.prePush off` (`--global` for a user, `--system` for the machine): the hook then says it was skipped. Run the check that covers the change, push, and read the pull request's checks. `--no-verify` stays off limits.
- **The checks:** `mise run check` runs, in parallel, `autark8s-check` on the platform and on the `forgejo` fixture project, and `jsonschema lint` on the JSON Schemas when one changed. `mise run test` runs the script tests (`bats tests/scripts`). `mise run pre-push` runs both in parallel, and stops both at the first failure. CI runs the same two.

## Branches

`main` and the release branches, `release/vX.Y`, are the long-lived branches ([release branches](docs/contributing/release-flow.md#7-release-branches)). Work happens on a short-lived branch named after the change, a cherry-pick for a release branch included:

```text
<type>/<summary>
```

- **The type** is one of the commit types below.
- **The summary** is a few lowercase words joined by `-`.
- **`renovate/`** is Renovate's prefix: don't use it for your own branches.

For example:

```text
docs/cli-reference
```

## Commits and pull requests

Commit messages and pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/):

```text
<type>(<scope>): <summary>
```

- **The scope is optional.**
- **Types:** `feat`, `fix`, `docs`, `test`, `refactor`, `ci`, `build`, `chore`.
- **A breaking change** has `!` before the colon and a `BREAKING CHANGE:` footer.

For example:

```text
docs(cli): give every command an example
```

The pull request description serves two readers and becomes the body of the squash commit. Its first lines are the commit's point for `git log`. The sections below carry what review needs: runs, results and comparisons. All of it lands in history, so leave out secrets and links to private sessions.

The first lines hold:

- **What changed and why,** in plain text.
- **`Adopter impact:`** says whether an adopter must act or sees different behaviour. A breaking change also has its line in `docs/releases/next.md`.
- **`Proven live:`** says whether a real cluster or host ran the change, or only tests and checks.
- **`Closes #<n>`** names the issue the change finishes.
- **Below them,** `## Checks and runs` lists the commands run and their results, and `## Before and after` holds comparisons, output or screenshots. Delete a section with nothing in it.
- **A backport** is the `backport/vX.Y` label on the pull request ([release flow](docs/contributing/release-flow.md#8-backporting-a-fix)), not a line in the description.

## How work is planned

Each question has one home:

| Question                                                      | Where                                                                     |
| ------------------------------------------------------------- | ------------------------------------------------------------------------- |
| Why: the outcomes autark8s works toward, and each item's aim  | [autark8s.org/vision](https://autark8s.org/vision/)                       |
| How: the design of a piece of work before it is built         | `design/plans/<name>/`, one folder per plan                               |
| What and when: what is planned, in which order, and its state | [the Autark8s Roadmap project](https://github.com/users/a-h-i/projects/2) |

- **A milestone** is an outcome, such as `M2 · Try it on a workstation`, not a version. The vision page says what it means and which items it needs. The GitHub milestone of the same name holds the issues that reach it: closing it marks it shipped on the vision page.
- **An item** on the vision page is an issue. Its sub-issues are the steps, each filed under the milestone it serves.
- **The project's fields:** `Status` moves Idea, Shaping, Ready, In progress, In review, Done. `Initiative` groups the items under the vision page's four initiatives.
- **Shipped** on the vision page comes from the issue: an item has shipped when its issue is closed as completed. Close a dropped one as not planned.
- **A plan's README** links the issue that tracks it.

### Issues

Through the web UI, an issue starts from one of three forms:

- **Report a problem:** something does not work as the docs say.
- **Suggest an improvement:** a run needed something the docs or tools did not have.
- **Propose a roadmap item:** an outcome to work toward. The maintainers settle its milestone and project fields.

Maintainers and agents file with `gh issue create --body-file`, and the forms do not bind them. The body has one of two shapes:

- **A problem** has four sections and states the problem only, not a solution:
  - `What happens today`, with `file:line`
  - `Why it matters`
  - `What must keep holding`
  - `Open questions`
- **A roadmap item** is shaped like [#133](https://github.com/a-h-i/autark8s/issues/133): a sentence for the outcome, then `Why`, `Initiative` and `Design`, then the decisions.

### Area labels

Every issue carries an `area/` label for the part of the repository it touches. A pull request may carry one too.

| Label               | Covers                                        |
| ------------------- | --------------------------------------------- |
| `area/dev-platform` | `dev-platform/`                               |
| `area/cli`          | `cli/` and `autark8s-tools/`                  |
| `area/host`         | The Ansible host collection and host installs |
| `area/cluster`      | `tofu/modules/` and `kubernetes/`             |
| `area/docs`         | `docs/`, `design/` and the website            |
| `area/ci`           | Workflows, checks, hooks and the release flow |

- **One area per issue,** or two when the work spans two parts.
- **A kind label sits beside it:** `bug`, `enhancement` or `security`.
- **The title names no part.** The label does that.
- **The list is closed.** A new area is added here when the repository gains a new top-level part.

## Guides

| Guide                                                                                        | For                                                                |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| [docs/contributing/layout.md](docs/contributing/layout.md)                                   | Where a file goes                                                  |
| [docs/contributing/testing.md](docs/contributing/testing.md)                                 | What is tested, where and when                                     |
| [docs/contributing/test-writing-guide.md](docs/contributing/test-writing-guide.md)           | Writing a test or a check                                          |
| [docs/contributing/documentation-guide.md](docs/contributing/documentation-guide.md)         | Where a documentation page goes, and which pages the website shows |
| [docs/contributing/runbook-writing-guide.md](docs/contributing/runbook-writing-guide.md)     | Writing a runbook, a procedure or a troubleshooting page           |
| [docs/contributing/dashboard-writing-guide.md](docs/contributing/dashboard-writing-guide.md) | Writing a dashboard                                                |
| [docs/contributing/release-flow.md](docs/contributing/release-flow.md)                       | How a tag becomes a release                                        |
| [docs/contributing/cut-a-release.md](docs/contributing/cut-a-release.md)                     | Cutting a release, step by step                                    |
