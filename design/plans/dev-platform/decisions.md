# The dev platform: decisions

The decisions in force, by topic, each with why, who decided and what was rejected. [design.md](design.md) describes the design; this file says why it is so.

A changed decision is edited in place. Its old form goes under "Rejected" only when the reason it was dropped still matters. The history is in git.

## Scope and principles

### A dev platform in `dev-platform/`, which is also the sandbox

- **Decided (Ahmed):** a development platform in the top-level folder `dev-platform/`, for end-to-end tests and dev environments on a workstation. Not for CI. (2026-12-06)
- **Decided (Ahmed):** it is also the way someone evaluating autark8s tries it. An evaluator writes a project of their own with small hosts; the fixture project is not the only target. (2026-12-08)
- **Why:** autark8s needs little memory or CPU, so a whole project fits a workstation.
- **Follows (lead):** a stranger installs and runs it, not only the team. See Q12 and Q13.

### Small tools, and one root daemon

- **Decided (Ahmed):** the dev platform is a collection of small tools that each do one thing. The engine is operated through a CLI. A web server shows the platform's state through the same interface the CLI uses. (2026-12-06)
- **Decided (Ahmed):** privileged work on the workstation is acceptable, and it goes in one small daemon that runs as root on a Unix domain socket open to the group `autark8s-dev`. No other part runs as root. (2026-12-06)
  - **Why:** one place to enforce limits and safety.
  - **Rejected:** staying rootless like the VM tests, which can't give hosts real addresses or a real VLAN between them.
- **Decided (Ahmed, on the lead's proposal):** narrow verbs checked by the root daemon itself, sockets owned by systemd, and one versioned protocol that the CLI and the web server both speak, with the engine side a daemon. As in design.md section 6. (2026-12-06)
  - **Cost accepted:** more processes, and a protocol to keep compatible between them.

### The protocol and the module

- **Decided (Ahmed, on the lead's recommendation):** the protocol is HTTP with JSON over the Unix domain socket, versioned by path (`/v1/…`), with its types in one Go package. The dev platform is a Go module of its own in `dev-platform/`; the adopters' `autark8s` CLI does not carry it. (2026-12-10, #208)
- **Why HTTP with JSON:** Go's standard library is enough, `curl --unix-socket` debugs it, and the web server can speak it.
- **Rejected:** gRPC, which brings a code generator and a dependency into a daemon that runs as root, for streaming the requests do not need.

### Where the plan lives

- **Decided (Ahmed):** the plan is tracked, in `design/plans/dev-platform/`, and `design/plans/` stays off the website. Planning work is committed directly on `main`. (2026-12-06)

### The first target, and the size of hosts

- **Decided (Ahmed):** the first thing the dev platform must do is bring up the whole fixture project, with any number of clusters. Every cluster uses the same mechanisms, so the number does not change the scope. (2026-12-06)
- **Decided (Ahmed):** the dev platform presents the hardware a host file declares and overcommits the workstation. (2026-12-06)
- **Decided (Ahmed):** the fixtures and end-to-end tests the dev platform runs declare small hosts. Maintainers do not run 128 GiB hosts on a workstation. (2026-12-08)
  - **Why:** a host's size matters little, as long as it fits a couple of nodes. What a test must exercise is the mechanisms below, not the size of production hardware.
  - **Rejected as the platform's rule:** sizing every project to the workstation.
- **Decided (Ahmed):** fidelity matters most where autark8s has mechanisms of its own: the vSwitch; HAProxy routing to the Kubernetes and Talos APIs; mismatched hardware, with SSD, NVMe and HDD drives that autark8s turns into arrays and encrypts; every remote writer reaching a central observability cluster. (2026-12-06)

## What the dev platform stands in for, and what it leaves to autark8s

### The engine is a local provider, driven by a CLI as Docker is

- **Decided (Ahmed):** (2026-12-11)
  - The engine knows nothing of autark8s projects. It takes a server's hardware and addresses, creates it and returns a provider ID. It creates a vSwitch and returns a provider ID, and attaches and detaches servers.
  - Servers live like Docker's containers: one exists until it is removed or pruned, a listing shows what exists, and a server is stopped and started.
  - Namespaces: each isolates one environment, so two projects run on one engine at once, and removing one leaves the other alone.
  - A namespace's ranges and domains are added and removed over its life, not declared at once. (Adding and removing ranges is postponed: see "Step 6 waits until it is needed".)
  - Everything beside the servers is per namespace: DNS, the ACME server, S3, Git and OIDC. Only the CA's root is one for the engine, so it is trusted once.
  - A person drives the engine through a CLI the way they drive Docker: create, list, stop, start and remove, by hand. The dev platform has no file of its own that describes an environment, and nothing in it reads an autark8s project.
  - For the first iteration an end-to-end test is a script of CLI commands that repeats what the project's host files say.
- **Why per namespace:** removal stops a namespace's processes and deletes its data with nothing shared left behind; two copies of one project use the same zone, bucket and repository names; and hosts reach the workstation only on their own network's gateway.
- **Follows (lead):** the engine's protocol is the real interface and the CLI is a thin, complete client of it. A namespace is one network of the root daemon. After a reboot of the workstation, servers exist and are stopped. A namespace's services are a third kind of thing beside servers and vSwitches.
- **Limits:** two namespaces cannot use the same address range or the same domain at once. The workstation routes both ranges, and sends a domain to one resolver.
- **Cost accepted:** the script and the host files can drift apart, such as a drive's model or serial that the installer matches on.
- **Rejected:** an ordinary project as the dev platform's interface, applied to an engine (2026-12-06), and the lead's "something outside the engine reads a project and turns its topology into the engine's calls" (2026-12-11), withdrawn by the decision that nothing in the dev platform reads a project.

### No Robot stand-in, now or later

- **Decided (Ahmed, on the lead's recommendation):** the dev platform is provider-neutral, as autark8s is meant to be. It has no stand-in for Hetzner's Robot API, and none is planned as a later adapter. What a project needs from a provider, the engine offers directly. `autark8s-robot` is covered by its own tests. (2026-12-10; closed Q17)
- **Why:** a stand-in is a second implementation of the Robot API that we would maintain, and it proves only that our two halves agree. The client's calls are covered at less cost by its own tests, and a Hetzner-shaped piece on the dev platform works against the provider-neutral flow.
- **Follows (lead):** attaching a host to a vSwitch is an engine verb.
- **Cost:** the Hetzner-specific sequence never runs end to end on a workstation. Only a real server proves it.
- **Changes when (lead):** `autark8s-robot` grows logic around Robot's behaviour, such as retries or recovery from a half-finished order, and that logic breaks in practice.
- **Rejected:** a Robot stand-in, one more daemon speaking the calls `autark8s-robot` makes, backed by the engine (Ahmed, 2026-12-06), with a Hetzner flow through it beside the provider-neutral one (2026-12-08). Replaced for the reasons above.

### Recovery is a force reboot or a new server; no rescue system

- **Decided (Ahmed):** the dev platform keeps a stand-in for the provider's rescue and reset. Every path to a host needs that step, at Hetzner or not: the provider has the hands that restart a stuck server. (2026-12-08)
- **Narrowed (Ahmed):** no rescue system in the first iteration. A stuck server is force-rebooted, or removed and created again with its base OS. The engine keeps force reboot. (2026-12-11; narrowed Q23)
- **Cost (lead):** a recovery that starts from a rescue system cannot be tried on the dev platform.
- **Rejected:** the lead's proposal to make a plain SSH path the sandbox's default, without a rescue stand-in (2026-12-08).

### autark8s needs a flow that assumes no provider

- **Decided (Ahmed):** autark8s needs a flow for describing, installing, recreating and retiring a host that assumes no provider specifics. It starts from whatever Linux a server runs, reached over SSH. The install `kexec`s into the installer from it, and where `kexec` is refused it boots the installer once through a one-shot GRUB or `BootNext` entry. Rescue is needed only to recover a stuck server or a failed install. `autark8s-robot` stays as a convenience for Hetzner on top of it. (2026-12-08, issue #76)
- **For the dev platform (Ahmed):** a host VM boots an ordinary Linux image with the admins' SSH keys, and the dev platform runs this flow only. See design.md section 7.
- **Why:** the runbooks reach rescue only through Robot, so an adopter outside Hetzner has no documented path (findings.md, "The rescue step in the documented path"). The install required a system running from memory only because it was first built around Hetzner's rescue. Starting from the installed system leaves it untouched until the installer writes, so a power cycle brings it back.
- **Rejected:** shrinking a partition to bootstrap a second OS, and a distribution's rescue kernel entry (issue #76).
- **Still open:** which providers get a convenience like `autark8s-robot`. See Q14.

### Cluster DNS and certificates are additions to autark8s, not a modified chart

- **Decided (Ahmed, on the lead's finding):** clusters reach the local DNS server and CA through a DNS provider variant `rfc2136` and an issuer whose ACME server and CA bundle are settings. (2026-12-06)
- **Decided (Ahmed):** the `rfc2136` variant, the issuer's ACME server and CA bundle as settings, and trust for a private CA are additions to autark8s, not parts of the dev platform. They are tracked as the platform's own issues. (2026-12-12)
- **Proven (lead, from spikes):** the pinned cert-manager and external-dns do what design.md section 5 assumes (findings.md, "RFC 2136 and `caBundle` at the pinned versions, tried"). (2026-12-10)
- **Rejected:** a local Helm repository serving a cert-manager chart with the root certificate patched in. `caBundle` is a field of the ClusterIssuer, not of the chart.

### The issuer is `acme-dns01` in every project

- **Decided (Ahmed, on the lead's recommendation):** the platform's issuer is named `acme-dns01`, the same in every project, with its ACME server and CA bundle as settings. (2026-12-10; closed Q18)
- **Decided (Ahmed):** the old name `letsencrypt-dns01` stays as an alias for a couple of releases, so an adopter's Certificates keep working while they rename. (2026-12-10)
- **Why:** the name says how ownership is proven, which holds whichever CA is behind it. One name keeps the apps' manifests the same on the dev platform and in production, and serves an adopter with a private CA.
- **Cost:** a breaking change. An adopter's own Certificates that name `letsencrypt-dns01` must be renamed. The platform names it in about 42 places over 20 files.
- **Rejected:** keeping `letsencrypt-dns01` with a settable server, because the name is then wrong for any other CA; an issuer on the dev platform only (`autark8s-dev-issuer`), because the apps would need an issuer setting per cluster and the dev platform would stop matching production.

### The OIDC stand-in is a ready-made mock server, in the first iteration

- **Decided (Ahmed):** sign-in cannot wait. Observability and Kubernetes ship with OIDC, and it is how the first downstream uses them, so a dev platform without an issuer would leave the default path untested. (2026-12-06)
  - **Rejected:** the lead's proposal to defer it because a project can leave `issuer_url` empty.
- **Decided (Ahmed):** the stand-in is `navikt/mock-oauth2-server`, with one config file per claim shape. (2026-12-06)
  - **Why:** its spike passed: HTTPS with our certificate, kubelogin, claims per user from a config file, userinfo, PKCE. A Kubernetes API server and Grafana accept its tokens (2026-12-10). See findings.md, "The mock OIDC server, tried" and "The mock OIDC server against an API server and Grafana, tried".
  - **Rejected:** an issuer of our own on `zitadel/oidc`, which failed Ahmed's rule of small effort and little code (about 22 storage methods and a login page to write; findings.md, "The OIDC stand-in"). Keycloak, the fallback had the mock server not been accepted, is not needed (2026-12-10).
- **What it must do (lead, from the platform's settings):** the authorization code flow with PKCE; a public client for `kubectl` through kubelogin, and clients for Grafana, Radar, OpenBao and Forgejo; the claims `preferred_username`, `roles` as a list, `email` and `email_verified`; a userinfo endpoint; at least an admin, a developer and a user with no role, since a token without a group is refused.

### A local Git service and an OCI registry

- **Decided (Ahmed):** the dev platform has a local Git service, in the first iteration, so that Flux syncs each cluster from the project's repository. (2026-12-10) Which service: Q16.
- **Decided (Ahmed):** one of the services is an OCI registry, which serves the platform to Flux. (2026-12-12; closed Q15) Which software, and whether it mirrors the public registries: Q26.

## The root daemon

### Names

| Name                                 | What                                                    | Decided                                    |
| ------------------------------------ | ------------------------------------------------------- | ------------------------------------------ |
| `autark8s-dev-netd`                  | The root daemon                                         | Ahmed, on the lead's recommendation (#208) |
| `/run/autark8s-dev/net.sock`         | Its socket                                              | Ahmed, on the lead's recommendation (#208) |
| `autark8s-dev`                       | The group the socket is open to                         | Ahmed (2026-12-06)                         |
| `a8s+` in firewalld's `trusted` zone | The permanent binding the install adds for every `a8s*` | Ahmed, on the lead's recommendation (#266) |

### Its surface: narrow requests, each checking its own limit

- **Decided (Ahmed, on the lead's proposal):** the root daemon takes a fixed set of narrow requests and no others, each checking its own limit and touching only what the daemon made for the caller. The set is design.md section 4's table: create a network, a host's uplink and a vSwitch; attach and detach a host; route and remove a domain; redirect DNS and remove the redirect; remove a host's uplink, a vSwitch and a network. (2026-12-10, closed Q2; removals 2026-12-11; DNS redirect 2026-12-12)
- **Why the removals (Ahmed, on the lead's recommendation):** a namespace's servers, vSwitches, ranges and domains come and go over its life, and a daemon that only adds and removes a whole network cannot follow them. (2026-12-11)
- **Rejected:** six requests as the whole surface (2026-12-10), for the reason above.

### Its rules from the reviews of #211

- **Decided (Ahmed, on the lead's recommendation):** (2026-12-10)
  - Every request checks the caller. A user attaches, detaches, routes and removes only on a network they made.
  - The overlap check ignores routes that cover everything, such as a default route or a VPN's two half-default routes.
  - The daemon does not turn forwarding on. It refuses to create a network while forwarding is off, and says so.
  - The owner of a network cannot switch off its drop rules, and a repeated create finishes a link left half made.
- **Why no forwarding switch:** SELinux refused the unit the one path it needed for it, and a daemon that writes no sysctl is narrower (findings.md, "The root daemon on the workstation, tried 2026-12-10").

### Whose an interface is

- **Decided (Ahmed, on the lead's recommendation, from the table of behaviour made for #295):** (2026-12-12)
  - Root may remove another user's uplink, and may not create one over another user's tap.
  - Creating a vSwitch replaces an empty, unmarked interface of its name only when its parent is the network's bridge. On another parent the request is refused.
  - Removing a network leaves a tap of the daemon's that sits on another bridge, as the uplink requests do. The rest of the network is removed.
  - Removing a domain on a network that does not exist answers success, so every removal can be repeated.
- **Why:** one rule answers whose an interface is, for every request. Where requests disagreed, the stricter answer was taken; the group must give less than root.

### The group is one trust domain

- **Decided (Ahmed):** the dev platform is a local development tool. The security boundary is between the group `autark8s-dev` and root. Membership must give less than membership of the `libvirt` group does, which amounts to root. Members are not guarded from each other, as with the `docker` and `libvirt` groups. (2026-12-11, 2026-12-12)
- **What ownership by user is for:** it keeps two users, or two engines, from taking or removing each other's network by accident, and it lets a user's QEMU open its tap. It is not a security rule.
- **How to apply:**
  - A finding that gives a member root, or the whole workstation's traffic, is fixed (lead).
  - A member changing something the root daemon did not make, or gaining what only root has, is a security finding.
  - One member affecting what another member made is not a security finding. Judge it as a fault only if it can happen by accident.
  - A live proof does not need a second unprivileged user.
- **Decided (Ahmed, on the lead's recommendation):** a gateway's prefix is capped at about /20. A member could otherwise ask for a network as wide as `10.0.0.0/8` and, on a workstation that reaches private addresses through a default route or a full-tunnel VPN, take that traffic from every user. Found by the nightly security audit. (2026-12-11, #247)
- **Still open:** whether a workstation's administrator sets the ranges it allows. See Q25.
- **Accepted, within the group:**
  - Any member can route an `.internal` domain for every user of the workstation. (2026-12-10)
  - The cap on connections is one for all users, so one member can lock out the others. (2026-12-10)
  - Any member can delete an empty interface named like a network's that root made by hand. (2026-12-10)
  - A caller who disconnects keeps a connection slot until the request ends, up to a minute. (2026-12-11)
  - A remove skips the owner check when the bridge is already missing. (2026-12-11)
  - Removing a network whose bridge is gone deletes other users' detached taps and the network's table (`dev-platform/internal/netd/manager.go`, `RemoveNetwork`). It needs root to have deleted the bridge by hand. Not filed. (2026-12-12)
  - A routed domain's resolver sits on an unprivileged port, so another local user could listen there while the owner's DNS server is down. (2026-12-11)
  - The daemon runs unconfined under SELinux. (2026-12-11)

### firewalld on Fedora only

- **Decided (Ahmed, on the lead's recommendation):** the root daemon handles firewalld and Docker's chain, and refuses a workstation with `ufw` with a clear message. Another firewall is a later path, once Fedora is right. (2026-12-10; closed Q21)
- **Why:** everything proven is on Fedora with firewalld, and `ufw` cannot be proven on the workstation at hand. It would be a second code path in a root daemon.
- **Cost:** a contributor or an evaluator on Ubuntu or Debian with `ufw` cannot use the first iteration.
- **Also waits for that path:** whether the unit works with legacy iptables, and a workstation with no firewall, which should work and is not proven.

### The install binds `a8s+` to firewalld's trusted zone, permanently

- **Decided (Ahmed, on the lead's recommendation):** installing the dev platform adds `a8s+` to the `trusted` zone in firewalld's permanent configuration, once. Removing the dev platform takes it out. The daemon keeps no state to restore from. (2026-12-11, #266)
- **The lead's call:** the daemon does not bind each interface. It refuses to create a network while the binding is missing and says how to add it, as it does for forwarding.
- **Why:** a firewalld reload drops a runtime binding, and a running environment then breaks with no message (findings.md, "A firewalld reload drops the zone binding"). The rest of the network's rules survive a reload and a Docker restart with nothing put back.
- **Cost:** any interface named `a8s*` is trusted. Only root can make one.
- **Rejected:**
  - A runtime binding with nothing permanent (2026-12-10, Q20): the reload drops it.
  - A permanent binding per interface written by the daemon, which goes stale when a remove fails or the workstation restarts.
  - Re-applying after a reload, which a daemon that exits when idle cannot hear.
  - Rules of the daemon's own, which cannot override firewalld's reject.

## The network

### The workstation plays the provider

- **Decided (Ahmed):** the engine plays the provider on one bridge of the workstation: host uplinks as taps the user owns, the workstation holding each host's gateway and each vSwitch subnet's gateway on a VLAN interface, outbound traffic NATed, and only allow-listed address ranges. The pseudo-public addresses are reachable from the workstation directly, with no port forwarded. As in design.md section 4. (2026-12-06)
- **Proven (lead and Ahmed, from a spike):** the model works, with a VLAN-aware bridge, so attaching a host to a vSwitch is one request, and an exception in Docker's forward chain (findings.md, "The network model, tried"). (2026-12-10)
- **Rejected:** an isolated network namespace for the provider's network, which would need forwarding to reach an ingress from the workstation.

### A vSwitch's subnets are public, and the workstation routes them

- **Decided (Ahmed):** the workstation routes a vSwitch's subnets as a provider routes a public subnet: to and from a host's public address, another vSwitch, another namespace and the internet. No rule makes a vSwitch private. What is private on a vSwitch has no gateway. See design.md section 4. (2026-12-12)
- **Why:** in a project a vSwitch's subnets are the public subnets the provider routes to it, each with the provider's gateway, and a cluster's public addresses are blocks inside them (`docs/project/topology.md`, `vswitches/<name>.yaml`; `design/research/hetzner.md`). With a rule against it, a host or a cluster off a vSwitch could not reach a public ingress on it, such as a remote writer reaching the central observability cluster. That works on real hardware.
- **How to apply:** before a rule that makes the dev platform's network stricter "as a provider is", read what a project declares for that part (`docs/project/`) and the provider research (`design/research/`), and name the page in the decision.
- **Not observed:** no cluster's ingress has run on the dev platform yet.
- **Rejected:** the workstation not routing between a namespace's bridge and its vSwitches, or between two vSwitches (#289, 2026-12-12). It took a vSwitch's subnets for private ones; the topology page was not read before it was recommended.

### The engine does not configure a guest for a vSwitch

- **Decided (the lead, in the brief for #281; from design.md section 4):** a server tags the VLAN itself, as on real hardware. (2026-12-11)

### Only traffic that leaves a network is checked

- **Decided (Ahmed, on the lead's recommendation):** a packet the workstation would route out of a network, with a source outside that network's ranges, goes no further. (2026-12-10, #211)
- **Decided (Ahmed, confirming the worker's choice on #218):** between the VMs of one network, every source address and both IP families pass, whether or not `br_netfilter` is loaded. (2026-12-11)
- **Decided (Ahmed, on the lead's recommendation, after a review of #234):** what the workstation routes from a network back into the same network, between two of its subnets or between a vSwitch and its bridge, is not checked either. (2026-12-11)
- **Why:** a provider's switch does not filter between two servers on it. A cluster's nodes talk from pod addresses, and DHCP starts from `0.0.0.0`. A packet routed back into its network never leaves it, and a network belongs to one user; a stricter rule would add logic to the root daemon to protect an environment from itself.
- **Cost:** one VM can use another's address inside its own network, as on a real switch.
- **Known gaps in the tests (lead):** the Go test that sends frames between two hosts proves nothing unless `br_netfilter` is loaded, and no automated test runs the IPv6 rule in Docker's chain. Only the live proof with `--br-netfilter` covers both. See also findings.md, "`br_netfilter` and Docker's IPv6 chain".
- **Rejected:** checking everything that passes through the workstation (2026-12-10), which with `br_netfilter` loaded also caught traffic between the VMs of one network: for the reasons above.

### IPv4 only

- **Decided (Ahmed, confirming the lead's brief to the worker on #211):** the workstation drops the IPv6 it would route out of a network. IPv6 to the workstation itself stays. (2026-12-10, #211)
- **Decided (Ahmed, on the lead's recommendation):** the dev platform stays IPv4 only, and the root daemon keeps that drop. (2026-12-13)
- **Why the drop:** the forged-source rule matches IPv4 only, IPv6 forwarding is on on the workstation, and a network has no IPv6 range to allow.
- **Said (Ahmed):** no IPv6 is a limit of scope, not a security rule. (2026-12-12)
  - **How to apply (the lead's reading):** a gap or an asymmetry in what the workstation does with a network's IPv6 is not a security finding. It is judged by whether it confuses someone or breaks IPv4. Forged IPv4 sources stay a security rule.
- **Revisit when:** autark8s gains IPv6 for hosts or clusters. A network then gets an IPv6 range, and the drop becomes the same source check as for IPv4.
- **Rejected:** supporting IPv6: autark8s configures no IPv6 on hosts or clusters, so nothing would use it.

## The engine

### Names

| Name                                                                                                          | What                                       | Decided                                                                           |
| ------------------------------------------------------------------------------------------------------------- | ------------------------------------------ | --------------------------------------------------------------------------------- |
| `autark8s-dev`, with the nouns `namespace`, `server`, `vswitch`, `service`, `zone`                            | The CLI                                    | Ahmed, from the lead's sketch (Q22); `zone`: Ahmed, on the lead's proposal (#377) |
| `autark8s-dev-engined`                                                                                        | The engine daemon                          | The lead, in the brief for #254; Ahmed merged it                                  |
| A kind and a short random part: `srv-7f3a`, `vsw-91c2`                                                        | Provider IDs of servers and vSwitches      | Ahmed, from the lead's sketch                                                     |
| `--gateway 198.51.100.1/24`                                                                                   | A namespace's addresses, given as gateways | The lead, in the brief for #254; Ahmed merged it                                  |
| `server create\|ls\|show\|stop\|start\|rm`                                                                    | Server commands                            | Ahmed (#263)                                                                      |
| `--namespace`, `--name`, `--image`, `--memory-mib`, `--cpus`, `--address`, `--ssh-key`, `--mac`, `--resolver` | `server create`'s flags                    | Ahmed (#263)                                                                      |
| `--drive type=nvme\|ssd\|hdd,capacity_gib=,model=,serial=`                                                    | A drive                                    | Ahmed (#263)                                                                      |
| `~/.local/state/autark8s-dev/servers/<id>/`                                                                   | A server's files                           | Ahmed (#263)                                                                      |
| `server reset <id>`, `POST /v1/servers/{id}/reset`                                                            | Force reboot                               | Ahmed, on the worker's proposal (#269)                                            |
| `vswitch create\|ls\|show\|attach\|detach\|rm`                                                                | vSwitch commands                           | Ahmed (#281)                                                                      |
| `--namespace`, `--name`, `--vlan`, `--gateway`                                                                | `vswitch create`'s flags                   | Ahmed (#281)                                                                      |
| `vswitch attach\|detach <vSwitch ID> <server ID>`                                                             | Attach and detach                          | Ahmed (#281)                                                                      |

- **Why `reset`:** it is a provider's word for a hardware reset and QEMU's own. `restart` would suggest a clean reboot.

### The engine's shape

- **Decided (Ahmed):** the engine's record is durable and lightweight, such as SQLite, not a folder of files per namespace. (2026-12-11)
- **Decided (Ahmed):** the SQLite driver is whichever is more convenient. The lead picks one in pure Go, so the engine builds without a C compiler. (2026-12-11; Q24)
- **Decided (the lead, in briefs for #254; Ahmed merged it):** (2026-12-11)
  - A repeated `namespace create` succeeds when the namespace already holds every gateway asked for.
  - Servers and vSwitches live at flat paths by provider ID, with the namespace as a field and a filter.
  - An error says whether the engine or the root daemon raised it.
  - The engine answers its version.

### systemd keeps the engine's VMs and services running

- **Decided (Ahmed, on the lead's recommendation):** the engine keeps its record and starts each server's VM and each service as a unit of the user's systemd session. systemd owns the processes. (2026-12-11)
- **Why:** a server must exist apart from the daemon that lists it, so an engine restart or upgrade stops nothing. Logs, stopping and killing are systemd's.
- **Rejected:** the engine supervising child processes itself, which means writing a supervisor; libvirt, which brings a network model beside ours, resists the raw QEMU arguments the drive identities need, and does nothing for the services.
- **Changes when (lead):** the engine has to run on a workstation without systemd.
- **Known (review of #263):** logging out stops the user's units, and so every server, unless lingering is on. The engine does not turn it on. This bears on Q12. (2026-12-11)

### Servers

- **Decided (Ahmed, on the lead's recommendation):** `server create` takes the base OS image as a path. The engine fetches and keeps no images in the first iteration. (2026-12-11; closed Q23)
  - **Cost (lead):** whoever calls the engine has an image on disk first. The repository's host tests already build one.
  - **Left open (lead):** an image store can be added later beside the path form.
- **Decided (the lead, in the brief for #263; from design.md section 7, "an ordinary Linux image with the admins' SSH keys"):** (2026-12-11)
  - An image is a cloud disk image, qcow2 or raw, copied onto the server's first drive.
  - The address, the hostname and root's SSH keys reach the guest through cloud-init, so an image must carry cloud-init.
  - A VM is a transient systemd user unit, made on each start.
- **Decided (the lead, in the brief and after review of #269):** a reset is QEMU's reset in place; when its control socket does not answer, the engine cuts the power and starts the server again. Stopping a server's unit is always a power cut, bounded at 5 seconds; a clean shutdown is asked of the guest first. (2026-12-11)
- **Decided (Ahmed):** the cloud-init seed a server keeps attached is a minor difference from a provider's server. Nothing detaches it for now. (2026-12-12)
  - **Revisit when:** a system installed on a server runs cloud-init and is changed by the seed.

### A host install on the dev platform uses the serial console

- **Decided (Ahmed, through the host work's coordinator, and confirmed to the lead):** a host install on a dev platform server passes the serial console to the installer and to the installed system, so the install and every boot, the passphrase prompt included, show in the server's console log. The second argument is given as JSON: (2026-12-12; form corrected 2026-12-13)

  ```sh
  autark8s-ansible install <host> --apply -- \
    -e 'install_installer_args=console=ttyS0,115200n8' \
    -e '{"install_system_args": "console=tty0 console=ttyS0,115200n8"}'
  ```

- **Scope:** the dev platform only. It is not a default of the platform.
- **Rejected:** `-e 'install_system_args=console=tty0 console=ttyS0,115200n8'`: Ansible splits the value at its space, and the installed system gets `console=tty0` only. Found by the rc.4 trial (findings.md, "A fourth release candidate on a server").

## Services and DNS

### Names

| Name                                                                        | What                                                                    | Decided                              |
| --------------------------------------------------------------------------- | ----------------------------------------------------------------------- | ------------------------------------ |
| `autark8s-dev service start\|stop\|ls\|rm\|show <service> --namespace <ns>` | Services: one set of verbs for every service, not a command per service | Ahmed, on the lead's proposal (#377) |
| `autark8s-dev zone add\|rm\|ls <name> --namespace <ns>`                     | Zones                                                                   | Ahmed, on the lead's proposal (#377) |
| A service is named by its namespace and kind, with no ID                    | Addressing a service                                                    | The lead (2026-12-13)                |

### A service is a rootless Podman container

- **Decided (Ahmed, on the lead's recommendation):** each service is a rootless Podman container on the host's network, run as a unit of the user's systemd session, with its image pinned by digest. The DNS service is BIND 9.20, which the spike proved with the pinned external-dns and cert-manager. (2026-12-12; closed the "how" of Q10)
- **Why:** one way to run every service, the same version for everyone, and Renovate keeps the digests current.
- **Cost:** Podman becomes a requirement of the dev platform.
- **Rejected:**
  - The distro's packages: versions differ per distro, and some services are packaged nowhere.
  - Our own Go code for each: fine for DNS alone, not for an ACME CA or S3.

### Every namespace has its DNS service, as its resolver

- **Decided (Ahmed):** the engine always starts the DNS service for a namespace, and every server's seed names the namespace's gateway as its resolver. (2026-12-13)
  - Podman and the pinned BIND image are needed to create a namespace. The first create pulls the image; with no network and no image, it fails and says why.
  - The DNS service is made with its namespace and removed with it. It cannot be removed on its own.
  - **Why:** the order of commands does not matter.
  - **Rejected:** choosing the resolver by whether the service existed when the server was created (the lead's proposal): that made the order of commands matter.
- **Decided (Ahmed, on the lead's recommendation):** the root daemon redirects DNS arriving on a namespace's gateway address from its own network to that namespace's DNS service on a high port. Servers and clusters use the gateway as an ordinary resolver. (2026-12-12; closed Q11)
  - **Limits:** port 53 only, UDP and TCP; only to an address of the caller's own bridge and a port above 1023; only traffic entering from that network.
  - The redirect is kept in a table of its own that a network's re-render does not touch (the lead's proposal; 2026-12-13).
  - **Why:** a resolver is on port 53, which the user cannot bind, and a host's `resolv.conf` and a Talos node's nameservers take no port.
  - **Rejected:** giving everything an address and a port, since nodes could not resolve the names at all; lowering the system's unprivileged port limit to 53, since any user could then bind low ports.
- **Decided (the lead):** (2026-12-13)
  - BIND forwards other names to the workstation's local resolver, and an empty `internal` zone keeps a name from looping. A namespace's servers resolve no `.internal` name but their own namespace's.
  - No control channel: a zone change reloads BIND by signal, or restarts it.
  - Zones are unique across namespaces.
  - The TSIG secret is shown only by `service show`.
- **Decided (Ahmed, on the lead's proposal):** the engine generates a namespace's TSIG key. `service show dns` prints it. (2026-12-13, #377)
- **On the workstation:** the DNS server needs no privileged port and runs as the user; systemd-resolved takes a resolver's address and port (findings.md, "The network model, tried"). (2026-12-10)

## The build order, and what is postponed

### The engine's design and its steps

- **Decided (Ahmed):** the design of the engine and its steps are approved. (2026-12-11, #240) The steps as they stand are design.md section 8; the order after step 7 follows the cluster spike, below.
- **Decided (Ahmed):** the engine is built in more and smaller steps than "servers, then services". (2026-12-11)

### Step 6 waits until it is needed

- **Decided (Ahmed, on the lead's recommendation):** adding and removing a namespace's ranges after it exists is not built now. (2026-12-12)
- **Why:** a namespace takes every range at create, and removing and creating it again is cheap. Nothing coming up needs more: the first host install of a release candidate uses one range.
- **Comes back when:** someone grows a running environment across subnets.

### Architecture reviews

- **Decided (Ahmed, on the lead's recommendation):** the next architecture review of `dev-platform/` runs on `main` once step 7 is in. (2026-12-12, #295)

### A cluster spike after DNS, then the remaining services

- **Decided (Ahmed, on the lead's recommendation):** after step 7 (services and DNS), a spike brings up two hosts and one small cluster on the dev platform, with a real outside party wherever a service does not exist yet. The remaining services are built in the order the spike shows. (2026-12-12)
- **Why:** nothing above the host layer has run on the dev platform: Talos nodes nested in host VMs, the cluster's network, the size of a fixture. A services-first order met these last.
- **Decided (Ahmed, on the lead's recommendation), for the spike (#403):** (2026-12-13)
  - **No real credentials.** The Git host is a throwaway repository served over SSH from the workstation. OpenTofu's state is on local disk, if the roots allow it. The platform comes from the public registry.
  - **No certificates.** A public CA issues nothing for an `.internal` name, and a real domain would bring in a real DNS provider in place of the dev platform's DNS service. The spike runs without certificates and records what breaks.
- **The lead's call:** the spike's project is a new one made by `autark8s init`, as a stranger's would be, with two hosts and one cluster. (2026-12-13)

## How the work is run

### The shared test laptop

- **How to apply (lead):** one worker at a time has the test laptop for a live proof. A run that reloads or restarts firewalld, restarts Docker, loads `br_netfilter` or reboots is cleared with the laptop's other users first. Both live proofs hold one lock for the whole run (#270). (2026-12-11)
- **Decided (Ahmed):** on the test laptop the pre-push hook is turned off for the user with the git config key `autark8s.prePush`, value `off` (#396). Workers there run the check that covers their change, push, and read the pull request's checks before they report. (2026-12-13)
- **Why:** see findings.md, "The shared test laptop". CI runs the same checks on every pull request.

### Commits and hooks

- **Rule:** commits are not rewritten, unpushed ones included, and a hook is not skipped. The pre-push hook checks only the tip of each pushed branch (#396). (2026-12-13)
