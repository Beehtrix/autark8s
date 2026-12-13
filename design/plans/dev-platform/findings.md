# The dev platform: findings

Facts looked up or tried for the plan, each with where it came from.

## The OIDC stand-in (2026-12-06)

Ahmed's rule: name an OIDC library if the effort is small, it can imitate variable claim shapes, and it needs little code of ours; otherwise Keycloak.

- **`zitadel/oidc` (Go), the provider package `pkg/op`:** it can put any claim in a token, per client. But a provider needs a storage of our own with about 22 methods (auth requests, codes, tokens, keys, clients, claims) and a login page, which the library leaves out. Its own example storage is about 60 KB of Go across six files. Source: the library's documentation through Context7, and the sizes of `example/server/storage` in its repository.
- **So the library route fails the rule:** the claims are flexible, the code is not little.
- **`navikt/mock-oauth2-server`:** a ready-made OIDC server for tests. MIT, active (last push 2026-11-30), runs standalone as a container (`ghcr.io/navikt/mock-oauth2-server`). Its README lists the authorization code flow with PKCE, and claims set per request from a JSON config, including in the ID token. It runs on the JVM. Source: its README.
- **Not checked for either:** serving the issuer over HTTPS with a certificate from the local CA, which the API server requires; kubelogin against it; a userinfo endpoint with the same claims.

## The mock OIDC server, tried (2026-12-06)

A spike on the workstation, in a temp folder: `ghcr.io/navikt/mock-oauth2-server:6.1.1` in a container, with a JSON config.

- **HTTPS with our own certificate works.** A PKCS12 keystore made from a throwaway CA, named in the config's `httpServer.ssl`. The discovery document names an `https` issuer. The server answered 2 seconds after start and held about 240 MB.
- **kubelogin works against it.** The pinned kubelogin (1.36.5) signed in through the authorization code flow with PKCE, trusting the throwaway CA, with `curl` playing the browser at the login page.
- **Claims come from the config, by the user name typed at the login page.** Three users in one config: one with `roles: [admin]`, one with `roles: [developer]`, one with no `roles` claim. Each ID token carried `iss`, `aud` (the client's ID), `preferred_username`, `roles` as a list, `email` and `email_verified` as configured.
- **The token is signed with RS256,** and its signature verifies against the server's JWKS.
- **The userinfo endpoint returns the same claims** for an access token from the web flow.
- **PKCE is enforced:** a token request with a wrong verifier got HTTP 400.

What it does not do, by design: it knows no clients and no passwords. Any client ID and any redirect address are accepted, and the login page takes a user name only.

Not tried: a Kubernetes API server accepting its tokens, Grafana's sign-in against it, and whether its signing key survives a restart.

## The rescue step in the documented path (2026-12-08)

- **The runbooks reach a host's rescue only through Robot.** `docs/procedures/describe-a-host.md` boots it with `autark8s-robot host rescue <ip> --reset`, and `docs/runbooks/retire-a-host.md` and `recreate-a-host.md` do the same. A host outside Hetzner has no documented way into rescue. Needed: the same steps with no provider specifics, assuming only that the adopter gets the machine into rescue and reaches it over SSH.
- **A lead to verify, not checked:** OpenStack's `sushy-tools` emulates a Redfish BMC for libvirt VMs, which a Redfish stand-in could build on.

## RFC 2136 and `caBundle` at the pinned versions, tried (2026-12-10)

A spike on the workstation, without root: a `kind` cluster, BIND 9.20 taking TSIG updates for `dev.internal`, Pebble as a private ACME CA, and the pinned external-dns (chart 1.24.0, app 0.24.0) and cert-manager (v1.21.3). Upstream sources read at the pinned tags.

- **All three assumptions hold, live.** One Ingress got its record from external-dns and a certificate through DNS-01 from the private CA, which chained to the private root. Deleting the Ingress removed the record.
- **external-dns:** `provider.name: rfc2136`, with the server, port, zone, key name and algorithm as flags. The TSIG secret comes from a Secret through the environment variable `EXTERNAL_DNS_RFC2136_TSIG_SECRET`. The port has no default.
- **external-dns needs `--rfc2136-axfr`** for the platform's `policy: sync`, so the DNS server must allow zone transfers to the key, not only updates. Without `--rfc2136-min-ttl` records have TTL 0.
- **cert-manager:** the solver is `dns01.rfc2136`, with `nameserver`, `tsigKeyName`, `tsigAlgorithm` and `tsigSecretSecretRef`. Its default algorithm is MD5, and it spells them differently from external-dns (`HMACSHA256` against `hmac-sha256`). SHA-256 and SHA-512 are in both.
- **`caBundle` on an ACME issuer is inline only:** base64 of the PEM, no reference to a Secret.
- **cert-manager must be told where to resolve the zone.** It looks up the zone's SOA before presenting a challenge, by default through the cluster's DNS, which does not know `.internal`: the challenge stayed pending. It was issued once the chart values `dns01RecursiveNameservers` and `dns01RecursiveNameserversOnly` pointed at the local DNS server. cert-manager must also resolve the CA's name, and the CA must resolve the zone.
- **Nothing in the platform refuses a third variant:** the check `dns-provider`, the chart's schema and the component registry all take one.
- **What the platform must change:**
  - The issuer's server is fixed to Let's Encrypt and has no `caBundle` (`kubernetes/configs/letsencrypt-dns01/clusterissuer.yaml`).
  - The apps' Certificates name the issuer `letsencrypt-dns01` (Radar, Forgejo, the observability stack).
  - The cert-manager HelmRelease has no provider variants, and the nameserver values belong to it.
  - `autark8s add cluster:tofu --dns` allows only `route53` and `azure-dns` for the cluster's API records (`cli/internal/project/tofu.go`).

Not tried: the platform's `gateway-httproute` source with this provider; the variant under Flux with substitution and a SOPS Secret; Cilium's network policies toward an address on the dev platform's bridge; step-ca as the CA.

## The mock OIDC server against an API server and Grafana, tried (2026-12-10)

A spike on the workstation, without root: the mock server 6.1.1 over HTTPS from a throwaway CA, a `kind` cluster at Kubernetes v1.37.0 with the authentication config the platform's Talos patch renders, the pinned kubelogin (1.36.5), and Grafana 13.4.0 with the platform's generic OAuth settings.

- **The API server accepts its tokens.** The admin lists nodes, the developer is read-only, and a user with no `roles` claim is refused.
- **Grafana signs in against it,** and maps `roles` as the platform configures: Admin, Viewer, and no sign-in without a role.
- **The signing key needs a setting.** The image bundles five RSA keys, which are public, and hands them to issuers in the order they are first asked. `tokenProvider.keyProvider.initialKeys` sets one key of our own, which survives a restart for the first issuer only. So: one issuer per server, with a key the engine generates.
- **A changed key needs no restart of the cluster:** the API server fetches the JWKS again and refuses the old tokens.
- **The platform has no setting for trusting a private CA,** for any issuer with a private certificate:
  - The authenticator the Talos patch renders has no `certificateAuthority`, and at Talos v1.14.7 the API server's pod does not mount the node's trusted roots.
  - Grafana's OAuth settings carry no CA.
  - `autark8s-kubeconfig` passes kubelogin no CA for the issuer. The spike used `SSL_CERT_FILE`.

Not tried: a Talos control plane (the API server ran on `kind`, whose pod sees the node's roots); Radar, OpenBao and Forgejo.

## Drive identity in QEMU, tried (2026-12-10)

A spike on the workstation, without root: QEMU 11.1.3 with KVM, the Debian guest of the host VM test, two NVMe and three SATA drives as 8 TiB sparse files, and the repository's own probe run in the guest.

- **The guest shows the names a host file carries:** `nvme-<model>_<serial>` and `ata-<model>_<serial>` under `/dev/disk/by-id`. The probe wrote the right type, model and capacity for each drive.
- **A SATA SSD needs `rotation_rate=1`.** Without a rotation rate a SATA drive reads as rotational, and the probe writes `hdd`. An HDD takes its rate in rpm.
- **A SATA WWN can be set;** an NVMe drive's EUI-64, NGUID and UUID cannot: the kernel discards them for QEMU's controller. The probe skips both kinds of name, so nothing follows for a host file.
- **Sparse files work:** 8 TiB per drive, far above the free space, booted and showed the declared size.
- **The arguments:** `-device nvme,serial=…` with `-device nvme-ns` and a `model` on the controller; `-device ide-hd,model=…,serial=…,rotation_rate=…` on an AHCI bus.

Not tried: an install and the storage role on these drives; booting through UEFI from them; SMART.

## The network model, tried (2026-12-10)

A spike on the workstation (Fedora 45, NetworkManager, firewalld, systemd-resolved, Docker): root commands run once by hand, then two host VMs started without root on the Debian guest of the host VM test, with the fixture's addresses.

- **The model works as designed.** One VLAN-aware bridge holding the hosts' gateway (`198.51.100.1/24`), one tap per host owned by the user, and a VLAN interface of the bridge holding the vSwitch's gateway (`192.0.2.1/29`, VLAN 4000).
- **The workstation reaches a host directly,** by SSH on its public address, with no port forwarded. Host to host on the bridge works.
- **QEMU runs as the user** on a tap the user owns: `-netdev tap,ifname=…,script=no,downscript=no`.
- **Attaching to a vSwitch is one bridge command.** With `vlan_filtering` on, a tap carries VLAN 4000 only after `bridge vlan add vid 4000 dev <tap>`. Before it, a host's vSwitch address was unreachable from the workstation and from the other host; after it, the attached host answered and the other still did not.
- **Outbound traffic needs two things:** a masquerade rule, in an nftables table of our own, and a way past Docker.
  - **Docker drops it.** Docker sets the policy of the `FORWARD` chain to drop and accepts only its own bridges. Two rules in its `DOCKER-USER` chain, the place Docker gives for exceptions, let the bridge through.
  - **firewalld needed only a zone.** Both interfaces in the `trusted` zone, at runtime; forwarding to the uplink's zone then worked with no policy.
- **Split DNS needs no privileged port.** `resolvectl dns <bridge> 198.51.100.1:5354` with `resolvectl domain <bridge> ~dev.internal` sent only those names to a DNS server run as the user on port 5354. Other names resolved as before. SSH to a host by its `.internal` name worked.
- **What needed root, all of it:** `ip link` and `ip addr` for the bridge, the taps and the VLAN interface; `bridge vlan`; `firewall-cmd`; `nft`; `iptables` for `DOCKER-USER`; `resolvectl`.
- **`br_netfilter` was not loaded.** If something loads it, such as a container runtime for Kubernetes, host-to-host frames on the bridge pass through the firewall too.

Not tried: IPv6; an MTU other than 1500; a firewalld reload or a Docker restart while the network is up, which may remove the runtime rules; a workstation without firewalld, or with `ufw`; the address allow-list and the overlap check; a real host with its own bridges and nodes behind the tap.

## The root daemon on the workstation, tried 2026-12-10

`autark8s-dev-netd` at `3fdcbe5` (#211), installed by its live proof (`dev-platform/tests/net-live/run`) on Fedora 45 with SELinux enforcing, firewalld 2.5.2 and Docker 29.10.1. 54 checks passed, none failed.

- **The six requests work, and each is idempotent.** Two host VMs run by the user on the uplinks reached each other and the internet, and the workstation reached them by address and by `.internal` name.
- **The limits refuse:** a public range, a range that overlaps a route, a VLAN outside 4000 to 4091, a domain outside `.internal`, a resolver off the bridge, and a user outside the group.
- **A firewalld reload and a Docker restart change nothing.** After each, the network worked with no request repeated: the zone binding, the NAT table and the rules in `DOCKER-USER` were all still there. Why they survive was not looked into.
- **A forged source and forwarded IPv6 are dropped,** and the host still reaches the internet.
- **Removal leaves nothing:** no interface, table, rule, zone binding or routed domain.
- **The daemon exits when idle** and the socket starts it again. It runs in the SELinux domain `unconfined_service_t`.
- **systemd cannot give the unit one sysctl path.** `ReadWritePaths=/proc/sys/net/ipv4/ip_forward` beside `ProtectKernelTunables=yes` is refused by SELinux (`mounton` on `sysctl_net_t`), and the unit fails with `226/NAMESPACE`.
- **A single ping right after an unanswered one can fail falsely.** The first leaves a neighbour entry still resolving for about 3 seconds, and the next packet fails with it. A check that expects an answer must retry.

Not tried: a workstation without firewalld or Docker, or with `ufw`; two users with a network each; `br_netfilter` loaded; a real installed host with nodes behind the tap.

## A firewalld reload drops the zone binding (2026-12-11)

Tried by hand on the test laptop (Fedora 45 Server, firewalld 2.5.2), one network with two VMs, with `br_netfilter` loaded and not loaded. It corrects "a firewalld reload changes nothing" above.

- **A reload drops the runtime binding of the network's interfaces to the `trusted` zone, in both cases, and nothing else.** The NAT table, the IPv6 table and the rules in `DOCKER-USER` stay. The bridge falls into the default zone.
- **Without `br_netfilter`,** traffic between two VMs is switched and never reaches firewalld, and a VM still reaches the internet. A VM reaches the workstation only on the ports the default zone opens. The live proof did not test such a port, so it saw nothing.
- **With `br_netfilter`,** traffic between two VMs reaches firewalld's forward chain, and the default zone rejects it.
- **Proven by** binding the bridge to `trusted` again by hand, which brings both back, and unbinding it, which breaks both again.
- **Rules of the daemon's own cannot override it:** a reject in firewalld's chain is final.
- **firewalld takes a wildcard:** `--zone=trusted --add-interface=a8s+` becomes a match on `a8s*`. Tried at runtime only.

## `br_netfilter` and Docker's IPv6 chain (2026-12-11)

Found on #218, in the change that closed it (#234).

- **With `br_netfilter` loaded, Docker's IPv6 forward policy also drops what the bridge switches.** So the root daemon adds an IPv6 exception for traffic that enters and leaves by the same bridge.

## A restart of the workstation (2026-12-12)

Tried once on a test laptop (Fedora 45 Server, SELinux enforcing, firewalld, lingering off), with both daemons installed by hand as `dev-platform/README.md` says, at `main` before the routing change of #289.

- **The engine starts from its systemd user socket with the group.** After the restart the first CLI call started `autark8s-dev-engined.service`, and its process had `autark8s-dev` among its groups. Before the restart, in the session that joined the group, it does not: the user's systemd manager keeps the groups it started with.
- **The record survives and nothing else does.** The namespace was listed `down`, its server `stopped`, with no bridge. The firewalld binding of `a8s+` and the root daemon's socket were there.
- **A start puts everything back.** Starting the server made the bridge, the uplink and the vSwitch's VLAN again. The server answered SSH in about 9 seconds with a new boot ID and the file written before the restart, and answered on its vSwitch address once it tagged the VLAN.
- **A vSwitch is listed `created` while its namespace is `down`.** Its status does not say the VLAN interface is gone.
- **`modprobe -r br_netfilter` deletes every bridge.** It also unloads the `bridge` module, which no bridge device holds in use, and that removes each bridge on the machine, Docker's included. `rmmod br_netfilter` leaves it. Seen in the journal and checked both ways.
- **The Debian 13 cloud image names its uplink `enp0s2`,** not `eth0` as the README's vSwitch example has it.
- **Not tried:** a logout with servers running, two users, and a restart with several namespaces.

## A release candidate's host install on a server (2026-12-12)

`v0.1.0-rc.2` was installed on one dev platform server on a Fedora 45 laptop: 8 CPUs, 16 GiB, two 60 GiB NVMe drives, the Debian 13 cloud image, the project made by the candidate's `autark8s init`.

- **Nested virtualisation works.** Inside the server KVM creates a VM and a vCPU, and `virt-host-validate` passes, warning only about IOMMU and SEV.
- **The runbook's steps ran as written,** from the installed Debian by kexec, with no rescue system. Install 8m48s, host apply 3m02s, a second apply changed nothing.
- **The host came back** after a reboot from inside, a `server reset` and a `server stop` and `start`, each time with the same pools, volume groups and firewall.
- **The interface name and the address stayed the same** from Debian through the installer to AlmaLinux.
- **The seed did nothing after the install:** AlmaLinux has no cloud-init.
- **OpenSSH ignores `HOME`:** a trial that sets `HOME` aside still offers the user's keys and writes the user's `known_hosts`. A trial's `ssh` needs `-F /dev/null`, its own key and its own `UserKnownHostsFile`, as the live proofs use.
- **Not tried:** a VM started on the host.
- **Gaps seen in the dev platform:**
  - A user's systemd session lacks the group `autark8s-dev` until a fresh login, so the engine was started through `sg`.
  - The console is serial only, and the candidate's installer and installed kernel print nothing there.

## The stalled boot upstream (2026-12-13)

The boot stall of [issue 334](https://github.com/a-h-i/autark8s/issues/334) is a QEMU defect, open upstream as [qemu-project/qemu#4581](https://gitlab.com/qemu-project/qemu/-/issues/4581). It is in every release since v10.2.0 and in `master` at v11.2.0-rc4.

- **Cause, traced:** a vCPU thread that polls the main loop's context, as OVMF's writes to its variables make it do, queues the main loop's wakeup poll again and does not submit it. The main loop sleeps and nothing can wake it.
- **Who is hit:** KVM with OVMF and an NVMe or IDE drive. virtio-blk, SeaBIOS and TCG are not.
- **The engine's workaround stays** until a fixed QEMU is what distributions ship: the VM's unit cannot set up io_uring.
- **QEMU's rules for contributions:** issue comments, commit messages and cover letters are written by a person; a small fix made with an AI tool carries an `AI-used-for:` line.

## A fourth release candidate on a server (2026-12-13)

rc.4 on one server, as rc.2 before it. Logs are on the test laptop, in `.planning/rc4-host-trial/`.

- **Reading a server's hardware works:** `autark8s add host --read-hardware` and `autark8s host pull` name both NVMe drives by the serials the engine sets (`nvme-<model>_<serial>`), and leave the seed's CD-ROM out. After the install only `memory_mib` changes.
- **The serial console arguments work,** when given as JSON. In the `key=value` form Ansible splits the value at the space, and the installed system gets `console=tty0` only.
- **Those commands use the user's own SSH configuration.** A project has no setting for it, so a trial keeps its own `HOME` and wrappers to stay out of `~/.ssh`.
- **Gaps of the dev platform, unchanged:** the user's systemd manager does not get the new group until the next login; a server lives only as long as the user's session without lingering.

## The shared test laptop (2026-12-11, 2026-12-13)

- **Two live proofs collided.** Two workers each started a live proof on the test laptop in the same second, and one's cleanup removed the other's install. The same afternoon the proofs' firewalld and Docker restarts very likely took down another project's containers there.
- **Three pre-push hooks at once,** each using every core, took the laptop to a load of 105.
- **The pre-push hook checks only the tip of each pushed branch** (#396). Only the hook's header and the docs said "each commit".

## Known gaps of the root daemon (2026-12-11)

- **A network create can answer success and leave traffic blocked. Not confirmed fixed.** When the request's timeout lands on Docker's accept rules, the create answers success, and traffic stays blocked until the request is repeated. Seen in the third review of #211 and assigned to #218; no change since names it as fixed.
- **Gaps in the tests:** the Go test that sends frames between two hosts proves nothing unless `br_netfilter` is loaded, and no automated test runs the IPv6 rule in Docker's chain. Only the live proof with `--br-netfilter` covers both (lead).
