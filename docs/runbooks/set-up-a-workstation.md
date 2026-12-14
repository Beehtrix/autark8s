# Setting up a workstation

- **The goal:** a person can work on the project's repository from their machine, with the access their role needs.
- **Triggered by:** a new person, or a new machine.

The project is already your team's own, made as [the quickstart](../quickstart.md) says. The first admin made their age key there, and takes steps 2, 3 and 5 from here; the whole page is for everyone after.

What you set up depends on your role. `autark8s-doctor <role>` checks a machine for one, and each role includes the ones before it:

| Role                | For                                                                                        | Steps                                                                                                                                                                                            |
| ------------------- | ------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `repo`, the default | Editing the project, and running `autark8s-check`                                          | 1, 3 and 6. Step 7 too, to read a cluster through your identity provider                                                                                                                         |
| `admin`             | Also decrypting secrets, and running OpenTofu and the credential scripts against a cluster | All, and `ssh-keygen` (`openssh-client` on Debian and Ubuntu; Fedora and macOS have it). Step 5 needs action on macOS only: the scripts keep credentials in memory, which needs a RAM disk there |

The `repo` role works on Linux and on macOS, with Homebrew's bash: the scripts need bash 5 or later, and work with macOS's own tools. The `admin` role works on both too: on macOS, with a RAM disk.

Run every command from the project's root.

## 1. The project

Ask an admin for access to your team's project repository, and clone it.

## 2. The root step (admin)

OpenTofu builds the VMs' config ISOs with `xorriso`.

<!-- tabs -->

**Linux**

You run this yourself, because the scripts never call `sudo`:

```sh
sudo dnf install -y xorriso
```

**macOS**

Homebrew's needs no root:

```sh
brew install xorriso
```

<!-- /tabs -->

## 3. The tools

The scripts need bash 5 or later.

<!-- tabs -->

**Linux**

A current distribution's bash is 5 or later; `bash --version` says.

**macOS**

Install bash 5 with [Homebrew](https://brew.sh); macOS's own `/bin/bash` is 3.2, and the scripts refuse it. Homebrew's shell setup (`brew shellenv`) puts it first on `PATH`:

```sh
brew install bash
```

<!-- /tabs -->

Install [mise](https://mise.jdx.dev/installing-mise.html). It installs per user, without root. Then:

```sh
mise trust
mise install --locked
```

`--locked` installs only what `mise.lock` records, and checks each download against its checksum. [Quickstart](../quickstart.md#1-start-a-project) says what else the pinned tools give you.

An admin who runs the host playbooks also installs the Ansible collections they use, pinned in `ansible/requirements.yml`:

```sh
mise run ansible-deps
```

## 4. Your age key (admin, person)

1. Create the key:

   ```sh
   mkdir -p ~/.config/sops/age
   age-keygen -o ~/.config/sops/age/keys.txt
   ```

2. Send its public key, and your SSH public key, to an admin.
3. The admin adds them as [adding an admin](../procedures/add-an-admin.md) says: both keys under `admins` in `autark8s.yaml` with `autark8s admin add`, which rewrites `.sops.yaml` and re-encrypts every secrets file to the new list.

## 5. A folder in memory (admin)

The scripts keep decrypted files under `$XDG_RUNTIME_DIR/autark8s/<cluster>/`, and refuse unless that folder is in memory.

<!-- tabs -->

**Linux**

Nothing to do. `/run/user/<uid>` is a tmpfs of your own, which systemd removes when your last session ends. Nothing reaches the disk as long as swap is in memory or encrypted: Fedora's default zram swap is in memory.

**macOS**

macOS has no tmpfs, so make a RAM disk, without root:

```sh
autark8s-ramdisk
export XDG_RUNTIME_DIR=/Volumes/autark8s-runtime
```

- Put the `export` in your shell's profile.
- The disk lasts until a reboot, not until you log out: run `autark8s-ramdisk` again after each reboot.
- Remove it, with everything on it, when you're done: `diskutil eject /Volumes/autark8s-runtime`.
- Its pages can reach swap, which macOS always encrypts on disk.

<!-- /tabs -->

## 6. The check

```sh
autark8s-doctor
autark8s-doctor admin
```

On macOS, make the RAM disk (step 5) before `autark8s-doctor admin`. Run the one for your role. It prints a header per group, then one `OK` or `FAIL` line per check; every line should say `OK`. It exits 1 if a check failed, and 2 for a role it doesn't know.

## 7. Access to clusters and hosts

- **Clusters, as an admin:** your age key is enough, with no sign-in. The kubeconfig has the admin role and lasts 12 hours:

  ```sh
  eval "$(autark8s-kubeconfig <cluster>)"
  ```

- **Clusters, as anyone else:** sign in through your identity provider. It needs no age key, so the `repo` role can use it:

  ```sh
  eval "$(autark8s-kubeconfig <cluster> --oidc)"
  ```

  - Any `kubectl` command then opens the browser to sign in. Run `kubectl` inside the project, where mise puts kubelogin (`kubectl oidc-login`) on `PATH`, or install kubelogin yourself to use it elsewhere.
  - Your role is the one your provider's groups give you: `admin` is cluster-admin and `developer` reads ([sign-in and roles](../../design/sign-in-and-roles.md)).
  - It works only once the clusters name a provider. Until then, only admins reach a cluster.

- **Hosts (admin):** for the people who run the hardware. At Hetzner, Robot access; and your SSH public key under `admins` in `autark8s.yaml`.

## Day to day

- **The checks:** `mise run check` runs `autark8s-check` on the project and checks the admins' keys, in parallel. Run it before you push.
- **To change a tool version,** edit `mise.toml`, run `mise lock`, and commit both files. `mise lock` records each tool for Linux and macOS, on x64 and arm64.
