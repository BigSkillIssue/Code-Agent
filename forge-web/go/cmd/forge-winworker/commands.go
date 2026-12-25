package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// runOptions are the options of run (and of service install, which registers a run).
type runOptions struct {
	server, tokenFile, signTemplate, work, account string
	sandbox, direct, devices                       bool
	slots                                          int
}

// defaultWork is ~/.forge-win-worker, where the job folders go.
func defaultWork() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".forge-win-worker"
	}
	return filepath.Join(home, ".forge-win-worker")
}

// parseRun reads run's options (with --account for service install); ok false after a usage error, which
// it has told stderr about.
func parseRun(name string, args []string, stderr io.Writer, withAccount bool) (runOptions, bool) {
	var o runOptions
	flags := flag.NewFlagSet(progName+" "+name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&o.server, "server", "", "the server's address, e.g. https://forge.example.com (required)")
	flags.StringVar(&o.tokenFile, "token-file", "", "a file with the token (else $"+winworker.TokenEnv+")")
	flags.BoolVar(&o.sandbox, "sandbox", false, "build each job in a throwaway Windows Sandbox")
	flags.BoolVar(&o.direct, "direct", false, "build on this machine itself (a VM of its own)")
	flags.StringVar(&o.signTemplate, "sign-template", "", "a signing machine: its signing command, with {{file}}. "+
		"It holds no secret (it stands in the service's settings and this machine's process list): sign with a "+
		"certificate from the certificate store or a signing service, never a key file's password (/p)")
	flags.IntVar(&o.slots, "slots", 1, "jobs at once: 1 or 2")
	flags.BoolVar(&o.devices, "devices", false, "run the products' apps for Forge's agent (with --sandbox)")
	flags.StringVar(&o.work, "work", defaultWork(), "where the job folders go")
	if withAccount {
		flags.StringVar(&o.account, "account", "", `the service's account (default NT SERVICE\`+winworker.ServiceName+")")
	}
	if err := flags.Parse(args); err != nil {
		return o, false
	}
	problem := wire.ServerURLProblem(o.server)
	switch {
	case flags.NArg() > 0:
		fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
	case o.server == "":
		fmt.Fprintln(stderr, "the following option is required: --server")
	case problem != "":
		fmt.Fprintln(stderr, problem)
	case o.slots != 1 && o.slots != 2:
		fmt.Fprintf(stderr, "--slots %d: 1 or 2 jobs at once\n", o.slots)
	default:
		return o, true
	}
	return o, false
}

// modeProblem says why the worker cannot run like this ("" when it can): it builds (in a sandbox, or on
// the machine itself) or it signs, never both.
func modeProblem(direct bool, signTemplate string, sandbox bool, slots int) string {
	modes := 0
	for _, on := range []bool{direct, signTemplate != "", sandbox} {
		if on {
			modes++
		}
	}
	switch {
	case modes > 1:
		return "pass one of --sandbox, --direct and --sign-template: a signing machine never builds"
	case signTemplate != "" && !strings.Contains(signTemplate, "{{file}}"):
		return "the signing command needs {{file}} where the file to sign goes"
	case sandbox && slots > 1:
		return "Windows Sandbox runs one at a time: --slots 1"
	case modes == 0:
		return "pass --sandbox to build each job in a throwaway Windows Sandbox (or --direct on a VM of its own, " +
			"or --sign-template for a signing machine)"
	}
	return ""
}

// readToken is the worker token from the file at path, or from WIN_WORKER_TOKEN when path is "". The
// variable leaves the worker's environment either way, so no job's command ever inherits it.
func readToken(path string) (string, error) {
	found := strings.TrimSpace(os.Getenv(winworker.TokenEnv))
	os.Unsetenv(winworker.TokenEnv)
	if path == "" {
		return found, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// token checks the mode and reads the token; the exit code 2 after a problem it told stderr about.
func token(o runOptions, stderr io.Writer) (string, int) {
	if problem := modeProblem(o.direct, o.signTemplate, o.sandbox, o.slots); problem != "" {
		fmt.Fprintln(stderr, problem)
		return "", 2
	}
	found, err := readToken(o.tokenFile)
	if err != nil {
		fmt.Fprintf(stderr, "the token file cannot be read: %v\n", err)
		return "", 2
	}
	if found == "" {
		fmt.Fprintf(stderr, "no token: pass --token-file or set %s\n", winworker.TokenEnv)
		return "", 2
	}
	return found, 0
}

// checkSetup lists what this machine lacks to build (nothing when it is ready); sign leaves out the
// Sandbox, which a signing machine does not use.
func checkSetup(goos string, lookPath func(string) (string, error), sign bool) []string {
	var problems []string
	if goos != "windows" {
		problems = append(problems, "FAIL this is not Windows: WinUI 3 apps build on Windows only")
	}
	if _, err := lookPath("dotnet"); err != nil {
		problems = append(problems, "FAIL dotnet is missing: install the .NET 10 SDK")
	}
	if _, err := lookPath("vpk"); err != nil {
		problems = append(problems, "FAIL vpk is missing: dotnet tool install -g vpk --version 1.2.161")
	}
	sandbox := winworker.SandboxProcesses[len(winworker.SandboxProcesses)-1]
	if goos == "windows" && !sign {
		if _, err := lookPath(sandbox); err != nil {
			problems = append(problems, `FAIL Windows Sandbox is off: turn on the Windows feature "Windows Sandbox" `+
				"(or build with --direct on a VM of its own)")
		}
	}
	return problems
}

// checkCommand is `check [--sign]`: 1 when something is missing.
func checkCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName+" check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sign := flags.Bool("sign", false, "a signing machine: no Windows Sandbox needed")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	problems := checkSetup(goos, lookPath, *sign)
	if len(problems) == 0 {
		fmt.Fprintln(stdout, "this machine is ready")
		return 0
	}
	for _, line := range problems {
		fmt.Fprintln(stdout, line)
	}
	return 1
}

// runCommand is `run`: it takes jobs until Ctrl+C (or SIGTERM, or Windows closing the console).
func runCommand(args []string, stderr io.Writer) int {
	o, ok := parseRun("run", args, stderr, false)
	if !ok {
		return 2
	}
	found, code := token(o, stderr)
	if code != 0 {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, o, found, slog.New(slog.NewTextHandler(stderr, nil)))
}

// serve takes jobs from the server until ctx ends.
func serve(ctx context.Context, o runOptions, found string, logger *slog.Logger) int {
	role := "build"
	if o.signTemplate != "" {
		role = "signing"
	}
	logger.Info(fmt.Sprintf("taking %s jobs from %s, %d at once", role, o.server, o.slots))
	if o.devices && !o.sandbox { // the agent would use this machine's own desktop
		logger.Error("--devices needs --sandbox: the agent works only in a Windows Sandbox")
		return 2
	}
	var runner winworker.Runner = winworker.NewDirectRunner(o.work)
	if o.sandbox {
		runner = winworker.NewSandboxRunner(o.work)
	}
	client := winworker.NewClient(o.server, found, runner, winworker.Options{Slots: o.slots,
		SignTemplate: o.signTemplate, Devices: o.devices, Version: version, Logger: logger})
	if err := client.Serve(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("the worker stopped", "error", err)
		return 1
	}
	return 0
}
