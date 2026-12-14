// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command autark8s-dev-engined is the dev platform's engine. systemd starts it as the user with its socket, and it
// exits when idle.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/engine"
	"github.com/a-h-i/autark8s/dev-platform/internal/serve"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// rootTimeout bounds bringing the system trust store in line with the record's root as the engine starts.
const rootTimeout = 30 * time.Second

func main() {
	log.SetFlags(0)
	if os.Getuid() == 0 {
		log.Fatal("autark8s-dev-engined: runs as a user, never as root")
	}
	listener, err := serve.SystemdListener("autark8s-dev-engined.socket")
	if err != nil {
		log.Fatalf("autark8s-dev-engined: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	dir, err := engine.StateDir()
	if err != nil {
		log.Fatalf("autark8s-dev-engined: %v", err)
	}
	store, err := engine.OpenStore(ctx, dir)
	if err != nil {
		log.Fatalf("autark8s-dev-engined: %v", err)
	}
	defer store.Close()
	socket, err := protocol.EngineSocket()
	if err != nil {
		log.Fatalf("autark8s-dev-engined: %v", err)
	}
	serverHost, err := engine.NewServerHost(dir, filepath.Dir(socket))
	if err != nil {
		log.Fatalf("autark8s-dev-engined: %v", err)
	}
	e := engine.New(store, protocol.NewNetClient(protocol.NetSocket), engine.NewSysfs(), serverHost, engine.NewServiceHost(dir, filepath.Dir(socket)))
	inLine, cancel := context.WithTimeout(ctx, rootTimeout)
	if err := e.KeepRootInLine(inLine); err != nil {
		log.Printf("autark8s-dev-engined: the root CA: %v", err)
	}
	cancel()
	if err := serve.Serve(ctx, listener, engine.NewHandler(e), engine.DefaultLimits, nil); err != nil {
		log.Printf("autark8s-dev-engined: %v", err)
		os.Exit(1)
	}
}
