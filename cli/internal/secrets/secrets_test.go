// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package secrets

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"
)

const sentinel = "sentinel-value-that-must-stay-secret"

// project writes a project whose .sops.yaml encrypts secrets/ to recipients, and makes identity the key sops decrypts with.
func project(t *testing.T, identity string, recipients ...string) string {
	t.Helper()
	if _, err := exec.LookPath("sops"); err != nil {
		t.Skip("sops is not installed")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "--quiet", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	config := "creation_rules:\n  - path_regex: secrets/.*\\.sops\\.yaml$\n    age: " + strings.Join(recipients, ",") + "\n"
	write(t, filepath.Join(root, sopsConfig), config)
	keys := filepath.Join(t.TempDir(), "keys.txt")
	write(t, keys, identity+"\n")
	t.Setenv("SOPS_AGE_KEY_FILE", keys)
	return root
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newKey(t *testing.T) (string, string) {
	t.Helper()
	identity, recipient, err := AgeKey()
	if err != nil {
		t.Fatal(err)
	}
	return identity, recipient
}

// recipients returns the age recipients the encrypted file at path is encrypted to.
func recipients(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		SOPS struct {
			MAC string `yaml:"mac"`
			Age []struct {
				Recipient string `yaml:"recipient"`
			} `yaml:"age"`
		} `yaml:"sops"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.SOPS.MAC == "" {
		t.Fatalf("%s is not encrypted", path)
	}
	var all []string
	for _, a := range file.SOPS.Age {
		all = append(all, a.Recipient)
	}
	slices.Sort(all)
	return all
}

func TestEncryptEncryptsToTheRecipientsOfTheMatchingRuleAndNoValueIsLeftPlain(t *testing.T) {
	identity, recipient := newKey(t)
	root := project(t, identity, recipient)
	out, err := Encrypt(root, "secrets/a.sops.yaml", []byte("key: "+sentinel+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), sentinel) {
		t.Fatal("the value is in the encrypted file")
	}
	path := filepath.Join(root, "secrets", "a.sops.yaml")
	write(t, path, string(out))
	if got := recipients(t, path); !slices.Equal(got, []string{recipient}) {
		t.Fatalf("recipients %v, want %s", got, recipient)
	}
	if _, err := Encrypt(root, "elsewhere/a.sops.yaml", []byte("key: x\n")); err == nil || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("a path no rule matches was encrypted: %v", err)
	}
}

func TestReEncryptMovesEveryFileItCanDecryptToTheNewRecipientsAndNamesTheRest(t *testing.T) {
	identity, recipient := newKey(t)
	_, other := newKey(t)
	_, nobody := newKey(t)
	root := project(t, identity, recipient)
	for rel, to := range map[string]string{"secrets/mine.sops.yaml": recipient, "secrets/lost.sops.yaml": nobody} {
		write(t, filepath.Join(root, sopsConfig), "creation_rules:\n  - path_regex: secrets/.*\\.sops\\.yaml$\n    age: "+to+"\n")
		out, err := Encrypt(root, rel, []byte("key: "+sentinel+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(root, rel), string(out))
	}
	write(t, filepath.Join(root, sopsConfig), "creation_rules:\n  - path_regex: secrets/.*\\.sops\\.yaml$\n    age: "+recipient+","+other+"\n")

	write(t, filepath.Join(root, ".gitignore"), "ignored/\n")
	write(t, filepath.Join(root, "ignored", "x.sops.yaml"), "not: a secrets file\n")

	done, failed, err := ReEncrypt(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(done, []string{"secrets/mine.sops.yaml"}) || len(failed) != 1 || failed[0].Path != "secrets/lost.sops.yaml" {
		t.Fatalf("done %v, failed %v", done, failed)
	}
	want := []string{recipient, other}
	slices.Sort(want)
	if got := recipients(t, filepath.Join(root, "secrets/mine.sops.yaml")); !slices.Equal(got, want) {
		t.Fatalf("recipients %v, want %v", got, want)
	}
	if strings.Contains(failed[0].Err.Error(), sentinel) {
		t.Fatal("the error holds the value")
	}
}

// decrypts says whether identity can decrypt the file at path; the plain text is dropped.
func decrypts(t *testing.T, identity, path string) bool {
	t.Helper()
	keys := filepath.Join(t.TempDir(), "keys.txt")
	write(t, keys, identity+"\n")
	cmd := exec.Command("sops", "decrypt", path)
	cmd.Env = append(os.Environ(), "SOPS_AGE_KEY_FILE="+keys)
	return cmd.Run() == nil
}

// value returns the encrypted form of key in the file at path.
func value(t *testing.T, path, key string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	enc, _ := file[key].(string)
	if !strings.HasPrefix(enc, "ENC[") {
		t.Fatalf("%s: %s is not encrypted", path, key)
	}
	return enc
}

func TestReEncryptWithANewDataKeyLeavesARemovedRecipientUnableToDecrypt(t *testing.T) {
	identity, recipient := newKey(t)
	gone, removed := newKey(t)
	root := project(t, identity, recipient, removed)
	rel := "secrets/a.sops.yaml"
	path := filepath.Join(root, rel)
	out, err := Encrypt(root, rel, []byte("key: "+sentinel+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, string(out))
	before := value(t, path, "key")
	if !decrypts(t, gone, path) {
		t.Fatal("the recipient to remove can't decrypt the file to begin with")
	}
	write(t, filepath.Join(root, sopsConfig), "creation_rules:\n  - path_regex: secrets/.*\\.sops\\.yaml$\n    age: "+recipient+"\n")

	done, failed, err := ReEncrypt(root, true)
	if err != nil || len(failed) > 0 || !slices.Equal(done, []string{rel}) {
		t.Fatalf("done %v, failed %v, %v", done, failed, err)
	}
	if got := recipients(t, path); !slices.Equal(got, []string{recipient}) {
		t.Errorf("recipients %v, want %s", got, recipient)
	}
	if value(t, path, "key") == before {
		t.Error("the value is encrypted with the data key it had")
	}
	if decrypts(t, gone, path) {
		t.Error("the removed recipient can decrypt the file")
	}
	if !decrypts(t, identity, path) {
		t.Error("the remaining recipient can't decrypt the file")
	}
}

func TestDeployKeyIsAnEd25519KeyWhosePublicHalfMatchesItsPrivateHalf(t *testing.T) {
	private, public, err := DeployKey("flux-demo")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		t.Fatal(err)
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		t.Fatal(err)
	}
	if pub.Type() != ssh.KeyAlgoED25519 || string(pub.Marshal()) != string(signer.PublicKey().Marshal()) || comment != "flux-demo" {
		t.Fatalf("public key %q does not match the private key, or its comment is not flux-demo", public)
	}
}

func TestSetAddsAKeyBesideTheOthersAndLeavesItEncrypted(t *testing.T) {
	identity, recipient := newKey(t)
	root := project(t, identity, recipient)
	out, err := Encrypt(root, "secrets/a.sops.yaml", []byte("other: x\n"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "secrets", "a.sops.yaml")
	write(t, path, string(out))
	if err := Set(root, "secrets/a.sops.yaml", "added", sentinel); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), sentinel) {
		t.Fatal("the value is in the encrypted file")
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["added"]; !ok {
		t.Fatalf("no key added in %s", raw)
	}
	if _, ok := doc["other"]; !ok {
		t.Fatalf("the other key is gone from %s", raw)
	}
}
