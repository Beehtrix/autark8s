# The dev platform: plan

**Goal:** end-to-end tests and development environments for autark8s on a workstation, with practically no limit on how closely they simulate a real environment. For local development and testing, not for CI.

**It is also the sandbox:** the way someone evaluating autark8s tries it on a workstation, with a project of their own whose hosts are small.

**Where it lives:** `dev-platform/`, a top-level folder. [dev-platform/README.md](../../../dev-platform/README.md) describes what exists and how to install and run it.

**Tracked in:** [#140](https://github.com/a-h-i/autark8s/issues/140).

**State:** steps 1 to 5, 7 and 8 of [design.md](design.md) section 8 are done: the root daemon with its removals, the engine with namespaces, servers, force reboot and vSwitches, services with DNS, and the cluster spike ([findings.md](findings.md), "A cluster on two dev platform hosts"). Step 6 waits until it is needed. Step 9, the remaining services, has begun: the Git service is built ([decisions.md](decisions.md), "A local Git service and an OCI registry"). The private CA is next: designed and not built ([decisions.md](decisions.md), "A private CA: a root the root daemon makes and keeps no key of, and the engine's intermediate"). The order the spike proposes for the rest is a guideline. An architecture review of `dev-platform/` on `main` runs every Monday and Thursday ([decisions.md](decisions.md), "Architecture reviews").

| File                         | Holds                                                      |
| ---------------------------- | ---------------------------------------------------------- |
| [design.md](design.md)       | The design as it stands, rewritten as it changes           |
| [decisions.md](decisions.md) | The decisions in force, by topic, with why and who decided |
| [questions.md](questions.md) | What is still open, and who has to answer                  |
| [findings.md](findings.md)   | Facts looked up or tried for the plan, with their sources  |
