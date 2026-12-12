// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/update"
)

const tagCommit = "8e15c9257a233ac455883114ff6787857a4b5873"

// fakeGitHub answers the compare of main with each tag: status, at tagCommit.
func fakeGitHub(t *testing.T, status string, routes map[string]http.HandlerFunc) update.GitHub {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/a-h-i/autark8s/compare/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"status": %q, "merge_base_commit": {"sha": %q}}`, status, tagCommit)
	})
	for path, h := range routes {
		mux.HandleFunc(path, h)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return update.GitHub{API: server.URL, Web: server.URL}
}

// fakeCosign records each run, and fails with said when it is set: every run, or the first refuse when it is above 0.
type fakeCosign struct {
	said   string
	refuse int
	runs   [][]string
}

func (c *fakeCosign) run(_ string, args ...string) ([]byte, error) {
	c.runs = append(c.runs, args)
	if c.said != "" && (c.refuse == 0 || len(c.runs) <= c.refuse) {
		return []byte(c.said + "\n"), errors.New("exit status 1")
	}
	return nil, nil
}

// flag returns the value after name in args.
func flag(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func TestThePlatformsDigestIsVerifiedAgainstTheReleaseWorkflowOnTheTagAtItsCommit(t *testing.T) {
	cosign := &fakeCosign{}
	s := update.Sigstore{GitHub: fakeGitHub(t, "behind", nil), Digests: &fakeDigests{}, Cosign: cosign.run}
	digest, err := s.Artifact(release.PlatformArtifact, "v0.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if digest != digestOf("v0.0.3") || len(cosign.runs) != 1 {
		t.Fatalf("digest %s after %d runs of cosign", digest, len(cosign.runs))
	}
	args := cosign.runs[0]
	if args[0] != "verify" || args[len(args)-1] != "ghcr.io/a-h-i/autark8s/kubernetes@"+digest {
		t.Errorf("cosign %v does not verify the digest", args)
	}
	for name, want := range map[string]string{
		"--certificate-identity":                   "https://github.com/a-h-i/autark8s/.github/workflows/release.yaml@refs/tags/v0.0.3",
		"--certificate-oidc-issuer":                "https://token.actions.githubusercontent.com",
		"--certificate-github-workflow-repository": "a-h-i/autark8s",
		"--certificate-github-workflow-ref":        "refs/tags/v0.0.3",
		"--certificate-github-workflow-sha":        tagCommit,
	} {
		if got := flag(args, name); got != want {
			t.Errorf("%s %q, want %q", name, got, want)
		}
	}
}

func TestTheModulesDigestIsVerifiedAtTheirOwnAddressAgainstTheSameWorkflow(t *testing.T) {
	cosign := &fakeCosign{}
	digests := &fakeDigests{}
	s := update.Sigstore{GitHub: fakeGitHub(t, "behind", nil), Digests: digests, Cosign: cosign.run}
	digest, err := s.Artifact(release.ModuleArtifact, "v0.0.3")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(digests.asked, []string{release.ModuleArtifact + ":v0.0.3"}) || len(cosign.runs) != 1 {
		t.Fatalf("asked the registry %v, ran cosign %d times", digests.asked, len(cosign.runs))
	}
	args := cosign.runs[0]
	if args[len(args)-1] != "ghcr.io/a-h-i/autark8s/tofu@"+digest || flag(args, "--certificate-identity") != "https://github.com/a-h-i/autark8s/.github/workflows/release.yaml@refs/tags/v0.0.3" {
		t.Errorf("cosign %v does not verify the modules' digest against the release workflow", args)
	}
}

func TestAnArtifactThePlatformDoesNotSignIsNotVerified(t *testing.T) {
	cosign := &fakeCosign{}
	s := update.Sigstore{GitHub: fakeGitHub(t, "behind", nil), Digests: &fakeDigests{}, Cosign: cosign.run}
	if _, err := s.Artifact("oci://registry.example.com/mirror/tofu", "v0.0.3"); err == nil || len(cosign.runs) != 0 {
		t.Errorf("error %v after %d runs of cosign, want a refusal before cosign", err, len(cosign.runs))
	}
}

// branchGitHub answers the compare of each branch in statuses with a tag: its status at tagCommit, or at the
// merge base after an @ ("behind@abc"), or a 500 for "error"; a branch not in statuses does not exist.
func branchGitHub(t *testing.T, statuses map[string]string) update.GitHub {
	t.Helper()
	prefix := "/repos/a-h-i/autark8s/compare/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base, _, ok := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), prefix), "...")
		branch, err := url.PathUnescape(base)
		if !strings.HasPrefix(r.URL.EscapedPath(), prefix) || !ok || err != nil {
			http.NotFound(w, r)
			return
		}
		switch status, known := statuses[branch]; {
		case !known:
			http.NotFound(w, r)
		case status == "error":
			http.Error(w, "unavailable", http.StatusInternalServerError)
		default:
			status, sha, found := strings.Cut(status, "@")
			if !found {
				sha = tagCommit
			}
			fmt.Fprintf(w, `{"status": %q, "merge_base_commit": {"sha": %q}}`, status, sha)
		}
	}))
	t.Cleanup(server.Close)
	return update.GitHub{API: server.URL, Web: server.URL}
}

func TestOnlyACommitBehindOrAtABranchsTipWithAWellFormedCommitIsOnTheBranch(t *testing.T) {
	for answer, on := range map[string]bool{
		"behind":              true,
		"identical":           true,
		"ahead":               false,
		"diverged":            false,
		"behind@":             false,
		"identical@8e15c925":  false,
		"behind@not-a-commit": false,
	} {
		t.Run(answer, func(t *testing.T) {
			gh := branchGitHub(t, map[string]string{"main": answer, "release/v0.0": answer})
			branch, commit, err := gh.Branch("v0.0.4")
			if on && (err != nil || branch != "main" || commit != tagCommit) {
				t.Errorf("branch %q at %q, error %v; want main at the tag's commit", branch, commit, err)
			}
			if !on && err == nil {
				t.Errorf("accepted on %s at %q", branch, commit)
			}
		})
	}
}

func TestAReleaseOnItsLinesBranchIsVerifiedAtItsCommit(t *testing.T) {
	gh := branchGitHub(t, map[string]string{"main": "diverged", "release/v0.0": "behind"})
	cosign := &fakeCosign{}
	s := update.Sigstore{GitHub: gh, Digests: &fakeDigests{}, Cosign: cosign.run}
	if _, err := s.Artifact(release.PlatformArtifact, "v0.0.4"); err != nil {
		t.Fatal(err)
	}
	if len(cosign.runs) != 1 || flag(cosign.runs[0], "--certificate-github-workflow-sha") != tagCommit {
		t.Errorf("cosign ran %v, want one run at the tag's commit", cosign.runs)
	}
}

func TestAReleaseOnNeitherMainNorItsOwnLinesBranchIsRefusedNamingBoth(t *testing.T) {
	for name, c := range map[string]struct {
		tag      string
		statuses map[string]string
		line     string
	}{
		"another branch":        {"v0.0.4", map[string]string{"main": "diverged", "release/v0.0": "diverged"}, "release/v0.0"},
		"another line's branch": {"v0.1.2", map[string]string{"main": "diverged", "release/v0.0": "behind", "release/v0.1": "diverged"}, "release/v0.1"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := branchGitHub(t, c.statuses)
			cosign := &fakeCosign{}
			s := update.Sigstore{GitHub: gh, Digests: &fakeDigests{}, Cosign: cosign.run}
			_, err := s.Artifact(release.PlatformArtifact, c.tag)
			if err == nil || !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), c.line) {
				t.Errorf("error %v, want one naming main and %s", err, c.line)
			}
			if len(cosign.runs) != 0 {
				t.Error("cosign ran")
			}
		})
	}
}

func TestAReleaseIsRefusedWhenGitHubCannotSayWhereItIs(t *testing.T) {
	for name, statuses := range map[string]map[string]string{
		"main":         {"main": "error", "release/v0.0": "behind"},
		"release/v0.0": {"main": "diverged", "release/v0.0": "error"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := branchGitHub(t, statuses)
			cosign := &fakeCosign{}
			s := update.Sigstore{GitHub: gh, Digests: &fakeDigests{}, Cosign: cosign.run}
			if _, err := s.Artifact(release.PlatformArtifact, "v0.0.4"); err == nil || !strings.Contains(err.Error(), "cannot ask GitHub") {
				t.Errorf("error %v, want one saying GitHub was not answered", err)
			}
			if len(cosign.runs) != 0 {
				t.Error("cosign ran")
			}
		})
	}
}

func TestAnArtifactCosignRefusesIsNotVerifiedAndTheErrorSaysWhatCosignSaid(t *testing.T) {
	cosign := &fakeCosign{said: "Error: no matching signatures"}
	s := update.Sigstore{GitHub: fakeGitHub(t, "behind", nil), Digests: &fakeDigests{}, Cosign: cosign.run}
	if _, err := s.Artifact(release.PlatformArtifact, "v0.0.3"); err == nil || !strings.Contains(err.Error(), "no matching signatures") {
		t.Errorf("error %v, want cosign's", err)
	}
}

// cliRelease serves v0.0.3's archive of the CLI for this machine, holding binary as bin/autark8s, and attestations
// bundles of it; it returns the GitHub that serves them and the archive's sha256.
func cliRelease(t *testing.T, binary string, bundles int) (update.GitHub, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range []*tar.Header{{Name: "bin/", Typeflag: tar.TypeDir, Mode: 0o755}, {Name: "bin/autark8s", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(binary))}} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tw.Write([]byte(binary)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return releaseAsset(t, fmt.Sprintf("autark8s-0.0.3-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH), buf.Bytes(), bundles)
}

// releaseAsset serves archive as v0.0.3's asset, and attestations bundles of it; it returns the GitHub that serves
// them and the archive's sha256.
func releaseAsset(t *testing.T, asset string, archive []byte, bundles int) (update.GitHub, string) {
	t.Helper()
	sum := fmt.Sprintf("%x", sha256.Sum256(archive))
	return fakeGitHub(t, "behind", map[string]http.HandlerFunc{
		"/a-h-i/autark8s/releases/download/v0.0.3/" + asset: func(w http.ResponseWriter, _ *http.Request) { w.Write(archive) },
		"/repos/a-h-i/autark8s/attestations/sha256:" + sum: func(w http.ResponseWriter, _ *http.Request) {
			if bundles == 0 {
				http.NotFound(w, nil)
				return
			}
			list := make([]string, bundles)
			for i := range list {
				list[i] = fmt.Sprintf(`{"bundle": {"n": %d}}`, i)
			}
			fmt.Fprintf(w, `{"attestations": [%s]}`, strings.Join(list, ","))
		},
	}), sum
}

// tempDir points the OS temporary folder at a new empty folder, and returns it.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	return dir
}

func TestAVerifiedCLIRunsFromATemporaryFolderThatIsGoneAfterTheRun(t *testing.T) {
	for name, exit := range map[string]error{"succeeds": nil, "fails": errors.New("exit status 3")} {
		gh, _ := cliRelease(t, "the CLI", 2)
		tmp := tempDir(t)
		cosign := &fakeCosign{said: "none of the attestations matched", refuse: 1}
		var bin string
		err := update.Sigstore{GitHub: gh, Cosign: cosign.run}.CLI("v0.0.3", func(path string) error {
			bin = path
			if !strings.HasPrefix(path, tmp+string(filepath.Separator)) {
				t.Errorf("%s: the CLI is at %s, not in the temporary folder %s", name, path, tmp)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "the CLI" {
				t.Errorf("%s: the CLI holds %q (%v)", name, got, err)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o100 == 0 {
				t.Errorf("%s: the CLI is not executable: %v", name, err)
			}
			return exit
		})
		if err != exit {
			t.Errorf("%s: error %v, want the run's %v", name, err, exit)
		}
		if bin == "" {
			t.Fatalf("%s: the CLI did not run", name)
		}
		if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
			t.Errorf("%s: the temporary folder holds %d entries after the run", name, len(entries))
		}
		if len(cosign.runs) != 2 {
			t.Fatalf("%s: cosign ran %d times, want once for each attestation up to one that verifies", name, len(cosign.runs))
		}
		args := cosign.runs[1]
		if args[0] != "verify-blob-attestation" || flag(args, "--type") != "https://slsa.dev/provenance/v1" ||
			flag(args, "--certificate-identity") != "https://github.com/a-h-i/autark8s/.github/workflows/release.yaml@refs/tags/v0.0.3" ||
			flag(args, "--certificate-github-workflow-sha") != tagCommit || !strings.HasSuffix(args[len(args)-1], ".tar.gz") {
			t.Errorf("%s: cosign %v does not verify the archive's provenance from the release workflow", name, args)
		}
	}
}

func TestACLIWithoutAnAttestationThatVerifiesDoesNotRun(t *testing.T) {
	for name, c := range map[string]struct {
		bundles int
		said    string
	}{
		"none":    {0, "no attestation"},
		"refused": {2, "no matching CertificateIdentity"},
	} {
		gh, _ := cliRelease(t, "a forged CLI", c.bundles)
		tmp := tempDir(t)
		cosign := &fakeCosign{said: "no matching CertificateIdentity"}
		err := update.Sigstore{GitHub: gh, Cosign: cosign.run}.CLI("v0.0.3", func(string) error {
			t.Errorf("%s: the CLI ran", name)
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), c.said) {
			t.Errorf("%s: error %v, want one saying %q", name, err, c.said)
		}
		if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
			t.Errorf("%s: the temporary folder holds %d entries", name, len(entries))
		}
	}
}

func TestTheToolsArchiveIsVerifiedByItsAttestation(t *testing.T) {
	gh, _ := releaseAsset(t, "autark8s-tools-0.0.3.tar.gz", []byte("the tools"), 1)
	cosign := &fakeCosign{}
	if err := (update.Sigstore{GitHub: gh, Cosign: cosign.run}).Tools("v0.0.3"); err != nil {
		t.Fatal(err)
	}
	if len(cosign.runs) != 1 {
		t.Fatalf("cosign ran %d times", len(cosign.runs))
	}
	args := cosign.runs[0]
	if args[0] != "verify-blob-attestation" || flag(args, "--type") != "https://slsa.dev/provenance/v1" ||
		flag(args, "--certificate-identity") != "https://github.com/a-h-i/autark8s/.github/workflows/release.yaml@refs/tags/v0.0.3" ||
		flag(args, "--certificate-github-workflow-sha") != tagCommit || !strings.HasSuffix(args[len(args)-1], "/autark8s-tools-0.0.3.tar.gz") {
		t.Errorf("cosign %v does not verify the tools' provenance from the release workflow", args)
	}
}

func TestAToolsArchiveWithoutAnAttestationThatVerifiesIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		bundles int
		said    string
	}{
		"none":    {0, "no attestation"},
		"refused": {2, "no matching CertificateIdentity"},
	} {
		gh, _ := releaseAsset(t, "autark8s-tools-0.0.3.tar.gz", []byte("forged tools"), c.bundles)
		cosign := &fakeCosign{said: "no matching CertificateIdentity"}
		err := update.Sigstore{GitHub: gh, Cosign: cosign.run}.Tools("v0.0.3")
		if err == nil || !strings.Contains(err.Error(), c.said) || !strings.Contains(err.Error(), "autark8s-tools-0.0.3.tar.gz") {
			t.Errorf("%s: error %v, want one naming the archive and saying %q", name, err, c.said)
		}
	}
}

// fakeMise puts on PATH a mise that prints its folder and arguments.
func fakeMise(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"$PWD: $*\"\n"
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCosignRunsTheVersionItWasGivenWhateverTheProjectPins(t *testing.T) {
	fakeMise(t)
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "mise.toml"), []byte("[tools]\ncosign = \"2.0.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := update.Cosign("3.1.6")(project, "verify", "ghcr.io/a-h-i/autark8s/kubernetes@sha256:abc")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := filepath.EvalSymlinks(project)
	if want := dir + ": exec cosign@3.1.6 -- cosign verify ghcr.io/a-h-i/autark8s/kubernetes@sha256:abc\n"; string(out) != want {
		t.Fatalf("mise ran as %q, want %q", out, want)
	}
}

func TestCosignWithNoVersionRunsTheOneTheProjectPins(t *testing.T) {
	fakeMise(t)
	project := t.TempDir()
	out, err := update.Cosign("")(project, "version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(out), ": exec -- cosign version\n") {
		t.Fatalf("mise ran as %q", out)
	}
}
