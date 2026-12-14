// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command autark8s-dev operates the dev platform's engine through its socket.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

var usage = "Usage: autark8s-dev namespace|server|vswitch|service|zone|repo|git-key|ca <command>\n\n" +
	"Namespaces:\n" +
	"  namespace create <name> --gateway <address/prefix> [--gateway ...] [--json]\n" +
	"      record a namespace and make its network\n" +
	"  namespace ls [--json]\n" +
	"      list every namespace, and whether its network is on the workstation\n" +
	"  namespace up <name> [--json]\n" +
	"      make a namespace's network again, as after a restart of the workstation\n" +
	"  namespace rm <name> [--json]\n" +
	"      remove a namespace's servers, vSwitches and network, then the namespace\n\n" +
	"Servers:\n" +
	"  server create --namespace <name> [--name <name>] --image <path> --memory-mib <MiB> --cpus <n>\n" +
	"                --drive type=nvme|ssd|hdd,capacity_gib=<GiB>[,model=<model>][,serial=<serial>] [--drive ...]\n" +
	"                --address <address> --ssh-key <public key file> [--ssh-key ...]\n" +
	"                [--mac <MAC address>] [--resolver <address>] [--json]\n" +
	"      create a server from a base OS image, and start it; the first drive holds the image\n" +
	"  server ls [--namespace <name>] [--json]\n" +
	"      list every server, or one namespace's\n" +
	"  server show <id> [--json]\n" +
	"      show one server in full\n" +
	"  server stop <id> [--json]\n" +
	"      shut a server down, cutting its power if its guest has not shut down within " + fmt.Sprintf("%d seconds", protocol.StopLimit/time.Second) + "\n" +
	"  server start <id> [--json]\n" +
	"      start a server again from its drives\n" +
	"  server reset <id> [--json]\n" +
	"      reset a running server without asking its guest, as a provider's hardware reset does\n" +
	"  server rm <id> [--json]\n" +
	"      stop a server and remove it with its drives and uplink, detached from every vSwitch\n\n" +
	"vSwitches:\n" +
	"  vswitch create --namespace <name> [--name <name>] --vlan <ID> --gateway <address/prefix> [--gateway ...] [--json]\n" +
	"      create a vSwitch on a VLAN ID, " + vlanRange + ", with the workstation's gateway on each of its subnets\n" +
	"  vswitch ls [--namespace <name>] [--json]\n" +
	"      list every vSwitch, or one namespace's\n" +
	"  vswitch show <id> [--json]\n" +
	"      show one vSwitch in full, with the servers attached to it\n" +
	"  vswitch attach <id> <server id> [--json]\n" +
	"      attach a server of the vSwitch's namespace: its uplink carries the VLAN, which the server tags itself\n" +
	"  vswitch detach <id> <server id> [--json]\n" +
	"      detach a server from the vSwitch\n" +
	"  vswitch rm <id> [--json]\n" +
	"      detach the vSwitch's servers and remove it\n\n" +
	"Services (a namespace's DNS service is made, started again and removed with it; its Git service starts on demand):\n" +
	"  service ls [--namespace <name>] [--json]\n" +
	"      list every namespace's services, or one namespace's, without their keys\n" +
	"  service show dns|git --namespace <name> [--json]\n" +
	"      show a namespace's service in full: for DNS its address, zones and TSIG key, secret included; for Git its\n" +
	"      address and its known_hosts line\n" +
	"  service stop dns|git --namespace <name> [--json]\n" +
	"      stop a namespace's service\n" +
	"  service start dns|git --namespace <name> [--json]\n" +
	"      start a namespace's service, making its network first when it is missing; the first start of git makes it\n" +
	"  service rm git --namespace <name> [--json]\n" +
	"      remove a namespace's Git service with its repositories and keys\n\n" +
	"Zones:\n" +
	"  zone add <name> --namespace <name> [--json]\n" +
	"      add a zone, a name ending in .internal, to a namespace's DNS service; the workstation resolves it there\n" +
	"  zone ls --namespace <name> [--json]\n" +
	"      list a namespace's zones\n" +
	"  zone rm <name> --namespace <name> [--json]\n" +
	"      remove a zone and every record in it\n\n" +
	"Repositories of a namespace's Git service:\n" +
	"  repo add <name> --namespace <name> [--json]\n" +
	"      add a repository, pushed to and cloned from at ssh://git@<gateway>:" + fmt.Sprint(gitPort) + "/<name>.git\n" +
	"  repo ls --namespace <name> [--json]\n" +
	"      list a namespace's repositories\n" +
	"  repo rm <name> --namespace <name> [--json]\n" +
	"      remove a repository and its history\n\n" +
	"Keys of a namespace's Git service, each for every repository of the namespace:\n" +
	"  git-key add <name> --namespace <name> --key <public key file> --access read|write [--json]\n" +
	"      register a public key: read clones, write also pushes\n" +
	"  git-key ls --namespace <name> [--json]\n" +
	"      list a namespace's Git keys\n" +
	"  git-key rm <name> --namespace <name> [--json]\n" +
	"      remove a Git key\n\n" +
	"The CA, one for all your namespaces, whose root the workstation trusts for names under .internal and private addresses:\n" +
	"  ca show [--json]\n" +
	"      print the root, making the CA and having the workstation trust its root when there is none\n" +
	"  ca rm [--json]\n" +
	"      remove the CA from the engine and its root from the workstation's trust store, once no namespace exists\n"

// gitPort is the port of every Git service, in the usage.
const gitPort = 2222

// vlanRange is the VLAN IDs a vSwitch may have, in words.
var vlanRange = fmt.Sprintf("%d to %d", protocol.MinVLAN, protocol.MaxVLAN)

func main() {
	ctx, stop := untilSignal(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	status := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(status)
}

// signalled is the cause of a context a signal ended.
type signalled struct{ signal syscall.Signal }

func (s signalled) Error() string { return s.signal.String() }

// untilSignal returns a context that one of the signals ends, with the signal as its cause.
func untilSignal(parent context.Context, signals ...os.Signal) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	received := make(chan os.Signal, 1)
	signal.Notify(received, signals...)
	go func() {
		select {
		case s := <-received:
			cancel(signalled{signal: s.(syscall.Signal)})
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(received)
		cancel(nil)
	}
}

// errUsage: the command was used wrongly; its exit status is 2.
var errUsage = errors.New("wrong use")

// run carries out one command and returns its exit status: 0 done, 1 failed, 2 used wrongly, 128 and the signal's
// number when a signal ended it.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) < 2 || !slices.Contains([]string{"namespace", "server", "vswitch", "service", "zone", "repo", "git-key", "ca"}, args[0]) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	noun, command, rest := args[0], args[1], args[2:]
	flags := flag.NewFlagSet("autark8s-dev "+noun+" "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	asJSON := flags.Bool("json", false, "print JSON for scripts")
	var send request
	switch noun {
	case "namespace":
		send = namespaceCommand(command, flags)
	case "server":
		send = serverCommand(command, flags)
	case "service":
		send = serviceCommand(command, flags)
	case "zone":
		send = zoneCommand(command, flags)
	case "repo":
		send = repoCommand(command, flags)
	case "git-key":
		send = gitKeyCommand(command, flags)
	case "ca":
		send = caCommand(command)
	default:
		send = vswitchCommand(command, flags)
	}
	names, err := parse(flags, rest)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	socket, err := protocol.EngineSocket()
	if err != nil {
		return report(stderr, *asJSON, &protocol.Error{Code: protocol.CodeUnavailable, Source: protocol.SourceEngine, Message: err.Error()})
	}
	var usageErr *usageError
	answer, err := send(ctx, protocol.NewEngineClient(socket), names)
	var stopped signalled
	switch {
	case err != nil && errors.As(context.Cause(ctx), &stopped):
		return 128 + int(stopped.signal)
	case errors.As(err, &usageErr):
		fmt.Fprintf(stderr, "autark8s-dev: %s\n", usageErr.message)
		return 2
	case errors.Is(err, errUsage):
		fmt.Fprint(stderr, usage)
		return 2
	case err == nil && answer != nil:
		err = answer(stdout, *asJSON)
	}
	if err != nil {
		return report(stderr, *asJSON, explain(err, socket))
	}
	return 0
}

// reply prints a command's answer, as JSON for scripts or for a person.
type reply func(w io.Writer, asJSON bool) error

// request sends a command's request to the engine, and returns what prints its answer.
type request func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error)

// usageError is a wrong use the command can name.
type usageError struct{ message string }

func (u *usageError) Error() string { return u.message }

func wrongUse(format string, args ...any) error {
	return &usageError{message: fmt.Sprintf(format, args...)}
}

// namespaceCommand declares a namespace command's flags, and returns what sends its request.
func namespaceCommand(command string, flags *flag.FlagSet) request {
	var gateways gatewayList
	if command == "create" {
		flags.Var(&gateways, "gateway", "a gateway address with its prefix length, such as 198.51.100.1/24; repeat for more")
	}
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		shown := func(ns protocol.Namespace, err error) (reply, error) {
			return func(w io.Writer, asJSON bool) error { return showNamespaces(w, asJSON, ns, []protocol.Namespace{ns}) }, err
		}
		switch {
		case command == "ls" && len(names) == 0:
			namespaces, err := client.Namespaces(ctx)
			return func(w io.Writer, asJSON bool) error {
				return showNamespaces(w, asJSON, protocol.NamespaceList{Namespaces: namespaces}, namespaces)
			}, err
		case command == "create" && len(names) == 1:
			if len(gateways) == 0 {
				return nil, wrongUse("namespace create needs at least one --gateway, such as --gateway 198.51.100.1/24")
			}
			return shown(client.CreateNamespace(ctx, names[0], protocol.NamespaceSpec{Gateways: gateways}))
		case command == "up" && len(names) == 1:
			return shown(client.MakeNetwork(ctx, names[0]))
		case command == "rm" && len(names) == 1:
			return nil, client.RemoveNamespace(ctx, names[0])
		default:
			return nil, errUsage
		}
	}
}

// serverCommand declares a server command's flags, and returns what sends its request.
func serverCommand(command string, flags *flag.FlagSet) request {
	var (
		spec      protocol.ServerSpec
		drives    driveList
		keys      stringList
		namespace string
		address   addrFlag
		resolver  addrFlag
	)
	switch command {
	case "create":
		flags.StringVar(&spec.Namespace, "namespace", "", "the namespace the server is in")
		flags.StringVar(&spec.Name, "name", "", "the server's name, unique in its namespace, and its hostname; optional")
		flags.StringVar(&spec.Image, "image", "", "the base OS image, qcow2 or raw, copied onto the first drive")
		flags.IntVar(&spec.MemoryMiB, "memory-mib", 0, "the server's memory in MiB")
		flags.IntVar(&spec.CPUs, "cpus", 0, "the server's CPUs")
		flags.Var(&drives, "drive", "a drive: type=nvme|ssd|hdd,capacity_gib=<GiB>[,model=<model>][,serial=<serial>]; repeat for more")
		flags.StringVar(&spec.MAC, "mac", "", "the uplink's MAC address; a locally administered one is made when left out")
		flags.Var(&address, "address", "the server's address, in one of its namespace's ranges")
		flags.Var(&keys, "ssh-key", "a public key file whose keys root accepts; repeat for more")
		flags.Var(&resolver, "resolver", "the DNS server the server uses (default: its namespace's DNS service, on the first gateway)")
	case "ls":
		flags.StringVar(&namespace, "namespace", "", "list only this namespace's servers")
	}
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		shown := func(s protocol.Server, err error) (reply, error) {
			return func(w io.Writer, asJSON bool) error { return showServers(w, asJSON, s, []protocol.Server{s}) }, err
		}
		switch {
		case command == "create" && len(names) == 0:
			if err := completeSpec(&spec, drives, keys, address, resolver); err != nil {
				return nil, err
			}
			return shown(client.CreateServer(ctx, spec))
		case command == "ls" && len(names) == 0:
			servers, err := client.Servers(ctx, namespace)
			return func(w io.Writer, asJSON bool) error {
				return showServers(w, asJSON, protocol.ServerList{Servers: servers}, servers)
			}, err
		case command == "show" && len(names) == 1:
			s, err := client.Server(ctx, names[0])
			return func(w io.Writer, asJSON bool) error { return showServer(w, asJSON, s) }, err
		case command == "start" && len(names) == 1:
			return shown(client.StartServer(ctx, names[0]))
		case command == "stop" && len(names) == 1:
			return shown(client.StopServer(ctx, names[0]))
		case command == "reset" && len(names) == 1:
			return shown(client.ResetServer(ctx, names[0]))
		case command == "rm" && len(names) == 1:
			return nil, client.RemoveServer(ctx, names[0])
		default:
			return nil, errUsage
		}
	}
}

// vswitchCommand declares a vSwitch command's flags, and returns what sends its request.
func vswitchCommand(command string, flags *flag.FlagSet) request {
	var (
		spec      protocol.ProviderVSwitchSpec
		gateways  gatewayList
		namespace string
	)
	switch command {
	case "create":
		flags.StringVar(&spec.Namespace, "namespace", "", "the namespace the vSwitch is in")
		flags.StringVar(&spec.Name, "name", "", "the vSwitch's name, unique in its namespace; optional")
		flags.IntVar(&spec.VLAN, "vlan", 0, "the vSwitch's VLAN ID, "+vlanRange)
		flags.Var(&gateways, "gateway", "the workstation's gateway on a subnet, such as 192.0.2.1/24; repeat for more")
	case "ls":
		flags.StringVar(&namespace, "namespace", "", "list only this namespace's vSwitches")
	}
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		shown := func(v protocol.ProviderVSwitch, err error) (reply, error) {
			return func(w io.Writer, asJSON bool) error {
				return showVSwitches(w, asJSON, v, []protocol.ProviderVSwitch{v})
			}, err
		}
		switch {
		case command == "create" && len(names) == 0:
			switch {
			case spec.Namespace == "":
				return nil, wrongUse("vswitch create needs --namespace")
			case spec.VLAN == 0:
				return nil, wrongUse("vswitch create needs --vlan, a VLAN ID from %d to %d", protocol.MinVLAN, protocol.MaxVLAN)
			case len(gateways) == 0:
				return nil, wrongUse("vswitch create needs at least one --gateway, such as --gateway 192.0.2.1/24")
			}
			spec.Gateways = gateways
			return shown(client.CreateVSwitch(ctx, spec))
		case command == "ls" && len(names) == 0:
			switches, err := client.VSwitches(ctx, namespace)
			return func(w io.Writer, asJSON bool) error {
				return showVSwitches(w, asJSON, protocol.ProviderVSwitchList{VSwitches: switches}, switches)
			}, err
		case command == "show" && len(names) == 1:
			v, err := client.VSwitch(ctx, names[0])
			if err != nil {
				return nil, err
			}
			servers, err := client.Servers(ctx, v.Namespace)
			return func(w io.Writer, asJSON bool) error { return showVSwitch(w, asJSON, v, servers) }, err
		case command == "attach" && len(names) == 2:
			return shown(client.Attach(ctx, names[0], names[1]))
		case command == "detach" && len(names) == 2:
			return shown(client.Detach(ctx, names[0], names[1]))
		case command == "rm" && len(names) == 1:
			return nil, client.RemoveVSwitch(ctx, names[0])
		default:
			return nil, errUsage
		}
	}
}

// serviceCommand declares a service command's flags, and returns what sends its request.
func serviceCommand(command string, flags *flag.FlagSet) request {
	var namespace string
	flags.StringVar(&namespace, "namespace", "", "the namespace the service is in")
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		shown := func(s protocol.Service, err error) (reply, error) {
			return func(w io.Writer, asJSON bool) error { return showService(w, asJSON, s) }, err
		}
		if command == "ls" && len(names) == 0 {
			services, err := client.Services(ctx, namespace)
			return func(w io.Writer, asJSON bool) error {
				return showServices(w, asJSON, protocol.ServiceList{Services: services}, services)
			}, err
		}
		if len(names) != 1 || !slices.Contains([]string{"show", "start", "stop", "rm"}, command) {
			return nil, errUsage
		}
		if namespace == "" {
			return nil, wrongUse("service %s needs --namespace", command)
		}
		kind := protocol.ServiceKind(names[0])
		switch command {
		case "show":
			return shown(client.Service(ctx, namespace, kind))
		case "start":
			return shown(client.StartService(ctx, namespace, kind))
		case "stop":
			return shown(client.StopService(ctx, namespace, kind))
		default:
			return nil, client.RemoveService(ctx, namespace, kind)
		}
	}
}

// zoneCommand declares a zone command's flags, and returns what sends its request.
func zoneCommand(command string, flags *flag.FlagSet) request {
	var namespace string
	flags.StringVar(&namespace, "namespace", "", "the namespace whose DNS service holds the zone")
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		var zones []string
		var err error
		switch {
		case namespace == "" && slices.Contains([]string{"add", "ls", "rm"}, command):
			return nil, wrongUse("zone %s needs --namespace", command)
		case command == "ls" && len(names) == 0:
			zones, err = client.Zones(ctx, namespace)
		case command == "add" && len(names) == 1:
			zones, err = client.AddZone(ctx, namespace, names[0])
		case command == "rm" && len(names) == 1:
			zones, err = client.RemoveZone(ctx, namespace, names[0])
		default:
			return nil, errUsage
		}
		return func(w io.Writer, asJSON bool) error { return showZones(w, asJSON, zones) }, err
	}
}

// repoCommand declares a repository command's flags, and returns what sends its request.
func repoCommand(command string, flags *flag.FlagSet) request {
	var namespace string
	flags.StringVar(&namespace, "namespace", "", "the namespace whose Git service holds the repository")
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		var repositories []protocol.Repository
		var err error
		switch {
		case namespace == "" && slices.Contains([]string{"add", "ls", "rm"}, command):
			return nil, wrongUse("repo %s needs --namespace", command)
		case command == "ls" && len(names) == 0:
			repositories, err = client.Repositories(ctx, namespace)
		case command == "add" && len(names) == 1:
			repositories, err = client.AddRepository(ctx, namespace, names[0])
		case command == "rm" && len(names) == 1:
			repositories, err = client.RemoveRepository(ctx, namespace, names[0])
		default:
			return nil, errUsage
		}
		return func(w io.Writer, asJSON bool) error { return showRepositories(w, asJSON, repositories) }, err
	}
}

// gitKeyCommand declares a Git key command's flags, and returns what sends its request.
func gitKeyCommand(command string, flags *flag.FlagSet) request {
	var namespace, keyFile, access string
	flags.StringVar(&namespace, "namespace", "", "the namespace whose Git service holds the key")
	if command == "add" {
		flags.StringVar(&keyFile, "key", "", "a file of one public key")
		flags.StringVar(&access, "access", "", "read or write")
	}
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		var keys []protocol.GitKey
		var err error
		switch {
		case namespace == "" && slices.Contains([]string{"add", "ls", "rm"}, command):
			return nil, wrongUse("git-key %s needs --namespace", command)
		case command == "ls" && len(names) == 0:
			keys, err = client.GitKeys(ctx, namespace)
		case command == "add" && len(names) == 1:
			spec, specErr := gitKeySpec(keyFile, access)
			if specErr != nil {
				return nil, specErr
			}
			keys, err = client.AddGitKey(ctx, namespace, names[0], spec)
		case command == "rm" && len(names) == 1:
			keys, err = client.RemoveGitKey(ctx, namespace, names[0])
		default:
			return nil, errUsage
		}
		return func(w io.Writer, asJSON bool) error { return showGitKeys(w, asJSON, keys) }, err
	}
}

// caCommand returns what sends a root CA command's request.
func caCommand(command string) request {
	return func(ctx context.Context, client *protocol.EngineClient, names []string) (reply, error) {
		switch {
		case command == "show" && len(names) == 0:
			root, err := client.ShowCA(ctx)
			return func(w io.Writer, asJSON bool) error {
				if asJSON {
					return printJSON(w, root)
				}
				_, err := io.WriteString(w, root.Certificate)
				return err
			}, err
		case command == "rm" && len(names) == 0:
			return nil, client.RemoveCA(ctx)
		default:
			return nil, errUsage
		}
	}
}

// gitKeySpec reads a key file of one public key, and checks the access.
func gitKeySpec(keyFile, access string) (protocol.GitKeySpec, error) {
	switch {
	case keyFile == "":
		return protocol.GitKeySpec{}, wrongUse("git-key add needs --key, a file of one public key, such as ~/.ssh/id_ed25519.pub")
	case access != string(protocol.GitRead) && access != string(protocol.GitWrite):
		return protocol.GitKeySpec{}, wrongUse("git-key add needs --access read or --access write")
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return protocol.GitKeySpec{}, wrongUse("the key file: %v", err)
	}
	if strings.Contains(string(raw), "PRIVATE KEY") {
		return protocol.GitKeySpec{}, wrongUse("%s is a private key: give its public key, such as %s.pub", keyFile, keyFile)
	}
	var keys []string
	for line := range strings.Lines(string(raw)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			keys = append(keys, line)
		}
	}
	if len(keys) != 1 {
		return protocol.GitKeySpec{}, wrongUse("%s holds %d keys: give a file of one", keyFile, len(keys))
	}
	return protocol.GitKeySpec{Key: keys[0], Access: protocol.GitAccess(access)}, nil
}

// completeSpec checks that a create names what it needs, and reads its image's absolute path and its key files.
func completeSpec(spec *protocol.ServerSpec, drives driveList, keyFiles stringList, address, resolver addrFlag) error {
	switch {
	case spec.Namespace == "":
		return wrongUse("server create needs --namespace")
	case spec.Image == "":
		return wrongUse("server create needs --image, the path of a base OS image")
	case spec.MemoryMiB == 0 || spec.CPUs == 0:
		return wrongUse("server create needs --memory-mib and --cpus")
	case len(drives) == 0:
		return wrongUse("server create needs at least one --drive, such as --drive type=nvme,capacity_gib=20")
	case !address.IsValid():
		return wrongUse("server create needs --address, the server's address in its namespace")
	case len(keyFiles) == 0:
		return wrongUse("server create needs at least one --ssh-key, a public key file, such as ~/.ssh/id_ed25519.pub")
	}
	image, err := filepath.Abs(spec.Image)
	if err != nil {
		return err
	}
	spec.Image, spec.Drives, spec.Address, spec.Resolver = image, drives, address.Addr, resolver.Addr
	for _, path := range keyFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			return wrongUse("the SSH key file: %v", err)
		}
		if strings.Contains(string(raw), "PRIVATE KEY") {
			return wrongUse("%s is a private key: give its public key, such as %s.pub", path, path)
		}
		for line := range strings.Lines(string(raw)) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				spec.SSHKeys = append(spec.SSHKeys, line)
			}
		}
	}
	return nil
}

// report prints a failure, as the protocol's error body with --json, and returns the exit status 1.
func report(stderr io.Writer, asJSON bool, failure *protocol.Error) int {
	if asJSON {
		_ = json.NewEncoder(stderr).Encode(protocol.ErrorBody{Error: failure})
	} else {
		fmt.Fprintf(stderr, "autark8s-dev: %s\n", failure.Message)
	}
	return 1
}

// parse reads flags wherever they stand among the arguments, and returns the arguments that are not flags.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

type gatewayList []netip.Prefix

func (g *gatewayList) String() string { return fmt.Sprint(*g) }

func (g *gatewayList) Set(value string) error {
	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		return fmt.Errorf("%q is not an address with a prefix length, such as 198.51.100.1/24", value)
	}
	*g = append(*g, prefix)
	return nil
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

type addrFlag struct{ netip.Addr }

func (a *addrFlag) Set(value string) error {
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return fmt.Errorf("%q is not an IP address, such as 198.51.100.10", value)
	}
	a.Addr = addr
	return nil
}

type driveList []protocol.Drive

func (d *driveList) String() string { return fmt.Sprint(*d) }

// Set reads one drive, as comma-separated keys and values: type and capacity_gib, and optionally model and serial.
func (d *driveList) Set(value string) error {
	var drive protocol.Drive
	for field := range strings.SplitSeq(value, ",") {
		key, val, ok := strings.Cut(field, "=")
		switch {
		case !ok:
			return fmt.Errorf("%q is not key=value", field)
		case key == "type":
			drive.Type = protocol.DriveType(val)
		case key == "capacity_gib":
			gib, err := strconv.Atoi(val)
			if err != nil {
				return fmt.Errorf("capacity_gib %q is not a whole number", val)
			}
			drive.CapacityGiB = gib
		case key == "model":
			drive.Model = val
		case key == "serial":
			drive.Serial = val
		default:
			return fmt.Errorf("a drive has no %q: it takes type, capacity_gib, model and serial", key)
		}
	}
	if drive.Type == "" || drive.CapacityGiB == 0 {
		return errors.New("a drive needs a type and a capacity_gib, such as type=nvme,capacity_gib=20")
	}
	*d = append(*d, drive)
	return nil
}

func printJSON(w io.Writer, answer any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(answer)
}

// showNamespaces writes the answer as JSON, or the namespaces as a table.
func showNamespaces(w io.Writer, asJSON bool, answer any, namespaces []protocol.Namespace) error {
	if asJSON {
		return printJSON(w, answer)
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "NAME\tNETWORK\tGATEWAYS\tSTATUS")
	for _, ns := range namespaces {
		fmt.Fprintf(table, "%s\t%d\t%s\t%s\n", ns.Name, ns.Network, joinGateways(ns.Gateways), namespaceStatus(ns))
	}
	return table.Flush()
}

// namespaceStatus is "up" or "down" for the namespace's network, or "creating" for a namespace not yet created.
func namespaceStatus(ns protocol.Namespace) string {
	switch {
	case ns.State == protocol.NamespaceCreating:
		return "creating"
	case ns.NetworkExists:
		return "up"
	default:
		return "down"
	}
}

// showServers writes the answer as JSON, or the servers as a table.
func showServers(w io.Writer, asJSON bool, answer any, servers []protocol.Server) error {
	if asJSON {
		return printJSON(w, answer)
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tNAMESPACE\tADDRESS\tHARDWARE\tSTATUS")
	for _, s := range servers {
		name := s.Name
		if name == "" {
			name = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, name, s.Namespace, s.Address, hardware(s), serverStatus(s))
	}
	return table.Flush()
}

// hardware is a server's CPUs, memory and drives in short, such as "2 CPUs, 2048 MiB, nvme 20G + hdd 4000G".
func hardware(s protocol.Server) string {
	drives := make([]string, len(s.Drives))
	for i, d := range s.Drives {
		drives[i] = fmt.Sprintf("%s %dG", d.Type, d.CapacityGiB)
	}
	return fmt.Sprintf("%d CPUs, %d MiB, %s", s.CPUs, s.MemoryMiB, strings.Join(drives, " + "))
}

// serverStatus is the VM's state, or "creating" or "removing" for a server whose creation or removal has not ended.
func serverStatus(s protocol.Server) string {
	if s.State == protocol.ServerCreating || s.State == protocol.ServerRemoving {
		return string(s.State)
	}
	return string(s.VM)
}

// showServer writes one server in full, as JSON or as a field on each line.
func showServer(w io.Writer, asJSON bool, s protocol.Server) error {
	if asJSON {
		return printJSON(w, s)
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(field, format string, args ...any) {
		fmt.Fprintf(table, "%s:\t"+format+"\n", append([]any{field}, args...)...)
	}
	row("ID", "%s", s.ID)
	if s.Name != "" {
		row("Name", "%s", s.Name)
	}
	row("Namespace", "%s", s.Namespace)
	row("Status", "%s", serverStatus(s))
	row("Address", "%s/%d via %s", s.Address, s.Gateway.Bits(), s.Gateway.Addr())
	row("Resolver", "%s", s.Resolver)
	row("MAC", "%s", s.MAC)
	row("CPUs", "%d", s.CPUs)
	row("Memory", "%d MiB", s.MemoryMiB)
	for i, d := range s.Drives {
		model := d.Model
		if model == "" {
			model = "QEMU's"
		}
		row(fmt.Sprintf("Drive %d", i), "%s, %d GiB, model %s, serial %s", d.Type, d.CapacityGiB, model, d.Serial)
	}
	row("Image", "%s", s.Image)
	for _, key := range s.SSHKeys {
		row("SSH key", "%s", shortKey(key))
	}
	row("Unit", "%s", s.Unit)
	row("Uplink", "%s", s.Uplink)
	row("vSwitches", "%s", orNone(strings.Join(s.VSwitches, ", ")))
	row("Files", "%s", s.Files)
	row("Console", "%s", filepath.Join(s.Files, "console.log"))
	return table.Flush()
}

// showServices writes the answer as JSON, or the services as a table.
func showServices(w io.Writer, asJSON bool, answer any, services []protocol.Service) error {
	if asJSON {
		return printJSON(w, answer)
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "NAMESPACE\tSERVICE\tSTATUS\tADDRESS\tZONES")
	for _, s := range services {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", s.Namespace, s.Kind, s.State, s.Address, orNone(strings.Join(s.Zones, ",")))
	}
	return table.Flush()
}

// showService writes a service as JSON, or in full for a person, its key's secret included.
func showService(w io.Writer, asJSON bool, s protocol.Service) error {
	if asJSON {
		return printJSON(w, s)
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(field, format string, args ...any) {
		fmt.Fprintf(table, "%s:\t"+format+"\n", append([]any{field}, args...)...)
	}
	row("Namespace", "%s", s.Namespace)
	row("Service", "%s", s.Kind)
	row("Status", "%s", s.State)
	row("Address", "%s", s.Address)
	if s.Kind == protocol.ServiceDNS {
		row("Zones", "%s", orNone(strings.Join(s.Zones, ", ")))
	}
	if s.KnownHosts != "" {
		row("Known hosts", "%s", s.KnownHosts)
	}
	if s.Key != nil {
		row("Key name", "%s", s.Key.Name)
		row("Algorithm", "%s", s.Key.Algorithm)
		if s.Key.Secret != "" {
			row("Secret", "%s", s.Key.Secret)
		}
	}
	row("Image", "%s", s.Image)
	row("Unit", "%s", s.Unit)
	row("Files", "%s", s.Files)
	return table.Flush()
}

// showZones writes the zones as JSON, or one to a line.
func showZones(w io.Writer, asJSON bool, zones []string) error {
	if zones == nil {
		zones = []string{}
	}
	if asJSON {
		return printJSON(w, protocol.ZoneList{Zones: zones})
	}
	for _, zone := range zones {
		if _, err := fmt.Fprintln(w, zone); err != nil {
			return err
		}
	}
	return nil
}

// showRepositories writes the repositories as JSON, or as a table of their names and URLs.
func showRepositories(w io.Writer, asJSON bool, repositories []protocol.Repository) error {
	if repositories == nil {
		repositories = []protocol.Repository{}
	}
	if asJSON {
		return printJSON(w, protocol.RepositoryList{Repositories: repositories})
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "NAME\tURL")
	for _, r := range repositories {
		fmt.Fprintf(table, "%s\t%s\n", r.Name, r.URL)
	}
	return table.Flush()
}

// showGitKeys writes the keys as JSON, or as a table of their names, access and fingerprints.
func showGitKeys(w io.Writer, asJSON bool, keys []protocol.GitKey) error {
	if keys == nil {
		keys = []protocol.GitKey{}
	}
	if asJSON {
		return printJSON(w, protocol.GitKeyList{Keys: keys})
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "NAME\tACCESS\tFINGERPRINT")
	for _, k := range keys {
		fmt.Fprintf(table, "%s\t%s\t%s\n", k.Name, k.Access, k.Fingerprint)
	}
	return table.Flush()
}

// showVSwitches writes the answer as JSON, or the vSwitches as a table.
func showVSwitches(w io.Writer, asJSON bool, answer any, switches []protocol.ProviderVSwitch) error {
	if asJSON {
		return printJSON(w, answer)
	}
	table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tNAMESPACE\tVLAN\tGATEWAYS\tSERVERS\tSTATUS")
	for _, v := range switches {
		fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", v.ID, orNone(v.Name), v.Namespace, v.VLAN, joinGateways(v.Gateways),
			orNone(strings.Join(v.Servers, ",")), v.State)
	}
	return table.Flush()
}

// showVSwitch writes one vSwitch in full, as JSON or as a field on each line, with the name and address of each
// server attached to it.
func showVSwitch(w io.Writer, asJSON bool, v protocol.ProviderVSwitch, servers []protocol.Server) error {
	if asJSON {
		return printJSON(w, v)
	}
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(field, format string, args ...any) {
		fmt.Fprintf(table, "%s:\t"+format+"\n", append([]any{field}, args...)...)
	}
	row("ID", "%s", v.ID)
	if v.Name != "" {
		row("Name", "%s", v.Name)
	}
	row("Namespace", "%s", v.Namespace)
	row("Status", "%s", v.State)
	row("VLAN", "%d", v.VLAN)
	for _, gateway := range v.Gateways {
		row("Gateway", "%s", gateway)
	}
	if v.Interface == "" {
		row("Interface", "missing: run autark8s-dev namespace up %s to make it again", v.Namespace)
	} else {
		row("Interface", "%s", v.Interface)
	}
	if len(v.Servers) == 0 {
		row("Servers", "none")
	}
	for _, id := range v.Servers {
		i := slices.IndexFunc(servers, func(s protocol.Server) bool { return s.ID == id })
		if i < 0 {
			row("Server", "%s", id)
			continue
		}
		row("Server", "%s, %s, %s", id, orNone(servers[i].Name), servers[i].Address)
	}
	return table.Flush()
}

func joinGateways(gateways []netip.Prefix) string {
	texts := make([]string, len(gateways))
	for i, gateway := range gateways {
		texts[i] = gateway.String()
	}
	return strings.Join(texts, ",")
}

// orNone is a text, or "-" for an empty one.
func orNone(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

// shortKey is a public key's type and comment, without its long middle.
func shortKey(key string) string {
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return key
	}
	short := fields[0] + " " + fields[1][:min(len(fields[1]), 12)] + "..."
	if len(fields) > 2 {
		short += " " + strings.Join(fields[2:], " ")
	}
	return short
}

// explain says what failed, and for an engine that cannot be reached, what to do next.
func explain(err error, socket string) *protocol.Error {
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return answer
	}
	var unreached *protocol.DialError
	if !errors.As(err, &unreached) {
		return &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	unavailable := func(format string, args ...any) *protocol.Error {
		return &protocol.Error{Code: protocol.CodeUnavailable, Source: protocol.SourceEngine, Message: fmt.Sprintf(format, args...)}
	}
	switch unreached.Reason {
	case protocol.SocketMissing:
		return unavailable("the engine's socket %s does not exist: install the engine's user units as dev-platform/README.md says, then run: systemctl --user enable --now autark8s-dev-engined.socket", socket)
	case protocol.SocketDenied:
		return unavailable("you may not open the engine's socket %s: it is open only to the user the engine runs as, so run autark8s-dev as that user, not with sudo", socket)
	case protocol.SocketRefused:
		return unavailable("the engine's socket %s refuses connections: see systemctl --user status autark8s-dev-engined.socket and journalctl --user -u autark8s-dev-engined.service", socket)
	default:
		return unavailable("the engine cannot be reached on %s: %v", socket, err)
	}
}
