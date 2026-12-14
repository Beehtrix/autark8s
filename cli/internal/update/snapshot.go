// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// snapshot.go holds the snapshot registry and the step interface a snapshot is made of, and pinStep, the
// step every version starts with.

package update

import _ "embed"

// Runner runs a command in dir, showing its output.
type Runner func(dir, name string, args ...string) error

// Env is what a step works with.
type Env struct {
	// Root is the project's folder.
	Root string
	// Version is the release the snapshot reaches; From the release the project comes from, the one before it in the update.
	Version string
	From    string
	Digests Digests
	Run     Runner
}

// Step is one change a snapshot makes to the project's files. It returns the files it changed, relative to Root.
type Step interface {
	Apply(env Env) ([]string, error)
}

// Snapshot is what it takes to reach a version beyond moving the pins: its steps, run in order after
// pinStep, and whether the version ends an update.
type Snapshot struct {
	Steps []Step
	// DeployAlone marks a version that must be deployed on its own: Run commits it and ends there, even
	// when the target is later, and the rest is a later run.
	DeployAlone bool
}

// Snapshots holds the snapshot of each version that has its own; a release candidate gets its release's, and every
// other version the empty one.
type Snapshots map[string]Snapshot

// signatureCheckRelease is the release whose update writes the signature check into the clusters made before it,
// and pins their modules on ghcr.io by digest.
const signatureCheckRelease = "v0.1.0"

// registered is the CLI's own registry. A version is added here, in the release that makes it.
var registered = Snapshots{
	"v0.2.0":              {Steps: commandRenames},
	signatureCheckRelease: {Steps: []Step{SignatureCheck{}, ModuleDigest{}, releaseAgeExcludes, RenameHostSetting{From: "lock_memory", To: "preallocate_memory"}, alertmanagerPatch, mimirRules}},
	"v0.0.3":              {Steps: []Step{AddFile{Path: ".gitleaks.toml", Content: gitleaksV003}}},
}

// commandRenames moves the command names in the files a project holds, from the names v0.1.0 ships to v0.2.0's:
// the admin key checks in mise.toml's tasks and its comment on ansible-deps, and the commands the header of autark8s.yaml names; then it moves the
// state bucket under state.default.s3.
var commandRenames = []Step{
	RenameText{Path: miseFile, Pairs: [][2]string{{"admin check:ssh", "admin check --ssh"}, {"admin check:age", "admin check --age"}, {"which autark8s-ansible runs.", "which `autark8s host` runs."}}},
	RenameText{Path: projectFile, Pairs: [][2]string{
		{"admin add:ssh", "admin add --ssh"}, {"admin add:age", "admin add --age"},
		{"# state: the S3-compatible bucket that holds every cluster's OpenTofu state; `autark8s state set` sets it.",
			"# state.default.s3: the S3-compatible bucket a new cluster keeps its OpenTofu state in, unless `autark8s cluster add` is given another; the first cluster sets it."},
		{"`autark8s cluster add:age` sets it", "`autark8s cluster add` sets it"},
	}},
	StateDefault{},
}

// releaseAgeExcludes exempts the release's own tools from mise's minimum release age, as v0.1.0's init writes it.
var releaseAgeExcludes = MiseSetting{
	Key:     "minimum_release_age_excludes",
	Value:   `["autark8s", "autark8s-tools"]`,
	Comment: "# A new release of autark8s installs without mise's minimum release age; `autark8s update` verifies its attestation itself.",
}

// gitleaksV003 is .gitleaks.toml as v0.0.3 ships it.
//
//go:embed snapshots/v0.0.3/gitleaks.toml
var gitleaksV003 string

// alertmanagerPatch and mimirRules are the files of the lgtm component the Alertmanager sidecar fix changes, on each cluster that has them.
// v0.0.1 to v0.0.3 ship each alike; v0.0.4 ships the fixed patch and its own mimir.yaml.
var (
	alertmanagerPatch = Merge{
		Path:   "kubernetes/" + clusterToken + "/apps/lgtm/alertmanager-patch.yaml",
		Theirs: alertmanagerPatchV010,
		Bases:  map[string]string{"v0.0.1": alertmanagerPatchV001, "v0.0.4": alertmanagerPatchV004},
	}
	mimirRules = Merge{
		Path:   "kubernetes/" + clusterToken + "/configs/platform-monitoring/lgtm/mimir.yaml",
		Theirs: mimirRulesV010,
		Bases:  map[string]string{"v0.0.1": mimirRulesV001, "v0.0.4": mimirRulesV004},
	}
)

//go:embed snapshots/v0.1.0/alertmanager-patch.yaml
var alertmanagerPatchV010 string

//go:embed snapshots/v0.1.0/v0.0.1/alertmanager-patch.yaml
var alertmanagerPatchV001 string

//go:embed snapshots/v0.1.0/v0.0.4/alertmanager-patch.yaml
var alertmanagerPatchV004 string

//go:embed snapshots/v0.1.0/mimir.yaml
var mimirRulesV010 string

//go:embed snapshots/v0.1.0/v0.0.1/mimir.yaml
var mimirRulesV001 string

//go:embed snapshots/v0.1.0/v0.0.4/mimir.yaml
var mimirRulesV004 string

// For returns the version's snapshot; a release candidate without its own gets the snapshot of its release.
func (s Snapshots) For(tag string) Snapshot {
	if snap, ok := s[tag]; ok {
		return snap
	}
	if v, err := parseVersion(tag); err == nil && !v.full() {
		if snap, ok := s[v.release()]; ok {
			return snap
		}
	}
	return Pseudo()
}

// versions lists the versions that have a snapshot.
func (s Snapshots) versions() []string {
	out := make([]string, 0, len(s))
	for v := range s {
		out = append(out, v)
	}
	return out
}

// Pseudo is the snapshot of a version with none of its own: it only moves the pins.
func Pseudo() Snapshot { return Snapshot{} }

// pinStep moves every pin of the project to the version.
type pinStep struct{}

// Apply edits each pin through the keys of its file, then locks the tools when mise.toml changed.
func (pinStep) Apply(env Env) ([]string, error) {
	pins, err := readPins(env.Root)
	if err != nil {
		return nil, err
	}
	changed, err := pins.apply(env.Version, env.Digests)
	if err != nil {
		return nil, err
	}
	for _, f := range changed {
		if f == miseFile {
			if err := env.Run(env.Root, "mise", "lock"); err != nil {
				return changed, err
			}
			return append(changed, lockFile), nil
		}
	}
	return changed, nil
}

// lockFile is the file mise lock writes.
const lockFile = "mise.lock"

// Registered returns the CLI's own snapshots.
func Registered() Snapshots { return registered }
