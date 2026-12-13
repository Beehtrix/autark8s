# The dev platform: open questions

| #   | Question                                                                                                                                                                                         | Who answers |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------- |
| Q9  | Which pieces are in the first iteration? Proposed in design.md section 8.                                                                                                                        | Ahmed       |
| Q10 | Which software are the ACME CA, S3, Git and OIDC services, and which port does each service take on the namespace's gateway address? Each runs as a rootless Podman container; DNS is BIND 9.20. | Design      |
| Q12 | How does a stranger install the dev platform: the root daemon, the group, the systemd units and KVM, in one documented step?                                                                     | Design      |
| Q13 | Which workstations does it run on? Linux with KVM only, said up front, or more?                                                                                                                  | Ahmed       |
| Q14 | Which providers get a convenience like `autark8s-robot` on top of the provider-neutral flow? Redfish would cover most servers with a BMC. A question for autark8s, not for the dev platform.     | Ahmed       |
| Q16 | Which Git service: a bare repository served over SSH or HTTPS, or a ready-made host such as Forgejo? And how does the project's repository get there: a push, or a mirror of the working tree?   | Design      |
| Q19 | How does a project hand its private CA's root to the API server on Talos, Grafana and kubelogin? One setting, or one per consumer?                                                               | Design      |
| Q25 | Does a workstation's administrator set the address ranges the root daemon allows?                                                                                                                | Ahmed       |
| Q26 | Which software is the OCI registry, and does it also mirror the public registries?                                                                                                               | Ahmed       |
