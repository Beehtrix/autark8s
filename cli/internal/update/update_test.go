// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

const (
	artifact = "oci://ghcr.io/a-h-i/autark8s/kubernetes"
	pinned   = "v0.0.2"
)

type fakeReleases []update.Release

func (f fakeReleases) List() ([]update.Release, error) { return f, nil }

// Branch puts every release on main.
func (f fakeReleases) Branch(string) (string, string, error) { return "main", tagCommit, nil }

// branched puts each release in on on that branch, and every other on main; it fails for those in fail.
type branched struct {
	fakeReleases
	on   map[string]string
	fail map[string]bool
}

func (b branched) Branch(tag string) (string, string, error) {
	if b.fail[tag] {
		return "", "", errors.New("cannot ask GitHub whether " + tag + " is on main")
	}
	if branch, ok := b.on[tag]; ok {
		return branch, tagCommit, nil
	}
	return "main", tagCommit, nil
}

func releases(tags ...string) fakeReleases {
	var out fakeReleases
	for _, tag := range tags {
		out = append(out, update.Release{Tag: tag, Prerelease: strings.Contains(tag, "-")})
	}
	return out
}

// fakeDigests answers a digest made from the artifact and tag, and records what it was asked.
type fakeDigests struct{ asked []string }

func (f *fakeDigests) Digest(artifact, tag string, _ bool) (string, error) {
	f.asked = append(f.asked, artifact+":"+tag)
	return digestOf(tag), nil
}

// fakeVerifier verifies every version but those in refuse (the Kubernetes artifact), refuseModules, refuseCLI and
// refuseTools, whose value is what cosign said; it answers digestOf and moduleDigestOf, and the CLI of a version at
// cliOf. It records the versions whose tools it checked.
type fakeVerifier struct {
	refuse, refuseModules, refuseCLI, refuseTools map[string]string
	tools                                         *[]string
}

func (f fakeVerifier) Tools(version string) error {
	if f.tools != nil {
		*f.tools = append(*f.tools, version)
	}
	if said, ok := f.refuseTools[version]; ok {
		return errors.New(said)
	}
	return nil
}

func (f fakeVerifier) CLI(version string, run func(string) error) error {
	if said, ok := f.refuseCLI[version]; ok {
		return errors.New(said)
	}
	return run(cliOf(version))
}

func cliOf(version string) string { return "/cache/" + version + "/autark8s" }

func (f fakeVerifier) Artifact(artifact, version string) (string, error) {
	refuse, digest := f.refuse, digestOf(version)
	if artifact == release.ModuleArtifact {
		refuse, digest = f.refuseModules, moduleDigestOf(version)
	}
	if said, ok := refuse[version]; ok {
		return "", errors.New(said)
	}
	return digest, nil
}

// mirrorDigests answers digestOf for every artifact but mirror, which answers what it is given.
type mirrorDigests struct {
	mirror, digest string
	err            error
}

func (m mirrorDigests) Digest(artifact, tag string, _ bool) (string, error) {
	if artifact == m.mirror {
		return m.digest, m.err
	}
	return digestOf(tag), nil
}

func digestOf(tag string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(tag))) }

// moduleDigestOf is the digest of the release's modules, which differs from its Kubernetes artifact's.
func moduleDigestOf(tag string) string { return digestOf("tofu:" + tag) }

// calls records the commands Run was asked for.
type calls struct{ list []string }

func (c *calls) run(_ string, name string, args ...string) error {
	c.list = append(c.list, strings.Join(append([]string{name}, args...), " "))
	return nil
}

func autark8s(t *testing.T, args ...string) {
	t.Helper()
	var out bytes.Buffer
	c := cmd.NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	if err := c.Execute(); err != nil {
		t.Fatalf("autark8s %v: %v\n%s", args, err, out.String())
	}
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newProject renders a project at v0.0.2 with a cluster each of the names, a git repository with
// everything committed. The first cluster's OCIRepository pins a digest; the modules are by tag, as v0.0.2 wrote them.
func newProject(t *testing.T, tools string, clusters ...string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, k := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+k+"_NAME", "Test")
		t.Setenv("GIT_"+k+"_EMAIL", "test@example.com")
	}
	root := t.TempDir()
	autark8s(t, "init", "--tools", tools, root)
	host := filepath.Join(root, "topology", "hosts", "host-1.yaml")
	if err := os.MkdirAll(filepath.Dir(host), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(host, []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"sops", "talosctl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	admin, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	autark8s(t, "--project", root, "admin", "add", "ada", "--age", admin.Recipient().String())
	modules := "oci://ghcr.io/a-h-i/autark8s/tofu?tag=" + pinned
	if strings.Contains(tools, "/") {
		modules = "../../../platform/tofu/modules"
	}
	for i, c := range clusters {
		k := []string{"--project", root, "cluster", "add", c, "--host", "host-1", "--api-hostname", "k8s." + c + ".example.com", "--modules", modules, "--artifact", artifact, "--tag", pinned}
		if i == 0 {
			k = append(k, "--digest", digestOf(pinned), "--state-s3-bucket", "state", "--state-s3-region", "region-1", "--state-s3-endpoint", "https://s3.example.com")
		}
		autark8s(t, k...)
		main := "tofu/clusters/" + c + "/main.tf"
		write(t, root, main, strings.ReplaceAll(read(t, root, main), "?digest="+moduleDigestOf(pinned), "?tag="+pinned))
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "init")
	return root
}

func read(t *testing.T, root, file string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func write(t *testing.T, root, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type outcome struct {
	out   string
	calls *calls
	asked *fakeDigests
}

func runUpdate(t *testing.T, root string, o update.Options) (outcome, error) {
	t.Helper()
	return runWith(t, root, o, update.Run)
}

// runWith runs one of the entry points, Run, Continue or Abort, with what runUpdate fills in; the CLI is the target's unless o.Build names one.
func runWith(t *testing.T, root string, o update.Options, entry func(update.Options) error) (outcome, error) {
	t.Helper()
	if o.Build == (buildinfo.Build{}) {
		o.Build = buildinfo.Parse(targetOf(o))
	}
	return runAs(t, root, o, entry)
}

// runAs is runWith with o.Build as it is: a dev build when it is unset.
func runAs(t *testing.T, root string, o update.Options, entry func(update.Options) error) (outcome, error) {
	t.Helper()
	var out bytes.Buffer
	c, d := &calls{}, &fakeDigests{}
	o.Root, o.Out, o.Run = root, &out, c.run
	if o.Digests == nil {
		o.Digests = d
	}
	if o.Verify == nil {
		o.Verify = fakeVerifier{}
	}
	if o.Handoff == nil {
		o.Handoff = func(string, []string, string, ...string) error {
			t.Error("the update was handed to another CLI")
			return nil
		}
	}
	if o.In == nil {
		o.In = strings.NewReader("")
	}
	if o.Snapshots == nil {
		o.Snapshots = update.Snapshots{}
	}
	err := entry(o)
	return outcome{out.String(), c, d}, err
}

// targetOf is the release an update with these options reaches: the CLI that is the target's.
func targetOf(o update.Options) string {
	if o.To != "" {
		return o.To
	}
	newest := ""
	listed, _ := o.Releases.List()
	for _, r := range listed {
		if !r.Prerelease && (newest == "" || slices.Compare(versionNums(r.Tag), versionNums(newest)) > 0) {
			newest = r.Tag
		}
	}
	return newest
}

func versionNums(tag string) []int {
	var out []int
	for _, p := range strings.Split(strings.TrimPrefix(tag, "v"), ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// bump is what a file holds once its pins name release instead of v0.0.2.
func bump(content, release string) string {
	content = strings.ReplaceAll(content, pinned, release)
	content = strings.ReplaceAll(content, "autark8s-host-"+strings.TrimPrefix(pinned, "v"), "autark8s-host-"+strings.TrimPrefix(release, "v"))
	return strings.ReplaceAll(content, digestOf(pinned), digestOf(release))
}

func TestUpdateLeavesOneCommitPerVersionEachChangingOnlyThePins(t *testing.T) {
	root := newProject(t, pinned, "a", "b")
	before := map[string]string{}
	pins := []string{
		"mise.toml", "ansible/requirements.yml",
		"tofu/clusters/a/main.tf", "tofu/clusters/b/main.tf",
		"kubernetes/a/a.autark8s.yaml", "kubernetes/b/b.autark8s.yaml",
	}
	for _, f := range pins {
		before[f] = read(t, root, f)
	}
	start := git(t, root, "rev-parse", "HEAD")

	res, err := runUpdate(t, root, update.Options{
		Releases: releases("v0.0.1", pinned, "v0.0.3", "v0.0.4-rc.1", "v0.0.4", "v0.1.0"), Apply: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := git(t, root, "rev-parse", "--abbrev-ref", "HEAD"); got != "deps/autark8s" {
		t.Errorf("on branch %q, want deps/autark8s", got)
	}
	log := git(t, root, "log", "--format=%s", start+"..HEAD")
	want := "chore(deps): update autark8s to v0.1.0\nchore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3"
	if log != want {
		t.Errorf("commits:\n%s\nwant:\n%s", log, want)
	}
	for _, v := range []string{"v0.0.3", "v0.0.4", "v0.1.0"} {
		sha := git(t, root, "log", "-1", "--format=%H", "--grep", v+"$", start+"..HEAD")
		files := strings.Fields(git(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", sha))
		if !slices.Equal(files, slices.Sorted(slices.Values(pins))) {
			t.Errorf("%s changed %v, want only the pins %v", v, files, pins)
		}
	}
	for _, f := range pins {
		if got, want := read(t, root, f), bump(before[f], "v0.1.0"); got != want {
			t.Errorf("%s:\n%s\nwant it as it was with only the pins moved:\n%s", f, got, want)
		}
	}
	if n := strings.Count(strings.Join(res.calls.list, "\n"), "mise lock"); n != 3 {
		t.Errorf("mise lock ran %d times, want once per version: %v", n, res.calls.list)
	}
	if got := res.calls.list[len(res.calls.list)-2:]; !slices.Equal(got, []string{"mise install", "mise run ansible-deps"}) {
		t.Errorf("the last commands were %v", got)
	}
	for _, v := range []string{"v0.0.3", "v0.0.4", "v0.1.0"} {
		if !strings.Contains(res.out, "https://github.com/a-h-i/autark8s/releases/tag/"+v) {
			t.Errorf("no release notes link for %s in %q", v, res.out)
		}
	}
	if strings.Contains(res.out, "rc.1") {
		t.Errorf("a release candidate was taken: %q", res.out)
	}
}

func TestASecondRunMakesTheNextFreeBranch(t *testing.T) {
	root := newProject(t, pinned, "a")
	base := git(t, root, "rev-parse", "--abbrev-ref", "HEAD")
	for _, want := range []string{"deps/autark8s", "deps/autark8s-1", "deps/autark8s-2"} {
		if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true}); err != nil {
			t.Fatal(err)
		}
		if got := git(t, root, "rev-parse", "--abbrev-ref", "HEAD"); got != want {
			t.Fatalf("on branch %q, want %q", got, want)
		}
		git(t, root, "checkout", "-q", base)
	}
}

func TestAReleaseCandidateIsTakenOnlyAsTheTarget(t *testing.T) {
	root := newProject(t, pinned, "a")
	list := releases(pinned, "v0.0.3", "v0.1.0-rc.1", "v0.1.0-rc.2")
	if _, err := runUpdate(t, root, update.Options{Releases: list, To: "v0.1.0-rc.2", Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-2"); got != "chore(deps): update autark8s to v0.1.0-rc.2\nchore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
	if got := read(t, root, "mise.toml"); !strings.Contains(got, `version = "v0.1.0-rc.2"`) {
		t.Errorf("mise.toml does not pin the candidate:\n%s", got)
	}
}

func TestWithoutTargetTheNewestFullReleaseIsTheTarget(t *testing.T) {
	root := newProject(t, pinned, "a")
	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.1.0-rc.1"), Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, root, "mise.toml"), `version = "v0.0.3"`) {
		t.Errorf("not moved to v0.0.3: %s", res.out)
	}
}

func TestAReleaseGitHubNoLongerListsStopsTheUpdateBeforeAnyChange(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	snapshots := update.Snapshots{"v0.0.4": update.Pseudo()}
	_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: snapshots, Apply: true})
	if err == nil || !strings.Contains(err.Error(), "v0.0.4 is not listed on GitHub any more; it falls between v0.0.3 and v0.1.0") {
		t.Fatalf("error: %v", err)
	}
	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "branch", "--list", "deps/*") != "" {
		t.Error("the update changed the repository")
	}
}

func TestPinsNamingDifferentReleasesAreRefusedAndEachIsListed(t *testing.T) {
	root := newProject(t, pinned, "a", "b")
	f := "kubernetes/b/b.autark8s.yaml"
	write(t, root, f, strings.Replace(read(t, root, f), "tag: "+pinned, "tag: v0.0.3", 1))
	git(t, root, "commit", "-qam", "b is ahead")
	_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.1.0"), Apply: true})
	if err == nil {
		t.Fatal("update went on")
	}
	for _, want := range []string{"kubernetes/b/b.autark8s.yaml: OCIRepository spec.ref.tag: v0.0.3", "kubernetes/a/a.autark8s.yaml: OCIRepository spec.ref.tag: v0.0.2", "mise.toml: include: v0.0.2"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not list %q", err, want)
		}
	}
	if git(t, root, "branch", "--list", "deps/*") != "" {
		t.Error("a branch was made")
	}
}

func TestAProjectThatPinsAFolderIsRefused(t *testing.T) {
	root := newProject(t, "../platform/autark8s-tools", "a")
	_, err := runUpdate(t, root, update.Options{Releases: releases("v0.0.3"), Apply: true})
	if err == nil || !strings.Contains(err.Error(), "pins a folder") || !strings.Contains(err.Error(), "tofu/clusters/a/main.tf") {
		t.Errorf("error: %v", err)
	}
}

func TestUncommittedChangesToTrackedFilesAreRefusedButUntrackedFilesAreNot(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "notes.txt", "untracked")
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true}); err != nil {
		t.Fatalf("an untracked file stopped the update: %v", err)
	}
	git(t, root, "checkout", "-q", "-")
	write(t, root, "autark8s.yaml", read(t, root, "autark8s.yaml")+"# edit\n")
	_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true})
	if err == nil || !strings.Contains(err.Error(), "autark8s.yaml") {
		t.Errorf("error: %v", err)
	}
}

func TestUpdateKeepsWhatElseTheClusterFileHoldsAndTheMirrorItNames(t *testing.T) {
	root := newProject(t, pinned, "a")
	autark8s(t, "--project", root, "add", "component", "a", "infra:image-automation")
	f := "kubernetes/a/a.autark8s.yaml"
	mirror := "oci://registry.example.com/mirror/kubernetes"
	write(t, root, f, strings.Replace(read(t, root, f), artifact, mirror, 1))
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "mirror and component")
	before := read(t, root, f)
	if !strings.Contains(before, "image-automation") {
		t.Fatalf("the component is not in the file:\n%s", before)
	}

	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, f), bump(before, "v0.0.3"); got != want {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
	if !slices.Contains(res.asked.asked, mirror+":v0.0.3") {
		t.Errorf("the digest was not read from the mirror: %v", res.asked.asked)
	}
}

func TestAFormattedMiseTomlKeepsItsCommentsAndLayout(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "mise.toml", `# my tools
# The tools the autark8s scripts run, as release v0.0.2 pins them.
include = [
	"git::https://github.com/a-h-i/autark8s.git//autark8s-tools/mise.toml?ref=v0.0.2", # the scripts
]

[tool_alias]
autark8s = "github:a-h-i/autark8s"
autark8s-tools = "github:a-h-i/autark8s"

[tools.autark8s]
version = 'v0.0.2'
matching_regex = "^autark8s-[0-9]"

[tools]
autark8s-tools = { version = "v0.0.2", matching_regex = "^autark8s-tools-" }
prettier = "3.10.2"
`)
	git(t, root, "commit", "-qam", "format")
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, "mise.toml"), strings.ReplaceAll(`# my tools
# The tools the autark8s scripts run, as release v0.0.2 pins them.
include = [
	"git::https://github.com/a-h-i/autark8s.git//autark8s-tools/mise.toml?ref=v0.0.2", # the scripts
]

[tool_alias]
autark8s = "github:a-h-i/autark8s"
autark8s-tools = "github:a-h-i/autark8s"

[tools.autark8s]
version = 'v0.0.2'
matching_regex = "^autark8s-[0-9]"

[tools]
autark8s-tools = { version = "v0.0.2", matching_regex = "^autark8s-tools-" }
prettier = "3.10.2"
`, "v0.0.2", "v0.0.3"); got != want {
		t.Errorf("mise.toml:\n%s\nwant:\n%s", got, want)
	}
}

// stepWrites is a step that writes a file.
type stepWrites struct{ file string }

func (s stepWrites) Apply(env update.Env) ([]string, error) {
	return []string{s.file}, os.WriteFile(filepath.Join(env.Root, s.file), []byte(env.Version), 0o644)
}

func TestAVersionWithItsOwnSnapshotRunsItsStepsInOneCommit(t *testing.T) {
	root := newProject(t, pinned, "a")
	snapshots := update.Snapshots{"v0.0.3": {Steps: []update.Step{stepWrites{"added.txt"}}}}
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: snapshots, Apply: true}); err != nil {
		t.Fatal(err)
	}
	files := git(t, root, "log", "--name-only", "--format=%s", "-3")
	if !strings.Contains(files, "chore(deps): update autark8s to v0.0.3\n\nadded.txt\nansible/requirements.yml") {
		t.Errorf("v0.0.3's commit does not hold the step's file with the pins:\n%s", files)
	}
	if strings.Count(files, "added.txt") != 1 {
		t.Errorf("v0.0.4, which has the pseudo snapshot, changed it too:\n%s", files)
	}
}

func TestTheDependenciesAreInstalledOnlyWhenTheAnswerIsYes(t *testing.T) {
	for answer, installs := range map[string]bool{"y\n": true, "n\n": false, "": false} {
		root := newProject(t, pinned, "a")
		res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), In: strings.NewReader(answer), Terminal: true})
		if err != nil {
			t.Fatal(err)
		}
		ran := slices.Contains(res.calls.list, "mise install") && slices.Contains(res.calls.list, "mise run ansible-deps")
		if ran != installs {
			t.Errorf("answer %q: installed %v, want %v (%v)", answer, ran, installs, res.calls.list)
		}
		printed := strings.Contains(res.out, "  mise install\n") && strings.Contains(res.out, "  mise run ansible-deps\n")
		if printed == installs {
			t.Errorf("answer %q: both commands printed = %v, want %v:\n%s", answer, printed, !installs, res.out)
		}
	}
}

func TestWithoutATerminalTheInstallIsNeverAskedAndItsCommandsArePrinted(t *testing.T) {
	root := newProject(t, pinned, "a")
	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), In: strings.NewReader("y\n")})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.calls.list, "mise install") || slices.Contains(res.calls.list, "mise run ansible-deps") {
		t.Errorf("installed without a terminal or --apply: %v", res.calls.list)
	}
	if strings.Contains(res.out, "[y/N]") || !strings.Contains(res.out, "  mise install\n") || !strings.Contains(res.out, "  mise run ansible-deps\n") {
		t.Errorf("output:\n%s", res.out)
	}
}

func comments(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return out
}

func TestTheReleaseInMiseTomlsHeaderCommentMovesAndNoOtherCommentChanges(t *testing.T) {
	root := newProject(t, pinned, "a")
	before := comments(read(t, root, "mise.toml"))
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true}); err != nil {
		t.Fatal(err)
	}
	after := comments(read(t, root, "mise.toml"))
	if len(before) != len(after) {
		t.Fatalf("comments before %d, after %d", len(before), len(after))
	}
	moved := 0
	for i := range before {
		if before[i] == after[i] {
			continue
		}
		moved++
		if want := "# The tools the autark8s scripts run, as release v0.0.3 pins them. A pin in [tools] below wins."; after[i] != want {
			t.Errorf("the comment became %q, want %q", after[i], want)
		}
	}
	if moved != 1 {
		t.Errorf("%d comments changed, want 1", moved)
	}
}

func TestAnInsecureClusterHasItsDigestReadOverPlainHTTP(t *testing.T) {
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/v2/mirror/kubernetes/manifests/v0.0.3" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", digestOf("v0.0.3"))
	}))
	defer registry.Close()
	local := "oci://" + strings.TrimPrefix(registry.URL, "http://") + "/mirror/kubernetes"

	root := newProject(t, pinned, "a")
	f := "kubernetes/a/a.autark8s.yaml"
	write(t, root, f, strings.Replace(read(t, root, f), "  url: "+artifact+"\n", "  url: "+local+"\n  insecure: true\n", 1))
	git(t, root, "commit", "-qam", "a local registry")
	before := read(t, root, f)
	if !strings.Contains(before, "insecure: true") || !strings.Contains(before, local) {
		t.Fatalf("the fixture is not insecure:\n%s", before)
	}

	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Digests: update.Registry{}, Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, f), bump(before, "v0.0.3"); got != want {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
}

func TestAnUpdateEndsAtTheFirstVersionThatMustBeDeployedOnItsOwn(t *testing.T) {
	root := newProject(t, pinned, "a")
	base := git(t, root, "rev-parse", "--abbrev-ref", "HEAD")
	list := releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5", "v0.1.0")
	snapshots := update.Snapshots{
		"v0.0.4": {DeployAlone: true},
		"v0.0.5": {DeployAlone: true},
	}
	res, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: snapshots, In: strings.NewReader("n\n")})
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-3"); got != "chore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3\ninit" {
		t.Errorf("commits:\n%s", got)
	}
	if !strings.Contains(read(t, root, "mise.toml"), `version = "v0.0.4"`) {
		t.Error("the pins are not on v0.0.4")
	}
	for _, want := range []string{"v0.0.4 must be deployed on its own", "short of v0.1.0", "merge deps/autark8s", "run update again"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("the output does not say %q:\n%s", want, res.out)
		}
	}
	if !strings.Contains(res.out, "  mise install\n") || !strings.Contains(res.out, "releases/tag/v0.0.3") || !strings.Contains(res.out, "releases/tag/v0.0.4") || strings.Contains(res.out, "releases/tag/v0.0.5") {
		t.Errorf("the end of the run is not the usual one, for the versions taken:\n%s", res.out)
	}

	// The branch is merged: the next run starts from v0.0.4 and stops at the next marked version.
	git(t, root, "checkout", "-q", base)
	git(t, root, "merge", "-q", "--ff-only", "deps/autark8s")
	if _, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: snapshots, Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-1"); got != "chore(deps): update autark8s to v0.0.5" {
		t.Errorf("the second run ended with %q", got)
	}
	git(t, root, "checkout", "-q", base)
	git(t, root, "merge", "-q", "--ff-only", "deps/autark8s-1")
	if _, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: snapshots, Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-1"); got != "chore(deps): update autark8s to v0.1.0" {
		t.Errorf("the third run ended with %q", got)
	}
}

func TestAMarkedVersionThatIsTheTargetEndsTheUpdateAsAnyOther(t *testing.T) {
	root := newProject(t, pinned, "a")
	snapshots := update.Snapshots{"v0.0.4": {DeployAlone: true}}
	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: snapshots, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.out, "deployed on its own") {
		t.Errorf("the target said it must be deployed on its own:\n%s", res.out)
	}
	if got := git(t, root, "log", "--format=%s", "-2"); got != "chore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestTheUpdateToV004RenamesLockMemoryInEveryHostFileAndKeepsItsValueAndComments(t *testing.T) {
	root := newProject(t, pinned, "a")
	locked := "# the first host\nname: host-1\nreserve_mib: 8192\nlock_memory: true # was locked\nstorage:\n  volume_groups:\n    vms: { on: a }\n"
	write(t, root, "topology/hosts/host-1.yaml", locked)
	write(t, root, "topology/hosts/host-2.yaml", "name: host-2\nlock_memory: false\n")
	write(t, root, "topology/hosts/host-3.yaml", "name: host-3\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "hosts")
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Apply: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, "topology/hosts/host-1.yaml"), strings.Replace(locked, "lock_memory", "preallocate_memory", 1); got != want {
		t.Errorf("host-1.yaml:\n%s\nwant:\n%s", got, want)
	}
	if got := read(t, root, "topology/hosts/host-2.yaml"); got != "name: host-2\npreallocate_memory: false\n" {
		t.Errorf("host-2.yaml, which did not lock, must not preallocate:\n%s", got)
	}
	files := git(t, root, "log", "--name-only", "--format=%s", "-1")
	if !strings.Contains(files, "update autark8s to v0.1.0") || !strings.Contains(files, "topology/hosts/host-1.yaml") ||
		!strings.Contains(files, "topology/hosts/host-2.yaml") || strings.Contains(files, "host-3.yaml") {
		t.Errorf("v0.1.0's commit must hold the two renamed host files and not the third:\n%s", files)
	}
}

func TestAHostFileWithBothSettingsStopsTheUpdate(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "topology/hosts/host-1.yaml", "name: host-1\nlock_memory: true\npreallocate_memory: false\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "hosts")
	_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Apply: true})
	if err == nil || !strings.Contains(err.Error(), "topology/hosts/host-1.yaml has both lock_memory and preallocate_memory") {
		t.Errorf("want a refusal naming the file and both settings, got %v", err)
	}
}

// handoff records what the CLI hands to mise and answers with exit.
type handoff struct {
	dir  string
	env  []string
	cmd  string
	args []string
	exit error
}

func (h *handoff) run(dir string, env []string, name string, args ...string) error {
	h.dir, h.env, h.cmd, h.args = dir, env, name, args
	return h.exit
}

func TestACLIThatIsNotTheTargetsRunsTheTargetsFromTheProjectAndReturnsItsExit(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	h := &handoff{exit: errors.New("exit status 3")}
	_, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.1.0"), To: "v0.1.0", Apply: true, Build: buildinfo.Parse("0.0.2"), Handoff: h.run,
	})
	if err != h.exit {
		t.Errorf("error %v, want the target's exit %v", err, h.exit)
	}
	if h.cmd != cliOf("v0.1.0") || strings.Join(h.args, " ") != "update --to v0.1.0 --apply" {
		t.Errorf("ran %s %v", h.cmd, h.args)
	}
	if h.dir != root {
		t.Errorf("ran in %s, want the project %s", h.dir, root)
	}
	if !slices.Contains(h.env, update.TargetRunEnv+"=v0.0.2") {
		t.Errorf("the run is not marked as the target's: %v", h.env)
	}
	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "branch", "--list", "deps/*") != "" {
		t.Error("the older CLI changed the repository")
	}
}

func TestTheHandedOffRunIsAlwaysGivenTheTargetAndYesOnlyWhenAsked(t *testing.T) {
	root := newProject(t, pinned, "a")
	h := &handoff{}
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Build: buildinfo.Parse("0.0.2"), Handoff: h.run}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.args, " "); got != "update --to v0.0.3" {
		t.Errorf("ran %s %s", h.cmd, got)
	}
}

func TestAMarkedRunThatIsNotTheTargetsFailsInsteadOfStartingAnother(t *testing.T) {
	for stamp, running := range map[string]string{"0.0.2": "this is v0.0.2", "dev": "this is dev"} {
		root := newProject(t, pinned, "a")
		start := git(t, root, "rev-parse", "HEAD")
		h := &handoff{}
		_, err := runAs(t, root, update.Options{
			Releases: releases(pinned, "v0.1.0"), Build: buildinfo.Parse(stamp), StartedBy: "v0.0.1", Handoff: h.run,
		}, update.Run)
		if err == nil || !strings.Contains(err.Error(), "the CLI of v0.1.0") || !strings.Contains(err.Error(), running) {
			t.Errorf("%s: error %v, want one naming both versions", stamp, err)
		}
		if h.cmd != "" || git(t, root, "rev-parse", "HEAD") != start {
			t.Errorf("%s: the run went on", stamp)
		}
	}
}

func TestARunStartedWithTheMarkerSetIsTheTargetsAndStartsNoOther(t *testing.T) {
	root := newProject(t, pinned, "a")
	t.Setenv(update.TargetRunEnv, pinned)
	h := &handoff{}
	o := update.Defaults(root, buildinfo.Parse("0.0.3"), nil, nil)
	o.Releases, o.Handoff = releases(pinned, "v0.1.0"), h.run
	_, err := runAs(t, root, o, update.Run)
	if err == nil || !strings.Contains(err.Error(), "started as the CLI of v0.1.0, but this is v0.0.3") || h.cmd != "" {
		t.Errorf("error %v, ran %q", err, h.cmd)
	}
}

func TestTheTargetsCLIRunsTheUpdateItselfEvenWhenMarked(t *testing.T) {
	root := newProject(t, pinned, "a")
	h := &handoff{}
	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Build: buildinfo.Parse("0.0.3"), StartedBy: pinned, Apply: true, Handoff: h.run,
	}); err != nil {
		t.Fatal(err)
	}
	if h.cmd != "" {
		t.Error("the target's CLI started another")
	}
	if git(t, root, "log", "-1", "--format=%s") != "chore(deps): update autark8s to v0.0.3" {
		t.Error("the update was not made")
	}
}

func TestACLIStampedWithoutTheVMatchesATargetWithIt(t *testing.T) {
	for _, startedBy := range []string{"", pinned} {
		root := newProject(t, pinned, "a")
		h := &handoff{}
		if _, err := runUpdate(t, root, update.Options{
			Releases: releases(pinned, "v0.0.4"), Build: buildinfo.Parse("0.0.4"), StartedBy: startedBy, Apply: true, Handoff: h.run,
		}); err != nil {
			t.Fatalf("started by %q: %v", startedBy, err)
		}
		if h.cmd != "" || git(t, root, "log", "-1", "--format=%s") != "chore(deps): update autark8s to v0.0.4" {
			t.Errorf("started by %q: the update was not made by this CLI", startedBy)
		}
	}
}

// withoutGitleaks makes the project what v0.0.2 rendered: no .gitleaks.toml.
func withoutGitleaks(t *testing.T, root string) {
	t.Helper()
	git(t, root, "rm", "-q", ".gitleaks.toml")
	git(t, root, "commit", "-q", "-m", "remove .gitleaks.toml")
}

func TestAProjectWithoutGitleaksGetsItInV003sCommitAndTheCheckPasses(t *testing.T) {
	root := newProject(t, pinned, "a")
	withoutGitleaks(t, root)
	start := git(t, root, "rev-parse", "HEAD")

	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Snapshots: update.Registered(), Apply: true,
	}); err != nil {
		t.Fatal(err)
	}

	files := strings.Fields(git(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
	if !slices.Contains(files, ".gitleaks.toml") || git(t, root, "rev-list", "--count", start+"..HEAD") != "1" {
		t.Errorf("v0.0.3's one commit changed %v", files)
	}
	if !strings.Contains(read(t, root, ".gitleaks.toml"), "useDefault = true") {
		t.Errorf(".gitleaks.toml:\n%s", read(t, root, ".gitleaks.toml"))
	}
	gitleaks, err := exec.LookPath("gitleaks")
	if err != nil {
		t.Skip("gitleaks is not installed")
	}
	check := exec.Command(gitleaks, "dir", ".", "--config", ".gitleaks.toml", "--no-banner", "--log-level", "error")
	check.Dir = root
	if out, err := check.CombinedOutput(); err != nil {
		t.Errorf("gitleaks: %v\n%s", err, out)
	}
}

func TestAProjectThatHasGitleaksKeepsItAsItIs(t *testing.T) {
	root := newProject(t, pinned, "a")
	own := "title = \"mine\"\n"
	if err := os.WriteFile(filepath.Join(root, ".gitleaks.toml"), []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, root, "commit", "-q", "-am", "own gitleaks config")

	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Snapshots: update.Registered(), Apply: true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, ".gitleaks.toml"); got != own {
		t.Errorf(".gitleaks.toml changed:\n%s", got)
	}
}

var verifyLines = regexp.MustCompile(`(?m)^  # Flux takes the release only.*\n  verify:\n(?:    .*\n)+`)

// beforeTheSignatureCheck makes the cluster's file what a release without the check wrote.
func beforeTheSignatureCheck(t *testing.T, root, cluster string) (with, without string) {
	t.Helper()
	f := "kubernetes/" + cluster + "/" + cluster + ".autark8s.yaml"
	with = read(t, root, f)
	without = verifyLines.ReplaceAllString(with, "")
	if without == with {
		t.Fatalf("%s has no verify block:\n%s", f, with)
	}
	write(t, root, f, without)
	return with, without
}

func TestTheSignatureCheckIsWrittenInV004sCommitWhereItIsMissing(t *testing.T) {
	root := newProject(t, pinned, "a", "b", "mirrored", "checked")
	autark8s(t, "--project", root, "add", "component", "a", "infra:image-automation")
	file := func(c string) string { return "kubernetes/" + c + "/" + c + ".autark8s.yaml" }
	wantA, _ := beforeTheSignatureCheck(t, root, "a")
	wantB, _ := beforeTheSignatureCheck(t, root, "b")
	_, mirrored := beforeTheSignatureCheck(t, root, "mirrored")
	mirror := "oci://registry.example.com/mirror/kubernetes"
	mirrored = strings.Replace(mirrored, artifact, mirror, 1)
	write(t, root, file("mirrored"), mirrored)
	checked := strings.Replace(read(t, root, file("checked")), "provider: cosign", "provider: cosign # kept", 1)
	write(t, root, file("checked"), checked)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "clusters made before the check")
	if !strings.Contains(wantA, "image-automation") {
		t.Fatalf("the component is not in the file:\n%s", wantA)
	}

	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Apply: true,
	}); err != nil {
		t.Fatal(err)
	}

	if got := git(t, root, "log", "-1", "--format=%s"); got != "chore(deps): update autark8s to v0.1.0" {
		t.Errorf("commit %q", got)
	}
	changed := strings.Fields(git(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
	for _, c := range []string{"a", "b"} {
		if !slices.Contains(changed, file(c)) {
			t.Errorf("v0.1.0's commit does not change %s: %v", file(c), changed)
		}
	}
	// What init and add write for the cluster, apart from the pins.
	for c, want := range map[string]string{"a": wantA, "b": wantB} {
		if got := read(t, root, file(c)); got != bump(want, "v0.1.0") {
			t.Errorf("%s:\n%s\nwant:\n%s", c, got, bump(want, "v0.1.0"))
		}
	}
	if got := read(t, root, file("mirrored")); got != bump(mirrored, "v0.1.0") {
		t.Errorf("the mirror's file:\n%s", got)
	}
	if got := read(t, root, file("checked")); got != bump(checked, "v0.1.0") {
		t.Errorf("the cluster that had a check:\n%s", got)
	}
}

// unchanged fails unless the project is still at start, on its branch, with no deps/ branch and no file changed.
func unchanged(t *testing.T, root, start string) {
	t.Helper()
	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "branch", "--list", "deps/*") != "" || git(t, root, "status", "--porcelain") != "" {
		t.Errorf("the project changed:\n%s\n%s", git(t, root, "branch", "-a"), git(t, root, "status", "--porcelain"))
	}
}

func TestAnArtifactWhoseSignatureFailsStopsTheUpdateBeforeAnyChange(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	_, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.0.4"), Apply: true,
		Verify: fakeVerifier{refuse: map[string]string{"v0.0.4": "no matching signatures"}},
	})
	if err == nil || !strings.Contains(err.Error(), "v0.0.4") || !strings.Contains(err.Error(), "no matching signatures") {
		t.Errorf("error %v, want one naming v0.0.4 and what cosign said", err)
	}
	unchanged(t, root, start)
}

// onMirror moves the project's first cluster, which pins a digest, to mirror, and commits it.
func onMirror(t *testing.T, root, mirror string) {
	t.Helper()
	f := "kubernetes/a/a.autark8s.yaml"
	write(t, root, f, strings.Replace(read(t, root, f), artifact, mirror, 1))
	git(t, root, "commit", "-qam", "a mirror")
}

func TestAMirrorWhoseDigestDiffersOrCannotBeReadStopsTheUpdateBeforeAnyChange(t *testing.T) {
	mirror := "oci://registry.example.com/mirror/kubernetes"
	for name, d := range map[string]mirrorDigests{
		"differs":    {mirror: mirror, digest: digestOf("another")},
		"unreadable": {mirror: mirror, err: errors.New("connection refused")},
	} {
		root := newProject(t, pinned, "a", "b")
		onMirror(t, root, mirror)
		start := git(t, root, "rev-parse", "HEAD")
		_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Digests: d, Apply: true})
		if err == nil || !strings.Contains(err.Error(), "v0.0.3") || !strings.Contains(err.Error(), "kubernetes/a/a.autark8s.yaml") {
			t.Errorf("%s: error %v, want one naming v0.0.3 and the cluster's file", name, err)
		}
		unchanged(t, root, start)
	}
}

func TestAMirrorWhoseDigestMatchesIsWrittenAndWarnedAboutAtTheStartAndTheEnd(t *testing.T) {
	mirror := "oci://registry.example.com/mirror/kubernetes"
	root := newProject(t, pinned, "a", "b")
	onMirror(t, root, mirror)
	f := "kubernetes/a/a.autark8s.yaml"
	before := read(t, root, f)

	res, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Digests: mirrorDigests{mirror: mirror, digest: digestOf("v0.0.3")}, Apply: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, f), bump(before, "v0.0.3"); got != want {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
	warning := "warning: cluster a takes the platform from " + mirror
	first, last := strings.Index(res.out, warning), strings.LastIndex(res.out, warning)
	if first < 0 || first > strings.Index(res.out, "updating ") || last < strings.Index(res.out, "release notes:") {
		t.Errorf("want the warning before the update and after the notes:\n%s", res.out)
	}
	if strings.Contains(res.out, "cluster b ") {
		t.Errorf("a cluster on ghcr.io was warned about:\n%s", res.out)
	}
}

func TestATargetCLIWhoseAttestationFailsIsNotRun(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	h := &handoff{}
	_, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Build: buildinfo.Parse("0.0.2"), Apply: true, Handoff: h.run,
		Verify: fakeVerifier{refuseCLI: map[string]string{"v0.0.3": "GitHub holds no attestation of it"}},
	})
	if err == nil || !strings.Contains(err.Error(), "v0.0.3") || !strings.Contains(err.Error(), "no attestation") {
		t.Errorf("error %v, want one naming v0.0.3 and what failed", err)
	}
	if h.cmd != "" {
		t.Errorf("ran %s", h.cmd)
	}
	unchanged(t, root, start)
}

// onMirrorWithoutDigest moves the project's second cluster, which pins no digest, to mirror, and commits it.
func onMirrorWithoutDigest(t *testing.T, root, mirror string) string {
	t.Helper()
	f := "kubernetes/b/b.autark8s.yaml"
	before := read(t, root, f)
	if strings.Contains(before, "digest:") {
		t.Fatalf("the fixture pins a digest:\n%s", before)
	}
	write(t, root, f, strings.Replace(before, artifact, mirror, 1))
	git(t, root, "commit", "-qam", "a mirror without a digest")
	return f
}

func TestAMirrorWithoutADigestWhoseTagNamesAnotherDigestStopsTheUpdateBeforeAnyChange(t *testing.T) {
	mirror := "oci://registry.example.com/mirror/kubernetes"
	for name, d := range map[string]mirrorDigests{
		"differs":    {mirror: mirror, digest: digestOf("another")},
		"unreadable": {mirror: mirror, err: errors.New("connection refused")},
	} {
		root := newProject(t, pinned, "a", "b")
		f := onMirrorWithoutDigest(t, root, mirror)
		start := git(t, root, "rev-parse", "HEAD")
		_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Digests: d, Apply: true})
		if err == nil || !strings.Contains(err.Error(), "v0.0.3") || !strings.Contains(err.Error(), f) {
			t.Errorf("%s: error %v, want one naming v0.0.3 and the cluster's file", name, err)
		}
		unchanged(t, root, start)
	}
}

func TestAMirrorWithoutADigestWhoseTagMatchesIsWarnedAboutAndGetsNoDigest(t *testing.T) {
	mirror := "oci://registry.example.com/mirror/kubernetes"
	root := newProject(t, pinned, "a", "b")
	f := onMirrorWithoutDigest(t, root, mirror)
	before := read(t, root, f)

	res, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Digests: mirrorDigests{mirror: mirror, digest: digestOf("v0.0.3")}, Apply: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, f), bump(before, "v0.0.3"); got != want || strings.Contains(got, "digest:") {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(res.out, "warning: cluster b takes the platform from "+mirror) {
		t.Errorf("no warning about cluster b:\n%s", res.out)
	}
}

// releaseAgeLines is what init writes into mise.toml's [settings] to exempt the release's tools from mise's minimum release age.
const releaseAgeLines = "# A new release of autark8s installs without mise's minimum release age; `autark8s update` verifies its attestation itself.\n" +
	"minimum_release_age_excludes = [\"autark8s\", \"autark8s-tools\"]\n"

func TestAProjectMadeBeforeTheReleaseAgeExcludesGetsThemInV004sCommitAsInitWritesThem(t *testing.T) {
	root := newProject(t, pinned, "a")
	want := read(t, root, "mise.toml")
	if !strings.Contains(want, releaseAgeLines) {
		t.Fatalf("init does not write the excludes:\n%s", want)
	}
	write(t, root, "mise.toml", strings.Replace(want, releaseAgeLines, "", 1))
	git(t, root, "commit", "-qam", "mise.toml as v0.0.2 wrote it")

	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Apply: true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "mise.toml"); got != bump(want, "v0.1.0") {
		t.Errorf("mise.toml:\n%s\nwant:\n%s", got, bump(want, "v0.1.0"))
	}
	changed := strings.Fields(git(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
	if !slices.Contains(changed, "mise.toml") {
		t.Errorf("v0.1.0's commit does not change mise.toml: %v", changed)
	}
}

func TestAProjectThatListsTheReleaseAgeExcludesKeepsThemAsTheyAre(t *testing.T) {
	root := newProject(t, pinned, "a")
	mine := "minimum_release_age_excludes = [\"autark8s\", \"jq\"] # mine\n"
	write(t, root, "mise.toml", strings.Replace(read(t, root, "mise.toml"), releaseAgeLines, mine, 1))
	git(t, root, "commit", "-qam", "my own excludes")
	before := read(t, root, "mise.toml")

	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Apply: true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "mise.toml"); got != bump(before, "v0.1.0") {
		t.Errorf("mise.toml:\n%s\nwant:\n%s", got, bump(before, "v0.1.0"))
	}
}

func TestAToolsArchiveWhoseAttestationFailsStopsTheUpdateBeforeAnyChange(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	_, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Apply: true,
		Verify: fakeVerifier{refuseTools: map[string]string{"v0.0.3": "no matching CertificateIdentity"}},
	})
	if err == nil || !strings.Contains(err.Error(), "v0.0.3") || !strings.Contains(err.Error(), "no matching CertificateIdentity") {
		t.Errorf("error %v, want one naming v0.0.3 and what cosign said", err)
	}
	unchanged(t, root, start)
}

func TestTheToolsVerifiedAreThoseOfTheVersionTheUpdateEndsOn(t *testing.T) {
	root := newProject(t, pinned, "a")
	var checked []string
	if _, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.0.4"), Apply: true,
		Snapshots: update.Snapshots{"v0.0.3": {DeployAlone: true}},
		Verify:    fakeVerifier{tools: &checked},
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(checked, []string{"v0.0.3"}) {
		t.Errorf("checked the tools of %v, want v0.0.3's, where the update ends", checked)
	}
}

func TestAPatchOnItsLinesBranchIsTheTargetWhenNamed(t *testing.T) {
	root := newProject(t, pinned, "a")
	list := branched{fakeReleases: releases(pinned, "v0.1.0", "v0.1.1", "v0.2.0"), on: map[string]string{"v0.1.1": "release/v0.1"}}

	res, err := runUpdate(t, root, update.Options{Releases: list, To: "v0.1.1", Apply: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := git(t, root, "log", "--format=%s", "-3"); got != "chore(deps): update autark8s to v0.1.1\nchore(deps): update autark8s to v0.1.0\ninit" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestAnUpdateStopsBeforeAnyChangeWhenGitHubCannotSayWhereARelease(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	list := branched{fakeReleases: releases(pinned, "v0.0.3", "v0.1.0"), fail: map[string]bool{"v0.0.3": true}}

	if _, err := runUpdate(t, root, update.Options{Releases: list, Apply: true}); err == nil || !strings.Contains(err.Error(), "v0.0.3") {
		t.Errorf("error %v, want one naming v0.0.3", err)
	}
	if got := git(t, root, "rev-parse", "HEAD"); got != start {
		t.Error("the update committed")
	}
	if got := git(t, root, "branch", "--list", "deps/*"); got != "" {
		t.Errorf("the update made a branch: %s", got)
	}
}

func TestTheUpdateToV020RenamesTheCommandsAV010ProjectCarriesAndTheNextRunChangesNothing(t *testing.T) {
	root := newProject(t, pinned, "a")
	old := strings.NewReplacer("admin check --ssh", "admin check:ssh", "admin check --age", "admin check:age").Replace(read(t, root, "mise.toml"))
	if !strings.Contains(old, "admin check:ssh") {
		t.Fatal("the starter has no admin check task to make a v0.1.0 one from")
	}
	write(t, root, "mise.toml", old)
	header := "# state: the S3-compatible bucket that holds every cluster's OpenTofu state; `autark8s state set` sets it.\n# admins.<name>.ssh_key: a key; `autark8s admin add:ssh` sets it.\n# admins.<name>.age_key: a recipient; `autark8s admin add:age` sets it.\n# clusters.<name>.age_key: `autark8s cluster add:age` sets it.\n"
	write(t, root, "autark8s.yaml", header+"dns: {}\nstate:\n  bucket: example-tofu-state # ours\n  region: region-1\n  endpoint: https://s3.region-1.example.com\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "a v0.1.0 project")
	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.2.0"), Snapshots: update.Snapshots{"v0.2.0": update.Registered()["v0.2.0"]}, Apply: true}); err != nil {
		t.Fatal(err)
	}
	mise, yaml := read(t, root, "mise.toml"), read(t, root, "autark8s.yaml")
	for _, want := range []string{"run = \"autark8s admin check --ssh\"", "run = \"autark8s admin check --age\"", "(autark8s admin check --ssh)"} {
		if !strings.Contains(mise, want) {
			t.Errorf("mise.toml lacks %s:\n%s", want, mise)
		}
	}
	for _, want := range []string{"`autark8s admin add --ssh` sets it", "`autark8s admin add --age` sets it", "`autark8s cluster add` sets it",
		"# state.default.s3: the S3-compatible bucket a new cluster keeps its OpenTofu state in",
		"state:\n  default:\n    s3:\n      bucket: example-tofu-state # ours\n      region: region-1\n      endpoint: https://s3.region-1.example.com\n"} {
		if !strings.Contains(yaml, want) {
			t.Errorf("autark8s.yaml lacks %s:\n%s", want, yaml)
		}
	}
	for _, old := range []string{"admin check:ssh", "admin check:age", "admin add:ssh", "admin add:age", "cluster add:age", "state set"} {
		if strings.Contains(mise+yaml, old) {
			t.Errorf("the old name %s is left", old)
		}
	}
	steps := update.Registered()["v0.2.0"].Steps
	for _, s := range steps {
		if files, err := s.Apply(update.Env{Root: root}); err != nil || len(files) > 0 {
			t.Errorf("a second run changed %v, %v", files, err)
		}
	}
}
