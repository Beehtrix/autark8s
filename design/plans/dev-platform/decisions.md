# The dev platform: decisions

Append-only. Each entry: what was decided, why, what was rejected, who decided.

## 2026-12-06: a dev platform in `dev-platform/`

- **Decided (Ahmed):** a development platform in a new top-level folder, `dev-platform/`, for end-to-end tests and dev environments on a workstation. Not for CI.
- **Its interface is an ordinary project**, applied to an engine through a common engine interface. The local engine is the first and, for now, only implementation.
- **The local engine provides:** host creation as local VMs, a DNS server with TSIG dynamic updates limited to `.internal`, split DNS on the workstation, a local ACME CA, and its root certificate.

## 2026-12-06: no modified cert-manager chart

- **Decided (Ahmed, on the lead's finding):** clusters reach the local DNS server and CA through a DNS provider variant `rfc2136` and an issuer whose ACME server and CA bundle are settings.
- **Rejected:** a local Helm repository serving a cert-manager chart with the root certificate patched in. `caBundle` is a field of the ClusterIssuer, not of the chart.
- **Not verified** against the pinned cert-manager and external-dns.

## 2026-12-06: a one-time privileged setup, held in one root daemon

- **Decided (Ahmed):** privileged work on the workstation is acceptable, and it goes in one small daemon that runs as root and listens on a Unix domain socket, open to the group `autark8s-dev`. No other part of the local engine runs as root.
- **Why:** one place to enforce limits and safety.
- **Rejected:** staying rootless like the VM tests, which can't give hosts real addresses or a real VLAN between them.

## 2026-12-06: small tools, a CLI and a web server

- **Decided (Ahmed):** the dev platform is a collection of small tools that each do one thing. The engine is operated through a CLI. A web server shows the platform's state through the same interface the CLI uses.

## 2026-12-06: where the plan lives

- **Decided (Ahmed):** the plan is tracked, in `design/plans/dev-platform/`, and `design/plans/` stays off the website. Planning work is committed directly on `main`.

## 2026-12-06: three rules for the components

- **Decided (Ahmed, on the lead's proposal):**
  - The root daemon takes narrow verbs, never commands, and checks each one's limits itself: only interfaces it named, only `.internal` domains, only address ranges on an allow-list.
  - systemd owns the sockets: socket activation creates each with its group and mode, and the root daemon runs only while a request is open.
  - One versioned protocol, defined once, which the CLI and the web server both speak. The engine side is a daemon, not a library the CLI links.
- **Cost accepted:** more processes, and a protocol to keep compatible between them.

## 2026-12-06: the first target is the whole fixture project

- **Decided (Ahmed):** the first thing the dev platform must do is bring up the whole fixture project, with any number of clusters. The number of clusters does not change the scope: every cluster uses the same mechanisms.
- **Consequence (lead):** what limits it is the workstation, not the design. See Q7.

## 2026-12-06: declared hardware, overcommitted

- **Decided (Ahmed):** the dev platform presents the hardware a host file declares and overcommits the workstation. Fixtures with smaller hosts can still be written: a host's size matters little, as long as it fits a couple of nodes.
- **Rejected as the platform's rule:** sizing every project to the workstation.

## 2026-12-06: what must be real

- **Decided (Ahmed):** fidelity matters most where autark8s has mechanisms of its own:
  - the vSwitch;
  - HAProxy routing to the Kubernetes and Talos APIs;
  - mismatched hardware, with SSD, NVMe and HDD drives, which autark8s turns into arrays and encrypts;
  - every remote writer of a project reaching a central observability cluster.

## 2026-12-06: the network model

- **Decided (Ahmed):** the engine plays the provider on one bridge of the workstation: host uplinks as taps the user owns, the workstation holding each host's gateway and each vSwitch subnet's gateway on a VLAN interface, outbound traffic NATed, and only allow-listed address ranges. The pseudo-public addresses are reachable from the workstation directly, with no port forwarded.
- **Rejected:** an isolated network namespace for the provider's network, which would need forwarding to reach an ingress from the workstation.

## 2026-12-06: a Robot stand-in

- **Decided (Ahmed):** the dev platform answers the provider's API. One more small daemon speaks the Robot calls `autark8s-robot` makes (servers, rescue, reset, keys, vSwitches), backed by the engine, so the real path runs unchanged. A host gets a vSwitch's VLAN only once it has been added to that vSwitch.
- **The engine interface stays provider-neutral;** the stand-in translates.
- **Needs:** the API's address in `autark8s-robot` becomes a setting.
- **Rejected:** rescue and VLAN attachment as verbs of the dev CLI, which would leave `autark8s-robot` untested.
- **Consequence (lead):** applying a project to the dev platform is ordering its hardware: the servers exist and can be rescued, and nothing is installed or attached yet.

## 2026-12-06: the OIDC stand-in is in the first iteration

- **Decided (Ahmed):** sign-in cannot wait. Observability and Kubernetes ship with OIDC, and it is how the first downstream uses them, so a dev platform without an issuer would leave the default path untested.
- **Rejected:** the lead's proposal to defer it because a project can leave `issuer_url` empty.
- **What the stand-in must do (lead, from the platform's settings):** the authorization code flow with PKCE; a public client for `kubectl` through kubelogin, and clients for Grafana, Radar, OpenBao and Forgejo; the claims `preferred_username`, `roles` as a list, `email` and `email_verified`; a userinfo endpoint; at least an admin, a developer and a user with no role, since a token without a group is refused.

## 2026-12-06: the OIDC stand-in is a ready-made mock server

- **Decided (Ahmed):** a library of our own is named only if the effort is small, it can imitate variable claim shapes and it needs little code; otherwise Keycloak. He then agreed to a spike of a third option the lead raised, `navikt/mock-oauth2-server`.
- **Outcome:** the library route failed his rule (about 22 storage methods and a login page to write). The spike of the mock server passed: HTTPS with our certificate, kubelogin, claims per user from a config file, userinfo, PKCE. See [findings.md](findings.md).
- **So the stand-in is the mock server,** with one config file per claim shape. Keycloak stays the fallback if a Kubernetes API server or Grafana turns out not to accept it.
- **Rejected:** an issuer of our own on `zitadel/oidc`.

## 2026-12-08: the dev platform is also the sandbox

- **Decided (Ahmed):** the dev platform is the way someone evaluating autark8s tries it, not only a tool for its developers. An evaluator writes a project of their own with small hosts; the fixture project is not the only target.
- **Why:** autark8s needs little memory or CPU, so a whole project fits a workstation.
- **Consequence (lead):** a stranger installs and runs it, not only the team. See Q12 and Q13.

## 2026-12-08: the rescue step stays

- **Decided (Ahmed):** the dev platform keeps a stand-in for the provider's rescue and reset. Every path to a host needs that step, at Hetzner or not: the provider has the hands that restart a stuck server.
- **Rejected:** the lead's proposal to make a plain SSH path the sandbox's default, without a rescue stand-in.
- **Still open:** which providers' APIs the stand-ins speak beyond Robot. See Q14.

## 2026-12-08: fixtures are small

- **Decided (Ahmed):** the fixtures and end-to-end tests the dev platform runs declare small hosts. Maintainers do not run 128 GiB hosts on a workstation.
- **Why:** autark8s needs little memory or CPU; what a test must exercise is the mechanisms in "what must be real", not the size of production hardware.

## 2026-12-08: a flow that assumes no provider

- **Decided (Ahmed):** autark8s needs a flow for describing, installing, recreating and retiring a host that assumes no provider specifics, only that the adopter can get the machine into rescue and reach it over SSH. `autark8s-robot` stays as a convenience for Hetzner on top of it.
- **For the dev platform (Ahmed, on the lead's proposal):** it runs that flow, with the engine's CLI putting a host into rescue as a person or a BMC would, beside the Hetzner flow through the Robot stand-in. This narrows the 2026-12-06 rejection of rescue as a dev CLI verb: the Robot path still goes through the stand-in.
- **Why:** the runbooks today reach rescue only through Robot, so an adopter outside Hetzner has no documented path. See findings.md.

## 2026-12-08: rescue is for recovery only

- **Decided (Ahmed):** the provider-neutral flow starts from whatever Linux a server runs, reached over SSH. The install `kexec`s into the installer from it, and where `kexec` is refused it boots the installer once through a one-shot GRUB or `BootNext` entry. Rescue is needed only to recover a stuck server or a failed install.
- **For the dev platform:** a host VM in the provider-neutral flow boots an ordinary Linux image with the admins' SSH keys. The engine's CLI resets a host into a system running from memory only for recovery. This replaces the rescue step of the provider-neutral flow in the entry above.
- **Why:** the install required a system running from memory only because of how it was first built around Hetzner's rescue. Starting from the installed system leaves it untouched until the installer writes, so a power cycle brings it back.
- **Dropped:** shrinking a partition to bootstrap a second OS, and a distribution's rescue kernel entry. See issue #76.

## 2026-12-10: a local Git service

- **Decided (Ahmed):** the dev platform has a local Git service, in the first iteration, so that Flux syncs each cluster from the project's repository. The plan had left it out.
- **Still open:** which service, and the registry. See Q15 and Q16.

## 2026-12-10: no Robot stand-in; the engine offers what any provider offers

- **Decided (Ahmed):** the dev platform is provider-neutral, as autark8s is meant to be. It has no stand-in for Hetzner's Robot API. What a project needs from a provider is the ability to rescue, recover and force-reboot a server, which any provider offers, and the engine offers it directly.
- **Replaces** the 2026-12-06 decision "a Robot stand-in", and the Hetzner flow of 2026-12-08 "a flow that assumes no provider".
- **Consequence (lead):** attaching a host to a vSwitch, which the stand-in did, becomes an engine verb too.
- **Cost (lead):** nothing on the dev platform runs `autark8s-robot`, which was the reason for the stand-in. Its coverage has to come from its own tests. See Q17.

## 2026-12-10: the mock OIDC server stays, and Q6 is answered

- **Outcome (lead, from three spikes):** the pinned cert-manager and external-dns do what section 5 assumes, a Kubernetes API server and Grafana accept the mock server's tokens, and QEMU presents the drive IDs a host file carries. See [findings.md](findings.md).
- **So Keycloak is not needed** as the fallback of 2026-12-06.
- **New work for the platform, found on the way:** trust in a project's private CA (Q19), the issuer's name (Q18), cert-manager's nameservers, and `rfc2136` for the cluster's API records.

## 2026-12-10: the network model holds on a workstation

- **Outcome (lead and Ahmed, from a spike):** the model of 2026-12-06 works as designed, with two additions: the bridge is VLAN-aware, so attaching a host to a vSwitch is one request, and Docker's forward chain needs an exception. See [findings.md](findings.md).
- **The DNS server needs no privileged port** and runs as the user: the resolver takes an address and a port. This answers Q10 for DNS.
- **Proposed, not decided:** the root daemon's six requests, in design.md section 4 (Q2).

## 2026-12-10: the root daemon's whole surface is six requests

- **Decided (Ahmed, on the lead's proposal):** the root daemon takes six requests and no others: create a network, create a host's uplink, create a vSwitch, attach or detach a host, route a domain, remove a network. Each checks its own limit. See design.md section 4.
- **This answers Q2.**

## 2026-12-10: the protocol, the module and the root daemon's names

- **Decided (Ahmed, on the lead's recommendation):**
  - **The protocol is HTTP with JSON over the Unix domain socket,** versioned by path (`/v1/…`), with its types in one Go package.
  - **The dev platform is a Go module of its own,** in `dev-platform/`. The adopters' `autark8s` CLI does not carry it.
  - **The root daemon is `autark8s-dev-netd`,** and its socket is `/run/autark8s-dev/net.sock`.
- **Why HTTP with JSON:** Go's standard library is enough, `curl --unix-socket` debugs it, and the web server can speak it.
- **Rejected:** gRPC, which brings a code generator and a dependency into a daemon that runs as root, for streaming the six requests do not need.
- **Tracked in:** #208.

## 2026-12-10: four rules for the root daemon, from its review

- **Decided (Ahmed, on the lead's recommendation, after a review of #211):**
  - **Every request checks the caller.** A user attaches, detaches, routes and removes only on a network they made.
  - **Forged source addresses are dropped.** A packet entering from a network's bridge with a source outside that network's ranges goes no further. The bridge stays in firewalld's `trusted` zone for now (Q20).
  - **The overlap check ignores routes that cover everything,** such as a default route or a VPN's two half-default routes.
  - **The daemon does not turn forwarding on.** It refuses to create a network while forwarding is off, and says so.
- **Accepted for now:** any member of the group can route an `.internal` domain for every user of the workstation.
- **Why no forwarding switch:** SELinux refused the unit the one path it needed for it, and a daemon that writes no sysctl is narrower.

## 2026-12-10: the network's rules need nothing to survive a reload (Q20)

- **Found, not decided:** on the workstation, a firewalld reload and a Docker restart left the network working with nothing put back ([findings.md](findings.md)). So the daemon installs no permanent zone and keeps no state to restore from. Q20 is closed.
- **Holds for:** firewalld 2.5.2 and Docker 29.10.1 on Fedora 45. Another firewall is Q21.

## 2026-12-10: a network forwards no IPv6

- **Decided (Ahmed, confirming the lead's brief to the worker on #211):** the workstation drops IPv6 forwarded from a network's bridge and its VLAN interfaces. IPv6 to the workstation itself stays.
- **Why:** the forged-source rule matched IPv4 only, IPv6 forwarding is on on the workstation, and a network has no IPv6 range to allow.
- **Changes when:** a network gets an IPv6 range. Then the rule becomes the same source check as for IPv4.

## 2026-12-10: what the root daemon's second review leaves open

- **Decided (Ahmed, on the lead's recommendation, after a second review of #211):**
  - **Fixed in #211:** the owner of a network cannot switch off its drop rules, and a repeated create finishes a link left half made.
  - **A follow-up issue, not #211:** with `br_netfilter` loaded, the drop rules also apply to traffic between the VMs of one network. It must be fixed before a cluster runs on a network.
  - **Accepted for now:** the cap on connections is one for all users, so one member of the group can lock out the others; and any member can delete an empty interface named like a network's that root made by hand.
  - **Left to Q21:** whether the unit works on a workstation with legacy iptables.

## 2026-12-10: no Robot stand-in, now or later (Q17)

- **Decided (Ahmed, on the lead's recommendation):** the dev platform gets no Robot stand-in, and none is planned as a later adapter. `autark8s-robot` is covered by its own tests. Q17 is closed.
- **Why:** a stand-in is a second implementation of the Robot API that we would maintain, and it proves only that our two halves agree. The client's calls are covered at less cost by its own tests, and a Hetzner-shaped piece on the dev platform works against the provider-neutral flow.
- **Cost:** the Hetzner-specific sequence never runs end to end on a workstation. Only a real server proves it.
- **Changes when (lead):** `autark8s-robot` grows logic around Robot's behaviour, such as retries or recovery from a half-finished order, and that logic breaks in practice.

## 2026-12-10: the issuer is `acme-dns01` in every project (Q18)

- **Decided (Ahmed, on the lead's recommendation):** the platform's issuer is named `acme-dns01`, the same in every project, with its ACME server and CA bundle as settings. Q18 is closed.
- **Why:** the name says how ownership is proven, which holds whichever CA is behind it. One name keeps the apps' manifests the same on the dev platform and in production, and serves an adopter with a private CA.
- **Rejected:** keeping `letsencrypt-dns01` with a settable server, because the name is then wrong for any other CA; and an issuer on the dev platform only (`autark8s-dev-issuer` was proposed), because the apps would need an issuer setting per cluster and the dev platform would stop matching production.
- **Cost:** a breaking change. An adopter's own Certificates that name `letsencrypt-dns01` must be renamed. The platform names it in about 42 places over 20 files.
- **The old name stays as an alias for a couple of releases (Ahmed),** so an adopter's Certificates keep working while they rename.

## 2026-12-10: the first iteration supports firewalld on Fedora only (Q21)

- **Decided (Ahmed, on the lead's recommendation):** the root daemon handles firewalld and Docker's chain, and refuses a workstation with `ufw` with a clear message. Another firewall is a later path, once Fedora is right. Q21 is closed.
- **Why:** everything proven is on Fedora with firewalld, and `ufw` cannot be proven on the workstation at hand. It would be a second code path in a root daemon.
- **Cost:** a contributor or an evaluator on Ubuntu or Debian with `ufw` cannot use the first iteration.
- **Also waits for that path:** whether the unit works with legacy iptables, and a workstation with no firewall, which should work and is not proven.

## 2026-12-11: the root daemon merges as proven on Fedora

- **Decided (Ahmed, on the lead's recommendation, after a third review of #211):** #211 merges at `8dd4dee`. Its fifth live run passed, and a review found the fixes for the owner switching off a network's drop rules and for half-made links to hold.
- **Goes with #218, not #211:** a network create that answers success when its timeout lands on Docker's accept rules, leaving traffic blocked until the request is repeated; and a test that the drop rules exist before Docker's rules open.
- **Accepted:** a caller who disconnects keeps a connection slot until the request ends, up to a minute.
- **Not proven:** a workstation without firewalld or Docker, two users on one workstation, a reboot, and the firewalld reload and Docker restart on the last commit (they passed on `3fdcbe5`).

## 2026-12-11: the engine is a local provider, not something a project is applied to

- **Decided (Ahmed):**
  - **The engine knows nothing of autark8s projects.** It takes a server's hardware and addresses, creates it and returns a provider ID. It creates a vSwitch and returns a provider ID, and attaches and detaches servers.
  - **Servers live like Docker's containers:** one exists until it is removed or pruned, a listing shows what exists, and a server is stopped and started.
  - **Namespaces.** Each isolates one environment, so two projects run on one engine at once, and removing one leaves the other alone.
  - **A namespace's ranges and domains are added and removed over its life,** not declared at once.
  - **The engine's record is durable and lightweight, such as SQLite,** not a folder of files per namespace.
  - **Everything beside the servers is per namespace:** DNS, the ACME server, S3, Git and OIDC. Only the CA's root is one for the engine, so it is trusted once.
- **Follows (lead):**
  - Something outside the engine reads a project and turns its topology into the engine's calls. This replaces "apply the project to the dev platform".
  - A namespace is one network of the root daemon.
  - After a reboot of the workstation, servers exist and are stopped.
  - A namespace's services are a third kind of thing beside servers and vSwitches: each is created, has a provider ID and returns its endpoint and credentials.
- **Limits:** two namespaces cannot use the same address range or the same domain at once. The workstation routes both ranges, and sends a domain to one resolver.
- **Why per namespace:** removal stops a namespace's processes and deletes its data with nothing shared left behind; two copies of one project use the same zone, bucket and repository names; and hosts reach the workstation only on their own network's gateway.

## 2026-12-11: the root daemon gains removals

- **Decided (Ahmed, on the lead's recommendation):** the decision of 2026-12-10 that six requests are the root daemon's whole surface is reopened for four removals: a routed domain, a host's uplink, a vSwitch, and an address range of a network.
- **Why:** a namespace's servers, vSwitches, ranges and domains come and go over its life. The daemon as merged adds a domain and removes only a whole network.
- **What stays:** narrow requests, each checking its own limit, touching only what the daemon made for the caller.
- **Not checked:** whether a repeated create of a network with a changed list of gateways already changes its ranges.

## 2026-12-11: the root daemon judges only what the workstation routes

- **Decided (Ahmed, confirming the worker's choice on #218):** between the VMs of one network, every source address and both IP families pass, whether or not `br_netfilter` is loaded. The source check and the IPv6 drop apply only to what the workstation routes.
- **Why:** a provider's switch does not filter between two servers on it. A cluster's nodes talk from pod addresses, and DHCP starts from `0.0.0.0`.
- **Cost:** one VM can use another's address inside its own network, as on a real switch. Every VM of a network belongs to one user.
- **Found on the way:** with `br_netfilter` loaded, Docker's IPv6 forward policy also drops what the bridge switches, so the daemon adds an IPv6 exception for traffic that enters and leaves by the same bridge.

## 2026-12-11: what the workstation routes within one network is not checked

- **Decided (Ahmed, on the lead's recommendation, after a review of #234):** the source check and the IPv6 drop apply to traffic that leaves a network. What the workstation routes from a network back into the same network, between two of its subnets or between a vSwitch and its bridge, is not checked.
- **Narrows:** the rules of 2026-12-10, which said "through the workstation".
- **Why:** such a packet never leaves the network, and a network belongs to one user. A stricter rule would add logic to the root daemon to protect an environment from itself.
- **Known gaps in the tests (lead):** the Go test that sends frames between two hosts proves nothing unless `br_netfilter` is loaded, and no automated test runs the IPv6 rule in Docker's chain. Only the live proof with `--br-netfilter` covers both.

## 2026-12-11: the engine is driven by a CLI, as Docker is

- **Decided (Ahmed):**
  - A person drives the engine through a CLI the way they drive Docker: create, list, stop, start and remove, by hand.
  - The dev platform has no file of its own that describes an environment, and nothing in it reads an autark8s project. This withdraws the lead's "something outside the engine reads a project" of the same day.
  - For the first iteration an end-to-end test is a script of CLI commands that repeats what the project's host files say.
- **Follows (lead):** the engine's protocol is the real interface and the CLI is a thin, complete client of it.
- **Cost, accepted for now:** the script and the host files can drift apart, such as a drive's model or serial that the installer matches on.

## 2026-12-11: systemd keeps the engine's VMs and services running

- **Decided (Ahmed, on the lead's recommendation):** the engine keeps its record and starts each server's VM and each service as a unit of the user's systemd session. systemd owns the processes.
- **Why:** a server must exist apart from the daemon that lists it, so an engine restart or upgrade stops nothing. Logs, stopping and killing are systemd's.
- **Rejected:** the engine supervising child processes itself, which means writing a supervisor; and libvirt, which brings a network model beside ours, resists the raw QEMU arguments the drive identities need, and does nothing for the services.
- **Changes when (lead):** the engine has to run on a workstation without systemd.
- **How it is built (Ahmed):** in more and smaller steps than "servers, then services".

## 2026-12-11: the engine's names, no rescue system, and the SQLite driver

- **Names (Ahmed, from the lead's sketch; Q22):** the CLI is `autark8s-dev`, with `namespace`, `server`, `vswitch` and `service` as its nouns. Provider IDs are a kind and a short random part, such as `srv-7f3a`, `vsw-91c2` and `svc-04be`.
- **The daemon's name (lead, not confirmed):** `autark8s-dev-engined`, beside `autark8s-dev-netd`.
- **No rescue system in the first iteration (Ahmed; narrows Q23):** a stuck server is force-rebooted, or removed and created again with its base OS. The engine keeps force reboot.
- **Cost (lead):** a recovery that starts from a rescue system cannot be tried on the dev platform.
- **The SQLite driver is whichever is more convenient (Ahmed; Q24).** The lead picks one in pure Go, so the engine builds without a C compiler.
- **The design of the engine and its twelve steps are approved (Ahmed, #240).**

## 2026-12-11: the bar for the group is to be better than the libvirt group

- **Decided (Ahmed):** the dev platform is a local development tool. Membership of `autark8s-dev` must give less than membership of the `libvirt` group does, which amounts to root. It does not have to withstand a hostile member in every respect.
- **How to apply (lead):** a finding against the root daemon is weighed against that bar. One that gives a member root, or the whole workstation's traffic, is fixed. One that lets a member disturb another member's environment may be accepted.
- **A gateway's prefix is capped at about /20 (Ahmed, on the lead's recommendation; #247).** A member could otherwise ask for a network as wide as `10.0.0.0/8` and, on a workstation that reaches private addresses through a default route or a full-tunnel VPN, take that traffic from every user. Found by the nightly security audit of 2026-12-11.
- **Not decided:** whether a workstation's administrator sets the ranges it allows.
- **Known and left (from the same audit):** a remove skips the owner check when the bridge is already missing; a routed domain's resolver sits on an unprivileged port, so another local user could listen there while the owner's DNS server is down; the daemon runs unconfined under SELinux.

## 2026-12-11: a server's base OS image is a file the person names

- **Decided (Ahmed, on the lead's recommendation; closes Q23):** `server create` takes the base OS image as a path. The engine fetches and keeps no images in the first iteration.
- **Cost (lead):** whoever calls the engine has an image on disk first. The repository's host tests already build one.
- **Left open (lead):** an image store can be added later beside the path form.

## 2026-12-11: what the engine's first step settled

- **Decided (the lead, in briefs to the worker on #254; Ahmed merged it):**
  - A repeated `namespace create` succeeds when the namespace already holds every gateway asked for.
  - Servers, vSwitches and services live at flat paths by provider ID, with the namespace as a field and a filter.
  - An error says whether the engine or the root daemon raised it.
  - The engine answers its version.
  - A namespace's addresses are given as gateways, `--gateway 198.51.100.1/24`.
  - The daemon is `autark8s-dev-engined`.
- **Not proven:** systemd starting the engine through its socket with the group. The live proof starts the engine through `sg`, because joining `autark8s-dev` takes effect only in a new login session. This bears on Q12.

## 2026-12-11: what the engine's servers step settled

- **The names are confirmed (Ahmed, #263):** `server create|ls|show|stop|start|rm`; the flags `--namespace`, `--name`, `--image`, `--memory-mib`, `--cpus`, `--address`, `--ssh-key`, `--mac`, `--resolver`; a drive as `--drive type=nvme|ssd|hdd,capacity_gib=,model=,serial=`; a server's files under `~/.local/state/autark8s-dev/servers/<id>/`.
- **Decided (the lead, in the brief; follows from design section 7, "an ordinary Linux image with the admins' SSH keys"):**
  - An image is a cloud disk image, qcow2 or raw, copied onto the server's first drive.
  - The address, the hostname and root's SSH keys reach the guest through cloud-init, so an image must carry cloud-init.
  - A VM is a transient systemd user unit, made on each start.
- **Known (review of #263):** logging out stops the user's units, and so every server, unless lingering is on. The engine does not turn it on. This bears on Q12.

## 2026-12-11: the install binds the dev platform's interfaces to firewalld's trusted zone, permanently

- **Decided (Ahmed, on the lead's recommendation; #266):** installing the dev platform adds `a8s+` to the `trusted` zone in firewalld's permanent configuration, once. Removing the dev platform takes it out.
- **Why:** a firewalld reload drops a runtime binding ([findings.md](findings.md)), and a running environment then breaks with no message.
- **Changes** the entry of 2026-12-10, "the network's rules need nothing to survive a reload": the daemon still keeps no state to restore from, but the install now writes one line of permanent firewall configuration.
- **Cost:** any interface named `a8s*` is trusted. Only root can make one.
- **Rejected:** a permanent binding per interface written by the daemon, which goes stale when a remove fails or the workstation restarts; re-applying after a reload, which a daemon that exits when idle cannot hear; rules of the daemon's own, which cannot override firewalld's reject.
- **The lead's call, in the brief:** the daemon no longer binds each interface. It refuses to create a network while the binding is missing and says how to add it, as it does for forwarding.

## 2026-12-11: a force reboot is `server reset`

- **Decided (Ahmed, on the worker's proposal; #269):** the command is `autark8s-dev server reset <id>`, the request `POST /v1/servers/{id}/reset`.
- **Why:** it is a provider's word for a hardware reset and QEMU's own. `restart` would suggest a clean reboot.
- **How it works (the lead, in the brief and after review):** QEMU resets the VM in place; when its control socket does not answer, the engine cuts the power and starts the server again. Stopping a server's unit is always a power cut, bounded at 5 seconds; a clean shutdown is asked of the guest first.

## 2026-12-11: the test laptop is shared, and one live proof runs at a time

- **Found:** two workers each started a live proof on the test laptop in the same second, and one's cleanup removed the other's install. The same afternoon the proofs' firewalld and Docker restarts very likely took down another project's containers there.
- **How to apply (lead):** one worker at a time has the laptop for a live proof. A run that reloads or restarts firewalld, restarts Docker, loads `br_netfilter` or reboots is cleared with the laptop's other users first.
- **In hand (#270):** both live proofs hold one lock for the whole run.

## 2026-12-11: the vSwitch commands' names

- **Confirmed (Ahmed, #281):** `vswitch create|ls|show|attach|detach|rm`; create takes `--namespace`, `--name`, `--vlan` and `--gateway`; attach and detach take the vSwitch's ID, then the server's.
- **Decided (the lead, in the brief; from design section 4):** the engine does not configure a guest for a vSwitch. A server tags the VLAN itself, as on real hardware.

## 2026-12-12: the workstation does not route between a network and its vSwitches

- **Found (live proof of #281):** a server that is not attached to a vSwitch reaches an attached server's vSwitch address, because the workstation holds both gateways and routes between them. A vSwitch was apart at layer 2 only.
- **Decided (Ahmed, on the lead's recommendation):** the workstation does not route between a namespace's bridge and its vSwitches, or between two vSwitches. The workstation itself still reaches every address.
- **Why:** a provider does not route a vSwitch's private subnet from the public network, so what worked on the dev platform could fail on real hardware.
- **Rejected:** leaving it as a recorded difference from a provider.
- **Replaced the same day:** see "a vSwitch's subnets are public, and the workstation routes them" below. The reason given here was wrong.

## 2026-12-12: a vSwitch's subnets are public, and the workstation routes them

- **Replaces:** "the workstation does not route between a network and its vSwitches", of the same day, and the rules #289 added for it.
- **What was wrong (the lead's error, found by Ahmed's question on how public ingress would work):** that decision took a vSwitch's subnets for private ones. In a project they are the public subnets the provider routes to the vSwitch, each with the provider's gateway, and a cluster's public addresses are blocks inside them (`docs/project/topology.md`, `vswitches/<name>.yaml`; `design/research/hetzner.md`). The private node network on the same VLAN has no gateway. The lead had not read the topology page before recommending the rule.
- **Decided (Ahmed):**
  - The workstation routes a vSwitch's subnets like a provider routes a public subnet: to and from a host's public address, another vSwitch, another namespace and the internet.
  - The drop rules of #289 are taken out. Its other parts stay: `rmmod br_netfilter` in the live proof, the stricter live checks, and the tests, turned to prove that a server off a vSwitch reaches a public address on it through the gateway.
  - #287 is not a fault. No issue is filed for a vSwitch's subnet reaching the internet, or for another namespace reaching a vSwitch.
- **Why:** with the rules, a host or a cluster off a vSwitch could not reach a public ingress on it, such as a remote writer reaching the central observability cluster. That works on real hardware.
- **How to apply:** before a rule that makes the dev platform's network stricter "as a provider is", read what a project declares for that part (`docs/project/`) and the provider research (`design/research/`), and name the page in the decision.
- **Not observed:** no cluster's ingress has run on the dev platform yet.

## 2026-12-12: step 6 waits until it is needed

- **Decided (Ahmed, on the lead's recommendation):** adding and removing a namespace's ranges after it exists is not built now. Step 7, DNS, is next, and a namespace's domains come with it.
- **Why:** a namespace takes every range at create, and removing and creating it again is cheap. Nothing coming up needs more: the first host install of a release candidate uses one range.
- **Comes back when:** someone grows a running environment across subnets.

## 2026-12-12: a service is a rootless Podman container

- **Decided (Ahmed, on the lead's recommendation; closes the "how" of Q10):** each service is a rootless Podman container on the host's network, run as a unit of the user's systemd session, with its image pinned by digest. The DNS service is BIND 9.20, which the spike proved with the pinned external-dns and cert-manager.
- **Why:** one way to run every service, the same version for everyone, and Renovate keeps the digests current.
- **Rejected:**
  - The distro's packages: versions differ per distro, and some services are packaged nowhere.
  - Our own Go code for each: fine for DNS alone, not for an ACME CA or S3.
- **Costs:** Podman becomes a requirement of the dev platform.
- **Not checked:** that a rootless container on the host's network binds a namespace's gateway address under SELinux. The first thing step 7 proves.

## 2026-12-12: the root daemon redirects DNS to a namespace's DNS service

- **Decided (Ahmed, on the lead's recommendation; closes Q11):** the root daemon gains one narrow request, with its removal: DNS arriving on a namespace's gateway address from its own network is redirected to that namespace's DNS service on a high port. Servers and clusters use the gateway as an ordinary resolver. The DNS service answers the namespace's `.internal` zones and forwards every other name to the workstation's resolvers.
- **Limits:** port 53 only, UDP and TCP; only to an address of the caller's own bridge and a port above 1023; only traffic entering from that network.
- **Why:** a resolver is on port 53, which the user cannot bind, and a host's `resolv.conf` and a Talos node's nameservers take no port.
- **Rejected:**
  - Giving everything an address and a port: nodes could not resolve the names at all.
  - Lowering the system's unprivileged port limit to 53: any user could then bind low ports.

## 2026-12-12: the module's design debt is paid before step 7

- **Decided (Ahmed):** the findings of the architecture review of `dev-platform/` (#295) are fixed before services are built.
- **Why (the lead's reading):** step 7 adds a new entity to the record, new requests to the root daemon and a second kind of unit, and each would copy what the review found duplicated.

## 2026-12-12: no IPv6 is a limit of scope, not a security rule

- **Said (Ahmed):** the dev platform's lack of IPv6 is a limitation due to scope, not a security rule.
- **How to apply (the lead's reading):** a gap or an asymmetry in what the workstation does with a network's IPv6 is not a security finding. It is judged by whether it confuses someone or breaks IPv4. Forged IPv4 sources stay a security rule.

## 2026-12-12: the root daemon's ownership rules, where its requests disagreed

- **Decided (Ahmed, on the lead's recommendation, from the table of today's behaviour made for #295):**
  - **Root and another user's uplink:** root may remove another user's uplink, and may not create one over another user's tap. Both stay.
  - **A leftover VLAN interface:** creating a vSwitch replaces an empty, unmarked interface of its name only when its parent is the network's bridge. On another parent the request is refused.
  - **A tap moved to another bridge:** removing a network leaves a tap of the daemon's that sits on another bridge, as the uplink requests do. The rest of the network is removed.
  - **Removing a domain on a network that does not exist** answers success, so every removal can be repeated.
- **Why:** one rule answers whose an interface is, for every request. Where requests disagreed, the stricter answer was taken; the group must give less than root.

## 2026-12-12: the group is one trust domain

- **Decided (Ahmed):** the security boundary of the dev platform is between the group `autark8s-dev` and root. Members of the group are not guarded from each other, as with the `docker` and `libvirt` groups.
- **What ownership by user is for:** it keeps two users, or two engines, from taking or removing each other's network by accident, and it lets a user's QEMU open its tap. It is not a security rule.
- **How to apply:**
  - A case where one member affects what another member made is not a security finding. Judge it as a fault only if it can happen by accident.
  - A case where a member changes something the root daemon did not make, or gains what only root has, is a security finding.
  - A live proof does not need a second unprivileged user.
- **Not filed:** removing a network whose bridge is gone deletes other users' detached taps and the network's table (`dev-platform/internal/netd/manager.go`, `RemoveNetwork`). It needs root to have deleted the bridge by hand, and it is within the group.

## 2026-12-12: two more pieces of design debt before step 7, then no more from old reviews

- **Decided (Ahmed, on the lead's recommendation):** the second architecture review on #295 (of `main` at `6e9a8bd`) is paid in two pieces before step 7:
  - **Image intake, in the engine:** one function owns "take a private copy, check exactly those bytes, copy from them"; the first read of an image runs before the engine's lock is taken, so `CheckLimit` goes; the file-copy code leaves `servers.go`.
  - **Names:** the root daemon recognises its interfaces through `protocol`, and the rule for a leftover bridge has one home.
- **Rule:** after these, debt from a review of an older commit is not paid before step 7. The next architecture review runs on `main` once step 7 is in.

## 2026-12-12: the seed that stays attached is a minor difference

- **Decided (Ahmed):** the cloud-init seed a server keeps attached is noted as a minor difference from a provider's server. Nothing detaches it for now.
- **Revisit when:** a system installed on a server runs cloud-init and is changed by the seed.

## 2026-12-12: a host install on the dev platform uses the serial console

- **Decided (Ahmed, through the host work's coordinator, and confirmed to the lead):** a host install on a dev platform server passes the serial console to the installer and to the installed system, so the install and every boot, the passphrase prompt included, show in the server's console log:

  ```sh
  autark8s-ansible install <host> --apply -- \
    -e 'install_installer_args=console=ttyS0,115200n8' \
    -e 'install_system_args=console=tty0 console=ttyS0,115200n8'
  ```

- **Scope:** the dev platform only. It is not a default of the platform.

## 2026-12-12: a cluster spike after DNS, and a registry among the services

- **Decided (Ahmed, on the lead's recommendation):** after step 7 (services and DNS), a spike brings up two hosts and one small cluster on the dev platform, with a real outside party wherever a service does not exist yet. The remaining services are built in the order the spike shows.
  - **Why:** nothing above the host layer has run on the dev platform: Talos nodes nested in host VMs, the cluster's network, the size of a fixture. The earlier order met these last.
- **Decided (Ahmed):** one of the services is an OCI registry, which serves the platform to Flux. Closes Q15.
- **Decided (Ahmed):** the `rfc2136` DNS variant, the issuer's ACME server and CA bundle as settings, and trust for a private CA are additions to autark8s, not parts of the dev platform. They are tracked as the platform's own issues.
- **Not decided:** which software the registry is, and whether it also mirrors the public registries.

## 2026-12-13: three unpushed commits were redone once

- **Decided (Ahmed, on the lead's recommendation):** on #370 a worker redid three local commits that had never been pushed, because one of them held a test without its code and the pre-push hook tests every commit. The final tree is the same.
- **Scope:** this one case. The rule stays: commits are not rewritten, unpushed ones included, and a hook is not skipped.

## 2026-12-13: IPv6 stays out

- **Decided (Ahmed, on the lead's recommendation):** the dev platform stays IPv4 only, and the root daemon keeps dropping the IPv6 a network forwards. Supporting IPv6 was weighed against that and not taken: autark8s configures no IPv6 on hosts or clusters, so nothing would use it.
- **Revisit when:** autark8s gains IPv6 for hosts or clusters.

## 2026-12-13: the names of the services step

- **Decided (Ahmed, on the lead's proposal, [issue 377](https://github.com/a-h-i/autark8s/issues/377)):**
  - Services: `autark8s-dev service start|stop|ls|rm|show <service> --namespace <ns>`, one set of verbs for every service, not a command per service.
  - Zones: `autark8s-dev zone add|rm|ls <name> --namespace <ns>`.
  - The engine generates a namespace's TSIG key. `service show dns` prints it.

## 2026-12-13: every namespace has its DNS server

- **Decided (Ahmed):** the engine always starts the DNS service for a namespace, and every server's seed names the namespace's gateway as its resolver. The lead had proposed choosing the resolver by whether the service existed when the server was created; that made the order of commands matter, and this does not.
- **What follows:**
  - Podman and the pinned BIND image are needed to create a namespace. The first create pulls the image; with no network and no image, it fails and says why.
  - The DNS service is made with its namespace and removed with it. It cannot be removed on its own.
  - The root daemon gains one request, the DNS redirect to the service's port, kept in a table of its own that a network's re-render does not touch (the lead's proposal; the design above depends on it).
- **Decided (the lead):** a service is addressed by namespace and kind, with no ID. The TSIG secret is shown only by `service show`. BIND forwards other names to the workstation's local resolver, and an empty `internal` zone keeps a name from looping; a namespace's servers resolve no `.internal` name but their own namespace's. No control channel: a zone change reloads BIND by signal, or restarts it. Zones are unique across namespaces.

## 2026-12-13: the serial console arguments are given as JSON

- **Correction to the decision of 2026-12-12:** the second argument there is split by Ansible at its space. A host install on the dev platform passes `-e 'install_installer_args=console=ttyS0,115200n8' -e '{"install_system_args": "console=tty0 console=ttyS0,115200n8"}'`. Found by the rc.4 trial.

## 2026-12-13: the cluster spike uses no real credentials and no certificates

- **Decided (Ahmed, on the lead's recommendation), for the spike of step 8 (#403):**
  - **No real credentials.** The Git host is a throwaway repository served over SSH from the workstation. OpenTofu's state is on local disk, if the roots allow it. The platform comes from the public registry.
  - **No certificates.** A public CA issues nothing for an `.internal` name, and a real domain would bring in a real DNS provider in place of the dev platform's DNS service. The spike runs without certificates and records what breaks.
- **The lead's call:** the spike's project is a new one made by `autark8s init`, as a stranger's would be, with two hosts and one cluster.

## 2026-12-13: correction, the pre-push hook checks the tip only

- **Corrects** the entry "three unpushed commits were redone once" above. Its reason was wrong: the hook checked only the tip of each pushed branch, then as now (#396 showed it; only the hook's header and the docs said "each commit"). The redo was not needed. The rule it left in place is unchanged: commits are not rewritten, and a hook is not skipped.

## 2026-12-13: on the test laptop the pre-push hook is off

- **Decided (Ahmed):** on the shared test laptop the pre-push hook is turned off with the git config key `autark8s.prePush` (#396), for the user. Workers there run the check that covers their change, push, and read the pull request's checks before they report.
  - **Why:** three hooks at once, each using every core, took the laptop to a load of 105. CI runs the same checks on every pull request.
- **Decided (Ahmed):** the key's name is `autark8s.prePush`, with the value `off`.
