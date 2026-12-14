// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
)

var adminName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// checkAdminName says why the name is not one an admin may have.
func checkAdminName(name string) error {
	if !adminName.MatchString(name) {
		return fmt.Errorf("the name %q must be letters, digits, dots, dashes, underscores or @, at most 64", name)
	}
	return nil
}

// holder is an admin or a cluster that holds a key.
type holder struct {
	cluster bool
	name    string
}

func adminHolder(name string) holder   { return holder{name: name} }
func clusterHolder(name string) holder { return holder{cluster: true, name: name} }

// String is the holder as a message names it.
func (h holder) String() string {
	if h.cluster {
		return "the " + h.name + " cluster"
	}
	return h.name
}

// keyOwners is who holds each key of one kind in the project file.
type keyOwners struct {
	// kind names the keys in a message: "age key" or "SSH key".
	kind string
	// held lists each key's holders, the owner first: clusters, then admins, each by name.
	held map[string][]holder
	// key is each holder's key; a holder without one is absent.
	key map[holder]string
}

// ageOwners indexes the admins' and the clusters' age recipients in the settings.
func ageOwners(s Settings) keyOwners {
	o := keyOwners{kind: "age key", held: map[string][]holder{}, key: map[holder]string{}}
	for _, name := range slices.Sorted(maps.Keys(s.Clusters)) {
		o.add(clusterHolder(name), s.Clusters[name].AgeKey)
	}
	for _, name := range slices.Sorted(maps.Keys(s.Admins)) {
		o.add(adminHolder(name), s.Admins[name].AgeKey)
	}
	return o
}

// sshOwners indexes the admins' SSH keys in the settings, each as its type and data when it parses.
func sshOwners(s Settings) keyOwners {
	o := keyOwners{kind: "SSH key", held: map[string][]holder{}, key: map[holder]string{}}
	for _, name := range slices.Sorted(maps.Keys(s.Admins)) {
		key := s.Admins[name].SSHKey
		if parsed, err := publicKey(key); err == nil {
			key = parsed
		}
		o.add(adminHolder(name), key)
	}
	return o
}

func (o keyOwners) add(h holder, key string) {
	if key == "" {
		return
	}
	o.held[key] = append(o.held[key], h)
	o.key[h] = key
}

// owner returns who owns the key: its first holder.
func (o keyOwners) owner(key string) (holder, bool) {
	if hs := o.held[key]; len(hs) > 0 {
		return hs[0], true
	}
	return holder{}, false
}

// claim makes the key h's. It says whether that changes anything: h already holds this key. It refuses
// when h holds another key, ending its message with the hint, or when another holder owns this one.
func (o keyOwners) claim(h holder, key, hint string) (bool, error) {
	switch has := o.key[h]; {
	case has == key:
		return false, nil
	case has != "":
		return false, fmt.Errorf("%s has another %s in %s: %s", h, o.kind, File, hint)
	}
	return true, o.free(h, key)
}

// free says why h may not take the key: another holder owns it.
func (o keyOwners) free(h holder, key string) error {
	if other, ok := o.owner(key); ok && other != h {
		return fmt.Errorf("%s in %s", heldBy(other), File)
	}
	return nil
}

// heldBy words a key that the holder owns.
func heldBy(owner holder) string {
	return fmt.Sprintf("the key is %s's", owner)
}
