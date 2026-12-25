package main

import (
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// joinCommand makes both keys (once), trades the admin's one-time join code for the host's token and
// writes it to DATA/token (0600).
func joinCommand(e env, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName+" join", flag.ContinueOnError)
	server := flags.String("server", "", "Forge Web's URL, https://... (required)")
	code := flags.String("code", "", "the join code, fjn_... (required)")
	data := flags.String("data", "", "where releases and keys live (required)")
	endpoint := flags.String("endpoint", "", "where the other servers reach this one, IP:PORT")
	if exit, ok := parse(flags, args, stderr, "server", "code", "data"); !ok {
		return exit
	}
	if problem := wire.ServerURLProblem(*server); problem != "" {
		return failed(stderr, problem)
	}
	answer, err := hostworker.Join(e.ctx, hostworker.JoinOptions{
		API:      &hostworker.API{Server: *server, Version: version},
		Code:     *code,
		Data:     *data,
		Endpoint: *endpoint,
		Exec:     e.exec,
	})
	if err != nil {
		return failed(stderr, err.Error())
	}
	roles := make([]string, len(answer.Roles))
	for i, role := range answer.Roles {
		roles[i] = string(role)
	}
	fmt.Fprintf(stdout, "joined as %s (%s), roles: %s; next: %s run --server %s --data %s\n",
		answer.Name, answer.HostID, strings.Join(roles, ", "), progName, *server, *data)
	return 0
}

// keygenCommand makes the host's X25519 key once and prints its public half.
func keygenCommand(_ env, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName+" keygen", flag.ContinueOnError)
	data := flags.String("data", "", "where releases and keys live (required)")
	if exit, ok := parse(flags, args, stderr, "data"); !ok {
		return exit
	}
	path := filepath.Join(*data, hostworker.KeyFile)
	_, statErr := os.Stat(path)
	existed := statErr == nil
	key, err := hostworker.EnsureKey(*data)
	if err != nil {
		return failed(stderr, err.Error())
	}
	public, err := fwcrypto.PublicKey(key)
	if err != nil {
		return failed(stderr, err.Error())
	}
	b64 := base64.StdEncoding.EncodeToString(public[:])
	if existed {
		fmt.Fprintf(stdout, "%s exists; its public key: %s\n", path, b64)
	} else {
		fmt.Fprintf(stdout, "made %s; register this public key in Forge Web: %s\n", path, b64)
	}
	return 0
}

// doctorCommand checks whether this host is ready and names every missing piece with its fix; exit 1 when
// a check fails.
func doctorCommand(e env, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName+" doctor", flag.ContinueOnError)
	data := flags.String("data", "", "where releases and keys live (required)")
	docker := flags.String("docker", "docker", "the docker program")
	image := flags.String("test-image", hostworker.TestImage, "the image of the sandbox check")
	if exit, ok := parse(flags, args, stderr, "data"); !ok {
		return exit
	}
	var checks []hostworker.Check
	if e.checks != nil {
		file, remove, err := checkedResolvConf(e, *data)
		if err != nil {
			return failed(stderr, "no resolv.conf for the containers: "+err.Error())
		}
		defer remove()
		checks = e.checks(e.ctx, *docker, *image, file)
	}
	if e.hostChecks != nil {
		checks = append(checks, e.hostChecks(e.ctx)...)
	}
	checks = append(checks, hostworker.DataChecks(*data, hostworker.MinFreeGB, e.getenv, e.disk)...)
	fmt.Fprintln(stdout, hostworker.Report(checks))
	for _, c := range checks {
		if !c.OK {
			return 1
		}
	}
	return 0
}

// checkedResolvConf is the resolv.conf doctor checks names with: the one `run` wrote, or before the first run a
// temporary one with what `run` would write. doctor changes nothing in the data folder. Call remove at the end.
func checkedResolvConf(e env, data string) (file string, remove func(), err error) {
	file = hostworker.ResolvConf(data)
	if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
		return file, func() {}, nil
	}
	folder, err := os.MkdirTemp("", "forge-doctor-")
	if err != nil {
		return "", nil, err
	}
	remove = func() { _ = os.RemoveAll(folder) }
	if err := writeResolvConf(e, folder, nil); err != nil {
		remove()
		return "", nil, err
	}
	return hostworker.ResolvConf(folder), remove, nil
}

// writeResolvConf writes the containers' resolv.conf into folder: the servers of --dns, or else the host's own.
func writeResolvConf(e env, folder string, given []string) error {
	servers, err := hostworker.NameServers(given, e.resolvConfs...)
	if err != nil {
		return err
	}
	return hostworker.WriteResolvConf(folder, servers)
}

// firewallCommand prints the rules for app containers, or loads them with --apply.
func firewallCommand(e env, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(progName+" firewall", flag.ContinueOnError)
	apply := flags.Bool("apply", false, "load the rules (as root)")
	var allow []string
	flags.Func("allow", "an IPv4 address or network apps may reach (repeatable)", func(value string) error {
		allow = append(allow, value)
		return nil
	})
	if exit, ok := parse(flags, args, stderr); !ok {
		return exit
	}
	for _, value := range allow {
		if _, err := hostworker.ParseAllow(value); err != nil {
			return failed(stderr, err.Error())
		}
	}
	if !*apply {
		fmt.Fprint(stdout, hostworker.RestoreScript(allow))
		return 0
	}
	done, err := hostworker.ApplyFirewall(e.ctx, e.command, allow)
	if err != nil {
		return failed(stderr, err.Error())
	}
	for _, line := range done {
		fmt.Fprintln(stdout, "ran: "+line)
	}
	return 0
}
