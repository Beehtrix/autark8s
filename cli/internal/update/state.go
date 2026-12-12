// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// state.go holds a stopped update: the Stop a step returns, the state kept in .git/autark8s-update/, and the
// check --continue makes of the files the stop named.

package update

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Kind is why a step could not settle a file.
type Kind int

const (
	// Asked is a file the operator must act on, as the step's Why says.
	Asked Kind = iota
	// Conflict is a file a merge left with git's conflict markers.
	Conflict
)

// Unsettled is a file a step could not settle, and why.
type Unsettled struct {
	File string
	Kind Kind
	// Why is the step's own words for a file it asks about.
	Why string
}

// reason is what the stop says about the file.
func (u Unsettled) reason() string {
	if u.Kind == Conflict {
		return "conflict"
	}
	return u.Why
}

// Stop is what a step returns, with the files it changed, when the operator must act.
type Stop struct{ Files []Unsettled }

func (s *Stop) Error() string {
	parts := make([]string, len(s.Files))
	for i, f := range s.Files {
		parts[i] = f.File + ": " + f.reason()
	}
	return "stopped: " + strings.Join(parts, "; ")
}

// ErrStopped is what Run, Continue and Abort return after printing a stop: the update is not finished.
var ErrStopped = errors.New("the update is stopped")

// mirrorRef is a cluster on a mirror: the file that pins it, its OCIRepository's or its main.tf, and the artifact's address.
type mirrorRef struct{ File, Artifact string }

// state is an update in progress.
type state struct {
	// Start is the branch HEAD was on, or the commit when it was detached.
	Start    string
	Detached bool
	Branch   string
	// StartedBy is the release of the CLI the operator ran, or "dev".
	StartedBy string
	// From is the release the project pinned when the update started.
	From   string
	Target string
	// Head is the commit the state was saved at.
	Head string
	// Todo are the versions not yet committed, the one in hand included until it stops; Taken the committed ones.
	Todo  []string
	Taken []string
	// Digests and ModuleDigests are each version's verified digest at PlatformArtifact and at ModuleArtifact.
	Digests       map[string]string
	ModuleDigests map[string]string
	Mirrors       []mirrorRef
	// Pending is the version in hand, uncommitted; nil when there is none.
	Pending *pending `json:",omitempty"`
}

// pending is a version whose steps have run, or begun to, and that is not committed.
type pending struct {
	Version string
	// Stopped says a step stopped the version, so --continue commits it; otherwise its steps run again.
	Stopped bool
	// Named are the files the stop named; Changed those the version's steps changed.
	Named   []string
	Changed []string
	// UntrackedBefore are the untracked files there were before the version's steps ran.
	UntrackedBefore []string
}

// pending returns the version in hand, or an empty one when there is none.
func (st *state) pending() pending {
	if st.Pending == nil {
		return pending{}
	}
	return *st.Pending
}

const stateDir = "autark8s-update"

// stateFile is the state's path inside the repository's git folder.
func stateFile(root string) (string, error) {
	dir, err := git(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, stateDir, "state.json"), nil
}

// loadState returns the update in progress, or errNoUpdate when there is none.
func loadState(root string) (*state, error) {
	path, err := stateFile(root)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoUpdate
	} else if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	st := &state{}
	if err := dec.Decode(st); err != nil {
		return nil, unreadableState(path, raw, err)
	}
	return st, nil
}

// unreadableState refuses a state this CLI cannot read whole, saying how to go on without it.
func unreadableState(path string, raw []byte, err error) error {
	var saved struct{ Target, Branch string }
	_ = json.Unmarshal(raw, &saved)
	msg := fmt.Sprintf("%s was saved by another build of autark8s, and this one cannot read it: %v", path, err)
	if saved.Target != "" {
		msg += fmt.Sprintf("\ngo on or give up with the CLI of %s: mise exec autark8s@%s -- autark8s update --continue (or --abort)", saved.Target, saved.Target)
	}
	branch := "the update's branch"
	if saved.Branch != "" {
		branch = saved.Branch
	}
	return errors.New(msg + fmt.Sprintf("\nor check %s by hand and remove %s", branch, filepath.Dir(path)))
}

func (st *state) save(root string) error {
	path, err := stateFile(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	head, err := git(root, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	st.Head = head
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(path, raw); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(filepath.Dir(path), targetFile), []byte(st.Target))
}

// writeAtomic writes a file through a temporary one in its folder and a rename.
func writeAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "state-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(content)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return werr
	}
	return os.Rename(tmp.Name(), path)
}

// targetFile is the file in the state's folder whose whole content is the target's tag. It is the only part of
// the state that a release other than the target's reads: it is never renamed or reshaped.
const targetFile = "target"

// readTarget returns the tag an update in progress moves to, or "" when there is none.
func readTarget(root string) (string, error) {
	path, err := stateFile(root)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), targetFile))
	if os.IsNotExist(err) {
		return "", nil
	}
	return strings.TrimSpace(string(raw)), err
}

// saveIfStored rewrites the state of an update that has one, after a version is committed.
func (st *state) saveIfStored(root string) error {
	path, err := stateFile(root)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return st.save(root)
}

// removeState deletes the state; an update with none in progress is not an error.
func removeState(root string) error {
	path, err := stateFile(root)
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Dir(path))
}

// conflictMarkers are the lines git starts a conflict with.
var conflictMarkers = []string{"<<<<<<<", "=======", ">>>>>>>", "|||||||"}

// unfixed lists the named files that still have a line starting with a conflict marker, or that are YAML and
// do not parse or hold a key twice in a map (checkYAML), each with why. A file that is gone is not listed.
func unfixed(root string, files []string) []Unsettled {
	var out []Unsettled
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		if hasMarkers(raw) {
			out = append(out, Unsettled{File: f, Why: "still has conflict markers"})
		} else if ext := strings.ToLower(filepath.Ext(f)); ext == ".yaml" || ext == ".yml" {
			if err := checkYAML(raw); err != nil {
				out = append(out, Unsettled{File: f, Why: "is not valid YAML: " + err.Error()})
			}
		}
	}
	return out
}

func hasMarkers(raw []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		for _, m := range conflictMarkers {
			if strings.HasPrefix(sc.Text(), m) {
				return true
			}
		}
	}
	return false
}

// checkYAML reads every document of raw, and refuses a key a map holds twice.
func checkYAML(raw []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc any
		if err := dec.Decode(&doc); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}
