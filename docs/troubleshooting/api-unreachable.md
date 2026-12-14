# A cluster's API doesn't answer

`kubectl` or `talosctl` at a cluster's API name times out, reports `EOF`, or is refused. The name points at every host that runs one of the cluster's control planes, and HAProxy on each passes the connection to a control plane by its TLS server name ([api-proxy.md](../../design/networking/api-proxy.md)). The examples use `ci` and `k8s.ci.infra.example.com`.

## Healthy

From your workstation:

```
dig +short k8s.ci.infra.example.com
curl -sk --resolve k8s.ci.infra.example.com:6443:<ip> https://k8s.ci.infra.example.com:6443/readyz
```

- **The name:** one address per host that runs a control plane of the cluster, as the `cluster` module's `dns_records` output lists them (`autark8s-tofu ci output dns_records`).
- **Each host:** `curl` prints `ok` through every address `dig` gave.

On each of those hosts:

```
systemctl status haproxy
journalctl -u haproxy -n 50
curl -s http://127.0.0.1:8405/metrics | grep -E '^haproxy_server_status\{.*(kubernetes|talos)_ci"'
nft list chain inet autark8s input | grep 6443
```

- **The service:** `active (running)`.
- **The log:** one line per connection: the client's address and port, the frontend (`kubernetes` or `talos`), `<backend>/<server>`, the times and the bytes. `kubernetes_ci/ci-cp-1` is ci's control plane `ci-cp-1`. `<NOSRV>` means no backend matched the server name, or no server was up.
- **The servers:** each control plane on this host has `state="UP"` at `1`. A backup, named after another host, is `UP` while that host's proxy answers.
- **The firewall:** the input chain accepts 6443 and 50000 on the host's address from the uplink.

## Causes seen

None yet.

## Likely causes

None of these has been seen on a running host; move one up to "Causes seen" when it is.

- **`dig` lacks a host:** the root's DNS wasn't applied after the topology changed. `autark8s-tofu ci plan` shows the record set changing.
- **The log shows `<NOSRV>` for every connection:** the client sent another server name, or none. The kubeconfig's and talosconfig's server must be the API name, not an address.
- **The proxy doesn't know the cluster:** the host playbook didn't run since the cluster got a control plane there. `grep k8s.ci.infra.example.com /etc/haproxy/haproxy.cfg` finds nothing; run `autark8s host configure <host> --apply`.
- **Every server is down, and the control plane runs:** Talos's firewall refuses the host. Compare `ip -4 addr show br-out-<id>` on the host (`10.33.<id>.1`) with the control plane's rules: `talosctl -n <node ip> get machineconfig -o yaml | grep -A8 'name: kube-apiserver$'` lists that address. Also `curl -sk https://10.33.<id>.<ip_last_octet>:6443/readyz` from the host should print `ok`.
- **The service doesn't start:** `journalctl -u haproxy -b` names the line of the config or the address it can't bind. The config binds the host's own address, so the address must be up when the service starts.
- **SELinux denies a bind or a connection:** `ausearch -m AVC -c haproxy` shows it. `semanage port -l | grep http_port_t` must list 6443, 50000 and 8405; the role labels them.
- **`kubectl` reports `EOF` on one address and the others work:** that host has no healthy control plane and no healthy backup. Check its servers above, and the other hosts' proxies.

## Reaching a control plane past the proxy

When no proxy passes connections on, a host still reaches the control planes it runs at their way-out addresses, and Talos admits the host there. From your workstation, with a kubeconfig you fetched earlier (an admin kubeconfig lasts 12 hours) or the sign-in one, `autark8s-kubeconfig ci --oidc`:

```sh
ssh -N -L 6443:10.33.<id>.<ip_last_octet>:6443 root@<host>
kubectl --server https://127.0.0.1:6443 --tls-server-name k8s.<cluster>.<DNS_DOMAIN> get nodes
```

`<id>` is the cluster's `id` and `<ip_last_octet>` the control plane's, both in `topology/clusters/<cluster>.yaml`; `<host>` is that control plane's `host`. `--tls-server-name` is needed because the certificate carries the API name, not `127.0.0.1`.
