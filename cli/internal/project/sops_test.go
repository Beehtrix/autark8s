// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"filippo.io/age"
)

var (
	testAgesMu sync.Mutex
	testAges   = map[string]string{}
)

// testAge is a generated age recipient, the same for the same fill; fill tells two apart.
func testAge(fill string) string {
	testAgesMu.Lock()
	defer testAgesMu.Unlock()
	if r, ok := testAges[fill]; ok {
		return r
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		panic(err)
	}
	testAges[fill] = id.Recipient().String()
	return testAges[fill]
}

func readSOPS(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, SOPSFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTheSOPSConfigGivesEachClusterTheAdminsAndItsOwnKey(t *testing.T) {
	root := tofuProject(t)
	for name, key := range map[string]string{"grace": testAge("g"), "ada": testAge("a")} {
		if _, _, err := addAge(root, name, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, change, err := SetClusterAgeKey(root, "b", testAge("b")); err != nil || change != SOPSRecipientsChanged {
		t.Fatalf("change %v, %v", change, err)
	}
	got := readSOPS(t, root)
	for _, want := range []string{
		"x-admins: &admins\n  - &admin-ada " + testAge("a") + "\n  - &admin-grace " + testAge("g") + "\n",
		"  b: &cluster-b " + testAge("b") + "\n",
		"  - path_regex: kubernetes/b/.*\\.sops\\.ya?ml$\n    encrypted_regex: ^(data|stringData)$\n    age:\n      - *admin-ada\n      - *admin-grace\n      - *cluster-b\n",
		"  - path_regex: (talos|tofu|ansible|accounts)/.*\\.sops\\.ya?ml$\n    age: *admins\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "kubernetes/a/") {
		t.Error("a rule for a cluster with no key")
	}
	if change, err := RenderSOPS(root); err != nil || change != SOPSUnchanged {
		t.Errorf("a second render: change %v, %v", change, err)
	}
	if current, err := SOPSIsCurrent(root); err != nil || !current {
		t.Errorf("current %v, %v", current, err)
	}
	if err := setValue(root, []string{"admins", "linus", "age_key"}, testAge("l")); err != nil {
		t.Fatal(err)
	}
	if current, _ := SOPSIsCurrent(root); current {
		t.Error("current after the project file changed")
	}
}

func TestAChangeToAnAgeKeyRewritesTheSOPSConfig(t *testing.T) {
	root := tofuProject(t)
	if changed, change, err := addAge(root, "ada", testAge("a")); err != nil || !changed || change != SOPSRecipientsChanged {
		t.Fatalf("a first admin: changed %v, change %v, %v", changed, change, err)
	}
	if !strings.Contains(readSOPS(t, root), testAge("a")) {
		t.Error("the admin's key is not in the SOPS config")
	}
	if changed, change, err := addAge(root, "ada", testAge("a")); err != nil || changed || change != SOPSUnchanged {
		t.Errorf("the same key again: changed %v, change %v, %v", changed, change, err)
	}
	if _, change, err := addAge(root, "grace", testAge("g")); err != nil || change != SOPSRecipientsChanged {
		t.Errorf("a second admin: change %v, %v", change, err)
	}
	if _, change, err := SetClusterAgeKey(root, "a", testAge("c")); err != nil || change != SOPSRecipientsChanged {
		t.Errorf("a cluster: change %v, %v", change, err)
	}
	if hadAge, change, err := RemoveAdmin(root, "grace"); err != nil || !hadAge || change != SOPSRecipientsChanged {
		t.Errorf("removing an admin: had an age key %v, change %v, %v", hadAge, change, err)
	}
	if strings.Contains(readSOPS(t, root), testAge("g")) {
		t.Error("a removed admin's key is still in the SOPS config")
	}
	if current, err := SOPSIsCurrent(root); err != nil || !current {
		t.Errorf("current %v, %v", current, err)
	}
}

func TestAClusterKeyWithNoAdminToDecryptIsWrittenAndSaysTheSOPSConfigIsNot(t *testing.T) {
	root := tofuProject(t)
	changed, _, err := SetClusterAgeKey(root, "a", testAge("c"))
	if !changed || err == nil || !strings.Contains(err.Error(), "no admin has an age key") {
		t.Errorf("changed %v, %v", changed, err)
	}
	if _, err := os.Stat(filepath.Join(root, SOPSFile)); err == nil {
		t.Error("wrote the SOPS config")
	}
}

func TestTheSOPSConfigNeedsAnAdminWhoCanDecrypt(t *testing.T) {
	root := tofuProject(t)
	if _, err := addSSH(root, "ada", testKey("ssh-ed25519", 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderSOPS(root); err == nil {
		t.Fatal("rendered with no admin age key")
	}
	if _, err := os.Stat(filepath.Join(root, SOPSFile)); err == nil {
		t.Error("wrote the file")
	}
}

func TestAgeKeysAreOnePerOwnerAndNeverReplaced(t *testing.T) {
	root := tofuProject(t)
	if _, _, err := addAge(root, "ada", testAge("a")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SetClusterAgeKey(root, "a", testAge("c")); err != nil {
		t.Fatal(err)
	}
	if changed, _, err := addAge(root, "ada", testAge("a")); err != nil || changed {
		t.Errorf("the same key again: changed %v, %v", changed, err)
	}
	before, _ := os.ReadFile(filepath.Join(root, File))
	for name, try := range map[string]func() (bool, error){
		"another key for an admin":     func() (bool, error) { return changedOnly(addAge(root, "ada", testAge("x"))) },
		"an admin's key for another":   func() (bool, error) { return changedOnly(addAge(root, "eve", testAge("a"))) },
		"a cluster's key for an admin": func() (bool, error) { return changedOnly(addAge(root, "eve", testAge("c"))) },
		"what is not a recipient": func() (bool, error) {
			return changedOnly(addAge(root, "eve", "AGE-SECRET-KEY-1"+strings.Repeat("Q", 58)))
		},
		"another key for a cluster":    func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "a", testAge("x"))) },
		"an admin's key for a cluster": func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "b", testAge("a"))) },
		"a cluster the topology lacks": func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "c", testAge("x"))) },
	} {
		if changed, err := try(); err == nil || changed {
			t.Errorf("%s: accepted", name)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(root, File)); string(after) != string(before) {
		t.Error("a refused run changed the file")
	}
}

func TestRemoveAdminTakesTheWholeEntryButNotTheLastWhoCanDecrypt(t *testing.T) {
	root := tofuProject(t)
	for _, name := range []string{"ada", "grace"} {
		if _, _, err := addAge(root, name, testAge(name[:1])); err != nil {
			t.Fatal(err)
		}
		if _, err := addSSH(root, name, testKey("ssh-ed25519", name[0])); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := addSSH(root, "ops", testKey("ssh-ed25519", 9)); err != nil {
		t.Fatal(err)
	}
	if hadAge, _, err := RemoveAdmin(root, "ops"); err != nil || hadAge {
		t.Errorf("an admin with only an SSH key: had an age key %v, %v", hadAge, err)
	}
	if hadAge, _, err := RemoveAdmin(root, "grace"); err != nil || !hadAge {
		t.Fatalf("had an age key %v, %v", hadAge, err)
	}
	have, _ := ReadSettings(root)
	if _, left := have.Admins["grace"]; left || len(have.Admins) != 1 || have.Admins["ada"].SSHKey == "" {
		t.Errorf("admins left: %+v", have.Admins)
	}
	if _, _, err := RemoveAdmin(root, "ada"); err == nil {
		t.Error("removed the last admin who can decrypt")
	}
	if _, _, err := RemoveAdmin(root, "nobody"); err == nil {
		t.Error("removed an admin who is not there")
	}
}

func TestRenderingOverAHandWrittenFileSaysWhetherTheRecipientsChanged(t *testing.T) {
	root := tofuProject(t)
	if _, _, err := addAge(root, "ada", testAge("a")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SetClusterAgeKey(root, "b", testAge("b")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, SOPSFile)
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rules := func(cluster, admins string) string {
		return "# written by hand\ncreation_rules:\n" +
			"  - path_regex: kubernetes/b/.*\\.sops\\.ya?ml$\n    encrypted_regex: ^(data|stringData)$\n    age: " + cluster + "\n" +
			"  - path_regex: (talos|tofu|ansible|accounts)/.*\\.sops\\.ya?ml$\n    age: " + admins + "\n"
	}

	// The same recipients for the same paths, written another way and in another order.
	write(rules(testAge("b")+","+testAge("a"), "["+testAge("a")+"]"))
	if change, err := RenderSOPS(root); err != nil || change != SOPSRewritten {
		t.Errorf("the same recipients: change %v, %v", change, err)
	}
	// One recipient more than the project file gives.
	write(rules(testAge("b")+","+testAge("a")+","+testAge("x"), testAge("a")))
	if change, err := RenderSOPS(root); err != nil || change != SOPSRecipientsChanged {
		t.Errorf("another recipient: change %v, %v", change, err)
	}
	// Another path for the same recipients.
	write(strings.Replace(rules(testAge("b")+","+testAge("a"), testAge("a")), "kubernetes/b/", "kubernetes/other/", 1))
	if change, err := RenderSOPS(root); err != nil || change != SOPSRecipientsChanged {
		t.Errorf("another path: change %v, %v", change, err)
	}
	// A file that can't be read as rules.
	write("creation_rules: [unclosed\n")
	if change, err := RenderSOPS(root); err != nil || change != SOPSRecipientsChanged {
		t.Errorf("an unreadable file: change %v, %v", change, err)
	}
}

// changedOnly is what a change to an age key says about the project file.
func changedOnly(changed bool, _ SOPSChange, err error) (bool, error) {
	return changed, err
}
