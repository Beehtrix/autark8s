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

// HostPassphrase gives the host a random LUKS passphrase in its encrypted host variables unless it has one; it never
// replaces one, which can't be recovered once lost.
func HostPassphrase(root, host string) (Passphrase, error) {
	if err := checkName(host); err != nil {
		return Passphrase{}, err
	}
	rel := HostVarsSecrets(host)
	path := filepath.Join(root, rel)
	result := Passphrase{Path: path}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return result, err
	}
	passphrase, err := luksPassphrase()
	if err != nil {
		return result, err
	}
	if raw == nil {
		plain, err := yaml.Marshal(map[string]string{passphraseKey: passphrase})
		if err != nil {
			return result, err
		}
		encrypted, err := secrets.Encrypt(root, rel, plain)
		if err != nil {
			return result, noPassphrase(err)
		}
		if err := writeNew(path, encrypted); err != nil {
			return result, err
		}
		result.Status = PassphraseCreated
		return result, nil
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		return result, fmt.Errorf("%s: %w", rel, err)
	}
	if _, ok := vars[passphraseKey]; ok {
		result.Status = PassphraseKept
		return result, nil
	}
	if err := secrets.Set(root, rel, passphraseKey, passphrase); err != nil {
		return result, noPassphrase(err)
	}
	result.Status = PassphraseAdded
	return result, nil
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
