// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// verify.go checks a release before Run trusts it: the platform's artifacts by their cosign signature, and the
// archives of the CLI and of autark8s-tools by their build attestation, each from the release workflow, run on the release's tag at a commit on main or on the release branch of its minor line.

package update

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

// Verifier checks a release of the platform before Run trusts it.
type Verifier interface {
	// Artifact returns the digest of the version's artifact at release.PlatformArtifact or ModuleArtifact, once its signature verifies.
	Artifact(artifact, version string) (string, error)
	// CLI calls run with the path of the version's CLI for this machine, once its archive's build attestation
	// verifies, and returns run's error; the CLI is gone once run returns.
	CLI(version string, run func(path string) error) error
	// Tools verifies the build attestation of the version's autark8s-tools archive.
	Tools(version string) error
}

// Sigstore verifies a release with cosign, against the identity of the release workflow.
type Sigstore struct {
	// Root is the project's folder; cosign runs there.
	Root    string
	GitHub  GitHub
	Digests Digests
	// Cosign runs cosign with args in dir and returns what it printed.
	Cosign func(dir string, args ...string) ([]byte, error)
}

// Artifact reads the digest the version's tag names at the artifact on ghcr.io and verifies the signature on that digest.
func (s Sigstore) Artifact(artifact, version string) (string, error) {
	if artifact != release.PlatformArtifact && artifact != release.ModuleArtifact {
		return "", fmt.Errorf("%s is not an artifact of the platform's release workflow", artifact)
	}
	_, commit, err := s.GitHub.Branch(version)
	if err != nil {
		return "", err
	}
	digest, err := s.Digests.Digest(artifact, version, false)
	if err != nil {
		return "", err
	}
	ref := strings.TrimPrefix(artifact, "oci://") + "@" + digest
	if out, err := s.Cosign(s.Root, append(append([]string{"verify"}, release.CosignIdentity(version, commit)...), ref)...); err != nil {
		return "", fmt.Errorf("cosign does not verify %s: %s", ref, said(out, err))
	}
	return digest, nil
}

// CLI downloads the version's archive for this machine into a new temporary folder, verifies a build attestation
// GitHub holds for it, unpacks the CLI there and calls run with its path; the folder is removed once run returns.
func (s Sigstore) CLI(version string, run func(path string) error) error {
	work, err := os.MkdirTemp("", "autark8s-cli-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	asset := fmt.Sprintf("autark8s-%s-%s-%s.tar.gz", strings.TrimPrefix(version, "v"), runtime.GOOS, runtime.GOARCH)
	archive, _, err := s.fetch(version, asset, work)
	if err != nil {
		return err
	}
	unpacked := filepath.Join(work, "cli")
	if err := unpackCLI(archive, unpacked); err != nil {
		return fmt.Errorf("%s: %w", asset, err)
	}
	return run(filepath.Join(unpacked, "autark8s"))
}

// Tools downloads the version's autark8s-tools archive and verifies a build attestation GitHub holds for it.
func (s Sigstore) Tools(version string) error {
	work, err := os.MkdirTemp("", "autark8s-tools-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	_, _, err = s.fetch(version, "autark8s-tools-"+strings.TrimPrefix(version, "v")+".tar.gz", work)
	return err
}

// fetch downloads the version's asset into work and verifies its build attestation; it returns the archive and its sha256.
func (s Sigstore) fetch(version, asset, work string) (string, string, error) {
	_, commit, err := s.GitHub.Branch(version)
	if err != nil {
		return "", "", err
	}
	archive := filepath.Join(work, asset)
	sum, err := s.GitHub.Download(version, asset, archive)
	if err != nil {
		return "", "", err
	}
	if err := s.attested(version, commit, archive, sum, work); err != nil {
		return "", "", fmt.Errorf("%s (sha256:%s): %w", asset, sum, err)
	}
	return archive, sum, nil
}

// attested verifies one of the attestations GitHub holds for the archive with cosign, as SLSA provenance.
func (s Sigstore) attested(version, commit, archive, sum, work string) error {
	bundles, err := s.GitHub.Attestations(sum)
	if err != nil {
		return err
	}
	if len(bundles) == 0 {
		return errors.New("GitHub holds no attestation of it")
	}
	var refused []string
	for i, b := range bundles {
		bundle := filepath.Join(work, fmt.Sprintf("attestation-%d.json", i))
		if err := os.WriteFile(bundle, b, 0o600); err != nil {
			return err
		}
		args := append([]string{"verify-blob-attestation", "--bundle", bundle, "--type", "https://slsa.dev/provenance/v1"}, release.CosignIdentity(version, commit)...)
		out, err := s.Cosign(s.Root, append(args, archive)...)
		if err == nil {
			return nil
		}
		refused = append(refused, said(out, err))
	}
	return fmt.Errorf("cosign verifies none of its %d attestations: %s", len(bundles), strings.Join(refused, "; "))
}

// unpackCLI writes the archive's bin/autark8s into the new folder dir.
func unpackCLI(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("the archive has no bin/autark8s")
		}
		if err != nil {
			return err
		}
		if path.Clean(h.Name) != "bin/autark8s" || h.Typeflag != tar.TypeReg {
			continue
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(dir, "autark8s"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
}

// said is what a failed command printed, or its error when it printed nothing.
func said(out []byte, err error) string {
	if text := strings.TrimSpace(string(out)); text != "" {
		return text
	}
	return err.Error()
}

// Cosign returns what runs cosign at version through mise in dir, whatever the project there pins; with no version,
// the cosign the project pins.
func Cosign(version string) func(dir string, args ...string) ([]byte, error) {
	return func(dir string, args ...string) ([]byte, error) {
		run := []string{"exec", "--", "cosign"}
		if version != "" {
			run = []string{"exec", "cosign@" + version, "--", "cosign"}
		}
		cmd := exec.Command("mise", append(run, args...)...)
		cmd.Dir, cmd.Env = dir, os.Environ()
		return cmd.CombinedOutput()
	}
}
