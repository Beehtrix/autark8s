# Updating a host

Updates every package on a host with the `update` playbook. What it and the `reboot` playbook do, step by step: [update](../reference/playbooks/update.md), [reboot](../reference/playbooks/reboot.md).

- **Needs:** the host running, and its host file in `topology/hosts/`.
- **Leaves:** the host on the latest packages, rebooted into them.

Do it when the host's clusters are least used: the reboot stops every VM on the host until it is back and unlocked.

```
autark8s host update <host> -- --diff -vvv   # shows which packages would be updated, and to what
autark8s host update <host> --apply          # updates them
autark8s host reboot <host> --apply          # reboots the host, waits for it and unlocks it
```

Reboot after every update: a new kernel, qemu or libvirt only runs after one.
