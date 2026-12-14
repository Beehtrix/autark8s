// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// TrustStore is the workstation's system trust store: the anchors the daemon writes, and the bundle clients read.
type TrustStore interface {
	// Anchor reads the anchor of a name, or nil when there is none.
	Anchor(name string) ([]byte, error)
	// SetAnchor writes the anchor of a name, in PEM, readable by every user.
	SetAnchor(name string, pem []byte) error
	// DeleteAnchor deletes the anchor of a name, and says whether there was one.
	DeleteAnchor(name string) (bool, error)
	// Anchors are the names of every anchor the daemon wrote, also of one left staged.
	Anchors() ([]string, error)
	// Trusted reads the certificates of the bundle clients read, each in DER.
	Trusted() ([][]byte, error)
	// Rebuild makes the bundle again from the anchors.
	Rebuild(ctx context.Context) error
}

// anchorPrefix begins the name of every anchor the daemon writes; the user's ID follows it.
const anchorPrefix = "autark8s-dev-uid-"

func anchorName(uid uint32) string { return anchorPrefix + strconv.FormatUint(uint64(uid), 10) }

// MakeRoot makes a root for uid, in place of uid's last one, signs with it an intermediate for the key in spec, puts
// the root in the system trust store, and answers both. The root's key is gone when it answers.
func (m *Manager) MakeRoot(ctx context.Context, uid uint32, spec protocol.TrustedRootSpec) (protocol.TrustedRoot, error) {
	var none protocol.TrustedRoot
	key, err := rootca.PublicKey(spec.PublicKey)
	if errors.Is(err, rootca.ErrNotAKey) {
		return none, fail(protocol.CodeInvalid, "the public key is %v", err)
	}
	if err != nil {
		return none, fail(protocol.CodeRefused, "the public key is refused: %v", err)
	}
	done, err := m.onRoot(uid)
	if err != nil {
		return none, err
	}
	defer done()
	root, intermediate, err := rootca.Issue(uid, key, time.Now())
	if err != nil {
		return none, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	store, err := m.sys.TrustStore(ctx)
	if err != nil {
		return none, err
	}
	if err := store.SetAnchor(anchorName(uid), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root})); err != nil {
		return none, err
	}
	trusted := func(held [][]byte) bool { return len(held) == 1 && bytes.Equal(held[0], root) }
	if err := rebuildUntil(ctx, store, uid, true, trusted); err != nil {
		return none, err
	}
	return protocol.TrustedRoot{UID: uid, SHA256: fingerprint(root), Root: root, Intermediate: intermediate}, nil
}

// TrustedRoot answers uid's root in the system trust store; without one it is not found.
func (m *Manager) TrustedRoot(ctx context.Context, uid uint32) (protocol.TrustedRoot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	store, err := m.sys.TrustStore(ctx)
	if err != nil {
		return protocol.TrustedRoot{}, err
	}
	data, err := store.Anchor(anchorName(uid))
	if err != nil {
		return protocol.TrustedRoot{}, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return protocol.TrustedRoot{}, fail(protocol.CodeNotFound, "the system trust store holds no root of uid %d", uid)
	}
	return protocol.TrustedRoot{UID: uid, SHA256: fingerprint(block.Bytes)}, nil
}

// UntrustRoot takes uid's root out of the system trust store.
func (m *Manager) UntrustRoot(ctx context.Context, uid uint32) error {
	done, err := m.onRoot(uid)
	if err != nil {
		return err
	}
	defer done()
	m.mu.Lock()
	defer m.mu.Unlock()
	store, err := m.sys.TrustStore(ctx)
	if err != nil {
		return err
	}
	removed, err := store.DeleteAnchor(anchorName(uid))
	if err != nil {
		return err
	}
	return rebuildUntil(ctx, store, uid, removed, func(held [][]byte) bool { return len(held) == 0 })
}

// onRoot marks a request on uid's root under way until done is called; one is refused while another is.
func (m *Manager) onRoot(uid uint32) (done func(), err error) {
	m.rootsMu.Lock()
	defer m.rootsMu.Unlock()
	if m.rootsBusy[uid] {
		return nil, fail(protocol.CodeConflict, "a request on the root of uid %d is under way: send this one again once it has answered", uid)
	}
	m.rootsBusy[uid] = true
	return func() {
		m.rootsMu.Lock()
		defer m.rootsMu.Unlock()
		delete(m.rootsBusy, uid)
	}, nil
}

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// rebuildUntil rebuilds the bundle when an anchor changed or the bundle's roots of uid are not yet as done says, and
// fails when the rebuilt bundle's are not.
func rebuildUntil(ctx context.Context, store TrustStore, uid uint32, changed bool, done func(held [][]byte) bool) error {
	held, err := heldRoots(store, uid)
	if err != nil {
		return err
	}
	if !changed && done(held) {
		return nil
	}
	if err := store.Rebuild(ctx); err != nil {
		return err
	}
	if held, err = heldRoots(store, uid); err != nil {
		return err
	}
	if !done(held) {
		return fail(protocol.CodeInternal, "the system trust store was rebuilt, and holds %d roots of uid %d", len(held), uid)
	}
	return nil
}

// heldRoots are the certificates of the bundle whose subject is that of uid's root.
func heldRoots(store TrustStore, uid uint32) ([][]byte, error) {
	trusted, err := store.Trusted()
	if err != nil {
		return nil, err
	}
	var held [][]byte
	for _, der := range trusted {
		if owner, ok := ownerOf(der); ok && owner == uid {
			held = append(held, der)
		}
	}
	return held, nil
}

// RemoveRoots deletes every root the daemon put in the system trust store, of every user, and rebuilds its bundle
// when it held one.
func RemoveRoots(ctx context.Context, sys System) ([]string, error) {
	store, err := sys.TrustStore(ctx)
	if err != nil {
		return nil, err
	}
	names, err := store.Anchors()
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if _, err := store.DeleteAnchor(name); err != nil {
			return nil, err
		}
	}
	trusted, err := store.Trusted()
	if err != nil {
		return nil, err
	}
	if len(names) == 0 && !slices.ContainsFunc(trusted, isDaemonsRoot) {
		return nil, nil
	}
	if err := store.Rebuild(ctx); err != nil {
		return nil, err
	}
	if trusted, err = store.Trusted(); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(trusted, isDaemonsRoot) {
		return nil, fail(protocol.CodeInternal, "the system trust store was rebuilt, and still holds a root of the daemon's")
	}
	return names, nil
}

// isDaemonsRoot says whether a certificate's subject is that of a user's root, as the rule names it.
func isDaemonsRoot(der []byte) bool {
	_, ok := ownerOf(der)
	return ok
}

// ownerOf is the user whose root a certificate is, by its subject; a certificate Go does not parse is no one's.
func ownerOf(der []byte) (uint32, bool) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return 0, false
	}
	return rootca.Owner(cert)
}

// trustFamily is one family of system trust stores: where an anchor goes, which tool rebuilds the bundle, and where
// the bundle is.
type trustFamily struct {
	name    string
	tool    string
	args    []string
	anchors string
	suffix  string
	bundle  string
}

var trustFamilies = []trustFamily{
	{name: "Fedora's", tool: "update-ca-trust", args: []string{"extract"}, anchors: "/etc/pki/ca-trust/source/anchors",
		suffix: ".pem", bundle: "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem"},
	{name: "Debian's and Ubuntu's", tool: "update-ca-certificates", args: []string{"--fresh"}, anchors: "/usr/local/share/ca-certificates",
		suffix: ".crt", bundle: "/etc/ssl/certs/ca-certificates.crt"},
}

// findTrustStore finds the one family of trust store whose tool and anchors' folder the workstation under root has.
func findTrustStore(root string, run Exec) (TrustStore, error) {
	var found []trustFamily
	for _, family := range trustFamilies {
		if hasTool(root, family.tool) && isDir(filepath.Join(root, family.anchors)) {
			found = append(found, family)
		}
	}
	switch len(found) {
	case 1:
		return &fileTrustStore{family: found[0], root: root, run: run}, nil
	case 0:
		return nil, fail(protocol.CodeUnsupported,
			"this workstation's system trust store is not one the daemon handles: neither Fedora's (update-ca-trust, %s) nor Debian's and Ubuntu's (update-ca-certificates, %s)",
			trustFamilies[0].anchors, trustFamilies[1].anchors)
	}
	return nil, fail(protocol.CodeUnsupported, "this workstation has both Fedora's and Debian's trust store tools: the daemon cannot tell which store its clients read")
}

func hasTool(root, tool string) bool {
	for _, dir := range toolDirs {
		if info, err := os.Stat(filepath.Join(root, dir, tool)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// fileTrustStore is a family's trust store under a root folder: / on a real workstation.
type fileTrustStore struct {
	family trustFamily
	root   string
	run    Exec
}

func (s *fileTrustStore) path(name string) string {
	return filepath.Join(s.root, s.family.anchors, name+s.family.suffix)
}

// staging is where an anchor is written before it is renamed into place.
func (s *fileTrustStore) staging(name string) string {
	return filepath.Join(s.root, s.family.anchors, "."+name+".tmp")
}

func (s *fileTrustStore) Anchor(name string) ([]byte, error) {
	data, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (s *fileTrustStore) SetAnchor(name string, data []byte) error {
	staging := s.staging(name)
	file, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Chmod(0o644)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(staging, s.path(name))
	}
	if err != nil {
		return errors.Join(err, os.Remove(staging))
	}
	return nil
}

func (s *fileTrustStore) DeleteAnchor(name string) (bool, error) {
	if err := os.Remove(s.staging(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	err := os.Remove(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (s *fileTrustStore) Anchors() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, s.family.anchors))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), s.family.suffix)
		if staged, isStaging := strings.CutPrefix(entry.Name(), "."); isStaging {
			name, ok = strings.CutSuffix(staged, ".tmp")
		}
		if id, mine := strings.CutPrefix(name, anchorPrefix); ok && mine && isUID(id) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func isUID(text string) bool {
	n, err := strconv.ParseUint(text, 10, 32)
	return err == nil && strconv.FormatUint(n, 10) == text
}

func (s *fileTrustStore) Trusted() ([][]byte, error) {
	data, err := os.ReadFile(filepath.Join(s.root, s.family.bundle))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var certs [][]byte
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return certs, nil
		}
		if block.Type == "CERTIFICATE" {
			certs = append(certs, block.Bytes)
		}
	}
}

func (s *fileTrustStore) Rebuild(ctx context.Context) error {
	if _, err := s.run(ctx, "", s.family.tool, s.family.args...); err != nil {
		return fail(protocol.CodeInternal, "rebuilding %s system trust store: %v", s.family.name, err)
	}
	return nil
}
