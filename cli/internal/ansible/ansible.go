// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package ansible runs the host collection's playbooks against a project's hosts, with the project's inventory and
// Ansible's settings.
package ansible

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/secrets"
)

// Play is one run of a playbook of the host collection.
type Play struct {
	// Root is the project's root.
	Root string
	// Playbook is the playbook's name in the collection, such as host.
	Playbook string
	// Hosts are the hosts the run is limited to, each named by its file in topology/hosts/.
	Hosts []string
	// Check makes the run a dry run.
	Check bool
	// Yes answers a playbook's warnings ahead of time.
	Yes bool
	// Args go to ansible-playbook as they are.
	Args []string
}

// Run runs the play, its output to stdout and stderr. Ansible's settings are set only where the environment leaves
// them unset, but for AUTARK8S_PROJECT, which the inventory reads.
func Run(ctx context.Context, p Play, stdout, stderr io.Writer) error {
	env := secrets.ToolEnv(p.Root)
	inventory, err := inventoryScript(env)
	if err != nil {
		return err
	}
	folder, err := os.MkdirTemp("", "autark8s-inventory.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	if err := os.Symlink(inventory, filepath.Join(folder, "hosts")); err != nil {
		return err
	}
	for _, dir := range []string{"group_vars", "host_vars"} {
		project := filepath.Join(p.Root, "ansible", "inventory", dir)
		if info, err := os.Stat(project); err == nil && info.IsDir() {
			if err := os.Symlink(project, filepath.Join(folder, dir)); err != nil {
				return err
			}
		}
	}
	defaults := [][2]string{
		{"ANSIBLE_INVENTORY", folder},
		{"ANSIBLE_INVENTORY_ENABLED", "script"},
		{"ANSIBLE_INVENTORY_ANY_UNPARSED_IS_FAILED", "True"},
		{"ANSIBLE_COLLECTIONS_PATH", filepath.Join(p.Root, "ansible") + ":" + filepath.Join(p.Root, "ansible", "collections")},
		{"ANSIBLE_VARS_ENABLED", "host_group_vars,community.sops.sops"},
		{"ANSIBLE_REMOTE_USER", "root"},
		{"ANSIBLE_PIPELINING", "True"},
	}
	if config := filepath.Join(p.Root, "ansible", "ansible.cfg"); fileExists(config) {
		defaults = append(defaults, [2]string{"ANSIBLE_CONFIG", config})
	}
	for _, d := range defaults {
		if lookup(env, d[0]) == "" {
			env = append(env, d[0]+"="+d[1])
		}
	}
	env = append(env, "AUTARK8S_PROJECT="+p.Root)

	args := []string{"autark8s.host." + p.Playbook, "--limit", strings.Join(p.Hosts, ",")}
	if p.Yes {
		args = append(args, "-e", `{"autark8s_yes": true}`)
	}
	if p.Check {
		args = append(args, "--check")
	}
	cmd := exec.CommandContext(ctx, lookPath(env, "ansible-playbook"), append(args, p.Args...)...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, stdout, stderr
	return cmd.Run()
}

// inventoryScript is the inventory of the autark8s-tools tree on PATH: lib/inventory beside the bin folder there.
func inventoryScript(env []string) (string, error) {
	for _, dir := range filepath.SplitList(lookup(env, "PATH")) {
		if dir == "" {
			continue
		}
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		if script := filepath.Join(dir, "..", "lib", "inventory"); fileExists(script) {
			return script, nil
		}
	}
	return "", errors.New("the autark8s tools, whose inventory the playbooks read, are not on PATH: run mise install in the project")
}

// lookPath finds name on env's PATH; name itself when it is not there, which exec then reports.
func lookPath(env []string, name string) string {
	for _, dir := range filepath.SplitList(lookup(env, "PATH")) {
		if path := filepath.Join(dir, name); isExecutable(path) {
			return path
		}
	}
	return name
}

func lookup(env []string, key string) string {
	value := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			value = v
		}
	}
	return value
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}
