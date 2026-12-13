// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// filledStore is a record of several namespaces, servers and vSwitches, with gateways, drives, keys and attachments.
func filledStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := OpenStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := func(id, namespace, name string, host int, address string, keys ...string) serverRecord {
		return serverRecord{ID: id, Host: host, State: protocol.ServerCreated, Spec: protocol.ServerSpec{
			Namespace: namespace, Name: name, Image: "/images/" + id + ".raw", MemoryMiB: 1024 * (host + 1), CPUs: host + 1,
			MAC: "52:54:00:00:00:0" + id[len(id)-1:], Address: netip.MustParseAddr(address), Resolver: netip.MustParseAddr("1.1.1.1"),
			Drives: []protocol.Drive{
				{Type: protocol.DriveNVMe, CapacityGiB: 20, Model: "first", Serial: id + "-0"},
				{Type: protocol.DriveHDD, CapacityGiB: 100, Model: "second", Serial: id + "-1"},
			},
			SSHKeys: keys,
		}}
	}
	vswitch := func(id, namespace, name string, vlan int, gateways ...string) vswitchRecord {
		v := vswitchRecord{ID: id, State: protocol.VSwitchCreated, Spec: protocol.ProviderVSwitchSpec{Namespace: namespace, Name: name, VLAN: vlan}}
		for _, g := range gateways {
			v.Spec.Gateways = append(v.Spec.Gateways, netip.MustParsePrefix(g))
		}
		return v
	}
	err = store.inTx(ctx, func(tx storeTx) error {
		for _, ns := range []namespaceRecord{
			{Name: "prod", Network: 2, State: protocol.NamespaceCreated, Gateways: []netip.Prefix{
				netip.MustParsePrefix("203.0.113.1/24"), netip.MustParsePrefix("198.51.100.1/25")}},
			{Name: "dev", Network: 0, State: protocol.NamespaceCreated, Gateways: []netip.Prefix{netip.MustParsePrefix("198.51.100.129/25")}},
			{Name: "empty", Network: 1, State: protocol.NamespaceCreating},
		} {
			if err := tx.insertNamespace(ctx, ns); err != nil {
				return err
			}
		}
		for _, s := range []serverRecord{
			server("srv-0003", "prod", "db", 1, "203.0.113.10", "ssh-ed25519 AAAA b", "ssh-ed25519 AAAA a"),
			server("srv-0001", "dev", "", 0, "198.51.100.130"),
			server("srv-0002", "prod", "web", 2, "203.0.113.11", "ssh-ed25519 AAAA c"),
		} {
			if err := tx.insertServer(ctx, s); err != nil {
				return err
			}
		}
		for _, v := range []vswitchRecord{
			vswitch("vsw-0002", "prod", "back", 4001, "192.0.2.129/26", "192.0.2.1/25"),
			vswitch("vsw-0001", "dev", "", 4000),
			vswitch("vsw-0003", "prod", "", 4002, "192.0.2.193/27"),
		} {
			if err := tx.insertVSwitch(ctx, v); err != nil {
				return err
			}
		}
		for _, a := range [][2]string{{"vsw-0002", "srv-0003"}, {"vsw-0002", "srv-0002"}, {"vsw-0003", "srv-0003"}} {
			if _, err := tx.attach(ctx, a[0], a[1]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// eachReader runs check on the store's reads outside a transaction and inside one.
func eachReader(t *testing.T, store *Store, check func(t *testing.T, r reader)) {
	t.Run("outside a transaction", func(t *testing.T) { check(t, store.reader) })
	t.Run("in a transaction", func(t *testing.T) {
		err := store.inTx(context.Background(), func(tx storeTx) error {
			check(t, tx.reader)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestANamespaceReadByNameIsItsRowOfEveryNamespace(t *testing.T) {
	eachReader(t, filledStore(t), func(t *testing.T, r reader) {
		ctx := context.Background()
		every, err := r.namespaces(ctx)
		if err != nil || len(every) != 3 || len(every[2].Gateways) != 2 || every[2].Gateways[0] != netip.MustParsePrefix("203.0.113.1/24") {
			t.Fatalf("namespaces: %+v, %v", every, err)
		}
		for _, want := range every {
			got, found, err := r.namespace(ctx, want.Name)
			if err != nil || !found || !reflect.DeepEqual(got, want) {
				t.Fatalf("namespace %s: %+v, %v, %v; every namespace holds %+v", want.Name, got, found, err, want)
			}
		}
		if got, found, err := r.namespace(ctx, "staging"); err != nil || found || !reflect.DeepEqual(got, namespaceRecord{}) {
			t.Fatalf("a namespace not recorded: %+v, %v, %v", got, found, err)
		}
	})
}

func TestAServerReadByIDIsItsRowOfEveryServer(t *testing.T) {
	eachReader(t, filledStore(t), func(t *testing.T, r reader) {
		ctx := context.Background()
		every, err := r.servers(ctx, "")
		if err != nil || len(every) != 3 || len(every[2].Spec.Drives) != 2 || !reflect.DeepEqual(every[2].Spec.SSHKeys, []string{"ssh-ed25519 AAAA b", "ssh-ed25519 AAAA a"}) {
			t.Fatalf("servers: %+v, %v", every, err)
		}
		for _, want := range every {
			got, found, err := r.server(ctx, want.ID)
			if err != nil || !found || !reflect.DeepEqual(got, want) {
				t.Fatalf("server %s: %+v, %v, %v; every server holds %+v", want.ID, got, found, err, want)
			}
		}
		if got, found, err := r.server(ctx, "srv-0009"); err != nil || found || !reflect.DeepEqual(got, serverRecord{}) {
			t.Fatalf("a server not recorded: %+v, %v, %v", got, found, err)
		}
	})
}

func TestAVSwitchReadByIDIsItsRowOfEveryVSwitch(t *testing.T) {
	eachReader(t, filledStore(t), func(t *testing.T, r reader) {
		ctx := context.Background()
		every, err := r.vswitches(ctx, "")
		if err != nil || len(every) != 3 || len(every[1].Spec.Gateways) != 2 || !reflect.DeepEqual(every[1].Servers, []string{"srv-0002", "srv-0003"}) {
			t.Fatalf("vSwitches: %+v, %v", every, err)
		}
		for _, want := range every {
			got, found, err := r.vswitch(ctx, want.ID)
			if err != nil || !found || !reflect.DeepEqual(got, want) {
				t.Fatalf("vSwitch %s: %+v, %v, %v; every vSwitch holds %+v", want.ID, got, found, err, want)
			}
		}
		if got, found, err := r.vswitch(ctx, "vsw-0009"); err != nil || found || !reflect.DeepEqual(got, vswitchRecord{}) {
			t.Fatalf("a vSwitch not recorded: %+v, %v, %v", got, found, err)
		}
	})
}

func TestATransactionWhoseBodyPanicsLeavesTheStoreUsable(t *testing.T) {
	store := filledStore(t)
	ctx := context.Background()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach inTx's caller")
			}
		}()
		_ = store.inTx(ctx, func(tx storeTx) error {
			if err := tx.removeNamespace(ctx, "empty"); err != nil {
				return err
			}
			panic("the body failed")
		})
	}()
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, found, err := store.namespace(read, "empty"); err != nil || !found {
		t.Fatalf("after the panic: found %v, %v", found, err)
	}
	err := store.inTx(read, func(tx storeTx) error { return tx.removeNamespace(read, "empty") })
	if _, found, _ := store.namespace(read, "empty"); err != nil || found {
		t.Fatalf("a transaction after the panic: %v, still found %v", err, found)
	}
}

func TestTheRecordIsTheUsersAloneWhateverTheUmask(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "state")
	store, err := OpenStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.inTx(ctx, func(tx storeTx) error {
		if err := tx.insertNamespace(ctx, namespaceRecord{Name: "dev", Network: 0, Gateways: []netip.Prefix{netip.MustParsePrefix("198.51.100.1/24")}, State: protocol.NamespaceCreated}); err != nil {
			return err
		}
		return tx.insertService(ctx, serviceRecord{Namespace: "dev", Kind: protocol.ServiceDNS, Secret: "c2VjcmV0"})
	}); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{
		dir:                                 os.ModeDir | 0o700,
		filepath.Join(dir, "engine.db"):     0o600,
		filepath.Join(dir, "engine.db-wal"): 0o600,
		filepath.Join(dir, "engine.db-shm"): 0o600,
		filepath.Join(dir, "engine.lock"):   0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
		} else if info.Mode() != mode {
			t.Errorf("%s has mode %v, want %v", path, info.Mode(), mode)
		}
	}
}
