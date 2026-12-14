# The dev platform: design as it stands

## 1. The interface is a local provider

The dev platform is a local provider of dedicated servers. A person drives it through a CLI the way they drive Docker: create, list, stop, start and remove. It knows nothing of autark8s projects, and has no file of its own that describes an environment.

How a project runs on it:

1. **Order the project's hardware.** Create a namespace, each host of the project's topology as a server, and its vSwitches, with the hardware and addresses the host files declare.
2. **Use autark8s as on real hosts:** render cluster vars, run the OpenTofu roots, bootstrap clusters.
3. **Reach every public ingress from the workstation** under the domain name the project's clusters declare.

**An end-to-end test is a script** of CLI commands that repeats what the project's host files say, followed by the ordinary autark8s commands. The script and the host files can drift apart; that is accepted for the first iteration.

**First target:** the whole fixture project, with any number of clusters.

**Who uses it:** the platform's developers, and people evaluating autark8s. An evaluator brings a project of their own; it does not need the fixture's hosts. autark8s needs little memory or CPU, so a project of 4 GiB hosts runs on a workstation.

## 2. The engine interface

The dev platform works through one engine interface. The local engine is its first implementation, and the only one in the first iteration. The engine's protocol is the interface; the CLI is a thin, complete client of it.

What the engine holds:

| Thing     | What it is                                                                                                                                                                                                                         | What is done to it                                                        |
| --------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| Namespace | One environment, apart from every other: its network, servers, vSwitches and services                                                                                                                                              | Create, list, remove; add and remove an address range or a domain         |
| Server    | A local VM that stands in for a provider's dedicated server: hardware, base OS and addresses in, a provider ID out                                                                                                                 | Create, list, stop, start, force-reboot, remove                           |
| vSwitch   | A provider's virtual switch: a VLAN and the public subnets the provider routes to it in, a provider ID out                                                                                                                         | Create, list, remove; attach and detach a server                          |
| Service   | A stand-in for an outside party (section 7), of one namespace, named by its namespace and kind: an endpoint and credentials out                                                                                                    | List, stop, start; the DNS service is made and removed with its namespace |
| CA        | A user's root, which the root daemon makes and keeps no key of, and the engine's intermediate under it, both limited to `.internal` names and the allowed address ranges; the workstation trusts the root with no step by the user | Read; removed only on request                                             |

- **Things live as Docker's containers do.** A server or a service exists until it is removed or pruned, and a listing shows what exists.
- **A namespace's ranges and domains come and go over its life.** They are not declared at once.
- **Removing a namespace removes everything in it** and touches no other namespace.
- **Two namespaces cannot use the same address range or the same domain at once.** The workstation routes both ranges, and sends a domain to one resolver.
- **Split DNS:** names under a namespace's domains resolve through its DNS service; every other name resolves as the workstation does today.

## 3. Hosts

A host VM presents what its host file declares.

- **Memory and CPUs** as declared. Memory is taken from the workstation only when touched, so the workstation is overcommitted.
- **Drives** by type, model, serial and capacity, as sparse files: NVMe, SATA SSD and HDD. QEMU gives an NVMe drive a model and a serial, and a SATA drive a model, a serial and a rotation rate; the guest then shows the ID a host file carries, and the right type. Tried: [findings.md](findings.md).
- **The uplink** with the MAC address the host file declares.
- **The first-boot seed stays attached.** A server reads its SSH key and its address on first boot from a small read-only CD-ROM (cloud-init's NoCloud), and the engine never detaches it. A provider's server has no such drive: a minor difference. A system installed later that runs cloud-init could read it again.
- **Size is not what matters.** A fixture's hosts can be small, as long as each fits a couple of nodes.
- **Fixtures are small.** Maintainers do not run 128 GiB hosts for local fixtures and end-to-end tests. The fixtures the dev platform runs declare small hosts, sized for a workstation; fidelity comes from the mechanisms in the list below, not from size.

What must be real, because autark8s has mechanisms of its own there: the vSwitch, HAProxy routing to the Kubernetes and Talos APIs, mixed drive types that become arrays and are encrypted, and every remote writer reaching a central observability cluster.

## 4. The network

The engine plays the provider.

- **One bridge on the workstation is the provider's network.** Each host VM's uplink is a tap on it. The root daemon creates the bridge and the taps; the taps belong to the user, so the VMs run without root.
- **The workstation holds the gateways:** the gateway of each host's public address, and the gateway of each vSwitch subnet on a VLAN interface of the bridge with the vSwitch's VLAN ID. The hosts tag the VLAN themselves, as on real hardware.
- **A vSwitch's subnets are public, and the workstation routes them.** They are the `subnets` of a project's vSwitch file ([topology.md](../../../docs/project/topology.md)): blocks the provider routes to the vSwitch, each with the provider's gateway, where a cluster's public addresses live. The workstation is that provider:
  - It routes between a vSwitch's subnet and a host's public address, another vSwitch, another namespace and the internet, as the internet does. A cluster's ingress is reached that way from a host or a cluster that is not on its vSwitch.
  - It drops none of that: a vSwitch is not made "private" by a rule ([decisions.md](decisions.md), "A vSwitch's subnets are public, and the workstation routes them").
- **What is private on a vSwitch has no gateway.** A cluster's node network is on the same VLAN with no address of the workstation in it, so nothing routes to it and a server that is not attached cannot reach it. The dev platform needs no rule for that, and a vSwitch is given no private subnet.
- **So the workstation reaches every address directly:** a host, a load balancer address on the vSwitch, an API through a host's HAProxy. No port is forwarded. DNS does the rest.
- **Outbound traffic** from the hosts is NATed to the internet, for packages and images.
- **The bridge is VLAN-aware.** A host's tap carries a vSwitch's VLAN only once the host is attached to that vSwitch.
- **The workstation's firewall is left in charge.** The install puts the root daemon's interfaces in firewalld's `trusted` zone (below); the root daemon adds its masquerade rule in a table of its own, and adds an exception to Docker's `DOCKER-USER` chain where Docker is installed, since Docker drops what other bridges forward.
- **Each network belongs to the user who made it.** The root daemon refuses another user's request on it.
- **A host cannot forge its source address on traffic that leaves its network:** the workstation drops a packet it would route out of a network whose source is outside that network's ranges.
- **No IPv6 leaves a network through the workstation:** a network has no IPv6 range, so the workstation drops IPv6 it would route out of one. IPv6 to the workstation itself stays. This is a limit of scope, not a security rule: IPv6 is not supported yet.
- **Between the VMs of one network nothing is judged:** every source and both IP families pass, as on a provider's switch, whether or not `br_netfilter` is loaded.
- **The rules outlast a firewalld reload and a Docker restart,** with nothing put back. For the reload this rests on one line of firewalld's permanent configuration, which the install adds and the removal takes out: the interfaces named `a8s*` are in the `trusted` zone. Tried: [findings.md](findings.md).
- **Forwarding must already be on.** The root daemon does not turn it on; it refuses to create a network while it is off.
- **Only allow-listed ranges.** The root daemon refuses a project whose addresses are outside the documentation and private ranges, or that overlap a route the workstation already has.

Tried on one workstation: [findings.md](findings.md).

**The root daemon's requests, all of them:**

| Request                | Does                                                                                                                                                                                     | Limit it checks                                                     |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------- |
| Create a network       | The bridge with the hosts' gateway address, its firewall zone and its NAT                                                                                                                | A name of its own; a range on the allow-list that overlaps no route |
| Create a host's uplink | A tap on the bridge, owned by the calling user                                                                                                                                           | Only on a bridge it made                                            |
| Create a vSwitch       | A VLAN interface of the bridge with each subnet's gateway                                                                                                                                | A VLAN ID in the provider's range; ranges as above                  |
| Attach, detach         | Adds or removes a vSwitch's VLAN on a host's tap                                                                                                                                         | Only its own taps and vSwitches                                     |
| Route a domain         | Sends one domain's names to the local DNS server                                                                                                                                         | Only `.internal` domains; only a resolver address on its own bridge |
| Remove a domain        | Stops sending one domain's names to the local DNS server                                                                                                                                 | Only `.internal` domains; only on its own bridge                    |
| Redirect DNS           | Sends DNS on the gateway's port 53, from the network, to the DNS service                                                                                                                 | Only to an address of its own bridge, on a port of 1024 or above    |
| Remove the redirect    | Stops redirecting the network's DNS                                                                                                                                                      | Only on its own bridge                                              |
| Remove a host's uplink | The tap, detached from every vSwitch first                                                                                                                                               | Only its own taps; not while a VM holds the tap open                |
| Remove a vSwitch       | The VLAN interface, its gateways and every host's attachment to it                                                                                                                       | Only its own vSwitches                                              |
| Change the ranges      | A repeated create sets a network's or a vSwitch's gateways to its list                                                                                                                   | Each added range as above; not the gateway of the domains' resolver |
| Remove a network       | Everything the requests above made for it                                                                                                                                                | Only what it made                                                   |
| Make a root            | Makes the caller's root CA, in place of their last one, signs an intermediate with it for the engine's key, and puts the root in the system trust store; the root's key is never written | One ECDSA P-256 public key, and nothing else from the caller        |
| Read a root            | Answers the caller's root in the system trust store                                                                                                                                      | Only the caller's own                                               |
| Untrust a root         | Takes the caller's root CA out of the system trust store                                                                                                                                 | Only the caller's own                                               |

## 5. How clusters use the local DNS and CA

These are additions to autark8s itself, tracked as the platform's own work. The dev platform only uses them. No chart is modified.

- **DNS:** a third DNS provider variant, `rfc2136`, beside `route53` and `azure-dns`, for external-dns and for the certificate issuer's DNS-01 solver. Both tools speak RFC 2136 with TSIG.
- **Certificates:** the issuer's ACME server and CA bundle become settings. `caBundle` is a field of the ClusterIssuer, which is the platform's own manifest.
- **cert-manager resolves through the local DNS server:** its recursive nameservers become a setting of the variant. With the cluster's DNS it cannot find an `.internal` zone, and the challenge never completes.
- **The same variant for the cluster's API records:** the OpenTofu root writes them through its own DNS provider list, which gets `rfc2136` too.
- **A project's private CA is trusted by whatever calls the identity provider:** the Kubernetes API server, Grafana, and kubelogin through the kubeconfig. The platform has no setting for it today.
- **A platform feature, not a dev-only one:** an adopter with their own DNS server and a private CA uses the same variant and the same settings.

Tried against the pinned cert-manager and external-dns, outside Flux: [findings.md](findings.md). The issuer is named `acme-dns01` in every project, with its ACME server and CA bundle as settings; the platform calls it `letsencrypt-dns01` today.

## 6. Components

The dev platform is a collection of small tools. Each does one thing.

- **Daemons on Unix domain sockets.** A daemon does a narrow set of things and listens on a Unix domain socket. Access is limited to members of the Linux group `autark8s-dev`.
- **The group is one trust domain.** The security boundary is between the group and root: membership gives less than root. The members are not guarded from each other, as with the `docker` and `libvirt` groups. The root daemon records who made a network so that two users do not take or remove each other's by accident, and gives each tap to its user so that their QEMU can open it.
- **One privileged daemon.** The parts that need root live in one small daemon, and only that daemon runs as root. Everything else in the local engine runs without it. It is the one place where limits and safety are enforced.
- **Narrow verbs.** The root daemon takes requests such as "create a bridge" or "route this domain to that resolver", never commands, and checks each one's limits itself: only interfaces it named, only `.internal` domains, only address ranges on an allow-list.
- **systemd owns the sockets.** Socket activation creates each socket with its group and mode, and the root daemon runs only while a request is open.
- **One versioned protocol,** defined once: HTTP with JSON over the socket, versioned by path, with its types in one Go package. The engine side is a daemon, not a library the CLI links.
- **The engine daemon runs as the user.** It keeps a durable record of every namespace, server, vSwitch and service in SQLite, with the drives and each service's data as files beside it.
- **systemd keeps the VMs and services running.** The engine starts each as a unit of the user's systemd session, so a restart or an upgrade of the engine stops nothing, and logs go to the journal.
- **A namespace is one network of the root daemon.** Before the engine starts anything in a namespace it asks the root daemon for the namespace's network again; every such request is safe to repeat.
- **After the workstation restarts,** servers and services exist and are stopped, and the network is made again when one is started.
- **A CLI** operates the engine.
- **A web server** shows the platform's state. It is one more component, and it uses the same interface the CLI uses.

## 7. The outside parties the engine stands in for

A project talks to parties outside itself. The engine provides a stand-in for each, reachable under an `.internal` name.

| Outside party          | Stand-in                                                                   | Why a project needs it                                          |
| ---------------------- | -------------------------------------------------------------------------- | --------------------------------------------------------------- |
| The provider           | The engine's own verbs, through its CLI: force reboot, attach to a vSwitch | Recovering a stuck host or a failed install; the vSwitch        |
| The Git host           | A local Git service                                                        | Flux syncs each cluster from the project's repository           |
| The DNS provider       | The local DNS server, with TSIG dynamic updates                            | external-dns and the issuer's DNS-01 solver                     |
| The public CA          | The local ACME CA                                                          | Certificates for every ingress                                  |
| Object storage         | An S3 stand-in, named by the project's `state.endpoint`                    | The OpenTofu state bucket and the observability stack's buckets |
| The container registry | A local OCI registry                                                       | Flux takes the platform as an OCI artifact                      |
| The identity provider  | A mock OIDC server, with claims per user from a config file                | Sign-in to the clusters, Grafana, Radar, OpenBao and Forgejo    |

**autark8s needs a flow that assumes no provider.** It assumes only that the adopter can reach the machine over SSH, on whatever Linux it runs. From there autark8s starts the install itself: it `kexec`s into the installer, as the install already does from a rescue system, and where `kexec` is refused it boots the installer once through a one-shot GRUB or `BootNext` entry. Describing the host, installing it, recreating and retiring it all follow that flow. `autark8s-robot` is a convenience for Hetzner on top of it, not the flow itself, and the dev platform does not run it. The runbooks do not have this flow yet: issue #76, and [findings.md](findings.md).

**Recovery needs no rescue system on the dev platform.** A provider offers a reset and a boot into a system running from memory, for a server that is stuck or whose install failed. On the dev platform a stuck server is force-rebooted, or removed and created again with its base OS, which is what a provider's reinstall does. A rescue system is not in the first iteration.

**The dev platform runs the provider-neutral flow only:**

- **Install:** a host VM boots an ordinary Linux image with the admins' SSH keys, and autark8s takes over through SSH. No rescue is involved.
- **Recovery:** the engine's CLI force-reboots a host, as a person, a panel or a BMC would, or removes it and creates it again.
- **vSwitch:** the engine's CLI attaches a host to a vSwitch. Until then the host's uplink does not carry that VLAN.

Creating a project's servers on the dev platform is ordering its hardware: the servers exist and run an ordinary Linux reached over SSH, and nothing is installed or attached to a vSwitch yet. From there the documented path runs unchanged.

**One private CA stands behind every HTTPS stand-in: a root with no key, and the engine's intermediate.** The root daemon makes the user's root, signs one intermediate with it for the engine's key, puts the root in the workstation's trust store and drops the root's key. Both are limited to `.internal` names and the allowed address ranges, for server authentication only, so the intermediate can sign for nothing else. The engine signs the certificate of each HTTPS service it starts with the intermediate, and each service serves a chain of two; one CA per namespace, signed by the engine, is the one its ACME service issues under. What trusts it then, and what does not: [findings.md](findings.md), "A private root in the system trust store, tried" and "The chain of two, tried".

**Every stand-in but the provider is a service of one namespace.** It listens on that namespace's gateway address, the only address of the workstation its servers reach.

- **A service is a rootless Podman container** on the host's network, run as a unit of the user's systemd session, with its image pinned by digest.
- **The DNS service is the namespace's resolver.** It is BIND, on a high port of the gateway address; the root daemon redirects DNS arriving on that address from the namespace's network to it. It answers the namespace's `.internal` zones and forwards every other name to the workstation's resolvers.
- **Every namespace has its DNS service,** made, started and removed with it, and a new server's resolver is its namespace's gateway. A server resolves only its own namespace's `.internal` names: the service answers the rest of `internal` itself, so namespaces stay apart and no query loops back through the workstation.
- **A zone belongs to one namespace,** and the workstation resolves it through systemd-resolved. Records change only through TSIG dynamic updates, with the namespace's key.
- **The Git service is Soft Serve,** over SSH only, on port 2222 of the namespace's first gateway. It holds the repositories a person adds to the namespace by name, and a person pushes to one as to any remote: `ssh://git@<gateway>:2222/<name>.git`.
- **The Git service starts on demand,** by `service start git --namespace <ns>`, not with every namespace: creating a namespace pulls no image for it. `service rm git` removes it with its repositories, and removing the namespace removes it too.
- **The Git service is never open.** Anonymous and keyless access are off from its first start. The engine drives it over SSH with an admin key of its own, kept in its record, and keeps its users, repositories and access in line with that record.
- **A Git key belongs to one namespace,** registered as read or write, and applies to every repository of that namespace: a person's own key and a cluster's image automation key write, a cluster's deploy key reads. The service's host key outlasts a restart, and `service show git` prints its `known_hosts` line.

**What the OIDC stand-in must do,** from the platform's settings: the authorization code flow with PKCE; a public client for `kubectl` through kubelogin, and clients for Grafana, Radar, OpenBao and Forgejo; the claims `preferred_username`, `roles` as a list, `email` and `email_verified`; a userinfo endpoint; at least an admin, a developer and a user with no role, since a token without a group is refused.

## 8. The pieces

Which pieces are in the first iteration is proposed, not decided (Q9). The steps below are approved; the order of the services in step 9 comes from the cluster spike, step 8 ([decisions.md](decisions.md), "The engine's design and its steps").

| Piece         | Does one thing                                                                                                                                                        | First iteration |
| ------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------- |
| Root daemon   | The workstation's network for a project: bridge, taps, VLAN interfaces, gateways, NAT, the resolver's route; a user's root CA, made and put in the system trust store | Yes             |
| Engine daemon | Holds the record of namespaces, servers, vSwitches and services; starts and stops them as the user; speaks the protocol                                               | Yes             |
| DNS server    | Authoritative for the project's `.internal` zones                                                                                                                     | Yes             |
| ACME CA       | step-ca: issues certificates to a namespace's clusters, under a CA the engine's intermediate signs                                                                    | Yes             |
| S3 stand-in   | Buckets for state and observability                                                                                                                                   | Yes             |
| Git service   | Hosts the repositories Flux syncs from and image automation pushes to                                                                                                 | Yes             |
| OCI registry  | Serves the platform, as an OCI artifact, to Flux                                                                                                                      | Yes             |
| CLI           | Operates the engine                                                                                                                                                   | Yes             |
| Web server    | Shows the platform's state                                                                                                                                            | Later           |
| OIDC stand-in | A ready-made mock OIDC server; one issuer, a signing key of the engine's                                                                                              | Yes             |

Written in Go, like the `autark8s` CLI, as a module of its own in `dev-platform/`, on one shared protocol package. The root daemon is `autark8s-dev-netd`, on the socket `/run/autark8s-dev/net.sock` (#208). The daemons are systemd units: the root daemon a system unit, the rest user units.

**The engine is built in steps,** each one usable when it lands:

1. The root daemon removes a routed domain, a host's uplink, a vSwitch and an address range.
2. The engine daemon, its record, the protocol and the CLI, with namespaces only.
3. Servers: create, list and remove, with their drives and uplink; stop and start through systemd.
4. Force reboot.
5. vSwitches, with attach and detach.
6. A namespace's ranges, added and removed. Not built until it is needed.
7. Services, and the first one: DNS, with a namespace's domains, the resolver the servers use and split DNS on the workstation.
8. A cluster spike: two hosts and one small cluster, with a real outside party wherever a service does not exist yet. It builds nothing that stays; it shows what the Kubernetes layer needs, and the order of the services after it.
9. The remaining services, in the order the spike gives. They are the OCI registry, the Git service, the S3 service, the CA root and the ACME service, and the OIDC service.
10. An end-to-end script that brings up the fixture project.
