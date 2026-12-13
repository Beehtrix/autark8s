// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package serve answers the dev platform's protocol on a socket systemd activates, and exits when idle.
package serve

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// Limits bound what a caller can hold of the server.
type Limits struct {
	// Idle is how long the server stays once no connection is open.
	Idle time.Duration
	// Read is how long a caller has to send a whole request, and to take an answer once its work ends.
	Read time.Duration
	// Work bounds the work of a request whose route sets no bound of its own.
	Work time.Duration
	// Connections is how many connections may be open at once, one more closed as it arrives; zero is no cap.
	Connections int
}

// SystemdListener takes the one socket systemd passes from its unit, such as x.socket, and unsets systemd's variables.
func SystemdListener(unit string) (net.Listener, error) {
	defer unsetSystemdVariables()
	pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID"))
	if pid != os.Getpid() || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("not started by systemd with one socket (" + unit + ")")
	}
	file := os.NewFile(3, unit)
	defer file.Close()
	return net.FileListener(file)
}

func unsetSystemdVariables() {
	for _, name := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "LISTEN_PIDFDID"} {
		_ = os.Unsetenv(name)
	}
}

// Serve answers on a listener until it has been idle with no connection open, or ctx ends; connContext may be nil.
func Serve(ctx context.Context, listener net.Listener, handler http.Handler, limits Limits,
	connContext func(context.Context, net.Conn) context.Context) error {
	var (
		mu   sync.Mutex
		open int
		quit = make(chan struct{})
		once sync.Once
	)
	timer := time.AfterFunc(limits.Idle, func() { once.Do(func() { close(quit) }) })
	server := &http.Server{
		Handler:      handler,
		ReadTimeout:  limits.Read,
		WriteTimeout: limits.Read + limits.Work,
		IdleTimeout:  limits.Idle,
		ConnContext:  connContext,
		ConnState: func(conn net.Conn, state http.ConnState) {
			mu.Lock()
			defer mu.Unlock()
			switch state {
			case http.StateNew:
				open++
				timer.Stop()
				if limits.Connections > 0 && open > limits.Connections {
					_ = conn.Close()
				}
			case http.StateClosed, http.StateHijacked:
				open--
				if open == 0 {
					timer.Reset(limits.Idle)
				}
			}
		},
	}
	stopped := make(chan error, 1)
	go func() {
		select {
		case <-quit:
		case <-ctx.Done():
		}
		stopped <- server.Shutdown(context.WithoutCancel(ctx))
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}
