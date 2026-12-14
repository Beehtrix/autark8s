// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package secrets makes a project's secrets and runs the tools that encrypt them. A decrypted value stays in
// memory: it reaches a tool on stdin and comes back on stdout, never through a file or an argument.
package secrets

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// sopsConfig is the project's SOPS configuration, relative to its root.
const sopsConfig = ".sops.yaml"

// Encrypt returns plain, a YAML document, encrypted by the rule of the project's .sops.yaml that matches rel, the
// path it will have in the project at root.
func Encrypt(root, rel string, plain []byte) ([]byte, error) {
	out, err := run(ToolEnv(root), root, plain, "sops", "--config", filepath.Join(root, sopsConfig), "encrypt",
		"--filename-override", filepath.ToSlash(rel), "--input-type", "yaml", "--output-type", "yaml", "/dev/stdin")
	if err != nil {
		return nil, fmt.Errorf("encrypt %s: %w", rel, err)
	}
	return out, nil
}

// Set sets key, at the top of the encrypted file at rel in the project at root, to value; the value reaches sops on stdin.
func Set(root, rel, key, value string) error {
	path, err := json.Marshal([]string{key})
	if err != nil {
		return err
	}
	quoted, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := run(ToolEnv(root), root, quoted, "sops", "--config", filepath.Join(root, sopsConfig), "set", "--value-stdin", filepath.ToSlash(rel), string(path)); err != nil {
		return fmt.Errorf("set %s in %s: %w", key, rel, err)
	}
	return nil
}

// Failure is a file that could not be re-encrypted, and why.
type Failure struct {
	Path string
	Err  error
}

// ReEncrypt re-encrypts every secrets file git lists in the project at root, tracked or not yet added, to the
// recipients .sops.yaml names. With newDataKey, each file also gets a new data key, so a recipient taken off can't
// read it with the key it had. It returns the files it re-encrypted and those it could not, relative to root and in
// order.
func ReEncrypt(root string, newDataKey bool) ([]string, []Failure, error) {
	files, err := secretFiles(root)
	if err != nil {
		return nil, nil, err
	}
	env := ToolEnv(root)
	config := filepath.Join(root, sopsConfig)
	var done []string
	var failed []Failure
	for _, rel := range files {
		_, err := run(env, root, nil, "sops", "--config", config, "updatekeys", "-y", rel)
		if err == nil && newDataKey {
			_, err = run(env, root, nil, "sops", "--config", config, "rotate", "-i", rel)
		}
		if err != nil {
			failed = append(failed, Failure{rel, err})
			continue
		}
		done = append(done, rel)
	}
	return done, failed, nil
}

// secretFiles lists the *.sops.yaml files git knows in the project at root, tracked or untracked but not ignored,
// relative to root and sorted.
func secretFiles(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard",
		"--", "*.sops.yaml", "*.sops.yml").Output()
	if err != nil {
		return nil, fmt.Errorf("list the secrets files with git in %s: %w", root, err)
	}
	var files []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel != "" && path.Base(rel) != sopsConfig {
			if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
				files = append(files, rel)
			}
		}
	}
	slices.Sort(files)
	return files, nil
}

// run runs a tool with env in the project at root with stdin, returning its stdout; its stderr is in the error.
func run(env []string, root string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = root, env
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return nil, fmt.Errorf("%s: %s", name, text)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return stdout.Bytes(), nil
}

// ToolEnv is the environment with the tools the project's mise.toml pins first on PATH; without mise, or when mise
// can't say, the environment as it is.
func ToolEnv(root string) []string {
	env := os.Environ()
	if _, err := os.Stat(filepath.Join(root, "mise.toml")); err != nil {
		return env
	}
	out, err := exec.Command("mise", "-C", root, "env", "--json").Output()
	if err != nil {
		return env
	}
	var vars map[string]string
	if json.Unmarshal(out, &vars) != nil || vars["PATH"] == "" {
		return env
	}
	return append(slices.DeleteFunc(env, func(v string) bool { return strings.HasPrefix(v, "PATH=") }), "PATH="+vars["PATH"])
}
