// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// scriptedExec answers each command line with what the real tool printed, and records the lines it was asked.
type scriptedExec struct {
	answers map[string]string
	failing map[string]bool
	// codes are the exit codes of failing lines; 1 when not given.
	codes map[string]int
	asked []string
}

func (s *scriptedExec) exec(_ context.Context, _, tool string, args ...string) (string, error) {
	line := tool + " " + strings.Join(args, " ")
	s.asked = append(s.asked, line)
	if s.failing[line] {
		code, given := s.codes[line]
		if !given {
			code = 1
		}
		return s.answers[line], &ToolError{Tool: tool, Args: args, Stderr: "failed", ExitCode: code}
	}
	return s.answers[line], nil
}

// changes are the command lines asked that begin with one of the prefixes.
func (s *scriptedExec) changes(prefixes ...string) []string {
	var lines []string
	for _, line := range s.asked {
		for _, prefix := range prefixes {
			if strings.HasPrefix(line, prefix) {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// The output of iproute2 7.0.0 for a bridge, its VLAN interface and a tap, cut to the fields a reader could meet.
const (
	ipLinkOutput = `[
{"ifindex":1,"ifname":"lo","link_type":"loopback"},
{"ifindex":2,"ifname":"a8s0","flags":["NO-CARRIER","BROADCAST","MULTICAST","UP"],"linkinfo":{"info_kind":"bridge","info_data":{"stp_state":0,"vlan_filtering":1,"vlan_protocol":"802.1Q"}},"ifalias":"autark8s-dev network uid=1000"},
{"ifindex":3,"ifname":"a8s0.4000","link":"a8s0","linkinfo":{"info_kind":"vlan","info_data":{"protocol":"802.1Q","id":4000,"flags":["REORDER_HDR"]}},"ifalias":"autark8s-dev vswitch"},
{"ifindex":4,"ifname":"a8s0-h1","flags":["BROADCAST","MULTICAST","UP","LOWER_UP"],"master":"a8s0","linkinfo":{"info_kind":"tun","info_data":{"type":"tap","pi":false,"vnet_hdr":true,"persist":true,"user":"ahi"},"info_slave_kind":"bridge"},"ifalias":"autark8s-dev uplink uid=1000"},
{"ifindex":5,"ifname":"docker0","linkinfo":{"info_kind":"bridge","info_data":{"vlan_filtering":0}}}
]`
	ipAddressOutput = `[
{"ifindex":1,"ifname":"lo","addr_info":[{"family":"inet","local":"127.0.0.1","prefixlen":8}]},
{"ifindex":2,"ifname":"a8s0","addr_info":[{"family":"inet","local":"198.51.100.1","prefixlen":24},{"family":"inet","local":"203.0.113.1","prefixlen":26}]},
{"ifindex":3,"ifname":"a8s0.4000","addr_info":[{"family":"inet","local":"192.0.2.1","prefixlen":29}]},
{"ifindex":4,"ifname":"a8s0-h1","addr_info":[]}
]`
	ipRouteOutput = `[
{"dst":"default","gateway":"192.168.1.254","dev":"enp13s0","protocol":"dhcp","metric":100,"flags":[]},
{"dst":"172.17.0.0/16","dev":"docker0","protocol":"kernel","scope":"link","flags":["linkdown"]},
{"dst":"10.8.0.5","gateway":"10.8.0.1","dev":"tun0","table":"51820","flags":[]},
{"type":"local","dst":"198.51.100.1","dev":"a8s0","table":"local","protocol":"kernel","scope":"host","flags":[]},
{"type":"broadcast","dst":"198.51.100.255","dev":"a8s0","table":"local","protocol":"kernel","scope":"link","flags":[]}
]`
)

func TestLinksReadsKindOwnerMarkAddressesAndCarrier(t *testing.T) {
	script := &scriptedExec{answers: map[string]string{
		"ip -details -json link show": ipLinkOutput,
		"ip -json -4 address show":    ipAddressOutput,
	}}
	links, err := (&Linux{Exec: script.exec}).Links(context.Background())
	must(t, err)
	want := []Link{
		{Name: "lo", Addresses: prefixes("127.0.0.1/8")},
		{Name: "a8s0", Kind: "bridge", Alias: protocol.NetworkAlias(1000), VLANFiltering: true, Addresses: prefixes("198.51.100.1/24", "203.0.113.1/26")},
		{Name: "a8s0.4000", Kind: "vlan", Parent: "a8s0", VLAN: 4000, Alias: vswitchAlias, Addresses: prefixes("192.0.2.1/29")},
		{Name: "a8s0-h1", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(1000), Carrier: true},
		{Name: "docker0", Kind: "bridge"},
	}
	if !reflect.DeepEqual(links, want) {
		t.Errorf("got  %+v\nwant %+v", links, want)
	}
}

func TestRoutesReadsDefaultSubnetHostAndLocalRoutes(t *testing.T) {
	script := &scriptedExec{answers: map[string]string{"ip -json -4 route show table all": ipRouteOutput}}
	routes, err := (&Linux{Exec: script.exec}).Routes(context.Background())
	must(t, err)
	want := []Route{
		{Dst: netip.MustParsePrefix("0.0.0.0/0"), Dev: "enp13s0"},
		{Dst: netip.MustParsePrefix("172.17.0.0/16"), Dev: "docker0"},
		{Dst: netip.MustParsePrefix("10.8.0.5/32"), Dev: "tun0"},
		{Dst: netip.MustParsePrefix("198.51.100.1/32"), Dev: "a8s0", Type: "local"},
		{Dst: netip.MustParsePrefix("198.51.100.255/32"), Dev: "a8s0", Type: "broadcast"},
	}
	if !reflect.DeepEqual(routes, want) {
		t.Errorf("got  %+v\nwant %+v", routes, want)
	}
}

func TestANewLinkThatCannotBeMarkedIsDeleted(t *testing.T) {
	script := &scriptedExec{failing: map[string]bool{"ip link set dev a8s0 alias autark8s-dev network uid=1000": true}}
	err := (&Linux{Exec: script.exec}).AddBridge(context.Background(), "a8s0", protocol.NetworkAlias(1000))
	if err == nil {
		t.Fatal("AddBridge succeeded without its alias")
	}
	if last := script.asked[len(script.asked)-1]; last != "ip link delete dev a8s0" {
		t.Errorf("the last command was %q", last)
	}
}

// boundExec is firewall-cmd 2.5.2 with the wildcard bound at runtime only: it prints "no" and exits 1 for a query
// whose answer is no.
func boundExec() *scriptedExec {
	return &scriptedExec{
		answers: map[string]string{
			"firewall-cmd --version":                                         "2.5.2\n",
			"firewall-cmd --zone=trusted --query-interface=a8s+":             "yes\n",
			"firewall-cmd --permanent --zone=trusted --query-interface=a8s+": "no\n",
		},
		failing: map[string]bool{"firewall-cmd --permanent --zone=trusted --query-interface=a8s+": true},
	}
}

func TestFirewalldBindingReadsTheWildcardNowAndAfterAReload(t *testing.T) {
	got, err := (&Linux{Exec: boundExec().exec}).FirewalldBinding(context.Background())
	must(t, err)
	if want := (FirewalldBinding{Running: true, Version: "2.5.2", Runtime: true}); got != want {
		t.Errorf("read %+v, want %+v", got, want)
	}
}

func TestFirewalldBindingOnlyNotRunningOrMissingMeansNoFirewalld(t *testing.T) {
	ctx := context.Background()
	stopped := &scriptedExec{failing: map[string]bool{"firewall-cmd --state": true}, codes: map[string]int{"firewall-cmd --state": 252}}
	got, err := (&Linux{Exec: stopped.exec}).FirewalldBinding(ctx)
	must(t, err)
	if got != (FirewalldBinding{}) || len(stopped.asked) != 1 {
		t.Errorf("with firewalld not running, read %+v and asked %v", got, stopped.asked)
	}
	missing := func(_ context.Context, _, tool string, args ...string) (string, error) {
		return "", &ToolError{Tool: tool, Args: args, Missing: true}
	}
	got, err = (&Linux{Exec: missing}).FirewalldBinding(ctx)
	must(t, err)
	if got != (FirewalldBinding{}) {
		t.Errorf("without firewall-cmd, read %+v", got)
	}
	for _, code := range []int{251, 253, 1, -1} {
		failed := &scriptedExec{failing: map[string]bool{"firewall-cmd --state": true}, codes: map[string]int{"firewall-cmd --state": code}}
		if _, err := (&Linux{Exec: failed.exec}).FirewalldBinding(ctx); err == nil {
			t.Errorf("firewall-cmd --state exiting %d read as firewalld not running", code)
		}
	}
}

func TestFirewalldBindingQueryWithNoClearAnswerIsAnError(t *testing.T) {
	ctx := context.Background()
	unanswered := boundExec()
	unanswered.answers["firewall-cmd --zone=trusted --query-interface=a8s+"] = ""
	unanswered.failing["firewall-cmd --zone=trusted --query-interface=a8s+"] = true
	if _, err := (&Linux{Exec: unanswered.exec}).FirewalldBinding(ctx); err == nil {
		t.Error("a query that failed with no answer read as an answer")
	}
	yesButFailed := boundExec()
	yesButFailed.failing["firewall-cmd --zone=trusted --query-interface=a8s+"] = true
	if _, err := (&Linux{Exec: yesButFailed.exec}).FirewalldBinding(ctx); err == nil {
		t.Error("a query that printed yes and failed read as yes")
	}
}

func TestDockerRulesOnlyWhereTheChainExistsAndOnlyOnce(t *testing.T) {
	ctx := context.Background()
	noChain := &scriptedExec{failing: map[string]bool{"iptables -w -S DOCKER-USER": true, "ip6tables -w -S DOCKER-USER": true}}
	must(t, (&Linux{Exec: noChain.exec}).AllowDockerForward(ctx, "a8s0"))
	must(t, (&Linux{Exec: noChain.exec}).DisallowDockerForward(ctx, "a8s0"))
	if got := noChain.changes("iptables -w -I", "iptables -w -D", "ip6tables -w -I", "ip6tables -w -D"); got != nil {
		t.Errorf("without the chain, asked %v", got)
	}

	halfThere := &scriptedExec{failing: map[string]bool{
		"iptables -w -C DOCKER-USER -o a8s0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT":   true,
		"iptables -w -C DOCKER-USER -o a8s0.+ -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT": true,
		"ip6tables -w -C DOCKER-USER -i a8s0 -o a8s0 -j ACCEPT":                                     true,
	}}
	must(t, (&Linux{Exec: halfThere.exec}).AllowDockerForward(ctx, "a8s0"))
	wantAdded := []string{
		"iptables -w -I DOCKER-USER -o a8s0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		"iptables -w -I DOCKER-USER -o a8s0.+ -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		"ip6tables -w -I DOCKER-USER -i a8s0 -o a8s0 -j ACCEPT",
	}
	if got := halfThere.changes("iptables -w -I", "ip6tables -w -I"); !reflect.DeepEqual(got, wantAdded) {
		t.Errorf("with two rules missing, added %v", got)
	}
	halfThere.asked = nil
	must(t, (&Linux{Exec: halfThere.exec}).DisallowDockerForward(ctx, "a8s0"))
	wantDeleted := []string{
		"iptables -w -D DOCKER-USER -i a8s0 -j ACCEPT",
		"iptables -w -D DOCKER-USER -i a8s0.+ -j ACCEPT",
	}
	if got := halfThere.changes("iptables -w -D", "ip6tables -w -D"); !reflect.DeepEqual(got, wantDeleted) {
		t.Errorf("with two rules present, deleted %v", got)
	}
}

func TestAProbeCutOffByTheRequestsEndIsNoAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	// killed is every tool as exec.CommandContext leaves it once the request's time is up.
	killed := func(_ context.Context, _, tool string, args ...string) (string, error) {
		return "", &ToolError{Tool: tool, Args: args, Stderr: " (signal: killed)"}
	}
	sys := &Linux{Exec: killed}
	for what, err := range map[string]error{
		"AllowDockerForward":    sys.AllowDockerForward(ctx, "a8s0"),
		"DisallowDockerForward": sys.DisallowDockerForward(ctx, "a8s0"),
		"FirewalldBinding":      func() error { _, err := sys.FirewalldBinding(ctx); return err }(),
	} {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s answered %v, want the deadline", what, err)
		}
	}
}

func TestUnsupportedFirewallNamesAnEnabledUFW(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct{ content, want string }{
		"enabled":  {"# /etc/ufw/ufw.conf\nENABLED=yes\nLOGLEVEL=low\n", "ufw"},
		"disabled": {"ENABLED=no\n", ""},
	}
	for name, c := range cases {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, []byte(c.content), 0o600))
		got, err := (&Linux{UFWConfig: path}).UnsupportedFirewall(context.Background())
		must(t, err)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
	got, err := (&Linux{UFWConfig: filepath.Join(dir, "absent")}).UnsupportedFirewall(context.Background())
	must(t, err)
	if got != "" {
		t.Errorf("without ufw: got %q", got)
	}
}

func TestForwardingReadsTheKernelsSwitch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ip_forward")
	for content, want := range map[string]bool{"0\n": false, "1\n": true} {
		must(t, os.WriteFile(path, []byte(content), 0o600))
		got, err := (&Linux{ForwardingFile: path}).Forwarding(context.Background())
		must(t, err)
		if got != want {
			t.Errorf("with %q in the switch: got %v", content, got)
		}
	}
}

// loopbackObject is systemd-resolved's object for the interface with index 1.
const loopbackObject = "busctl --system --json=short get-property org.freedesktop.resolve1 /org/freedesktop/resolve1/link/_31 org.freedesktop.resolve1.Link "

func TestDomainRoutingReadsResolvedsServersAndDomains(t *testing.T) {
	script := &scriptedExec{answers: map[string]string{
		loopbackObject + "DNSEx":   `{"type":"a(iayqs)","data":[[2,[198,51,100,1],5354,""],[2,[1,1,1,1],0,""]]}`,
		loopbackObject + "Domains": `{"type":"a(sb)","data":[["dev.internal",true],["ci.internal",true]]}`,
	}}
	routing, err := (&Linux{Exec: script.exec}).DomainRouting(context.Background(), "lo")
	must(t, err)
	want := DomainRouting{
		Resolvers: []netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:5354"), netip.MustParseAddrPort("1.1.1.1:53")},
		Domains:   []string{"dev.internal", "ci.internal"},
	}
	if !reflect.DeepEqual(routing, want) {
		t.Errorf("got %+v, want %+v", routing, want)
	}
}

func TestDomainRoutingWithoutResolvedIsUnsupported(t *testing.T) {
	script := &scriptedExec{failing: map[string]bool{loopbackObject + "DNSEx": true}}
	_, err := (&Linux{Exec: script.exec}).DomainRouting(context.Background(), "lo")
	var failure *protocol.Error
	if !errors.As(err, &failure) || failure.Code != protocol.CodeUnsupported || !strings.Contains(failure.Message, "systemd-resolved does not answer") {
		t.Errorf("got %v", err)
	}
}

func TestSetDomainRoutingSendsOnlyTheDomainsToTheResolver(t *testing.T) {
	script := &scriptedExec{}
	err := (&Linux{Exec: script.exec}).SetDomainRouting(context.Background(), "a8s0", netip.MustParseAddrPort("198.51.100.1:5354"), []string{"ci.internal", "dev.internal"})
	must(t, err)
	want := []string{
		"resolvectl dns a8s0 198.51.100.1:5354",
		"resolvectl domain a8s0 ~ci.internal ~dev.internal",
		"resolvectl default-route a8s0 false",
	}
	if !reflect.DeepEqual(script.asked, want) {
		t.Errorf("asked %v", script.asked)
	}
}

func TestRevertDomainRoutingDropsTheLinksServersAndDomains(t *testing.T) {
	script := &scriptedExec{}
	must(t, (&Linux{Exec: script.exec}).RevertDomainRouting(context.Background(), "a8s0"))
	if want := []string{"resolvectl revert a8s0"}; !reflect.DeepEqual(script.asked, want) {
		t.Errorf("asked %v", script.asked)
	}
}

func TestSetNetworkRulesRendersANetworksRuleset(t *testing.T) {
	var stdin string
	exec := func(_ context.Context, script, _ string, _ ...string) (string, error) {
		stdin = script
		return "", nil
	}
	sources := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/29"), netip.MustParsePrefix("198.51.100.0/24")}
	if err := (&Linux{Exec: exec}).SetNetworkRules(context.Background(), "autark8s_dev_7", protocol.BridgeName(7), sources); err != nil {
		t.Fatal(err)
	}
	want := `table ip autark8s_dev_7
delete table ip autark8s_dev_7
table ip autark8s_dev_7 {
	set sources {
		type ipv4_addr
		flags interval
		elements = { 192.0.2.0/29, 198.51.100.0/24 }
	}
	chain input {
		type filter hook input priority filter; policy accept;
		iifname "a8s7" ip saddr != @sources counter drop
		iifname "a8s7.*" ip saddr != @sources counter drop
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
		iifname "a8s7" oifname != "a8s7" ip saddr != @sources counter drop
		iifname "a8s7.*" oifname != "a8s7" ip saddr != @sources counter drop
	}
	chain postrouting {
		type nat hook postrouting priority srcnat; policy accept;
		oifname != "a8s7" ip saddr @sources ip daddr != @sources meta l4proto { tcp, udp } masquerade to :1024-65535
		oifname != "a8s7" ip saddr @sources ip daddr != @sources masquerade
	}
}
table ip6 autark8s_dev_7
delete table ip6 autark8s_dev_7
table ip6 autark8s_dev_7 {
	chain forward {
		type filter hook forward priority filter; policy accept;
		iifname "a8s7" oifname != "a8s7" counter drop
		iifname "a8s7.*" oifname != "a8s7" counter drop
	}
}
`
	if stdin != want {
		t.Errorf("nft read:\n%s\nwant:\n%s", stdin, want)
	}
}

func TestSetDNSRedirectRendersARedirectOfTheGatewaysPort53(t *testing.T) {
	var stdin string
	exec := func(_ context.Context, script, _ string, _ ...string) (string, error) {
		stdin = script
		return "", nil
	}
	err := (&Linux{Exec: exec}).SetDNSRedirect(context.Background(), "autark8s_dev_7_dns", protocol.BridgeName(7), netip.MustParseAddrPort("198.51.100.1:10053"))
	if err != nil {
		t.Fatal(err)
	}
	want := `table ip autark8s_dev_7_dns
delete table ip autark8s_dev_7_dns
table ip autark8s_dev_7_dns {
	chain prerouting {
		type nat hook prerouting priority dstnat - 1; policy accept;
		iifname "a8s7" ip daddr 198.51.100.1 meta l4proto { tcp, udp } th dport 53 counter dnat to 198.51.100.1:10053
		iifname "a8s7.*" ip daddr 198.51.100.1 meta l4proto { tcp, udp } th dport 53 counter dnat to 198.51.100.1:10053
	}
}
`
	if stdin != want {
		t.Errorf("nft read:\n%s\nwant:\n%s", stdin, want)
	}
}
