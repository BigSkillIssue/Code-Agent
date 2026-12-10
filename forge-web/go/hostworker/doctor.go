package hostworker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MinFreeGB is the free disk space, in GiB, a host needs to pass doctor's disk check.
const MinFreeGB = 10

// Check is one of doctor's checks: what it looked at, whether it is fine, and how to fix it if not.
type Check struct {
	Name, Detail, Fix string
	OK                bool
}

// DataChecks are the checks of the data folder: "host key", "token" (the file, or a non-empty
// FORGE_HOST_TOKEN) and "disk" (free GiB >= minFreeGB). The Docker, gVisor, Caddy and firewall checks come
// with the cards that port them.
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
