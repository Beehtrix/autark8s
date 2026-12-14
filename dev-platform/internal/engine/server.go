// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"net/http"
	"runtime/debug"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/serve"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// requestTimeout bounds one request's work; it is below the time systemd gives a unit to stop.
const requestTimeout = 75 * time.Second

// copyTimeout bounds a request that may copy a base OS image onto a server's first drive: a create, or a start that
// finishes one. Stopping the engine meanwhile cuts the copy, and the next such request copies again.
const copyTimeout = 30 * time.Minute

// pullTimeout bounds a request that may pull a service's image: a namespace's create or its network made again, or a
// service's start.
const pullTimeout = 10 * time.Minute

// DefaultLimits are the limits the daemon runs with.
var DefaultLimits = serve.Limits{Idle: 30 * time.Second, Read: 15 * time.Second, Work: requestTimeout}

// NewHandler serves the engine's requests. Each runs to its end or its timeout, whether or not the caller stays.
func NewHandler(e *Engine) http.Handler {
	routes := serve.NewRoutes(DefaultLimits, serve.RouteOptions{Body: 256 << 10, Source: protocol.SourceEngine})
	routes.Handle("GET /v1/version", func(*http.Request) (any, error) {
		return protocol.Version{Protocol: protocol.ProtocolVersion, Engine: build()}, nil
	})
	routes.Handle("/", func(r *http.Request) (any, error) {
		return nil, fail(protocol.CodeNotFound, "the engine has no request %s %s: it may be older than this client (GET %s says its version)",
			r.Method, r.URL.Path, protocol.VersionPath)
	})
	routes.Handle("GET /v1/namespaces", func(r *http.Request) (any, error) {
		namespaces, err := e.List(r.Context())
		return protocol.NamespaceList{Namespaces: namespaces}, err
	})
	routes.Handle("GET /v1/namespaces/{name}", func(r *http.Request) (any, error) {
		return e.Get(r.Context(), r.PathValue("name"))
	})
	routes.HandleWithin("PUT /v1/namespaces/{name}", pullTimeout, func(r *http.Request) (any, error) {
		var spec protocol.NamespaceSpec
		if err := routes.ReadBody(r, &spec); err != nil {
			return nil, err
		}
		return e.Create(r.Context(), r.PathValue("name"), spec)
	})
	routes.Handle("DELETE /v1/namespaces/{name}", func(r *http.Request) (any, error) {
		return nil, e.Remove(r.Context(), r.PathValue("name"))
	})
	routes.HandleWithin("PUT /v1/namespaces/{name}/network", pullTimeout, func(r *http.Request) (any, error) {
		return e.MakeNetwork(r.Context(), r.PathValue("name"))
	})
	routes.Handle("GET /v1/servers", func(r *http.Request) (any, error) {
		servers, err := e.Servers(r.Context(), r.URL.Query().Get("namespace"))
		return protocol.ServerList{Servers: servers}, err
	})
	routes.HandleWithin("POST /v1/servers", copyTimeout, func(r *http.Request) (any, error) {
		var spec protocol.ServerSpec
		if err := routes.ReadBody(r, &spec); err != nil {
			return nil, err
		}
		return e.CreateServer(r.Context(), spec)
	})
	routes.Handle("GET /v1/servers/{id}", func(r *http.Request) (any, error) {
		return e.Server(r.Context(), r.PathValue("id"))
	})
	routes.Handle("DELETE /v1/servers/{id}", func(r *http.Request) (any, error) {
		return nil, e.RemoveServer(r.Context(), r.PathValue("id"))
	})
	routes.HandleWithin("POST /v1/servers/{id}/start", copyTimeout, func(r *http.Request) (any, error) {
		return e.StartServer(r.Context(), r.PathValue("id"))
	})
	routes.Handle("POST /v1/servers/{id}/stop", func(r *http.Request) (any, error) {
		return e.StopServer(r.Context(), r.PathValue("id"))
	})
	routes.Handle("POST /v1/servers/{id}/reset", func(r *http.Request) (any, error) {
		return e.ResetServer(r.Context(), r.PathValue("id"))
	})
	routes.Handle("GET /v1/vswitches", func(r *http.Request) (any, error) {
		switches, err := e.VSwitches(r.Context(), r.URL.Query().Get("namespace"))
		return protocol.ProviderVSwitchList{VSwitches: switches}, err
	})
	routes.Handle("POST /v1/vswitches", func(r *http.Request) (any, error) {
		var spec protocol.ProviderVSwitchSpec
		if err := routes.ReadBody(r, &spec); err != nil {
			return nil, err
		}
		return e.CreateVSwitch(r.Context(), spec)
	})
	routes.Handle("GET /v1/vswitches/{id}", func(r *http.Request) (any, error) {
		return e.VSwitch(r.Context(), r.PathValue("id"))
	})
	routes.Handle("DELETE /v1/vswitches/{id}", func(r *http.Request) (any, error) {
		return nil, e.RemoveVSwitch(r.Context(), r.PathValue("id"))
	})
	routes.Handle("PUT /v1/vswitches/{id}/servers/{server}", func(r *http.Request) (any, error) {
		return e.Attach(r.Context(), r.PathValue("id"), r.PathValue("server"))
	})
	routes.Handle("DELETE /v1/vswitches/{id}/servers/{server}", func(r *http.Request) (any, error) {
		return e.Detach(r.Context(), r.PathValue("id"), r.PathValue("server"))
	})
	routes.Handle("GET /v1/services", func(r *http.Request) (any, error) {
		services, err := e.Services(r.Context(), r.URL.Query().Get("namespace"))
		return protocol.ServiceList{Services: services}, err
	})
	routes.Handle("GET /v1/namespaces/{name}/services/{kind}", func(r *http.Request) (any, error) {
		return e.Service(r.Context(), r.PathValue("name"), protocol.ServiceKind(r.PathValue("kind")))
	})
	routes.HandleWithin("POST /v1/namespaces/{name}/services/{kind}/start", pullTimeout, func(r *http.Request) (any, error) {
		return e.StartService(r.Context(), r.PathValue("name"), protocol.ServiceKind(r.PathValue("kind")))
	})
	routes.Handle("POST /v1/namespaces/{name}/services/{kind}/stop", func(r *http.Request) (any, error) {
		return e.StopService(r.Context(), r.PathValue("name"), protocol.ServiceKind(r.PathValue("kind")))
	})
	routes.Handle("DELETE /v1/namespaces/{name}/services/{kind}", func(r *http.Request) (any, error) {
		return nil, e.RemoveService(r.Context(), r.PathValue("name"), protocol.ServiceKind(r.PathValue("kind")))
	})
	routes.Handle("GET /v1/namespaces/{name}/zones", func(r *http.Request) (any, error) {
		zones, err := e.Zones(r.Context(), r.PathValue("name"))
		return protocol.ZoneList{Zones: zones}, err
	})
	routes.Handle("PUT /v1/namespaces/{name}/zones/{zone}", func(r *http.Request) (any, error) {
		zones, err := e.AddZone(r.Context(), r.PathValue("name"), r.PathValue("zone"))
		return protocol.ZoneList{Zones: zones}, err
	})
	routes.Handle("DELETE /v1/namespaces/{name}/zones/{zone}", func(r *http.Request) (any, error) {
		zones, err := e.RemoveZone(r.Context(), r.PathValue("name"), r.PathValue("zone"))
		return protocol.ZoneList{Zones: zones}, err
	})
	routes.Handle("GET /v1/namespaces/{name}/repositories", func(r *http.Request) (any, error) {
		repositories, err := e.Repositories(r.Context(), r.PathValue("name"))
		return protocol.RepositoryList{Repositories: repositories}, err
	})
	routes.Handle("PUT /v1/namespaces/{name}/repositories/{repository}", func(r *http.Request) (any, error) {
		repositories, err := e.AddRepository(r.Context(), r.PathValue("name"), r.PathValue("repository"))
		return protocol.RepositoryList{Repositories: repositories}, err
	})
	routes.Handle("DELETE /v1/namespaces/{name}/repositories/{repository}", func(r *http.Request) (any, error) {
		repositories, err := e.RemoveRepository(r.Context(), r.PathValue("name"), r.PathValue("repository"))
		return protocol.RepositoryList{Repositories: repositories}, err
	})
	routes.Handle("GET /v1/namespaces/{name}/git-keys", func(r *http.Request) (any, error) {
		keys, err := e.GitKeys(r.Context(), r.PathValue("name"))
		return protocol.GitKeyList{Keys: keys}, err
	})
	routes.Handle("PUT /v1/namespaces/{name}/git-keys/{key}", func(r *http.Request) (any, error) {
		var spec protocol.GitKeySpec
		if err := routes.ReadBody(r, &spec); err != nil {
			return nil, err
		}
		keys, err := e.AddGitKey(r.Context(), r.PathValue("name"), r.PathValue("key"), spec)
		return protocol.GitKeyList{Keys: keys}, err
	})
	routes.Handle("DELETE /v1/namespaces/{name}/git-keys/{key}", func(r *http.Request) (any, error) {
		keys, err := e.RemoveGitKey(r.Context(), r.PathValue("name"), r.PathValue("key"))
		return protocol.GitKeyList{Keys: keys}, err
	})
	routes.Handle("PUT /v1/ca", func(r *http.Request) (any, error) {
		return e.ShowCA(r.Context())
	})
	routes.Handle("DELETE /v1/ca", func(r *http.Request) (any, error) {
		return nil, e.RemoveCA(r.Context())
	})
	return routes
}

// build is the engine's module version, or the commit it was built from.
func build() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	revision, modified := "", ""
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			if setting.Value == "true" {
				modified = "+modified"
			}
		}
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	if revision != "" {
		return revision + modified
	}
	return "unknown"
}
