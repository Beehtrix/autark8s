// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// GitImage is Soft Serve v0.12.4, pinned by digest; the digest is of an amd64 image only.
const GitImage = "docker.io/charmcli/soft-serve@sha256:8f3b8b2d962cdb0fa6c2e7d669296a0a32a41db2cd097dea5b7b80706af6cb18"

// GitPort is the port the Git service listens on, on its namespace's first gateway.
const GitPort = 2222

// gitDataDir is where Soft Serve keeps its database, host key and repositories in its container.
const gitDataDir = "/soft-serve"

// gitHostKeyFile is the host key's file in the data folder, where Soft Serve reads it.
const gitHostKeyFile = "ssh/soft_serve_host_ed25519"

// gitReadyLimit bounds the wait for a started Git service to take the engine's admin key.
const gitReadyLimit = 15 * time.Second

// gitCommandLimit bounds one command the engine runs on a Git service.
const gitCommandLimit = 20 * time.Second

// GitServer is a Git service as the engine reaches it: its address, the host key it must show, and the admin key.
type GitServer struct {
	At      netip.AddrPort
	HostKey ssh.PublicKey
	Admin   ssh.Signer
}

// gitAddress is where a namespace's Git service listens: its first gateway, on the Git port.
func gitAddress(ns namespaceRecord) netip.AddrPort {
	return netip.AddrPortFrom(ns.Gateways[0].Addr(), GitPort)
}

// gitContainer runs Soft Serve on the service's data folder, over SSH alone, with the engine's admin key. Anonymous
// and keyless access are off from its first start: these settings override its database on every read.
func gitContainer(folder string, at netip.AddrPort, admin ssh.PublicKey) Container {
	return Container{
		Image:  GitImage,
		Mounts: []Mount{{Host: filepath.Join(folder, "data"), Path: gitDataDir}},
		Env: []string{
			"SOFT_SERVE_SSH_LISTEN_ADDR=" + at.String(),
			"SOFT_SERVE_SSH_PUBLIC_URL=ssh://" + at.String(),
			"SOFT_SERVE_HTTP_ENABLED=false",
			"SOFT_SERVE_GIT_ENABLED=false",
			"SOFT_SERVE_STATS_ENABLED=false",
			"SOFT_SERVE_ANON_ACCESS=no-access",
			"SOFT_SERVE_ALLOW_KEYLESS=false",
			"SOFT_SERVE_INITIAL_ADMIN_KEYS=" + authorizedKey(admin),
		},
		Command: []string{"/usr/local/bin/soft", "serve"},
	}
}

// authorizedKey is a public key's type and base64 body, as one line of authorized_keys without a comment.
func authorizedKey(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// newAdminSeed draws the seed of a Git service's admin key, an ed25519 key, in base64.
func newAdminSeed() string {
	seed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(seed)
	return base64.StdEncoding.EncodeToString(seed)
}

// adminSigner is the admin key a seed makes. Its failure never carries the seed.
func adminSigner(seed string) (ssh.Signer, error) {
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, fail(protocol.CodeInternal, "the record holds no valid admin key for the Git service")
	}
	return ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(raw))
}

// readGitHostKey reads the Git service's host key from its data folder; it fails with os.ErrNotExist when the folder
// lacks it.
func readGitHostKey(folder string) (ssh.PublicKey, error) {
	path := filepath.Join(folder, "data", gitHostKeyFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fail(protocol.CodeInternal, "the Git service's host key %s cannot be read: %v", path, err)
	}
	return signer.PublicKey(), nil
}

// gitHostKey reads the Git service's host key from its data folder, making it first when the folder lacks it.
func gitHostKey(folder string) (ssh.PublicKey, error) {
	key, err := readGitHostKey(folder)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	path := filepath.Join(folder, "data", gitHostKeyFile)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return nil, err
	}
	key, err = ssh.NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := writeFiles(filepath.Dir(path), map[string]string{
		filepath.Base(path):          string(pem.EncodeToMemory(block)),
		filepath.Base(path) + ".pub": authorizedKey(key) + "\n",
	}); err != nil {
		return nil, err
	}
	return key, nil
}

// knownHostsLine is the line of a known_hosts file for a Git service's address and host key.
func knownHostsLine(at netip.AddrPort, key ssh.PublicKey) string {
	return knownhosts.Line([]string{knownhosts.Normalize(at.String())}, key)
}

// GitConn is one SSH connection to a Git service as its admin; each command runs in a session of its own.
type GitConn interface {
	// Run runs one of Soft Serve's commands and answers what it printed; a failure carries what it printed on stderr.
	Run(ctx context.Context, command string) (string, error)
	Close() error
}

// sshGit is a GitConn over golang.org/x/crypto/ssh.
type sshGit struct {
	at     netip.AddrPort
	client *ssh.Client
}

// dialGit connects to a Git service as its admin, checking its host key.
func dialGit(ctx context.Context, server GitServer) (GitConn, error) {
	ctx, cancel := context.WithTimeout(ctx, gitCommandLimit)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", server.At.String())
	if err != nil {
		return nil, fail(protocol.CodeUnavailable, "the Git service on %s cannot be reached: %v", server.At, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	config := &ssh.ClientConfig{User: "admin", Auth: []ssh.AuthMethod{ssh.PublicKeys(server.Admin)}, HostKeyCallback: ssh.FixedHostKey(server.HostKey)}
	c, channels, requests, err := ssh.NewClientConn(conn, server.At.String(), config)
	if err != nil {
		_ = conn.Close()
		return nil, fail(protocol.CodeUnavailable, "the Git service on %s did not take the engine's admin key: %v", server.At, err)
	}
	return &sshGit{at: server.At, client: ssh.NewClient(c, channels, requests)}, nil
}

func (g *sshGit) Run(ctx context.Context, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitCommandLimit)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = g.client.Close() })
	defer stop()
	session, err := g.client.NewSession()
	if err != nil {
		return "", fail(protocol.CodeUnavailable, "the Git service on %s: %v", g.at, err)
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout, session.Stderr = &stdout, &stderr
	if err := session.Run(command); err != nil {
		said := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		if said == "" {
			said = err.Error()
		}
		return "", fail(protocol.CodeInternal, "the Git service on %s refused %q: %s", g.at, command, said)
	}
	return stdout.String(), nil
}

func (g *sshGit) Close() error { return g.client.Close() }

// withGit runs f on one connection to a Git service.
func (e *Engine) withGit(ctx context.Context, server GitServer, f func(run func(string) (string, error)) error) error {
	conn, err := e.services.Git(ctx, server)
	if err != nil {
		return err
	}
	defer conn.Close()
	return f(func(command string) (string, error) { return conn.Run(ctx, command) })
}

var (
	repositoryName = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)
	gitKeyName     = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// checkRepositoryName holds a repository's name to lower-case letters, digits, dots, hyphens and underscores.
func checkRepositoryName(name string) error {
	if len(name) > protocol.MaxRepositoryName || !repositoryName.MatchString(name) || strings.Contains(name, "..") || strings.HasSuffix(name, ".git") {
		return fail(protocol.CodeInvalid, "%q is not a repository's name: up to %d lower-case letters, digits, dots, hyphens and underscores, starting and ending with a letter or digit, not ending in .git",
			name, protocol.MaxRepositoryName)
	}
	return nil
}

// checkGitKeyName holds a Git key's name to up to 63 lower-case letters, digits and hyphens, starting with a letter.
func checkGitKeyName(name string) error {
	if !gitKeyName.MatchString(name) {
		return fail(protocol.CodeInvalid, "%q is not a Git key's name: up to 63 lower-case letters, digits and hyphens, starting with a letter and not ending with a hyphen", name)
	}
	return nil
}

// parseGitKey reads one public key, with no options, and answers its type and base64 body.
func parseGitKey(text string) (string, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(text))
	switch {
	case err != nil:
		return "", fail(protocol.CodeInvalid, "the Git key is not a public key, as a line of authorized_keys: %v", err)
	case len(options) > 0:
		return "", fail(protocol.CodeInvalid, "the Git key carries options (%s): give the key alone", strings.Join(options, ","))
	case len(bytes.TrimSpace(rest)) > 0:
		return "", fail(protocol.CodeInvalid, "the Git key is more than one key: give one")
	}
	return authorizedKey(key), nil
}

// gitUser is the Soft Serve user that holds a key: its access, then its name.
func gitUser(k gitKeyRecord) string {
	return string(k.Access)[:1] + "-" + k.Name
}

// gitAdmin is the name of Soft Serve's first admin, the engine's admin key.
const gitAdmin = "admin"

// ownsRepositories is what Soft Serve says when it refuses to delete a user who owns a repository.
const ownsRepositories = "user still owns repositories"

// collabLevel is Soft Serve's level for a key's access.
func collabLevel(access protocol.GitAccess) string {
	if access == protocol.GitWrite {
		return "read-write"
	}
	return "read-only"
}

// outputLines are the lines a command printed, trimmed, without empty ones.
func outputLines(out string) []string {
	var lines []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// heldKeys are the public keys `user info` prints for a user.
func heldKeys(out string) []string {
	_, keys, _ := strings.Cut(out, "Public keys:")
	return outputLines(keys)
}

// syncGit brings a running Git service in line with the record, over one connection, changing only what differs.
func (e *Engine) syncGit(ctx context.Context, server GitServer, namespace string) error {
	keys, err := e.store.gitKeys(ctx, namespace)
	if err != nil {
		return err
	}
	repositories, err := e.store.repositories(ctx, namespace)
	if err != nil {
		return err
	}
	var forgotten, made []string
	err = e.withGit(ctx, server, func(run func(string) (string, error)) error {
		wanted := map[string]gitKeyRecord{}
		for _, k := range keys {
			wanted[gitUser(k)] = k
		}
		if err := syncGitUsers(run, wanted); err != nil {
			return err
		}
		forgotten, made, err = syncGitRepositories(run, repositories, keys)
		return err
	})
	if err != nil {
		return err
	}
	return e.store.inTx(ctx, func(tx storeTx) error {
		for _, name := range forgotten {
			if err := tx.removeRepository(ctx, namespace, name); err != nil {
				return err
			}
		}
		for _, name := range made {
			if err := tx.putRepository(ctx, namespace, name, repositoryAdded); err != nil {
				return err
			}
		}
		return nil
	})
}

// syncGitUsers keeps each recorded key's user with that key alone, and drops every other user but the admin first.
func syncGitUsers(run func(string) (string, error), wanted map[string]gitKeyRecord) error {
	out, err := run("user list")
	if err != nil {
		return err
	}
	users := slices.DeleteFunc(outputLines(out), func(user string) bool { return user == gitAdmin })
	slices.SortStableFunc(users, func(a, b string) int {
		_, wa := wanted[a]
		_, wb := wanted[b]
		switch {
		case !wa && wb:
			return -1
		case wa && !wb:
			return 1
		}
		return 0
	})
	kept := map[string]bool{}
	for _, user := range users {
		info, err := run("user info " + user)
		if err != nil {
			return err
		}
		held := heldKeys(info)
		k, ok := wanted[user]
		if !ok || !slices.Contains(held, k.Key) {
			if err := dropGitUser(run, user, held, ok); err != nil {
				return err
			}
			continue
		}
		for _, key := range held {
			if key != k.Key {
				if _, err := run(fmt.Sprintf("user remove-pubkey %s '%s'", user, key)); err != nil {
					return err
				}
			}
		}
		kept[user] = true
	}
	for _, user := range slices.Sorted(maps.Keys(wanted)) {
		if !kept[user] {
			if _, err := run(fmt.Sprintf("user create %s -k '%s'", user, wanted[user].Key)); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropGitUser takes every key from a user and deletes it; one owning a repository stays keyless, renamed if wanted.
func dropGitUser(run func(string) (string, error), user string, held []string, nameWanted bool) error {
	for _, key := range held {
		if _, err := run(fmt.Sprintf("user remove-pubkey %s '%s'", user, key)); err != nil {
			return err
		}
	}
	_, err := run("user delete " + user)
	if err == nil || !strings.Contains(err.Error(), ownsRepositories) {
		return err
	}
	if nameWanted {
		_, err = run("user set-username " + user + " removed-" + strings.ToLower(rand.Text()))
		return err
	}
	return nil
}

// syncGitRepositories makes, deletes and sets recorded repositories private with the record's collaborators; it
// answers those to forget and those now made. One still being added that Soft Serve holds as public was made by a push.
func syncGitRepositories(run func(string) (string, error), repositories []repositoryRecord, keys []gitKeyRecord) (forgotten, made []string, err error) {
	out, err := run("repo list --all")
	if err != nil {
		return nil, nil, err
	}
	held := outputLines(out)
	for _, r := range repositories {
		exists := slices.Contains(held, r.Name)
		switch {
		case r.State == repositoryRemoving:
			if exists {
				if _, err := run("repo delete " + r.Name); err != nil {
					return nil, nil, err
				}
			}
			forgotten = append(forgotten, r.Name)
			continue
		case !exists:
			if _, err := run("repo create " + r.Name + " -p"); err != nil {
				return nil, nil, err
			}
		default:
			out, err := run("repo private " + r.Name)
			if err != nil {
				return nil, nil, err
			}
			switch {
			case strings.TrimSpace(out) == "true":
			case r.State == repositoryAdding:
				forgotten = append(forgotten, r.Name)
				continue
			default:
				if _, err := run("repo private " + r.Name + " true"); err != nil {
					return nil, nil, err
				}
			}
		}
		if r.State == repositoryAdding {
			made = append(made, r.Name)
		}
		out, err := run("repo collab list " + r.Name)
		if err != nil {
			return nil, nil, err
		}
		for _, user := range outputLines(out) {
			if _, err := run("repo collab remove " + r.Name + " " + user); err != nil {
				return nil, nil, err
			}
		}
		for _, k := range keys {
			if _, err := run("repo collab add " + r.Name + " " + gitUser(k) + " " + collabLevel(k.Access)); err != nil {
				return nil, nil, err
			}
		}
	}
	return forgotten, made, nil
}

// gitReady waits until a started Git service takes the engine's admin key.
func (e *Engine) gitReady(ctx context.Context, server GitServer) error {
	ctx, cancel := context.WithTimeout(ctx, gitReadyLimit)
	defer cancel()
	for {
		err := e.withGit(ctx, server, func(run func(string) (string, error)) error {
			_, err := run("user list")
			return err
		})
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return reworded(err, func(message string) string {
				return fmt.Sprintf("the Git service did not take the engine's admin key on %s within %s: %s", server.At, gitReadyLimit, message)
			})
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// gitServer is how the engine reaches a namespace's Git service, its host key made when its folder lacks one.
func (e *Engine) gitServer(ns namespaceRecord, rec serviceRecord) (GitServer, error) {
	hostKey, err := gitHostKey(e.services.folder(ns.Name, protocol.ServiceGit))
	if err != nil {
		return GitServer{}, err
	}
	admin, err := adminSigner(rec.Secret)
	if err != nil {
		return GitServer{}, err
	}
	return GitServer{At: gitAddress(ns), HostKey: hostKey, Admin: admin}, nil
}

// gitUp starts or restarts a namespace's Git service and syncs it; a failure stops the unit and is recorded.
func (e *Engine) gitUp(ctx context.Context, ns namespaceRecord, restart bool) error {
	failure, err := e.gitComeUp(ctx, ns, restart)
	return errors.Join(failure, err)
}

// gitComeUp is gitUp's two outcomes apart: why the service did not come up, and a failure to record it.
func (e *Engine) gitComeUp(ctx context.Context, ns namespaceRecord, restart bool) (failure, err error) {
	if failure = e.gitStart(ctx, ns, restart); failure != nil {
		failure = errors.Join(failure, e.services.Containers.Stop(ctx, serviceUnit(ns.Name, protocol.ServiceGit)))
	}
	return failure, e.store.inTx(ctx, func(tx storeTx) error {
		return tx.setServiceFailed(ctx, ns.Name, protocol.ServiceGit, failure != nil)
	})
}

// gitStart is gitUp without recording its failure.
func (e *Engine) gitStart(ctx context.Context, ns namespaceRecord, restart bool) error {
	rec, found, err := e.store.service(ctx, ns.Name, protocol.ServiceGit)
	if err != nil {
		return err
	}
	if !found {
		rec = serviceRecord{Namespace: ns.Name, Kind: protocol.ServiceGit, Secret: newAdminSeed()}
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.insertService(ctx, rec) }); err != nil {
			return err
		}
	}
	present, err := e.services.Containers.Present(ctx, GitImage)
	if err != nil {
		return err
	}
	if !present {
		return fail(protocol.CodeUnavailable, "the Git service's image %s is not on this workstation: run autark8s-dev service start git --namespace %s, which pulls it",
			GitImage, ns.Name)
	}
	server, err := e.gitServer(ns, rec)
	if err != nil {
		return err
	}
	unit := serviceUnit(ns.Name, protocol.ServiceGit)
	state, err := e.serviceState(ctx, unit)
	if err != nil {
		return err
	}
	running := state == protocol.ServiceRunning
	if state == protocol.ServiceStarting {
		// systemd is starting it again after a failure: it is used once it takes the admin key, and started afresh when it does not.
		if running = e.gitReady(ctx, server) == nil; !running {
			if err := e.services.Containers.Stop(ctx, unit); err != nil {
				return err
			}
		}
	}
	if running && restart {
		if err := e.services.Containers.Stop(ctx, unit); err != nil {
			return err
		}
		running = false
	}
	if !running {
		if err := e.services.Free(server.At); err != nil {
			return err
		}
		folder := e.services.folder(ns.Name, protocol.ServiceGit)
		if err := e.services.Containers.Start(ctx, unit, gitContainer(folder, server.At, server.Admin.PublicKey())); err != nil {
			return errors.Join(err, e.services.Containers.Stop(ctx, unit))
		}
		if err := e.gitReady(ctx, server); err != nil {
			return errors.Join(reworded(err, func(message string) string {
				return message + ": journalctl --user -u " + unit + " says why"
			}), e.services.Containers.Stop(ctx, unit))
		}
	}
	if err := e.syncGit(ctx, server, ns.Name); err != nil {
		return errors.Join(reworded(err, func(message string) string {
			return fmt.Sprintf("namespace %s's Git service did not take its keys and repositories, and is stopped: %s", ns.Name, message)
		}), e.services.Containers.Stop(ctx, unit))
	}
	return nil
}

// gitUpWhenRecorded brings a namespace's Git service up when it records one, failing only to record its failure.
func (e *Engine) gitUpWhenRecorded(ctx context.Context, ns namespaceRecord, restart bool) error {
	_, found, err := e.store.service(ctx, ns.Name, protocol.ServiceGit)
	if err != nil || !found {
		return err
	}
	_, err = e.gitComeUp(ctx, ns, restart)
	return err
}

// applyGit syncs a namespace's Git service with its record when the service runs.
func (e *Engine) applyGit(ctx context.Context, ns namespaceRecord, rec serviceRecord) error {
	state, err := e.serviceState(ctx, serviceUnit(ns.Name, protocol.ServiceGit))
	if err != nil || state != protocol.ServiceRunning {
		return err
	}
	server, err := e.gitServer(ns, rec)
	if err != nil {
		return err
	}
	return e.syncGit(ctx, server, ns.Name)
}

// gitNotApplied rewords a failure to sync a namespace's Git service after a change the record holds.
func gitNotApplied(err error, recorded, namespace string) error {
	return reworded(err, func(message string) string {
		return fmt.Sprintf("%s, but namespace %s's Git service did not take it: %s. To finish, run the same command again", recorded, namespace, message)
	})
}

// gitRequest reads the namespace a repository or key request names, and its Git service's record.
func (e *Engine) gitRequest(ctx context.Context, name string) (namespaceRecord, serviceRecord, error) {
	ns, err := e.recorded(ctx, name)
	if err != nil {
		return namespaceRecord{}, serviceRecord{}, err
	}
	rec, err := e.recordedService(ctx, name, protocol.ServiceGit)
	return ns, rec, err
}

// repositoryURL is where a client reaches a repository of a namespace's Git service.
func repositoryURL(ns namespaceRecord, name string) string {
	return "ssh://git@" + gitAddress(ns).String() + "/" + name + ".git"
}

// repositoryList is a namespace's repositories, without those being removed.
func (e *Engine) repositoryList(ctx context.Context, ns namespaceRecord) ([]protocol.Repository, error) {
	records, err := e.store.repositories(ctx, ns.Name)
	if err != nil {
		return nil, err
	}
	out := []protocol.Repository{}
	for _, r := range records {
		if r.State != repositoryRemoving {
			out = append(out, protocol.Repository{Name: r.Name, URL: repositoryURL(ns, r.Name)})
		}
	}
	return out, nil
}

// Repositories lists the repositories of a namespace's Git service.
func (e *Engine) Repositories(ctx context.Context, name string) ([]protocol.Repository, error) {
	ns, _, err := e.gitRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	return e.repositoryList(ctx, ns)
}

// AddRepository records a repository of a namespace's running Git service, refusing a name a key pushed, and makes it.
func (e *Engine) AddRepository(ctx context.Context, name, repository string) ([]protocol.Repository, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := checkRepositoryName(repository); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, rec, err := e.gitRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	records, err := e.store.repositories(ctx, name)
	if err != nil {
		return nil, err
	}
	if slices.Contains(records, repositoryRecord{Name: repository, State: repositoryAdded}) {
		return e.repositoryList(ctx, ns)
	}
	state, err := e.serviceState(ctx, serviceUnit(name, protocol.ServiceGit))
	if err != nil {
		return nil, err
	}
	if state != protocol.ServiceRunning {
		return nil, fail(protocol.CodeConflict, "namespace %s's Git service does not run, and a repository is added only to a running one: start it with autark8s-dev service start git --namespace %s, then add %s again",
			name, name, repository)
	}
	server, err := e.gitServer(ns, rec)
	if err != nil {
		return nil, err
	}
	if slices.Contains(records, repositoryRecord{Name: repository, State: repositoryRemoving}) {
		if err := e.syncGit(ctx, server, name); err != nil {
			return nil, err
		}
	}
	if !slices.Contains(records, repositoryRecord{Name: repository, State: repositoryAdding}) {
		var held bool
		err = e.withGit(ctx, server, func(run func(string) (string, error)) error {
			out, err := run("repo list --all")
			held = slices.Contains(outputLines(out), repository)
			return err
		})
		if err != nil {
			return nil, err
		}
		if held {
			return nil, takenByPush(ns, repository)
		}
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.putRepository(ctx, name, repository, repositoryAdding) }); err != nil {
			return nil, err
		}
	}
	if err := e.applyGit(ctx, ns, rec); err != nil {
		return nil, gitNotApplied(err, "repository "+repository+" is recorded", name)
	}
	listed, err := e.repositoryList(ctx, ns)
	if err == nil && !slices.ContainsFunc(listed, func(r protocol.Repository) bool { return r.Name == repository }) {
		return nil, takenByPush(ns, repository)
	}
	return listed, err
}

// takenByPush refuses a repository's name that a registered key took by pushing to it.
func takenByPush(ns namespaceRecord, repository string) error {
	return fail(protocol.CodeConflict, "repository %s of namespace %s is taken in its Git service by a repository a registered key made by pushing: choose another name. "+
		"That key, while it is registered, can delete it with ssh -p %d git@%s repo delete %s; otherwise only autark8s-dev service rm git --namespace %s frees the name, removing every repository of the service",
		repository, ns.Name, GitPort, gitAddress(ns).Addr(), repository, ns.Name)
}

// RemoveRepository removes a repository and its history from a namespace's Git service: marked as being removed, it is
// deleted by a running service and then forgotten, so a removal cut off is finished by the next sync; a stopped
// service deletes it as it starts. A repository the namespace does not hold is removed.
func (e *Engine) RemoveRepository(ctx context.Context, name, repository string) ([]protocol.Repository, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := checkRepositoryName(repository); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, rec, err := e.gitRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	records, err := e.store.repositories(ctx, name)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(records, func(r repositoryRecord) bool { return r.Name == repository }) {
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.putRepository(ctx, name, repository, repositoryRemoving) }); err != nil {
			return nil, err
		}
	}
	if err := e.applyGit(ctx, ns, rec); err != nil {
		return nil, gitNotApplied(err, "repository "+repository+" is marked as removed", name)
	}
	return e.repositoryList(ctx, ns)
}

// gitKeyList is a namespace's Git keys.
func (e *Engine) gitKeyList(ctx context.Context, name string) ([]protocol.GitKey, error) {
	records, err := e.store.gitKeys(ctx, name)
	if err != nil {
		return nil, err
	}
	out := []protocol.GitKey{}
	for _, k := range records {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k.Key))
		if err != nil {
			return nil, err
		}
		out = append(out, protocol.GitKey{Name: k.Name, Key: k.Key, Access: k.Access, Fingerprint: ssh.FingerprintSHA256(key)})
	}
	return out, nil
}

// GitKeys lists the keys of a namespace's Git service.
func (e *Engine) GitKeys(ctx context.Context, name string) ([]protocol.GitKey, error) {
	if _, _, err := e.gitRequest(ctx, name); err != nil {
		return nil, err
	}
	return e.gitKeyList(ctx, name)
}

// AddGitKey registers a key with a namespace's Git service, for every repository of the namespace, and has a running
// service take it; a stopped one takes it as it starts. The same key of the same name and access is answered as it
// is; another key or access under a held name, and a key held under another name, are refused.
func (e *Engine) AddGitKey(ctx context.Context, name, keyName string, spec protocol.GitKeySpec) ([]protocol.GitKey, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := checkGitKeyName(keyName); err != nil {
		return nil, err
	}
	if spec.Access != protocol.GitRead && spec.Access != protocol.GitWrite {
		return nil, fail(protocol.CodeInvalid, "%q is not a Git key's access: read or write", spec.Access)
	}
	key, err := parseGitKey(spec.Key)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, rec, err := e.gitRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	records, err := e.store.gitKeys(ctx, name)
	if err != nil {
		return nil, err
	}
	asked := gitKeyRecord{Name: keyName, Key: key, Access: spec.Access}
	held := slices.Contains(records, asked)
	for _, k := range records {
		switch {
		case k == asked:
		case k.Name == keyName:
			return nil, fail(protocol.CodeConflict, "namespace %s holds a Git key named %s, with another key or access: remove it first with autark8s-dev git-key rm %s --namespace %s",
				name, keyName, keyName, name)
		case k.Key == key:
			return nil, fail(protocol.CodeConflict, "namespace %s holds this key already, as the Git key %s", name, k.Name)
		}
	}
	if !held {
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.insertGitKey(ctx, name, asked) }); err != nil {
			return nil, err
		}
	}
	if err := e.applyGit(ctx, ns, rec); err != nil {
		return nil, gitNotApplied(err, "Git key "+keyName+" is recorded", name)
	}
	return e.gitKeyList(ctx, name)
}

// RemoveGitKey removes a key from a namespace's Git service, from the record first, and has a running service drop
// it; a stopped one drops it as it starts. A key the namespace does not hold is removed.
func (e *Engine) RemoveGitKey(ctx context.Context, name, keyName string) ([]protocol.GitKey, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := checkGitKeyName(keyName); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, rec, err := e.gitRequest(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.removeGitKey(ctx, name, keyName) }); err != nil {
		return nil, err
	}
	if err := e.applyGit(ctx, ns, rec); err != nil {
		return nil, reworded(err, func(message string) string {
			return fmt.Sprintf("Git key %s is removed from the record, but namespace %s's Git service still has it: %s. To finish, run the same command again, or stop the service with autark8s-dev service stop git --namespace %s",
				keyName, name, message, name)
		})
	}
	return e.gitKeyList(ctx, name)
}
