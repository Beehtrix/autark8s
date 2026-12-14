# The dev platform: decisions

The decisions in force, by topic, each with why, who decided and what was rejected. [design.md](design.md) describes the design; this file says why it is so.

A changed decision is edited in place. Its old form goes under "Rejected" only when the reason it was dropped still matters. The history is in git. (Ahmed, 2026-12-13)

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

- **Decided (Ahmed):** the plan is tracked, in `design/plans/dev-platform/`, and `design/plans/` stays off the website. (2026-12-06)

### The first target, and the size of hosts

- **Decided (Ahmed):** the first thing the dev platform must do is bring up the whole fixture project, with any number of clusters. Every cluster uses the same mechanisms, so the number does not change the scope. (2026-12-06)
- **Decided (Ahmed):** the dev platform presents the hardware a host file declares and overcommits the workstation. (2026-12-06)
  - **Rejected as the platform's rule:** sizing every project to the workstation.
- **Decided (Ahmed):** the fixtures and end-to-end tests the dev platform runs declare small hosts. Maintainers do not run 128 GiB hosts on a workstation. (2026-12-08)
  - **Why:** a host's size matters little, as long as it fits a couple of nodes. What a test must exercise is the mechanisms in the next line, not the size of production hardware.
- **Decided (Ahmed):** fidelity matters most where autark8s has mechanisms of its own: the vSwitch; HAProxy routing to the Kubernetes and Talos APIs; mismatched hardware, with SSD, NVMe and HDD drives that autark8s turns into arrays and encrypts; every remote writer reaching a central observability cluster. (2026-12-06)

## What the dev platform stands in for, and what it leaves to autark8s

### The engine is a local provider, driven by a CLI as Docker is

- **Decided (Ahmed):** the engine is a local provider of namespaces, servers, vSwitches and services that knows nothing of autark8s projects. A person drives it through a CLI as they drive Docker. Nothing in the dev platform reads a project or describes an environment; an end-to-end test is a script of CLI commands. As in design.md sections 1, 2 and 6. (2026-12-11)
- **Why per namespace:** removal stops a namespace's processes and deletes its data with nothing shared left behind; two copies of one project use the same zone, bucket and repository names; and hosts reach the workstation only on their own network's gateway.
- **Cost accepted:** the script and the host files can drift apart, such as a drive's model or serial that the installer matches on.
- **Rejected:** an ordinary project as the dev platform's interface, applied to an engine (2026-12-06), and the lead's "something outside the engine reads a project and turns its topology into the engine's calls" (2026-12-11), withdrawn by the decision that nothing in the dev platform reads a project.

### No Robot stand-in, now or later

- **Decided (Ahmed):** the dev platform is provider-neutral, as autark8s is meant to be. It has no stand-in for Hetzner's Robot API. What a project needs from a provider, the engine offers directly. (2026-12-10)
- **Decided (Ahmed, on the lead's recommendation):** none is planned as a later adapter. `autark8s-robot` is covered by its own tests. (2026-12-10; closed Q17)
- **Why:** a stand-in is a second implementation of the Robot API that we would maintain, and it proves only that our two halves agree. The client's calls are covered at less cost by its own tests, and a Hetzner-shaped piece on the dev platform works against the provider-neutral flow.
- **Follows (lead):** attaching a host to a vSwitch is an engine verb.
- **Cost:** the Hetzner-specific sequence never runs end to end on a workstation. Only a real server proves it.
- **Changes when (lead):** `autark8s-robot` grows logic around Robot's behaviour, such as retries or recovery from a half-finished order, and that logic breaks in practice.
- **Rejected:** a Robot stand-in, one more daemon speaking the calls `autark8s-robot` makes, backed by the engine (Ahmed, 2026-12-06), with a Hetzner flow through it beside the provider-neutral one (2026-12-08). Replaced for the reasons above.

### Recovery is a force reboot or a new server; no rescue system

- **Decided (Ahmed):** no rescue system on the dev platform in the first iteration. A server is installed over SSH from the ordinary Linux it boots (the provider-neutral flow, below). A stuck server is force-rebooted, or removed and created again with its base OS. (2026-12-11; narrowed Q23)
- **Cost (lead):** a recovery that starts from a rescue system cannot be tried on the dev platform.
- **Rejected:** a stand-in for the provider's rescue (Ahmed, 2026-12-08). The install no longer starts from rescue, so rescue is needed only to recover a stuck server or a failed install (2026-12-08), and the dev platform recovers by force reboot or a new server instead (2026-12-11).

### autark8s needs a flow that assumes no provider

- **Decided (Ahmed):** autark8s needs a flow for describing, installing, recreating and retiring a host that assumes no provider specifics, only SSH to whatever Linux a server runs. Rescue is needed only for recovery. The dev platform runs this flow only. As in design.md section 7. (2026-12-08, issue #76)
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
- **Decided (Ahmed, taking the lead's option after a spike):** the stand-in is `navikt/mock-oauth2-server`, with one config file per claim shape. What it must do is in design.md section 7. (2026-12-06)
  - **Why:** its spike passed: HTTPS with our certificate, kubelogin, claims per user from a config file, userinfo, PKCE. A Kubernetes API server and Grafana accept its tokens (2026-12-10). See findings.md, "The mock OIDC server, tried" and "The mock OIDC server against an API server and Grafana, tried".
  - **Rejected:** an issuer of our own on `zitadel/oidc`, which failed Ahmed's rule of small effort and little code (about 22 storage methods and a login page to write; findings.md, "The OIDC stand-in"). Keycloak, the fallback had the mock server not been accepted, is not needed (2026-12-10).

### A local Git service and an OCI registry

- **Decided (Ahmed):** the dev platform has a local Git service, in the first iteration, so that Flux syncs each cluster from the project's repository. (2026-12-10)
- **Decided (Ahmed, on the lead's recommendation):** the Git service is one per namespace, as DNS is, and it is Soft Serve. (2026-12-13; closed Q16)
  - **Why per namespace:** the reasons under "The engine is a local provider" hold for Git too.
  - **Why Soft Serve:** read and write access per key is built in, it is one small upstream image (60.7 MB, 14 to 17 MB of memory at rest), and Flux read from it and pushed to it in a spike (findings.md, "Soft Serve as the Git service").
  - **Rejected:**
    - One service shared by every namespace: it needs an access model of which namespace reads which repository.
    - sshd with `git-shell` and a forced-command wrapper: it passed the same access checks, but needs an image of our own to build and keep current.
    - Forgejo: heavier, with an admin user and an HTTP API to set up.
    - Gitolite: configured by pushes to an admin repository, and its images are stale.
- **Decided (Ahmed):** a person pushes a repository to the service as to any remote. The engine mirrors no working tree. (2026-12-13)
  - **Why:** it is what an adopter does with their Git host, a deploy stays a commit, and the engine reads no project.
- **Decided (Ahmed):** the service holds repositories a person adds by name, and nothing maps a namespace to one project: a project may have two namespaces set up differently. (2026-12-13)
  - **Rejected:** one repository with a fixed name per namespace, made by the engine (the lead's proposal).
  - **Why a repository is added, not made by a push:** Soft Serve grants access per repository, so the engine must know a repository to give the namespace's keys access to it.
- **Decided (Ahmed, on the lead's recommendation):** a key is registered for a namespace, as read or write, and applies to every repository of that namespace. (2026-12-13)
  - **Why:** a namespace's repositories belong together, so access per repository is bookkeeping with nothing to protect.
- **Decided (Ahmed, on the lead's recommendation):** the service listens on port 2222 of the namespace's first gateway. (2026-12-13; part of Q10)
  - **Why:** a user cannot bind port 22 and the workstation's own SSH server may hold it. An SSH URL carries a port, so the root daemon redirects nothing.
- **Decided (Ahmed):** the Git service starts on demand, by `service start git --namespace <ns>`, not with every namespace. `service rm git` removes the service and its repositories. (2026-12-13, #432)
  - **Why:** not every namespace needs a Git host, and creating a namespace should not pull a second image.
  - **Rejected:** a Git service with every namespace, as the DNS service is.
- **Decided (the lead, in the build of #432):** how the engine runs the Git service, as in dev-platform/README.md, "The Git service". (2026-12-13)
  - **Closed from its first start:** Soft Serve v0.12.4 takes anonymous access and keyless access from its environment, over its own settings on every check, so the engine starts it with `no-access` and keyless off and no one reaches it open. Soft Serve's `settings` command cannot open it.
  - **The admin key:** an ed25519 key the engine makes and keeps in its record, as the TSIG secret is; it drives Soft Serve over SSH in-process, checking the host key the engine made, and is never served, logged or written to a file.
  - **The SSH client is `golang.org/x/crypto/ssh`,** a direct dependency of the engine alone. Why: the engine must check the host key it made and keep the admin key in memory, and Go's standard library has no SSH client. Rejected: running the `ssh` command, which would need the private key in a file.
  - **Kept in line with the record:** each request and each start reads what Soft Serve holds over one connection and changes only what differs, since Soft Serve refuses to make what exists. The engine knows a key's user by the key the record holds, not by its name, which the user may change: every other user loses every key and is deleted, or kept without a key when it owns a repository it pushed, since Soft Serve will not delete it. Each repository the engine made has its collaborators set to the record's keys and access on every sync. A repository being removed stays in the record until Soft Serve has deleted it; a repository the record never held is left alone.
  - **A repository is added to a running service only,** and a name a key made by pushing is refused: only a running Soft Serve says which names a push took. A repository is recorded as being added until the sync has made it: a name still being added that Soft Serve holds as public was taken by a push, since the engine makes its own private, and is given up. One the engine has made stays the record's whatever a key does to it; each sync makes it private again.
  - **Rejected:** opening a window and closing it with `settings` after the first start (the spike's way); a second admin path through Soft Serve's database; deleting a removed key's user only, which Soft Serve refuses while it owns a repository.
- **Needs from autark8s:** a Git host that is not GitHub, for the bootstrap's host keys and for image automation's push (#429).
- **Decided (Ahmed):** one of the services is an OCI registry, which serves the platform to Flux. (2026-12-12; closed Q15) Which software, and whether it mirrors the public registries: Q10.

### A private CA: a root the root daemon makes and keeps no key of, and the engine's intermediate

- **Decided (Ahmed):** the workstation trusts the root automatically. Using the dev platform needs no trust step by the user. (2026-12-14)
- **Decided (Ahmed, changed 2026-12-14, "let's do c"):** the root daemon makes each user's root, signs one intermediate CA with it for the engine's public key, installs the root in the system trust store and answers both certificates. The root's key exists only in the daemon's memory during the request, and is never written. The engine's CA is that intermediate: the engine makes its own key, keeps it in its record as it keeps the TSIG secret, and never holds a root key. (2026-12-14)
  - **Why:** Java ignores a name constraint on a trusted root and enforces it on an intermediate, and GnuTLS ignores a root's purpose. With the limits on an intermediate, the gaps found in the review of #455 cannot come back later as a vulnerability. What every user of the workstation trusts then has no key.
  - **Why the engine still holds a CA:** a service's certificate must exist before the service starts, and the engine is what starts it. No container, image or API is added.
  - **Rejected:** the engine holding the root's key (the form built first, in #455). A JVM that reads the system store then accepted a leaf of the root for any name, and GnuTLS a client certificate for any subject.
  - **Rejected:** deleting the root from Java's store after each rebuild. Fedora rebuilds that store on every `update-ca-trust`, and on Debian it needs a JVM under the daemon's sandbox, so the root would come back.
  - **Rejected:** step-ca as the CA of everything, which would run in every namespace from the start to sign one certificate.
- **Decided (Ahmed, on the lead's recommendation):** the CA is shared by all of a user's namespaces. (2026-12-14)
  - **Why:** a running program keeps the roots it loaded, so a root per namespace would leave each new namespace untrusted by whatever already runs. A shared root is installed once.
  - **Cost:** one user's namespaces trust each other's certificates.
  - **Rejected:** a root per namespace, removed with it (the lead's proposal before the spike).
- **Decided (Ahmed):** the root is removed only by an explicit command or by removing the dev platform, never with a namespace. (2026-12-14)
- **Decided (Ahmed, on the lead's recommendation; changed 2026-12-14):** the limits sit on the intermediate, and on the root too: a critical name constraint to names under `.internal` and to the allowed address ranges (email addresses and URIs closed but under `.internal`), server authentication only, and a path length that lets the engine sign one more CA below it and no deeper. (2026-12-14)
  - **Why:** the intermediate's key sits in a user's record. Without the limits a member of the group could sign for any site, for every user of the workstation, which is more than the group gives.
  - **Proven (lead, from a spike):** every client tried enforces the name limit, and the address ranges must be in it (findings.md, "A private root in the system trust store, tried"). With the chain of two, Java enforces it too (findings.md, "The chain of two, tried").
- **Decided (Ahmed):** the allowed ranges and the top domain are written once in the module, in the `protocol` package, and the rule for the CA lives once, in one package: the root daemon builds the root and the intermediate with it, and the engine checks what it received with it. (2026-12-14)
- **Decided (Ahmed, changed 2026-12-14):** the ACME service is step-ca, one per namespace, started on demand. It sits one level below the engine's intermediate: the engine signs a CA for it, and it never holds the engine's key. (2026-12-14; part of Q10)
  - **Not tried:** step-ca with a given intermediate, and cert-manager against it. A spike comes before its build.
- **Decided (Ahmed, changed 2026-12-14):** the engine signs its own services' certificates with its intermediate, and a service serves a chain of two: its certificate, then the intermediate. (2026-12-14)
  - **Rejected:** the engine signing services' certificates straight from the root, with an intermediate only for an ACME service. The engine no longer holds a root key.
- **Decided (Ahmed, on the lead's proposal):** `autark8s-dev ca show` prints the root, and `autark8s-dev ca rm` removes the engine's CA and the root from the trust store. The CA is made and the root installed when the first HTTPS service needs it, by no command. (2026-12-14)
- **Decided (Ahmed):** the first build covers the system trust store only. Browsers on Debian and Ubuntu, which do not read it, wait until someone reports the need or we want it. (2026-12-14)
  - **Cost:** there a browser warns on a cluster's pages until the user trusts the root in it by hand.
- **Decided (Ahmed):** until an HTTPS service needs the CA, `ca show` makes it when there is none. (2026-12-14, #450)
- **The build's calls (#450, 2026-12-14), for Ahmed's review:**
  - **The rule** is the package `dev-platform/internal/rootca`. It writes the name constraint once, as bytes: DNS `internal`, the six allowed ranges from `protocol`, and email addresses and URIs at hosts under `.internal`. `Issue` puts those bytes in the root and the intermediate; `CheckIssued`, the engine's check, requires them byte for byte, critical, on both, with server authentication only and the path lengths, the intermediate for the engine's key and signed by the root, and the root the caller's and self-signed.
  - **The root's key is a local of `rootca.Issue`,** which answers only the two certificates' DER. Nothing encodes, writes or answers it, and the daemon writes nothing but the root's certificate. A reviewer sees it in `Issue`'s signature and body; Go cannot wipe the key's memory, which the garbage collector frees after the request, and the daemon exits when idle.
  - **What the daemon judges is a public key:** one ECDSA P-256 key, as a DER SubjectPublicKeyInfo, nothing after it. Anything that is not one key is `invalid`; an RSA, Ed25519 or other curve's key is `refused`. One key type, since the engine makes the key itself and every client the spike tried takes P-256. No proof of possession: a member who asks for an intermediate of a key they do not hold gets a certificate they cannot sign with, under a root that replaced their own.
  - **The daemon no longer takes a certificate from a member,** and its check of one is removed with its tests: less code that judges hostile input.
  - **Root and intermediate are both valid 10 years, in the same window.** An intermediate cannot outlive its root, and a new intermediate needs a new root, since the root's key is gone; a shorter intermediate would only replace the root sooner. Nothing renews them; `ca rm` and `ca show` make a new pair.
  - **Path lengths:** root 2, intermediate 1, so the engine can sign one CA below it (a namespace's ACME service) and that CA none.
  - **Subjects:** `O=autark8s-dev, CN=autark8s-dev root CA of uid <uid>` for the root, `CN=autark8s-dev CA of uid <uid>` for the intermediate. The root's file is `autark8s-dev-uid-<uid>.pem` in Fedora's anchors, `.crt` in Debian's. Whose a root is, is in its file's name and its subject: no state file.
  - **The requests:** `PUT /v1/trusted-root` with `{"public_key"}` makes the caller's root, in place of their last one, and answers the root and the intermediate; `GET` answers the caller's root in the store; `DELETE` removes it. At the engine, `PUT` and `DELETE /v1/ca`, for `ca show` and `ca rm`.
  - **One request on a user's root at a time:** a second, while one makes or removes it, is refused as `conflict`. The engine sends one at a time, so only a member calling the daemon directly meets it.
  - **A request cut off converges without a person.** The daemon finishes a request whose caller left, so a root may be in the store whose intermediate never reached the engine. No one can sign under it. The engine asks only when it holds no CA, or the store does not hold its root, so its next `ca show` asks again and the new root replaces that one. Two `ca show` at once make one CA: the engine handles one CA request at a time, and the second finds the first's CA and the store holding its root.
  - **A root the store no longer holds is replaced by `ca show`,** as after a root taken out behind the engine or the daemon removed and installed again: a CA whose root the workstation does not trust is not working, so this replaces no working CA. The engine no longer puts its root back at its start: the daemon takes no certificate.
  - **A lost engine record:** the next `ca show` makes a new CA, whose root replaces the old one in the store. `ca rm` with no CA held still has the daemon take the user's root out of the store, such as one a cut-off request left.
  - **The store family** is told by its tool and its folder: `update-ca-trust` and `/etc/pki/ca-trust/source/anchors` for Fedora, `update-ca-certificates` and `/usr/local/share/ca-certificates` for Debian and Ubuntu. Neither or both is refused as unsupported, with nothing changed. Fedora uses the anchors folder and `update-ca-trust extract`, not `trust anchor`, so the file's name says whose it is.
  - **A removal repeated finishes one cut off:** the daemon rebuilds when it deleted the anchor, or the bundle still holds the user's root, and checks the bundle after. The record marks a CA being removed before the daemon is asked, so a `ca rm` cut off is finished by the same command, the next `ca show` or the next start.
  - **`ca rm` with a CA held is refused while a namespace exists.** Nothing uses the CA yet; once services do, removing it under a namespace would leave their certificates untrusted.
  - **Of the ways to close other purposes,** the build uses the CAs' own purpose (server authentication only), which Go, OpenSSL, GnuTLS and NSS hold a leaf to and Fedora's store reads to keep the root out of its email and code-signing bundles, and the email and URI limits. **Not used:** trust for server authentication set in the store, which Debian's store cannot hold; a subject limit, since a directory-name limit makes Go refuse every certificate under the CA.
  - **If a later service needs client certificates** under the CA, this rule changes then.
  - **Why exact and not "no wider":** exact is one comparison to get right. A release that changes the allowed ranges makes the engine's CA fail the rule until `ca rm` and `ca show`.
  - **The engine's record** changes the table of #455's first form in place (`ca`: the engine's key, the intermediate, the root, the state). That form was never released.
  - **Removing the dev platform** runs `autark8s-dev-netd --remove-roots` as root before the daemon is removed: it deletes every user's anchor and rebuilds the store. Removing the engine runs `ca rm` first.
  - **The unit:** the root daemon may write the trust store's folders only (`ReadWritePaths`), and its `UMask` is `0022`, since Debian's tool writes the bundle with the process's umask and every user must read it.
- **Needs from autark8s:** a way to hand a private root to each part of a cluster that calls an HTTPS stand-in (#456, Q19; findings.md, "Which parts of autark8s need a private root").

## The root daemon

### Names

| Name                                 | What                                                    | Decided                                    |
| ------------------------------------ | ------------------------------------------------------- | ------------------------------------------ |
| `autark8s-dev-netd`                  | The root daemon                                         | Ahmed, on the lead's recommendation (#208) |
| `/run/autark8s-dev/net.sock`         | Its socket                                              | Ahmed, on the lead's recommendation (#208) |
| `autark8s-dev`                       | The group the socket is open to                         | Ahmed (2026-12-06)                         |
| `a8s+` in firewalld's `trusted` zone | The permanent binding the install adds for every `a8s*` | Ahmed, on the lead's recommendation (#266) |

### Its surface: narrow requests, each checking its own limit

- **Decided (Ahmed, on the lead's proposal):** the root daemon takes a fixed set of narrow requests and no others. Each checks its own limit and touches only what the daemon made for the caller. (2026-12-10, closed Q2; removals 2026-12-11; DNS redirect 2026-12-12)
- **The set, as design.md section 4's table:**
  - create a network, a host's uplink and a vSwitch;
  - change a network's or a vSwitch's ranges, by a repeated create;
  - attach and detach a host;
  - route and remove a domain;
  - redirect DNS and remove the redirect (see "Every namespace has its DNS service, as its resolver");
  - make, read and untrust the caller's root CA (see "A private CA: a root the root daemon makes and keeps no key of, and the engine's intermediate");
  - remove a host's uplink, a vSwitch and a network.
- **Why the removals and the range change (Ahmed, on the lead's recommendation):** a namespace's servers, vSwitches, ranges and domains come and go over its life, and a daemon that only adds and removes a whole network cannot follow them. (2026-12-11)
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

- **Decided (Ahmed):** the dev platform is a local development tool. The security boundary is between the group `autark8s-dev` and root. (2026-12-11, 2026-12-12)
  - Membership must give less than membership of the `libvirt` group does, which amounts to root.
  - Members are not guarded from each other, as with the `docker` and `libvirt` groups.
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
  - Removing a network whose bridge is gone deletes other users' detached taps and the network's table (`dev-platform/internal/netd/manager.go`, `RemoveNetwork`). It needs root to have deleted the bridge by hand. Not filed. (2026-12-12)

### Security findings known and left

From the nightly security audit of 2026-12-11. Each was recorded as known and left; where no reason was recorded, none is given.

- **A remove skips the owner check when the bridge is already missing.** Concerns: members of the group. No reason recorded; it is within the group, where one member affecting what another made is not a security finding (above).
- **A routed domain's resolver sits on an unprivileged port,** so another local user could listen there while the owner's DNS server is down. Concerns: any local user, not only members. No reason recorded.
- **The root daemon runs unconfined under SELinux.** Concerns: the workstation as a whole. No reason recorded.
- **A key registered with a namespace's Git service, a read key too, can make a repository there and push to the one it made** (findings.md, "Soft Serve as the Git service"). It owns that repository, which every registered key of the namespace reads; removing the key ends its access, and the repository stays. It cannot make a user or change a setting; what else a key can do until the engine's next sync is in dev-platform/README.md, "The Git service". Concerns: a namespace's own clusters, which hold read keys. Accepted (Ahmed, 2026-12-13): a namespace's clusters are its user's own.
- **A write key registered with a namespace's Git service can raise a read key to write, or lower another key, on a repository the engine made,** with Soft Serve's `repo collab` commands, until the engine's next sync sets every key's level back to the record's. Concerns: the keys a namespace's user registered. Accepted (Ahmed, 2026-12-13): see the rule below.
- **A member of the group can have every user of the workstation trust a root,** whose one intermediate signs for names under `.internal` and the private and documentation addresses, and so serve those names and addresses to the other users with a certificate they accept, wherever the member can reach their traffic. Concerns: the workstation's other users, including names a corporate network serves under `.internal` or on private addresses. Known from the design (#450): the limit is what the design takes as enough.
- **The intermediate's key sits in the user's record unencrypted,** as the TSIG secret and the Git admin key do: any process of the user can read it. Concerns: the user's own namespaces, and through the trust store the workstation's users, within the limit above. Left (#450), by the proportion below: a local test platform.
- **A client that takes a server's name from a certificate's common name without holding it to the name constraint** would accept a leaf of the intermediate for any name. OpenSSL and GnuTLS hold the common name to the DNS constraint and Go ignores it; no client tried ignored the constraint. Concerns: the workstation's users. Left (#450): not met.
- **Java does not check a CA's purpose,** and holds a subject to the DNS limit only when it reads as a DNS name. So Java accepts a code-signing certificate the intermediate signs, and a client certificate for a name under `.internal` or a subject such as `CN=Example Admin`. Proven with Fedora's OpenJDK 27, Debian's 21, Ubuntu's 25 and Temurin 27 (findings.md, "The chain of two, tried"). Java holds server certificates to the name limit: the gap Java had with the root alone is closed. Concerns: a Java service that takes client CAs from the system store and trusts a subject, and `jarsigner -verify` against the system store. Left (review of #455's rework): nothing in a CA closes it.
- **OpenSSL does not check a CA's purpose for code signing,** so on Debian and Ubuntu, whose store has one bundle for every purpose, it accepts a code-signing certificate the intermediate signs (OpenSSL 3.5.10 and 3.5.5). Debian's and Ubuntu's GnuTLS ignores the URI limit (3.8.9 and 3.8.12). Concerns: a code-signing check against the system bundle, and a client that takes a URI's host from the certificate. Left (review of #455's rework). GnuTLS now refuses a client certificate under the intermediate.
- **On Debian and Ubuntu with `ca-certificates-java`, Java's store lags the system store:** the daemon's sandbox stops Java's hook and the update goes on without it, so Java's store takes the root at the next update outside the daemon (apt, or by hand). On Debian that update also keeps a root that was removed. Concerns: usability more than safety: a removed root has no key, and `ca rm` deleted the intermediate's. Left (#455).
- **Each trust request runs the store's tool,** about 2 seconds, one request at a time, so a member can slow other members' requests. Concerns: members of the group, as with the shared cap on connections. Left (#450).
- **The rule for the Git service's hardening (Ahmed, 2026-12-13):** the Git service is a private stand-in for someone testing their own autark8s project, on their own workstation or at most on a server a platform team shares for testing. It is not deployed on the Internet or offered to teams at large, and its hardening goes as far as that use needs and no further: `git-key rm` ends a key's access, and what a registered key can do beyond its access is recorded rather than defended against in code.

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

- **Decided (Ahmed):** the engine plays the provider on one bridge of the workstation, as in design.md section 4. (2026-12-06)
- **Proven (lead and Ahmed, from a spike):** the model works, with a VLAN-aware bridge, so attaching a host to a vSwitch is one request, and an exception in Docker's forward chain (findings.md, "The network model, tried"). (2026-12-10)
- **Rejected:** an isolated network namespace for the provider's network, which would need forwarding to reach an ingress from the workstation.

### A vSwitch's subnets are public, and the workstation routes them

- **Decided (Ahmed):** the workstation routes a vSwitch's subnets as a provider routes a public subnet: to and from a host's public address, another vSwitch, another namespace and the internet. No rule makes a vSwitch private. What is private on a vSwitch has no gateway. See design.md section 4. (2026-12-12)
- **Why:** in a project a vSwitch's subnets are the public subnets the provider routes to it, each with the provider's gateway, and a cluster's public addresses are blocks inside them (`docs/project/topology.md`, `vswitches/<name>.yaml`; `design/research/hetzner.md`). With a rule against it, a host or a cluster off a vSwitch could not reach a public ingress on it, such as a remote writer reaching the central observability cluster. That works on real hardware.
- **How to apply:** before a rule that makes the dev platform's network stricter "as a provider is", read what a project declares for that part (`docs/project/`) and the provider research (`design/research/`), and name the page in the decision.
- **Not observed:** no cluster's ingress has run on the dev platform yet.
- **Not a fault:** a vSwitch's subnet reaching the internet, or another namespace reaching a vSwitch (#287). No issue is filed for either.
- **Rejected:** the workstation not routing between a namespace's bridge and its vSwitches, or between two vSwitches (#289, 2026-12-12). It took a vSwitch's subnets for private ones; the topology page was not read before it was recommended.

### The engine does not configure a guest for a vSwitch

- **Decided (the lead, in the brief for #281; from design.md section 4):** a server tags the VLAN itself, as on real hardware. (2026-12-11)

### Only traffic that leaves a network is checked

- **Decided (Ahmed, on the lead's recommendation):** a packet the workstation would route out of a network, with a source outside that network's ranges, goes no further. (2026-12-11; from #211, 2026-12-10)
- **Decided (Ahmed, confirming the worker's choice on #218):** between the VMs of one network, every source address and both IP families pass, whether or not `br_netfilter` is loaded. (2026-12-11)
- **Decided (Ahmed, on the lead's recommendation, after a review of #234):** what the workstation routes from a network back into the same network, between two of its subnets or between a vSwitch and its bridge, is not checked either. (2026-12-11)
- **Why:** a provider's switch does not filter between two servers on it. A cluster's nodes talk from pod addresses, and DHCP starts from `0.0.0.0`. A packet routed back into its network never leaves it, and a network belongs to one user; a stricter rule would add logic to the root daemon to protect an environment from itself.
- **Cost:** one VM can use another's address inside its own network, as on a real switch.
- **Known gaps in the tests:** findings.md, "Known gaps of the root daemon".
- **Rejected:** checking everything that passes through the workstation (2026-12-10), which with `br_netfilter` loaded also caught traffic between the VMs of one network: for the reasons above.

### A namespace that holds a cluster takes a documentation range

- **Decided (Ahmed):** the network daemon keeps accepting private ranges, and dev-platform/README.md says that a namespace that will hold a cluster takes a documentation range. Nothing refuses or warns. (2026-12-13, #413)
- **Why:** a host's firewall keeps a cluster's nodes off private addresses, and that rule stays (findings.md, "A cluster on two dev platform hosts"). The three documentation ranges are enough: most workstations cannot hold several namespaces at once, and one namespace holds several clusters and their VMs.
- **Comes back when:** someone needs more namespaces with clusters at once than the documentation ranges hold.
- **Rejected for now:** adding the benchmarking range `198.18.0.0/15` to the allowed ranges (the lead's proposal), and refusing private ranges.

### IPv4 only

- **Decided (Ahmed):** the dev platform stays IPv4 only. The workstation drops the IPv6 it would route out of a network; IPv6 to the workstation itself stays. (2026-12-11; the drop confirmed from the lead's brief on #211, 2026-12-10; IPv4 only on the lead's recommendation, 2026-12-13)
- **Why:** autark8s configures no IPv6 on hosts or clusters, so nothing would use it. The drop is there because the forged-source rule matches IPv4 only, IPv6 forwarding is on on the workstation, and a network has no IPv6 range to allow.
- **Decided (Ahmed):** no IPv6 is a limit of scope, not a security rule. (2026-12-12)
  - **How to apply (the lead's reading):** a gap or an asymmetry in what the workstation does with a network's IPv6 is not a security finding. It is judged by whether it confuses someone or breaks IPv4. Forged IPv4 sources stay a security rule.
- **Revisit when:** autark8s gains IPv6 for hosts or clusters. A network then gets an IPv6 range, and the drop becomes the same source check as for IPv4.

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

**Decided (Ahmed):** every `autark8s-dev` command is a noun, then a verb, as in the `autark8s` CLI: `ca show`, `ca rm`. (2026-12-14)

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
- **Decided (the lead, in the brief for #263):** an image is a cloud disk image that carries cloud-init, as design.md section 7's "ordinary Linux image with the admins' SSH keys" needs. (2026-12-11)
- **Decided (the lead, in the brief and after review of #269):** a reset is QEMU's reset in place, and a power cut and a start when QEMU's control socket does not answer within 5 seconds. A stop asks the guest to shut down and cuts the power after 30 seconds, or at once when the socket does not answer within 5 seconds (dev-platform/README.md, "Servers"). (2026-12-11)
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

| Name                                                                                                    | What                                                                    | Decided                                    |
| ------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- | ------------------------------------------ |
| `autark8s-dev service start\|stop\|ls\|rm\|show <service> --namespace <ns>`                             | Services: one set of verbs for every service, not a command per service | Ahmed, on the lead's proposal (#377)       |
| `autark8s-dev zone add\|rm\|ls <name> --namespace <ns>`                                                 | Zones                                                                   | Ahmed, on the lead's proposal (#377)       |
| A service is named by its namespace and kind, with no ID                                                | Addressing a service                                                    | The lead (2026-12-13)                      |
| `git`                                                                                                   | The Git service's kind, beside `dns`                                    | Ahmed, on the lead's proposal (2026-12-13) |
| `autark8s-dev repo add\|rm\|ls <name> --namespace <ns>`                                                 | Repositories of a namespace's Git service                               | Ahmed, on the lead's proposal (2026-12-13) |
| `autark8s-dev git-key add\|rm\|ls <name> --namespace <ns> --key <public key file> --access read\|write` | Keys of a namespace's Git service                                       | Ahmed, on the lead's proposal (2026-12-13) |

### A service is a rootless Podman container

- **Decided (Ahmed, on the lead's recommendation):** each service is a rootless Podman container on the host's network, run as a unit of the user's systemd session, with its image pinned by digest. The DNS service is BIND 9.20, which the spike proved with the pinned external-dns and cert-manager. (2026-12-12; closed the "how" of Q10)
- **Why:** one way to run every service, the same version for everyone, and Renovate keeps the digests current.
- **Cost:** Podman becomes a requirement of the dev platform.
- **Rejected:**
  - The distro's packages: versions differ per distro, and some services are packaged nowhere.
  - Our own Go code for each: fine for DNS alone, not for an ACME CA or S3.

### Every namespace has its DNS service, as its resolver

- **Decided (Ahmed):** the engine always starts the DNS service for a namespace, and every server's seed names the namespace's gateway as its resolver. The service is made and removed with its namespace, so Podman and the pinned BIND image are needed to create one. (2026-12-13)
  - **Why:** the order of commands does not matter.
  - **Rejected:** choosing the resolver by whether the service existed when the server was created (the lead's proposal): that made the order of commands matter.
- **Decided (Ahmed, on the lead's recommendation):** the root daemon redirects DNS arriving on a namespace's gateway address from its own network to that namespace's DNS service on a high port. Servers and clusters use the gateway as an ordinary resolver. Its limits are in design.md section 4 and dev-platform/README.md, "The requests". (2026-12-12; closed Q11)
  - The redirect is kept in a table of its own that a network's re-render does not touch (the lead's proposal; 2026-12-13).
  - **Why:** a resolver is on port 53, which the user cannot bind, and a host's `resolv.conf` and a Talos node's nameservers take no port.
  - **Rejected:** giving everything an address and a port, since nodes could not resolve the names at all; lowering the system's unprivileged port limit to 53, since any user could then bind low ports.
- **Decided (the lead):** how BIND forwards, keeps namespaces apart, reloads and keeps zones unique, and that only `service show` shows the TSIG secret, as in design.md section 7 and dev-platform/README.md, "Services". (2026-12-13)
- **Decided (Ahmed, on the lead's proposal):** the engine generates a namespace's TSIG key. `service show dns` prints it. (2026-12-13, #377)
- **On the workstation:** the DNS server needs no privileged port and runs as the user; systemd-resolved takes a resolver's address and port (findings.md, "The network model, tried"). (2026-12-10)

## The build order, and what is postponed

### The engine's design and its steps

- **Decided (Ahmed):** the design of the engine and its steps are approved. (2026-12-11, #240) The steps as they stand are design.md section 8; the order of the services after step 7 follows the cluster spike, below.
- **Decided (Ahmed):** the engine is built in more and smaller steps than "servers, then services". (2026-12-11)

### Step 6 waits until it is needed

- **Decided (Ahmed, on the lead's recommendation):** adding and removing a namespace's ranges after it exists is not built now. (2026-12-12)
- **Why:** a namespace takes every range at create, and removing and creating it again is cheap. Nothing coming up needs more: the first host install of a release candidate uses one range.
- **Comes back when:** someone grows a running environment across subnets.

### Architecture reviews

- **Decided (Ahmed):** an architecture review of `dev-platform/` runs on `main` every Monday and Thursday. (2026-12-13)

### A cluster spike after DNS, then the remaining services

- **Decided (Ahmed, on the lead's recommendation):** after step 7 (services and DNS), a spike brings up two hosts and one small cluster on the dev platform, with a real outside party wherever a service does not exist yet. The remaining services are built in the order the spike shows. (2026-12-12)
- **Why:** nothing above the host layer has run on the dev platform: Talos nodes nested in host VMs, the cluster's network, the size of a fixture. A services-first order met these last.
- **Decided (Ahmed, on the lead's recommendation), for the spike (#403):** (2026-12-13)
  - **No real credentials.** The Git host is a throwaway repository served over SSH from the workstation. OpenTofu's state is on local disk, if the roots allow it. The platform comes from the public registry.
  - **No certificates.** A public CA issues nothing for an `.internal` name, and a real domain would bring in a real DNS provider in place of the dev platform's DNS service. The spike runs without certificates and records what breaks.
- **The lead's call:** the spike's project is a new one made by `autark8s init`, as a stranger's would be, with two hosts and one cluster. (2026-12-13)

## How the work is run

### The shared test laptop, commits and hooks

- **How to apply (lead):** one worker at a time has the test laptop for a live proof. A run that reloads or restarts firewalld, restarts Docker, loads `br_netfilter` or reboots is cleared with the laptop's other users first. Both live proofs hold one lock for the whole run (#270). (2026-12-11)
- **Decided (Ahmed):** a hook is never skipped with `--no-verify`. On the shared test laptop the pre-push hook is turned off for the user by the git config key `autark8s.prePush`, value `off` (#396), and CI is relied on: workers there run the check that covers their change, push, and read the pull request's checks before they report. Commits are not rewritten, unpushed ones included. (2026-12-13)
- **Why:** see findings.md, "The shared test laptop". CI runs the same checks on every pull request.
