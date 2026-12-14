// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import "time"

// TrustedRootPath is the path of the caller's root in the workstation's system trust store, at the network daemon.
const TrustedRootPath = "/v1/trusted-root"

// TrustedRootSpec is the body of PUT /v1/trusted-root: the key the caller's intermediate is for.
type TrustedRootSpec struct {
	// PublicKey is an ECDSA P-256 public key, as a DER SubjectPublicKeyInfo: base64 in JSON.
	PublicKey []byte `json:"public_key"`
}

// TrustedRoot is the caller's root, as the system trust store holds it.
type TrustedRoot struct {
	UID uint32 `json:"uid"`
	// SHA256 is the root's fingerprint: the SHA-256 of its DER, in hex.
	SHA256 string `json:"sha256"`
	// Root and Intermediate are the new root and the intermediate it signed for the key asked for, in DER, in the
	// answer to PUT only.
	Root         []byte `json:"root,omitempty"`
	Intermediate []byte `json:"intermediate,omitempty"`
}

// CAPath is the path of the user's CA, at the engine.
const CAPath = "/v1/ca"

// RootCA is the user's CA: the root the workstation trusts, and the intermediate the engine signs with. No key is
// answered.
type RootCA struct {
	// Certificate is the root in PEM.
	Certificate string `json:"certificate"`
	Subject     string `json:"subject"`
	// SHA256 is the root's fingerprint: the SHA-256 of its DER, in hex.
	SHA256   string    `json:"sha256"`
	NotAfter time.Time `json:"not_after"`
	// Intermediate is the engine's CA in PEM, which a service serves after its own certificate.
	Intermediate string `json:"intermediate"`
}
