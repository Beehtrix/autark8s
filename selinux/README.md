# The autark8s SELinux policy

The SELinux policy for the collectors autark8s runs on a host, in refpolicy's language, built with each distribution's `selinux-policy-devel`. For maintainers; nothing here runs on a host. The design is [design/security/host-selinux.md](../design/security/host-selinux.md).

## What is here

| File                         | What it holds                                                                                                                                                                                                                                                                            |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `autark8s.te`, `autark8s.if` | The base module: the `autark8s_collector` attribute, what every collector does, and the template that makes a collector's domain and types                                                                                                                                               |
| `<module>.te`, `.if`, `.fc`  | A collector's module, which calls `autark8s_collector_template`                                                                                                                                                                                                                          |
| `<module>_port.cil`          | A collector's metrics port label, a module in CIL: a refpolicy module can't label a port                                                                                                                                                                                                 |
| `autark8s-selinux.spec`      | The packages: `autark8s-selinux` with the base module, and `autark8s-selinux-<collector>` with each collector's modules                                                                                                                                                                  |
| `<module>.checks`            | The permissions the module's job needs, which `make check` requires the policy to grant, and those it must never have                                                                                                                                                                    |
| `delta`                      | What this checkout changes in the policy against a git ref                                                                                                                                                                                                                               |
| `test-rpm`                   | Installs, upgrades and erases the packages as root in the image, with smartmontools from the image's repositories, and checks the modules, port labels and file labels after each step. SELinux is off in a container, so no file is relabelled: a host shows that                       |
| `publish`                    | Publishes, signed, each package `make rpm` built that `rpm.autark8s.org` doesn't have yet, and the signing key and each distribution's `autark8s.repo` for adding the repo by hand; CI runs it on `main`                                                                                 |
| `sign-repo`                  | Signs packages and a repo's `repomd.xml` in the image, with the signing subkey from `RPM_SIGNING_KEY`                                                                                                                                                                                    |
| `verify-repo`                | Checks, in the image, that rpm and dnf accept a signed repo tree and its key, as a host does; `publish` runs it before pushing the tree                                                                                                                                                  |
| `check-rules`                | Checks that a compiled policy grants each permission a `.checks` file lists, unconditionally, and none it refuses, with `sesearch`                                                                                                                                                       |
| `Makefile`                   | Builds, diffs and checks, in the distribution's build-tools image; `make rpm` also builds each `packaging/*.spec` (`autark8s-host` and the exporters, which download upstream's release), and `publish` publishes them with the policy's packages, each to its architecture's repository |

`autark8s-selinux-smartctl-exporter` labels smartctl `autark8s_smartctl_exec_t` with a local file context (`semanage fcontext`), over the distribution's `fsadm_exec_t`, and requires `smartmontools` at `%post` so smartctl is there to label. A confined domain the distribution's policy lets run disk tools, such as a monitoring agent's SMART plugin, an snmpd extension or a confined admin user, can't run smartctl.

## Build, diff and check

Run from this folder. Each target runs in `images/<DIST>-build-tools`, against the release that image pins, and writes to `build/<dist><release>/`. `DIST` is `alma`, the default, or `fedora`.

```sh
make DIST=alma          # each module's .pp
make diff DIST=alma     # sediff.txt: the release's policy with the modules, against it as shipped
make check DIST=alma    # the policy with the modules grants what each .checks file lists
make rpm DIST=alma      # the packages from autark8s-selinux.spec and packaging/*.spec, linted with rpmlint
make test-rpm DIST=alma # install, upgrade and erase the policy's packages in the image, checking the policy store
make clean
```

`delta REF [DIST]`, from the repository's root, writes what this checkout changes in the policy against a git ref, such as `main`: `sediff` of the policy with REF's modules against it with this checkout's, into `build/delta-<dist>.txt`. CI keeps both reports as artifacts of the `selinux` workflow.

`make diff` and `make check` load the modules into copies of the release's policy store in `build/`, never into the running system's.

## Native tools

Building always runs in the image, against the release's headers. To inspect what it built, `sesearch`, `seinfo`, `sediff`, `sedta` and `seinfoflow` read a compiled policy file, such as `build/alma10.3/with/policy.35`, from anywhere. On Fedora:

```sh
sudo dnf install make selinux-policy-devel setools-console setools-console-analyses libselinux-utils policycoreutils-python-utils rpm-build rpmlint
```

On AlmaLinux, the same after `sudo dnf install epel-release`, which carries `rpmlint`. On another system, use the image: `images/alma-build-tools/run`.
