# kexec: how the install starts its installer

`kexec` lets a running Linux load another kernel and jump straight into it, without a reboot through the firmware. The install uses it to start AlmaLinux's installer from whatever Linux the server runs, so it needs no USB stick, virtual media, network boot or provider image.

## What happens

1. The install connects to the running system over SSH.
2. It downloads the installer's kernel and its initramfs from the AlmaLinux tree (`install_tree`), and checks them against the checksums the tree publishes.
3. It packs the kickstart, the installer's instructions written from the host file, into that initramfs.
4. It loads both with `kexec -l`, then jumps with `kexec -e`. The running system stops at once, as if the power had gone, and the installer starts with the server's address.
5. The installer erases the drives and installs the host. Nothing was erased before the jump.

## What it needs

- A kernel that allows kexec: some hardened systems switch it off (`kernel.kexec_load_disabled`), and the install refuses them. Start from a [rescue system](rescue-system.md) instead.
- `kexec` and a few other tools on the running system. The install adds their packages where the system has `apt-get` or `dnf`, and the dry run names them.

## Where to go next

- [install-a-host.md](../procedures/install-a-host.md): the install's steps.
- [host-install.md](../troubleshooting/host-install.md): an install that stops.
