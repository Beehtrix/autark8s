# Secrets: SOPS and age

A project keeps its secrets in its own repository, encrypted. Each file's path decides who can decrypt it. [design/secrets.md](../../design/secrets.md) says why, and which file holds what.

## age keys

age is a small encryption tool. An age key has two halves:

- **The private key,** which decrypts. Keep it private and backed up.
- **The public key, or recipient,** which starts with `age1`. Anything encrypted to it, the private key opens.

A project has two kinds:

- **Each admin's,** at `~/.config/sops/age/keys.txt`. An admin can decrypt every file.
- **Each cluster's,** made by `autark8s cluster add`. It decrypts that cluster's Kubernetes secrets and nothing else. Its private half is in the repo, encrypted to the admins, and the bootstrap gives it to the cluster's Flux.

## SOPS and `.sops.yaml`

SOPS encrypts a file's values to a list of recipients, and leaves its keys readable.

- **`.sops.yaml`** holds the rules: which recipients a file is encrypted to, by its path. A cluster's Kubernetes secrets go to the admins and that cluster; `talos/`, `tofu/`, `ansible/` and `accounts/` to the admins only. A path no rule matches can't be encrypted.
- **The CLI writes it** from `autark8s.yaml`, when `autark8s admin` or `autark8s cluster` adds a key. Never edit it by hand.
- **A new recipient** doesn't open the files already encrypted: [adding an admin](../procedures/add-an-admin.md) re-encrypts them with `sops updatekeys`.
- **A removed recipient** may still know every value it could read. `autark8s admin remove` re-encrypts every file without it and with a new data key (`sops rotate`), so it can't read what is written later; change each value it could read where the value comes from.
- **A new secret** is made with `autark8s-secret-skeleton`, which writes the file encrypted with empty values. Fill it in with `sops edit`, never in an editor.

## Plain text only in memory

The tools that decrypt a secret to a file write it only under `$XDG_RUNTIME_DIR/autark8s/`, and refuse unless that folder is in memory: a tmpfs on Linux, a RAM disk from `autark8s-ramdisk` on macOS. A decrypted secret is then never written to a disk.

## Steps marked (person)

A runbook marks with **(person)** a step that creates or handles a secret, or changes an outside account. A person runs it, with their own key; a coding agent working in the project leaves it to them.

## Where to go next

- [design/secrets.md](../../design/secrets.md): the rules, where each secret lives, and what can't be recovered.
- [Setting up a workstation](../runbooks/set-up-a-workstation.md): your age key, and the folder in memory.
