// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// git.go holds Run's git work: the dirty-tree check, the branch name and the commit of each version.

package update

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs git in root and returns its output; a failure carries git's own message.
func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root, "--literal-pathspecs"}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// gitFiles runs git with -z and returns the paths it prints, unquoted.
func gitFiles(root string, args ...string) ([]string, error) {
	out, err := git(root, append(args, "-z")...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// trackedChanges lists the tracked files with uncommitted changes.
func trackedChanges(root string) ([]string, error) {
	out, err := git(root, "status", "--porcelain", "--untracked-files=no")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// freeBranch returns deps/autark8s, or deps/autark8s-1, -2, … when the name is taken.
func freeBranch(root string) (string, error) {
	for n := 0; ; n++ {
		name := "deps/autark8s"
		if n > 0 {
			name = fmt.Sprintf("%s-%d", name, n)
		}
		if _, err := git(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err != nil {
			return name, nil
		}
	}
}

// stageable returns the files that are there and tracked, or untracked and not ignored.
func stageable(root string, files []string) []string {
	var add []string
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			continue
		}
		if _, err := git(root, "ls-files", "--error-unmatch", f); err == nil {
			add = append(add, f)
		} else if _, err := git(root, "check-ignore", "-q", f); err != nil {
			add = append(add, f)
		}
	}
	return add
}

// commit stages the files, those that are there and not ignored, and commits them.
func commit(root, message string, files []string) error {
	add := stageable(root, files)
	if len(add) == 0 {
		return fmt.Errorf("nothing to commit for %q", message)
	}
	if _, err := git(root, append([]string{"add", "--ignore-errors", "--"}, add...)...); err != nil {
		return err
	}
	_, err := git(root, "commit", "--quiet", "-m", message)
	return err
}

// commitAll commits the files and every other change to a tracked file.
func commitAll(root, message string, files []string) error {
	if _, err := git(root, "add", "--update"); err != nil {
		return err
	}
	if add := stageable(root, files); len(add) > 0 {
		if _, err := git(root, append([]string{"add", "--ignore-errors", "--"}, add...)...); err != nil {
			return err
		}
	}
	if _, err := git(root, "diff", "--cached", "--quiet"); err == nil {
		return fmt.Errorf("nothing to commit for %q", message)
	}
	_, err := git(root, "commit", "--quiet", "-m", message)
	return err
}

// startBranch makes the update's branch from HEAD and checks it out. It returns the branch HEAD was on, or the
// commit when HEAD was detached, and the new branch.
func startBranch(root string) (start string, detached bool, branch string, err error) {
	if branch, err = freeBranch(root); err != nil {
		return "", false, "", err
	}
	if start, err = git(root, "symbolic-ref", "--short", "-q", "HEAD"); err != nil {
		detached = true
		if start, err = git(root, "rev-parse", "HEAD"); err != nil {
			return "", false, "", err
		}
	}
	if _, err := git(root, "checkout", "-b", branch); err != nil {
		return "", false, "", err
	}
	return start, detached, branch, nil
}
