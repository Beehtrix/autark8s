// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// sshServer serves SSH on loopback with a host key, taking only the admin key: the command "list" prints two lines,
// any other fails, saying so on stderr.
func sshServer(t *testing.T, host ssh.Signer, admin ssh.PublicKey) netip.AddrPort {
	t.Helper()
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(key.Marshal(), admin.Marshal()) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	config.AddHostKey(host)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSSH(conn, config)
		}
	}()
	return netip.MustParseAddrPort(listener.Addr().String())
}

func serveSSH(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for request := range channels {
		channel, inner, err := request.Accept()
		if err != nil {
			return
		}
		for r := range inner {
			if r.Type != "exec" {
				_ = r.Reply(false, nil)
				continue
			}
			_ = r.Reply(true, nil)
			command := string(r.Payload[4:])
			status := uint32(0)
			if command == "list" {
				_, _ = channel.Write([]byte("admin\nw-me\n"))
			} else {
				_, _ = channel.Stderr().Write([]byte("Error: unknown command\n"))
				status = 1
			}
			_, _ = channel.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, status))
			_ = channel.Close()
		}
	}
}

func TestTheEngineDrivesAGitServiceOnlyWithItsHostKeyAndAdminKey(t *testing.T) {
	host, admin := newSigner(t), newSigner(t)
	at := sshServer(t, host, admin.PublicKey())
	conn, err := dialGit(ctxTests, GitServer{At: at, HostKey: host.PublicKey(), Admin: admin})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for range 2 {
		if out, err := conn.Run(ctxTests, "list"); err != nil || out != "admin\nw-me\n" {
			t.Fatalf("list: %q, %v", out, err)
		}
	}
	if _, err := conn.Run(ctxTests, "repo nonsense"); err == nil || !strings.Contains(err.Error(), "Error: unknown command") ||
		!strings.Contains(err.Error(), `"repo nonsense"`) {
		t.Errorf("a refused command: %v", err)
	}
	if _, err := dialGit(ctxTests, GitServer{At: at, HostKey: newSigner(t).PublicKey(), Admin: admin}); err == nil {
		t.Error("a server showing another host key was driven")
	}
	if _, err := dialGit(ctxTests, GitServer{At: at, HostKey: host.PublicKey(), Admin: newSigner(t)}); err == nil {
		t.Error("another admin key was taken")
	}
}

func TestTheGitServicesHostKeyIsMadeOnceAndIsTheUsersAlone(t *testing.T) {
	folder := t.TempDir()
	if _, err := readGitHostKey(folder); !os.IsNotExist(err) {
		t.Fatalf("before it is made: %v", err)
	}
	made, err := gitHostKey(folder)
	if err != nil {
		t.Fatal(err)
	}
	again, err := gitHostKey(folder)
	if err != nil || !bytes.Equal(again.Marshal(), made.Marshal()) {
		t.Fatalf("read again: %v", err)
	}
	private := filepath.Join(folder, "data", gitHostKeyFile)
	info, err := os.Stat(private)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the private key's file: %v, %v", info, err)
	}
	public, err := os.ReadFile(private + ".pub")
	if err != nil || strings.TrimSpace(string(public)) != authorizedKey(made) {
		t.Errorf("the public key's file: %q, %v", public, err)
	}
}
