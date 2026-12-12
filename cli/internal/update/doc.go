// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package update moves a project from the release of autark8s it pins to a newer one.
//
// Run is the entry point. It reads the project's pins (readPins), refuses a project it cannot move,
// and picks the target. When the running CLI (Options.Build) is not the target's, handOff runs the
// target's, once the Verifier has checked its archive's build attestation, and returns its result; a run marked by TargetRunEnv fails instead of
// starting another. versionsBetween lists the versions from the pin to the target: the full
// releases GitHub lists, and the target, which may be a release candidate. Before any file changes, verify
// checks the autark8s-tools archive the update ends on and each version's Kubernetes artifact and modules through the Verifier (Sigstore runs cosign) and the digest of each mirror a
// cluster pins against it, after checking that each module source by digest names the pinned release's; pinStep writes only verified digests. It makes the branch
// deps/autark8s (freeBranch) and takes each version in turn: pinStep moves every pin through the keys of its file
// (mise.toml, ansible/requirements.yml, each cluster's main.tf and OCIRepository), then Snapshots.For gives the version's
// Snapshot, an ordered list of further Step values, a release candidate's being its release's; Pseudo, the snapshot of a version with none of its own, has none.
// A registered one has steps such as AddFile for a file the project lacks, SignatureCheck for a block missing from the clusters' OCIRepository,
// ModuleDigest for the modules on ghcr.io by tag and MiseSetting for a key missing from mise.toml's [settings].
// RenameHostSetting renames a setting in every host file. The version's
// changes become one commit, unless a step returns a Stop: the others still run, the version stays
// uncommitted, the state is written to .git/autark8s-update/ and Run returns ErrStopped. Continue commits
// the stopped version once unfixed finds the files the stop named fixed, and goes on; Abort returns the
// project to where the update started. Both hand off to the target's CLI as Run does, and a second Run is
// refused while one is stopped. Run ends by asking to install the dependencies and printing each
// version's release-notes link.
package update
