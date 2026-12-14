// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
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

func newRoot(t *testing.T, uid uint32) []byte {
	t.Helper()
	der, _, err := rootca.New(uid, time.Now())
	must(t, err)
	return der
}

func pemOf(der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}) }

// rootWithout is a root of uid as the rule makes it but for change.
func rootWithout(t *testing.T, uid uint32, change func(c *x509.Certificate)) []byte {
	t.Helper()
	der, key, err := rootca.New(uid, time.Now())
	must(t, err)
	cert, err := x509.ParseCertificate(der)
	must(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: rootca.Subject(uid), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions: []pkix.Extension{rootca.Constraint()}}
	change(template)
	out, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	must(t, err)
	return out
}

func TestTheCallersRootIsTrustedAndUntrustedOverTheSocket(t *testing.T) {
	sys := newFakeSystem()
	client := protocol.NewNetClient(serving(t, sys, time.Minute))
	ctx := context.Background()
	uid := uint32(os.Getuid())
	root := newRoot(t, uid)

	trusted, err := client.TrustRoot(ctx, protocol.TrustedRootSpec{Certificate: root})
	must(t, err)
	if trusted.UID != uid || len(trusted.SHA256) != 64 {
		t.Errorf("the answer is %+v", trusted)
	}
	if got := sys.trust.anchors[anchorName(uid)]; !bytes.Equal(got, pemOf(root)) {
		t.Errorf("the anchor is %q", got)
	}
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], root) {
		t.Errorf("the bundle holds %d certificates", len(sys.trust.bundle))
	}
	_, err = client.TrustRoot(ctx, protocol.TrustedRootSpec{Certificate: root})
	must(t, err)
	if sys.trust.rebuilds != 1 {
		t.Errorf("a repeated request rebuilt the bundle: %d rebuilds", sys.trust.rebuilds)
	}

	must(t, client.UntrustRoot(ctx))
	must(t, client.UntrustRoot(ctx))
	if len(sys.trust.anchors) != 0 || len(sys.trust.bundle) != 0 || sys.trust.rebuilds != 2 {
		t.Errorf("after two removals: anchors %v, bundle %d, rebuilds %d", sys.trust.anchors, len(sys.trust.bundle), sys.trust.rebuilds)
	}
}

func TestARootOutsideTheRuleIsRefusedAndChangesNothing(t *testing.T) {
	sys := newFakeSystem()
	client := protocol.NewNetClient(serving(t, sys, time.Minute))
	uid := uint32(os.Getuid())
	good := newRoot(t, uid)
	for _, c := range []struct {
		name string
		der  []byte
		code protocol.ErrorCode
		want string
	}{
		{"no limit", rootWithout(t, uid, func(c *x509.Certificate) { c.ExtraExtensions = nil }), protocol.CodeRefused, "has no name constraint"},
		{"a wider name", rootWithout(t, uid, func(c *x509.Certificate) {
			c.ExtraExtensions, c.PermittedDNSDomainsCritical, c.PermittedDNSDomains = nil, true, []string{"com"}
		}), protocol.CodeRefused, "is not exactly"},
		{"not a CA", rootWithout(t, uid, func(c *x509.Certificate) { c.IsCA = false }), protocol.CodeRefused, "is not a CA"},
		{"every purpose", rootWithout(t, uid, func(c *x509.Certificate) { c.ExtKeyUsage = nil }), protocol.CodeRefused, "not limited to server authentication"},
		{"two certificates", append(slices.Clone(good), good...), protocol.CodeInvalid, "not one DER certificate"},
		{"another user's root", newRoot(t, uid+1), protocol.CodeRefused, "is not the root of uid"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := client.TrustRoot(context.Background(), protocol.TrustedRootSpec{Certificate: c.der})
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
	mine := newRoot(t, 1000)
	_, err := m.TrustRoot(ctx, 1000, protocol.TrustedRootSpec{Certificate: mine})
	must(t, err)

	if _, err := m.TrustRoot(ctx, 1001, protocol.TrustedRootSpec{Certificate: mine}); code(err) != protocol.CodeRefused {
		t.Errorf("another user sending the root: %v", err)
	}
	_, err = m.TrustRoot(ctx, 1001, protocol.TrustedRootSpec{Certificate: newRoot(t, 1001)})
	must(t, err)
	must(t, m.UntrustRoot(ctx, 1001))
	if !bytes.Equal(sys.trust.anchors[anchorName(1000)], pemOf(mine)) || len(sys.trust.anchors) != 1 {
		t.Errorf("the first user's root was touched: %v", sys.trust.anchors)
	}
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], mine) {
		t.Errorf("the bundle holds %d certificates", len(sys.trust.bundle))
	}
}

func TestANewRootReplacesTheUsersLastOne(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, err := m.TrustRoot(ctx, 1000, protocol.TrustedRootSpec{Certificate: newRoot(t, 1000)})
	must(t, err)
	second := newRoot(t, 1000)
	_, err = m.TrustRoot(ctx, 1000, protocol.TrustedRootSpec{Certificate: second})
	must(t, err)
	if len(sys.trust.bundle) != 1 || !bytes.Equal(sys.trust.bundle[0], second) {
		t.Errorf("the bundle holds %d certificates", len(sys.trust.bundle))
	}
}

func TestARequestCutOffBeforeTheRebuildIsFinishedByItsRepeat(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	root := newRoot(t, 1000)
	failRebuild := func(change string) error {
		if change == "Rebuild" {
			return fail(protocol.CodeInternal, "update-ca-trust: killed")
		}
		return nil
	}

	sys.trust.before = failRebuild
	if _, err := m.TrustRoot(ctx, 1000, protocol.TrustedRootSpec{Certificate: root}); code(err) != protocol.CodeInternal {
		t.Fatalf("the cut-off put: %v", err)
	}
	sys.trust.before = nil
	_, err := m.TrustRoot(ctx, 1000, protocol.TrustedRootSpec{Certificate: root})
	must(t, err)
	if len(sys.trust.bundle) != 1 {
		t.Fatalf("after the repeated put the bundle holds %d certificates", len(sys.trust.bundle))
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
	_, err := NewManager(sys).TrustRoot(context.Background(), 1000, protocol.TrustedRootSpec{Certificate: newRoot(t, 1000)})
	if code(err) != protocol.CodeInternal || !strings.Contains(err.Error(), "holds 0 roots of uid 1000") {
		t.Errorf("got %v", err)
	}
}

func TestAWorkstationWithoutAKnownTrustStoreIsRefused(t *testing.T) {
	sys := newFakeSystem()
	sys.trust = nil
	m := NewManager(sys)
	if _, err := m.TrustRoot(context.Background(), 1000, protocol.TrustedRootSpec{Certificate: newRoot(t, 1000)}); code(err) != protocol.CodeUnsupported {
		t.Errorf("put: %v", err)
	}
	if err := m.UntrustRoot(context.Background(), 1000); code(err) != protocol.CodeUnsupported {
		t.Errorf("delete: %v", err)
	}
}

func TestRemoveRootsRemovesEveryUsersRoot(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	for _, uid := range []uint32{1000, 1001} {
		_, err := m.TrustRoot(ctx, uid, protocol.TrustedRootSpec{Certificate: newRoot(t, uid)})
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
