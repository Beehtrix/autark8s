// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	_ "modernc.org/sqlite"
)

// migrations bring the record's schema from version i to i+1; the schema's version is the count applied.
var migrations = []string{
	`CREATE TABLE namespaces (
		name    TEXT PRIMARY KEY,
		network INTEGER NOT NULL UNIQUE CHECK (network BETWEEN 0 AND 99),
		state   TEXT NOT NULL CHECK (state IN ('creating', 'created'))
	) STRICT;
	CREATE TABLE gateways (
		namespace TEXT NOT NULL REFERENCES namespaces (name) ON DELETE CASCADE,
		gateway   TEXT NOT NULL,
		PRIMARY KEY (namespace, gateway)
	) STRICT;`,
	`CREATE TABLE servers (
		id         TEXT PRIMARY KEY,
		namespace  TEXT NOT NULL REFERENCES namespaces (name),
		name       TEXT,
		host       INTEGER NOT NULL CHECK (host BETWEEN 0 AND 999),
		image      TEXT NOT NULL,
		memory_mib INTEGER NOT NULL,
		cpus       INTEGER NOT NULL,
		mac        TEXT NOT NULL,
		address    TEXT NOT NULL,
		resolver   TEXT NOT NULL,
		state      TEXT NOT NULL CHECK (state IN ('creating', 'created', 'removing')),
		UNIQUE (namespace, name),
		UNIQUE (namespace, host),
		UNIQUE (namespace, address),
		UNIQUE (namespace, mac)
	) STRICT;
	CREATE TABLE drives (
		server       TEXT NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
		position     INTEGER NOT NULL,
		type         TEXT NOT NULL CHECK (type IN ('nvme', 'ssd', 'hdd')),
		capacity_gib INTEGER NOT NULL,
		model        TEXT NOT NULL,
		serial       TEXT NOT NULL,
		PRIMARY KEY (server, position)
	) STRICT;
	CREATE TABLE ssh_keys (
		server   TEXT NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		key      TEXT NOT NULL,
		PRIMARY KEY (server, position)
	) STRICT;`,
	`CREATE TABLE vswitches (
		id        TEXT PRIMARY KEY,
		namespace TEXT NOT NULL REFERENCES namespaces (name),
		name      TEXT,
		vlan      INTEGER NOT NULL CHECK (vlan BETWEEN 4000 AND 4091),
		state     TEXT NOT NULL CHECK (state IN ('creating', 'created', 'removing')),
		UNIQUE (namespace, vlan),
		UNIQUE (namespace, name)
	) STRICT;
	CREATE TABLE vswitch_gateways (
		vswitch TEXT NOT NULL REFERENCES vswitches (id) ON DELETE CASCADE,
		gateway TEXT NOT NULL,
		PRIMARY KEY (vswitch, gateway)
	) STRICT;
	CREATE TABLE attachments (
		vswitch TEXT NOT NULL REFERENCES vswitches (id) ON DELETE CASCADE,
		server  TEXT NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
		PRIMARY KEY (vswitch, server)
	) STRICT;`,
	`CREATE TABLE services (
		namespace   TEXT NOT NULL REFERENCES namespaces (name),
		kind        TEXT NOT NULL CHECK (kind IN ('dns')),
		tsig_secret TEXT NOT NULL,
		PRIMARY KEY (namespace, kind)
	) STRICT;
	CREATE TABLE zones (
		zone      TEXT PRIMARY KEY,
		namespace TEXT NOT NULL,
		kind      TEXT NOT NULL CHECK (kind = 'dns'),
		FOREIGN KEY (namespace, kind) REFERENCES services (namespace, kind) ON DELETE CASCADE
	) STRICT;`,
	`CREATE TABLE zones_kept AS SELECT zone, namespace, kind FROM zones;
	DROP TABLE zones;
	CREATE TABLE services_next (
		namespace TEXT NOT NULL REFERENCES namespaces (name),
		kind      TEXT NOT NULL CHECK (kind IN ('dns', 'git')),
		secret    TEXT NOT NULL,
		failed    INTEGER NOT NULL DEFAULT 0 CHECK (failed IN (0, 1)),
		PRIMARY KEY (namespace, kind)
	) STRICT;
	INSERT INTO services_next (namespace, kind, secret) SELECT namespace, kind, tsig_secret FROM services;
	DROP TABLE services;
	ALTER TABLE services_next RENAME TO services;
	CREATE TABLE zones (
		zone      TEXT PRIMARY KEY,
		namespace TEXT NOT NULL,
		kind      TEXT NOT NULL CHECK (kind = 'dns'),
		FOREIGN KEY (namespace, kind) REFERENCES services (namespace, kind) ON DELETE CASCADE
	) STRICT;
	INSERT INTO zones (zone, namespace, kind) SELECT zone, namespace, kind FROM zones_kept;
	DROP TABLE zones_kept;
	CREATE TABLE repositories (
		namespace TEXT NOT NULL,
		kind      TEXT NOT NULL CHECK (kind = 'git'),
		name      TEXT NOT NULL,
		state     TEXT NOT NULL CHECK (state IN ('adding', 'added', 'removing')),
		PRIMARY KEY (namespace, name),
		FOREIGN KEY (namespace, kind) REFERENCES services (namespace, kind) ON DELETE CASCADE
	) STRICT;
	CREATE TABLE git_keys (
		namespace TEXT NOT NULL,
		kind      TEXT NOT NULL CHECK (kind = 'git'),
		name      TEXT NOT NULL,
		key       TEXT NOT NULL,
		access    TEXT NOT NULL CHECK (access IN ('read', 'write')),
		PRIMARY KEY (namespace, name),
		UNIQUE (namespace, key),
		FOREIGN KEY (namespace, kind) REFERENCES services (namespace, kind) ON DELETE CASCADE
	) STRICT;`,
	`CREATE TABLE ca (
		only         INTEGER PRIMARY KEY CHECK (only = 1),
		key          BLOB NOT NULL,
		intermediate BLOB NOT NULL,
		root         BLOB NOT NULL,
		state        TEXT NOT NULL CHECK (state IN ('held', 'removing'))
	) STRICT;`,
}

// Store is the engine's record, in one SQLite file, open to one engine at a time.
type Store struct {
	reader
	db   *sql.DB
	lock *os.File
}

// StateDir is the folder of the engine's record: $XDG_STATE_HOME/autark8s-dev, by default ~/.local/state/autark8s-dev.
func StateDir() (string, error) {
	if state := os.Getenv("XDG_STATE_HOME"); state != "" {
		return filepath.Join(state, "autark8s-dev"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "autark8s-dev"), nil
}

// OpenStore opens the record in a folder, making both when missing, and brings its schema to this engine's version.
// It fails while another engine holds the record.
func OpenStore(ctx context.Context, dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "engine.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another engine holds the record in %s: stop it first (systemctl --user stop autark8s-dev-engined.service)", dir)
		}
		return nil, err
	}
	path := filepath.Join(dir, "engine.db")
	// SQLite gives its journal files the mode of the database file.
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err == nil {
		err = file.Close()
	}
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &Store{reader: reader{db}, db: db, lock: lock}
	if err := store.migrate(ctx); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("the record %s: %w", path, err)
	}
	return store, nil
}

// Close closes the record, and lets another engine open it.
func (s *Store) Close() error {
	return errors.Join(s.db.Close(), s.lock.Close())
}

// migrate applies the migrations the record lacks, each in a transaction that reads the version it starts from.
func (s *Store) migrate(ctx context.Context) error {
	for {
		done := false
		err := s.inTx(ctx, func(t storeTx) error {
			tx := t.tx
			var version int
			if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
				return err
			}
			if version > len(migrations) {
				return fmt.Errorf("its schema is version %d, and this engine knows up to %d: run a newer engine", version, len(migrations))
			}
			if done = version == len(migrations); done {
				return nil
			}
			if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
				return fmt.Errorf("migrating its schema to version %d: %w", version+1, err)
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1))
			return err
		})
		if err != nil || done {
			return err
		}
	}
}

// inTx runs fn in one transaction, commits it when fn returns no error, and rolls it back otherwise, a panic included.
func (s *Store) inTx(ctx context.Context, fn func(tx storeTx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(storeTx{reader: reader{tx}, tx: tx}); err != nil {
		return err
	}
	committed = true
	return tx.Commit()
}

// storeTx is one transaction on the record: its reads and its writes.
type storeTx struct {
	reader
	tx *sql.Tx
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// reader reads the record, outside a transaction on the Store and inside one on a storeTx.
type reader struct {
	q querier
}

// namespaceRecord is a namespace as the store holds it.
type namespaceRecord struct {
	Name     string
	Network  int
	Gateways []netip.Prefix
	State    protocol.NamespaceState
}

// namespaces reads every namespace, by name.
func (r reader) namespaces(ctx context.Context) ([]namespaceRecord, error) {
	return r.namespacesWhere(ctx, "")
}

// namespace reads a namespace by name.
func (r reader) namespace(ctx context.Context, name string) (namespaceRecord, bool, error) {
	records, err := r.namespacesWhere(ctx, "WHERE n.name = ?", name)
	if err != nil || len(records) == 0 {
		return namespaceRecord{}, false, err
	}
	return records[0], true, nil
}

// namespacesWhere reads the namespaces a WHERE clause on namespaces n selects, by name, each with its gateways in order.
func (r reader) namespacesWhere(ctx context.Context, where string, args ...any) ([]namespaceRecord, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT n.name, n.network, n.state, g.gateway
		FROM namespaces n LEFT JOIN gateways g ON g.namespace = n.name `+where+` ORDER BY n.name, g.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []namespaceRecord
	for rows.Next() {
		var ns namespaceRecord
		var gateway sql.NullString
		if err := rows.Scan(&ns.Name, &ns.Network, &ns.State, &gateway); err != nil {
			return nil, err
		}
		if n := len(records); n == 0 || records[n-1].Name != ns.Name {
			records = append(records, ns)
		}
		if !gateway.Valid {
			continue
		}
		prefix, err := netip.ParsePrefix(gateway.String)
		if err != nil {
			return nil, fmt.Errorf("namespace %s: gateway %q: %w", ns.Name, gateway.String, err)
		}
		last := &records[len(records)-1]
		last.Gateways = append(last.Gateways, prefix)
	}
	return records, rows.Err()
}

func (t storeTx) insertNamespace(ctx context.Context, ns namespaceRecord) error {
	if _, err := t.tx.ExecContext(ctx, "INSERT INTO namespaces (name, network, state) VALUES (?, ?, ?)", ns.Name, ns.Network, string(ns.State)); err != nil {
		return err
	}
	for _, gateway := range ns.Gateways {
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO gateways (namespace, gateway) VALUES (?, ?)", ns.Name, gateway.String()); err != nil {
			return err
		}
	}
	return nil
}

// errNamespaceGone: the namespace a change names is no longer recorded.
var errNamespaceGone = errors.New("the namespace is no longer recorded")

func (t storeTx) updateNamespace(ctx context.Context, name string, network int, state protocol.NamespaceState) error {
	result, err := t.tx.ExecContext(ctx, "UPDATE namespaces SET network = ?, state = ? WHERE name = ?", network, string(state), name)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errNamespaceGone)
	}
	return nil
}

func (t storeTx) removeNamespace(ctx context.Context, name string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM namespaces WHERE name = ?", name)
	return err
}

// serverRecord is a server as the store holds it: what was asked for, with its MAC address and serials made.
type serverRecord struct {
	ID    string
	Host  int
	Spec  protocol.ServerSpec
	State protocol.ServerState
}

// servers reads every server, or one namespace's when it is named, by ID.
func (r reader) servers(ctx context.Context, namespace string) ([]serverRecord, error) {
	return r.serversWhere(ctx, "WHERE ? = '' OR namespace = ?", namespace, namespace)
}

// server reads a server by ID.
func (r reader) server(ctx context.Context, id string) (serverRecord, bool, error) {
	records, err := r.serversWhere(ctx, "WHERE id = ?", id)
	if err != nil || len(records) == 0 {
		return serverRecord{}, false, err
	}
	return records[0], true, nil
}

// serversWhere reads the servers a WHERE clause selects, by ID, each with its drives and keys.
func (r reader) serversWhere(ctx context.Context, where string, args ...any) ([]serverRecord, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT id, namespace, coalesce(name, ''), host, image, memory_mib, cpus, mac, address, resolver, state
		FROM servers `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	var records []serverRecord
	for rows.Next() {
		var s serverRecord
		var address, resolver string
		if err := rows.Scan(&s.ID, &s.Spec.Namespace, &s.Spec.Name, &s.Host, &s.Spec.Image, &s.Spec.MemoryMiB, &s.Spec.CPUs,
			&s.Spec.MAC, &address, &resolver, &s.State); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if s.Spec.Address, err = netip.ParseAddr(address); err == nil {
			s.Spec.Resolver, err = netip.ParseAddr(resolver)
		}
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("server %s: %w", s.ID, err)
		}
		records = append(records, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range records {
		if err := r.serverLists(ctx, &records[i]); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// serverLists reads a server's drives and keys.
func (r reader) serverLists(ctx context.Context, s *serverRecord) error {
	rows, err := r.q.QueryContext(ctx, "SELECT type, capacity_gib, model, serial FROM drives WHERE server = ? ORDER BY position", s.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var d protocol.Drive
		if err := rows.Scan(&d.Type, &d.CapacityGiB, &d.Model, &d.Serial); err != nil {
			_ = rows.Close()
			return err
		}
		s.Spec.Drives = append(s.Spec.Drives, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	rows, err = r.q.QueryContext(ctx, "SELECT key FROM ssh_keys WHERE server = ? ORDER BY position", s.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		s.Spec.SSHKeys = append(s.Spec.SSHKeys, key)
	}
	return rows.Err()
}

func (t storeTx) insertServer(ctx context.Context, s serverRecord) error {
	var name sql.NullString
	if s.Spec.Name != "" {
		name = sql.NullString{String: s.Spec.Name, Valid: true}
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO servers (id, namespace, name, host, image, memory_mib, cpus, mac, address, resolver, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.ID, s.Spec.Namespace, name, s.Host, s.Spec.Image, s.Spec.MemoryMiB, s.Spec.CPUs,
		s.Spec.MAC, s.Spec.Address.String(), s.Spec.Resolver.String(), string(s.State)); err != nil {
		return err
	}
	for i, d := range s.Spec.Drives {
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO drives (server, position, type, capacity_gib, model, serial) VALUES (?, ?, ?, ?, ?, ?)",
			s.ID, i, string(d.Type), d.CapacityGiB, d.Model, d.Serial); err != nil {
			return err
		}
	}
	for i, key := range s.Spec.SSHKeys {
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO ssh_keys (server, position, key) VALUES (?, ?, ?)", s.ID, i, key); err != nil {
			return err
		}
	}
	return nil
}

func (t storeTx) setServerState(ctx context.Context, id string, state protocol.ServerState) error {
	_, err := t.tx.ExecContext(ctx, "UPDATE servers SET state = ? WHERE id = ?", string(state), id)
	return err
}

func (t storeTx) removeServer(ctx context.Context, id string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM servers WHERE id = ?", id)
	return err
}

// vswitchRecord is a vSwitch as the store holds it, with the servers attached to it by ID.
type vswitchRecord struct {
	ID      string
	Spec    protocol.ProviderVSwitchSpec
	State   protocol.VSwitchState
	Servers []string
}

// vswitches reads every vSwitch, or one namespace's when it is named, by ID.
func (r reader) vswitches(ctx context.Context, namespace string) ([]vswitchRecord, error) {
	return r.vswitchesWhere(ctx, "WHERE ? = '' OR namespace = ?", namespace, namespace)
}

// vswitch reads a vSwitch by ID.
func (r reader) vswitch(ctx context.Context, id string) (vswitchRecord, bool, error) {
	records, err := r.vswitchesWhere(ctx, "WHERE id = ?", id)
	if err != nil || len(records) == 0 {
		return vswitchRecord{}, false, err
	}
	return records[0], true, nil
}

// vswitchesWhere reads the vSwitches a WHERE clause selects, by ID, each with its gateways and attached servers.
func (r reader) vswitchesWhere(ctx context.Context, where string, args ...any) ([]vswitchRecord, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT id, namespace, coalesce(name, ''), vlan, state FROM vswitches
		`+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	var records []vswitchRecord
	for rows.Next() {
		var v vswitchRecord
		if err := rows.Scan(&v.ID, &v.Spec.Namespace, &v.Spec.Name, &v.Spec.VLAN, &v.State); err != nil {
			_ = rows.Close()
			return nil, err
		}
		records = append(records, v)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range records {
		if err := r.vswitchLists(ctx, &records[i]); err != nil {
			return nil, err
		}
	}
	return records, nil
}

// vswitchLists reads a vSwitch's gateways and attached servers.
func (r reader) vswitchLists(ctx context.Context, v *vswitchRecord) error {
	rows, err := r.q.QueryContext(ctx, "SELECT gateway FROM vswitch_gateways WHERE vswitch = ? ORDER BY rowid", v.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			_ = rows.Close()
			return err
		}
		gateway, err := netip.ParsePrefix(text)
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("vSwitch %s: gateway %q: %w", v.ID, text, err)
		}
		v.Spec.Gateways = append(v.Spec.Gateways, gateway)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	rows, err = r.q.QueryContext(ctx, "SELECT server FROM attachments WHERE vswitch = ? ORDER BY server", v.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		v.Servers = append(v.Servers, id)
	}
	return rows.Err()
}

func (t storeTx) insertVSwitch(ctx context.Context, v vswitchRecord) error {
	var name sql.NullString
	if v.Spec.Name != "" {
		name = sql.NullString{String: v.Spec.Name, Valid: true}
	}
	if _, err := t.tx.ExecContext(ctx, "INSERT INTO vswitches (id, namespace, name, vlan, state) VALUES (?, ?, ?, ?, ?)",
		v.ID, v.Spec.Namespace, name, v.Spec.VLAN, string(v.State)); err != nil {
		return err
	}
	for _, gateway := range v.Spec.Gateways {
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO vswitch_gateways (vswitch, gateway) VALUES (?, ?)", v.ID, gateway.String()); err != nil {
			return err
		}
	}
	return nil
}

func (t storeTx) setVSwitchState(ctx context.Context, id string, state protocol.VSwitchState) error {
	result, err := t.tx.ExecContext(ctx, "UPDATE vswitches SET state = ? WHERE id = ?", string(state), id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errVSwitchGone)
	}
	return nil
}

// errVSwitchGone: the vSwitch a change names is no longer recorded.
var errVSwitchGone = errors.New("the vSwitch is no longer recorded")

func (t storeTx) removeVSwitch(ctx context.Context, id string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM vswitches WHERE id = ?", id)
	return err
}

// attach records a server's attachment to a vSwitch, and says whether it was not recorded before.
func (t storeTx) attach(ctx context.Context, vswitch, server string) (bool, error) {
	result, err := t.tx.ExecContext(ctx, "INSERT INTO attachments (vswitch, server) VALUES (?, ?) ON CONFLICT DO NOTHING", vswitch, server)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (t storeTx) detach(ctx context.Context, vswitch, server string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM attachments WHERE vswitch = ? AND server = ?", vswitch, server)
	return err
}

// attachedTo reads the IDs of the vSwitches a server is attached to.
func (r reader) attachedTo(ctx context.Context, server string) ([]string, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT vswitch FROM attachments WHERE server = ? ORDER BY vswitch", server)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// serviceRecord is a namespace's service as the store holds it.
type serviceRecord struct {
	Namespace string
	Kind      protocol.ServiceKind
	// Secret is the DNS service's TSIG secret, or the seed of the Git service's admin key, in base64.
	Secret string
	Zones  []string
	// Failed says the service did not come up the last time its namespace's network was made, or it was started.
	Failed bool
}

// services reads every service, or one namespace's when it is named, by namespace and kind, each with its zones.
func (r reader) services(ctx context.Context, namespace string) ([]serviceRecord, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT s.namespace, s.kind, s.secret, s.failed, z.zone
		FROM services s LEFT JOIN zones z ON z.namespace = s.namespace AND z.kind = s.kind
		WHERE ? = '' OR s.namespace = ? ORDER BY s.namespace, s.kind, z.zone`, namespace, namespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []serviceRecord
	for rows.Next() {
		var s serviceRecord
		var zone sql.NullString
		if err := rows.Scan(&s.Namespace, &s.Kind, &s.Secret, &s.Failed, &zone); err != nil {
			return nil, err
		}
		if n := len(records); n == 0 || records[n-1].Namespace != s.Namespace || records[n-1].Kind != s.Kind {
			records = append(records, s)
		}
		if zone.Valid {
			last := &records[len(records)-1]
			last.Zones = append(last.Zones, zone.String)
		}
	}
	return records, rows.Err()
}

// service reads a namespace's service of a kind.
func (r reader) service(ctx context.Context, namespace string, kind protocol.ServiceKind) (serviceRecord, bool, error) {
	records, err := r.services(ctx, namespace)
	if err != nil {
		return serviceRecord{}, false, err
	}
	for _, s := range records {
		if s.Kind == kind {
			return s, true, nil
		}
	}
	return serviceRecord{}, false, nil
}

// zoneOwners reads every zone with the namespace whose service holds it.
func (r reader) zoneOwners(ctx context.Context) (map[string]string, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT zone, namespace FROM zones")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string]string{}
	for rows.Next() {
		var zone, namespace string
		if err := rows.Scan(&zone, &namespace); err != nil {
			return nil, err
		}
		owners[zone] = namespace
	}
	return owners, rows.Err()
}

func (t storeTx) insertService(ctx context.Context, s serviceRecord) error {
	_, err := t.tx.ExecContext(ctx, "INSERT INTO services (namespace, kind, secret) VALUES (?, ?, ?)", s.Namespace, string(s.Kind), s.Secret)
	return err
}

func (t storeTx) setServiceFailed(ctx context.Context, namespace string, kind protocol.ServiceKind, failed bool) error {
	_, err := t.tx.ExecContext(ctx, "UPDATE services SET failed = ? WHERE namespace = ? AND kind = ?", failed, namespace, string(kind))
	return err
}

func (t storeTx) removeService(ctx context.Context, namespace string, kind protocol.ServiceKind) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM services WHERE namespace = ? AND kind = ?", namespace, string(kind))
	return err
}

func (t storeTx) insertZone(ctx context.Context, namespace, zone string) error {
	_, err := t.tx.ExecContext(ctx, "INSERT INTO zones (zone, namespace, kind) VALUES (?, ?, ?)", zone, namespace, string(protocol.ServiceDNS))
	return err
}

func (t storeTx) removeZone(ctx context.Context, namespace, zone string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM zones WHERE zone = ? AND namespace = ?", zone, namespace)
	return err
}

// repositoryState is where a repository is in its life: adding until the Git service has made it, added, or removing
// until the Git service has deleted it.
type repositoryState string

const (
	repositoryAdding   repositoryState = "adding"
	repositoryAdded    repositoryState = "added"
	repositoryRemoving repositoryState = "removing"
)

// repositoryRecord is a repository of a namespace's Git service as the store holds it.
type repositoryRecord struct {
	Name  string
	State repositoryState
}

// repositories reads a namespace's repositories, by name.
func (r reader) repositories(ctx context.Context, namespace string) ([]repositoryRecord, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT name, state FROM repositories WHERE namespace = ? ORDER BY name", namespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []repositoryRecord
	for rows.Next() {
		var rec repositoryRecord
		if err := rows.Scan(&rec.Name, &rec.State); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

// putRepository records a repository in a state, added or marked as removing.
func (t storeTx) putRepository(ctx context.Context, namespace, name string, state repositoryState) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO repositories (namespace, kind, name, state) VALUES (?, ?, ?, ?)
		ON CONFLICT (namespace, name) DO UPDATE SET state = excluded.state`, namespace, string(protocol.ServiceGit), name, string(state))
	return err
}

func (t storeTx) removeRepository(ctx context.Context, namespace, name string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM repositories WHERE namespace = ? AND name = ?", namespace, name)
	return err
}

// gitKeyRecord is a key of a namespace's Git service as the store holds it; Key is its type and base64 body.
type gitKeyRecord struct {
	Name   string
	Key    string
	Access protocol.GitAccess
}

// gitKeys reads a namespace's Git keys, by name.
func (r reader) gitKeys(ctx context.Context, namespace string) ([]gitKeyRecord, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT name, key, access FROM git_keys WHERE namespace = ? ORDER BY name", namespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []gitKeyRecord
	for rows.Next() {
		var rec gitKeyRecord
		if err := rows.Scan(&rec.Name, &rec.Key, &rec.Access); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, rows.Err()
}

func (t storeTx) insertGitKey(ctx context.Context, namespace string, k gitKeyRecord) error {
	_, err := t.tx.ExecContext(ctx, "INSERT INTO git_keys (namespace, kind, name, key, access) VALUES (?, ?, ?, ?, ?)",
		namespace, string(protocol.ServiceGit), k.Name, k.Key, string(k.Access))
	return err
}

func (t storeTx) removeGitKey(ctx context.Context, namespace, name string) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM git_keys WHERE namespace = ? AND name = ?", namespace, name)
	return err
}

// caState says whether the record's CA is held, or is being removed.
type caState string

const (
	caHeld     caState = "held"
	caRemoving caState = "removing"
)

// caRecord is the user's CA as the store holds it: the engine's key, its intermediate, and the root above it.
type caRecord struct {
	// Key is the intermediate's private key in PKCS #8 DER: a secret, never answered or logged.
	Key []byte
	// Intermediate and Root are certificates in DER.
	Intermediate []byte
	Root         []byte
	State        caState
}

func (r reader) ca(ctx context.Context) (caRecord, bool, error) {
	rows, err := r.q.QueryContext(ctx, "SELECT key, intermediate, root, state FROM ca")
	if err != nil {
		return caRecord{}, false, err
	}
	defer rows.Close()
	var ca caRecord
	if !rows.Next() {
		return ca, false, rows.Err()
	}
	err = rows.Scan(&ca.Key, &ca.Intermediate, &ca.Root, &ca.State)
	return ca, err == nil, err
}

// putCA records a CA in place of the one recorded.
func (t storeTx) putCA(ctx context.Context, ca caRecord) error {
	_, err := t.tx.ExecContext(ctx, "INSERT OR REPLACE INTO ca (only, key, intermediate, root, state) VALUES (1, ?, ?, ?, ?)",
		ca.Key, ca.Intermediate, ca.Root, string(ca.State))
	return err
}

func (t storeTx) setCARemoving(ctx context.Context) error {
	_, err := t.tx.ExecContext(ctx, "UPDATE ca SET state = ?", string(caRemoving))
	return err
}

func (t storeTx) removeCA(ctx context.Context) error {
	_, err := t.tx.ExecContext(ctx, "DELETE FROM ca")
	return err
}
