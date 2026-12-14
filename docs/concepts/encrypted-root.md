# An encrypted root, and its unlock over SSH

A host autark8s installs keeps its system on an encrypted drive. Someone who takes the drives, or the whole server, can't read them without the passphrase. The cost: a person must give the passphrase each time the host boots.

## What is encrypted

- **The root:** the partition the system runs from, encrypted with LUKS2, Linux's standard disk encryption. On a mirrored system it sits on the RAID 1 array.
- **The other volume groups,** such as the one for the VMs' disks: each is encrypted too, and opens with a key file kept on the root. Once the root is open, they open by themselves.
- **Not `/boot` and the EFI partition:** the firmware must read the kernel before anything is unlocked.

## How a boot goes

1. **The initramfs** starts: a small system the kernel runs from memory before the root is open. It brings the network up with the host's address and starts an SSH server (dracut-sshd) with the installed system's host key, so it answers as the host does.
2. **It waits for the passphrase.** `autark8s host unlock <host>` sends it over SSH and prints `<ip>: passphrase accepted`.
3. **The root opens,** the system starts from it, and its own SSH server takes over port 22 about a minute later.

Nothing unlocks a host without a person: there is no key on the server or the network that opens the root. After every reboot, run `autark8s host unlock <host>`, or reboot with `autark8s host reboot <host> --apply`, which unlocks for you.

## Where to go next

- [install-a-host.md](../procedures/install-a-host.md): where the passphrase is set, and the first unlock.
- [host-boot-and-unlock.md](../troubleshooting/host-boot-and-unlock.md): a host that doesn't answer, or whose unlock fails.
- [Consoles](consoles.md): the boot can also ask on a console, if the host boots with one.
