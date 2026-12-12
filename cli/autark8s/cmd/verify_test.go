// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/release"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

func TestTheCLIsVerifierRunsTheCosignTheCLIWasBuiltWith(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte("#!/bin/sh\necho \"$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := release.CosignVersion
	release.CosignVersion = "3.1.6"
	t.Cleanup(func() { release.CosignVersion = was })

	s, ok := sigstore(t.TempDir()).(update.Sigstore)
	if !ok {
		t.Fatalf("the CLI verifies with %T", sigstore(""))
	}
	out, err := s.Cosign(t.TempDir(), "version")
	if err != nil {
		t.Fatal(err)
	}
	if want := "exec cosign@3.1.6 -- cosign version\n"; string(out) != want {
		t.Fatalf("mise ran as %q, want %q", out, want)
	}
}
