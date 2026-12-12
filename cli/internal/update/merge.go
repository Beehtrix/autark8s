// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// merge.go holds the step that merges a file of the project three ways with the file as the version ships it.

package update

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// clusterToken stands for a cluster's name in a Merge's Path.
const clusterToken = "<cluster>"

// Merge merges Path, relative to the project, with Theirs, the file as the version ships it. Bases holds the
// file as each release that shipped it differently shipped it, by release. A Path with clusterToken is merged
// once for each folder of kubernetes/ that has the file.
type Merge struct {
	Path   string
	Theirs string
	Bases  map[string]string
}

// Apply leaves a missing file alone, and writes the merge into one that differs from theirs. A merge with a
// conflict is written with git's markers, and stops the update once every file is merged.
func (m Merge) Apply(env Env) ([]string, error) {
	paths, err := m.paths(env.Root)
	if err != nil {
		return nil, err
	}
	var changed []string
	var stop Stop
	for _, p := range paths {
		conflict, wrote, err := m.applyTo(env, p)
		if wrote {
			changed = append(changed, p)
		}
		if err != nil {
			return changed, err
		}
		if conflict {
			stop.Files = append(stop.Files, Unsettled{File: p, Kind: Conflict})
		}
	}
	if len(stop.Files) > 0 {
		return changed, &stop
	}
	return changed, nil
}

// paths returns Path, or Path for each cluster folder of the project.
func (m Merge) paths(root string) ([]string, error) {
	if !strings.Contains(m.Path, clusterToken) {
		return []string{m.Path}, nil
	}
	dirs, err := os.ReadDir(filepath.Join(root, "kubernetes"))
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range dirs {
		if info, err := os.Stat(filepath.Join(root, "kubernetes", d.Name())); err == nil && info.IsDir() {
			out = append(out, strings.ReplaceAll(m.Path, clusterToken, d.Name()))
		}
	}
	return out, nil
}

// applyTo merges the file at rel, and says whether it holds conflict markers and whether it was written.
func (m Merge) applyTo(env Env, rel string) (conflict, wrote bool, err error) {
	path := filepath.Join(env.Root, filepath.FromSlash(rel))
	ours, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, false, nil
	} else if err != nil {
		return false, false, err
	}
	baseTag, base, err := m.base(env.From, env.Version)
	if err != nil {
		return false, false, err
	}
	merged, by, err := mergeFile(rel, string(ours), base, m.Theirs, baseTag, env.Version)
	if err != nil {
		return false, false, fmt.Errorf("%s: %w", rel, err)
	}
	if by == mergedNothing {
		return false, false, nil
	}
	if err := os.WriteFile(path, []byte(merged), 0o644); err != nil {
		return false, false, err
	}
	return by == mergedConflict, true, nil
}

// base returns the file as the project got it at from, and the release that shipped it: the base of the newest
// release at or before from. From a release candidate of to, whose snapshot merged the file already, it is theirs,
// unless Bases holds the file as an earlier candidate of to shipped it.
func (m Merge) base(from, to string) (string, string, error) {
	at, err := parseVersion(from)
	if err != nil {
		return "", "", fmt.Errorf("%s: the release the project comes from: %w", m.Path, err)
	}
	var best version
	found := false
	for tag := range m.Bases {
		v, err := parseVersion(tag)
		if err != nil {
			return "", "", fmt.Errorf("%s: a base's release: %w", m.Path, err)
		}
		if v.compare(at) <= 0 && (!found || v.compare(best) > 0) {
			best, found = v, true
		}
	}
	if target, err := parseVersion(to); err == nil && !at.full() && at.release() == target.release() && (!found || best.release() != at.release()) {
		return from, m.Theirs, nil
	}
	if !found {
		return "", "", fmt.Errorf("%s: no base for a project that comes from %s", m.Path, from)
	}
	return best.tag, m.Bases[best.tag], nil
}

// mergedBy is the rule that settled a merge.
type mergedBy int

const (
	mergedNothing mergedBy = iota
	mergedTheirs
	mergedByGit
	mergedConflict
)

// mergeFile merges ours with theirs from base, by the first rule that settles it: ours equal to theirs, ours equal
// to the base, then git merge-file, whose merge of a YAML file must pass checkYAML. When none does, it returns git's
// merge with its conflict markers, labelled with the base's release and theirs, or the whole of each side between
// markers when git merged it.
func mergeFile(path, ours, base, theirs, baseTag, theirsTag string) (string, mergedBy, error) {
	if ours == theirs {
		return ours, mergedNothing, nil
	}
	if ours == base {
		return theirs, mergedTheirs, nil
	}
	merged, clean, err := gitMergeFile(ours, base, theirs, baseTag, theirsTag)
	if err != nil {
		return "", 0, err
	}
	if !clean {
		return merged, mergedConflict, nil
	}
	if accepted(path, merged) {
		return merged, mergedByGit, nil
	}
	whole := "<<<<<<< ours\n" + withNewline(ours) + "||||||| " + baseTag + "\n" + withNewline(base) + "=======\n" + withNewline(theirs) + ">>>>>>> " + theirsTag + "\n"
	return whole, mergedConflict, nil
}

// accepted says whether a merge of path can be written: any merge of a file that is not YAML, and one checkYAML takes.
func accepted(path, merged string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext != ".yaml" && ext != ".yml" || checkYAML([]byte(merged)) == nil
}

func withNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// gitMergeFile runs git merge-file on copies of the three and returns its output, and whether it merged cleanly.
func gitMergeFile(ours, base, theirs, baseTag, theirsTag string) (string, bool, error) {
	dir, err := os.MkdirTemp("", "autark8s-merge-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	files := []string{filepath.Join(dir, "ours"), filepath.Join(dir, "base"), filepath.Join(dir, "theirs")}
	for i, content := range []string{ours, base, theirs} {
		if err := os.WriteFile(files[i], []byte(content), 0o600); err != nil {
			return "", false, err
		}
	}
	cmd := exec.Command("git", "merge-file", "-p", "--diff3", "-L", "ours", "-L", baseTag, "-L", theirsTag, files[0], files[1], files[2])
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out.String(), true, nil
	case errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 128:
		return out.String(), false, nil
	default:
		return "", false, fmt.Errorf("git merge-file: %w: %s", err, bytes.TrimSpace(errOut.Bytes()))
	}
}
