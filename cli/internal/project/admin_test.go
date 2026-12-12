// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"golang.org/x/crypto/ssh"
)

// testKey is a made-up public key of the kind, well formed; fill tells two apart.
func testKey(kind string, fill byte) string {
	blob := binary.BigEndian.AppendUint32(nil, uint32(len(kind)))
	blob = append(blob, kind...)
	blob = binary.BigEndian.AppendUint32(blob, 32)
	for i := 0; i < 32; i++ {
		blob = append(blob, fill)
	}
	return kind + " " + base64.StdEncoding.EncodeToString(blob)
}

// cutShort is the key with the end of its data missing, still base64.
func cutShort(key string) string {
	kind, data, _ := strings.Cut(key, " ")
	blob, _ := base64.StdEncoding.DecodeString(data)
	return kind + " " + base64.StdEncoding.EncodeToString(blob[:len(blob)-8])
}

// sshKey is a generated public key of the kind, without a comment.
func sshKey(t *testing.T, kind string) string {
	t.Helper()
	var pub any
	switch kind {
	case "ssh-ed25519":
		pub, _, _ = ed25519.GenerateKey(rand.Reader)
	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		curve := map[string]elliptic.Curve{"ecdsa-sha2-nistp256": elliptic.P256(), "ecdsa-sha2-nistp384": elliptic.P384(), "ecdsa-sha2-nistp521": elliptic.P521()}[kind]
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		pub = &k.PublicKey
	case "ssh-rsa":
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		pub = &k.PublicKey
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

func TestPublicKeyTakesEachKindAndDropsTheComment(t *testing.T) {
	for _, kind := range []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa"} {
		key := sshKey(t, kind)
		if got, err := publicKey(key + " someone@laptop"); err != nil || got != key {
			t.Errorf("%s: %q, %v", kind, got, err)
		}
	}
}

func TestPublicKeyRefusesWhatIsNotAKeyItTakes(t *testing.T) {
	ed := sshKey(t, "ssh-ed25519")
	for name, c := range map[string][2]string{
		"a type alone":               {"ssh-ed25519", "its type and its data"},
		"a private key's first line": {"-----BEGIN OPENSSH PRIVATE KEY-----", "not a kind"},
		"a kind it does not take":    {testKey("ssh-dss", 1), "not a kind"},
		"data that is not base64":    {"ssh-ed25519 not*base64", "not a ssh-ed25519 key"},
		"data cut short":             {cutShort(ed), "not a ssh-ed25519 key"},
		"data of another kind":       {"ssh-rsa " + strings.Fields(ed)[1], "not a ssh-rsa key"},
	} {
		if _, err := publicKey(c[0]); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v, want an error saying %q", name, err, c[1])
		}
	}
}

func TestAgeRecipientTakesX25519AndHybridRecipients(t *testing.T) {
	x, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	pq, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{x.Recipient().String(), pq.Recipient().String()} {
		if err := ageRecipient(r); err != nil {
			t.Errorf("%.20s...: %v", r, err)
		}
	}
}

func TestAgeRecipientRefusesWhatIsNotARecipient(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	r := id.Recipient().String()
	typo := "q"
	if strings.HasSuffix(r, typo) {
		typo = "p"
	}
	for name, s := range map[string]string{
		"empty":                        "",
		"a typo":                       r[:len(r)-1] + typo,
		"cut short":                    r[:len(r)-1],
		"the right shape, no checksum": "age1" + strings.Repeat("a", 58),
		"the secret key":               id.String(),
		"an SSH key":                   sshKey(t, "ssh-ed25519"),
		"a hybrid prefix on X25519":    "age1pq1" + r[len("age1"):],
	} {
		if err := ageRecipient(s); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckAdminSSHKeysNamesEachAdminWhoseKeyIsWrong(t *testing.T) {
	root := tofuProject(t)
	good := testKey("ssh-ed25519", 1)
	for name, key := range map[string]string{
		"ada":   good,
		"bob":   cutShort(testKey("ssh-ed25519", 2)),
		"dee":   testKey("ssh-ed25519", 4) + " dee@laptop",
		"eve":   good,
		"grace": testKey("ssh-ed25519", 5),
	} {
		if err := setValue(root, []string{"admins", name, "ssh_key"}, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := AddAdminAgeKey(root, "hal", testAge("h")); err != nil {
		t.Fatal(err)
	}
	problems, err := CheckAdminSSHKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, p := range problems {
		named = append(named, strings.SplitN(p, ":", 2)[0])
	}
	if strings.Join(named, " ") != "bob dee eve" {
		t.Errorf("wrong keys named %v, want bob dee eve:\n%s", named, strings.Join(problems, "\n"))
	}
	if len(problems) == 3 && !strings.Contains(problems[2], "ada") {
		t.Errorf("a shared key does not name its other admin: %s", problems[2])
	}
}

func TestCheckAgeKeysNamesEachAdminWhoseKeyIsWrong(t *testing.T) {
	root := tofuProject(t)
	if err := setValue(root, []string{"clusters", "b", "age_key"}, testAge("b")); err != nil {
		t.Fatal(err)
	}
	good := testAge("a")
	typo := "q"
	if strings.HasSuffix(good, typo) {
		typo = "p"
	}
	for name, key := range map[string]string{
		"ada":   good,
		"bob":   good[:len(good)-1] + typo,
		"cy":    good,
		"dee":   testAge("b"),
		"grace": testAge("g"),
	} {
		if err := setValue(root, []string{"admins", name, "age_key"}, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := setValue(root, []string{"admins", "ivy", "ssh_key"}, testKey("ssh-ed25519", 1)); err != nil {
		t.Fatal(err)
	}
	problems, err := CheckAgeKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, p := range problems {
		named = append(named, strings.SplitN(p, ":", 2)[0])
	}
	if strings.Join(named, " ") != "bob cy dee" {
		t.Errorf("wrong keys named %v, want bob cy dee:\n%s", named, strings.Join(problems, "\n"))
	}
	if len(problems) == 3 && (!strings.Contains(problems[1], "ada") || !strings.Contains(problems[2], "the b cluster")) {
		t.Errorf("a shared key does not name its other owner:\n%s", strings.Join(problems, "\n"))
	}
}

func TestCheckAgeKeysNamesEachClusterWhoseKeyIsWrong(t *testing.T) {
	root := tofuProject(t)
	shared := testAge("shared")
	for cluster, key := range map[string]string{"a": shared, "b": shared, "c": "not-an-age-key", "d": testAge("d")} {
		if err := setValue(root, []string{"clusters", cluster, "age_key"}, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := setValue(root, []string{"admins", "ada", "age_key"}, shared); err != nil {
		t.Fatal(err)
	}
	problems, err := CheckAgeKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"the b cluster: the key is the a cluster's too", "the c cluster: the key is not an age recipient", "ada: the key is the a cluster's too"}
	if len(problems) != len(want) {
		t.Fatalf("problems:\n%s", strings.Join(problems, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(problems[i], w) {
			t.Errorf("problem %d: %q, want it to start %q", i, problems[i], w)
		}
	}
}

func TestCheckAgeKeysPassesClustersAndAdminsWithTheirOwnKeys(t *testing.T) {
	root := tofuProject(t)
	for cluster, key := range map[string]string{"a": testAge("a"), "b": testAge("b")} {
		if err := setValue(root, []string{"clusters", cluster, "age_key"}, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := setValue(root, []string{"admins", "ada", "age_key"}, testAge("ada")); err != nil {
		t.Fatal(err)
	}
	if problems, err := CheckAgeKeys(root); err != nil || len(problems) != 0 {
		t.Errorf("problems %v, %v", problems, err)
	}
}

func TestAddAdminSSHKeyAddsTheKeyWithoutItsCommentAndKeepsTheFile(t *testing.T) {
	root := tofuProject(t)
	path := filepath.Join(root, File)
	before, _ := os.ReadFile(path)
	key := testKey("ssh-ed25519", 1)
	changed, err := AddAdminSSHKey(root, "ada", key+" ada@laptop")
	if err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	if changed, err := AddAdminSSHKey(root, "grace", testKey("ssh-ed25519", 2)); err != nil || !changed {
		t.Fatalf("second admin: changed %v, %v", changed, err)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), strings.TrimRight(string(before), "\n")) {
		t.Errorf("the file's earlier content changed:\n%s", after)
	}
	want := "admins:\n  ada:\n    ssh_key: " + key + "\n  grace:\n    ssh_key: "
	if !strings.Contains(string(after), want) || strings.Contains(string(after), "ada@laptop") {
		t.Errorf("no %q in:\n%s", want, after)
	}
}

func TestAddAdminSSHKeyTwiceChangesNothingTheSecondTime(t *testing.T) {
	root := tofuProject(t)
	key := testKey("ssh-ed25519", 1)
	if _, err := AddAdminSSHKey(root, "ada", key); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(root, File))
	changed, err := AddAdminSSHKey(root, "ada", key+" another comment")
	after, _ := os.ReadFile(filepath.Join(root, File))
	if err != nil || changed || string(before) != string(after) {
		t.Fatalf("changed %v, %v", changed, err)
	}
}

func TestAddAdminSSHKeyTakesTheKeysFileAndReadsOnlyThePublicOne(t *testing.T) {
	root := tofuProject(t)
	dir := t.TempDir()
	key := testKey("ssh-ed25519", 1)
	// The file beside the public key stands for the private key: reading it would fail the run.
	if err := os.WriteFile(filepath.Join(dir, "id"), []byte("not for reading\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "id.pub"), []byte(key+" ada@laptop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := AddAdminSSHKey(root, "ada", filepath.Join(dir, "id")); err != nil || !changed {
		t.Fatalf("the name without .pub: changed %v, %v", changed, err)
	}
	if changed, err := AddAdminSSHKey(root, "ada", filepath.Join(dir, "id.pub")); err != nil || changed {
		t.Fatalf("the name with .pub, the same key: changed %v, %v", changed, err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, File))
	if !strings.Contains(string(raw), "  ada:\n    ssh_key: "+key+"\n") {
		t.Errorf("no key in:\n%s", raw)
	}
	if _, err := AddAdminSSHKey(root, "eve", filepath.Join(dir, "absent")); err == nil || !strings.Contains(err.Error(), "absent.pub") {
		t.Errorf("a file that is not there: %v", err)
	}
}

func TestAddAdminSSHKeyRefusesWhatIsNotANewNamedPublicKey(t *testing.T) {
	root := tofuProject(t)
	key := testKey("ssh-ed25519", 1)
	if _, err := AddAdminSSHKey(root, "ada", key); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(root, File))
	for name, c := range map[string][2]string{
		"a name with a space":          {"ada l", testKey("ssh-ed25519", 3)},
		"no name":                      {"", testKey("ssh-ed25519", 3)},
		"a private key's first line":   {"eve", "-----BEGIN OPENSSH PRIVATE KEY-----"},
		"a kind it does not take":      {"eve", testKey("ssh-dss", 3)},
		"data that is not base64":      {"eve", "ssh-ed25519 not*base64"},
		"data of another kind":         {"eve", "ssh-rsa " + strings.Fields(key)[1]},
		"an admin who has another key": {"ada", testKey("ssh-ed25519", 3)},
		"a key another admin has":      {"eve", key},
	} {
		if changed, err := AddAdminSSHKey(root, c[0], c[1]); err == nil || changed {
			t.Errorf("%s: accepted", name)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(root, File)); string(after) != string(before) {
		t.Error("a refused run changed the file")
	}
}

func TestSetStateWritesTheBucketAndRefusesWhatTheSchemaWould(t *testing.T) {
	root := t.TempDir()
	if _, err := Init(root, Tools{Release: "v0.1.0"}); err != nil {
		t.Fatal(err)
	}
	if err := SetState(root, "tofu-state", "region-1", "https://s3.region-1.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := SetState(root, "other-state", "region-2", "https://s3.region-2.example.com"); err != nil {
		t.Fatal(err)
	}
	s, err := ReadSettings(root)
	if err != nil || s.State.Bucket != "other-state" || s.State.Region != "region-2" || s.State.Endpoint != "https://s3.region-2.example.com" {
		t.Errorf("%+v, %v", s.State, err)
	}
	for _, bad := range [][3]string{{"Tofu_State", "region-1", "https://s3.example.com"}, {"tofu-state", "Region 1", "https://s3.example.com"}, {"tofu-state", "region-1", "http://s3.example.com"}, {"tofu-state", "region-1", "https://s3.example.com/a$b"}, {"tofu-state", "region-1", "https://s3.example.com/a\"b"}} {
		if err := SetState(root, bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestProjectFileEditsKeepItsMode(t *testing.T) {
	root := tofuProject(t)
	path := filepath.Join(root, File)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAdminSSHKey(root, "ada", testKey("ssh-ed25519", 1)); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode became %v", info.Mode().Perm())
	}
}

func TestSetStateLeavesTheProjectFileAloneWhenTheStateCannotBeWritten(t *testing.T) {
	root := t.TempDir()
	if _, err := Init(root, Tools{Release: "v0.1.0"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, File)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := string(raw) + "\nstate: not-a-mapping\n"
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetState(root, "tofu-state", "region-1", "https://s3.example.com"); err == nil {
		t.Fatal("accepted")
	}
	if after, _ := os.ReadFile(path); string(after) != broken {
		t.Errorf("a refused run changed the file:\n%s", after)
	}
}
