// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/secrets"
)

// stubSOPS puts first on PATH a sops that writes a stand-in for an encrypted file and records its arguments; it
// returns the file the arguments go to, one per line.
func stubSOPS(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	args := filepath.Join(bin, "args")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" >>" + args + "\ncat >/dev/null\n" +
		"[ \"$3\" = encrypt ] && printf 'luks_passphrase: ENC[stub]\\nsops:\\n    mac: stub\\n'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "sops"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

// sopsProject is a project whose .sops.yaml encrypts host variables to a new age key, which sops decrypts with.
func sopsProject(t *testing.T) (root, recipient string) {
	t.Helper()
	if _, err := exec.LookPath("sops"); err != nil {
		t.Skip("sops is not installed")
	}
	identity, recipient, err := secrets.AgeKey()
	if err != nil {
		t.Fatal(err)
	}
	root = t.TempDir()
	config := "creation_rules:\n  - path_regex: ansible/.*\\.sops\\.yaml$\n    age: " + recipient + "\n"
	if err := os.WriteFile(filepath.Join(root, ".sops.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(keys, []byte(identity+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SOPS_AGE_KEY_FILE", keys)
	return root, recipient
}

// encryptedVars reads the host's secrets file, failing unless every value of it is encrypted to recipient.
func encryptedVars(t *testing.T, root, host, recipient string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, HostVarsSecrets(host)))
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		t.Fatal(err)
	}
	for key, value := range vars {
		if s, ok := value.(string); key != "sops" && (!ok || !strings.HasPrefix(s, "ENC[")) {
			t.Errorf("%s is not encrypted", key)
		}
	}
	if !strings.Contains(string(raw), recipient) {
		t.Errorf("the file is not encrypted to %s", recipient)
	}
	return vars
}

func TestHostPassphraseWritesAnEncryptedPassphraseAndKeepsIt(t *testing.T) {
	root, recipient := sopsProject(t)
	got, err := HostPassphrase(root, "host-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != PassphraseCreated {
		t.Errorf("status %s", got.Status)
	}
	if _, ok := encryptedVars(t, root, "host-1", recipient)[passphraseKey]; !ok {
		t.Fatal("no luks_passphrase")
	}
	before, _ := os.ReadFile(got.Path)
	again, err := HostPassphrase(root, "host-1")
	if err != nil || again.Status != PassphraseKept {
		t.Fatalf("second run: %v, %s", err, again.Status)
	}
	if after, _ := os.ReadFile(got.Path); string(after) != string(before) {
		t.Error("a kept passphrase was rewritten")
	}
}

func TestHostPassphraseAddsOneBesideTheHostsOtherSecrets(t *testing.T) {
	root, recipient := sopsProject(t)
	rel := HostVarsSecrets("host-1")
	encrypted, err := secrets.Encrypt(root, rel, []byte("other: x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNew(filepath.Join(root, rel), encrypted); err != nil {
		t.Fatal(err)
	}
	got, err := HostPassphrase(root, "host-1")
	if err != nil || got.Status != PassphraseAdded {
		t.Fatalf("%v, %s", err, got.Status)
	}
	vars := encryptedVars(t, root, "host-1", recipient)
	for _, key := range []string{passphraseKey, "other"} {
		if _, ok := vars[key]; !ok {
			t.Errorf("no %s", key)
		}
	}
}

func TestHostPassphraseNeverPutsThePassphraseOnACommandLine(t *testing.T) {
	args := stubSOPS(t)
	root := t.TempDir()
	if _, err := HostPassphrase(root, "host-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, HostVarsSecrets("host-2")), []byte("other: ENC[x]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := HostPassphrase(root, "host-2"); err != nil || got.Status != PassphraseAdded {
		t.Fatalf("%v, %s", err, got.Status)
	}
	recorded, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`[0-9a-f]{32}`).Match(recorded) {
		t.Errorf("a passphrase is in sops' arguments:\n%s", recorded)
	}
}

func TestAddHostWritesNoHostFileWhenThePassphraseCantBeEncrypted(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sops"), []byte("#!/bin/sh\necho 'no matching creation rules found' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := t.TempDir()
	_, _, err := AddHost(root, Host{Name: "host-1", Region: "fsn1.hetzner", Address: "198.51.100.10", CPUs: CPUsUpTo(4), Hardware: Hardware{MemoryMiB: 65536}})
	if err == nil || !strings.Contains(err.Error(), "admin add") {
		t.Fatalf("got %v", err)
	}
	for _, rel := range []string{"topology/hosts/host-1.yaml", HostVarsSecrets("host-1")} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			t.Errorf("%s was written", rel)
		}
	}
}

func TestPlanPassphraseSaysWhatItWouldDoAndWritesNothing(t *testing.T) {
	args := stubSOPS(t)
	root := t.TempDir()
	if got, err := PlanPassphrase(root, "host-1"); err != nil || got.Status != PassphraseCreated {
		t.Fatalf("%v, %s", err, got.Status)
	}
	if _, err := os.Stat(filepath.Join(root, HostVarsSecrets("host-1"))); err == nil {
		t.Error("the plan wrote the file")
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("the plan ran sops")
	}
}
