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

## A cluster on two dev platform hosts (2026-12-13)

The documented path of a new project, from `autark8s init` to Flux syncing, on two dev platform servers on a test laptop (Fedora 45, 20 CPUs, 62 GiB, SELinux enforcing, firewalld and Docker running). The dev platform at `68eb6cd`; the CLI, the modules and the Kubernetes artifact at `v0.1.0-rc.4`, the newest release candidate, the CLI installed with `mise use -g github:a-h-i/autark8s@0.1.0-rc.4`. Logs are on the test laptop, in `.planning/dev-platform-cluster-spike/`.

- **The whole path ran,** with seven recorded workarounds, in 55 minutes of wall clock from the first server to every Flux layer Ready:
  - Two servers, each 6 CPUs, 16 GiB, NVMe 60 and 100 GiB, the Debian 13 cloud image, in one namespace (`10.79.0.1/24`) with a vSwitch on VLAN 4000. Proven.
  - Both hosts described with `add host --read-hardware`, installed (in parallel: 11m19s and 11m36s), unlocked (9 s each) and applied (4m23s and 4m26s). Proven.
  - Cluster `dev`: one control plane on host-1 and one worker on host-2, on the vSwitch, made by `autark8s-tofu dev apply` as Talos v1.14.7 VMs nested in the host VMs: 19 resources in 5m14s, Kubernetes v1.37.3. A second plan showed no changes. Proven.
  - `autark8s-cluster-bootstrap dev` in 1m42s: Cilium 1.20.5, two nodes Ready, the security policies, the Flux Operator. Proven.
  - Flux: the platform's artifact pulled from `ghcr.io` and its cosign signature checked; `infra-controllers`, `infra-configs`, `apps` and the 9 HelmReleases Ready. A ConfigMap pushed to the repository was applied 82 s later. Proven.
- **The smallest topology the platform accepts** is one control plane VM on one host, with no vSwitch; `add cluster:topology` writes it (2 vCPU, 6 GiB). Not tried: its control plane keeps the scheduling taint, so it has nowhere to run Flux. The spike ran one control plane (2 vCPU, 6 GiB) and one worker (2 vCPU) instead.
- **A 4 GiB worker is too small.** Talos keeps about 1.6 GiB, and Alloy (1 GiB), Cilium (832 MiB) and two Flux controllers took 98% of the rest. Six pods, Flux's source and helm controllers among them, stayed Pending for 14 minutes. At 7.5 GiB everything was Ready 3.5 minutes later, with 2.9 GiB in use on the worker and 2.0 GiB on the control plane.
- **Changing a VM's memory restarts it.** The plan said "update in-place"; the apply took 52 s and the worker rebooted, with no drain.
- **Sizes:** the spike held about 19 GiB of the laptop's memory at the end (QEMU 19.3 GiB: the hosts preallocate the nodes' memory) and 14 GiB of disk for 320 GiB of sparse drives. Load peaked near 8 during the parallel installs and settled under 3. The smallest workstation that fits this run is 32 GiB and 8 CPUs, with the hosts cut to 12 GiB each and a 4 GiB reserve; that cut was not tried.

### What each outside party was asked for

- **Git host:** a throwaway bare repository behind sshd in a rootless Podman container on the namespace's gateway, `ssh://git@10.79.0.1:2222/…`, user `git` with `git-shell`, the admin's and the deploy key's public keys. Flux reached it from the pods. It needed the host's key in Flux's Secret: the bootstrap writes GitHub's keys only (`autark8s-tools/bin/autark8s-cluster-bootstrap:215`). A stand-in must give an SSH URL, accept a deploy key read-only, and publish its host key where the bootstrap can take it.
- **DNS provider:** the dev platform's DNS service, as it is. One record was needed: the API name `k8s.dev.spike.internal` to host-1, where its API proxy listens. The root writes it only for Route 53 or Azure DNS, so it went in by `nsupdate` with the namespace's key. Hosts and nodes resolved through the first gateway, which the project names as both `primary` and `secondary`: the inventory refuses one alone. The base cluster runs no external-dns.
- **Public CA:** nothing. The base cluster installs cert-manager with no issuer, so running without certificates broke nothing on this path. The HTTPS routes component, which would need an issuer, was not tried.
- **Object storage:** the roots demand an S3 backend (`cli/internal/project/tofu/versions.tf.tmpl:7`) and `state set` an https endpoint (`cli/internal/project/state.go:42`), so local disk was not possible. A stand-in ran instead: versitygw on `https://10.79.0.1:9000`, with a throwaway self-signed certificate that OpenTofu trusted through `SSL_CERT_FILE`. MinIO's images are no longer pullable. A stand-in must speak S3 over HTTPS with a certificate the workstation trusts; no locking is used.
- **Container registry:** `ghcr.io` (the artifact, the modules, Flux), `quay.io` and others for the charts' images, `factory.talos.dev` for the Talos ISO and installer: all public, reached through the hosts' NAT. Nothing private was needed.
- **Identity provider:** nothing. With `talos/oidc.yaml` left at its placeholders the API server runs with no OIDC authenticator, and the admin kubeconfig from `autark8s-kubeconfig` worked.

### The order for the remaining services

1. **A Git host.** Every cluster syncs from one, the run needed a hand-built one, and the bootstrap must learn its host key. Small: sshd and a bare repository.
2. **Object storage, with a private CA.** The roots refuse local state and plain HTTP, so every cluster needs it before its first plan. Its certificate is the first thing that needs the CA, and the same CA is what an issuer and an identity provider need next.
3. **An RFC 2136 path for the cluster's API record.** The DNS service is there; only the root's record and external-dns lack a variant. Until then one `nsupdate` per cluster does it.
4. **A private issuer for cert-manager,** once a cluster takes HTTPS routes: the CA from step 2, as an ACME server.
5. **An identity provider,** for people signing in; the admin kubeconfig needs none.
6. **A registry,** last: the public ones served everything.

### Faults, each an issue draft in the spike's folder

- **The engine's DNS check failed in Podman** when the engine ran from a systemd user unit: `disk I/O error: bad file descriptor` from Podman's state. The engine leaves `LISTEN_FDS` and `LISTEN_PID` to its children; unsetting them fixed it. The trigger was not reproduced by hand.
- **A namespace in a private range cannot serve a cluster.** The hosts' firewall lets nodes out only to addresses outside 10/8, 172.16/12 and 192.168/16, so nodes could not reach the DNS service or the Git host on `10.79.0.1`. One accept rule per host got past it. A documentation range, as the fixture uses, would not hit it (not tried).
- **The libvirt provider fails on the host key the install records:** `knownhosts: key mismatch` with only the ED25519 key in known_hosts. It also reads the user's real `~/.ssh/known_hosts`, whatever `HOME` says (seen with strace; nothing written).
- **The bootstrap trusts only GitHub's SSH host keys** (above).
- **A cluster without an Alloy writer fails `alloy-syntax`**, though the quickstart lists the writer as optional.
- **`autark8s-ansible` exits 0 when the inventory fails** and no host runs.
- **Putting a cluster on a vSwitch is documented only through Hetzner Robot;** the dev platform's `vswitch create` and `attach` stood in.
- **The smallest accepted cluster has nowhere to schedule** (above).

Seen and not faults of rc.4's path: `add cluster:tofu` and `add cluster:kubernetes` need `--modules` and `--artifact --tag` at rc.4, and the second pins no digest; main's quickstart already describes the fix (#385). The quickstart runs `mise run check` before `autark8s-tofu init`, when `tofu-validate` fails for want of a lock file. The installer printed nothing on the serial console between kexec and the passphrase prompt, where rc.4's trial saw its output.

### What the spike changed on the laptop, all removed

The network daemon, the group `autark8s-dev`, the firewalld binding of `a8s+` (permanent and runtime, no reload), the engine as a transient user unit through `sg` (#386), the namespace, its servers and vSwitch, two containers and three images. Lingering was already on. `br_netfilter` was not loaded and nothing loaded it.

### Not tried

- A namespace in a documentation range; a cluster of one control plane only; a second bootstrap (it would write GitHub's keys back over the stand-in's).
- Any optional component: TopoLVM, Envoy Gateway, external-dns, a cert-manager issuer, CloudNativePG, OpenBao.
- A Talos or Kubernetes upgrade, a node replaced, a host rebooted under the cluster, `autark8s-ansible host --apply` again (it would remove the extra firewall rule).
- Sign-in through an identity provider; the observability ingest (Alloy wrote to an address that does not exist).
- The engine installed from its systemd socket unit, which needs a fresh login for the group.

## Soft Serve as the Git service (2026-12-13)

Tried on the test laptop: Soft Serve v0.12.4 (`docker.io/charmcli/soft-serve`, built 2026-10-23) in rootless Podman 6.2.1, and Flux 2.10.1, the version the platform pins, in a kind cluster. Logs are on the test laptop, in `.planning/dev-platform-git-service/spike/`.

- **It runs as a service does.** On the host's network with only its SSH listener, by three environment switches; the image is 60.7 MB and it holds 14 to 17 MB of memory at rest. No config file is needed. Proven.
- **A new server is open:** anyone may read, with or without a key. Two settings close it (`anon-access no-access`, `allow-keyless false`), set before a repository exists. Proven.
- **It can start closed:** `SOFT_SERVE_ANON_ACCESS` and `SOFT_SERVE_ALLOW_KEYLESS` in its environment override those settings on every check, from the first start; the `settings` command then warns and changes nothing that applies. Proven in the build of #432.
- **Access is per repository:** a key is a user, and a user is a collaborator of a repository as read-only or read-write. With both settings closed, a read key clones and cannot push, a write key does both, and an unregistered key or none gets nothing. Proven.
- **A registered key, a read key too, can make a repository** and push to the one it made. It cannot change another repository, a user or a setting. No setting stops it. Proven.
- **It is driven over SSH with an admin key,** with no terminal: `settings`, `repo create`, `user create`, `repo collab add`, `user delete`. The first admin key comes from `SOFT_SERVE_INITIAL_ADMIN_KEYS`, on the first start only. Adding what exists fails, so a caller lists first. Proven.
- **The host key** is ed25519, in the data folder, the same after a restart and in a new container on the same data. One placed there before the first start is used. Proven.
- **Key types:** the platform's deploy key is ed25519 (`autark8s-tools/bin/autark8s-deploy-key-init`). Soft Serve took ed25519, RSA and ECDSA. Proven.
- **Flux reads from it:** a GitRepository over `ssh://` on a port that is not 22, with `identity` and `known_hosts` in its Secret, was Ready. Proven.
- **Flux pushes to it:** an ImageUpdateAutomation committed through a second GitRepository with a write key over SSH and no `provider: github`. With a read key in its place the source stayed Ready and the push failed as not authorized, with no commit. Proven.
- **sshd with `git-shell` and an 11-line forced-command wrapper** passed the same access checks, on the workstation and not in a container. It needs an image with sshd and git.
- **Not tried:** a cluster on a dev platform host with the Flux Operator, and Soft Serve's data across an upgrade.

## A private root in the system trust store, tried (2026-12-14)

Tried in rootless Podman containers of Fedora 45, Debian 13 and Ubuntu 26.04, with a root made by Go's `crypto/x509`: a critical name constraint permitting names under `internal` and the allowed address ranges. The program and logs are on the test laptop, in `.planning/dev-platform-private-ca/spike/`.

- **Trusted with no setting, once the store is rebuilt:** curl, a Go program, OpenTofu 1.13.11, git, Python and Podman, on all three.
- **The limit is enforced by every client tried,** directly and through an intermediate: a certificate for `x.dev.internal` or an allowed address is accepted, one for `example.com` or an outside address is refused. No client refused the root for the critical extension.
- **The address ranges must be in the limit.** With the name limit alone, a certificate for any address is accepted.
- **An intermediate need not repeat the limit.**
- **A certificate's subject must be empty or a DNS name.** GnuTLS, which Debian's git uses, refused one with another common name under the limit.
- **The store differs by family,** about 2 seconds each:
  - Fedora: `trust anchor`, or a file in `anchors/` and `update-ca-trust`.
  - Debian and Ubuntu: a file in `/usr/local/share/ca-certificates/` and `update-ca-certificates`, with `--fresh` on removal. `trust anchor` fails there.
- **Removal works for all.** A running Go or Python program keeps the roots it loaded until it restarts; a Go program also misses an added root until then.
- **Browsers:** Firefox and Chromium trust the system store on Fedora. On Debian neither does: each needs a write to a per-user NSS store, which needs no root, or for Firefox a policy file, which does. Firefox's switch for enterprise roots did not work there.

Not tried: browsers on Ubuntu, which are snaps; a running browser seeing a change; a real registry pull or provider download, since only the TLS step ran; certificates from a real ACME server; Node clients; other distributions. Java is under "The chain of two, tried".

## The chain of two, tried (2026-12-14)

Tried with #455's build, after the owner's choice (option c): the root daemon makes the root and signs the engine's intermediate; both carry the critical name constraint (DNS and the allowed ranges, email addresses and URIs only under `.internal`) and server authentication only. Leaves were signed by the intermediate, which the server sent or the verifier was given. Run on the test laptop (Fedora 45, Temurin 27 from SDKMAN with a scratch trust store of the root alone) and in rootless Podman containers of Fedora 45 (OpenJDK 27), Debian 13 (OpenJDK 21, `ca-certificates-java`) and Ubuntu 26.04 (OpenJDK 25). The logs are on the test laptop, in `.planning/dev-platform-private-ca/build/`.

- **Java holds a server certificate to the limit on the intermediate,** in all four: leaves for `example.com` and `8.8.8.8` refused ("name constraints check failed"), leaves for `x.ca-live.internal` and `198.51.100.7` accepted over TLS. With the root alone, Java had accepted every name (the review of #455).
- **curl, Go, OpenTofu 1.13.11, git, Python and Podman** accept the two leaves within the limit and refuse the two outside it, on all three distributions, with the intermediate sent by the server.
- **Leaves for other purposes,** against the system store:

| Leaf                                    | Go      | NSS (Fedora) | OpenSSL                                              | GnuTLS                                                                         | Java                                     |
| --------------------------------------- | ------- | ------------ | ---------------------------------------------------- | ------------------------------------------------------------------------------ | ---------------------------------------- |
| Email `ceo@example.com`                 | refused | refused      | refused                                              | refused                                                                        | refused                                  |
| Code signing, `O=Example Corp`          | refused | refused      | refused on Fedora; **accepted** on Debian and Ubuntu | refused                                                                        | **accepted**                             |
| Client `CN=admin`                       | refused | refused      | refused                                              | refused                                                                        | refused (the subject read as a DNS name) |
| Client `CN=Example Admin`               | refused | refused      | refused                                              | refused                                                                        | **accepted**                             |
| Client for `x.ca-live.internal`         | refused | refused      | refused                                              | refused                                                                        | **accepted**                             |
| Server with only `https://example.com/` | refused | refused      | refused                                              | refused on Fedora (3.8.14); **accepted** on Debian (3.8.9) and Ubuntu (3.8.12) | refused                                  |

- **So the intermediate closes:** Java's name gap, and GnuTLS's client gap (GnuTLS checks an intermediate's purpose, not a trust anchor's).
- **Still open:** Java checks no CA's purpose, and holds a subject to the DNS limit only when it reads as a DNS name. OpenSSL does not check a CA's purpose for code signing, which Debian's single bundle exposes. Debian's and Ubuntu's GnuTLS ignore the URI limit.
- **Java's store on Debian keeps a removed root.** `update-ca-certificates --fresh` does not take it out of `/etc/ssl/certs/java/cacerts`; Ubuntu's does. On a workstation the daemon's sandbox stops the hook entirely (the review of #455).

Not tried: browsers against the chain; a CA below the intermediate in a real ACME service (the rule's unit tests sign one).

## Which parts of autark8s need a private root (2026-12-14)

Read in the repository and in upstream sources at the pinned versions, not run. A pod does not read its node's trust store: each image carries its own.

- **The platform sets a private CA nowhere today,** and nothing spreads a CA bundle through a cluster: no trust-manager, no shared ConfigMap.
- **Talos:** the authenticator the Talos patch renders has no `certificateAuthority`; the field exists at Kubernetes v1.37. Talos v1.14.7 has a trusted roots document for the node, which serves image pulls; the module renders none.
- **Flux:** the OCI source of the platform artifact takes a CA through `certSecretRef`.
- **cert-manager:** the issuer's `caBundle` (#147).
- **Object storage clients, each with a key of its own:** Loki, Mimir and Tempo take a file path; the Postgres backups take a Secret reference, `endpointCA`; the OpenBao snapshot job has no key and would take an environment variable.
- **Sign-in clients:** Radar's chart has `auth.oidc.caCert`; OpenBao takes a PEM, written only when a cluster is new; Grafana's key was not confirmed; Forgejo's sign-in is set in the project, with no key found.
- **Hosts and remote clusters:** Alloy sends to the cluster's ingest over HTTPS with no TLS setting, and no role manages a host's trust store.
- **The workstation's tools read the system store.** `flux pull artifact` and `cosign verify` have no CA flag at the pinned versions.

Not checked: Mimir's and Tempo's keys at the pinned versions, read on `main` only; Alloy's field names; the snapshot job's variable.
