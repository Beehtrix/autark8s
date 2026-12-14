// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// code is the protocol's error code of a failure, or empty.
func code(err error) protocol.ErrorCode {
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return answer.Code
	}
	return ""
}

// engineKey is a key as the engine makes one, with its public half as a DER SubjectPublicKeyInfo.
func engineKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	must(t, err)
	return key, der
}

// newRoot is a root of uid as the rule makes it, in DER.
func newRoot(t *testing.T, uid uint32) []byte {
	t.Helper()
	key, _ := engineKey(t)
	root, _, err := rootca.Issue(uid, &key.PublicKey, time.Now())
	must(t, err)
	return root
}

func pemOf(der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}) }

func spec(public []byte) protocol.TrustedRootSpec { return protocol.TrustedRootSpec{PublicKey: public} }

func TestARootIsMadeForTheCallersKeyTrustedAndUntrustedOverTheSocket(t *testing.T) {
	sys := newFakeSystem()
	client := protocol.NewNetClient(serving(t, sys, time.Minute))
	ctx := context.Background()
	uid := uint32(os.Getuid())
	key, public := engineKey(t)

	if _, err := client.TrustedRoot(ctx); code(err) != protocol.CodeNotFound {
		t.Fatalf("before any root: %v", err)
	}
	made, err := client.MakeRoot(ctx, spec(public))
	must(t, err)
	if _, _, err := rootca.CheckIssued(made.Root, made.Intermediate, &key.PublicKey, uid); err != nil {
		t.Fatalf("the answer breaks the rule: %v", err)
	}
	sum := sha256.Sum256(made.Root)
	if made.UID != uid || made.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("the answer is uid %d, sha256 %s", made.UID, made.SHA256)
	}
	if got := sys.trust.anchors[anchorName(uid)]; !bytes.Equal(got, pemOf(made.Root)) {
		t.Errorf("the anchor is %q, not the root alone", got)
	}
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], made.Root) {
		t.Errorf("the bundle holds %d certificates", len(sys.trust.bundle))
	}
	if held, err := client.TrustedRoot(ctx); err != nil || held.SHA256 != made.SHA256 || held.Root != nil {
		t.Errorf("the trusted root: %+v %v", held, err)
	}

	again, err := client.MakeRoot(ctx, spec(public))
	must(t, err)
	if bytes.Equal(again.Root, made.Root) || len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], again.Root) {
		t.Errorf("a second request did not replace the root: the bundle holds %d certificates", len(sys.trust.bundle))
	}

	must(t, client.UntrustRoot(ctx))
	must(t, client.UntrustRoot(ctx))
	if len(sys.trust.anchors) != 0 || len(sys.trust.bundle) != 0 || sys.trust.rebuilds != 3 {
		t.Errorf("after two removals: anchors %v, bundle %d, rebuilds %d", sys.trust.anchors, len(sys.trust.bundle), sys.trust.rebuilds)
	}
	if _, err := client.TrustedRoot(ctx); code(err) != protocol.CodeNotFound {
		t.Errorf("after the removal: %v", err)
	}
}

func TestAKeyOutsideTheRuleIsRefusedAndChangesNothing(t *testing.T) {
	sys := newFakeSystem()
	client := protocol.NewNetClient(serving(t, sys, time.Minute))
	_, good := engineKey(t)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	rsaDER, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	must(t, err)
	edKey, _, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	edDER, err := x509.MarshalPKIXPublicKey(edKey)
	must(t, err)
	for _, c := range []struct {
		name string
		der  []byte
		code protocol.ErrorCode
		want string
	}{
		{"no key", nil, protocol.CodeInvalid, "not one DER public key"},
		{"bytes that are not a key", []byte("-----BEGIN PUBLIC KEY-----"), protocol.CodeInvalid, "not one DER public key"},
		{"a key with bytes after it", append(slices.Clone(good), good...), protocol.CodeInvalid, "not one DER public key"},
		{"a certificate", newRoot(t, 1000), protocol.CodeInvalid, "not one DER public key"},
		{"an RSA key", rsaDER, protocol.CodeRefused, "RSA of 2048 bits"},
		{"an Ed25519 key", edDER, protocol.CodeRefused, "Ed25519"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := client.MakeRoot(context.Background(), spec(c.der))
			var answer *protocol.Error
			if !errors.As(err, &answer) || answer.Code != c.code || !strings.Contains(answer.Message, c.want) {
				t.Fatalf("got %v, want %s with %q", err, c.code, c.want)
			}
			if len(sys.trust.anchors) != 0 || sys.trust.rebuilds != 0 {
				t.Errorf("a refusal changed the store: anchors %v, rebuilds %d", sys.trust.anchors, sys.trust.rebuilds)
			}
		})
	}
}

func TestAUserNeitherReplacesNorRemovesAnothersRoot(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, public := engineKey(t)
	mine, err := m.MakeRoot(ctx, 1000, spec(public))
	must(t, err)

	theirs, err := m.MakeRoot(ctx, 1001, spec(public))
	must(t, err)
	if owner, _ := ownerOf(theirs.Root); owner != 1001 {
		t.Errorf("the second user's root is uid %d's", owner)
	}
	must(t, m.UntrustRoot(ctx, 1001))
	if !bytes.Equal(sys.trust.anchors[anchorName(1000)], pemOf(mine.Root)) || len(sys.trust.anchors) != 1 {
		t.Errorf("the first user's root was touched: %v", sys.trust.anchors)
	}
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], mine.Root) {
		t.Errorf("the bundle holds %d certificates", len(sys.trust.bundle))
	}
	if _, err := m.TrustedRoot(ctx, 1001); code(err) != protocol.CodeNotFound {
		t.Errorf("the second user's root after its removal: %v", err)
	}
}

func TestASecondRequestOnAUsersRootWhileOneIsUnderWayIsRefused(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, public := engineKey(t)
	rebuilding, release := make(chan struct{}), make(chan struct{})
	sys.trust.before = func(change string) error {
		if change == "Rebuild" && sys.trust.rebuilds == 0 {
			close(rebuilding)
			<-release
		}
		return nil
	}
	first := make(chan error)
	go func() {
		_, err := m.MakeRoot(ctx, 1000, spec(public))
		first <- err
	}()
	<-rebuilding
	if _, err := m.MakeRoot(ctx, 1000, spec(public)); code(err) != protocol.CodeConflict {
		t.Errorf("a second request to make the root: %v", err)
	}
	if err := m.UntrustRoot(ctx, 1000); code(err) != protocol.CodeConflict {
		t.Errorf("a request to untrust it: %v", err)
	}
	other := make(chan error)
	go func() {
		_, err := m.MakeRoot(ctx, 1001, spec(public))
		other <- err
	}()
	close(release)
	must(t, <-first)
	must(t, <-other)
	if len(sys.trust.anchors) != 2 {
		t.Errorf("anchors %v", sys.trust.anchors)
	}
	_, err := m.MakeRoot(ctx, 1000, spec(public))
	must(t, err)
}

func TestARequestCutOffBeforeTheRebuildIsReplacedByTheNext(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, public := engineKey(t)
	failRebuild := func(change string) error {
		if change == "Rebuild" {
			return fail(protocol.CodeInternal, "update-ca-trust: killed")
		}
		return nil
	}

	sys.trust.before = failRebuild
	if _, err := m.MakeRoot(ctx, 1000, spec(public)); code(err) != protocol.CodeInternal {
		t.Fatalf("the cut-off request: %v", err)
	}
	sys.trust.before = nil
	made, err := m.MakeRoot(ctx, 1000, spec(public))
	must(t, err)
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], made.Root) || len(sys.trust.anchors) != 1 {
		t.Fatalf("after the next request: bundle %d, anchors %v", len(sys.trust.bundle), sys.trust.anchors)
	}

	sys.trust.before = failRebuild
	if err := m.UntrustRoot(ctx, 1000); code(err) != protocol.CodeInternal {
		t.Fatalf("the cut-off delete: %v", err)
	}
	sys.trust.before = nil
	must(t, m.UntrustRoot(ctx, 1000))
	if len(sys.trust.bundle) != 0 {
		t.Errorf("after the repeated delete the bundle holds %d certificates", len(sys.trust.bundle))
	}
}

func TestARebuildThatDoesNotTakeTheRootFails(t *testing.T) {
	sys := newFakeSystem()
	sys.trust.ignores = true
	_, public := engineKey(t)
	_, err := NewManager(sys).MakeRoot(context.Background(), 1000, spec(public))
	if code(err) != protocol.CodeInternal || !strings.Contains(err.Error(), "holds 0 roots of uid 1000") {
		t.Errorf("got %v", err)
	}
}

func TestAWorkstationWithoutAKnownTrustStoreIsRefused(t *testing.T) {
	sys := newFakeSystem()
	sys.trust = nil
	m := NewManager(sys)
	_, public := engineKey(t)
	if _, err := m.MakeRoot(context.Background(), 1000, spec(public)); code(err) != protocol.CodeUnsupported {
		t.Errorf("put: %v", err)
	}
	if _, err := m.TrustedRoot(context.Background(), 1000); code(err) != protocol.CodeUnsupported {
		t.Errorf("get: %v", err)
	}
	if err := m.UntrustRoot(context.Background(), 1000); code(err) != protocol.CodeUnsupported {
		t.Errorf("delete: %v", err)
	}
}

func TestRemoveRootsRemovesEveryUsersRoot(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, public := engineKey(t)
	for _, uid := range []uint32{1000, 1001} {
		_, err := m.MakeRoot(ctx, uid, spec(public))
		must(t, err)
	}
	removed, err := RemoveRoots(ctx, sys)
	must(t, err)
	if !slices.Equal(removed, []string{anchorName(1000), anchorName(1001)}) || len(sys.trust.anchors) != 0 || len(sys.trust.bundle) != 0 {
		t.Errorf("removed %v; left anchors %v, bundle %d", removed, sys.trust.anchors, len(sys.trust.bundle))
	}
	rebuilds := sys.trust.rebuilds
	if _, err := RemoveRoots(ctx, sys); err != nil || sys.trust.rebuilds != rebuilds {
		t.Errorf("with no root left: %v, %d rebuilds", err, sys.trust.rebuilds-rebuilds)
	}
	sys.trust.bundle = [][]byte{newRoot(t, 1002)}
	if _, err := RemoveRoots(ctx, sys); err != nil || len(sys.trust.bundle) != 0 {
		t.Errorf("a bundle that still held a root after its anchor went: %v, %d left", err, len(sys.trust.bundle))
	}
}

// storeFolder is a folder that stands for / with the files of trust store families named: fedora, debian.
func storeFolder(t *testing.T, families ...string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string][]string{
		"fedora": {"usr/bin/update-ca-trust", "etc/pki/ca-trust/source/anchors/"},
		"debian": {"usr/sbin/update-ca-certificates", "usr/local/share/ca-certificates/"},
	}
	for _, family := range families {
		for _, file := range files[family] {
			path := filepath.Join(root, file)
			if strings.HasSuffix(file, "/") {
				must(t, os.MkdirAll(path, 0o755))
				continue
			}
			must(t, os.MkdirAll(filepath.Dir(path), 0o755))
			must(t, os.WriteFile(path, nil, 0o755))
		}
	}
	return root
}

func TestTheTrustStoreIsFoundByItsToolAndFolder(t *testing.T) {
	for _, c := range []struct {
		families []string
		anchor   string
		want     string
	}{
		{[]string{"fedora"}, "etc/pki/ca-trust/source/anchors/autark8s-dev-uid-1000.pem", ""},
		{[]string{"debian"}, "usr/local/share/ca-certificates/autark8s-dev-uid-1000.crt", ""},
		{nil, "", "is not one the daemon handles"},
		{[]string{"fedora", "debian"}, "", "both Fedora's and Debian's"},
	} {
		root := storeFolder(t, c.families...)
		store, err := findTrustStore(root, (&scriptedExec{}).exec)
		if c.want != "" {
			var answer *protocol.Error
			if !errors.As(err, &answer) || answer.Code != protocol.CodeUnsupported || !strings.Contains(answer.Message, c.want) {
				t.Errorf("%v: got %v, want unsupported with %q", c.families, err, c.want)
			}
			continue
		}
		must(t, err)
		must(t, store.SetAnchor(anchorName(1000), []byte("pem")))
		info, err := os.Stat(filepath.Join(root, c.anchor))
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("%v: the anchor %s: %v %v", c.families, c.anchor, info, err)
		}
	}
}

func TestAFileTrustStoreListsOnlyItsAnchorsAndReadsItsBundle(t *testing.T) {
	root := storeFolder(t, "fedora")
	run := &scriptedExec{}
	store, err := findTrustStore(root, run.exec)
	must(t, err)
	anchors := filepath.Join(root, "etc/pki/ca-trust/source/anchors")
	for _, name := range []string{"autark8s-dev-uid-1000.pem", "autark8s-dev-uid-x.pem", "autark8s-dev-uid-01.pem", "corp.pem", "autark8s-dev-uid-7.crt",
		".autark8s-dev-uid-1002.tmp", ".autark8s-dev-uid-1000.tmp", ".corp.tmp", "autark8s-dev-uid-1003.tmp"} {
		must(t, os.WriteFile(filepath.Join(anchors, name), nil, 0o644))
	}
	must(t, store.SetAnchor(anchorName(1001), []byte("pem")))
	names, err := store.Anchors()
	must(t, err)
	if !slices.Equal(names, []string{"autark8s-dev-uid-1000", "autark8s-dev-uid-1001", "autark8s-dev-uid-1002"}) {
		t.Errorf("anchors %v", names)
	}
	if held, err := store.DeleteAnchor(anchorName(1002)); held || err != nil {
		t.Errorf("delete a staged anchor: %v %v", held, err)
	}
	if _, err := os.Stat(filepath.Join(anchors, ".autark8s-dev-uid-1002.tmp")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the staged anchor is left: %v", err)
	}
	if held, err := store.DeleteAnchor(anchorName(1001)); !held || err != nil {
		t.Errorf("delete: %v %v", held, err)
	}
	if held, err := store.DeleteAnchor(anchorName(1001)); held || err != nil {
		t.Errorf("delete again: %v %v", held, err)
	}

	first, second := newRoot(t, 1000), newRoot(t, 1001)
	bundle := filepath.Join(root, "etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem")
	must(t, os.MkdirAll(filepath.Dir(bundle), 0o755))
	must(t, os.WriteFile(bundle, slices.Concat([]byte("# one\n"), pemOf(first), []byte("# two\n"), pemOf(second)), 0o444))
	trusted, err := store.Trusted()
	must(t, err)
	if len(trusted) != 2 || !bytes.Equal(trusted[0], first) || !bytes.Equal(trusted[1], second) {
		t.Errorf("the bundle reads as %d certificates", len(trusted))
	}

	must(t, store.Rebuild(context.Background()))
	run.failing = map[string]bool{"update-ca-trust extract": true}
	err = store.Rebuild(context.Background())
	if code(err) != protocol.CodeInternal || !strings.Contains(err.Error(), "update-ca-trust extract") {
		t.Errorf("a failed rebuild: %v", err)
	}
	if !slices.Equal(run.asked, []string{"update-ca-trust extract", "update-ca-trust extract"}) {
		t.Errorf("asked %v", run.asked)
	}
}
