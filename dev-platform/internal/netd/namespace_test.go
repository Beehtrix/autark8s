// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"encoding/binary"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const namespaceVar = "AUTARK8S_DEV_NETD_TEST_IN_NAMESPACE"

// namespaceExec runs the kernel's tools for real and hides the ones that would reach the workstation's own daemons.
func namespaceExec(ctx context.Context, stdin, tool string, args ...string) (string, error) {
	switch tool {
	case "ip", "bridge", "nft":
		return RunTool(ctx, stdin, tool, args...)
	}
	return "", &ToolError{Tool: tool, Args: args, Missing: true}
}

// inNamespace runs the test again as root of a private user and network namespace, where the workstation's network is out of reach, and says whether this run is that one.
func inNamespace(t *testing.T) bool {
	t.Helper()
	if os.Getenv(namespaceVar) != "" {
		return true
	}
	unshare := []string{"unshare", "--user", "--map-root-user", "--net"}
	probe := "ip link add name p type bridge && ip link add link p name p.4000 type vlan id 4000 && ip tuntap add dev pt mode tap user 0 && bridge vlan show && nft list ruleset"
	if out, err := exec.Command(unshare[0], append(unshare[1:], "sh", "-c", probe)...).CombinedOutput(); err != nil {
		t.Skipf("this machine gives no private network namespace with bridges, VLANs, taps and nftables: %v: %s", err, out)
	}
	cmd := exec.Command(unshare[0], append(unshare[1:], os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")...)
	cmd.Env = append(os.Environ(), namespaceVar+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("in the namespace: %v\n%s", err, out)
	}
	t.Logf("in the namespace:\n%s", out)
	return false
}

// TestTheRequestsOnARealKernel runs the requests on the kernel of a private namespace.
func TestTheRequestsOnARealKernel(t *testing.T) {
	if !inNamespace(t) {
		return
	}

	ctx := context.Background()
	forwarding := filepath.Join(t.TempDir(), "ip_forward")
	must(t, os.WriteFile(forwarding, []byte("1\n"), 0o600))
	sys := &Linux{Exec: namespaceExec, UFWConfig: filepath.Join(t.TempDir(), "ufw.conf"), ForwardingFile: forwarding}
	m := NewManager(sys)
	tool := func(name string, args ...string) string {
		t.Helper()
		out, err := RunTool(ctx, "", name, args...)
		must(t, err)
		return out
	}

	// A bridge and a tap as a daemon killed between making and marking them leaves them.
	tool("ip", "link", "add", "name", "a8s0", "type", "bridge")
	tool("ip", "tuntap", "add", "dev", "a8s0-h1", "mode", "tap", "user", "0")

	// A tap as a daemon killed between marking it and joining it to the bridge leaves it.
	tool("ip", "tuntap", "add", "dev", "a8s0-h2", "mode", "tap", "user", "0")
	tool("ip", "link", "set", "dev", "a8s0-h2", "alias", protocol.UplinkAlias(0))

	// Every request twice: the second finds what the first made.
	for range 2 {
		_, err := m.CreateNetwork(ctx, 0, 0, networkSpec("198.51.100.1/24"))
		must(t, err)
		for _, host := range []int{1, 2} {
			_, err = m.CreateUplink(ctx, 0, host, 0)
			must(t, err)
		}
		_, err = m.CreateVSwitch(ctx, 0, 4000, 0, vswitchSpec("192.0.2.1/29"))
		must(t, err)
		must(t, m.Attach(ctx, 0, 4000, 1, 0))
		_, err = m.RedirectDNS(ctx, 0, 0, protocol.DNSRedirectSpec{To: netip.MustParseAddrPort("198.51.100.1:10053")})
		must(t, err)
	}

	links, err := sys.Links(ctx)
	must(t, err)
	slices.SortFunc(links, func(a, b Link) int { return strings.Compare(a.Name, b.Name) })
	want := []Link{
		{Name: "a8s0", Kind: "bridge", Alias: protocol.NetworkAlias(0), VLANFiltering: true, Addresses: prefixes("198.51.100.1/24")},
		{Name: "a8s0-h1", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(0)},
		{Name: "a8s0-h2", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(0)},
		{Name: "a8s0.4000", Kind: "vlan", Parent: "a8s0", VLAN: 4000, Alias: vswitchAlias, Addresses: prefixes("192.0.2.1/29")},
		{Name: "lo"},
	}
	if !reflect.DeepEqual(links, want) {
		t.Errorf("the links are\n%+v, want\n%+v", links, want)
	}
	if attached := tool("bridge", "-json", "vlan", "show", "dev", "a8s0-h1"); !strings.Contains(attached, `"vlan":4000`) {
		t.Errorf("host 1's tap carries %s", attached)
	}
	if own := tool("bridge", "-json", "vlan", "show", "dev", "a8s0"); !strings.Contains(own, `"vlan":4000`) {
		t.Errorf("the bridge itself carries %s", own)
	}
	if other := tool("bridge", "-json", "vlan", "show", "dev", "a8s0-h2"); strings.Contains(other, `"vlan":4000`) {
		t.Errorf("host 2's tap carries %s", other)
	}
	table := tool("nft", "list", "table", "ip", "autark8s_dev_0")
	for _, part := range []string{
		"elements = { 192.0.2.0/29, 198.51.100.0/24 }",
		`oifname != "a8s0" ip saddr @sources ip daddr != @sources meta l4proto { tcp, udp } masquerade to :1024-65535` + "\n",
		`oifname != "a8s0" ip saddr @sources ip daddr != @sources masquerade` + "\n",
	} {
		if !strings.Contains(table, part) {
			t.Errorf("the NAT table lacks %q:\n%s", part, table)
		}
	}

	redirect := tool("nft", "list", "table", "ip", "autark8s_dev_0_dns")
	for _, part := range []string{
		`iifname "a8s0" ip daddr 198.51.100.1 meta l4proto { tcp, udp } th dport 53 counter packets 0 bytes 0 dnat to 198.51.100.1:10053`,
		`iifname "a8s0.*" ip daddr 198.51.100.1 meta l4proto { tcp, udp } th dport 53 counter packets 0 bytes 0 dnat to 198.51.100.1:10053`,
	} {
		if !strings.Contains(redirect, part) {
			t.Errorf("the redirect table lacks %q:\n%s", part, redirect)
		}
	}

	if to, err := sys.DNSRedirect(ctx, "autark8s_dev_0_dns"); err != nil || to != netip.MustParseAddrPort("198.51.100.1:10053") {
		t.Errorf("the redirect read back is %v, %v", to, err)
	}
	if to, err := sys.DNSRedirect(ctx, "autark8s_dev_9_dns"); err != nil || to.IsValid() {
		t.Errorf("a missing table reads as %v, %v", to, err)
	}
	_, err = m.CreateNetwork(ctx, 0, 0, networkSpec("203.0.113.1/24"))
	wantError(t, err, protocol.CodeConflict, "198.51.100.1:10053 is where network 0's DNS is redirected")

	_, err = m.CreateNetwork(ctx, 1, 0, networkSpec("198.51.100.129/25"))
	wantError(t, err, protocol.CodeConflict, "overlaps the route 198.51.100.0/24 on a8s0")

	// A redirect table left by a network whose bridge was deleted behind the daemon is not inherited.
	must(t, sys.SetDNSRedirect(ctx, "autark8s_dev_2_dns", "a8s2", netip.MustParseAddrPort("203.0.113.1:10053")))
	_, err = m.CreateNetwork(ctx, 2, 0, networkSpec("203.0.113.1/24"))
	must(t, err)
	if to, err := sys.DNSRedirect(ctx, "autark8s_dev_2_dns"); err != nil || to.IsValid() {
		t.Errorf("a new network inherited the redirect %v, %v", to, err)
	}
	must(t, m.RemoveNetwork(ctx, 2, 0))

	must(t, m.Detach(ctx, 0, 4000, 1, 0))
	if detached := tool("bridge", "-json", "vlan", "show", "dev", "a8s0-h1"); strings.Contains(detached, `"vlan":4000`) {
		t.Errorf("after detaching, host 1's tap carries %s", detached)
	}

	must(t, m.RemoveNetwork(ctx, 0, 0))
	must(t, m.RemoveNetwork(ctx, 0, 0))
	links, err = sys.Links(ctx)
	must(t, err)
	if !reflect.DeepEqual(links, []Link{{Name: "lo"}}) {
		t.Errorf("after removal the links are %+v", links)
	}
	if rules := tool("nft", "list", "ruleset"); strings.TrimSpace(rules) != "" {
		t.Errorf("after removal nftables holds:\n%s", rules)
	}
}

// holdTap opens a tap as QEMU does, and returns what closes it.
func holdTap(t *testing.T, name string) func() {
	t.Helper()
	fd, err := syscall.Open("/dev/net/tun", syscall.O_RDWR, 0)
	must(t, err)
	var request [40]byte
	copy(request[:16], name)
	binary.NativeEndian.PutUint16(request[16:], syscall.IFF_TAP|syscall.IFF_NO_PI|0x4000)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TUNSETIFF, uintptr(unsafe.Pointer(&request[0]))); errno != 0 {
		t.Fatalf("TUNSETIFF %s: %v", name, errno)
	}
	return func() { _ = syscall.Close(fd) }
}

// TestTheRemovalsOnARealKernel runs the removals and a change of gateways on the kernel of a private namespace.
func TestTheRemovalsOnARealKernel(t *testing.T) {
	if !inNamespace(t) {
		return
	}

	ctx := context.Background()
	forwarding := filepath.Join(t.TempDir(), "ip_forward")
	must(t, os.WriteFile(forwarding, []byte("1\n"), 0o600))
	sys := &Linux{Exec: namespaceExec, UFWConfig: filepath.Join(t.TempDir(), "ufw.conf"), ForwardingFile: forwarding}
	m := NewManager(sys)
	tool := func(name string, args ...string) string {
		t.Helper()
		out, err := RunTool(ctx, "", name, args...)
		must(t, err)
		return out
	}
	addresses := func(link string) []netip.Prefix {
		t.Helper()
		links, err := sys.Links(ctx)
		must(t, err)
		found, _ := findLink(links, link)
		return found.Addresses
	}

	// The kernel's own default, under which deleting an address deletes the secondary addresses of its subnet.
	must(t, os.WriteFile("/proc/sys/net/ipv4/conf/default/promote_secondaries", []byte("0\n"), 0o644))
	_, err := m.CreateNetwork(ctx, 0, 0, networkSpec("198.51.100.1/24"))
	must(t, err)
	for _, host := range []int{1, 2} {
		_, err = m.CreateUplink(ctx, 0, host, 0)
		must(t, err)
	}
	_, err = m.CreateVSwitch(ctx, 0, 4000, 0, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	_, err = m.CreateVSwitch(ctx, 0, 4001, 0, vswitchSpec("10.9.0.1/24"))
	must(t, err)
	for _, vlan := range []int{4000, 4001} {
		must(t, m.Attach(ctx, 0, vlan, 1, 0))
	}

	release := holdTap(t, "a8s0-h1")
	wantError(t, m.RemoveUplink(ctx, 0, 1, 0), protocol.CodeConflict, "a8s0-h1 is held open")
	if attached := tool("bridge", "-json", "vlan", "show", "dev", "a8s0-h1"); !strings.Contains(attached, `"vlan":4001`) {
		t.Errorf("a refused removal changed host 1's tap: %s", attached)
	}
	release()
	for range 2 {
		must(t, m.RemoveUplink(ctx, 0, 1, 0))
	}
	if _, err := RunTool(ctx, "", "ip", "link", "show", "dev", "a8s0-h1"); err == nil {
		t.Error("host 1's tap is still there")
	}

	must(t, m.Attach(ctx, 0, 4001, 2, 0))
	for range 2 {
		must(t, m.RemoveVSwitch(ctx, 0, 4001, 0))
	}
	if _, err := RunTool(ctx, "", "ip", "link", "show", "dev", "a8s0.4001"); err == nil {
		t.Error("the VLAN interface of vSwitch 4001 is still there")
	}
	for _, port := range []string{"a8s0", "a8s0-h2"} {
		if carried := tool("bridge", "-json", "vlan", "show", "dev", port); strings.Contains(carried, `"vlan":4001`) {
			t.Errorf("%s still carries VLAN 4001: %s", port, carried)
		}
	}
	if own := tool("bridge", "-json", "vlan", "show", "dev", "a8s0"); !strings.Contains(own, `"vlan":4000`) {
		t.Errorf("the bridge no longer carries the other vSwitch: %s", own)
	}
	if table := tool("nft", "list", "table", "ip", "autark8s_dev_0"); !strings.Contains(table, "elements = { 192.0.2.0/29, 198.51.100.0/24 }") {
		t.Errorf("the rules' sources did not follow:\n%s", table)
	}

	// The gateway moves within its own range, then to another address of the same subnet.
	for _, gateways := range [][]string{{"198.51.100.1/25"}, {"198.51.100.5/25", "203.0.113.1/26"}} {
		_, err = m.CreateNetwork(ctx, 0, 0, networkSpec(gateways...))
		must(t, err)
		got := addresses("a8s0")
		slices.SortFunc(got, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
		if want := prefixes(gateways...); !reflect.DeepEqual(got, want) {
			t.Errorf("the bridge holds %v, want %v", got, want)
		}
	}
	if table := tool("nft", "list", "table", "ip", "autark8s_dev_0"); !strings.Contains(table, "elements = { 192.0.2.0/29, 198.51.100.0/25,") ||
		!strings.Contains(table, "203.0.113.0/26 }") {
		t.Errorf("the rules' sources did not follow:\n%s", table)
	}
	_, err = m.CreateVSwitch(ctx, 0, 4000, 0, vswitchSpec("192.0.2.17/29"))
	must(t, err)
	if got := addresses("a8s0.4000"); !reflect.DeepEqual(got, prefixes("192.0.2.17/29")) {
		t.Errorf("the vSwitch holds %v", got)
	}

	must(t, m.RemoveNetwork(ctx, 0, 0))
	links, err := sys.Links(ctx)
	must(t, err)
	if !reflect.DeepEqual(links, []Link{{Name: "lo"}}) {
		t.Errorf("after removal the links are %+v", links)
	}
	if rules := tool("nft", "list", "ruleset"); strings.TrimSpace(rules) != "" {
		t.Errorf("after removal nftables holds:\n%s", rules)
	}
}
