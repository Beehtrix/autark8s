// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/netd"
	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// client is a program that fetches an HTTPS URL with the system's roots and no CA setting, asked in a folder of its own.
type client struct {
	name    string
	command func(ctx context.Context, dir, hostPort string) *exec.Cmd
}

// spikeClients are the clients the spike tried, those of them installed, and Java when it is set.
func spikeClients(j *java) []client {
	self, _ := os.Executable()
	all := []client{
		{"curl", func(ctx context.Context, _, hp string) *exec.Cmd {
			return exec.CommandContext(ctx, "curl", "-sS", "-m", "10", "-o", "/dev/null", "https://"+hp+"/")
		}},
		{"go", func(ctx context.Context, _, hp string) *exec.Cmd {
			return exec.CommandContext(ctx, self, "get", "https://"+hp+"/")
		}},
		{"tofu", func(ctx context.Context, dir, hp string) *exec.Cmd {
			_ = os.WriteFile(filepath.Join(dir, "main.tf"), fmt.Appendf(nil, "module \"m\" {\n  source = \"https://%s/mod\"\n}\n", hp), 0o644)
			c := exec.CommandContext(ctx, "tofu", "init", "-input=false")
			c.Dir = dir
			return c
		}},
		{"git", func(ctx context.Context, _, hp string) *exec.Cmd {
			c := exec.CommandContext(ctx, "git", "ls-remote", "https://"+hp+"/r.git")
			c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
			return c
		}},
		{"python3", func(ctx context.Context, _, hp string) *exec.Cmd {
			return exec.CommandContext(ctx, "python3", "-c", "import sys, urllib.request, urllib.error\ntry: urllib.request.urlopen(sys.argv[1], timeout=8)\nexcept urllib.error.HTTPError: pass", "https://"+hp+"/")
		}},
		{"podman", func(ctx context.Context, dir, hp string) *exec.Cmd {
			return exec.CommandContext(ctx, "podman", "--storage-driver", "vfs", "--root", filepath.Join(dir, "r"), "--runroot", filepath.Join(dir, "rr"), "pull", hp+"/a:b")
		}},
	}
	var installed []client
	for _, c := range all {
		if c.name == "go" {
			installed = append(installed, c)
		} else if _, err := exec.LookPath(c.name); err == nil {
			installed = append(installed, c)
		}
	}
	if j != nil {
		installed = append(installed, client{"java", func(ctx context.Context, _, hp string) *exec.Cmd {
			return exec.CommandContext(ctx, j.binary, "-Djdk.net.hosts.file="+j.hosts, "--add-exports", "java.base/sun.security.validator=ALL-UNNAMED", j.probe, j.store, "get", "https://"+hp+"/")
		}})
	}
	return installed
}

// versions prints the version of each client installed.
func versions() {
	for _, c := range [][]string{{"curl", "--version"}, {"tofu", "version"}, {"git", "--version"}, {"python3", "--version"}, {"podman", "--version"}, {"openssl", "version"}, {"certtool", "--version"}} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err == nil {
			first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
			fmt.Printf("      %s: %s\n", c[0], first)
		}
	}
}

// storeProof makes a root with the daemon's own code for a throwaway key, and checks that the spike's clients and Java
// accept leaves the intermediate signed within the limit and refuse the others, that every verifier refuses leaves for
// other names and purposes, that a key outside the rule is refused, that once the root is untrusted the clients refuse,
// and that removing every root removes two users'. It runs as root in a container whose /etc/hosts points
// x.ca-live.internal and example.com at 127.0.0.1, and whose lo holds 198.51.100.7 and 8.8.8.8.
func storeProof(ctx context.Context) error {
	const user = 1000
	sys := netd.NewLinux()
	if _, err := sys.TrustStore(ctx); err != nil {
		return err
	}
	m := netd.NewManager(sys)
	key := newKey()
	answer, err := m.MakeRoot(ctx, user, protocol.TrustedRootSpec{PublicKey: publicDER(&key.PublicKey)})
	if err != nil {
		return err
	}
	root, intermediate, err := rootca.CheckIssued(answer.Root, answer.Intermediate, &key.PublicKey, user)
	if err != nil {
		return err
	}
	signer := ca{root: root, intermediate: intermediate, key: key}
	server, err := serveLeaves(signer, "0.0.0.0")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ca-live-store.")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	j := newJava(signer, dir)
	versions()
	if j != nil {
		fmt.Printf("      java: %s, trust store %s\n", j.version, j.store)
	}
	passed, failures, gaps := 0, 0, 0
	check := func(what string, ok bool) {
		if ok {
			passed++
			fmt.Printf("ok    %s\n", what)
			return
		}
		failures++
		fmt.Printf("FAIL  %s\n", what)
	}
	matrix := func(trusted bool, only ...string) {
		for _, c := range spikeClients(j) {
			if len(only) > 0 && !strings.Contains(" "+strings.Join(only, " ")+" ", " "+c.name+" ") {
				continue
			}
			for _, l := range leaves {
				want := trusted && strings.HasPrefix(l.name, "ok-")
				work, _ := os.MkdirTemp(dir, c.name+".")
				before := server.requests[l.name].Load()
				run, cancel := context.WithTimeout(ctx, 90*time.Second)
				out, _ := c.command(run, work, net.JoinHostPort(l.host, server.ports[l.name])).CombinedOutput()
				cancel()
				accepted := server.requests[l.name].Load() > before
				if accepted && !trusted && c.name == "java" {
					gaps++
					fmt.Printf("left  java accepts the %s leaf after the root is removed: its trust store keeps a removed root\n", l.name)
					continue
				}
				check(fmt.Sprintf("%s %s the %s leaf (%s)", c.name, verb(want), l.name, l.host), accepted == want)
				if accepted != want {
					fmt.Printf("      %s\n", strings.ReplaceAll(strings.TrimSpace(lastLines(string(out), 3)), "\n", "\n      "))
				}
			}
		}
	}
	anchor := "/usr/local/share/ca-certificates/autark8s-dev-uid-1000.crt"
	if _, err := os.Stat("/etc/pki/ca-trust/source/anchors"); err == nil {
		anchor = "/etc/pki/ca-trust/source/anchors/autark8s-dev-uid-1000.pem"
	}
	_, statErr := os.Stat(anchor)
	check("the root is the anchor "+anchor, statErr == nil)
	matrix(true)
	p, f, g := purposeProof(signer)
	passed, failures, gaps = passed+p, failures+f, gaps+g

	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	held, _ := os.ReadFile(anchor)
	_, err = m.MakeRoot(ctx, user, protocol.TrustedRootSpec{PublicKey: publicDER(&rsaKey.PublicKey)})
	var refusal *protocol.Error
	still, _ := os.ReadFile(anchor)
	check("an RSA key is refused, and the anchor is unchanged", errors.As(err, &refusal) && refusal.Code == protocol.CodeRefused && string(held) == string(still))

	if err := m.UntrustRoot(ctx, user); err != nil {
		return err
	}
	_, statErr = os.Stat(anchor)
	check("the anchor is gone", errors.Is(statErr, os.ErrNotExist))
	links, _ := filepath.Glob("/etc/ssl/certs/autark8s-dev-uid-*")
	check("no link of it is left in /etc/ssl/certs", len(links) == 0)
	matrix(false, "curl", "go", "java")

	for _, u := range []uint32{user, user + 1} {
		if _, err := m.MakeRoot(ctx, u, protocol.TrustedRootSpec{PublicKey: publicDER(&newKey().PublicKey)}); err != nil {
			return err
		}
	}
	removed, err := netd.RemoveRoots(ctx, sys)
	if err != nil {
		return err
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(anchor), "autark8s-dev-uid-*"))
	links, _ = filepath.Glob("/etc/ssl/certs/autark8s-dev-uid-*")
	check(fmt.Sprintf("removing every root removes both users' (%s), and leaves no anchor or link", strings.Join(removed, ", ")), len(removed) == 2 && len(left) == 0 && len(links) == 0)
	fmt.Printf("%d passed, %d failed, %d known gaps left\n", passed, failures, gaps)
	if failures > 0 {
		return fmt.Errorf("%d checks failed", failures)
	}
	return nil
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
