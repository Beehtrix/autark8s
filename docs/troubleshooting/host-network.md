# A host's bridges, VLAN port, routes or firewall aren't as expected

The `network` role builds a bridge for each cluster network on a host: `br-vlan<vlan>`, with the port `vlan<vlan>` on the uplink, for clusters on a vSwitch, and `br-local-<id>`, with no port, otherwise. The examples use VLAN 4000. `<mac>` is the host file's `hardware.uplink.mac`.

The role refuses before any change when the host isn't as it expects, and says what it found. `autark8s host configure <host> -- --diff` shows the profiles it would write and what differs, on a host that has been set up once.

## Healthy

```
for n in $(ls /sys/class/net); do [ -e /sys/class/net/$n/device ] && echo "$n $(ethtool -P $n)"; done
ip -4 route show default
nmcli -f NAME,UUID,TYPE,DEVICE,FILENAME connection show
ip -d addr show br-vlan4000; ip -d link show vlan4000
sysctl net.ipv4.ip_forward net.ipv4.conf.br-vlan4000.send_redirects
test -d /sys/module/br_netfilter && echo loaded || echo absent
busctl get-property org.freedesktop.NetworkManager /org/freedesktop/NetworkManager org.freedesktop.NetworkManager Checkpoints
systemctl is-active autark8s-firewall; nft list table inet autark8s
systemctl show virtqemud.service -p After --value | tr ' ' '\n' | grep network-online
virsh net-list --all
```

- **The uplink:** exactly one physical NIC prints `Permanent address: <mac>`. The default route is on it, and its active profile is the install's, `uplink`, in `/etc/NetworkManager/system-connections/`. The role never writes that profile.
- **The role's profiles:** `autark8s-br-vlan4000` and `autark8s-vlan4000`, and nothing else named `autark8s-`.
- **The bridge:** no IPv4 address (`ip -br addr show br-vlan4000`), `mtu 1400` on a vSwitch, `stp_state 0`, and a MAC that isn't `<mac>`.
- **The VLAN port:** `vlan4000@<uplink>`, `vlan id 4000`, `mtu 1400`, `master br-vlan4000`.
- **Forwarding:** `ip_forward` is 1, the bridge's `send_redirects` is 0, and `br_netfilter` is absent, so bridged frames never cross the firewall's hooks.
- **Checkpoints:** `ao 0`. The role changes the network inside a NetworkManager checkpoint and destroys it when a new SSH session has confirmed the result.
- **The firewall:** `active`; the table has one forward rule for `br-out-*` and one masquerade rule for `10.33.0.0/16`, whatever the clusters, and no rule for port 53 or 67.
- **libvirt:** `virtqemud` is ordered after `network-online.target`, and `systemctl is-enabled virtnetworkd.socket` says `enabled`. Each cluster with VMs on the host has one libvirt network, `<cluster>-out` (`virsh net-list --all`: active, autostart yes), on `br-out-<id>` holding `10.33.<id>.1/24` (`ip -br addr show br-out-<id>`); libvirt adds no nft table and starts no dnsmasq for it. A node bridge has no libvirt network: VMs attach to it directly.

NetworkManager's own settings for this are in `NetworkManager --print-config`, under `[device-autark8s]`: `keep-configuration=no` and `allowed-connections=except:origin:nm-initrd-generator`.

## Causes seen

- **A checkpoint is listed (`ao 1 …`):** a run stopped between its change and its confirmation. NetworkManager rolls the change back by itself when the checkpoint's timeout ends. Run the role again afterwards.
- **`ip -d link show vlan4000` shows a lower device other than the uplink:** stop. `nmcli connection delete autark8s-vlan4000` (this changes the host), tell an admin, and leave the role off that host until it is understood. The VLAN's parent is a profile UUID, so this shouldn't happen.
- **The role refuses on a host it never ran on:** it expects no node bridge and no VLAN there. One left by hand is removed by hand first.
- **Everything on the host is right and traffic still doesn't pass:** [cross-vswitch-connectivity.md](cross-vswitch-connectivity.md).

## The way back

The role's changes are two kinds of files. From the initramfs over SSH, or from a rescue system, with the root unlocked and mounted ([host-boot-and-unlock.md](host-boot-and-unlock.md#the-way-back)), delete `/etc/NetworkManager/system-connections/autark8s-*` and `/etc/modprobe.d/autark8s-no-br-netfilter.conf`, and reboot. The uplink's profile was never changed, so the server answers on its main address again.
