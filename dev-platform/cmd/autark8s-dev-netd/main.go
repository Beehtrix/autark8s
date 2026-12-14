// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command autark8s-dev-netd is the dev platform's network daemon. systemd starts it with its socket, and it exits when idle.
// Run as root with --remove-roots, it removes every user's root it put in the system trust store, and exits.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/netd"
	"github.com/a-h-i/autark8s/dev-platform/internal/serve"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) == 2 && os.Args[1] == "--remove-roots" {
		removeRoots()
		return
	}
	if len(os.Args) != 1 {
		log.Fatal("usage: autark8s-dev-netd [--remove-roots]")
	}
	listener, err := serve.SystemdListener("autark8s-dev-netd.socket")
	if err != nil {
		log.Fatalf("autark8s-dev-netd: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	handler := netd.NewHandler(netd.NewManager(netd.NewLinux()))
	if err := netd.Serve(ctx, listener, handler, netd.DefaultLimits); err != nil {
		log.Fatalf("autark8s-dev-netd: %v", err)
	}
}

// removeRoots removes every root the daemon put in the system trust store, and names each.
func removeRoots() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	removed, err := netd.RemoveRoots(ctx, netd.NewLinux())
	for _, name := range removed {
		fmt.Printf("removed %s\n", name)
	}
	if err != nil {
		log.Fatalf("autark8s-dev-netd: %v", err)
	}
}
