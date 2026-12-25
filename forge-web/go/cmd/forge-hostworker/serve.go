package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// maxQuotaGB is the largest --blob-quota-gb: 1e9 GB (an exabyte) still fits int64 bytes, and nothing real
// is larger; NaN and infinities would make the quota meaningless.
const maxQuotaGB = 1e9

// serveOptions are the options of `run`.
type serveOptions struct {
	server, data, tokenFile, docker string
	appsDomain, legalBase           string
	caddyData, downloads, wgConfig  string
	slots                           int
	devices                         bool
	blobQuotaGB                     float64
	dns                             []string
}

// serveFlags parses the options of `run`; ok false means exit with code.
func serveFlags(args []string, stderr io.Writer) (o serveOptions, code int, ok bool) {
	flags := flag.NewFlagSet(progName+" run", flag.ContinueOnError)
	flags.StringVar(&o.server, "server", "", "Forge Web's URL, https://... (required)")
	flags.StringVar(&o.data, "data", "", "where releases and keys live (required)")
	flags.StringVar(&o.tokenFile, "token-file", "", "the host token's file (default DATA/token)")
	flags.IntVar(&o.slots, "slots", 2, "jobs at once, 1 to 8")
	flags.BoolVar(&o.devices, "devices", false, "run Android emulators for Forge's agent (needs /dev/kvm)")
	flags.StringVar(&o.docker, "docker", "docker", "the docker program")
	flags.Float64Var(&o.blobQuotaGB, "blob-quota-gb", 0, "storage role: blobs take at most this much (0: keep 10% disk free)")
	flags.StringVar(&o.appsDomain, "apps-domain", "", "apps answer at <app>.DOMAIN (Caddy is the edge)")
	flags.StringVar(&o.legalBase, "legal-base", "", "Forge Web's legal pages, https://forge.../legal")
	flags.StringVar(&o.caddyData, "caddy-data", hostworker.CaddyData, "Caddy's storage, to remove deleted apps' certificates")
	flags.StringVar(&o.downloads, "downloads", hostworker.DownloadsRoot, "where the Windows apps' downloads go")
	flags.StringVar(&o.wgConfig, "wg-config", hostworker.WireGuardConfig, "the wg-quick file of Forge's network")
	flags.Func("dns", "a name server for the containers, a public IPv4 address (repeatable, at most 3; default: the host's own)",
		func(value string) error {
			o.dns = append(o.dns, value)
			return nil
		})
	if code, ok := parse(flags, args, stderr, "server", "data"); !ok {
		return o, code, false
	}
	if problem := o.problem(); problem != "" {
		return o, failed(stderr, problem), false
	}
	return o, 0, true
}

// problem says what is wrong with the options; "" for nothing.
func (o serveOptions) problem() string {
	if problem := wire.ServerURLProblem(o.server); problem != "" {
		return problem
	}
	if _, err := hostworker.NameServers(o.dns); err != nil {
		return err.Error()
	}
	switch {
	case o.slots < 1 || o.slots > 8:
		return "--slots must be 1 to 8"
	case !(o.blobQuotaGB >= 0 && o.blobQuotaGB <= maxQuotaGB): // NaN fails both comparisons
		return "--blob-quota-gb must be a number of GB from 0 to 1e9"
	case (o.appsDomain == "") != (o.legalBase == ""):
		return "--apps-domain and --legal-base go together"
	}
	return ""
}

// serveCommand checks the host, then takes jobs until the program's context ends (a signal): exit 0.
func serveCommand(e env, args []string, _, stderr io.Writer) int {
	o, code, ok := serveFlags(args, stderr)
	if !ok {
		return code
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	connected, err := newNetwork(e, o, log)
	if err != nil {
		return hostFailed(stderr, err)
	}
	token, key, err := credentials(e, o)
	if err != nil {
		return failed(stderr, err.Error())
	}
	preflight, runner := e.preflight, e.runner
	if e.host != nil {
		preflight, runner = e.host(o.docker, o.data)
	}
	if preflight != nil {
		if err := preflight(e.ctx); err != nil {
			return hostFailed(stderr, err)
		}
	}
	// At every start: the host's name servers may have changed, and containers see the file only when they start.
	if err := writeResolvConf(e, o.data, o.dns); err != nil {
		return failed(stderr, "the containers' resolv.conf cannot be written: "+err.Error())
	}
	runner = withDisk(runner, o.data, e.disk)
	client := newClient(o, token, key, runner, e.disk, log)
	if err := connected.listen(e, o, client, runner, log); err != nil {
		return failed(stderr, "Caddy's questions cannot be answered: "+err.Error())
	}
	cleanUp(e.ctx, runner, o.data, log)
	stop := connected.start(e.ctx, log)
	err = client.Serve(e.ctx)
	stop()
	if err != nil {
		return failed(stderr, err.Error())
	}
	return 0
}

// credentials are the host's token and key, which `join` or `keygen` made.
func credentials(e env, o serveOptions) (token string, key [32]byte, err error) {
	token = hostworker.ReadToken(o.tokenFile, o.data, e.getenv)
	if !strings.HasPrefix(token, host.TokenPrefix+"_") {
		return "", key, errors.New("no host token (it starts with fhw); make one in Forge Web's admin pages and put it " +
			"into --token-file or FORGE_HOST_TOKEN")
	}
	path := filepath.Join(o.data, hostworker.KeyFile)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", key, errors.New("no host key; run `" + progName + " keygen --data ...` first")
	}
	key, err = hostworker.LoadKey(path)
	return token, key, err
}

// hostFailed prints what is wrong with the host or its options, with its hint when it has one.
func hostFailed(stderr io.Writer, err error) int {
	var hinted interface{ Hint() string }
	if errors.As(err, &hinted) && hinted.Hint() != "" {
		return failed(stderr, err.Error()+"\nhint: "+hinted.Hint())
	}
	return failed(stderr, err.Error())
}

// cleanUp removes what no job outlives (a crash may have left it) and what cut-off blobs left; trouble is
// only logged, since the worker can still serve.
func cleanUp(ctx context.Context, runner hostworker.Runner, data string, log *slog.Logger) {
	var err error
	if r, ok := runner.(*hostworker.HostRunner); ok {
		err = r.CleanUp(ctx) // also the containers and networks
	} else {
		err = hostworker.CleanUp(data)
	}
	if err != nil {
		log.Warn("cleaning up after the last run failed: " + err.Error())
	}
	if err := hostworker.RemoveBlobParts(filepath.Join(data, "blobs")); err != nil {
		log.Warn("removing what cut-off blobs left failed: " + err.Error())
	}
}

// withDisk gives the runner the program's disk measure where it has none of its own.
func withDisk(runner hostworker.Runner, data string, disk hostworker.DiskFunc) hostworker.Runner {
	switch r := runner.(type) {
	case hostworker.PlaceholderRunner:
		if r.Meter == nil && r.DataDir == "" {
			// Without Docker the placeholder still reports the data folder's free disk.
			r.DataDir, r.Disk = data, disk
		}
		return r
	case *hostworker.HostRunner:
		if r.Disk == nil {
			r.Disk = disk
		}
	}
	return runner
}

// deviceMaker makes the emulator sessions of --devices; nil without the real runner, which has passed its
// preflight. A host without KVM takes sessions all the same: each ends at once and tells the agent why.
func deviceMaker(runner hostworker.Runner, log *slog.Logger) func(devicewire.DeviceOffer) devicesession.Device {
	r, ok := runner.(*hostworker.HostRunner)
	if !ok {
		return nil
	}
	if _, err := os.Stat(hostworker.KVMDevice); err != nil {
		log.Warn("--devices: this host has no " + hostworker.KVMDevice + "; turn on KVM (nested virtualisation on a VM)")
	}
	return r.Device
}

// newClient is the worker's client of the server with the options of `run`.
func newClient(o serveOptions, token string, key [32]byte, runner hostworker.Runner, disk hostworker.DiskFunc, log *slog.Logger) *hostworker.Client {
	client := hostworker.NewClient(&hostworker.API{Server: o.server, Token: token, Version: version}, key, runner, o.data)
	client.Slots, client.Devices, client.Log = o.slots, o.devices, log
	client.Blobs.MaxBytes = int64(o.blobQuotaGB * 1e9)
	client.Blobs.Disk = disk
	if o.devices {
		client.MakeDevice = deviceMaker(runner, log)
	}
	return client
}
