// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

// Tools says where a project's autark8s tools come from: Release is a release's tag, Folder a folder
// that holds the tree, relative to the project.
type Tools struct {
	Release string
	Folder  string
}

// Collection is where the host collection's tarball is: a release's asset, or dist/ beside the tools' folder.
func (t Tools) Collection() string {
	if t.Folder != "" {
		return filepath.ToSlash(filepath.Join(t.Folder, "..", "dist", "autark8s-host-0.0.0.tar.gz"))
	}
	return release.CollectionURL(t.Release)
}

// Repository is the platform's repository, for the starter files that name it.
func (Tools) Repository() string { return release.Repository }

// Docs is the website's documentation for the tools' version: a release's minor, or latest for a folder.
func (t Tools) Docs() string {
	if t.Folder != "" {
		return release.DocsURL("")
	}
	return release.DocsURL(t.Release)
}

// ParseTools reads the --tools value: a path is a folder, anything else a release.
func ParseTools(value string) (Tools, error) {
	switch {
	case value == "":
		return Tools{}, errors.New("no release of the autark8s tools to pin: pass --tools <release tag | folder>")
	case strings.ContainsAny(value, "/.") && !strings.HasPrefix(value, "v"), strings.HasPrefix(value, "./"), strings.HasPrefix(value, "../"):
		return Tools{Folder: filepath.ToSlash(filepath.Clean(value))}, nil
	}
	return Tools{Release: value}, nil
}

// Init makes dir a project: a git repository if it is not in one, the project file, and every starter
// file Generate writes. It returns what it created; a starter file already there is kept, and the
// project file already there makes it fail with ErrExists.
func Init(dir string, tools Tools) ([]string, error) {
	if err := writeNew(filepath.Join(dir, File), settings); err != nil {
		return nil, err
	}
	created := []string{File}
	keep := func() (bool, error) { return false, nil }
	for _, f := range starterFiles {
		wrote, err := Generate(dir, f.path, tools, keep)
		if err != nil {
			return created, err
		}
		if wrote {
			created = append(created, f.path)
		}
	}
	made, err := gitInit(dir)
	if made {
		created = append(created, ".git/")
	}
	return created, err
}

// gitInit makes dir a git repository unless it is already inside one.
func gitInit(dir string) (bool, error) {
	if exec.Command("git", "-C", dir, "rev-parse", "--is-inside-work-tree").Run() == nil {
		return false, nil
	}
	if out, err := exec.Command("git", "init", "--quiet", dir).CombinedOutput(); err != nil {
		return false, fmt.Errorf("git init %s: %w: %s", dir, err, bytes.TrimSpace(out))
	}
	return true, nil
}
