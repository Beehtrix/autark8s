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
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func (w *world) showCA() protocol.RootCA {
	w.t.Helper()
	ca, err := w.client.ShowCA(context.Background())
	if err != nil {
		w.t.Fatalf("ca show: %v", err)
	}
	return ca
}

func derOf(t *testing.T, text string) []byte {
	t.Helper()
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("not one PEM certificate: %q", text)
	}
	return block.Bytes
}

func (w *world) recordedCA() (caRecord, bool) {
	w.t.Helper()
	ca, found, err := w.engine.store.ca(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return ca, found
}

// recordedKeyIsTheIntermediates says whether the record's key is the only one it holds, and is the intermediate's.
func (w *world) recordedKeyIsTheIntermediates() bool {
	w.t.Helper()
	ca, found := w.recordedCA()
	if !found {
		return false
	}
	key, err := x509.ParsePKCS8PrivateKey(ca.Key)
	if err != nil {
		w.t.Fatalf("the record's key: %v", err)
	}
	public, err := x509.MarshalPKIXPublicKey(key.(*ecdsa.PrivateKey).Public())
	if err != nil {
		w.t.Fatal(err)
	}
	checked, err := rootca.PublicKey(public)
	if err != nil {
		w.t.Fatal(err)
	}
	_, _, err = rootca.CheckIssued(ca.Root, ca.Intermediate, checked, uint32(os.Getuid()))
	return err == nil
}

func TestCAShowMakesOneCAWhoseRootTheWorkstationTrustsAndWhoseKeyIsTheEnginesOwn(t *testing.T) {
	w := newWorld(t)
	first := w.showCA()
	root, intermediate := derOf(t, first.Certificate), derOf(t, first.Intermediate)
	if !bytes.Equal(w.netd.trusted, root) {
		t.Error("the root shown is not the one the network daemon put in the store")
	}
	if !strings.Contains(first.Subject, "uid") || first.SHA256 != fingerprint(root) || first.NotAfter.IsZero() {
		t.Errorf("the answer is %+v", first)
	}
	if !w.recordedKeyIsTheIntermediates() {
		t.Error("the record's key is not the intermediate's")
	}
	record, _ := w.recordedCA()
	if !bytes.Equal(record.Root, root) || !bytes.Equal(record.Intermediate, intermediate) {
		t.Error("the record's certificates are not those shown")
	}
	answer, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(answer, []byte("PRIVATE")) || bytes.Contains(answer, record.Key) {
		t.Errorf("the answer carries a key: %s", answer)
	}

	again := w.showCA()
	if again.SHA256 != first.SHA256 || again.Intermediate != first.Intermediate || w.netd.makeRequests != 1 {
		t.Errorf("a second show: root %s, %d requests to make one", again.SHA256, w.netd.makeRequests)
	}
}

func TestTwoShowsAtOnceMakeOneCA(t *testing.T) {
	w := newWorld(t)
	var wg sync.WaitGroup
	shown := make([]protocol.RootCA, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() { shown[i], errs[i] = w.client.ShowCA(context.Background()) })
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || shown[0].SHA256 != shown[1].SHA256 || w.netd.makeRequests != 1 {
		t.Errorf("two shows: %v %v, roots %s %s, %d requests", errs[0], errs[1], shown[0].SHA256, shown[1].SHA256, w.netd.makeRequests)
	}
}

func TestTheCAOutlastsANamespaceAndCARmWaitsForEveryNamespace(t *testing.T) {
	w := newWorld(t)
	ca := w.showCA()
	w.mustCreate("dev", "198.51.100.1/24")
	w.mustCreate("ops", "203.0.113.1/24")

	err := w.client.RemoveCA(context.Background())
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "dev, ops") {
		t.Fatalf("ca rm with namespaces: %v", err)
	}
	if !bytes.Equal(w.netd.trusted, derOf(t, ca.Certificate)) {
		t.Error("the refused removal untrusted the root")
	}
	for _, name := range []string{"dev", "ops"} {
		if err := w.client.RemoveNamespace(context.Background(), name); err != nil {
			t.Fatal(err)
		}
	}
	if w.showCA().SHA256 != ca.SHA256 {
		t.Error("removing the namespaces changed the CA")
	}

	if err := w.client.RemoveCA(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.client.RemoveCA(context.Background()); err != nil {
		t.Fatalf("ca rm again: %v", err)
	}
	if _, found := w.recordedCA(); found || w.netd.trusted != nil {
		t.Errorf("after ca rm: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
	if w.showCA().SHA256 == ca.SHA256 {
		t.Error("ca show after ca rm answered the removed root")
	}
}

func TestARequestWhoseAnswerIsLostIsReplacedByTheNextShow(t *testing.T) {
	w := newWorld(t)
	w.netd.lostAnswer = true
	_, err := w.client.ShowCA(context.Background())
	if err == nil || !strings.Contains(err.Error(), "Run autark8s-dev ca show again") {
		t.Fatalf("a show whose answer was lost: %v", err)
	}
	orphan := w.netd.trusted
	if _, found := w.recordedCA(); found || orphan == nil {
		t.Fatalf("after the lost answer: recorded %v, a root in the store %v", found, orphan != nil)
	}
	ca := w.showCA()
	if bytes.Equal(w.netd.trusted, orphan) || !bytes.Equal(w.netd.trusted, derOf(t, ca.Certificate)) || !w.recordedKeyIsTheIntermediates() {
		t.Error("the next show did not replace the root whose intermediate was lost")
	}
}

func TestARootTakenOutOfTheStoreIsMadeAgainByTheNextShow(t *testing.T) {
	w := newWorld(t)
	first := w.showCA()
	w.netd.trusted = nil
	second := w.showCA()
	if second.SHA256 == first.SHA256 || !bytes.Equal(w.netd.trusted, derOf(t, second.Certificate)) || !w.recordedKeyIsTheIntermediates() {
		t.Errorf("after the root was taken out: shown %s, first %s", second.SHA256, first.SHA256)
	}
}

func TestCARmWithoutACAStillTakesTheUsersRootOutOfTheStore(t *testing.T) {
	w := newWorld(t)
	w.netd.lostAnswer = true
	if _, err := w.client.ShowCA(context.Background()); err == nil {
		t.Fatal("the lost answer was not a failure")
	}
	w.mustCreate("dev", "198.51.100.1/24")
	if err := w.client.RemoveCA(context.Background()); err != nil {
		t.Fatalf("ca rm with no CA: %v", err)
	}
	if w.netd.trusted != nil {
		t.Error("the root whose answer was lost is still in the store")
	}
}

func TestACAOutsideTheRuleIsNotRecorded(t *testing.T) {
	w := newWorld(t)
	w.netd.otherKey = true
	_, err := w.client.ShowCA(context.Background())
	if code(err) != protocol.CodeInternal || !strings.Contains(err.Error(), "not for the key it was asked for") {
		t.Fatalf("a CA for another key: %v", err)
	}
	if _, found := w.recordedCA(); found {
		t.Error("the CA for another key was recorded")
	}
	if ca := w.showCA(); !bytes.Equal(w.netd.trusted, derOf(t, ca.Certificate)) {
		t.Error("the next show did not make a CA")
	}
}

func TestARemovalCutOffIsFinishedAfterAStart(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.showCA()
	w.netd.untrustFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "update-ca-trust: killed"}
	err := w.client.RemoveCA(ctx)
	if err == nil || !strings.Contains(err.Error(), "run autark8s-dev ca rm again") {
		t.Fatalf("a removal the network daemon failed: %v", err)
	}
	if ca, found := w.recordedCA(); !found || ca.State != caRemoving || w.netd.trusted == nil {
		t.Fatalf("after the failed removal: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
	w.mustCreate("dev", "198.51.100.1/24")
	w.restart()
	if err := w.engine.FinishCARemoval(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found := w.recordedCA(); found || w.netd.trusted != nil {
		t.Errorf("a removal cut off is not finished after a start: recorded %v, trusted %v", found, w.netd.trusted != nil)
	}
	if err := w.engine.FinishCARemoval(ctx); err != nil || w.netd.makeRequests != 1 {
		t.Errorf("with nothing to finish: %v, %d requests to make a root", err, w.netd.makeRequests)
	}
}

func TestAFailedRequestToMakeTheRootSaysToShowAgain(t *testing.T) {
	w := newWorld(t)
	w.netd.trustFailure = &protocol.Error{Code: protocol.CodeConflict, Message: "a request on the root of uid 1000 is under way"}
	_, err := w.client.ShowCA(context.Background())
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "Run autark8s-dev ca show again") {
		t.Fatalf("got %v", err)
	}
	if _, found := w.recordedCA(); found {
		t.Error("a CA was recorded")
	}
}
