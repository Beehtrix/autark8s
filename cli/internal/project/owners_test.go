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

// keyHolders is a project whose admin ada and cluster a hold age keys, and whose admin ada holds an SSH key.
func keyHolders(t *testing.T) string {
	t.Helper()
	root := tofuProject(t)
	if _, _, err := addAge(root, "ada", testAge("ada")); err != nil {
		t.Fatal(err)
	}
	if _, err := addSSH(root, "ada", testKey("ssh-ed25519", 1)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SetClusterAgeKey(root, "a", testAge("cluster a")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAKeyHeldByAnotherIsRefusedNamingItsHolder(t *testing.T) {
	root := keyHolders(t)
	before, _ := os.ReadFile(filepath.Join(root, File))
	for name, c := range map[string]struct {
		try   func() (bool, error)
		names string
	}{
		"admin vs admin, age":      {func() (bool, error) { return changedOnly(addAge(root, "eve", testAge("ada"))) }, "ada"},
		"admin vs cluster, age":    {func() (bool, error) { return changedOnly(addAge(root, "eve", testAge("cluster a"))) }, "a cluster"},
		"admin named as a cluster": {func() (bool, error) { return changedOnly(addAge(root, "a", testAge("cluster a"))) }, "a cluster"},
		"cluster vs admin, age":    {func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "b", testAge("ada"))) }, "ada"},
		"cluster vs cluster, age":  {func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "b", testAge("cluster a"))) }, "a cluster"},
		"admin vs admin, SSH":      {func() (bool, error) { return addSSH(root, "eve", testKey("ssh-ed25519", 1)) }, "ada"},
	} {
		changed, err := c.try()
		if err == nil || changed || !strings.Contains(err.Error(), c.names) {
			t.Errorf("%s: changed %v, %v; want an error naming %q", name, changed, err, c.names)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(root, File)); string(after) != string(before) {
		t.Error("a refused run changed the file")
	}
}

func TestAHolderKeepsItsOneKey(t *testing.T) {
	root := keyHolders(t)
	before, _ := os.ReadFile(filepath.Join(root, File))
	for name, try := range map[string]func() (bool, error){
		"an admin's age key again":  func() (bool, error) { return changedOnly(addAge(root, "ada", testAge("ada"))) },
		"a cluster's age key again": func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "a", testAge("cluster a"))) },
		"an admin's SSH key again":  func() (bool, error) { return addSSH(root, "ada", testKey("ssh-ed25519", 1)) },
	} {
		if changed, err := try(); err != nil || changed {
			t.Errorf("%s: changed %v, %v", name, changed, err)
		}
	}
	for name, try := range map[string]func() (bool, error){
		"another age key for an admin":  func() (bool, error) { return changedOnly(addAge(root, "ada", testAge("x"))) },
		"another age key for a cluster": func() (bool, error) { return changedOnly(SetClusterAgeKey(root, "a", testAge("x"))) },
		"another SSH key for an admin":  func() (bool, error) { return addSSH(root, "ada", testKey("ssh-ed25519", 2)) },
	} {
		if changed, err := try(); err == nil || changed || !strings.Contains(err.Error(), "another") {
			t.Errorf("%s: changed %v, %v", name, changed, err)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(root, File)); string(after) != string(before) {
		t.Error("the file changed")
	}
}

func TestAnAdminWithOneKindOfKeyTakesTheOther(t *testing.T) {
	root := keyHolders(t)
	if changed, err := addSSH(root, "eve", testKey("ssh-ed25519", 2)); err != nil || !changed {
		t.Fatalf("SSH key: changed %v, %v", changed, err)
	}
	if changed, _, err := addAge(root, "eve", testAge("eve")); err != nil || !changed {
		t.Fatalf("age key: changed %v, %v", changed, err)
	}
	if changed, _, err := addAge(root, "b", testAge("admin b")); err != nil || !changed {
		t.Fatalf("an admin named as a cluster with a key of its own: changed %v, %v", changed, err)
	}
	if changed, _, err := SetClusterAgeKey(root, "b", testAge("cluster b")); err != nil || !changed {
		t.Fatalf("a cluster named as an admin with a key of its own: changed %v, %v", changed, err)
	}
}

func TestAnAdminNameIsRefusedByEveryCommandThatAddsOne(t *testing.T) {
	root := tofuProject(t)
	for _, name := range []string{"", "ada l", "-ada", ".ada", "ada/x", strings.Repeat("a", 65)} {
		if _, _, err := addAge(root, name, testAge("x")); err == nil || !strings.Contains(err.Error(), "letters, digits") {
			t.Errorf("admin add --age %q: %v", name, err)
		}
		if _, err := addSSH(root, name, testKey("ssh-ed25519", 3)); err == nil || !strings.Contains(err.Error(), "letters, digits") {
			t.Errorf("admin add --ssh %q: %v", name, err)
		}
	}
	for _, name := range []string{"ada", "a.b-c_d@e", "0", strings.Repeat("a", 64)} {
		if _, _, err := addAge(root, name, testAge(name)); err != nil {
			t.Errorf("admin add --age %q: %v", name, err)
		}
	}
}

func TestCheckAgeKeysNamesTheFirstHolderOfASharedKey(t *testing.T) {
	root := keyHolders(t)
	for name, key := range map[string]string{
		"bob": testAge("ada"),
		"cy":  testAge("cluster a"),
		"dee": testAge("cluster a"),
	} {
		if err := setValue(root, []string{"admins", name, "age_key"}, key); err != nil {
			t.Fatal(err)
		}
	}
	problems, err := CheckAgeKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bob: ada", "cy: cluster", "dee: cluster"}
	if len(problems) != len(want) {
		t.Fatalf("problems:\n%s", strings.Join(problems, "\n"))
	}
	for i, w := range want {
		who, other, _ := strings.Cut(w, ": ")
		if !strings.HasPrefix(problems[i], who+":") || !strings.Contains(problems[i], other) {
			t.Errorf("problem %d: %q, want %s naming %s", i, problems[i], who, other)
		}
	}
}

func TestRemoveAdminKeepsSomeoneWhoCanDecrypt(t *testing.T) {
	root := keyHolders(t)
	// A cluster's key does not decrypt what only admins read.
	if _, _, err := RemoveAdmin(root, "ada"); err == nil {
		t.Error("removed the only admin with an age key while a cluster has one")
	}
	if err := setValue(root, []string{"admins", "eve", "age_key"}, testAge("ada")); err != nil {
		t.Fatal(err)
	}
	if hadAge, _, err := RemoveAdmin(root, "ada"); err != nil || !hadAge {
		t.Errorf("another admin holds the same key: had an age key %v, %v", hadAge, err)
	}
	if _, _, err := RemoveAdmin(root, "eve"); err == nil {
		t.Error("removed the last admin with an age key")
	}
}

func TestAddAdminWritesNeitherKeyWhenOneIsRefused(t *testing.T) {
	root := keyHolders(t)
	before, err := os.ReadFile(filepath.Join(root, File))
	if err != nil {
		t.Fatal(err)
	}
	_, err = AddAdmin(root, "eve", AdminKeys{SSH: testKey("ssh-ed25519", 2), Age: testAge("ada")})
	if err == nil || !strings.Contains(err.Error(), "ada") {
		t.Fatalf("error %v, want the age key refused naming ada", err)
	}
	after, _ := os.ReadFile(filepath.Join(root, File))
	if string(after) != string(before) {
		t.Errorf("the SSH key was written although the age key was refused:\n%s", after)
	}
}

func TestAnSSHKeyStoredWithACommentStillCountsAsItsAdmins(t *testing.T) {
	root := tofuProject(t)
	key := testKey("ssh-ed25519", 1)
	if err := setValue(root, []string{"admins", "ada", "ssh_key"}, key+" ada@laptop"); err != nil {
		t.Fatal(err)
	}
	if _, err := addSSH(root, "eve", key); err == nil || !strings.Contains(err.Error(), "ada") {
		t.Errorf("error %v, want the key refused as ada's", err)
	}
	problems, err := CheckAdminSSHKeys(root)
	if err != nil || len(problems) != 1 || strings.Contains(problems[0], "too") {
		t.Errorf("problems %v, %v: want only the comment reported", problems, err)
	}
}
