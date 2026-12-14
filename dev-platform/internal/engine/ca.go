// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"strings"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// ShowCA answers the user's root CA, made first when the record holds none, once the network daemon has put it in
// the workstation's system trust store. A root being removed is removed first.
func (e *Engine) ShowCA(ctx context.Context) (protocol.RootCA, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	root, found, err := e.store.rootCA(ctx)
	if err != nil {
		return protocol.RootCA{}, err
	}
	if found && root.State == rootRemoving {
		if err := e.finishRootRemoval(ctx); err != nil {
			return protocol.RootCA{}, err
		}
		found = false
	}
	if !found {
		if root, err = newRoot(e.uid); err != nil {
			return protocol.RootCA{}, err
		}
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.insertRootCA(ctx, root) }); err != nil {
			return protocol.RootCA{}, err
		}
	}
	if err := e.networks.TrustRoot(ctx, root.Certificate); err != nil {
		return protocol.RootCA{}, reworded(err, func(message string) string {
			return message + ". The engine keeps the root: run autark8s-dev ca show again once the network daemon answers"
		})
	}
	return rootView(root.Certificate)
}

// RemoveCA takes the user's root CA out of the system trust store, then out of the record. It is refused while a
// namespace exists, since a namespace's services may rest on the root. Without a root it does nothing.
func (e *Engine) RemoveCA(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	root, found, err := e.store.rootCA(ctx)
	if err != nil || !found {
		return err
	}
	if root.State == rootHeld {
		records, err := e.store.namespaces(ctx)
		if err != nil {
			return err
		}
		if len(records) != 0 {
			names := make([]string, len(records))
			for i, r := range records {
				names[i] = r.Name
			}
			return fail(protocol.CodeConflict, "the root is shared by every namespace, and namespaces exist: %s. Remove them first with autark8s-dev namespace rm <name>",
				strings.Join(names, ", "))
		}
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.setRootRemoving(ctx) }); err != nil {
			return err
		}
	}
	return e.finishRootRemoval(ctx)
}

// KeepRootInLine brings the system trust store in line with the record: the root it holds is trusted, and one being
// removed is removed.
func (e *Engine) KeepRootInLine(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	root, found, err := e.store.rootCA(ctx)
	switch {
	case err != nil || !found:
		return err
	case root.State == rootRemoving:
		return e.finishRootRemoval(ctx)
	}
	return e.networks.TrustRoot(ctx, root.Certificate)
}

// finishRootRemoval takes a root being removed out of the system trust store, then out of the record.
func (e *Engine) finishRootRemoval(ctx context.Context) error {
	if err := e.networks.UntrustRoot(ctx); err != nil {
		return reworded(err, func(message string) string {
			return message + ". The root is being removed: run autark8s-dev ca rm again once the network daemon answers"
		})
	}
	return e.store.inTx(ctx, func(tx storeTx) error { return tx.removeRootCA(ctx) })
}

// newRoot makes a root for uid with the rule, held with its key.
func newRoot(uid uint32) (rootRecord, error) {
	der, key, err := rootca.New(uid, time.Now())
	if err != nil {
		return rootRecord{}, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return rootRecord{}, fmt.Errorf("the root's key could not be encoded")
	}
	return rootRecord{Certificate: der, Key: pkcs8, State: rootHeld}, nil
}

// rootView is what a client is shown of a root: never its key.
func rootView(der []byte) (protocol.RootCA, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return protocol.RootCA{}, fmt.Errorf("the record's root: %w", err)
	}
	sum := sha256.Sum256(der)
	return protocol.RootCA{
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		Subject:     cert.Subject.String(),
		SHA256:      hex.EncodeToString(sum[:]),
		NotAfter:    cert.NotAfter.UTC(),
	}, nil
}
