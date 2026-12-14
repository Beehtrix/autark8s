// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Exec runs one of the workstation's tools with a fixed argument list and returns what it printed.
type Exec func(ctx context.Context, stdin, tool string, args ...string) (string, error)

// ToolError is a tool that is not installed, or that failed.
type ToolError struct {
	Tool    string
	Args    []string
	Missing bool
	Stderr  string
	// ExitCode is the tool's exit status, or -1 when it did not exit.
	ExitCode int
}

func (e *ToolError) Error() string {
	if e.Missing {
		return e.Tool + " is not installed"
	}
	return fmt.Sprintf("%s %s: %s", e.Tool, strings.Join(e.Args, " "), strings.TrimSpace(e.Stderr))
}

// toolDirs are the only folders a tool is run from.
var toolDirs = []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"}

// RunTool is the Exec of a real workstation: no shell, a fixed search path and an empty environment.
func RunTool(ctx context.Context, stdin, tool string, args ...string) (string, error) {
	var path string
	for _, dir := range toolDirs {
		candidate := filepath.Join(dir, tool)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			path = candidate
			break
		}
	}
	if path == "" {
		return "", &ToolError{Tool: tool, Args: args, Missing: true}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=" + strings.Join(toolDirs, ":"), "LC_ALL=C"}
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		exitCode := -1
		var exited *exec.ExitError
		if errors.As(err, &exited) {
			exitCode = exited.ExitCode()
		}
		return stdout.String(), &ToolError{Tool: tool, Args: args, Stderr: stderr.String() + " (" + err.Error() + ")", ExitCode: exitCode}
	}
	return stdout.String(), nil
}

// Linux is the System of a Linux workstation, through its own tools.
type Linux struct {
	Exec Exec
	// UFWConfig is ufw's settings file, and ForwardingFile the kernel's IPv4 forwarding switch, which is only read.
	UFWConfig      string
	ForwardingFile string
	// Root is the folder the system trust store's files are under.
	Root string
}

// NewLinux returns the System of this workstation.
func NewLinux() *Linux {
	return &Linux{Exec: RunTool, UFWConfig: "/etc/ufw/ufw.conf", ForwardingFile: "/proc/sys/net/ipv4/ip_forward", Root: "/"}
}

func (l *Linux) TrustStore(context.Context) (TrustStore, error) {
	return findTrustStore(l.Root, l.Exec)
}

const (
	firewalldZone = "trusted"
	// firewalldNotRunning is firewall-cmd's NOT_RUNNING exit code.
	firewalldNotRunning = 252
	dockerChain         = "DOCKER-USER"
	resolveBus          = "org.freedesktop.resolve1"
)

type ipLink struct {
	Name     string   `json:"ifname"`
	Master   string   `json:"master"`
	Parent   string   `json:"link"`
	Alias    string   `json:"ifalias"`
	Flags    []string `json:"flags"`
	LinkInfo struct {
		Kind string `json:"info_kind"`
		Data struct {
			ID            int `json:"id"`
			VLANFiltering int `json:"vlan_filtering"`
		} `json:"info_data"`
	} `json:"linkinfo"`
}

type ipAddresses struct {
	Name      string `json:"ifname"`
	Addresses []struct {
		Local  string `json:"local"`
		Prefix int    `json:"prefixlen"`
	} `json:"addr_info"`
}

type ipRoute struct {
	Dst  string `json:"dst"`
	Dev  string `json:"dev"`
	Type string `json:"type"`
}

// Links reads every interface with its IPv4 addresses.
func (l *Linux) Links(ctx context.Context) ([]Link, error) {
	var rawLinks []ipLink
	if err := l.readJSON(ctx, &rawLinks, "ip", "-details", "-json", "link", "show"); err != nil {
		return nil, err
	}
	var rawAddresses []ipAddresses
	if err := l.readJSON(ctx, &rawAddresses, "ip", "-json", "-4", "address", "show"); err != nil {
		return nil, err
	}
	addresses := map[string][]netip.Prefix{}
	for _, entry := range rawAddresses {
		for _, a := range entry.Addresses {
			addr, err := netip.ParseAddr(a.Local)
			if err != nil {
				return nil, fmt.Errorf("ip address show: %s: %w", entry.Name, err)
			}
			addresses[entry.Name] = append(addresses[entry.Name], netip.PrefixFrom(addr, a.Prefix))
		}
	}
	links := make([]Link, 0, len(rawLinks))
	for _, raw := range rawLinks {
		link := Link{
			Name: raw.Name, Kind: raw.LinkInfo.Kind, Master: raw.Master, Alias: raw.Alias,
			Addresses: addresses[raw.Name], Carrier: slices.Contains(raw.Flags, "LOWER_UP"),
		}
		switch link.Kind {
		case "vlan":
			link.Parent, link.VLAN = raw.Parent, raw.LinkInfo.Data.ID
		case "bridge":
			link.VLANFiltering = raw.LinkInfo.Data.VLANFiltering == 1
		}
		links = append(links, link)
	}
	return links, nil
}

// Routes reads the IPv4 routes of every table.
func (l *Linux) Routes(ctx context.Context) ([]Route, error) {
	var raw []ipRoute
	if err := l.readJSON(ctx, &raw, "ip", "-json", "-4", "route", "show", "table", "all"); err != nil {
		return nil, err
	}
	routes := make([]Route, 0, len(raw))
	for _, r := range raw {
		route := Route{Dev: r.Dev, Type: r.Type}
		switch {
		case r.Dst == "default":
			route.Dst = netip.PrefixFrom(netip.IPv4Unspecified(), 0)
		case strings.Contains(r.Dst, "/"):
			dst, err := netip.ParsePrefix(r.Dst)
			if err != nil {
				return nil, fmt.Errorf("ip route show: %w", err)
			}
			route.Dst = dst
		default:
			dst, err := netip.ParseAddr(r.Dst)
			if err != nil {
				return nil, fmt.Errorf("ip route show: %w", err)
			}
			route.Dst = netip.PrefixFrom(dst, 32)
		}
		routes = append(routes, route)
	}
	return routes, nil
}

// AddBridge makes the bridge and removes it again when it cannot be marked.
func (l *Linux) AddBridge(ctx context.Context, name, alias string) error {
	if err := l.run(ctx, "ip", "link", "add", "name", name, "type", "bridge", "vlan_filtering", "1", "stp_state", "0"); err != nil {
		return err
	}
	return l.finish(ctx, name, alias, "ip", "link", "set", "dev", name, "up")
}

// AddTap makes the tap and removes it again when it cannot be marked or joined to the bridge.
func (l *Linux) AddTap(ctx context.Context, name, alias string, uid uint32, bridge string) error {
	user := strconv.FormatUint(uint64(uid), 10)
	if err := l.run(ctx, "ip", "tuntap", "add", "dev", name, "mode", "tap", "user", user, "vnet_hdr"); err != nil {
		return err
	}
	return l.finish(ctx, name, alias, "ip", "link", "set", "dev", name, "master", bridge, "up")
}

// AddVLAN lets the bridge itself carry the VLAN, then makes the VLAN interface.
func (l *Linux) AddVLAN(ctx context.Context, name, alias, bridge string, vlan int) error {
	id := strconv.Itoa(vlan)
	if err := l.run(ctx, "bridge", "vlan", "add", "vid", id, "dev", bridge, "self"); err != nil {
		return err
	}
	if err := l.run(ctx, "ip", "link", "add", "link", bridge, "name", name, "type", "vlan", "id", id); err != nil {
		return err
	}
	return l.finish(ctx, name, alias, "ip", "link", "set", "dev", name, "up")
}

func (l *Linux) BringUp(ctx context.Context, name, master string) error {
	if master == "" {
		return l.run(ctx, "ip", "link", "set", "dev", name, "up")
	}
	return l.run(ctx, "ip", "link", "set", "dev", name, "master", master, "up")
}

func (l *Linux) AddAddress(ctx context.Context, link string, address netip.Prefix) error {
	return l.run(ctx, "ip", "address", "add", address.String(), "dev", link)
}

func (l *Linux) DeleteAddress(ctx context.Context, link string, address netip.Prefix) error {
	return l.run(ctx, "ip", "address", "del", address.String(), "dev", link)
}

func (l *Linux) DeleteLink(ctx context.Context, name string) error {
	return l.run(ctx, "ip", "link", "delete", "dev", name)
}

func (l *Linux) AddPortVLAN(ctx context.Context, port string, vlan int) error {
	return l.run(ctx, "bridge", "vlan", "add", "vid", strconv.Itoa(vlan), "dev", port)
}

func (l *Linux) DeletePortVLAN(ctx context.Context, port string, vlan int) error {
	return l.run(ctx, "bridge", "vlan", "del", "vid", strconv.Itoa(vlan), "dev", port)
}

func (l *Linux) DeleteBridgeVLAN(ctx context.Context, bridge string, vlan int) error {
	return l.run(ctx, "bridge", "vlan", "del", "vid", strconv.Itoa(vlan), "dev", bridge, "self")
}

// Forwarding reads the kernel's switch.
func (l *Linux) Forwarding(context.Context) (bool, error) {
	current, err := os.ReadFile(l.ForwardingFile)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(current)) == "1", nil
}

// UnsupportedFirewall names ufw when its settings enable it.
func (l *Linux) UnsupportedFirewall(context.Context) (string, error) {
	raw, err := os.ReadFile(l.UFWConfig)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "ENABLED=yes") {
			return "ufw", nil
		}
	}
	return "", nil
}

// FirewalldBinding reads firewalld's version and whether its zone holds the interfaces' wildcard, at runtime and permanently.
func (l *Linux) FirewalldBinding(ctx context.Context) (FirewalldBinding, error) {
	var binding FirewalldBinding
	if _, err := l.Exec(ctx, "", "firewall-cmd", "--state"); err != nil {
		var tool *ToolError
		if ctx.Err() == nil && errors.As(err, &tool) && (tool.Missing || tool.ExitCode == firewalldNotRunning) {
			return binding, nil
		}
		return binding, errors.Join(ctx.Err(), err)
	}
	binding.Running = true
	version, err := l.Exec(ctx, "", "firewall-cmd", "--version")
	if err != nil {
		return binding, err
	}
	binding.Version = strings.TrimSpace(version)
	if binding.Runtime, err = l.query(ctx, "firewall-cmd", "--zone="+firewalldZone, "--query-interface="+interfaceWildcard); err != nil {
		return binding, err
	}
	binding.Permanent, err = l.query(ctx, "firewall-cmd", "--permanent", "--zone="+firewalldZone, "--query-interface="+interfaceWildcard)
	return binding, err
}

// query reads a firewall-cmd query's answer: it exits non-zero for "no" as for a failure.
func (l *Linux) query(ctx context.Context, tool string, args ...string) (bool, error) {
	out, err := l.Exec(ctx, "", tool, args...)
	switch strings.TrimSpace(out) {
	case "yes":
		return err == nil, err
	case "no":
		return false, nil
	}
	if err == nil {
		err = fmt.Errorf("%s %s answered %q", tool, strings.Join(args, " "), out)
	}
	return false, err
}

// SetNetworkRules replaces the table in one nftables transaction.
// Only traffic that leaves the network is checked: what leaves by the bridge itself, switched or routed, stays in it.
func (l *Linux) SetNetworkRules(ctx context.Context, table, bridge string, sources []netip.Prefix) error {
	elements := ""
	if len(sources) > 0 {
		listed := make([]string, len(sources))
		for i, source := range sources {
			listed[i] = source.String()
		}
		elements = "elements = { " + strings.Join(listed, ", ") + " }"
	}
	script := fmt.Sprintf(`table ip %[1]s
delete table ip %[1]s
table ip %[1]s {
	set sources {
		type ipv4_addr
		flags interval
		%[3]s
	}
	chain input {
		type filter hook input priority filter; policy accept;
		iifname "%[2]s" ip saddr != @sources counter drop
		iifname "%[4]s" ip saddr != @sources counter drop
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
		iifname "%[2]s" oifname != "%[2]s" ip saddr != @sources counter drop
		iifname "%[4]s" oifname != "%[2]s" ip saddr != @sources counter drop
	}
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		oifname != "%[2]s" ip saddr @sources ip daddr != @sources meta l4proto { tcp, udp } masquerade to :1024-65535
		oifname != "%[2]s" ip saddr @sources ip daddr != @sources masquerade
	}
}
table ip6 %[1]s
delete table ip6 %[1]s
table ip6 %[1]s {
	chain forward {
		type filter hook forward priority filter; policy accept;
		iifname "%[2]s" oifname != "%[2]s" counter drop
		iifname "%[4]s" oifname != "%[2]s" counter drop
	}
}
`, table, bridge, elements, protocol.VLANGlob(bridge))
	_, err := l.Exec(ctx, script, "nft", "-f", "-")
	return err
}

func (l *Linux) DeleteNetworkRules(ctx context.Context, table string) error {
	_, err := l.Exec(ctx, fmt.Sprintf("table ip %[1]s\ndelete table ip %[1]s\ntable ip6 %[1]s\ndelete table ip6 %[1]s\n", table), "nft", "-f", "-")
	return err
}

// SetDNSRedirect's chain runs just before the other DNAT chains, such as Docker's for a published port 53.
func (l *Linux) SetDNSRedirect(ctx context.Context, table, bridge string, to netip.AddrPort) error {
	script := fmt.Sprintf(`table ip %[1]s
delete table ip %[1]s
table ip %[1]s {
	chain prerouting {
		type nat hook prerouting priority dstnat - 1; policy accept;
		iifname "%[2]s" ip daddr %[4]s meta l4proto { tcp, udp } th dport 53 counter dnat to %[5]s
		iifname "%[3]s" ip daddr %[4]s meta l4proto { tcp, udp } th dport 53 counter dnat to %[5]s
	}
}
`, table, bridge, protocol.VLANGlob(bridge), to.Addr(), to)
	_, err := l.Exec(ctx, script, "nft", "-f", "-")
	return err
}

func (l *Linux) DeleteDNSRedirect(ctx context.Context, table string) error {
	_, err := l.Exec(ctx, fmt.Sprintf("table ip %[1]s\ndelete table ip %[1]s\n", table), "nft", "-f", "-")
	return err
}

func (l *Linux) DNSRedirect(ctx context.Context, table string) (netip.AddrPort, error) {
	var tables struct {
		Nftables []struct {
			Table *struct {
				Name string `json:"name"`
			} `json:"table"`
		} `json:"nftables"`
	}
	if err := l.readJSON(ctx, &tables, "nft", "--json", "list", "tables", "ip"); err != nil {
		return netip.AddrPort{}, err
	}
	found := false
	for _, o := range tables.Nftables {
		found = found || (o.Table != nil && o.Table.Name == table)
	}
	if !found {
		return netip.AddrPort{}, nil
	}
	var rules struct {
		Nftables []struct {
			Rule *struct {
				Expr []struct {
					DNAT *struct {
						Addr string `json:"addr"`
						Port uint16 `json:"port"`
					} `json:"dnat"`
				} `json:"expr"`
			} `json:"rule"`
		} `json:"nftables"`
	}
	if err := l.readJSON(ctx, &rules, "nft", "--json", "list", "table", "ip", table); err != nil {
		return netip.AddrPort{}, err
	}
	for _, o := range rules.Nftables {
		if o.Rule == nil {
			continue
		}
		for _, e := range o.Rule.Expr {
			if e.DNAT == nil {
				continue
			}
			addr, err := netip.ParseAddr(e.DNAT.Addr)
			if err != nil {
				return netip.AddrPort{}, fmt.Errorf("nft: the table %s sends DNS to %q", table, e.DNAT.Addr)
			}
			return netip.AddrPortFrom(addr, e.DNAT.Port), nil
		}
	}
	return netip.AddrPort{}, nil
}

func (l *Linux) AllowDockerForward(ctx context.Context, bridge string) error {
	return l.changeDockerRules(ctx, bridge, "-I")
}

func (l *Linux) DisallowDockerForward(ctx context.Context, bridge string) error {
	return l.changeDockerRules(ctx, bridge, "-D")
}

// changeDockerRules inserts (-I) or deletes (-D) the bridge's rules in Docker's chain of each family where it exists.
func (l *Linux) changeDockerRules(ctx context.Context, bridge, change string) error {
	for _, family := range dockerRules(bridge) {
		docker, err := l.succeeds(ctx, family.tool, "-w", "-S", dockerChain)
		if err != nil {
			return err
		}
		if !docker {
			continue
		}
		for _, rule := range family.rules {
			present, err := l.succeeds(ctx, family.tool, append([]string{"-w", "-C", dockerChain}, rule...)...)
			if err != nil {
				return err
			}
			if present == (change == "-I") {
				continue
			}
			if err := l.run(ctx, family.tool, append([]string{"-w", change, dockerChain}, rule...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

type dockerFamily struct {
	tool  string
	rules [][]string
}

// dockerRules accept, for IPv4, what a bridge and its VLAN interfaces forward and the answers to it, and for IPv6 only what the bridge switches between its own ports.
func dockerRules(bridge string) []dockerFamily {
	ipv4 := dockerFamily{tool: "iptables"}
	for _, name := range []string{bridge, bridge + ".+"} {
		ipv4.rules = append(ipv4.rules,
			[]string{"-i", name, "-j", "ACCEPT"},
			[]string{"-o", name, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
		)
	}
	ipv6 := dockerFamily{tool: "ip6tables", rules: [][]string{{"-i", bridge, "-o", bridge, "-j", "ACCEPT"}}}
	return []dockerFamily{ipv4, ipv6}
}

// DomainRouting reads the interface's DNS servers and domains from systemd-resolved.
func (l *Linux) DomainRouting(ctx context.Context, link string) (DomainRouting, error) {
	var routing DomainRouting
	iface, err := net.InterfaceByName(link)
	if err != nil {
		return routing, err
	}
	index := strconv.Itoa(iface.Index)
	object := fmt.Sprintf("/org/freedesktop/resolve1/link/_%x%s", index[0], index[1:])
	var servers struct {
		Data [][]json.RawMessage `json:"data"`
	}
	if err := l.readJSON(ctx, &servers, "busctl", "--system", "--json=short", "get-property", resolveBus, object, resolveBus+".Link", "DNSEx"); err != nil {
		return routing, fail(protocol.CodeUnsupported, "systemd-resolved does not answer for %s: %v", link, err)
	}
	for _, server := range servers.Data {
		var raw []byte
		var port uint16
		if len(server) != 4 || json.Unmarshal(server[1], (*byteList)(&raw)) != nil || json.Unmarshal(server[2], &port) != nil {
			return routing, fmt.Errorf("busctl: an unexpected DNSEx entry for %s", link)
		}
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			return routing, fmt.Errorf("busctl: an unexpected DNSEx address for %s", link)
		}
		if port == 0 {
			port = 53
		}
		routing.Resolvers = append(routing.Resolvers, netip.AddrPortFrom(addr, port))
	}
	var domains struct {
		Data [][]any `json:"data"`
	}
	if err := l.readJSON(ctx, &domains, "busctl", "--system", "--json=short", "get-property", resolveBus, object, resolveBus+".Link", "Domains"); err != nil {
		return routing, err
	}
	for _, domain := range domains.Data {
		name, ok := domain[0].(string)
		if !ok {
			return routing, fmt.Errorf("busctl: an unexpected Domains entry for %s", link)
		}
		routing.Domains = append(routing.Domains, name)
	}
	return routing, nil
}

func (l *Linux) SetDomainRouting(ctx context.Context, link string, resolver netip.AddrPort, domains []string) error {
	if err := l.run(ctx, "resolvectl", "dns", link, resolver.String()); err != nil {
		return err
	}
	routed := make([]string, len(domains))
	for i, domain := range domains {
		routed[i] = "~" + domain
	}
	if err := l.run(ctx, "resolvectl", append([]string{"domain", link}, routed...)...); err != nil {
		return err
	}
	return l.run(ctx, "resolvectl", "default-route", link, "false")
}

func (l *Linux) RevertDomainRouting(ctx context.Context, link string) error {
	return l.run(ctx, "resolvectl", "revert", link)
}

// byteList is a byte array as busctl prints one: a JSON list of numbers.
type byteList []byte

func (b *byteList) UnmarshalJSON(raw []byte) error {
	var numbers []uint8Number
	if err := json.Unmarshal(raw, &numbers); err != nil {
		return err
	}
	*b = make([]byte, len(numbers))
	for i, n := range numbers {
		(*b)[i] = byte(n)
	}
	return nil
}

// uint8Number keeps encoding/json from reading a list of bytes as base64.
type uint8Number uint8

// finish marks a new link with its alias and runs its last step; a link that fails either is deleted.
func (l *Linux) finish(ctx context.Context, name, alias string, last ...string) error {
	err := l.run(ctx, "ip", "link", "set", "dev", name, "alias", alias)
	if err == nil {
		err = l.run(ctx, last[0], last[1:]...)
	}
	if err != nil {
		return errors.Join(err, l.run(context.WithoutCancel(ctx), "ip", "link", "delete", "dev", name))
	}
	return nil
}

func (l *Linux) run(ctx context.Context, tool string, args ...string) error {
	_, err := l.Exec(ctx, "", tool, args...)
	return err
}

// succeeds says whether the tool succeeded; a tool cut off by the request's end is an error, not a no.
func (l *Linux) succeeds(ctx context.Context, tool string, args ...string) (bool, error) {
	err := l.run(ctx, tool, args...)
	if err != nil && ctx.Err() != nil {
		return false, errors.Join(ctx.Err(), err)
	}
	return err == nil, nil
}

func (l *Linux) readJSON(ctx context.Context, into any, tool string, args ...string) error {
	out, err := l.Exec(ctx, "", tool, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), into); err != nil {
		return fmt.Errorf("%s %s: %w", tool, strings.Join(args, " "), err)
	}
	return nil
}
