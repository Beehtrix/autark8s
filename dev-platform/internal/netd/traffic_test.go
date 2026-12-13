// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// A vm is the far end of a tap: it writes Ethernet frames into the tap and reads what the bridge sends out of it.
type vm struct {
	t    *testing.T
	file *os.File
	mac  net.HardwareAddr
}

// openTap attaches to a tap that exists, as QEMU does, without the virtio header.
func openTap(t *testing.T, name string, mac string) *vm {
	t.Helper()
	fd, err := syscall.Open("/dev/net/tun", syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	must(t, err)
	var request [40]byte
	copy(request[:syscall.IFNAMSIZ-1], name)
	binary.NativeEndian.PutUint16(request[syscall.IFNAMSIZ:], syscall.IFF_TAP|syscall.IFF_NO_PI)
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TUNSETIFF, uintptr(unsafe.Pointer(&request[0]))); errno != 0 {
		t.Fatalf("attach to tap %s: %v", name, errno)
	}
	file := os.NewFile(uintptr(fd), name)
	t.Cleanup(func() { file.Close() })
	hw, err := net.ParseMAC(mac)
	must(t, err)
	return &vm{t: t, file: file, mac: hw}
}

// send writes one frame from this VM to a MAC address.
func (v *vm) send(to net.HardwareAddr, packet packet) {
	v.t.Helper()
	frame := append(append(append([]byte{}, to...), v.mac...), packet.frame()...)
	if _, err := v.file.Write(frame); err != nil {
		v.t.Fatalf("write to %s: %v", v.file.Name(), err)
	}
}

// receive waits a second for a frame that carries the mark, and returns its source address.
func (v *vm) receive(mark string) (netip.Addr, bool) {
	v.t.Helper()
	must(v.t, v.file.SetReadDeadline(time.Now().Add(time.Second)))
	buf := make([]byte, 2048)
	for {
		n, err := v.file.Read(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return netip.Addr{}, false
		}
		must(v.t, err)
		frame := buf[:n]
		if len(frame) < 14 || !bytes.Contains(frame, []byte(mark)) {
			continue
		}
		if binary.BigEndian.Uint16(frame[12:14]) == 0x8100 {
			frame = append(frame[:12:12], frame[16:]...)
		}
		switch binary.BigEndian.Uint16(frame[12:14]) {
		case 0x0800:
			source, _ := netip.AddrFromSlice(frame[14+12 : 14+16])
			return source, true
		case 0x86dd:
			source, _ := netip.AddrFromSlice(frame[14+8 : 14+24])
			return source, true
		}
	}
}

// A packet is an IPv4 datagram to UDP port 9, or an IPv6 packet with no next header, carrying a mark, tagged with a VLAN unless it is 0.
type packet struct {
	src, dst netip.Addr
	mark     string
	vlan     uint16
}

func (p packet) frame() []byte {
	if p.vlan != 0 {
		untagged := p
		untagged.vlan = 0
		return append(binary.BigEndian.AppendUint16([]byte{0x81, 0x00}, p.vlan), untagged.frame()...)
	}
	payload := []byte(p.mark)
	if p.src.Is6() {
		header := make([]byte, 40)
		header[0] = 0x60
		binary.BigEndian.PutUint16(header[4:], uint16(len(payload)))
		header[6], header[7] = 59, 64
		copy(header[8:], p.src.AsSlice())
		copy(header[24:], p.dst.AsSlice())
		return append(append([]byte{0x86, 0xdd}, header...), payload...)
	}
	udp := make([]byte, 8)
	binary.BigEndian.PutUint16(udp[0:], 9)
	binary.BigEndian.PutUint16(udp[2:], 9)
	binary.BigEndian.PutUint16(udp[4:], uint16(8+len(payload)))
	header := make([]byte, 20)
	header[0] = 0x45
	binary.BigEndian.PutUint16(header[2:], uint16(20+len(udp)+len(payload)))
	header[8], header[9] = 64, 17
	copy(header[12:], p.src.AsSlice())
	copy(header[16:], p.dst.AsSlice())
	var sum uint32
	for i := 0; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(header[i:]))
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	binary.BigEndian.PutUint16(header[10:], ^uint16(sum))
	return append(append(append([]byte{0x08, 0x00}, header...), udp...), payload...)
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

// brNetfilter says whether the bridge hands its frames to the IPv4 and IPv6 hooks in this namespace, and makes it so when the module is loaded.
func brNetfilter(t *testing.T) bool {
	t.Helper()
	loaded := true
	for _, family := range []string{"iptables", "ip6tables"} {
		path := "/proc/sys/net/bridge/bridge-nf-call-" + family
		if _, err := os.Stat(path); err != nil {
			loaded = false
			continue
		}
		must(t, os.WriteFile(path, []byte("1\n"), 0o644))
	}
	return loaded
}

// TestTheBridgeSwitchesWhatTheRulesWouldDropWhenRouted sends frames through a network's taps on the kernel of a private namespace.
func TestTheBridgeSwitchesWhatTheRulesWouldDropWhenRouted(t *testing.T) {
	if !inNamespace(t) {
		return
	}
	if brNetfilter(t) {
		t.Log("br_netfilter is loaded: the bridge's frames pass the IPv4 and IPv6 hooks")
	} else {
		t.Log("br_netfilter is not loaded: the bridge's frames pass no IPv4 or IPv6 hook, so this shows nothing about it")
	}

	ctx := context.Background()
	forwarding := "/proc/sys/net/ipv4/ip_forward"
	must(t, os.WriteFile(forwarding, []byte("1\n"), 0o644))
	must(t, os.WriteFile("/proc/sys/net/ipv6/conf/all/forwarding", []byte("1\n"), 0o644))
	sys := &Linux{Exec: namespaceExec, UFWConfig: t.TempDir() + "/ufw.conf", ForwardingFile: forwarding}
	m := NewManager(sys)
	tool := func(args ...string) {
		t.Helper()
		_, err := RunTool(ctx, "", args[0], args[1:]...)
		must(t, err)
	}

	_, err := m.CreateNetwork(ctx, 0, 0, networkSpec("198.51.100.1/24"))
	must(t, err)
	for _, host := range []int{1, 2} {
		_, err = m.CreateUplink(ctx, 0, host, 0)
		must(t, err)
	}
	h1 := openTap(t, "a8s0-h1", "02:00:00:00:00:01")
	h2 := openTap(t, "a8s0-h2", "02:00:00:00:00:02")

	// The internet is a tap of the test's own, with an address of each family and a default route through it.
	tool("ip", "tuntap", "add", "dev", "net0", "mode", "tap", "user", "0")
	tool("ip", "address", "add", "203.0.113.1/24", "dev", "net0")
	tool("ip", "address", "add", "2001:db8:e::1/64", "dev", "net0", "nodad")
	tool("ip", "link", "set", "dev", "net0", "up")
	internet := openTap(t, "net0", "02:00:00:00:01:00")
	tool("ip", "neighbour", "replace", "203.0.113.10", "lladdr", internet.mac.String(), "dev", "net0", "nud", "permanent")
	tool("ip", "neighbour", "replace", "2001:db8:e::10", "lladdr", internet.mac.String(), "dev", "net0", "nud", "permanent")
	tool("ip", "route", "add", "default", "via", "203.0.113.10", "dev", "net0")
	tool("ip", "-6", "route", "add", "default", "via", "2001:db8:e::10", "dev", "net0")
	// The network has no IPv6 range; this one is the test's, so that IPv6 can be routed toward the network.
	tool("ip", "address", "add", "2001:db8:a::1/64", "dev", "a8s0", "nodad")
	tool("ip", "neighbour", "replace", "2001:db8:a::10", "lladdr", h1.mac.String(), "dev", "a8s0", "nud", "permanent")

	bridge := netMAC(t, "a8s0")
	broadcast := net.HardwareAddr{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	time.Sleep(200 * time.Millisecond)

	switched := []struct {
		what   string
		to     net.HardwareAddr
		packet packet
	}{
		{"a pod address to a pod address", h2.mac, packet{addr("10.244.1.1"), addr("10.244.2.1"), "switched-pod", 0}},
		{"a host's address to a pod address", h2.mac, packet{addr("198.51.100.10"), addr("10.244.2.1"), "switched-to-pod", 0}},
		{"a DHCP client's broadcast", broadcast, packet{addr("0.0.0.0"), addr("255.255.255.255"), "switched-dhcp", 0}},
		{"IPv6 link-local", h2.mac, packet{addr("fe80::1"), addr("fe80::2"), "switched-ipv6", 0}},
	}
	for _, c := range switched {
		h1.send(c.to, c.packet)
		source, ok := h2.receive(c.packet.mark)
		if !ok {
			t.Errorf("host 1 to host 2, %s: the bridge did not deliver it", c.what)
		} else if source != c.packet.src {
			t.Errorf("host 1 to host 2, %s: it arrived from %s", c.what, source)
		}
	}

	h1.send(bridge, packet{addr("198.51.100.10"), addr("203.0.113.10"), "routed-out", 0})
	if source, ok := internet.receive("routed-out"); !ok || source != addr("203.0.113.1") {
		t.Errorf("a host's packet to the internet arrived %v, from %s; want it from 203.0.113.1", ok, source)
	}
	h1.send(bridge, packet{addr("10.244.1.1"), addr("203.0.113.10"), "routed-forged", 0})
	if _, ok := internet.receive("routed-forged"); ok {
		t.Error("a host's packet to the internet with a source outside the network's ranges was forwarded")
	}
	internet.send(netMAC(t, "net0"), packet{addr("2001:db8:e::10"), addr("2001:db8:a::10"), "routed-ipv6-in", 0})
	if _, ok := h1.receive("routed-ipv6-in"); !ok {
		t.Error("IPv6 from the internet did not reach host 1, so the next check shows nothing")
	}
	h1.send(bridge, packet{addr("2001:db8:a::10"), addr("2001:db8:e::10"), "routed-ipv6-out", 0})
	if _, ok := internet.receive("routed-ipv6-out"); ok {
		t.Error("IPv6 from host 1 was forwarded")
	}

	listener, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 9})
	must(t, err)
	defer listener.Close()
	for _, c := range []struct {
		source netip.Addr
		want   bool
	}{{addr("198.51.100.10"), true}, {addr("10.244.1.1"), false}} {
		mark := "to-workstation-" + c.source.String()
		h1.send(bridge, packet{c.source, addr("198.51.100.1"), mark, 0})
		if got := delivered(t, listener, mark); got != c.want {
			t.Errorf("a host's packet to the workstation from %s was delivered %v, want %v", c.source, got, c.want)
		}
	}
}

func netMAC(t *testing.T, name string) net.HardwareAddr {
	t.Helper()
	iface, err := net.InterfaceByName(name)
	must(t, err)
	return iface.HardwareAddr
}

// delivered says whether a datagram with the mark reaches the socket within a second.
func delivered(t *testing.T, listener *net.UDPConn, mark string) bool {
	t.Helper()
	must(t, listener.SetReadDeadline(time.Now().Add(time.Second)))
	buf := make([]byte, 2048)
	for {
		n, _, err := listener.ReadFromUDP(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return false
		}
		must(t, err)
		if strings.Contains(string(buf[:n]), mark) {
			return true
		}
	}
}

// TestTheWorkstationRoutesBetweenABridgeAndItsVSwitches sends frames through a network's taps and VLANs on the kernel of a private namespace.
func TestTheWorkstationRoutesBetweenABridgeAndItsVSwitches(t *testing.T) {
	if !inNamespace(t) {
		return
	}
	if brNetfilter(t) {
		t.Log("br_netfilter is loaded: the bridge's frames pass the IPv4 and IPv6 hooks")
	} else {
		t.Log("br_netfilter is not loaded: the bridge's frames pass no IPv4 or IPv6 hook, so the switched checks show nothing about it")
	}

	ctx := context.Background()
	forwarding := "/proc/sys/net/ipv4/ip_forward"
	must(t, os.WriteFile(forwarding, []byte("1\n"), 0o644))
	must(t, os.WriteFile("/proc/sys/net/ipv6/conf/all/forwarding", []byte("1\n"), 0o644))
	sys := &Linux{Exec: namespaceExec, UFWConfig: t.TempDir() + "/ufw.conf", ForwardingFile: forwarding}
	m := NewManager(sys)
	tool := func(args ...string) {
		t.Helper()
		_, err := RunTool(ctx, "", args[0], args[1:]...)
		must(t, err)
	}

	_, err := m.CreateNetwork(ctx, 0, 0, networkSpec("198.51.100.1/24"))
	must(t, err)
	for _, host := range []int{1, 2, 3} {
		_, err = m.CreateUplink(ctx, 0, host, 0)
		must(t, err)
	}
	_, err = m.CreateVSwitch(ctx, 0, 4000, 0, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	_, err = m.CreateVSwitch(ctx, 0, 4001, 0, vswitchSpec("10.9.0.1/24"))
	must(t, err)
	// Host 1 is on vSwitch 4000, host 2 on none, host 3 on both.
	must(t, m.Attach(ctx, 0, 4000, 1, 0))
	must(t, m.Attach(ctx, 0, 4000, 3, 0))
	must(t, m.Attach(ctx, 0, 4001, 3, 0))
	h1 := openTap(t, "a8s0-h1", "02:00:00:00:00:01")
	h2 := openTap(t, "a8s0-h2", "02:00:00:00:00:02")
	h3 := openTap(t, "a8s0-h3", "02:00:00:00:00:03")
	tool("ip", "tuntap", "add", "dev", "net0", "mode", "tap", "user", "0")
	tool("ip", "address", "add", "203.0.113.1/24", "dev", "net0")
	tool("ip", "link", "set", "dev", "net0", "up")
	internet := openTap(t, "net0", "02:00:00:00:01:00")
	tool("ip", "neighbour", "replace", "203.0.113.10", "lladdr", internet.mac.String(), "dev", "net0", "nud", "permanent")
	tool("ip", "route", "add", "default", "via", "203.0.113.10", "dev", "net0")

	// The networks have no IPv6 range; these are the test's, so that IPv6 can be routed between the bridge and a VLAN.
	tool("ip", "address", "add", "2001:db8:a::1/64", "dev", "a8s0", "nodad")
	tool("ip", "address", "add", "2001:db8:b::1/64", "dev", "a8s0.4000", "nodad")
	tool("ip", "address", "add", "2001:db8:c::1/64", "dev", "a8s0.4001", "nodad")
	for _, n := range []struct {
		address, link string
		host          *vm
	}{
		{"198.51.100.20", "a8s0", h2}, {"2001:db8:a::20", "a8s0", h2},
		{"198.51.100.21", "a8s0", h1}, {"2001:db8:a::21", "a8s0", h1},
		{"192.0.2.3", "a8s0.4000", h3}, {"2001:db8:b::3", "a8s0.4000", h3},
		{"10.9.0.3", "a8s0.4001", h3}, {"2001:db8:c::3", "a8s0.4001", h3},
	} {
		tool("ip", "neighbour", "replace", n.address, "lladdr", n.host.mac.String(), "dev", n.link, "nud", "permanent")
	}
	gateway := netMAC(t, "a8s0")
	time.Sleep(200 * time.Millisecond)

	routed := []struct {
		what     string
		from, to *vm
		packet   packet
	}{
		{"from the bridge to a VLAN", h2, h3, packet{addr("198.51.100.20"), addr("192.0.2.3"), "bridge-to-vlan", 0}},
		{"from a VLAN to the bridge", h3, h2, packet{addr("192.0.2.3"), addr("198.51.100.20"), "vlan-to-bridge", 4000}},
		{"from a VLAN to another", h1, h3, packet{addr("192.0.2.2"), addr("10.9.0.3"), "vlan-to-vlan", 4000}},
		{"IPv6 from a VLAN to the bridge", h3, h2, packet{addr("2001:db8:b::3"), addr("2001:db8:a::20"), "vlan-to-bridge-ipv6", 4000}},
	}
	for _, c := range routed {
		c.from.send(gateway, c.packet)
		if source, ok := c.to.receive(c.packet.mark); !ok || source != c.packet.src {
			t.Errorf("%s: it arrived %v, from %s; want it from %s", c.what, ok, source, c.packet.src)
		}
	}

	dropped := []struct {
		what     string
		from, to *vm
		packet   packet
	}{
		{"IPv6 from the bridge to a VLAN", h2, h3, packet{addr("2001:db8:a::20"), addr("2001:db8:b::3"), "bridge-to-vlan-ipv6", 0}},
		{"IPv6 from a VLAN to another", h1, h3, packet{addr("2001:db8:b::2"), addr("2001:db8:c::3"), "vlan-to-vlan-ipv6", 4000}},
	}
	for _, c := range dropped {
		c.from.send(gateway, c.packet)
		if _, ok := c.to.receive(c.packet.mark); ok {
			t.Errorf("%s: the workstation routed it", c.what)
		}
	}

	for _, c := range []struct {
		what   string
		packet packet
	}{
		{"from the bridge back onto it", packet{addr("198.51.100.20"), addr("198.51.100.21"), "bridge-to-bridge", 0}},
		{"IPv6 from the bridge back onto it", packet{addr("2001:db8:a::20"), addr("2001:db8:a::21"), "bridge-to-bridge-ipv6", 0}},
	} {
		h2.send(gateway, c.packet)
		if _, ok := h1.receive(c.packet.mark); !ok {
			t.Errorf("%s: the workstation did not route it", c.what)
		}
	}

	switched := []struct {
		what   string
		packet packet
	}{
		{"on a vSwitch's subnet", packet{addr("192.0.2.2"), addr("192.0.2.3"), "switched-vlan", 4000}},
		{"from a pod address to a pod address", packet{addr("10.244.1.1"), addr("10.244.3.1"), "switched-vlan-pod", 4000}},
	}
	for _, c := range switched {
		h1.send(h3.mac, c.packet)
		if _, ok := h3.receive(c.packet.mark); !ok {
			t.Errorf("host 1 to host 3 on VLAN 4000, %s: the bridge did not deliver it", c.what)
		}
	}

	for _, c := range []struct {
		to   string
		host *vm
	}{{"198.51.100.20", h2}, {"192.0.2.3", h3}, {"10.9.0.3", h3}} {
		mark := "from-workstation-" + c.to
		conn, err := net.Dial("udp4", net.JoinHostPort(c.to, "9"))
		must(t, err)
		_, err = conn.Write([]byte(mark))
		must(t, err)
		must(t, conn.Close())
		if _, ok := c.host.receive(mark); !ok {
			t.Errorf("the workstation's packet to %s did not arrive", c.to)
		}
	}
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 9})
	must(t, err)
	defer listener.Close()
	for _, c := range []struct {
		from *vm
		p    packet
	}{
		{h2, packet{addr("198.51.100.20"), addr("198.51.100.1"), "to-workstation-bridge", 0}},
		{h3, packet{addr("192.0.2.3"), addr("192.0.2.1"), "to-workstation-4000", 4000}},
		{h3, packet{addr("10.9.0.3"), addr("10.9.0.1"), "to-workstation-4001", 4001}},
	} {
		c.from.send(gateway, c.p)
		if !delivered(t, listener, c.p.mark) {
			t.Errorf("%s to %s did not reach the workstation", c.p.src, c.p.dst)
		}
	}

	// A source outside the network's ranges, sent on a VLAN; a nil to is the workstation.
	forged := []struct {
		what string
		to   *vm
		p    packet
	}{
		{"from a VLAN to another", h3, packet{addr("10.244.3.1"), addr("10.9.0.3"), "forged-vlan-to-vlan", 4000}},
		{"from a VLAN to the internet", internet, packet{addr("10.244.3.1"), addr("203.0.113.10"), "forged-vlan-to-internet", 4000}},
		{"from a VLAN to the workstation", nil, packet{addr("10.244.3.1"), addr("192.0.2.1"), "forged-vlan-to-workstation", 4000}},
	}
	arrives := func(to *vm, p packet) bool {
		h1.send(gateway, p)
		if to == nil {
			return delivered(t, listener, p.mark)
		}
		_, ok := to.receive(p.mark)
		return ok
	}
	for _, c := range forged {
		if arrives(c.to, c.p) {
			t.Errorf("%s with a source outside the network's ranges: it arrived", c.what)
		}
	}

	// Without the daemon's IPv6 table the workstation routes what it drops, so the checks above show the rules at work.
	tool("nft", "delete", "table", "ip6", "autark8s_dev_0")
	for _, c := range dropped {
		c.packet.mark += "-without-rules"
		c.from.send(gateway, c.packet)
		if _, ok := c.to.receive(c.packet.mark); !ok {
			t.Errorf("%s, without the rules: it did not arrive, so the check with them shows nothing", c.what)
		}
	}
	tool("nft", "delete", "table", "ip", "autark8s_dev_0")
	for _, c := range forged {
		c.p.mark += "-without-rules"
		if !arrives(c.to, c.p) {
			t.Errorf("%s with a source outside the network's ranges, without the rules: it did not arrive, so the check with them shows nothing", c.what)
		}
	}
}

// A query is an IPv4 datagram or TCP SYN from port 40000 to a port, the datagram carrying a mark.
type query struct {
	src, dst netip.Addr
	port     uint16
	tcp      bool
	mark     string
}

func (q query) frame() []byte {
	var segment []byte
	protocol := byte(17)
	if q.tcp {
		protocol = 6
		segment = make([]byte, 20)
		binary.BigEndian.PutUint32(segment[4:], 1)
		segment[12], segment[13] = 5<<4, 0x02
		binary.BigEndian.PutUint16(segment[14:], 65535)
	} else {
		segment = append(make([]byte, 8), q.mark...)
		binary.BigEndian.PutUint16(segment[4:], uint16(len(segment)))
	}
	binary.BigEndian.PutUint16(segment[0:], 40000)
	binary.BigEndian.PutUint16(segment[2:], q.port)
	pseudo := append(append(append(q.src.AsSlice(), q.dst.AsSlice()...), 0, protocol), binary.BigEndian.AppendUint16(nil, uint16(len(segment)))...)
	checksum := internetChecksum(append(pseudo, segment...))
	if q.tcp {
		binary.BigEndian.PutUint16(segment[16:], checksum)
	} else {
		binary.BigEndian.PutUint16(segment[6:], checksum)
	}
	header := make([]byte, 20)
	header[0] = 0x45
	binary.BigEndian.PutUint16(header[2:], uint16(20+len(segment)))
	header[8], header[9] = 64, protocol
	copy(header[12:], q.src.AsSlice())
	copy(header[16:], q.dst.AsSlice())
	binary.BigEndian.PutUint16(header[10:], internetChecksum(header))
	return append(append([]byte{0x08, 0x00}, header...), segment...)
}

func internetChecksum(data []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(data); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i:]))
	}
	if len(data)%2 == 1 {
		sum += uint32(data[len(data)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum>>16 + sum&0xffff
	}
	return ^uint16(sum)
}

// ask writes one query from this VM to a MAC address.
func (v *vm) ask(to net.HardwareAddr, q query) {
	v.t.Helper()
	frame := append(append(append([]byte{}, to...), v.mac...), q.frame()...)
	if _, err := v.file.Write(frame); err != nil {
		v.t.Fatalf("write to %s: %v", v.file.Name(), err)
	}
}

// accepted waits a second for the answer to a SYN to port 40000, and says whether it is a SYN-ACK from the port.
func (v *vm) accepted(port uint16) bool {
	v.t.Helper()
	must(v.t, v.file.SetReadDeadline(time.Now().Add(time.Second)))
	buf := make([]byte, 2048)
	for {
		n, err := v.file.Read(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return false
		}
		must(v.t, err)
		frame := buf[:n]
		if len(frame) < 14+20+20 || binary.BigEndian.Uint16(frame[12:14]) != 0x0800 || frame[14+9] != 6 {
			continue
		}
		tcp := frame[14+int(frame[14]&0x0f)*4:]
		if binary.BigEndian.Uint16(tcp[2:]) == 40000 && binary.BigEndian.Uint16(tcp[0:]) == port {
			return tcp[13]&0x12 == 0x12
		}
	}
}

// TestTheGatewaysDNSIsRedirectedOnlyFromItsNetwork sends DNS through a network's tap on the kernel of a private namespace.
func TestTheGatewaysDNSIsRedirectedOnlyFromItsNetwork(t *testing.T) {
	if !inNamespace(t) {
		return
	}
	ctx := context.Background()
	forwarding := "/proc/sys/net/ipv4/ip_forward"
	must(t, os.WriteFile(forwarding, []byte("1\n"), 0o644))
	sys := &Linux{Exec: namespaceExec, UFWConfig: t.TempDir() + "/ufw.conf", ForwardingFile: forwarding}
	m := NewManager(sys)
	tool := func(args ...string) {
		t.Helper()
		_, err := RunTool(ctx, "", args[0], args[1:]...)
		must(t, err)
	}
	for network, gateway := range []string{"198.51.100.1/24", "192.0.2.1/24"} {
		_, err := m.CreateNetwork(ctx, network, 0, networkSpec(gateway))
		must(t, err)
		_, err = m.CreateUplink(ctx, network, 1, 0)
		must(t, err)
	}
	_, err := m.RedirectDNS(ctx, 0, 0, protocol.DNSRedirectSpec{To: netip.MustParseAddrPort("198.51.100.1:20053")})
	must(t, err)
	own := openTap(t, "a8s0-h1", "02:00:00:00:00:01")
	other := openTap(t, "a8s1-h1", "02:00:00:00:00:02")
	tool("ip", "tuntap", "add", "dev", "net0", "mode", "tap", "user", "0")
	tool("ip", "address", "add", "203.0.113.1/24", "dev", "net0")
	tool("ip", "link", "set", "dev", "net0", "up")
	internet := openTap(t, "net0", "02:00:00:00:01:00")
	tool("ip", "neighbour", "replace", "203.0.113.10", "lladdr", internet.mac.String(), "dev", "net0", "nud", "permanent")
	tool("ip", "route", "add", "default", "via", "203.0.113.10", "dev", "net0")
	tool("ip", "neighbour", "replace", "198.51.100.10", "lladdr", own.mac.String(), "dev", "a8s0", "nud", "permanent")
	tool("ip", "neighbour", "replace", "192.0.2.10", "lladdr", other.mac.String(), "dev", "a8s1", "nud", "permanent")

	listen := func(at string) *net.UDPConn {
		t.Helper()
		conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort(at)))
		must(t, err)
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	high, low := listen("198.51.100.1:20053"), listen("198.51.100.1:53")
	tcp, err := net.Listen("tcp4", "198.51.100.1:20053")
	must(t, err)
	t.Cleanup(func() { tcp.Close() })
	gateway, otherGateway := netMAC(t, "a8s0"), netMAC(t, "a8s1")
	time.Sleep(200 * time.Millisecond)

	own.ask(gateway, query{addr("198.51.100.10"), addr("198.51.100.1"), 53, false, "udp-from-its-network"})
	if !delivered(t, high, "udp-from-its-network") {
		t.Error("UDP to the gateway's port 53 from its network did not arrive on the redirect's port")
	}
	own.ask(gateway, query{addr("198.51.100.10"), addr("198.51.100.1"), 53, true, ""})
	if !own.accepted(53) {
		t.Error("TCP to the gateway's port 53 from its network was not answered by the listener on the redirect's port")
	}
	own.ask(gateway, query{addr("198.51.100.10"), addr("1.1.1.1"), 53, false, "udp-to-elsewhere"})
	if _, out := internet.receive("udp-to-elsewhere"); !out || delivered(t, high, "udp-to-elsewhere") {
		t.Errorf("DNS to 1.1.1.1 went out %v; it must leave unchanged, not reach the redirect's port", out)
	}
	other.ask(otherGateway, query{addr("192.0.2.10"), addr("198.51.100.1"), 53, false, "udp-from-another-network"})
	if !delivered(t, low, "udp-from-another-network") {
		t.Error("DNS to the gateway from another network's bridge was rewritten or lost; it must reach port 53")
	}
	if delivered(t, high, "udp-from-another-network") {
		t.Error("DNS to the gateway from another network's bridge reached the redirect's port")
	}
}
