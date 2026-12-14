// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// gitLevels are Soft Serve's access levels, lowest first.
var gitLevels = []string{"no-access", "read-only", "read-write", "admin-access"}

func levelRank(level string) int { return slices.Index(gitLevels, level) }

// fakeUser is a Soft Serve user: a name it may change, and its keys.
type fakeUser struct {
	name string
	keys []string
}

// fakeRepo is a Soft Serve repository: its owner's id, 0 for the admin, whether it is private, whether it holds a
// commit, and its collaborators' levels by user id.
type fakeRepo struct {
	owner         int
	private       bool
	committed     bool
	collaborators map[int]string
}

// fakeSoftServe is one Soft Serve's data, kept by its data folder as the real one keeps its database there, so a
// folder removed starts empty, and what its running container was started with.
type fakeSoftServe struct {
	// admins are the keys of SOFT_SERVE_INITIAL_ADMIN_KEYS at its first start.
	admins []string
	users  map[int]*fakeUser
	nextID int
	repos  map[string]*fakeRepo
	// anon and keyless are what its running container was started with; a new Soft Serve lets anyone read.
	anon    string
	keyless bool
	hostKey string
}

func (s *fakeSoftServe) byName(name string) (int, *fakeUser) {
	for id, u := range s.users {
		if u.name == name {
			return id, u
		}
	}
	return 0, nil
}

func (s *fakeSoftServe) byKey(key string) (int, *fakeUser) {
	for id, u := range s.users {
		if slices.Contains(u.keys, key) {
			return id, u
		}
	}
	return 0, nil
}

func (s *fakeSoftServe) nameOf(id int) string {
	if id == 0 {
		return gitAdmin
	}
	return s.users[id].name
}

// levelOf is a user's level on a repository, as Soft Serve's accessLevel decides it; a nil user is a client no user
// holds the key of.
func (s *fakeSoftServe) levelOf(id int, user *fakeUser, repository string) string {
	r, ok := s.repos[repository]
	switch {
	case !ok && user != nil:
		return "read-write"
	case !ok:
		return s.anon
	case user != nil && r.owner == id:
		return "admin-access"
	}
	if level, ok := r.collaborators[id]; ok && user != nil {
		if !r.private && levelRank(s.anon) > levelRank(level) {
			return s.anon
		}
		return level
	}
	switch {
	case r.private:
		return "no-access"
	case user == nil:
		return s.anon
	}
	return "read-only"
}

// fakeGit is Soft Serve as the engine and a key's holder reach it: one per data folder, reached at the address its
// running container listens on.
type fakeGit struct {
	mu        sync.Mutex
	data      map[string]*fakeSoftServe
	listening map[netip.AddrPort]*fakeSoftServe
	units     map[string]netip.AddrPort
	// commands are the engine's commands run, in order.
	commands []string
	// cutAfter, when above zero, counts down the engine's commands still answered; the command it reaches zero on is
	// cut off before it runs, as by a dropped connection.
	cutAfter int
}

func newFakeGit() *fakeGit {
	return &fakeGit{data: map[string]*fakeSoftServe{}, listening: map[netip.AddrPort]*fakeSoftServe{}, units: map[string]netip.AddrPort{}}
}

// start runs a Soft Serve container: its data made on the first start, its host key read from the data folder.
func (g *fakeGit) start(unit string, ct Container) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	folder := ct.Mounts[0].Host
	env := map[string]string{}
	for _, variable := range ct.Env {
		name, value, _ := strings.Cut(variable, "=")
		env[name] = value
	}
	s, ok := g.data[folder]
	if _, err := os.Stat(filepath.Join(folder, "soft-serve.db")); err != nil {
		ok = false
		if err := os.WriteFile(filepath.Join(folder, "soft-serve.db"), nil, 0o600); err != nil {
			return err
		}
	}
	if !ok {
		s = &fakeSoftServe{users: map[int]*fakeUser{}, nextID: 1, repos: map[string]*fakeRepo{}}
		if env["SOFT_SERVE_INITIAL_ADMIN_KEYS"] != "" {
			s.admins = strings.Split(env["SOFT_SERVE_INITIAL_ADMIN_KEYS"], "\n")
		}
		g.data[folder] = s
	}
	s.anon, s.keyless = "read-only", true
	if level, ok := env["SOFT_SERVE_ANON_ACCESS"]; ok {
		s.anon = level
	}
	if keyless, ok := env["SOFT_SERVE_ALLOW_KEYLESS"]; ok {
		s.keyless = keyless == "true"
	}
	raw, err := os.ReadFile(filepath.Join(folder, gitHostKeyFile+".pub"))
	if err != nil {
		return err
	}
	s.hostKey = strings.TrimSpace(string(raw))
	at, err := netip.ParseAddrPort(env["SOFT_SERVE_SSH_LISTEN_ADDR"])
	if err != nil {
		return err
	}
	g.listening[at] = s
	g.units[unit] = at
	return nil
}

func (g *fakeGit) stop(unit string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if at, ok := g.units[unit]; ok {
		delete(g.listening, at)
		delete(g.units, unit)
	}
}

func (g *fakeGit) reboot() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.listening = map[netip.AddrPort]*fakeSoftServe{}
	g.units = map[string]netip.AddrPort{}
}

// words splits a command as Soft Serve's shell does, single quotes keeping spaces.
func words(command string) []string {
	var out []string
	var word strings.Builder
	quoted, any := false, false
	for _, r := range command {
		switch {
		case r == '\'':
			quoted, any = !quoted, true
		case r == ' ' && !quoted:
			if any {
				out = append(out, word.String())
			}
			word.Reset()
			any = false
		default:
			word.WriteRune(r)
			any = true
		}
	}
	if any {
		out = append(out, word.String())
	}
	return out
}

// fakeGitConn is the engine's connection to a fake Soft Serve.
type fakeGitConn struct {
	g  *fakeGit
	at netip.AddrPort
}

// dial connects as the admin, checking the host key and the admin key as the real one does.
func (g *fakeGit) dial(_ context.Context, server GitServer) (GitConn, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.listening[server.At]
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("the Git service on %s cannot be reached: connection refused", server.At)}
	}
	if authorizedKey(server.HostKey) != s.hostKey {
		return nil, fmt.Errorf("ssh: host key mismatch")
	}
	if !slices.Contains(s.admins, authorizedKey(server.Admin.PublicKey())) {
		return nil, fmt.Errorf("ssh: unable to authenticate")
	}
	return &fakeGitConn{g: g, at: server.At}, nil
}

func (c *fakeGitConn) Close() error { return nil }

func (c *fakeGitConn) Run(_ context.Context, command string) (string, error) {
	g := c.g
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.listening[c.at]
	if !ok {
		return "", &protocol.Error{Code: protocol.CodeUnavailable, Message: "the Git service: connection reset by peer"}
	}
	if g.cutAfter > 0 {
		if g.cutAfter--; g.cutAfter == 0 {
			return "", &protocol.Error{Code: protocol.CodeUnavailable, Message: "the Git service: connection reset by peer"}
		}
	}
	g.commands = append(g.commands, command)
	out, err := s.admin(words(command))
	if err != nil {
		return "", &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("the Git service refused %q: Error: %v", command, err)}
	}
	return out, nil
}

// admin answers a command of the admin's as Soft Serve does: it refuses what exists or is missing.
func (s *fakeSoftServe) admin(w []string) (string, error) {
	switch {
	case slices.Equal(w, []string{"user", "list"}):
		names := []string{gitAdmin}
		for _, u := range s.users {
			names = append(names, u.name)
		}
		slices.Sort(names)
		return lined(names), nil
	case len(w) == 3 && w[0] == "user" && w[1] == "info":
		_, u := s.byName(w[2])
		if u == nil {
			return "", fmt.Errorf("user not found")
		}
		var keys []string
		for _, k := range u.keys {
			keys = append(keys, "  "+k)
		}
		return fmt.Sprintf("Username: %s\nAdmin: false\nPublic keys:\n%s", u.name, lined(keys)), nil
	case len(w) == 5 && w[0] == "user" && w[1] == "create" && w[3] == "-k":
		if _, u := s.byName(w[2]); u != nil || w[2] == gitAdmin {
			return "", fmt.Errorf("user already exists")
		}
		if _, u := s.byKey(w[4]); u != nil {
			return "", fmt.Errorf("duplicate key value violates table constraint")
		}
		s.users[s.nextID] = &fakeUser{name: w[2], keys: []string{w[4]}}
		s.nextID++
		return "", nil
	case len(w) == 3 && w[0] == "user" && w[1] == "delete":
		id, u := s.byName(w[2])
		if u == nil {
			return "", fmt.Errorf("user not found")
		}
		var owned []string
		for name, r := range s.repos {
			if r.owner == id {
				owned = append(owned, name)
			}
		}
		if len(owned) > 0 {
			slices.Sort(owned)
			return "", fmt.Errorf("%s; delete them first: %s", ownsRepositories, strings.Join(owned, ", "))
		}
		delete(s.users, id)
		for _, r := range s.repos {
			delete(r.collaborators, id)
		}
		return "", nil
	case len(w) == 4 && w[0] == "user" && w[1] == "remove-pubkey":
		_, u := s.byName(w[2])
		if u == nil {
			return "", fmt.Errorf("user not found")
		}
		u.keys = slices.DeleteFunc(u.keys, func(k string) bool { return k == w[3] })
		return "", nil
	case len(w) == 4 && w[0] == "user" && w[1] == "set-username":
		return "", s.rename(w[2], w[3])
	case slices.Equal(w, []string{"repo", "list", "--all"}):
		return lined(slices.Sorted(maps.Keys(s.repos))), nil
	case len(w) == 4 && w[0] == "repo" && w[1] == "create" && w[3] == "-p":
		if _, ok := s.repos[w[2]]; ok {
			return "", fmt.Errorf("repository already exists")
		}
		s.repos[w[2]] = &fakeRepo{private: true, collaborators: map[int]string{}}
		return "", nil
	case len(w) == 3 && w[0] == "repo" && w[1] == "info":
		r, ok := s.repos[w[2]]
		switch {
		case !ok:
			return "", fmt.Errorf("repository not found")
		case !r.committed:
			return "", fmt.Errorf("reference does not exist")
		}
		return fmt.Sprintf("Repository: %s\nPrivate: %t\nOwner: %s\n", w[2], r.private, s.nameOf(r.owner)), nil
	case len(w) == 4 && w[0] == "repo" && w[1] == "private":
		r, ok := s.repos[w[2]]
		if !ok {
			return "", fmt.Errorf("repository not found")
		}
		r.private = w[3] == "true"
		return "", nil
	case len(w) == 3 && w[0] == "repo" && w[1] == "private":
		r, ok := s.repos[w[2]]
		if !ok {
			return "", fmt.Errorf("repository not found")
		}
		return fmt.Sprintf("%t\n", r.private), nil
	case len(w) == 3 && w[0] == "repo" && w[1] == "delete":
		if _, ok := s.repos[w[2]]; !ok {
			return "", fmt.Errorf("repository not found")
		}
		delete(s.repos, w[2])
		return "", nil
	case len(w) == 4 && w[0] == "repo" && w[1] == "collab" && w[2] == "list":
		r, ok := s.repos[w[3]]
		if !ok {
			return "", fmt.Errorf("repository not found")
		}
		var names []string
		for id := range r.collaborators {
			names = append(names, s.nameOf(id))
		}
		slices.Sort(names)
		return lined(names), nil
	case len(w) == 6 && w[0] == "repo" && w[1] == "collab" && w[2] == "add":
		return "", s.collabAdd(w[3], w[4], w[5])
	case len(w) == 5 && w[0] == "repo" && w[1] == "collab" && w[2] == "remove":
		return "", s.collabRemove(w[3], w[4])
	}
	return "", fmt.Errorf("unknown command")
}

func (s *fakeSoftServe) rename(from, to string) error {
	_, u := s.byName(from)
	if u == nil {
		return fmt.Errorf("user not found")
	}
	if _, taken := s.byName(to); taken != nil || to == gitAdmin {
		return fmt.Errorf("user already exists")
	}
	u.name = to
	return nil
}

func (s *fakeSoftServe) collabAdd(repository, user, level string) error {
	r, ok := s.repos[repository]
	id, u := s.byName(user)
	if !ok || u == nil {
		return fmt.Errorf("repository or user not found")
	}
	if _, ok := r.collaborators[id]; ok {
		return fmt.Errorf("duplicate key value violates table constraint")
	}
	r.collaborators[id] = level
	return nil
}

func (s *fakeSoftServe) collabRemove(repository, user string) error {
	r, ok := s.repos[repository]
	id, u := s.byName(user)
	if !ok || u == nil {
		return fmt.Errorf("repository or user not found")
	}
	if _, ok := r.collaborators[id]; !ok {
		return fmt.Errorf("collaborator not found")
	}
	delete(r.collaborators, id)
	return nil
}

func lined(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// as runs a command as the holder of a key, with the checks Soft Serve makes for a user that is not an admin:
// set-username, pubkey add, and repo private, repo rename and repo collab add or remove, which need read-write on the
// repository; collab grants no more than the caller holds.
func (g *fakeGit) as(at netip.AddrPort, key, command string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.listening[at]
	if !ok {
		return fmt.Errorf("connection refused")
	}
	id, u := s.byKey(key)
	if u == nil {
		return fmt.Errorf("unauthorized")
	}
	w := words(command)
	switch {
	case len(w) == 2 && w[0] == "set-username":
		return s.rename(u.name, w[1])
	case len(w) == 3 && w[0] == "pubkey" && w[1] == "add":
		if _, held := s.byKey(w[2]); held != nil {
			return fmt.Errorf("duplicate key value violates table constraint")
		}
		u.keys = append(u.keys, w[2])
		return nil
	case len(w) == 4 && w[0] == "repo" && (w[1] == "private" || w[1] == "rename"):
		r, exists := s.repos[w[2]]
		if !exists || levelRank(s.levelOf(id, u, w[2])) < levelRank("read-write") {
			return fmt.Errorf("unauthorized")
		}
		if w[1] == "private" {
			r.private = w[3] == "true"
			return nil
		}
		if _, taken := s.repos[w[3]]; taken {
			return fmt.Errorf("repository already exists")
		}
		delete(s.repos, w[2])
		s.repos[w[3]] = r
		return nil
	case len(w) >= 5 && w[0] == "repo" && w[1] == "collab" && (w[2] == "add" || w[2] == "remove"):
		caller := s.levelOf(id, u, w[3])
		if _, exists := s.repos[w[3]]; !exists || levelRank(caller) < levelRank("read-write") {
			return fmt.Errorf("unauthorized")
		}
		if target, t := s.byName(w[4]); t != nil {
			if current, ok := s.repos[w[3]].collaborators[target]; ok && levelRank(current) > levelRank(caller) {
				return fmt.Errorf("cannot change access above your own access level")
			}
		}
		if w[2] == "remove" {
			return s.collabRemove(w[3], w[4])
		}
		if len(w) != 6 || levelRank(w[5]) > levelRank(caller) {
			return fmt.Errorf("cannot change access above your own access level")
		}
		return s.collabAdd(w[3], w[4], w[5])
	}
	return fmt.Errorf("unknown command")
}

// level is what a client gets on a repository of the Soft Serve at an address, by its key, which may be empty for a
// client with none. No running service gives no access.
func (g *fakeGit) level(at netip.AddrPort, key, repository string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.listening[at]
	if !ok {
		return "no-access"
	}
	if slices.Contains(s.admins, key) {
		return "admin-access"
	}
	if key == "" && !s.keyless {
		return "no-access"
	}
	id, u := s.byKey(key)
	return s.levelOf(id, u, repository)
}

// canRead says whether a client with a key, or none, clones a repository that exists.
func (g *fakeGit) canRead(at netip.AddrPort, key, repository string) bool {
	return slices.Contains(g.repositories(at), repository) && levelRank(g.level(at, key, repository)) >= levelRank("read-only")
}

// canWrite says whether a client with a key, or none, pushes to a repository, which makes one that does not exist.
func (g *fakeGit) canWrite(at netip.AddrPort, key, repository string) bool {
	return levelRank(g.level(at, key, repository)) >= levelRank("read-write")
}

// push pushes to a repository as the holder of a key: one that does not exist is made, public and owned by the key's
// user, as Soft Serve makes it.
func (g *fakeGit) push(at netip.AddrPort, key, repository string) bool {
	if !g.canWrite(at, key, repository) {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.listening[at]
	if _, ok := s.repos[repository]; !ok {
		id, _ := s.byKey(key)
		s.repos[repository] = &fakeRepo{owner: id, collaborators: map[int]string{}}
	}
	s.repos[repository].committed = true
	return true
}

// repositories are the repositories the Soft Serve at an address holds.
func (g *fakeGit) repositories(at netip.AddrPort) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.listening[at]; ok {
		return slices.Sorted(maps.Keys(s.repos))
	}
	return nil
}

// private says whether a repository of the Soft Serve at an address is private.
func (g *fakeGit) private(at netip.AddrPort, repository string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.listening[at].repos[repository]
	return ok && r.private
}

// cut has the command after the next n answered cut off.
func (g *fakeGit) cut(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cutAfter = n + 1
}

// served is the host key the Soft Serve at an address shows.
func (g *fakeGit) served(at netip.AddrPort) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.listening[at]; ok {
		return s.hostKey
	}
	return ""
}
