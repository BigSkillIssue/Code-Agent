// Command forge-hostworker is the Linux host worker of Forge Web, shipped as forge-host-worker: it joins a
// Forge Web server, makes the host's key, checks the host and takes jobs from the server.
//
//	forge-host-worker join --server URL --code fjn_... --data DIR [--endpoint IP:PORT]
//	forge-host-worker keygen --data DIR
//	forge-host-worker doctor --data DIR
//	forge-host-worker firewall [--apply] [--allow ADDR ...]
//	forge-host-worker run --server URL --data DIR [--token-file FILE] [--slots N] [--dns ADDR ...] ...
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// progName is the name in every text; the folder keeps its own name (forge-hostworker).
const progName = "forge-host-worker"

// version is a variable, not a constant, so a release build can set it with
// -ldflags "-X main.version=1.2.3"; nothing else writes it.
var version = "0.0.0-dev"

// env is everything the program takes from outside, so the tests can set it.
type env struct {
	command    hostworker.Command // iptables, wg and wg-quick
	caddyAdmin string             // Caddy's admin API
	askAddr    string             // where `run` listens for Caddy's TLS questions
	// hostChecks are doctor's checks of the firewall and Caddy; nil: none.
	hostChecks func(ctx context.Context) []hostworker.Check
	ctx        context.Context     // the program's life: run stops when it ends (as on SIGINT/SIGTERM)
	getenv     func(string) string // FORGE_HOST_TOKEN is the only variable read
	exec       hostworker.Exec     // wg
	preflight  hostworker.Preflight
	runner     hostworker.Runner   // apps jobs when host is nil
	disk       hostworker.DiskFunc // blobs' room and doctor's disk check
	// host makes the real Docker side of `run` from --docker and --data: the preflight and the runner. When
	// set, it replaces preflight and runner. osEnv sets it; tests that have no Docker leave it nil.
	host func(program, data string) (hostworker.Preflight, hostworker.Runner)
	// checks are doctor's checks beyond the data folder, from --docker, --test-image and the containers'
	// resolv.conf; nil: none.
	checks func(ctx context.Context, program, image, resolvConf string) []hostworker.Check
	// resolvConfs are the host's own resolv.conf files, the first with a usable name server counts.
	resolvConfs []string
}

// osEnv is the real environment. Its context never ends by itself: run ties it to SIGINT and SIGTERM, so
// building an env registers no signal handler.
func osEnv() env {
	return env{
		command:    hostworker.RunCommand,
		caddyAdmin: hostworker.CaddyAdmin,
		// This machine only: whoever can ask learns which apps run here.
		askAddr:    net.JoinHostPort("127.0.0.1", strconv.Itoa(hostworker.AskPort)),
		hostChecks: networkChecks,
		ctx:        context.Background(),
		getenv:     os.Getenv,
		exec:       hostworker.WireGuardExec(30 * time.Second),
		runner:     hostworker.PlaceholderRunner{},
		host:       realHost,
		disk:       hostworker.DiskUsage,
		checks:     dockerChecks,
		// systemd-resolved's list of real servers first: /etc/resolv.conf then names only its own 127.0.0.53.
		resolvConfs: []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"},
	}
}

// realHost is the gVisor runner on the docker program and the data folder, and the preflight that checks
// gVisor and the containers' owner before the worker serves (cli.py serve).
func realHost(program, data string) (hostworker.Preflight, hostworker.Runner) {
	r := hostworker.NewHostRunner(hostworker.NewDockerCLI(program), data)
	return hostworker.HostPreflight(r, os.Geteuid() == 0, "/etc"), r
}

// dockerChecks are doctor's checks of Docker and gVisor.
func dockerChecks(ctx context.Context, program, image, resolvConf string) []hostworker.Check {
	return hostworker.DockerChecks(ctx, hostworker.NewDockerCLI(program), image, os.Geteuid() == 0, resolvConf)
}

// networkChecks are doctor's checks of the firewall and Caddy.
func networkChecks(ctx context.Context) []hostworker.Check {
	return []hostworker.Check{
		hostworker.FirewallCheck(ctx, hostworker.RunCommand, os.Geteuid() == 0),
		hostworker.CaddyCheck(ctx, hostworker.CaddyAdmin, nil),
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the program with the real environment; SIGINT and SIGTERM end its context, which stops `run`
// cleanly (exit 0, as systemd's Restart=on-failure expects of a stop).
func run(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	e := osEnv()
	e.ctx = ctx
	return runIn(e, args, stdout, stderr)
}

// commandFunc runs one command and returns the exit code.
type commandFunc func(e env, args []string, stdout, stderr io.Writer) int

// command is the command of this name (nil: none).
func command(name string) commandFunc {
	switch name {
	case "join":
		return joinCommand
	case "keygen":
		return keygenCommand
	case "doctor":
		return doctorCommand
	case "firewall":
		return firewallCommand
	case "run":
		return serveCommand
	}
	return nil
}

// runIn parses the arguments, runs the command and returns the exit code: 0 done, 1 doctor found
// trouble, 2 a usage error or a failure.
func runIn(e env, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName, flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	flags.Usage = func() { usage(flags) }
	if err := flags.Parse(args); err != nil {
		return parseExit(err)
	}
	if *showVersion {
		if flags.NArg() > 0 {
			fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
			return 2
		}
		fmt.Fprintf(stdout, "%s %s\n", progName, version)
		return 0
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return 2
	}
	run := command(flags.Arg(0))
	if run == nil {
		fmt.Fprintf(stderr, "unknown command %q\n", flags.Arg(0))
		flags.Usage()
		return 2
	}
	return run(e, flags.Args()[1:], stdout, stderr)
}

// usage says how the program is called.
func usage(flags *flag.FlagSet) {
	out := flags.Output()
	fmt.Fprintf(out, "usage: %s [--version] <command> [flags]\n\n", progName)
	fmt.Fprint(out, "commands:\n"+
		"  join      join Forge Web with an admin's one-time code\n"+
		"  keygen    make the host's key\n"+
		"  doctor    check that this host can run apps\n"+
		"  firewall  the rules for app containers\n"+
		"  run       take jobs from the server\n\n")
	flags.PrintDefaults()
}

// parseExit is the exit code of a failed parse: --help is no error.
func parseExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

// parse parses a command's flags and checks the required ones; ok false means exit with code.
func parse(flags *flag.FlagSet, args []string, stderr io.Writer, required ...string) (code int, ok bool) {
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return parseExit(err), false
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
		return 2, false
	}
	var missing []string
	for _, name := range required {
		if flags.Lookup(name).Value.String() == "" {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return failed(stderr, "the following arguments are required: "+strings.Join(missing, ", ")), false
	}
	return 0, true
}

// failed prints "error: <text>" and is exit code 2.
func failed(stderr io.Writer, text string) int {
	fmt.Fprintf(stderr, "error: %s\n", text)
	return 2
}
