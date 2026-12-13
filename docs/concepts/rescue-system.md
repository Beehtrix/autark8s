# A rescue system

A rescue system is a Linux a hosting provider boots on your server from its network, into memory, leaving the drives alone. You reach it over SSH as root. Providers offer it to repair or reinstall a server whose own system won't start.

## Why autark8s uses one

- **To install a host whose system can't be used:** the server is stuck, or its system is one the install refuses, for example one that forbids [kexec](kexec.md). The install starts from the rescue system as it would from any running Linux.
- **To install a host that may be compromised:** an install from the running system trusts that system, which could keep the passphrase. A rescue system comes from the provider, not from the drives.
- **To repair a host that doesn't boot:** open the encrypted root from the rescue system and fix files on it ([host-boot-and-unlock.md](../troubleshooting/host-boot-and-unlock.md#the-way-back)).

## Booting one

<!-- tabs -->

**At Hetzner**

```sh
autark8s-robot host rescue <host> --reset --confirm <host>
```

It boots the rescue system with the admins' SSH keys. The reset stops whatever runs on the host.

**Elsewhere**

The provider's panel or API, with your SSH key for root. Without a rescue system, a Linux booted from the network does the same job.

<!-- /tabs -->

## Its host key

A rescue system answers SSH with a key of its own, not the host's. The install checks the server's key against `known_hosts`, so from a rescue system run it with `-e install_accept_new_host_key=true`, as [install-a-host.md](../procedures/install-a-host.md) says.
