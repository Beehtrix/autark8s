// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import "time"

// TrustedRootPath is the path of the caller's root in the workstation's system trust store, at the network daemon.
const TrustedRootPath = "/v1/trusted-root"

// TrustedRootSpec is the body of PUT /v1/trusted-root.
type TrustedRootSpec struct {
	// Certificate is the root, one certificate in DER: base64 in JSON.
	Certificate []byte `json:"certificate"`
}

// TrustedRoot is the caller's root, as the system trust store holds it.
type TrustedRoot struct {
	UID uint32 `json:"uid"`
	// SHA256 is the root's fingerprint: the SHA-256 of its DER, in hex.
	SHA256 string `json:"sha256"`
}

// CAPath is the path of the user's root CA, at the engine.
const CAPath = "/v1/ca"

// RootCA is the user's root CA, which the engine holds and the workstation trusts. Its key is never answered.
type RootCA struct {
	// Certificate is the root in PEM.
	Certificate string `json:"certificate"`
	Subject     string `json:"subject"`
	// SHA256 is the root's fingerprint: the SHA-256 of its DER, in hex.
	SHA256   string    `json:"sha256"`
	NotAfter time.Time `json:"not_after"`
}
