// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package serve

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// listen opens a socket in a short folder of the test's own.
func listen(t *testing.T) (net.Listener, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "serve")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "test.sock")
	listener, err := net.Listen("unix", socket)
	must(t, err)
	return listener, socket
}

// start serves a handler with limits on a socket of the test's own and returns the socket and the channel Serve ends on.
func start(t *testing.T, handler http.Handler, limits Limits) (string, <-chan error) {
	t.Helper()
	listener, socket := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- Serve(ctx, listener, handler, limits, nil) }()
	t.Cleanup(cancel)
	return socket, ended
}

// client sends requests on a socket, a new connection each.
func client(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}}
}

func wantEnded(t *testing.T, ended <-chan error) {
	t.Helper()
	select {
	case err := <-ended:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the server still runs 30 seconds after its last connection closed")
	}
}

func TestServeEndsWhenNoConnectionEverOpens(t *testing.T) {
	_, ended := start(t, http.NotFoundHandler(), Limits{Idle: 50 * time.Millisecond, Read: time.Second})
	wantEnded(t, ended)
}

func TestServeEndsOnceNoConnectionIsOpen(t *testing.T) {
	socket, ended := start(t, http.NotFoundHandler(), Limits{Idle: 50 * time.Millisecond, Read: time.Minute})
	response, err := client(socket).Get("http://autark8s-dev/")
	must(t, err)
	_ = response.Body.Close()
	wantEnded(t, ended)
}

func TestServeStaysWhileAConnectionIsOpen(t *testing.T) {
	socket, ended := start(t, http.NotFoundHandler(), Limits{Idle: 50 * time.Millisecond, Read: time.Minute})
	conn, err := net.Dial("unix", socket)
	must(t, err)
	defer conn.Close()
	time.Sleep(500 * time.Millisecond)
	select {
	case err := <-ended:
		t.Fatalf("the server ended with a connection open: %v", err)
	default:
	}
	response, err := client(socket).Get("http://autark8s-dev/")
	must(t, err)
	_ = response.Body.Close()
}

func TestServeAnswersARequestInFlightBeforeItEnds(t *testing.T) {
	slow := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("done"))
	})
	socket, ended := start(t, slow, Limits{Idle: 50 * time.Millisecond, Read: time.Second})
	response, err := client(socket).Get("http://autark8s-dev/")
	if err != nil {
		t.Fatalf("the request in flight: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "done" {
		t.Fatalf("answered %q", body)
	}
	wantEnded(t, ended)
}

func TestAConnectionOverTheLimitIsClosed(t *testing.T) {
	socket, _ := start(t, http.NotFoundHandler(), Limits{Idle: time.Minute, Read: time.Minute, Connections: 2})
	var held []net.Conn
	for range 2 {
		conn, err := net.Dial("unix", socket)
		must(t, err)
		defer conn.Close()
		_, err = conn.Write([]byte("PUT /v1/networks/0 HTTP/1.1\r\n"))
		must(t, err)
		held = append(held, conn)
	}
	extra, err := net.Dial("unix", socket)
	must(t, err)
	defer extra.Close()
	must(t, extra.SetReadDeadline(time.Now().Add(30*time.Second)))
	if _, err := extra.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("the third connection was not closed: %v", err)
	}
	for _, conn := range held {
		must(t, conn.SetReadDeadline(time.Now().Add(200*time.Millisecond)))
		if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("a connection within the limit was closed: %v", err)
		}
	}
}

func TestARequestWhoseBodyNeverComesIsCutOff(t *testing.T) {
	limits := Limits{Idle: time.Minute, Read: 200 * time.Millisecond, Work: time.Minute}
	routes := NewRoutes(limits, RouteOptions{Body: 1 << 10})
	routes.Handle("PUT /thing", func(r *http.Request) (any, error) {
		var into struct{}
		return nil, routes.ReadBody(r, &into)
	})
	socket, _ := start(t, routes, limits)
	conn, err := net.Dial("unix", socket)
	must(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte("PUT /thing HTTP/1.1\r\nHost: autark8s-dev\r\nContent-Length: 100\r\n\r\n{"))
	must(t, err)
	must(t, conn.SetReadDeadline(time.Now().Add(30*time.Second)))
	answer, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("the server kept the connection open: %v", err)
	}
	if !strings.Contains(string(answer), "400 Bad Request") || !strings.Contains(string(answer), "the request's body") {
		t.Errorf("the server answered %q", answer)
	}
}

func TestARouteThatWorksPastTheServersWriteTimeoutIsAnswered(t *testing.T) {
	limits := Limits{Idle: time.Minute, Read: 100 * time.Millisecond, Work: 100 * time.Millisecond}
	routes := NewRoutes(limits, RouteOptions{Body: 1 << 10})
	routes.HandleWithin("POST /copy", 5*time.Second, func(*http.Request) (any, error) {
		time.Sleep(600 * time.Millisecond)
		return "copied", nil
	})
	socket, _ := start(t, routes, limits)
	response, err := client(socket).Post("http://autark8s-dev/copy", "application/json", nil)
	if err != nil {
		t.Fatalf("the answer was cut off at the server's write timeout: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != `"copied"` {
		t.Errorf("answered HTTP %d %q", response.StatusCode, body)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const helperEnv = "SERVE_TEST_SYSTEMD_HELPER"

// TestSystemdListenerHelper is the process the tests below start: it takes fd 3 as a service of a socket unit does,
// then prints the environment of a child it starts.
func TestSystemdListenerHelper(t *testing.T) {
	if os.Getenv(helperEnv) == "" {
		t.Skip("started by another test")
	}
	t.Setenv("LISTEN_PID", strconv.Itoa(os.Getpid()))
	listener, err := SystemdListener("x.socket")
	must(t, err)
	defer listener.Close()
	out, err := exec.Command("env").Output()
	must(t, err)
	_, _ = os.Stdout.Write(out)
}

func TestSystemdListenerLeavesNoSocketVariablesToChildren(t *testing.T) {
	listener, _ := listen(t)
	file, err := listener.(*net.UnixListener).File()
	must(t, err)
	defer file.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSystemdListenerHelper$")
	cmd.Env = append(os.Environ(), helperEnv+"=1", "LISTEN_FDS=1", "LISTEN_PIDFDID=7", "LISTEN_FDNAMES=x")
	cmd.ExtraFiles = []*os.File{file}
	out, err := cmd.CombinedOutput()
	must(t, err)
	if strings.Contains(string(out), "LISTEN_") {
		t.Fatalf("a child of the service inherited systemd's variables:\n%s", out)
	}
	if !strings.Contains(string(out), helperEnv+"=1") {
		t.Fatalf("the child's environment lost the rest of the service's:\n%s", out)
	}
}

func TestSystemdListenerRefusesAProcessSystemdDidNotStart(t *testing.T) {
	t.Setenv("LISTEN_PID", "1")
	t.Setenv("LISTEN_FDS", "1")
	if _, err := SystemdListener("x.socket"); err == nil {
		t.Fatal("a listener was taken by a process systemd did not start")
	}
	if os.Getenv("LISTEN_FDS") != "" {
		t.Fatal("systemd's variables stayed in the environment")
	}
}
