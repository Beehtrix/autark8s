// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/secrets"
)

// passphraseKey is the host variable that holds a host's LUKS passphrase.
const passphraseKey = "luks_passphrase"

// Passphrase says what HostPassphrase did: Created the host's secrets file, Added the key to it, or Kept the one there.
type Passphrase struct {
	Path   string
	Status string
}

// The statuses of a Passphrase.
const (
	PassphraseCreated = "created"
	PassphraseAdded   = "added"
	PassphraseKept    = "kept"
)

// HostVarsSecrets is the path of the host's encrypted host variables, relative to the project's root.
func HostVarsSecrets(host string) string {
	return filepath.Join("ansible", "inventory", "host_vars", host+".sops.yaml")
}

// PlanPassphrase says what HostPassphrase would do for the host, and changes nothing.
func PlanPassphrase(root, host string) (Passphrase, error) {
	p, _, err := planPassphrase(root, host)
	return p, err
}

// HostPassphrase gives the host a random LUKS passphrase in its encrypted host variables unless it has one; it never
// replaces one, which can't be recovered once lost.
func HostPassphrase(root, host string) (Passphrase, error) {
	planned, rel, err := planPassphrase(root, host)
	if err != nil || planned.Status == PassphraseKept {
		return planned, err
	}
	done := Passphrase{Path: planned.Path}
	passphrase, err := luksPassphrase()
	if err != nil {
		return done, err
	}
	if planned.Status == PassphraseCreated {
		plain, err := yaml.Marshal(map[string]string{passphraseKey: passphrase})
		if err != nil {
			return done, err
		}
		encrypted, err := secrets.Encrypt(root, rel, plain)
		if err != nil {
			return done, noPassphrase(err)
		}
		if err := writeNew(planned.Path, encrypted); err != nil {
			return done, err
		}
	} else if err := secrets.Set(root, rel, passphraseKey, passphrase); err != nil {
		return done, noPassphrase(err)
	}
	return planned, nil
}

// planPassphrase reads the host's secrets file: Created when there is none, Added when it lacks the key, Kept else.
func planPassphrase(root, host string) (Passphrase, string, error) {
	if err := checkName(host); err != nil {
		return Passphrase{}, "", err
	}
	rel := HostVarsSecrets(host)
	p := Passphrase{Path: filepath.Join(root, rel)}
	raw, err := os.ReadFile(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		p.Status = PassphraseCreated
		return p, rel, nil
	}
	if err != nil {
		return p, rel, err
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		return p, rel, fmt.Errorf("%s: %w", rel, err)
	}
	if _, ok := vars[passphraseKey]; ok {
		p.Status = PassphraseKept
	} else {
		p.Status = PassphraseAdded
	}
	return p, rel, nil
}

func noPassphrase(err error) error {
	return fmt.Errorf("%w: the passphrase is encrypted to the admins' age keys; with none, add one with autark8s admin add <name> --age <key>", err)
}

// luksPassphrase is 64 random bytes as hex.
func luksPassphrase() (string, error) {
	b := make([]byte, 64)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
