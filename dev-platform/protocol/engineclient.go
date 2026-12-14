// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import (
	"context"
	"net/http"
	"net/url"
)

// EngineClient sends the engine's requests; a failure is an *Error when it answered, a *DialError when unreached.
type EngineClient struct {
	socket socket
}

// NewEngineClient returns a client of the engine on a Unix domain socket.
func NewEngineClient(socket string) *EngineClient {
	return &EngineClient{socket: newSocket(socket)}
}

// Version reads the engine's protocol version and build.
func (c *EngineClient) Version(ctx context.Context) (Version, error) {
	var out Version
	return out, c.socket.do(ctx, http.MethodGet, VersionPath, nil, &out)
}

// CreateNamespace records a namespace and makes its network, or finishes one that already holds every gateway named.
func (c *EngineClient) CreateNamespace(ctx context.Context, name string, spec NamespaceSpec) (Namespace, error) {
	var out Namespace
	return out, c.socket.do(ctx, http.MethodPut, NamespacePath(name), spec, &out)
}

// Namespaces lists every namespace.
func (c *EngineClient) Namespaces(ctx context.Context) ([]Namespace, error) {
	var out NamespaceList
	return out.Namespaces, c.socket.do(ctx, http.MethodGet, NamespacesPath, nil, &out)
}

// Namespace reads one namespace.
func (c *EngineClient) Namespace(ctx context.Context, name string) (Namespace, error) {
	var out Namespace
	return out, c.socket.do(ctx, http.MethodGet, NamespacePath(name), nil, &out)
}

// RemoveNamespace removes a namespace's network, then its record.
func (c *EngineClient) RemoveNamespace(ctx context.Context, name string) error {
	return c.socket.do(ctx, http.MethodDelete, NamespacePath(name), nil, nil)
}

// MakeNetwork makes a namespace's network again from its record, as after a restart of the workstation.
func (c *EngineClient) MakeNetwork(ctx context.Context, name string) (Namespace, error) {
	var out Namespace
	return out, c.socket.do(ctx, http.MethodPut, NamespaceNetworkPath(name), nil, &out)
}

// CreateServer records a server, makes its drives, firmware variables, seed drive and uplink, and starts it; a server
// its namespace already holds by name with the same spec is finished when its creation was cut off, and started.
func (c *EngineClient) CreateServer(ctx context.Context, spec ServerSpec) (Server, error) {
	var out Server
	return out, c.socket.do(ctx, http.MethodPost, ServersPath, spec, &out)
}

// Servers lists every server, or with a namespace named, that namespace's.
func (c *EngineClient) Servers(ctx context.Context, namespace string) ([]Server, error) {
	var out ServerList
	path := ServersPath
	if namespace != "" {
		path += "?namespace=" + url.QueryEscape(namespace)
	}
	return out.Servers, c.socket.do(ctx, http.MethodGet, path, nil, &out)
}

// Server reads one server.
func (c *EngineClient) Server(ctx context.Context, id string) (Server, error) {
	var out Server
	return out, c.socket.do(ctx, http.MethodGet, ServerPath(id), nil, &out)
}

// StartServer starts a server's VM; one that runs is left running.
func (c *EngineClient) StartServer(ctx context.Context, id string) (Server, error) {
	var out Server
	return out, c.socket.do(ctx, http.MethodPost, ServerStartPath(id), nil, &out)
}

// StopServer asks a server's guest to shut down, and cuts its power when it has not within the engine's limit.
func (c *EngineClient) StopServer(ctx context.Context, id string) (Server, error) {
	var out Server
	return out, c.socket.do(ctx, http.MethodPost, ServerStopPath(id), nil, &out)
}

// ResetServer resets a running server's VM without asking its guest, as a provider's hardware reset does.
func (c *EngineClient) ResetServer(ctx context.Context, id string) (Server, error) {
	var out Server
	return out, c.socket.do(ctx, http.MethodPost, ServerResetPath(id), nil, &out)
}

// RemoveServer stops a server's VM and removes its unit, files, uplink and record.
func (c *EngineClient) RemoveServer(ctx context.Context, id string) error {
	return c.socket.do(ctx, http.MethodDelete, ServerPath(id), nil, nil)
}

// CreateVSwitch records a vSwitch and has the network daemon make it; a vSwitch its namespace already holds on the
// VLAN ID with the same name and gateways is answered, and finished when its creation was cut off.
func (c *EngineClient) CreateVSwitch(ctx context.Context, spec ProviderVSwitchSpec) (ProviderVSwitch, error) {
	var out ProviderVSwitch
	return out, c.socket.do(ctx, http.MethodPost, ProviderVSwitchesPath, spec, &out)
}

// VSwitches lists every vSwitch, or with a namespace named, that namespace's.
func (c *EngineClient) VSwitches(ctx context.Context, namespace string) ([]ProviderVSwitch, error) {
	var out ProviderVSwitchList
	path := ProviderVSwitchesPath
	if namespace != "" {
		path += "?namespace=" + url.QueryEscape(namespace)
	}
	return out.VSwitches, c.socket.do(ctx, http.MethodGet, path, nil, &out)
}

// VSwitch reads one vSwitch.
func (c *EngineClient) VSwitch(ctx context.Context, id string) (ProviderVSwitch, error) {
	var out ProviderVSwitch
	return out, c.socket.do(ctx, http.MethodGet, ProviderVSwitchPath(id), nil, &out)
}

// RemoveVSwitch detaches a vSwitch's servers and removes it, then its record.
func (c *EngineClient) RemoveVSwitch(ctx context.Context, id string) error {
	return c.socket.do(ctx, http.MethodDelete, ProviderVSwitchPath(id), nil, nil)
}

// Attach attaches a server to a vSwitch of its namespace, and answers the vSwitch.
func (c *EngineClient) Attach(ctx context.Context, vswitch, server string) (ProviderVSwitch, error) {
	var out ProviderVSwitch
	return out, c.socket.do(ctx, http.MethodPut, AttachedServerPath(vswitch, server), nil, &out)
}

// Detach detaches a server from a vSwitch, and answers the vSwitch.
func (c *EngineClient) Detach(ctx context.Context, vswitch, server string) (ProviderVSwitch, error) {
	var out ProviderVSwitch
	return out, c.socket.do(ctx, http.MethodDelete, AttachedServerPath(vswitch, server), nil, &out)
}

// StartService starts a namespace's service of a kind, making its network first when it is missing; one that runs reads
// its configuration again.
func (c *EngineClient) StartService(ctx context.Context, namespace string, kind ServiceKind) (Service, error) {
	var out Service
	return out, c.socket.do(ctx, http.MethodPost, ServiceStartPath(namespace, kind), nil, &out)
}

// StopService stops a namespace's service of a kind, and keeps its record and files.
func (c *EngineClient) StopService(ctx context.Context, namespace string, kind ServiceKind) (Service, error) {
	var out Service
	return out, c.socket.do(ctx, http.MethodPost, ServiceStopPath(namespace, kind), nil, &out)
}

// Services lists every service, or with a namespace named, that namespace's, without secrets.
func (c *EngineClient) Services(ctx context.Context, namespace string) ([]Service, error) {
	var out ServiceList
	path := ServicesPath
	if namespace != "" {
		path += "?namespace=" + url.QueryEscape(namespace)
	}
	return out.Services, c.socket.do(ctx, http.MethodGet, path, nil, &out)
}

// Service reads one service in full, with its secrets.
func (c *EngineClient) Service(ctx context.Context, namespace string, kind ServiceKind) (Service, error) {
	var out Service
	return out, c.socket.do(ctx, http.MethodGet, ServicePath(namespace, kind), nil, &out)
}

// RemoveService removes a service with its files; the DNS service is refused, since it goes with its namespace.
func (c *EngineClient) RemoveService(ctx context.Context, namespace string, kind ServiceKind) error {
	return c.socket.do(ctx, http.MethodDelete, ServicePath(namespace, kind), nil, nil)
}

// AddZone adds a zone to a namespace's DNS service, and answers the namespace's zones.
func (c *EngineClient) AddZone(ctx context.Context, namespace, zone string) ([]string, error) {
	var out ZoneList
	return out.Zones, c.socket.do(ctx, http.MethodPut, ZonePath(namespace, zone), nil, &out)
}

// RemoveZone removes a zone and its records from a namespace's DNS service, and answers the namespace's zones.
func (c *EngineClient) RemoveZone(ctx context.Context, namespace, zone string) ([]string, error) {
	var out ZoneList
	return out.Zones, c.socket.do(ctx, http.MethodDelete, ZonePath(namespace, zone), nil, &out)
}

// Zones lists a namespace's zones.
func (c *EngineClient) Zones(ctx context.Context, namespace string) ([]string, error) {
	var out ZoneList
	return out.Zones, c.socket.do(ctx, http.MethodGet, ZonesPath(namespace), nil, &out)
}

// Repositories lists the repositories of a namespace's Git service.
func (c *EngineClient) Repositories(ctx context.Context, namespace string) ([]Repository, error) {
	var out RepositoryList
	return out.Repositories, c.socket.do(ctx, http.MethodGet, RepositoriesPath(namespace), nil, &out)
}

// AddRepository adds a repository to a namespace's Git service, and answers the namespace's repositories.
func (c *EngineClient) AddRepository(ctx context.Context, namespace, name string) ([]Repository, error) {
	var out RepositoryList
	return out.Repositories, c.socket.do(ctx, http.MethodPut, RepositoryPath(namespace, name), nil, &out)
}

// RemoveRepository removes a repository and its history, and answers the namespace's repositories.
func (c *EngineClient) RemoveRepository(ctx context.Context, namespace, name string) ([]Repository, error) {
	var out RepositoryList
	return out.Repositories, c.socket.do(ctx, http.MethodDelete, RepositoryPath(namespace, name), nil, &out)
}

// GitKeys lists the keys of a namespace's Git service.
func (c *EngineClient) GitKeys(ctx context.Context, namespace string) ([]GitKey, error) {
	var out GitKeyList
	return out.Keys, c.socket.do(ctx, http.MethodGet, GitKeysPath(namespace), nil, &out)
}

// AddGitKey registers a key with a namespace's Git service, and answers the namespace's keys.
func (c *EngineClient) AddGitKey(ctx context.Context, namespace, name string, spec GitKeySpec) ([]GitKey, error) {
	var out GitKeyList
	return out.Keys, c.socket.do(ctx, http.MethodPut, GitKeyPath(namespace, name), spec, &out)
}

// RemoveGitKey removes a key from a namespace's Git service, and answers the namespace's keys.
func (c *EngineClient) RemoveGitKey(ctx context.Context, namespace, name string) ([]GitKey, error) {
	var out GitKeyList
	return out.Keys, c.socket.do(ctx, http.MethodDelete, GitKeyPath(namespace, name), nil, &out)
}

// ShowCA answers the user's root CA, making it when there is none, and puts it in the workstation's trust store.
func (c *EngineClient) ShowCA(ctx context.Context) (RootCA, error) {
	var out RootCA
	return out, c.socket.do(ctx, http.MethodPut, CAPath, nil, &out)
}

// RemoveCA removes the user's root CA from the workstation's trust store and from the engine.
func (c *EngineClient) RemoveCA(ctx context.Context) error {
	return c.socket.do(ctx, http.MethodDelete, CAPath, nil, nil)
}
