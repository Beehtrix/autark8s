// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package report prints what a command did to the project, naming each file relative to the project's root.
package report

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/a-h-i/autark8s/cli/internal/project"
)

// Path is path relative to the project's root, with forward slashes; path itself when it is not under root.
func Path(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// Created prints a "created" line for each path.
func Created(w io.Writer, root string, paths ...string) {
	for _, path := range paths {
		fmt.Fprintf(w, "created %s\n", Path(root, path))
	}
}

// Changed prints a "changed" line for each path.
func Changed(w io.Writer, root string, paths ...string) {
	for _, path := range paths {
		fmt.Fprintf(w, "changed %s\n", Path(root, path))
	}
}

// Passphrase prints the file HostPassphrase created or changed, and nothing for one it kept.
func Passphrase(w io.Writer, root string, p project.Passphrase) {
	switch p.Status {
	case project.PassphraseCreated:
		Created(w, root, p.Path)
	case project.PassphraseAdded:
		Changed(w, root, p.Path)
	}
}

// SOPS prints what a rewrite of the SOPS configuration did, and what a person does next.
func SOPS(w io.Writer, change project.SOPSChange) {
	switch change {
	case project.SOPSUnchanged:
		fmt.Fprintf(w, "%s is current\n", project.SOPSFile)
	case project.SOPSRewritten:
		fmt.Fprintf(w, "wrote %s: every path keeps its recipients, so no secret needs re-encrypting\n", project.SOPSFile)
	default:
		fmt.Fprintf(w, "wrote %s\n", project.SOPSFile)
		fmt.Fprintln(w, "next: re-encrypt every secret to the new recipients, as an admin who can decrypt them:")
		fmt.Fprintln(w, "  git ls-files -z '*.sops.yaml' ':!:.sops.yaml' | xargs -0 -n1 sops updatekeys -y")
	}
}
