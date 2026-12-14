# autark8s.host

The Ansible collection that installs a host and sets it up to run the VMs of autark8s clusters.

- **Run it** through `autark8s host install`, `configure`, `update` and `reboot`, which set the inventory and Ansible's settings: [docs/project/hosts.md](https://github.com/a-h-i/autark8s/blob/main/docs/project/hosts.md) describes each playbook.
- **Playbooks:** `install`, `host`, `reboot` and `update`, run as `autark8s.host.<playbook>`.
- **Inventory:** the playbooks read each host's values from the inventory that `autark8s host` builds from a project's `topology/` and `autark8s.yaml`.
- **Secrets:** the roles expect `luks_passphrase` per host, and `alloy_ingest_url_unencrypted` and `alloy_ingest_password` for all hosts, from the project's `ansible/inventory/host_vars/` and `group_vars/`. The autark8s inventory sets `alloy_ingest_url_unencrypted` from `observability.base_remote_url` of `autark8s.yaml`, or its default; a `group_vars` file overrides it.
