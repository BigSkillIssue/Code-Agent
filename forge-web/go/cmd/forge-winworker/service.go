package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

// The service's log: <work>/worker.log, moved to worker.log.1 at a start once it has grown past maxLog.
const (
	logName = "worker.log"
	maxLog  = 10 << 20
)

// noSandboxService is why a build machine with Windows Sandbox is no service: the Sandbox starts only in a
// signed-in session, and a service runs in session 0 (decision 1).
const noSandboxService = "Windows Sandbox needs a signed-in session: run the worker as a task at sign-in, " +
	"not as a service"

// serviceCommand is `service install|uninstall`.
func serviceCommand(args []string, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: "+progName+" service install <run's options> [--account NAME] | service uninstall")
		return 2
	}
	switch args[0] {
	case "install":
		return installService(args[1:], stderr)
	case "uninstall":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "unexpected argument %q\n", args[1])
			return 2
		}
		if err := winworker.UninstallService(); err != nil {
			fmt.Fprintf(stderr, "the service cannot be removed: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stderr, "unknown service command %q: install or uninstall\n", args[0])
	return 2
}

// installService registers run with these options as the service; a service builds directly or signs,
// and reads its token from a file (it has no environment of its own to hold one).
func installService(args []string, stderr io.Writer) int {
	o, ok := parseRun("service install", args, stderr, true)
	if !ok {
		return 2
	}
	if o.sandbox || o.devices {
		fmt.Fprintln(stderr, noSandboxService)
		return 2
	}
	if problem := accountProblem(o.account); problem != "" {
		fmt.Fprintln(stderr, problem)
		return 2
	}
	if o.tokenFile == "" {
		fmt.Fprintln(stderr, "a service needs --token-file: it has no "+winworker.TokenEnv+" of its own")
		return 2
	}
	if _, code := token(o, stderr); code != 0 {
		return code
	}
	if goos != "windows" {
		fmt.Fprintln(stderr, "a service exists on Windows only")
		return 1
	}
	return register(o, stderr)
}

// register installs the service for the checked options (asking for the account's password).
func register(o runOptions, stderr io.Writer) int {
	serviceArgs, work, err := serviceRun(o)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	password := ""
	if o.account != "" {
		if password, err = readPassword(o.account, stderr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if err := winworker.InstallService(serviceArgs, work, o.account, password); err != nil {
		fmt.Fprintf(stderr, "the service cannot be installed: %v\n", err)
		return 1
	}
	return 0
}

// accountProblem says why the service must not run as account ("" when it may): LocalSystem may do
// anything on the machine, and a direct build runs the products' code as the service's account.
func accountProblem(account string) string {
	name := strings.ToLower(strings.TrimPrefix(account, `.\`))
	if name == "localsystem" || name == `nt authority\system` {
		return "the service never runs as LocalSystem (" + account + "): leave out --account for NT SERVICE\\" +
			winworker.ServiceName + ", or name an account of its own"
	}
	return ""
}

// serviceRun is the run command the service starts with: absolute paths, as a service starts elsewhere.
// Its work folder is under ProgramData unless --work says otherwise: the service's account cannot write
// into the home of the user who installs it.
func serviceRun(o runOptions) ([]string, string, error) {
	tokenFile, err := filepath.Abs(o.tokenFile)
	if err != nil {
		return nil, "", err
	}
	if data := os.Getenv("ProgramData"); o.work == defaultWork() && data != "" {
		o.work = filepath.Join(data, winworker.ServiceName)
	}
	work, err := filepath.Abs(o.work)
	if err != nil {
		return nil, "", err
	}
	args := []string{"run", "--server", o.server, "--token-file", tokenFile, "--slots", strconv.Itoa(o.slots),
		"--work", work}
	if o.direct {
		args = append(args, "--direct")
	}
	if o.signTemplate != "" {
		args = append(args, "--sign-template", o.signTemplate)
	}
	return args, work, nil
}

// runAsService runs the worker for the service control manager, logging into <work>/worker.log.
func runAsService(args []string) int {
	if len(args) == 0 || args[0] != "run" {
		return 2
	}
	o, ok := parseRun("run", args[1:], io.Discard, false)
	if !ok {
		return 2
	}
	logFile, err := openLog(o.work)
	if err != nil {
		return 1
	}
	defer logFile.Close()
	logger := slog.New(slog.NewTextHandler(logFile, nil))
	found, code := token(o, logFile)
	if code != 0 {
		return code
	}
	err = winworker.RunService(func(ctx context.Context) error {
		if serve(ctx, o, found, logger) != 0 {
			return errors.New("the worker stopped")
		}
		return nil
	})
	if err != nil {
		logger.Error("the service failed", "error", err)
		return 1
	}
	return 0
}

// openLog opens <work>/worker.log for appending, moving a log past maxLog to worker.log.1 first.
func openLog(work string) (*os.File, error) {
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(work, logName)
	if info, err := os.Stat(path); err == nil && info.Size() >= maxLog {
		os.Remove(path + ".1")
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
}
