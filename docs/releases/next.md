## Breaking

- Some `autark8s` commands have new names, and the old ones are gone. `autark8s update` changes the old command names where your project's own starter files use them: the two admin key check tasks in `mise.toml` and two comments in `autark8s.yaml`. Rename them yourself anywhere else you call `autark8s`, such as scripts, CI and runbooks.

  | Before                                        | Now                                                                           |
  | --------------------------------------------- | ----------------------------------------------------------------------------- |
  | `autark8s add host <name> …`                  | `autark8s host add <name> …`                                                  |
  | `autark8s add vswitch <name> …`               | `autark8s vswitch add <name> …`                                               |
  | `autark8s admin add:ssh <name> <key>`         | `autark8s admin add <name> --ssh <key>`                                       |
  | `autark8s admin add:age <name> <recipient>`   | `autark8s admin add <name> --age <recipient>`                                 |
  | `autark8s admin check:ssh`, `admin check:age` | `autark8s admin check --ssh`, `admin check --age` (`admin check` checks both) |

- `autark8s cluster add` makes a whole cluster in one run, and the commands and scripts it replaces are gone. Change anything of yours that calls them, such as scripts and CI. `add cluster:kubernetes` listed TopoLVM for a cluster with a data disk; `cluster add` doesn't, so add it with `autark8s add component <cluster> infra:topolvm`.

  | Before                                                                                                             | Now                                                                                    |
  | ------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------- |
  | `autark8s add cluster:topology`, `add cluster:talos`, `add cluster:tofu`, `add cluster:kubernetes`                 | `autark8s cluster add <name> …`, which writes all four parts                           |
  | `autark8s-cluster-key-init`, `autark8s-talos-secrets-init`, `autark8s-tofu-state-init`, `autark8s-deploy-key-init` | `autark8s cluster add`, which makes the keys and secrets they made                     |
  | `autark8s cluster add:age <cluster> <recipient>`                                                                   | `autark8s cluster add` sets the new cluster's key; nothing else does                   |
  | `autark8s state set --bucket … --endpoint … --region …`                                                            | `autark8s cluster add … --state-s3-bucket … --state-s3-endpoint … --state-s3-region …` |
  | `add cluster:tofu --state-bucket`, `--state-endpoint`, `--state-region`                                            | `cluster add --state-s3-bucket`, `--state-s3-endpoint`, `--state-s3-region`            |

- The state bucket in `autark8s.yaml` moves from `state` to `state.default.s3`, with the same `bucket`, `endpoint` and `region`. `autark8s update` moves it. Until a project is updated, every `autark8s` command that reads `autark8s.yaml` stops and says to run `autark8s update`.
- `autark8s admin add --age`, `admin remove` and `sops render` re-encrypt every secret to the new recipients themselves, with your age key, instead of printing the `sops updatekeys` command; `admin remove` also gives each file a new data key (`sops rotate`). A file you can't decrypt is named, with the command to run as an admin who can, and the command exits 1.
- `autark8s generate --yes` (`-y`) is now `autark8s generate --apply`. `autark8s update` takes `--apply` too; `--yes` still works there.
- The host scripts are now `autark8s host` commands, and the scripts are gone. `autark8s update` changes the comment in your `mise.toml` that names `autark8s-ansible`; rename the rest yourself in scripts, CI and runbooks. Each command shows its dry run, then asks in a terminal before it changes anything; `--apply` makes the change without asking.

  | Before                                       | Now                                    |
  | -------------------------------------------- | -------------------------------------- |
  | `autark8s-ansible install <host>… [--apply]` | `autark8s host install <host>…`        |
  | `autark8s-ansible host <host>… [--apply]`    | `autark8s host configure <host>…`      |
  | `autark8s-ansible storage <host>… [--apply]` | `autark8s host configure <host>…`      |
  | `autark8s-ansible update <host>… [--apply]`  | `autark8s host update <host>…`         |
  | `autark8s-ansible reboot <host>… [--apply]`  | `autark8s host reboot <host>…`         |
  | `autark8s-unlock <host>… [-- <ssh options>]` | `autark8s host unlock <host>…`         |
  | `autark8s-host-luks-init`                    | `autark8s host add` and `host install` |

- The `storage` playbook is gone: `host configure` shows the storage plan first in its dry run, with every action that would erase data under `erases`. A script that runs `autark8s.host.storage` with `ansible-playbook` runs `autark8s.host.host` instead.
- `autark8s host install --apply`, or a yes after its dry run, installs over a server's running VMs: there is no `--yes` any more. Run bare, the install playbook still halts for them unless `autark8s_yes` is set.
- `autark8s host add` now writes the host's LUKS passphrase too, encrypted to the admins' age keys, and fails without one: add an age key first with `autark8s admin add <name> --age <key>`.
