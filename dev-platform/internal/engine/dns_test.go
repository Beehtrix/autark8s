// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"net/netip"
	"os/exec"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// realBIND skips a test where Podman or the DNS service's image is missing: it pulls nothing.
func realBIND(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("podman"); err != nil {
		t.Skip("Podman is not installed")
	}
	present, err := Podman{}.Present(context.Background(), DNSImage)
	if err != nil || !present {
		t.Skipf("the image %s is not in this user's store (podman pull it to run this test): %v", DNSImage, err)
	}
}

func checkWithBIND(t *testing.T, files map[string]string) error {
	t.Helper()
	dir := t.TempDir()
	if err := writeFiles(dir, files); err != nil {
		t.Fatal(err)
	}
	return Podman{}.Check(context.Background(), Container{Image: DNSImage, Mounts: []Mount{{Host: dir, Path: dnsConfDir, ReadOnly: true}},
		Command: []string{"/usr/bin/named-checkconf", dnsConfDir + "/named.conf"}})
}

func TestBINDAcceptsTheConfigurationTheEngineWrites(t *testing.T) {
	realBIND(t)
	config := dnsConfig{
		Listen:  netip.MustParseAddr("198.51.100.1"),
		Ranges:  []netip.Prefix{netip.MustParsePrefix("198.51.100.1/24"), netip.MustParsePrefix("192.0.2.1/28")},
		Zones:   []string{"apps.dev.internal", "dev.internal"},
		KeyName: "dev",
		Secret:  newTSIGSecret(),
	}
	if err := checkWithBIND(t, config.files()); err != nil {
		t.Fatalf("BIND refused:\n%s\n%v", config.namedConf(), err)
	}
	config.Zones = nil
	if err := checkWithBIND(t, config.files()); err != nil {
		t.Fatalf("BIND refused a service without zones: %v", err)
	}
}

func TestBINDRefusesAConfigurationWithABadZone(t *testing.T) {
	realBIND(t)
	files := dnsConfig{Listen: netip.MustParseAddr("198.51.100.1"), Ranges: []netip.Prefix{netip.MustParsePrefix("198.51.100.1/24")},
		Zones: []string{"dev..internal"}, KeyName: "dev", Secret: newTSIGSecret()}.files()
	err := checkWithBIND(t, files)
	if code(err) != protocol.CodeInternal || !strings.Contains(err.Error(), "dev..internal") {
		t.Fatalf("answered %v", err)
	}
}
