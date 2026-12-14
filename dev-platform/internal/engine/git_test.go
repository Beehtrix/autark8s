// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	"golang.org/x/crypto/ssh"
)

var (
	devGit     = netip.MustParseAddrPort("198.51.100.1:2222")
	devGitUnit = "autark8s-dev-git-dev.service"
)

// newPublicKey makes a throwaway ed25519 key and answers its public half, as a line of authorized_keys.
func newPublicKey(t *testing.T) string {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return authorizedKey(key)
}

func (w *world) startGit(namespace string) protocol.Service {
	w.t.Helper()
	s, err := w.client.StartService(ctxTests, namespace, protocol.ServiceGit)
	if err != nil {
		w.t.Fatalf("start the Git service of %s: %v", namespace, err)
	}
	return s
}

func (w *world) mustRepo(namespace, name string) []protocol.Repository {
	w.t.Helper()
	repositories, err := w.client.AddRepository(ctxTests, namespace, name)
	if err != nil {
		w.t.Fatalf("add repository %s to %s: %v", name, namespace, err)
	}
	return repositories
}

func (w *world) mustGitKey(namespace, name, key string, access protocol.GitAccess) []protocol.GitKey {
	w.t.Helper()
	keys, err := w.client.AddGitKey(ctxTests, namespace, name, protocol.GitKeySpec{Key: key + " " + name + "@example", Access: access})
	if err != nil {
		w.t.Fatalf("add Git key %s to %s: %v", name, namespace, err)
	}
	return keys
}

func (w *world) gitFolder(namespace string) string {
	return w.dnsFolder(namespace)[:len(w.dnsFolder(namespace))-len("dns")] + "git"
}

// names are the names of repositories.
func names(repositories []protocol.Repository) []string {
	out := []string{}
	for _, r := range repositories {
		out = append(out, r.Name)
	}
	return out
}

func TestANamespaceHasNoGitServiceUntilOneIsStarted(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	if present, _ := w.containers.Present(ctxTests, GitImage); present {
		t.Error("creating a namespace pulled the Git service's image")
	}
	services, err := w.client.Services(ctxTests, "dev")
	if err != nil || len(services) != 1 || services[0].Kind != protocol.ServiceDNS {
		t.Errorf("services of a new namespace: %+v, %v", services, err)
	}
	_, err = w.client.Repositories(ctxTests, "dev")
	if code(err) != protocol.CodeNotFound || !strings.Contains(err.Error(), "autark8s-dev service start git --namespace dev") {
		t.Errorf("repositories of a namespace without a Git service: %v", err)
	}
	if _, err := w.client.Service(ctxTests, "dev", protocol.ServiceGit); code(err) != protocol.CodeNotFound {
		t.Errorf("show of a Git service never started: %v", err)
	}
	s := w.startGit("dev")
	if present, _ := w.containers.Present(ctxTests, GitImage); !present {
		t.Error("starting the Git service did not pull its image")
	}
	if s.State != protocol.ServiceRunning || s.Address != devGit.String() || s.Image != GitImage || s.Unit != devGitUnit {
		t.Errorf("started: %+v", s)
	}
}

func TestAGitServiceIsClosedFromItsFirstStart(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	stranger := newPublicKey(t)
	for _, key := range []string{stranger, ""} {
		if w.containers.git.push(devGit, key, "early") {
			t.Errorf("a client with the key %q pushes to a new service", key)
		}
	}
	w.mustRepo("dev", "app")
	writer := newPublicKey(t)
	w.mustGitKey("dev", "me", writer, protocol.GitWrite)
	for _, key := range []string{stranger, ""} {
		if w.containers.git.canRead(devGit, key, "app") {
			t.Errorf("a client with the key %q reads a repository", key)
		}
	}
	if !w.containers.git.canWrite(devGit, writer, "app") {
		t.Error("the write key cannot push")
	}
}

func TestAGitKeyReadsOrWritesEveryRepositoryOfItsNamespace(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	writer, reader, stranger := newPublicKey(t), newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "me", writer, protocol.GitWrite)
	keys := w.mustGitKey("dev", "flux", reader, protocol.GitRead)
	repositories := w.mustRepo("dev", "infra")
	if !slices.Equal(names(repositories), []string{"app", "infra"}) || repositories[0].URL != "ssh://git@198.51.100.1:2222/app.git" {
		t.Errorf("repositories: %+v", repositories)
	}
	if len(keys) != 2 || keys[0].Name != "flux" || keys[0].Access != protocol.GitRead || keys[0].Key != reader || !strings.HasPrefix(keys[0].Fingerprint, "SHA256:") {
		t.Errorf("keys: %+v", keys)
	}
	for _, repo := range []string{"app", "infra"} {
		git := w.containers.git
		if !git.canRead(devGit, writer, repo) || !git.canWrite(devGit, writer, repo) {
			t.Errorf("the write key on %s: read %t, write %t", repo, git.canRead(devGit, writer, repo), git.canWrite(devGit, writer, repo))
		}
		if !git.canRead(devGit, reader, repo) || git.canWrite(devGit, reader, repo) {
			t.Errorf("the read key on %s: read %t, write %t", repo, git.canRead(devGit, reader, repo), git.canWrite(devGit, reader, repo))
		}
		if git.canRead(devGit, stranger, repo) {
			t.Errorf("a key not registered reads %s", repo)
		}
	}
	if _, err := w.client.RemoveGitKey(ctxTests, "dev", "me"); err != nil {
		t.Fatal(err)
	}
	if w.containers.git.canRead(devGit, writer, "app") {
		t.Error("a removed key still reads")
	}
	if repositories, err := w.client.RemoveRepository(ctxTests, "dev", "app"); err != nil || !slices.Equal(names(repositories), []string{"infra"}) {
		t.Fatalf("removed: %+v, %v", repositories, err)
	}
	if held := w.containers.git.repositories(devGit); !slices.Equal(held, []string{"infra"}) {
		t.Errorf("the service holds %v", held)
	}
}

func TestAGitKeyIsOneKeyOfOneNameAndAccess(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	key := newPublicKey(t)
	first := w.mustGitKey("dev", "me", key, protocol.GitWrite)
	if again := w.mustGitKey("dev", "me", key, protocol.GitWrite); !slices.Equal(again, first) {
		t.Errorf("the same key again: %+v, then %+v", first, again)
	}
	_, err := w.client.AddGitKey(ctxTests, "dev", "me", protocol.GitKeySpec{Key: key, Access: protocol.GitRead})
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "autark8s-dev git-key rm me --namespace dev") {
		t.Errorf("another access under the same name: %v", err)
	}
	_, err = w.client.AddGitKey(ctxTests, "dev", "you", protocol.GitKeySpec{Key: key, Access: protocol.GitRead})
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "as the Git key me") {
		t.Errorf("the same key under another name: %v", err)
	}
	for _, spec := range []protocol.GitKeySpec{
		{Key: "not a key", Access: protocol.GitRead},
		{Key: `command="sh" ` + newPublicKey(t), Access: protocol.GitRead},
		{Key: newPublicKey(t) + "\n" + newPublicKey(t), Access: protocol.GitRead},
		{Key: newPublicKey(t), Access: "admin"},
	} {
		if _, err := w.client.AddGitKey(ctxTests, "dev", "bad", spec); code(err) != protocol.CodeInvalid {
			t.Errorf("%+v: %v", spec, err)
		}
	}
	for _, name := range []string{"Me", "1st", "a_b", "a-", strings.Repeat("a", 64)} {
		if _, err := w.client.AddGitKey(ctxTests, "dev", name, protocol.GitKeySpec{Key: newPublicKey(t), Access: protocol.GitRead}); code(err) != protocol.CodeInvalid {
			t.Errorf("the key name %q: %v", name, err)
		}
	}
	for _, name := range []string{"App", "-app", "app.git", "a..b", "a/b", strings.Repeat("a", 101)} {
		if _, err := w.client.AddRepository(ctxTests, "dev", name); code(err) != protocol.CodeInvalid {
			t.Errorf("the repository name %q: %v", name, err)
		}
	}
}

func TestWhatChangesWhileTheGitServiceIsStoppedIsAppliedAsItStarts(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	old, kept, added := newPublicKey(t), newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "old", old, protocol.GitWrite)
	w.mustGitKey("dev", "kept", kept, protocol.GitRead)
	w.mustRepo("dev", "gone")
	w.mustRepo("dev", "app")
	if _, err := w.client.StopService(ctxTests, "dev", protocol.ServiceGit); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.RemoveGitKey(ctxTests, "dev", "old"); err != nil {
		t.Fatal(err)
	}
	w.mustGitKey("dev", "added", added, protocol.GitWrite)
	if repositories, err := w.client.RemoveRepository(ctxTests, "dev", "gone"); err != nil || !slices.Equal(names(repositories), []string{"app"}) {
		t.Fatalf("removed while stopped: %+v, %v", repositories, err)
	}
	_, err := w.client.AddRepository(ctxTests, "dev", "new")
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "autark8s-dev service start git --namespace dev") {
		t.Errorf("adding a repository while the service is stopped: %v", err)
	}
	w.startGit("dev")
	w.mustRepo("dev", "new")
	git := w.containers.git
	if held := git.repositories(devGit); !slices.Equal(held, []string{"app", "new"}) {
		t.Errorf("the service holds %v", held)
	}
	if git.canRead(devGit, old, "app") || !git.canWrite(devGit, added, "new") || !git.canRead(devGit, kept, "new") || git.canWrite(devGit, kept, "app") {
		t.Error("the keys were not applied as the service started")
	}
	if repositories := w.mustRepo("dev", "gone"); !slices.Equal(names(repositories), []string{"app", "gone", "new"}) {
		t.Errorf("a repository added again after its removal finished: %v", repositories)
	}
}

func TestAGitRequestCutOffIsFinishedByTheNextStart(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	key := newPublicKey(t)
	// user list, then user create; the collaborator row is cut off.
	w.containers.git.cut(2)
	_, err := w.client.AddGitKey(ctxTests, "dev", "me", protocol.GitKeySpec{Key: key, Access: protocol.GitWrite})
	if err == nil || !strings.Contains(err.Error(), "Git key me is recorded") || !strings.Contains(err.Error(), "run the same command again") {
		t.Fatalf("a key whose sync was cut off: %v", err)
	}
	if w.containers.git.canRead(devGit, key, "app") {
		t.Fatal("the cut was not where the test meant it")
	}
	w.startGit("dev")
	if !w.containers.git.canWrite(devGit, key, "app") {
		t.Error("a start did not finish the key's sync")
	}
	w.containers.git.cut(1)
	if _, err := w.client.RemoveRepository(ctxTests, "dev", "app"); err == nil {
		t.Fatal("a removal cut off succeeded")
	}
	if listed, err := w.client.Repositories(ctxTests, "dev"); err != nil || len(listed) != 0 {
		t.Errorf("a repository being removed is listed: %+v, %v", listed, err)
	}
	w.containers.git.cut(1)
	if _, err := w.client.RemoveGitKey(ctxTests, "dev", "me"); err == nil || !strings.Contains(err.Error(), "still has it") {
		t.Fatalf("a key removal cut off: %v", err)
	}
	w.startGit("dev")
	if held := w.containers.git.repositories(devGit); len(held) != 0 {
		t.Errorf("after a start the service holds %v", held)
	}
	if w.containers.git.canWrite(devGit, key, "app") {
		t.Error("after a start a removed key still pushes")
	}
}

func TestARepositoryTheRecordNeverHeldIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	pusher := newPublicKey(t)
	w.mustGitKey("dev", "ci", pusher, protocol.GitWrite)
	if !w.containers.git.push(devGit, pusher, "stray") {
		t.Fatal("a registered key cannot push a new repository")
	}
	w.mustRepo("dev", "app")
	if _, err := w.client.RemoveRepository(ctxTests, "dev", "stray"); err != nil {
		t.Fatal(err)
	}
	w.startGit("dev")
	if held := w.containers.git.repositories(devGit); !slices.Equal(held, []string{"app", "stray"}) {
		t.Errorf("the service holds %v", held)
	}
}

func TestTheGitServiceKeepsItsHostKeyAndRepositoriesAcrossRestarts(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.startGit("dev")
	key := newPublicKey(t)
	w.mustRepo("dev", "app")
	w.mustGitKey("dev", "me", key, protocol.GitWrite)
	if !strings.HasPrefix(s.KnownHosts, "[198.51.100.1]:2222 ssh-ed25519 ") || strings.TrimPrefix(s.KnownHosts, "[198.51.100.1]:2222 ") != w.containers.git.served(devGit) {
		t.Fatalf("known_hosts %q, served %q", s.KnownHosts, w.containers.git.served(devGit))
	}
	if stopped, err := w.client.StopService(ctxTests, "dev", protocol.ServiceGit); err != nil || stopped.State != protocol.ServiceStopped || stopped.KnownHosts != s.KnownHosts {
		t.Fatalf("stopped: %+v, %v", stopped, err)
	}
	if again := w.startGit("dev"); again.KnownHosts != s.KnownHosts {
		t.Errorf("after a start the host key is %q", again.KnownHosts)
	}
	w.netd.reboot()
	w.machines.reboot()
	w.containers.reboot()
	w.restart()
	if listed, err := w.client.Service(ctxTests, "dev", protocol.ServiceGit); err != nil || listed.State != protocol.ServiceStopped {
		t.Fatalf("after a restart of the workstation: %+v, %v", listed, err)
	}
	if _, err := w.client.MakeNetwork(ctxTests, "dev"); err != nil {
		t.Fatal(err)
	}
	if !w.containers.running(devGitUnit) || w.containers.git.served(devGit) != strings.TrimPrefix(s.KnownHosts, "[198.51.100.1]:2222 ") {
		t.Error("the network made again did not bring the Git service back with its host key")
	}
	if !w.containers.git.canWrite(devGit, key, "app") {
		t.Error("after the restart the key does not push to the repository")
	}
}

func TestANetworkMadeAgainUnderARunningGitServiceRestartsIt(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	w.netd.reboot()
	if _, err := w.client.MakeNetwork(ctxTests, "dev"); err != nil {
		t.Fatal(err)
	}
	if held := w.containers.git.repositories(devGit); !w.containers.running(devGitUnit) || !slices.Equal(held, []string{"app"}) {
		t.Errorf("running %t, holding %v", w.containers.running(devGitUnit), held)
	}
}

func TestRemovingTheGitServiceRemovesItsRepositoriesAndKeys(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.startGit("dev")
	w.mustRepo("dev", "app")
	w.mustGitKey("dev", "me", newPublicKey(t), protocol.GitWrite)
	if err := w.client.RemoveService(ctxTests, "dev", protocol.ServiceGit); err != nil {
		t.Fatal(err)
	}
	if w.containers.running(devGitUnit) {
		t.Error("its unit still runs")
	}
	if _, err := os.Stat(w.gitFolder("dev")); !os.IsNotExist(err) {
		t.Errorf("its files: %v", err)
	}
	if services, err := w.client.Services(ctxTests, "dev"); err != nil || len(services) != 1 {
		t.Errorf("services: %+v, %v", services, err)
	}
	if err := w.client.RemoveService(ctxTests, "dev", protocol.ServiceGit); err != nil {
		t.Errorf("removing it again: %v", err)
	}
	again := w.startGit("dev")
	if again.KnownHosts == s.KnownHosts || len(w.containers.git.repositories(devGit)) != 0 {
		t.Errorf("started again: host key %q, repositories %v", again.KnownHosts, w.containers.git.repositories(devGit))
	}
	if keys, err := w.client.GitKeys(ctxTests, "dev"); err != nil || len(keys) != 0 {
		t.Errorf("keys: %+v, %v", keys, err)
	}
	if err := w.client.RemoveNamespace(ctxTests, "dev"); err != nil {
		t.Fatal(err)
	}
	w.assertNoNamespace("dev")
	if w.containers.running(devGitUnit) {
		t.Error("removing the namespace left its Git service running")
	}
}

func TestTwoNamespacesHaveGitServicesApart(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.mustCreate("ops", "203.0.113.1/24")
	opsGit := netip.MustParseAddrPort("203.0.113.1:2222")
	w.startGit("dev")
	w.startGit("ops")
	shared, devOnly := newPublicKey(t), newPublicKey(t)
	w.mustRepo("dev", "app")
	w.mustRepo("ops", "infra")
	w.mustGitKey("dev", "me", devOnly, protocol.GitWrite)
	w.mustGitKey("dev", "shared", shared, protocol.GitRead)
	w.mustGitKey("ops", "shared", shared, protocol.GitWrite)
	if listed, _ := w.client.Repositories(ctxTests, "ops"); !slices.Equal(names(listed), []string{"infra"}) {
		t.Errorf("ops lists %v", listed)
	}
	git := w.containers.git
	if git.canRead(opsGit, devOnly, "infra") || !git.canWrite(opsGit, shared, "infra") || git.canWrite(devGit, shared, "app") {
		t.Error("a key of one namespace applies to the other")
	}
	if held := git.repositories(opsGit); !slices.Equal(held, []string{"infra"}) {
		t.Errorf("ops's service holds %v", held)
	}
}

func TestTheGitServicesAdminKeyIsInNoAnswerOrFailure(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	rec, _, err := w.engine.store.service(ctxTests, "dev", protocol.ServiceGit)
	if err != nil || rec.Secret == "" {
		t.Fatalf("the record: %v", err)
	}
	admin, err := adminSigner(rec.Secret)
	if err != nil {
		t.Fatal(err)
	}
	w.mustRepo("dev", "app")
	w.mustGitKey("dev", "me", newPublicKey(t), protocol.GitWrite)
	w.containers.git.cut(0)
	_, failure := w.client.AddRepository(ctxTests, "dev", "infra")
	if failure == nil {
		t.Fatal("the cut sync did not fail")
	}
	answers := []string{
		w.rawGet(protocol.ServicesPath),
		w.rawGet(protocol.ServicePath("dev", protocol.ServiceGit)),
		w.rawGet(protocol.RepositoriesPath("dev")),
		w.rawGet(protocol.GitKeysPath("dev")),
		failure.Error(),
		strings.Join(w.containers.units[devGitUnit].container.Env, "\n"),
	}
	for _, answer := range answers {
		if strings.Contains(answer, rec.Secret) {
			t.Errorf("the admin key's seed is in %q", answer)
		}
	}
	if !strings.Contains(answers[5], authorizedKey(admin.PublicKey())) {
		t.Error("the container is not given the admin's public key")
	}
}

func TestRemovingAKeyThatPushedARepositoryEndsItsAccess(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	key := newPublicKey(t)
	w.mustGitKey("dev", "ci", key, protocol.GitRead)
	git := w.containers.git
	if !git.push(devGit, key, "scratch") {
		t.Fatal("a read key cannot push a new repository")
	}
	if _, err := w.client.RemoveGitKey(ctxTests, "dev", "ci"); err != nil {
		t.Fatalf("removing a key that owns a repository: %v", err)
	}
	if git.canRead(devGit, key, "app") || git.canRead(devGit, key, "scratch") || git.push(devGit, key, "more") {
		t.Error("a removed key that pushed a repository keeps access")
	}
	if _, err := w.client.StopService(ctxTests, "dev", protocol.ServiceGit); err != nil {
		t.Fatal(err)
	}
	if s := w.startGit("dev"); s.State != protocol.ServiceRunning {
		t.Errorf("started after removing a key that owns a repository: %+v", s)
	}
	again := newPublicKey(t)
	w.mustGitKey("dev", "ci", again, protocol.GitRead)
	if level := git.level(devGit, again, "scratch"); level == "admin-access" {
		t.Error("a key added again under the name of a removed one owns what the removed one pushed")
	}
	if !git.canRead(devGit, again, "app") || git.canWrite(devGit, again, "app") {
		t.Error("the key added again does not read app alone")
	}
}

func TestAKeyThatRenamedItsUserOrAddedKeysToItHasNoMoreThanTheRecord(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	key, extra := newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "x", key, protocol.GitRead)
	git := w.containers.git
	if err := git.as(devGit, key, "set-username zz"); err != nil {
		t.Fatal(err)
	}
	if err := git.as(devGit, key, "pubkey add '"+extra+"'"); err != nil {
		t.Fatal(err)
	}
	w.mustRepo("dev", "later")
	if !git.canRead(devGit, key, "app") || !git.canRead(devGit, key, "later") {
		t.Error("a key whose user renamed itself lost its record's access")
	}
	if git.canRead(devGit, extra, "app") {
		t.Error("a key another key attached to its user reads")
	}
	if err := git.as(devGit, key, "set-username yy"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.client.RemoveGitKey(ctxTests, "dev", "x"); err != nil {
		t.Fatal(err)
	}
	if git.canRead(devGit, key, "app") {
		t.Error("a removed key whose user renamed itself keeps its access")
	}
}

func TestAKeyAttachedByAnotherBeforeItIsRegisteredIsTheRecordsAlone(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	thief, victim := newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "thief", thief, protocol.GitRead)
	if err := w.containers.git.as(devGit, thief, "pubkey add '"+victim+"'"); err != nil {
		t.Fatal(err)
	}
	w.mustGitKey("dev", "victim", victim, protocol.GitWrite)
	if !w.containers.git.canWrite(devGit, victim, "app") {
		t.Error("the key registered does not write")
	}
}

func TestEachSyncSetsEveryKeysLevelBackToTheRecords(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	writer, reader := newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "auto", writer, protocol.GitWrite)
	w.mustGitKey("dev", "flux", reader, protocol.GitRead)
	git := w.containers.git
	for _, command := range []string{"repo collab remove app r-flux", "repo collab add app r-flux read-write"} {
		if err := git.as(devGit, writer, command); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	if !git.canWrite(devGit, reader, "app") {
		t.Fatal("the write key did not raise the read key")
	}
	if err := git.as(devGit, writer, "repo collab add app r-flux admin-access"); err == nil {
		t.Error("a write key granted more than it holds")
	}
	w.mustRepo("dev", "next")
	if git.canWrite(devGit, reader, "app") || !git.canRead(devGit, reader, "app") {
		t.Error("a sync did not set the read key back to read")
	}
}

func TestAddingARepositoryAKeyPushedIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	key := newPublicKey(t)
	w.mustGitKey("dev", "flux", key, protocol.GitRead)
	if !w.containers.git.push(devGit, key, "infra") {
		t.Fatal("a registered key cannot push a new repository")
	}
	_, err := w.client.AddRepository(ctxTests, "dev", "infra")
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "made by pushing") || !strings.Contains(err.Error(), "repo delete infra") ||
		!strings.Contains(err.Error(), "service rm git --namespace dev") {
		t.Errorf("adding a repository a key pushed: %v", err)
	}
	if listed, _ := w.client.Repositories(ctxTests, "dev"); len(listed) != 0 {
		t.Errorf("the refused repository is recorded: %+v", listed)
	}
}

func TestAFailingGitServiceLeavesItsNamespaceRunning(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	s := w.mustServer(w.spec("dev", "web", "198.51.100.10"))
	w.netd.reboot()
	w.machines.reboot()
	w.containers.reboot()
	delete(w.containers.images, GitImage)
	w.restart()
	if _, err := w.client.StartServer(ctxTests, s.ID); err != nil {
		t.Fatalf("a server whose namespace's Git service fails: %v", err)
	}
	if !w.containers.running(devUnit) {
		t.Error("the DNS service does not run")
	}
	listed, err := w.client.Services(ctxTests, "dev")
	if err != nil || len(listed) != 2 || listed[1].Kind != protocol.ServiceGit || listed[1].State != protocol.ServiceFailed {
		t.Fatalf("services: %+v, %v", listed, err)
	}
	if _, err := w.client.MakeNetwork(ctxTests, "dev"); err != nil {
		t.Errorf("namespace up with a failing Git service: %v", err)
	}
	if git := w.startGit("dev"); git.State != protocol.ServiceRunning {
		t.Errorf("started again: %+v", git)
	}
}

func TestARepositoryAKeyPushedAfterItsAddWasCutOffIsForgotten(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	key := newPublicKey(t)
	w.mustGitKey("dev", "ci", key, protocol.GitWrite)
	// repo list and user list are answered; the sync is cut off before it makes app.
	w.containers.git.cut(2)
	if _, err := w.client.AddRepository(ctxTests, "dev", "app"); err == nil {
		t.Fatal("an add cut off succeeded")
	}
	if !w.containers.git.push(devGit, key, "app") {
		t.Fatal("the key cannot push app")
	}
	if s := w.startGit("dev"); s.State != protocol.ServiceRunning {
		t.Fatalf("started: %+v", s)
	}
	if listed, err := w.client.Repositories(ctxTests, "dev"); err != nil || len(listed) != 0 {
		t.Errorf("a repository a key made is recorded: %+v, %v", listed, err)
	}
}

func TestARepositoryTheEngineMadeStaysTheRecordsWhateverAKeyDoesToIt(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.mustRepo("dev", "app")
	w.mustRepo("dev", "infra")
	writer, reader := newPublicKey(t), newPublicKey(t)
	w.mustGitKey("dev", "auto", writer, protocol.GitWrite)
	w.mustGitKey("dev", "flux", reader, protocol.GitRead)
	git := w.containers.git
	if !git.push(devGit, writer, "app") {
		t.Fatal("the write key cannot push app")
	}
	for _, command := range []string{"repo collab remove app r-flux", "repo collab add app r-flux read-write", "repo private app false", "repo rename infra moved"} {
		if err := git.as(devGit, writer, command); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	if s := w.startGit("dev"); s.State != protocol.ServiceRunning {
		t.Fatalf("started: %+v", s)
	}
	listed, err := w.client.Repositories(ctxTests, "dev")
	if err != nil || !slices.Equal(names(listed), []string{"app", "infra"}) {
		t.Fatalf("listed after a key made app public and renamed infra: %+v, %v", listed, err)
	}
	if git.canWrite(devGit, reader, "app") || !git.canRead(devGit, reader, "app") || !git.private(devGit, "app") {
		t.Error("app is not private with the record's levels again")
	}
	if !git.canRead(devGit, reader, "infra") || !slices.Contains(git.repositories(devGit), "infra") {
		t.Error("the renamed infra was not made again")
	}
	if repositories := w.mustRepo("dev", "app"); !slices.Equal(names(repositories), []string{"app", "infra"}) {
		t.Errorf("app added again: %+v", repositories)
	}
}

func TestStoppingAFailedGitServiceClearsItsFailure(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.startGit("dev")
	w.netd.reboot()
	w.containers.reboot()
	delete(w.containers.images, GitImage)
	if _, err := w.client.MakeNetwork(ctxTests, "dev"); err != nil {
		t.Fatal(err)
	}
	if s, err := w.client.Service(ctxTests, "dev", protocol.ServiceGit); err != nil || s.State != protocol.ServiceFailed {
		t.Fatalf("after a failure: %+v, %v", s, err)
	}
	s, err := w.client.StopService(ctxTests, "dev", protocol.ServiceGit)
	if err != nil || s.State != protocol.ServiceStopped {
		t.Errorf("stopped: %+v, %v", s, err)
	}
}
