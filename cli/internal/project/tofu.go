// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
)

//go:embed tofu/*.tmpl
var tofuStarter embed.FS

var tofuTemplates = template.Must(template.ParseFS(tofuStarter, "tofu/*.tmpl"))

// DNSProviders are the DNS providers a root's dns.tf can be written for.
var DNSProviders = []string{"route53", "azure-dns"}

var (
	zoneIDPattern        = regexp.MustCompile(`^Z[A-Z0-9]+$`)
	zonePattern          = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	resourceGroupPattern = regexp.MustCompile(`^[A-Za-z0-9_.()-]{1,90}$`)
)

// TofuRoot is what a cluster's OpenTofu root is written from.
type TofuRoot struct {
	Cluster string
	// Modules is where the autark8s modules are: an oci:// address of the module package, or a folder.
	Modules string
	// State is where the cluster's state is kept.
	State StateBackend
	// DNS is the provider that holds the cluster's records, one of DNSProviders; empty writes no dns.tf.
	DNS string
	// DNSZoneID is the Route 53 hosted zone's ID; DNSZone and DNSResourceGroup are the Azure DNS zone's
	// name and resource group. Each becomes its variable's default; empty leaves the variable without one.
	DNSZoneID        string
	DNSZone          string
	DNSResourceGroup string
}

// files maps each file of the root, in the order they are written, to its template.
func (t TofuRoot) files() [][2]string {
	files := [][2]string{
		{"versions.tf", "versions.tf.tmpl"}, {"providers.tf", "providers.tf.tmpl"},
		{"main.tf", "main.tf.tmpl"}, {"outputs.tf", "outputs.tf.tmpl"},
	}
	if t.DNS != "" {
		files = append(files, [2]string{"dns.tf", "dns-" + t.DNS + ".tf.tmpl"})
	}
	return files
}

// Module returns the source of one module of the package.
func (t TofuRoot) Module(name string) string {
	if strings.Contains(t.Modules, "://") {
		address, query, pinned := strings.Cut(t.Modules, "?")
		source := strings.TrimRight(address, "/") + "//" + name
		if pinned {
			source += "?" + query
		}
		return source
	}
	return strings.TrimRight(filepath.ToSlash(t.Modules), "/") + "/" + name
}

func (t TofuRoot) validate() error {
	if err := checkName(t.Cluster); err != nil {
		return err
	}
	switch {
	case t.Modules == "" || strings.ContainsAny(t.Modules, "\"\n$"):
		return fmt.Errorf("modules %q: an oci:// address or a folder", t.Modules)
	case t.DNS != "" && !slices.Contains(DNSProviders, t.DNS):
		return fmt.Errorf("dns %q: one of %s", t.DNS, strings.Join(DNSProviders, ", "))
	case t.DNSZoneID != "" && t.DNS != "route53":
		return errors.New("a zone ID is for dns route53")
	case (t.DNSZone != "" || t.DNSResourceGroup != "") && t.DNS != "azure-dns":
		return errors.New("a zone name and a resource group are for dns azure-dns")
	case (t.DNSZone == "") != (t.DNSResourceGroup == ""):
		return errors.New("an Azure DNS zone and its resource group come together")
	case t.DNSZoneID != "" && !zoneIDPattern.MatchString(t.DNSZoneID):
		return fmt.Errorf("zone ID %q: a hosted zone's ID starts with Z, it is not the zone's name", t.DNSZoneID)
	case t.DNSZone != "" && !zonePattern.MatchString(t.DNSZone):
		return fmt.Errorf("zone %q is not a DNS name", t.DNSZone)
	case t.DNSResourceGroup != "" && !resourceGroupPattern.MatchString(t.DNSResourceGroup):
		return fmt.Errorf("resource group %q is not a resource group's name", t.DNSResourceGroup)
	}
	if err := t.State.validate(); err != nil {
		return fmt.Errorf("state %w", err)
	}
	return nil
}

// rootFiles are the cluster's OpenTofu root: the state's backend, a libvirt provider per host, the autark8s
// modules, and dns.tf when a DNS provider is named.
func (t TofuRoot) rootFiles(root string) ([]file, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "tofu", "clusters", t.Cluster)
	var files []file
	for _, f := range t.files() {
		var out bytes.Buffer
		if err := tofuTemplates.ExecuteTemplate(&out, f[1], t); err != nil {
			return nil, err
		}
		files = append(files, file{filepath.Join(dir, f[0]), out.Bytes()})
	}
	return files, nil
}

// dnsCredentials names the keys of a root's dns.sops.yaml, by DNS provider, as its dns.tf reads them.
var dnsCredentials = map[string][]string{
	"route53":   {"access_key_id", "secret_access_key"},
	"azure-dns": {"tenant_id", "subscription_id", "client_id", "client_secret"},
}

// backendCredentials names the keys of a root's backend.sops.yaml, by state backend.
var backendCredentials = map[string][]string{
	"s3": {"access_key_id", "secret_access_key"},
}
