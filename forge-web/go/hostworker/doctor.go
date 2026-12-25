package hostworker

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MinFreeGB is the free disk space, in GiB, a host needs to pass doctor's disk check.
const MinFreeGB = 10

// caddyCheckWait is how long Caddy may take to answer doctor.
const caddyCheckWait = 5 * time.Second

// Check is one of doctor's checks: what it looked at, whether it is fine, and how to fix it if not.
type Check struct {
	Name, Detail, Fix string
	OK                bool
}

// DataChecks are the checks of the data folder: "host key", "token" (the file, or a non-empty
// FORGE_HOST_TOKEN) and "disk" (free GiB >= minFreeGB).
func DataChecks(data string, minFreeGB float64, getenv func(string) string, disk DiskFunc) []Check {
	key := isFile(filepath.Join(data, KeyFile))
	token := isFile(filepath.Join(data, TokenFile)) || getenv(envToken) != ""
	checks := []Check{
		{Name: "host key", OK: key, Detail: "there is a host key"},
		{Name: "token", OK: token, Detail: "there is a host token"},
	}
	if !key {
		checks[0].Detail, checks[0].Fix = "no host key", "forge-host-worker keygen --data "+data
	}
	if !token {
		checks[1].Detail = "no host token"
		checks[1].Fix = "make one in Forge Web (Admin, Hosting) and save it as " + filepath.Join(data, TokenFile)
	}
	return append(checks, diskCheck(data, minFreeGB, disk))
}

// diskCheck is the free space on the data folder's disk, in GiB.
func diskCheck(data string, minFreeGB float64, disk DiskFunc) Check {
	if disk == nil {
		disk = DiskUsage
	}
	free, _, err := disk(existing(data))
	if err != nil {
		return Check{Name: "disk", Detail: "the free space is not known: " + err.Error(),
			Fix: fmt.Sprintf("free at least %g GB", minFreeGB)}
	}
	gib := float64(free) / (1 << 30)
	check := Check{Name: "disk", OK: gib >= minFreeGB, Detail: fmt.Sprintf("%.0f GB free", gib)}
	if !check.OK {
		check.Fix = fmt.Sprintf("free at least %g GB", minFreeGB)
	}
	return check
}

// FirewallCheck says whether DOCKER-USER and INPUT jump to Forge's chains. It only looks, and only root can.
func FirewallCheck(ctx context.Context, run Command, root bool) Check {
	if !root {
		return Check{Name: "firewall", OK: true, Detail: "not checked: run doctor as root to check the firewall"}
	}
	var missing []string
	for _, jump := range firewallJumps() {
		if code, _ := run(ctx, append([]string{"iptables", "-C"}, jump...), ""); code != 0 {
			missing = append(missing, jump[0]+" -> "+jump[len(jump)-1])
		}
	}
	if len(missing) > 0 {
		return Check{Name: "firewall", Detail: "missing: " + strings.Join(missing, ", "),
			Fix: "sudo forge-host-worker firewall --apply"}
	}
	return Check{Name: "firewall", OK: true, Detail: "DOCKER-USER jumps to " + egressChain + ", INPUT to " + hostChain}
}

// CaddyCheck says whether Caddy's admin API answers; a nil client waits 5 s.
func CaddyCheck(ctx context.Context, admin string, client *http.Client) Check {
	bad := Check{Name: "Caddy", Detail: "no Caddy at " + admin,
		Fix: "install Caddy and start it with deploy/host/Caddyfile (" + setupGuide + ")"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(admin, "/")+"/config/", nil)
	if err != nil {
		return bad
	}
	resp, err := adminClient(client, caddyCheckWait).Do(req)
	if err != nil {
		return bad
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return bad
	}
	return Check{Name: "Caddy", OK: true, Detail: "Caddy's admin API answers"}
}

// Report is the checks for people: one line per check, "ok   <name>: <detail>" or
// "FAIL <name>: <detail>", and below a failed one with a fix "     fix: <fix>"; no final newline.
func Report(checks []Check) string {
	var lines []string
	for _, c := range checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("%s %s: %s", mark, c.Name, c.Detail))
		if !c.OK && c.Fix != "" {
			lines = append(lines, "     fix: "+c.Fix)
		}
	}
	return strings.Join(lines, "\n")
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
