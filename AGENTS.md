# AGENTS.md

Instructions for coding agents working on autark8s itself. People start at [README.md](README.md).

## What this repo is

The platform that adopters run hosts and clusters with. A project is the adopter's own repository, made by `autark8s init`; `examples/reference/` is one, and `fixture-projects/forgejo/` is the one the checks run on. A project takes the platform by reference, at a release:

- `kubernetes/`: the platform's manifests, published as an OCI artifact; a project's clusters list the parts they take.
- `tofu/modules/`: the OpenTofu modules that create the VMs, which run Talos Linux, and bootstrap each cluster.
- `ansible/ansible_collections/autark8s/host/`: the host collection, which installs the hosts and sets them up to run VMs.
- `autark8s-tools/` and `cli/`: the scripts and the `autark8s` command a project installs through mise.

A change reaches an adopter only through a release they move to. Nothing here runs a cluster.

## Safety rules

- **Root:** never run `sudo`, `su`, `run0` or `pkexec`. Give the person the exact command, then check the result once they have run it.
- **Secrets:** never generate, write, decrypt, print or read the value of a secret, from a `*.sops.yaml`, a cluster or disk (`~/.ssh/`). The fixture and example projects' secret files are encrypted like an adopter's: create one with `autark8s-secret-skeleton`, never with an editor. Never run `ansible-inventory --list`: the inventory decrypts each host's secrets into it.
- **Clusters and hosts:** if a task reaches a real cluster or host, the rules of a project's `AGENTS.md` apply (`cli/internal/project/starter/AGENTS.md`): reading is fine; any change needs the person's explicit OK.
- **Never remove a `prevent_destroy`** to get an apply through. Never force-push `main`.
- **Commit and push:**
  - On `main`: only when asked.
  - On any other branch: commit, push and open a pull request, each when you judge it is time.

## Where to look

Follow the document for the task. It is scoped to the task and holds the rules that apply to it.

| You are about to                                                       | Follow                                                                                                                                                                                                                                                   |
| ---------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Change a runbook, a procedure or a troubleshooting page                | [docs/contributing/runbook-writing-guide.md](docs/contributing/runbook-writing-guide.md)                                                                                                                                                                 |
| Add, move or rename a documentation page                               | [docs/contributing/documentation-guide.md](docs/contributing/documentation-guide.md)                                                                                                                                                                     |
| Write a dashboard                                                      | [docs/contributing/dashboard-writing-guide.md](docs/contributing/dashboard-writing-guide.md)                                                                                                                                                             |
| Write a test                                                           | [docs/contributing/test-writing-guide.md](docs/contributing/test-writing-guide.md)                                                                                                                                                                       |
| Prepare or tag a release                                               | [docs/contributing/release-flow.md](docs/contributing/release-flow.md)                                                                                                                                                                                   |
| Add or change a check                                                  | [docs/contributing/test-writing-guide.md](docs/contributing/test-writing-guide.md#4-writing-a-check), `autark8s-check` (its header), and a neighbour in `scripts/check.d/` or `autark8s-tools/lib/check.d/` with its tests in `tests/scripts/check.bats` |
| Plan work, or pick up an issue                                         | [CONTRIBUTING.md](CONTRIBUTING.md#how-work-is-planned)                                                                                                                                                                                                   |
| Change what an adopter does: a runbook's steps, a component, a setting | the runbook in [docs/runbooks/](docs/runbooks/README.md) or the page in [docs/capabilities/](docs/capabilities/), and the reference project in `examples/reference/`                                                                                     |

Two pages apply to almost any change:

- **Where a file goes:** [docs/contributing/layout.md](docs/contributing/layout.md).
- **Labels:** a new `autark8s.org/` key gets its row in [design/labelling-convention.md](design/labelling-convention.md) in the same change.

[design/README.md](design/README.md) is the reference for how a part works and why. Read the page it lists when no document covers the task, or when the change is to the design itself.

A script's header says what it does and how to call it. Read the header, not the whole script.

## How to work

- **Look at precedent first.** Before adding an option to a shared module, a component or a script, read how the platform already does the same thing. Most needs are already met.
- **Settle what is hard to reverse before building:** a name an adopter's files will carry (a setting, a component, a label, a file path). Offer two or three options with what each costs, and ask.
- **Checks:**
  - While working, run the one that covers the change: `autark8s-check --root . --checks scripts/check.d --only <name>` for the platform's own files, `AUTARK8S_PLATFORM=$PWD/kubernetes autark8s-check --root fixture-projects/forgejo --only <name>` for a project's, on the fixture, or `bats tests/scripts/<file>.bats`.
  - The pre-push hook runs every check and test on the tip of each pushed branch, one hook at a time on a machine. Don't run the full set by hand before each commit.
  - The pre-commit hook refuses a commit whose staged files `mise run format` would change. It formats them in place: stage them and commit again.
  - Don't skip a hook with `--no-verify`. If it fails, fix the cause.
  - A shared machine that relies on CI turns the pre-push hook off with `git config --global autark8s.prePush off`: there, run the check that covers the change, push, and read the pull request's checks.
  - A test or a check covers the platform's own machinery, on fixtures. None asserts what one cluster or app was configured to do.
- **Commit messages and pull request titles:** follow [CONTRIBUTING.md](CONTRIBUTING.md#commits-and-pull-requests).
- **Breaking changes:** say when a change makes an adopter act to take the release, or makes their project, hosts or clusters behave differently after it, and what they must do.
- **Release notes:** `docs/releases/next.md` is for what an adopter needs to know, not a history of changes: git holds that. Add a line only for a breaking change as above. Tests, CI, refactors, diagnostics and fixes to something never released get none ([docs/contributing/release-flow.md](docs/contributing/release-flow.md#2-the-notes-and-scriptsprepare-release)).
- **Nothing here proves a change live.** The checks and tests are static. Say so when a change needs a run on a real cluster or host to be trusted.
- **Watch a VM run.** When a VM install, boot or test runs in the background, also start a watcher that wakes you within 5 minutes to check the VM's state: its console, address and disk writes. Don't wait only for the run to exit.
- **Stop a process by its PID.** Find it with an exact match (`pgrep -x <name>`, or the PID the starting tool gave), check what it is, then `kill <pid>`. Never `pkill -f <pattern>`: the pattern also matches the shell running the command, and kills it.
- **Keep your context small.** Search for the line you need instead of reading a long file. Send a large read, such as an upstream chart or source tree, to a subagent with a narrow question.
- **Reports:**
  - The first line says what state the work is in: uncommitted, committed, or pushed.
  - On a rename, list every name derived from it and confirm them in one question.
  - End with at most one explicit question.
- **Writing:** plain English, short sentences, bullets. A tracked file describes the repo as it is, for its reader: no history, no plans.
- **Code blocks:** name the language on every fenced block in `docs/` and `design/` (` ```yaml `, ` ```sh `, ` ```hcl `). The website highlights a block by it, and shows an unnamed one as plain text.
