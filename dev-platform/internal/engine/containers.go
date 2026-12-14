// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Containers runs the services' containers: rootless, on the workstation's network, each as a unit of the user's
// systemd session. A failure is a *protocol.Error that says what to do next.
type Containers interface {
	// Present says whether an image is in the user's image store.
	Present(ctx context.Context, image string) (bool, error)
	// Pull fetches an image into the user's image store.
	Pull(ctx context.Context, image string) error
	// Check runs a container to its end, with no network, and fails with its output when it fails.
	Check(ctx context.Context, c Container) error
	// Start runs a container as a unit; a failed unit of that name is forgotten first.
	Start(ctx context.Context, unit string, c Container) error
	// Stop stops a unit and its container, and forgets it.
	Stop(ctx context.Context, unit string) error
	// Reload sends a running unit's container SIGHUP.
	Reload(ctx context.Context, unit string) error
	// States reads each unit's state now; a unit systemd does not hold is stopped.
	States(ctx context.Context, units []string) (map[string]protocol.ServiceState, error)
}

// Container is what a service's container runs: an image of the user's store, folders of the workstation mounted in
// it, its environment, and its command, its entry point first. The environment carries no secret: Podman and systemd
// show it.
type Container struct {
	Image   string
	Mounts  []Mount
	Env     []string
	Command []string
}

// Mount is a folder of the workstation in a container.
type Mount struct {
	Host     string
	Path     string
	ReadOnly bool
}

// serviceUnit is the unit of a namespace's service of a kind; its container has the same name without the suffix.
func serviceUnit(namespace string, kind protocol.ServiceKind) string {
	return "autark8s-dev-" + string(kind) + "-" + namespace + ".service"
}

// Podman runs containers with Podman, as transient units of the user's systemd session, with each container's ID in a
// file of Runtime.
type Podman struct{ Runtime string }

// containerOptions confine a container: no capabilities, no new privileges, a read-only root, an image only from the
// user's store, and each mounted folder labelled for this container alone.
func containerOptions(c Container) []string {
	args := []string{"--read-only", "--cap-drop=all", "--security-opt=no-new-privileges", "--pull=never"}
	for _, m := range c.Mounts {
		options := "Z"
		if m.ReadOnly {
			options = "ro,Z"
		}
		args = append(args, "--volume="+m.Host+":"+m.Path+":"+options)
	}
	for _, variable := range c.Env {
		args = append(args, "--env="+variable)
	}
	return append(args, "--entrypoint="+c.Command[0], c.Image)
}

func podman(ctx context.Context, args ...string) (string, error) {
	path, err := exec.LookPath("podman")
	if err != nil {
		return "", fail(protocol.CodeUnsupported, "Podman is not installed: podman is not on the PATH (install the package podman)")
	}
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (Podman) Present(ctx context.Context, image string) (bool, error) {
	out, err := podman(ctx, "image", "exists", image)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	case errors.As(err, &exit):
		return false, fail(protocol.CodeInternal, "podman image exists %s: %v: %s", image, err, out)
	}
	return false, err
}

func (Podman) Pull(ctx context.Context, image string) error {
	out, err := podman(ctx, "pull", "--quiet", image)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fail(protocol.CodeUnavailable, "the image %s is not on this workstation and could not be pulled: %s", image, lastLine(out))
	}
	return err
}

func (Podman) Check(ctx context.Context, c Container) error {
	args := append([]string{"run", "--rm", "--network=none"}, containerOptions(c)...)
	out, err := podman(ctx, append(args, c.Command[1:]...)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fail(protocol.CodeInternal, "%s refused the configuration: %s", filepath.Base(c.Command[0]), out)
	}
	return err
}

// Start runs the container under conmon, which tells systemd once the container runs; stopping the unit removes the
// container. systemd starts a container that failed again, up to five times a minute.
func (p Podman) Start(ctx context.Context, unit string, c Container) error {
	path, err := exec.LookPath("podman")
	if err != nil {
		return fail(protocol.CodeUnsupported, "Podman is not installed: podman is not on the PATH (install the package podman)")
	}
	name := strings.TrimSuffix(unit, ".service")
	cid := filepath.Join(p.Runtime, name+".cid")
	remove := fmt.Sprintf("%s rm --force --ignore --volumes --cidfile=%s", path, cid)
	_ = systemctl(ctx, "reset-failed", unit)
	args := append([]string{"--user", "--quiet", "--unit=" + unit, "--description=A service of the autark8s dev platform",
		"--property=Type=notify", "--property=NotifyAccess=all", "--property=KillMode=mixed", "--property=Delegate=yes",
		"--property=TimeoutStopSec=20", "--property=Restart=on-failure", "--property=RestartSec=2",
		"--property=StartLimitIntervalSec=60", "--property=StartLimitBurst=5", "--property=ExecStop=" + remove, "--property=ExecStopPost=-" + remove, "--",
		path, "run", "--name=" + name, "--cidfile=" + cid, "--replace", "--rm", "--cgroups=split", "--sdnotify=conmon",
		"--detach", "--network=host", "--log-driver=passthrough"}, containerOptions(c)...)
	args = append(args, c.Command[1:]...)
	if out, err := exec.CommandContext(ctx, "systemd-run", args...).CombinedOutput(); err != nil {
		return fail(protocol.CodeInternal, "systemd-run could not start %s: %v: %s (journalctl --user -u %s says more)",
			unit, err, strings.TrimSpace(string(out)), unit)
	}
	return nil
}

func (Podman) Stop(ctx context.Context, unit string) error {
	return Systemd{}.Kill(ctx, unit)
}

func (Podman) Reload(ctx context.Context, unit string) error {
	out, err := podman(ctx, "kill", "--signal=HUP", strings.TrimSuffix(unit, ".service"))
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fail(protocol.CodeInternal, "podman kill --signal=HUP %s: %s", strings.TrimSuffix(unit, ".service"), out)
	}
	return err
}

func (Podman) States(ctx context.Context, units []string) (map[string]protocol.ServiceState, error) {
	vms, err := Systemd{}.States(ctx, units)
	if err != nil {
		return nil, err
	}
	states := make(map[string]protocol.ServiceState, len(vms))
	for unit, state := range vms {
		states[unit] = protocol.ServiceState(state)
	}
	return states, nil
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return lines[len(lines)-1]
}
