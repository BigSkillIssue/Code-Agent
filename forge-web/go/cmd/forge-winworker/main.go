// Command forge-winworker is the Windows worker of Forge Web: it tests, packs and signs the products'
// Windows apps, and runs them for Forge's agent, in a throwaway Windows Sandbox (Python: forge-win-worker).
//
//	forge-win-worker check [--sign]
//	forge-win-worker run --server URL --sandbox [--devices] [--token-file FILE] [--work DIR]
//	forge-win-worker run --server URL --direct [--token-file FILE] [--slots N] [--work DIR]
//	forge-win-worker run --server URL --sign-template "COMMAND {{file}}" [--token-file FILE]
//	forge-win-worker service install --server URL --token-file FILE (--direct | --sign-template T) [--account NAME]
//	forge-win-worker service uninstall
//
// The token comes from the admin page (Admin > Stores > Add a Windows machine): put it into a file only
// the worker's account can read and pass --token-file, or set WIN_WORKER_TOKEN.
//
// A build machine (--sandbox) builds each product in a throwaway Windows Sandbox that sees only the job's
// folder and, read only, dotnet and vpk; the worker then runs in a signed-in session (a task at sign-in,
// never a service: Windows Sandbox does not start in a service's session). Without the Sandbox feature
// (--direct) the products' code runs on the machine itself: give it a VM of its own that holds nothing
// else. A signing machine (--sign-template) only packs and signs what the build machines published.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

// progName is the name the texts use: the Python worker's, which the setup guide names (decision 2).
const progName = "forge-win-worker"

// version is a variable, not a constant, so a release build can set it with
// -ldflags "-X main.version=1.2.3"; nothing else writes it.
var version = "0.0.0-dev"

// lookPath and goos are what check looks at; the tests swap them for a made-up machine.
var (
	lookPath = exec.LookPath
	goos     = runtime.GOOS
)

func main() {
	if service, _ := winworker.IsService(); service {
		os.Exit(runAsService(os.Args[1:]))
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run parses the arguments, runs the command and returns the exit code, so the tests drive the program
// without a process. Logs (slog text) go to stderr.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName, flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	flags.Usage = func() {
		fmt.Fprintf(stderr, "usage: %s [-version] check|run|service ...\n", progName)
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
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
	rest := flags.Args()[1:]
	switch flags.Arg(0) {
	case "check":
		return checkCommand(rest, stdout, stderr)
	case "run":
		return runCommand(rest, stderr)
	case "service":
		return serviceCommand(rest, stderr)
	}
	fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
	return 2
}
