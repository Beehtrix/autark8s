# Adding an admin

Gives one more person the right to decrypt every secret in the repo, and to log in to the hosts.

- **Needs:** an existing admin, with their age key, and the new admin's age public key and SSH public key. [Setting up a workstation](../runbooks/set-up-a-workstation.md#4-your-age-key-admin-person) says how the new admin makes the age key. Neither public key is a secret.
- **Leaves:** every encrypted file readable by the new admin, and their SSH key on each host after its next Ansible run.

The existing admin does every step, from the repo root.

1. **Add the age public key** to `autark8s.yaml`: `autark8s admin add <name> --age <age public key>`. It rewrites `.sops.yaml`, with the new admin in every rule.
2. **Re-encrypt every file to the new list (person):**

   ```
   git ls-files -z '*.sops.yaml' ':!:.sops.yaml' | xargs -0 -n1 sops updatekeys -y
   ```

   - It covers only the files git tracks. Run `sops updatekeys -y <path>` on any untracked one.
   - Every file changes: only its list of recipients, not its values.

3. **Add the SSH public key** to `autark8s.yaml`: `autark8s admin add <name> --ssh <public key or the path to its file>`.
4. **Check and commit:**

   ```
   autark8s-check --only sops-encrypted
   ```

   It prints `PASS sops-encrypted`. The new admin can then run `sops decrypt` on any file, once they have pulled the commit.
