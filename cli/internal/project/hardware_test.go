// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	_ "embed"
	"os"
	"reflect"
	"strings"
	"testing"
)

// A dedicated server: four cores of two threads, one NVMe drive, two HDDs and a RAID device on them.
//
//go:embed testdata/hardware-dedicated.txt
var dedicatedServer []byte

func TestParseHardwareReadsADedicatedServer(t *testing.T) {
	hw, cpus, err := parseHardware(dedicatedServer)
	if err != nil {
		t.Fatal(err)
	}
	want := Hardware{
		MemoryMiB: 64081,
		UplinkMAC: "00:00:5e:00:53:54",
		Drives: []Drive{
			{ID: "ata-EXAMPLE_HDD_2TB_S0000001", CapacityGiB: 1863, Type: "hdd", Model: "EXAMPLE HDD 2TB"},
			{ID: "ata-EXAMPLE_HDD_2TB_S0000002", CapacityGiB: 1863, Type: "hdd", Model: "EXAMPLE HDD 2TB B"},
			{ID: "nvme-EXAMPLE_NVME_512GB_S0000001", CapacityGiB: 476, Type: "nvme", Model: "EXAMPLE NVME 512GB"},
		},
	}
	if !reflect.DeepEqual(hw, want) {
		t.Errorf("got  %+v\nwant %+v", hw, want)
	}
	if want := CPUsUpTo(8); !reflect.DeepEqual(cpus, want) {
		t.Errorf("CPUs %v, want %v", cpus, want)
	}
}

// A Debian 13 genericcloud VM: three NVMe drives and the cloud-init seed on a SATA CD-ROM.
//
//go:embed testdata/hardware-debian-cloud.txt
var cloudVM []byte

func TestParseHardwareReadsACloudImageAndLeavesOutItsSeedDrive(t *testing.T) {
	hw, cpus, err := parseHardware(cloudVM)
	if err != nil {
		t.Fatal(err)
	}
	want := Hardware{
		MemoryMiB: 3917,
		UplinkMAC: "52:54:00:00:53:01",
		Drives: []Drive{
			{ID: "nvme-QEMU_NVMe_Ctrl_VMDATA0001", CapacityGiB: 2, Type: "nvme", Model: "QEMU NVMe Ctrl"},
			{ID: "nvme-QEMU_NVMe_Ctrl_VMDATA0002", CapacityGiB: 2, Type: "nvme", Model: "QEMU NVMe Ctrl"},
			{ID: "nvme-QEMU_NVMe_Ctrl_VMSYS0001", CapacityGiB: 14, Type: "nvme", Model: "QEMU NVMe Ctrl"},
		},
	}
	if !reflect.DeepEqual(hw, want) {
		t.Errorf("got  %+v\nwant %+v", hw, want)
	}
	if want := CPUsUpTo(2); !reflect.DeepEqual(cpus, want) {
		t.Errorf("CPUs %v, want %v", cpus, want)
	}
}

func TestParseHardwareReadsAnOlderLsblk(t *testing.T) {
	out := strings.Replace(string(dedicatedServer),
		`{"name": "sda", "size": 2000398934016, "rota": true,`,
		`{"name": "sda", "size": "2000398934016", "rota": "1",`, 1)
	hw, _, err := parseHardware([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if d := hw.Drives[0]; d.CapacityGiB != 1863 || d.Type != "hdd" {
		t.Errorf("sda read as %+v", d)
	}
}

func TestParseHardwareNamesADriveByAWWNOrSCSILinkWhenItHasNoOther(t *testing.T) {
	nvme := "nvme-EXAMPLE_NVME_512GB_S0000001 nvme0n1\n"
	for name, c := range map[string]struct{ links, want string }{
		"a kept link over wwn and scsi": {"scsi-0EXAMPLE_S0000001 nvme0n1\nwwn-0x5000000000000001 nvme0n1\n" + nvme, "nvme-EXAMPLE_NVME_512GB_S0000001"},
		"wwn over scsi":                 {"scsi-0EXAMPLE_S0000001 nvme0n1\nwwn-0x5000000000000001 nvme0n1\n", "wwn-0x5000000000000001"},
		"scsi":                          {"scsi-0EXAMPLE_S0000001 nvme0n1\n", "scsi-0EXAMPLE_S0000001"},
	} {
		hw, _, err := parseHardware([]byte(strings.Replace(string(dedicatedServer), nvme, c.links, 1)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, d := range hw.Drives {
			if d.Model == "EXAMPLE NVME 512GB" && d.ID != c.want {
				t.Errorf("%s: the NVMe drive is named %s, want %s", name, d.ID, c.want)
			}
		}
	}
}

func TestParseHardwareRefusesADriveWithoutALink(t *testing.T) {
	out := strings.Replace(string(dedicatedServer), "nvme-EXAMPLE_NVME_512GB_S0000001 nvme0n1\n", "", 1)
	_, _, err := parseHardware([]byte(out))
	if err == nil || !strings.Contains(err.Error(), "nvme0n1") {
		t.Errorf("err = %v, want one naming nvme0n1", err)
	}
}

func TestParseHardwareRefusesOutputItCannotRead(t *testing.T) {
	for name, change := range map[string][2]string{
		"no memory":        {"MemTotal:", "MemSomething:"},
		"no default route": {`[{"dst":"default","gateway":"203.0.113.1","dev":"enp0s31f6","protocol":"static","flags":[]}]`, `[]`},
		"no uplink link":   {`"ifname":"enp0s31f6"`, `"ifname":"eth9"`},
		"no CPUs":          {"0,0\n1,1\n2,2\n3,3\n4,0\n5,1\n6,2\n7,3\n", ""},
		"no drives":        {`"type": "disk"`, `"type": "rom"`},
	} {
		out := strings.ReplaceAll(string(dedicatedServer), change[0], change[1])
		if _, _, err := parseHardware([]byte(out)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The hardware block of the dedicated server, as a host file holds it.
//
//go:embed testdata/host-hardware-dedicated.yaml
var dedicatedHardwareBlock string

func TestAddHostWritesTheHardwareItWasGiven(t *testing.T) {
	stubSOPS(t)
	hw, cpus, err := parseHardware(dedicatedServer)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := AddHost(t.TempDir(), Host{Name: "host-1", Region: "fsn1.hetzner", Address: "198.51.100.10", CPUs: cpus, Hardware: hw})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(got), dedicatedHardwareBlock) {
		t.Errorf("the file ends:\n%s\nwant:\n%s", got, dedicatedHardwareBlock)
	}
	if !strings.Contains(string(got), "  shared: [0, 1, 2, 3, 4, 5, 6, 7]\n") {
		t.Errorf("not every CPU is shared:\n%s", got)
	}
}
