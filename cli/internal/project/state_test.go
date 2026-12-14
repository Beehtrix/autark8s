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

func TestTheProjectsStateIsOneBackendNamedByItsKey(t *testing.T) {
	for state, want := range map[string]string{
		"state:\n  default:\n    s3:\n      bucket: b-1\n      endpoint: https://s3.example.com\n      region: r-1\n": "",
		"state:\n  bucket: b-1\n  region: r-1\n  endpoint: https://s3.example.com\n":                                  "run autark8s update",
		"state:\n  default:\n    pg:\n      conn: x\n":                                                                "pg is not a state backend",
		"state:\n  default:\n    s3: {bucket: b}\n    pg: {conn: x}\n":                                                "one key",
	} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, File), []byte(state), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := ReadSettings(root)
		switch {
		case want == "" && (err != nil || s.State.Default == nil || *s.State.Default.S3 != S3State{"b-1", "https://s3.example.com", "r-1"}):
			t.Errorf("%q: %+v, %v", state, s.State, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: error %v, want one saying %q", state, err, want)
		}
	}
}
