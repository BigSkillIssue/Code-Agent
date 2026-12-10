package hostworker

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// units are Docker's size units in bytes: decimal (kB, MB) and binary (KiB, MiB).
var units = map[string]float64{"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12,
	"kib": 1024, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40}

var (
	sizeText = regexp.MustCompile(`^\s*([0-9.]+)\s*([A-Za-z]*)\s*$`)
	dbName   = regexp.MustCompile(`^forge-([a-z][a-z0-9-]*)-(staging|production)-db$`)
)

// psFormat are the five columns `docker ps` prints of each container.
const psFormat = "{{.Names}}\t{{.Label \"forge.app\"}}\t{{.Label \"forge.env\"}}\t{{.Label \"forge.role\"}}\t{{.State}}"

// dfWait is how long `docker system df -v` may take: it sizes every volume.
const dfWait = 300 * time.Second

// Megabytes is a size as Docker prints it ("1.2kB", "3.4MiB", "0B") in megabytes; anything else is 0. An
// unknown unit counts as bytes, as in Python.
func Megabytes(text string) float64 {
	found := sizeText.FindStringSubmatch(text)
	if found == nil {
		return 0
	}
	number, err := strconv.ParseFloat(found[1], 64)
	if err != nil {
		return 0 // "1.2.3": Python raises here; a size Docker never prints counts as nothing
	}
	unit, ok := units[strings.ToLower(found[2])]
	if !ok {
		unit = 1
	}
	return number * unit / 1e6
}

// Owner says which app and environment a container belongs to: its labels, or a database's name
// forge-<app>-<env>-db.
func Owner(name, app, env string) (string, string, bool) {
	if app != "" && env != "" {
		return app, env, true
	}
	found := dbName.FindStringSubmatch(name)
	if found == nil {
		return "", "", false
	}
	return found[1], found[2], true
}

// Meter measures what the apps on this host use, through Docker and the data folder.
type Meter struct {
	Docker  Docker
	DataDir string
	Disk    DiskFunc // nil: DiskUsage
}

// container is one of the apps' containers.
type container struct {
	app, env string
	running  bool
}

// Usage is what every app uses on this host now, summed over its containers (services and database):
// CPU, memory and network from `docker stats`, disk from its volumes and its folder <DataDir>/apps/<app>-<env>,
// and the data disk's free space in GB.
func (m *Meter) Usage(ctx context.Context) (host.HostUsage, error) {
	names, owned, err := m.containers(ctx)
	if err != nil {
		return host.HostUsage{}, err
	}
	apps, order := map[string]*host.AppUsage{}, []string{}
	var live []string
	for _, name := range names {
		c := owned[name]
		key := c.app + "/" + c.env
		if apps[key] == nil {
			apps[key] = &host.AppUsage{App: c.app, Environment: host.Environment(c.env)}
			order = append(order, key)
		}
		apps[key].Containers++
		if c.running {
			apps[key].Running++
			live = append(live, name)
		}
	}
	if len(live) > 0 {
		m.addStats(ctx, live, owned, apps)
	}
	m.addDisk(ctx, apps)
	free, err := m.freeGB()
	if err != nil {
		return host.HostUsage{}, err
	}
	report := host.HostUsage{Apps: make([]host.AppUsage, 0, len(order)), DiskFreeGB: free}
	for _, key := range order {
		report.Apps = append(report.Apps, *apps[key])
	}
	return report, nil
}

// containers are the apps' containers by name, in docker's order; checks, builds and migrations are not.
func (m *Meter) containers(ctx context.Context) ([]string, map[string]container, error) {
	listed, err := m.Docker.Run(ctx, "ps", "-a", "--filter", "label=forge.app", "--format", psFormat)
	if err != nil {
		return nil, nil, err
	}
	if listed.Code != 0 {
		// Stricter than Python, which reads the empty output as "no apps": a report of nothing would
		// look like apps that use nothing.
		return nil, nil, fmt.Errorf("docker ps failed: %s", cutRunes(strings.TrimSpace(listed.Err), 500))
	}
	var names []string
	owned := map[string]container{}
	for _, line := range strings.Split(listed.Out, "\n") {
		parts := append(strings.Split(strings.TrimRight(line, "\r"), "\t"), "", "", "", "", "")[:5]
		name, role := parts[0], parts[3]
		if role == "check" || role == "build" || role == "migrate" {
			continue
		}
		app, env, ok := Owner(name, parts[1], parts[2])
		if !ok {
			continue
		}
		if _, seen := owned[name]; !seen {
			names = append(names, name)
		}
		owned[name] = container{app: app, env: env, running: parts[4] == "running"}
	}
	return names, owned, nil
}

// addStats adds each running container's `docker stats` line to its app; lines that are no JSON or of
// another container are skipped.
func (m *Meter) addStats(ctx context.Context, live []string, owned map[string]container, apps map[string]*host.AppUsage) {
	args := append([]string{"stats", "--no-stream", "--format", "{{json .}}"}, live...)
	stats, err := m.Docker.Run(ctx, args...)
	if err != nil {
		return
	}
	for _, line := range strings.Split(stats.Out, "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		c, ok := owned[field(row, "Name", "")]
		if !ok {
			continue
		}
		entry := apps[c.app+"/"+c.env]
		entry.CPUPercent += number(strings.TrimRight(field(row, "CPUPerc", "0"), "%"))
		memory, _, _ := strings.Cut(field(row, "MemUsage", "0B"), "/")
		entry.MemoryMB += Megabytes(memory)
		received, sent, _ := strings.Cut(field(row, "NetIO", "0B / 0B"), "/")
		entry.NetRxMB += Megabytes(received)
		entry.NetTxMB += Megabytes(sent)
	}
}

// addDisk adds each app's volumes (its files and its database) and its folder on the host.
func (m *Meter) addDisk(ctx context.Context, apps map[string]*host.AppUsage) {
	ctx, cancel := context.WithTimeout(ctx, dfWait)
	defer cancel()
	sizes := map[string]float64{}
	if listed, err := m.Docker.Run(ctx, "system", "df", "-v", "--format", "{{json .Volumes}}"); err == nil {
		var volumes []map[string]any
		if json.Unmarshal([]byte(listed.Out), &volumes) == nil {
			for _, v := range volumes {
				sizes[field(v, "Name", "")] = Megabytes(field(v, "Size", "0B"))
			}
		}
	}
	for _, entry := range apps {
		prefix := "forge-" + entry.App + "-" + string(entry.Environment)
		entry.DiskMB += sizes[prefix+"-files"] + sizes[prefix+"-db-data"]
		entry.DiskMB += folderMB(filepath.Join(m.DataDir, "apps", entry.App+"-"+string(entry.Environment)))
	}
}

// freeGB is the data disk's free space in GB, rounded to 2 places.
func (m *Meter) freeGB() (float64, error) {
	disk := m.Disk
	if disk == nil {
		disk = DiskUsage
	}
	free, _, err := disk(existing(m.DataDir))
	if err != nil {
		return 0, err
	}
	return math.Round(float64(free)/1e9*100) / 100, nil
}

// folderMB is the size of a folder's files in megabytes (0 when it is not there).
func folderMB(folder string) float64 {
	var total int64
	// A file that goes away while it is counted is left out, as is a folder that is not there.
	_ = filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return float64(total) / 1e6
}

// field is a JSON value as Python's str(row.get(key, fallback)) reads it.
func field(row map[string]any, key, fallback string) string {
	value, ok := row[key]
	if !ok {
		return fallback
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// number is a finite float, or 0 for text that is none.
func number(text string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}
