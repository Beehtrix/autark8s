// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func (w *world) showCA() protocol.RootCA {
	w.t.Helper()
	root, err := w.client.ShowCA(context.Background())
	if err != nil {
		w.t.Fatalf("ca show: %v", err)
	}
	return root
}

func derOf(t *testing.T, root protocol.RootCA) []byte {
	t.Helper()
	block, rest := pem.Decode([]byte(root.Certificate))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("the root is not one PEM certificate: %q", root.Certificate)
	}
	return block.Bytes
}

func (w *world) recordedRoot() (rootRecord, bool) {
	w.t.Helper()
	root, found, err := w.engine.store.rootCA(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return root, found
}

func TestCAShowMakesOneRootAndTheWorkstationTrustsIt(t *testing.T) {
	w := newWorld(t)
	first := w.showCA()
	der := derOf(t, first)
	if !bytes.Equal(w.netd.trusted, der) {
		t.Error("the network daemon was not asked to trust the root shown")
	}
	if !strings.Contains(first.Subject, "uid") || len(first.SHA256) != 64 || first.NotAfter.IsZero() {
		t.Errorf("the answer is %+v", first)
	}
	again := w.showCA()
	if again.SHA256 != first.SHA256 || w.netd.trustRequests != 2 {
		t.Errorf("a second show: root %s, %d requests to trust it", again.SHA256, w.netd.trustRequests)
	}

	record, _ := w.recordedRoot()
	key, err := x509.ParsePKCS8PrivateKey(record.Key)
	if err != nil {
		t.Fatalf("the record's key: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if !key.(*ecdsa.PrivateKey).PublicKey.Equal(cert.PublicKey) {
		t.Error("the record's key is not the root's")
	}
	answer, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(answer, []byte("PRIVATE")) || bytes.Contains(answer, record.Key) || len(first.Certificate) > 2000 {
		t.Errorf("the answer carries more than the certificate: %s", answer)
	}
}

func TestTheRootOutlastsANamespaceAndCARmWaitsForEveryNamespace(t *testing.T) {
	w := newWorld(t)
	root := w.showCA()
	w.mustCreate("dev", "198.51.100.1/24")
	w.mustCreate("ops", "203.0.113.1/24")

	err := w.client.RemoveCA(context.Background())
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "dev, ops") {
		t.Fatalf("ca rm with namespaces: %v", err)
	}
	if !bytes.Equal(w.netd.trusted, derOf(t, root)) {
		t.Error("the refused removal untrusted the root")
	}
	for _, name := range []string{"dev", "ops"} {
		if err := w.client.RemoveNamespace(context.Background(), name); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(w.netd.trusted, derOf(t, root)) || w.showCA().SHA256 != root.SHA256 {
		t.Error("removing the namespaces changed the root")
	}

	if err := w.client.RemoveCA(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.client.RemoveCA(context.Background()); err != nil {
		t.Fatalf("ca rm again: %v", err)
	}
	if _, found := w.recordedRoot(); found || w.netd.trusted != nil {
		t.Errorf("after ca rm: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
	if w.showCA().SHA256 == root.SHA256 {
		t.Error("ca show after ca rm answered the removed root")
	}
}

func TestTheRecordIsTheTruthAfterAStart(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.netd.trustFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "update-ca-trust: killed"}
	_, err := w.client.ShowCA(ctx)
	if err == nil || !strings.Contains(err.Error(), "The engine keeps the root") {
		t.Fatalf("a show the network daemon failed: %v", err)
	}
	held, found := w.recordedRoot()
	if !found || w.netd.trusted != nil {
		t.Fatalf("after the failed show: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
	w.restart()
	if err := w.engine.KeepRootInLine(ctx); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.netd.trusted, held.Certificate) {
		t.Fatal("after a start the record's root is not trusted")
	}

	w.netd.trusted = nil
	w.restart()
	if err := w.engine.KeepRootInLine(ctx); err != nil || !bytes.Equal(w.netd.trusted, held.Certificate) {
		t.Fatalf("a root taken out behind the engine is not trusted again after a start: %v", err)
	}

	w.netd.untrustFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "update-ca-trust: killed"}
	err = w.client.RemoveCA(ctx)
	if err == nil || !strings.Contains(err.Error(), "run autark8s-dev ca rm again") {
		t.Fatalf("a removal the network daemon failed: %v", err)
	}
	w.mustCreate("dev", "198.51.100.1/24")
	w.restart()
	if err := w.engine.KeepRootInLine(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found := w.recordedRoot(); found || w.netd.trusted != nil {
		t.Errorf("a removal cut off is not finished after a start: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
}
