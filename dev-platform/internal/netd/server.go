// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/serve"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// requestTimeout bounds one request's work on the workstation; it is below the time systemd gives a unit to stop.
const requestTimeout = time.Minute

// DefaultLimits are the limits the daemon runs with.
var DefaultLimits = serve.Limits{Idle: 5 * time.Second, Read: 15 * time.Second, Work: requestTimeout, Connections: 32}

type peerUID struct{}

// NewHandler serves the daemon's requests, and nothing else, from a Manager. Each is carried out for the caller's user,
// to its end or its timeout, whether or not the caller stays.
func NewHandler(m *Manager) http.Handler {
	routes := serve.NewRoutes(DefaultLimits, serve.RouteOptions{Body: 64 << 10, Caller: func(r *http.Request) string {
		uid, _ := r.Context().Value(peerUID{}).(uint32)
		return fmt.Sprintf(" uid=%d", uid)
	}})
	handle := func(pattern string, request func(r *http.Request, uid uint32) (any, error)) {
		routes.Handle(pattern, func(r *http.Request) (any, error) {
			uid, known := r.Context().Value(peerUID{}).(uint32)
			if !known {
				return nil, fail(protocol.CodeRefused, "the caller's user is not known")
			}
			return request(r, uid)
		})
	}
	handle("PUT /v1/networks/{network}", func(r *http.Request, uid uint32) (any, error) {
		var spec protocol.NetworkSpec
		ids, err := pathNumbers(r, "network")
		if err == nil {
			err = routes.ReadBody(r, &spec)
		}
		if err != nil {
			return nil, err
		}
		return m.CreateNetwork(r.Context(), ids[0], uid, spec)
	})
	handle("DELETE /v1/networks/{network}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network")
		if err != nil {
			return nil, err
		}
		return nil, m.RemoveNetwork(r.Context(), ids[0], uid)
	})
	handle("PUT /v1/networks/{network}/uplinks/{host}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network", "host")
		if err != nil {
			return nil, err
		}
		return m.CreateUplink(r.Context(), ids[0], ids[1], uid)
	})
	handle("PUT /v1/networks/{network}/vswitches/{vlan}", func(r *http.Request, uid uint32) (any, error) {
		var spec protocol.VSwitchSpec
		ids, err := pathNumbers(r, "network", "vlan")
		if err == nil {
			err = routes.ReadBody(r, &spec)
		}
		if err != nil {
			return nil, err
		}
		return m.CreateVSwitch(r.Context(), ids[0], ids[1], uid, spec)
	})
	handle("DELETE /v1/networks/{network}/uplinks/{host}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network", "host")
		if err != nil {
			return nil, err
		}
		return nil, m.RemoveUplink(r.Context(), ids[0], ids[1], uid)
	})
	handle("DELETE /v1/networks/{network}/vswitches/{vlan}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network", "vlan")
		if err != nil {
			return nil, err
		}
		return nil, m.RemoveVSwitch(r.Context(), ids[0], ids[1], uid)
	})
	handle("PUT /v1/networks/{network}/vswitches/{vlan}/uplinks/{host}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network", "vlan", "host")
		if err != nil {
			return nil, err
		}
		return nil, m.Attach(r.Context(), ids[0], ids[1], ids[2], uid)
	})
	handle("DELETE /v1/networks/{network}/vswitches/{vlan}/uplinks/{host}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network", "vlan", "host")
		if err != nil {
			return nil, err
		}
		return nil, m.Detach(r.Context(), ids[0], ids[1], ids[2], uid)
	})
	handle("PUT /v1/networks/{network}/domains/{domain}", func(r *http.Request, uid uint32) (any, error) {
		var spec protocol.DomainRouteSpec
		ids, err := pathNumbers(r, "network")
		if err == nil {
			err = routes.ReadBody(r, &spec)
		}
		if err != nil {
			return nil, err
		}
		return m.RouteDomain(r.Context(), ids[0], r.PathValue("domain"), uid, spec)
	})
	handle("DELETE /v1/networks/{network}/domains/{domain}", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network")
		if err != nil {
			return nil, err
		}
		return nil, m.RemoveDomain(r.Context(), ids[0], r.PathValue("domain"), uid)
	})
	handle("PUT /v1/networks/{network}/dns-redirect", func(r *http.Request, uid uint32) (any, error) {
		var spec protocol.DNSRedirectSpec
		ids, err := pathNumbers(r, "network")
		if err == nil {
			err = routes.ReadBody(r, &spec)
		}
		if err != nil {
			return nil, err
		}
		return m.RedirectDNS(r.Context(), ids[0], uid, spec)
	})
	handle("DELETE /v1/networks/{network}/dns-redirect", func(r *http.Request, uid uint32) (any, error) {
		ids, err := pathNumbers(r, "network")
		if err != nil {
			return nil, err
		}
		return nil, m.RemoveDNSRedirect(r.Context(), ids[0], uid)
	})
	handle("PUT /v1/trusted-root", func(r *http.Request, uid uint32) (any, error) {
		var spec protocol.TrustedRootSpec
		if err := routes.ReadBody(r, &spec); err != nil {
			return nil, err
		}
		return m.MakeRoot(r.Context(), uid, spec)
	})
	handle("GET /v1/trusted-root", func(r *http.Request, uid uint32) (any, error) {
		return m.TrustedRoot(r.Context(), uid)
	})
	handle("DELETE /v1/trusted-root", func(r *http.Request, uid uint32) (any, error) {
		return nil, m.UntrustRoot(r.Context(), uid)
	})
	return routes
}

// Serve answers requests on a listener as serve.Serve does, each carrying the user at the other end of its connection.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler, limits serve.Limits) error {
	return serve.Serve(ctx, listener, handler, limits, withPeerUID)
}

// withPeerUID records the user at the other end of a Unix domain socket, as the kernel names it.
func withPeerUID(ctx context.Context, conn net.Conn) context.Context {
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := unix.SyscallConn()
	if err != nil {
		return ctx
	}
	var peer *syscall.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		peer, peerErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || peerErr != nil {
		return ctx
	}
	return context.WithValue(ctx, peerUID{}, peer.Uid)
}

// pathNumbers reads the named path values, each a number written the one way strconv writes it.
func pathNumbers(r *http.Request, names ...string) ([]int, error) {
	numbers := make([]int, len(names))
	for i, name := range names {
		value := r.PathValue(name)
		number, err := strconv.Atoi(value)
		if err != nil || strconv.Itoa(number) != value {
			return nil, fail(protocol.CodeInvalid, "%s: %q is not a number", name, value)
		}
		numbers[i] = number
	}
	return numbers, nil
}
