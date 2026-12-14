// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func goodTofuRoot() TofuRoot {
	return TofuRoot{
		Cluster: "a", Modules: "oci://registry.example.com/autark8s/tofu-modules",
		State: StateBackend{S3: &S3State{Bucket: "example-tofu-state", Endpoint: "https://s3.region-1.example.com", Region: "region-1"}},
	}
}

// tofuProject is a project with a project file and the clusters a and b.
func tofuProject(t *testing.T) string {
	root := projectWithClusters(t)
	if _, err := Init(root, Tools{Release: "v0.1.0"}); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAClustersTofuRootWritesTheRootOfACluster(t *testing.T) {
	root := tofuProject(t)
	paths, err := addTofu(root, goodTofuRoot())
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 4 {
		t.Fatalf("wrote %d files, want 4: %v", len(paths), paths)
	}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(root, "tofu", "clusters", "a", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for file, lines := range map[string][]string{
		"main.tf": {
			`source       = "oci://registry.example.com/autark8s/tofu-modules//cluster"`,
			`source   = "oci://registry.example.com/autark8s/tofu-modules//cluster-host"`,
		},
		"versions.tf": {
			`bucket                      = "example-tofu-state"`,
			`key                         = "a/terraform.tfstate"`,
			`endpoints                   = { s3 = "https://s3.region-1.example.com" }`,
		},
		"providers.tf": {`cluster      = "a"`},
	} {
		for _, line := range lines {
			if !strings.Contains(read(file), line+"\n") {
				t.Errorf("%s has no line %q", file, line)
			}
		}
	}
}

func TestAModuleInAFolderIsAPathAndInAPackageASubfolder(t *testing.T) {
	for modules, want := range map[string]string{
		"../../../modules":                                   "../../../modules/cluster",
		"../../../modules/":                                  "../../../modules/cluster",
		"oci://registry.example.com/modules":                 "oci://registry.example.com/modules//cluster",
		"oci://registry.example.com/modules//":               "oci://registry.example.com/modules//cluster",
		"oci://registry.example.com/modules?tag=v0.1.0":      "oci://registry.example.com/modules//cluster?tag=v0.1.0",
		"oci://registry.example.com/modules?digest=sha256:a": "oci://registry.example.com/modules//cluster?digest=sha256:a",
	} {
		if got := (TofuRoot{Modules: modules}).Module("cluster"); got != want {
			t.Errorf("%s: got %s, want %s", modules, got, want)
		}
	}
}

func TestAClustersTofuRootRefusesWhatWouldNotWork(t *testing.T) {
	for name, change := range map[string]func(*TofuRoot){
		"no modules":                           func(r *TofuRoot) { r.Modules = "" },
		"modules that break the string":        func(r *TofuRoot) { r.Modules = `x"y` },
		"a bucket with a capital":              func(r *TofuRoot) { r.State.S3.Bucket = "Bucket" },
		"a DNS provider it has no file for":    func(r *TofuRoot) { r.DNS = "cloudflare" },
		"a zone ID without a DNS provider":     func(r *TofuRoot) { r.DNSZoneID = "Z0123456789EXAMPLE" },
		"a zone ID for Azure DNS":              func(r *TofuRoot) { r.DNS, r.DNSZoneID = "azure-dns", "Z0123456789EXAMPLE" },
		"a zone's name as a zone ID":           func(r *TofuRoot) { r.DNS, r.DNSZoneID = "route53", "infra.example.com" },
		"a zone name for Route 53":             func(r *TofuRoot) { r.DNS, r.DNSZone, r.DNSResourceGroup = "route53", "infra.example.com", "g" },
		"an Azure zone with no resource group": func(r *TofuRoot) { r.DNS, r.DNSZone = "azure-dns", "infra.example.com" },
		"a zone that is no DNS name":           func(r *TofuRoot) { r.DNS, r.DNSZone, r.DNSResourceGroup = "azure-dns", "infra", "g" },
		"an endpoint without https":            func(r *TofuRoot) { r.State.S3.Endpoint = "http://s3.example.com" },
		"an endpoint that is no URL":           func(r *TofuRoot) { r.State.S3.Endpoint = "s3.example.com" },
	} {
		root := tofuProject(t)
		r := goodTofuRoot()
		change(&r)
		if _, err := addTofu(root, r); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(filepath.Join(root, "tofu")); err == nil {
			t.Errorf("%s: wrote something", name)
		}
	}
}

func TestAClustersTofuRootNamesTheStateInAnErrorAboutItsLocation(t *testing.T) {
	r := goodTofuRoot()
	r.State.S3.Bucket = "Bucket"
	_, err := addTofu(tofuProject(t), r)
	if err == nil || !strings.HasPrefix(err.Error(), `state bucket "Bucket"`) {
		t.Fatalf("got %v", err)
	}
}

func TestAClustersTofuRootWritesTheDNSFileOfTheProviderNamed(t *testing.T) {
	for dns, want := range map[string][2]string{
		"route53":   {`resource "aws_route53_record" "cluster"`, `source  = "hashicorp/aws"`},
		"azure-dns": {`resource "azurerm_dns_a_record" "cluster"`, `source  = "hashicorp/azurerm"`},
	} {
		root := tofuProject(t)
		r := goodTofuRoot()
		r.DNS = dns
		paths, err := addTofu(root, r)
		if err != nil || len(paths) != 5 {
			t.Fatalf("%s: %v, %d files", dns, err, len(paths))
		}
		for file, line := range map[string]string{"dns.tf": want[0], "versions.tf": want[1]} {
			raw, _ := os.ReadFile(filepath.Join(root, "tofu", "clusters", "a", file))
			if !strings.Contains(string(raw), line) {
				t.Errorf("%s: %s has no %s", dns, file, line)
			}
		}
	}
}

func TestAClustersTofuRootWritesAZoneAsItsVariablesDefaultOnlyWhenGiven(t *testing.T) {
	for name, c := range map[string]struct {
		root  func(*TofuRoot)
		lines []string
	}{
		"route53": {func(r *TofuRoot) { r.DNS, r.DNSZoneID = "route53", "Z0123456789EXAMPLE" }, []string{`  default     = "Z0123456789EXAMPLE"`}},
		"azure-dns": {func(r *TofuRoot) {
			r.DNS, r.DNSZone, r.DNSResourceGroup = "azure-dns", "infra.example.com", "example-dns"
		}, []string{`  default     = "infra.example.com"`, `  default     = "example-dns"`}},
		"no zone": {func(r *TofuRoot) { r.DNS = "route53" }, nil},
	} {
		root := tofuProject(t)
		r := goodTofuRoot()
		c.root(&r)
		if _, err := addTofu(root, r); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := os.ReadFile(filepath.Join(root, "tofu", "clusters", "a", "dns.tf"))
		if got := strings.Count(string(raw), "  default "); got != len(c.lines) {
			t.Errorf("%s: %d defaults, want %d", name, got, len(c.lines))
		}
		for _, line := range c.lines {
			if !strings.Contains(string(raw), line+"\n") {
				t.Errorf("%s: dns.tf has no line %q", name, line)
			}
		}
	}
}

func TestAClustersTofuRootWithoutDNSWritesNoDNSFileAndNoDNSProvider(t *testing.T) {
	root := tofuProject(t)
	if _, err := addTofu(root, goodTofuRoot()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "tofu", "clusters", "a")
	if _, err := os.Stat(filepath.Join(dir, "dns.tf")); err == nil {
		t.Error("wrote dns.tf")
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "versions.tf")); strings.Contains(string(raw), "hashicorp/") {
		t.Error("versions.tf pins a DNS provider")
	}
}
