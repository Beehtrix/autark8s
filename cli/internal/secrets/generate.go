// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package secrets

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"

	"filippo.io/age"
	"golang.org/x/crypto/ssh"
)

// AgeKey returns a new age identity and its recipient.
func AgeKey() (identity, recipient string, err error) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	return id.String(), id.Recipient().String(), nil
}

// Passphrase returns 24 random bytes in base64.
func Passphrase() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// DeployKey returns a new ed25519 SSH key: its private half in OpenSSH's format, and its public half with comment.
func DeployKey(comment string) (private, public string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(block)), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + comment, nil
}

// TalosSecrets returns a new Talos secrets bundle for the Talos contract (v1.14), from the talosctl the project at
// root pins.
func TalosSecrets(root, contract string) ([]byte, error) {
	out, err := run(toolEnv(root), root, nil, "talosctl", "gen", "secrets", "--talos-version", contract, "-o", "-")
	if err != nil {
		return nil, fmt.Errorf("make the Talos secrets: %w", err)
	}
	return out, nil
}
