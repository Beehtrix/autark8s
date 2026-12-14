# Test writing guide

How to write a test or a check in this repo. [docs/contributing/testing.md](testing.md) says what is tested, where and when, and what the tests can't show.

## 1. Rules for every test

- **Write the test first, and watch it fail.** A test that never failed may not test anything.
- **Assert the reason.** A test that expects failure also requires the message, or the rule that should fire. Otherwise it passes when the tool can't run at all. The `gitleaks` test requires the rule name `private-key` in the output.
- **Break the code, or a copy of it,** and see the test fail, then restore it. Each failing fixture must trip its own precondition, not just any one.
- **Test what no other test covers.** A test exists to cover a behaviour, not to raise a count of tests or assertions. Testing a path again gives the illusion of safety and slows every run and every change for no benefit. So does asserting a path, an output line or a file's content that nothing depends on. Test each behaviour once, at the lowest layer that shows it. Code that composes other code is tested for the composition: `project.Init` for writing every file that `project.Generate` writes, and `Generate` for how it writes each one.
- **Test behaviour.** No test asserts who imports what, and none greps or parses the source to check how it is written. A test runs the code and judges what it does.
- **No test has a metric as its subject,** neither a definition nor a value. The code around a recording call keeps its normal tests, and the `alert-rules` check holds the alert rules.
- **No test only proves that a cascade or a key works** in a store we don't implement. A test of our behaviour around one is fine.
- **A test covers the platform's own machinery,** in the general case. None asserts what one cluster or app was configured to do, such as a cluster's default StorageClass. A test may copy real topology files into its fixture to test generic behaviour.

## 2. Script tests

- **Tests run in parallel** (`bats --jobs`, through rush, in the `test` task of [mise.toml](../../mise.toml)). A test shares nothing with another: its files go in its own `$BATS_TEST_TMPDIR` or a `mktemp` folder, never a fixed path.
- **Tests never touch real state.**
  - A test builds a fixture tree in `$BATS_TEST_TMPDIR`. A check runs against it with `autark8s-check --root <dir> --only <name>`.
  - Stubs for the tools the code calls (`ssh`, `nmcli`, `kubectl`, `helm`, `sops`, `curl` for the Robot API) go first on `PATH` and record their arguments to a file. The test then asserts what was asked for.
  - A test that needs the runtime folder uses a fresh tmpfs folder, `mktemp -d /dev/shm/autark8s-test.XXXXXX`, and skips when `/dev/shm` isn't tmpfs.
  - A git hook exports `GIT_DIR` and its kin for the real repo. The tests of `autark8s-check` and `scripts/pre-push` unset them, so tools that find files through git read the fixture.
  - Never run a network tool such as `nmcli`, `ip` or `sysctl` for real in a test: the workstation's network is real. `nmcli --offline`, and `nft -c` in a private namespace (`unshare -rn`), change nothing.
- **A stub prints what the real tool prints, where it prints it,** and fails the way the real tool fails. A stub more forgiving than the tool hides the fault the test exists for. Take a fixture from a real run when one exists.
- **A test that needs a tool, or a capability of the machine, skips and says why:** `skip "xorriso is not installed"`, `skip "/dev/shm is not tmpfs"`. It never fails for a missing one, so a workstation runs more tests than CI does.
- **A secret a test must hide is a sentinel.** The test plants a known value and asserts it appears in no output, log or file. Secrets in fixtures are throwaway, made by the test.
- **Never put a `! cmd` line in the middle of a test.** bats runs a test with `set -e`, and bash never stops on a negated command, so the line asserts nothing unless it is the test's last. Write `if cmd; then echo "why it failed"; return 1; fi`.
- **A time limit in a test leaves room for a busy runner.** Every test file runs at once, so a step that takes a second alone can take several. Only a test of the limit itself sets a short one.
- **No test runs every check on the real repo.** `mise run pre-push` runs `autark8s-check` on it beside the tests, so a new check can't land while the repo fails it.

### Roles and scripts that change a machine

These are tested on rendered scenarios and stubs, on this machine. None reaches a host, and none changes the workstation's network.

- **The storage role's planner** is a pure filter: the raw command output and the host file in, refusals and an ordered action list out. Its rules are unit-tested ([§6](#6-python-unit-tests)).
  - Every plan in the unit tests passes an invariant that works out what must not be touched from the raw outputs alone, never by asking the planner.
  - [storage-plan.bats](../../tests/scripts/storage-plan.bats) checks what the unit tests can't: the role's observation keys and wrapper, and a real capture of a host.
  - A destructive planner is tested with bad observations, not only bad declarations: a command that prints nothing, fails, is missing or isn't in its format must be a refusal. An empty answer read as "nothing there" is how an intact array gets destroyed.
- **The network role's filters are unit-tested** ([§6](#6-python-unit-tests)); its tasks are tested in three parts: the preflight's wiring ([network-preflight.bats](../../tests/scripts/network-preflight.bats)) and the keyfiles ([network-render.bats](../../tests/scripts/network-render.bats)) run on probe outputs rendered by [fixtures/network/render.py](../../tests/scripts/fixtures/network/render.py). The activation ([network-activate.bats](../../tests/scripts/network-activate.bats)) runs against stub `nmcli`, `busctl` and `ip` that answer from a "before" scenario until the first change and from an "after" one, and records every call. The test asserts the order of the calls.
- **The install playbook is tested in three parts:**
  - the guard's rules are unit-tested ([§6](#6-python-unit-tests)); [install-guard.bats](../../tests/scripts/install-guard.bats) runs its probes on this machine;
  - the whole playbook ([install-play.bats](../../tests/scripts/install-play.bats)) runs in a fixture repo whose hosts have TEST-NET addresses (RFC 5737), with a stub `ssh` that plays the server, the installer and the installed system, and asserts that a sentinel passphrase is in no output or file;
  - the kickstart's scripts ([install-kickstart.bats](../../tests/scripts/install-kickstart.bats)) run with stubs of the tools that change drives and boot entries, and a test reads which calls were made, in order.
- **A test of a guard checks which tasks ran,** not only the exit code. A run that stops early can exit 0 having run nothing.

### The host VM test

[tests/host-vm/run](../../tests/host-vm/run) runs the `host` playbook for real, against a QEMU VM it starts and throws away. Its header lists the options.

- **It needs** KVM (`/dev/kvm` usable by you), `qemu-system-x86_64` with UEFI firmware (OVMF) and `qemu-img`, the usual `curl`, `cpio`, `ssh`, `setsid`, `setpriv`, `make` and `python3`, `podman` or `docker`, and no root. The first run installs AlmaLinux with the `install` playbook ([tests/host-vm/image](../../tests/host-vm/image)), which takes about ten minutes and 3 GB under `.cache/host-vm/`; later runs boot a copy of that image, until the install role, the fixture, a host's packages or AlmaLinux's release changes.
- **`mise run host-vm`** is `tests/host-vm/run fresh`: the playbook on a host that was just installed, then again, expecting no change; then a reboot, and the checks again. It takes about eight minutes.
- **`tests/host-vm/run fresh --base <commit>`** is the same on a VM that commit's install playbook installed and nothing has set up: a host installed before an update of the repo and set up after it. It runs nothing when that commit installs the same host as the working tree.
- **`tests/host-vm/run upgrade --base <commit> --no-change`** starts from a VM that commit's install playbook installed, sets it up from that commit's tree, then runs the working tree against it and fails if a task changes; it reboots and checks again too. A commit whose install can't run in a VM gets the working tree's image. Use it for a change that must not alter a host, such as a refactoring of a role. Without `--no-change` it prints the tasks that changed.
- **The machine is one host file,** [tests/host-vm/fixture/topology/hosts/vm-1.yaml](../../tests/host-vm/fixture/topology/hosts/vm-1.yaml), with two clusters and a vSwitch beside it, and a second host file, `vm-2.yaml`, that no VM runs: its address belongs to a stand-in for its API proxy. The test copies the repo, puts the fixture in place of the topology's hosts, clusters and vSwitches, the admins' keys and the SOPS files, and runs that copy's `autark8s host` commands, built from its `cli/`.
- **The host's packages are the tree's own.** A run builds `autark8s-host` and the policy's packages from the tree whose playbook it runs (`make -C selinux rpm`), signs them with a key it makes for itself, and serves them to the VM ([tests/host-vm/repo.sh](../../tests/host-vm/repo.sh)). So a change to the package list is tested with that list, before anything is published. In an upgrade run, a base commit from before `autark8s-host` takes its packages from where that commit says.
- **What the playbook must leave** is in [tests/host-vm/verify](../../tests/host-vm/verify), one line per expectation. A role that sets up something new gets its line there, and the fixture gets what the role needs to do it.
- **`--keep`** leaves the VM running after the run and prints how to reach and stop it. A failed run keeps Ansible's logs and the console log under `.cache/host-vm/run/`.
- **When it finds a fault in a role,** fix the role. Don't teach the test to accept a task that changes on the second run.

### The install VM test

[tests/host-vm/install](../../tests/host-vm/install) runs the `install` playbook for real, against QEMU VMs it starts and throws away. Its header lists what each run does.

- **`mise run install-vm`** installs five variants one after the other: `uefi`, `uefi-mirror`, `bios`, `bios-mirror` and `running`. Name one or more to run only those. A variant takes about eight minutes, and `uefi-mirror` and `running` more, since they install twice. `uefi` is the machine the host VM test's image is made from.
- **It needs** what the host VM test needs. `uefi-mirror` first installs from a Debian system that [tests/host-vm/standin-debian](../../tests/host-vm/standin-debian) builds in a container.
- **The host's packages are the tree's own,** as in the host VM test.
- **A variant's machine** is its host file in [tests/host-vm/fixture/variants/](../../tests/host-vm/fixture/variants/), which takes the place of `vm-1.yaml`, and its firmware and drives in [tests/host-vm/vm.sh](../../tests/host-vm/vm.sh).
- **What the install must leave** is in [tests/host-vm/check-install](../../tests/host-vm/check-install), one line per expectation, for either firmware and for one drive or a mirror. A change to what the kickstart makes gets its line there.
- **`running`** is the `uefi` machine installed over while it runs: the host playbook sets it up, a VM starts on it, the dry run must show the running VM as a warning, and the install with `--apply` must install it from its own disk.
- **After the check** the dry run of `autark8s host configure` must accept the host, configure runs, and the host reboots. On `bios-mirror`, `autark8s-prove-mirror` must pass too.
- **A failed run** keeps the playbooks' logs and the console log under `.cache/host-vm/install/`.

### BSD tools and bash 5

- **Scripts and tests run with bash 5 or later, on GNU tools and on BSD tools.** [autark8s-tools/lib/lib.sh](../../autark8s-tools/lib/lib.sh) refuses an older bash and says how to install one. Write one form of each command that works with both sets of tools, not a branch on the operating system:
  - bash features are fine: `declare -A`, `mapfile`, `${x,,}`;
  - no `sed -i`: write to a temp file and copy it back. `paste -sd, -`, with the `-`. `base64 --decode`, not `-d`;
  - `stat -c %a` exists only in GNU: a test tries it first and falls back to `stat -f %Lp`;
  - `wc -l` pads its count with spaces on macOS: use it in `$((...))`, never in a string;
  - `/var` is a symlink to `/private/var` on macOS, so a test that compares paths builds its fixture from `$(cd "$BATS_TEST_TMPDIR" && pwd -P)`.
- **`rg` and `fd` aren't in the shipped tools.** The root `mise.toml` pins them for contributors, but adopters don't have them, so code under `autark8s-tools/` can't use them. By default both skip hidden files and what `.gitignore`, `.ignore` and the user's global gitignore exclude:
  - `rg --hidden` and `fd --hidden` (`-H`) include hidden files;
  - `rg --no-ignore --hidden` (`-uu`) and `fd --no-ignore --hidden` (`-u`) include ignored files too, such as `ansible/collections/` and `.cache/`;
  - the files git would commit still come from `git ls-files`, since both tools also read ignore files git doesn't.
- **Code that runs on a host stays Linux:** the probes `autark8s-robot` sends over SSH, the Ansible roles, the rescue system's commands. A test that runs such code on this machine skips unless it has Linux and the GNU tools: `load linux-only`, then `linux_only "<why>"` ([tests/scripts/linux-only.bash](../../tests/scripts/linux-only.bash)).
- **The macOS RAM disk is tested with stubs** of `uname`, `df`, `hdiutil` and `diskutil` from [macos-stubs.bash](../../tests/scripts/macos-stubs.bash), so those tests run on Linux too.
- **The BSD job isn't macOS.** It can't see macOS-only behaviour such as the `/var` symlink, `hdiutil` and `diskutil`. A change in those areas still needs a run on a Mac. The job skips `talos-validate`, which needs podman or Docker.

### Bash pitfalls

- `cmd | grep -q` under `pipefail` fails when `grep` exits early and `cmd` gets SIGPIPE. Read the output into a variable first.
- An EXIT trap can't see a `local` variable once the function has returned. Make the variable global.
- mise shims pick a tool version by the current folder, so a script run from a fixture loses the repo's pins. `autark8s-tools/lib/lib.sh` loads the repo's `mise env` first, and a test that moves `HOME` does the same.

## 3. OpenTofu module tests

- **The providers are mocked,** so a module test pins the shape of what a module builds, not what a provider does with it. Only a real apply shows the second.
- **A fact found by a real apply goes back into the module test:** an assertion with a comment saying why, and a mock default for any computed attribute the module uses.
- **An empty plan after an apply is a requirement.** After every real apply, `plan -detailed-exitcode` must exit 0, and again after a VM restart.
- **A precondition's `error_message` is evaluated even when its condition holds.** Guard every value it reads, as the condition does, or a null value fails every plan.
- **A test-only root is allowed** when a check needs a module's output without a provider: `tofu/tests/network` and `tofu/tests/render`.

## 4. Writing a check

| Rule                                                                                                                                                                                   | Enforced by                                                                                                     |
| -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| A check is one file, `<name>.sh`, that defines `check_<name>`: in `autark8s-tools/lib/check.d/` when it checks a project's files, in `scripts/check.d/` when it checks this repo's own | The runner, [autark8s-check](../../autark8s-tools/bin/autark8s-check), which sources every file in both folders |
| A check writes only to its own `mktemp` folder, or to a download cache under `.cache/`, and depends on no other check having run                                                       | Review; the checks run in parallel                                                                              |
| A check's `mktemp` folders go when the run ends, also when it is stopped by INT, TERM or HUP                                                                                           | The runner, which points `TMPDIR` into its own folder and removes it                                            |
| A check prints each offending path and returns non-zero to fail                                                                                                                        | Review                                                                                                          |
| A check has a passing fixture and a failing one that asserts the message                                                                                                               | Review, in [tests/scripts/check.bats](../../tests/scripts/check.bats)                                           |

- **A check lists files with `check_files`,** which returns what git would commit: tracked files, plus untracked ones that aren't ignored.
- **A new check is trusted only after it has failed on a case that must fail.** A query that prints nothing makes a check pass on everything.

## 5. Adding a test with a change

- **A change that adds a check** adds its file in one of the two folders and its two fixtures in `tests/scripts/check.bats` ([§4](#4-writing-a-check)).
- **A change to a script** adds or extends a test in `tests/scripts/<script>.bats`, and runs `mise run check-bsd` when the script's behaviour could differ on BSD tools.
- **A change to a module** adds an assertion to the module's `tests/*.tftest.hcl`.
- **A change to a filter plugin** of the host collection adds or extends its unit test in `tests/unit/plugins/filter/test_<plugin>.py` ([§6](#6-python-unit-tests)).
- **A change that adds a test layer or a kind of check** updates the layers and what a change must pass in [docs/contributing/testing.md](testing.md).

## 6. Python unit tests

The host collection's filter plugins decide what the roles do, so each has unit tests in `ansible/ansible_collections/autark8s/host/tests/unit/plugins/filter/`, run by `mise run test-python`.

- **A test gives the function the values it needs,** built in the test from small helpers, not a rendered fixture. Values given directly reach the paths a fixture never does: each refusal, each branch of a plan.
- **One behaviour per test, named for it.** Cases of one behaviour are a `pytest.mark.parametrize` table with `ids`.
- **A test asserts the whole result it is about,** such as the full list of problems or steps, so an extra or a missing item fails it.
- **The coverage report finds untested paths.** It is not a target: a line is covered by a test of what it does, not by a call made to reach it.
- **The script tests keep only what the units can't show:** the role's tasks around a filter, the order of calls to stubbed tools, the playbook's wiring.
