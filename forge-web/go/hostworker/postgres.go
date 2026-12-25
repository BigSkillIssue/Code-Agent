package hostworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The app's database: the official PostgreSQL 16 image, which starts as root to set up its folder and then
// runs as postgres; hence the capabilities it keeps.
const (
	pgImage    = "postgres:16"
	readyWait  = 90 * time.Second
	readyAsk   = 30 * time.Second
	dumpWait   = 3600 * time.Second
	keepDumps  = 5
	memoryData = "memory" // pgRunArgs' data for a database whose data lives in memory
)

// dbContainer is the app's database container.
func dbContainer(app string, env host.Environment) string {
	return "forge-" + app + "-" + string(env) + "-db"
}

// pgRun is what one database container is: its name, network, memory and app, its data (a volume's name,
// "" for <name>-data, memoryData for none), its fixed address ("": Docker chooses), mounts besides, and the job of a
// throwaway one ("" for the app's).
type pgRun struct {
	name, network, ip, app, data, jobID string
	memoryMB                            int
	mounts                              []string
}

// pgRunArgs is `docker run` for a database with its env file.
func pgRunArgs(p pgRun, envFile string) []string {
	args := []string{"run", "-d", "--name", p.name, "--runtime=runsc", "--cap-drop", "ALL"}
	for _, capability := range []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"} {
		args = append(args, "--cap-add", capability)
	}
	args = append(args, "--security-opt", "no-new-privileges", "--restart", "unless-stopped", "--network", p.network)
	if p.ip != "" {
		args = append(args, "--ip", p.ip)
	}
	args = append(args, "--memory", strconv.Itoa(p.memoryMB)+"m", "--pids-limit", "256", "--read-only",
		"--tmpfs", "/tmp", "--tmpfs", "/var/run/postgresql")
	switch p.data {
	case memoryData:
		args = append(args, "--tmpfs", "/var/lib/postgresql/data")
	case "":
		args = append(args, "-v", p.name+"-data:/var/lib/postgresql/data")
	default:
		args = append(args, "-v", p.data+":/var/lib/postgresql/data")
	}
	for _, mount := range p.mounts {
		args = append(args, "-v", mount)
	}
	args = append(args, "--env-file", envFile, "--label", "forge.app="+p.app, "--label", "forge.role=database")
	if p.jobID != "" {
		args = append(args, "--label", "forge.job="+p.jobID)
	}
	return append(args, pgImage)
}

// startDatabase runs a database container with this password; the result of docker run.
func (r *HostRunner) startDatabase(ctx context.Context, p pgRun, password string) (DockerResult, error) {
	env := map[string]string{"POSTGRES_USER": "app", "POSTGRES_DB": "app", "POSTGRES_PASSWORD": password}
	var started DockerResult
	err := withEnvFile(r.Data, env, func(envFile string) error {
		var err error
		started, err = r.docker(ctx, pgRunArgs(p, envFile)...)
		return err
	})
	return started, err
}

// dbURL is a database's URL for its app. It holds the address, not the container's name: inside gVisor nobody
// answers for Docker's names.
func dbURL(password, address string) string {
	return "postgresql://app:" + password + "@" + address + ":5432/app"
}

// dbPassword is the app's database password, made once and kept in db.json (0600, the worker's only). It
// is not sealed, as in Python.
func dbPassword(folder string) (string, error) {
	path := filepath.Join(folder, "db.json")
	data, err := os.ReadFile(path)
	if err == nil {
		var kept struct {
			Password *string `json:"password"`
		}
		if err := json.Unmarshal(data, &kept); err != nil || kept.Password == nil {
			return "", errors.New("db.json holds no password")
		}
		return *kept.Password, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	chosen, err := tokenURLSafe(24)
	if err != nil {
		return "", err
	}
	text, err := json.Marshal(map[string]string{"password": chosen})
	if err != nil {
		return "", err
	}
	return chosen, writeAtomic(path, text)
}

// databaseURL makes the app's network and starts its database; the database's URL ("" without one).
func (r *HostRunner) databaseURL(ctx context.Context, plan *host.DeployPlan) (string, error) {
	network, err := r.ensureNetwork(ctx, plan)
	if err != nil || !plan.Database {
		return "", err
	}
	return r.ensureDatabase(ctx, plan, network)
}

// ensureDatabase starts the app's database if needed and waits until it answers; its URL for the app. The
// database gets the address its network keeps for it; on a network without one Docker's choice is asked for.
func (r *HostRunner) ensureDatabase(ctx context.Context, plan *host.DeployPlan, network string) (string, error) {
	name := dbContainer(plan.App, plan.Environment)
	address, err := r.databaseIP(ctx, network)
	if err != nil {
		return "", err
	}
	password, err := dbPassword(r.Folder(plan.App, plan.Environment))
	if err != nil {
		return "", err
	}
	there, err := r.wakeDatabase(ctx, name)
	if err != nil {
		return "", err
	}
	if !there {
		started, err := r.startDatabase(ctx, pgRun{name: name, network: network, ip: address, app: plan.App, memoryMB: plan.Limits.MemoryMB}, password)
		if err != nil {
			return "", err
		}
		if started.Code != 0 {
			return "", &HostError{Msg: "the database could not start: " + lastRunes(started.Tail(), 500),
				HintText: "see `docker logs` of the database container"}
		}
	}
	if err := waitReady(ctx, r.Docker, name, readyWait); err != nil {
		return "", err
	}
	if address == "" {
		if address, err = r.runningIP(ctx, network, name); err != nil {
			return "", err
		}
	}
	return dbURL(password, address), nil
}

// wakeDatabase starts a database container that is there but stopped; whether there is one.
func (r *HostRunner) wakeDatabase(ctx context.Context, name string) (there bool, err error) {
	state, err := r.docker(ctx, "container", "inspect", "-f", "{{.State.Running}}", name)
	if err != nil || state.Code != 0 {
		return false, err
	}
	if strings.TrimSpace(state.Out) != "true" {
		_, err = r.docker(ctx, "start", name) // one that does not start does not get ready either
	}
	return true, err
}

// databaseReady wakes the database called name; whether there is one that answers.
func (r *HostRunner) databaseReady(ctx context.Context, name string) (bool, error) {
	there, err := r.wakeDatabase(ctx, name)
	if err != nil || !there {
		return false, err
	}
	err = waitReady(ctx, r.Docker, name, readyWait)
	var late *HostError
	if errors.As(err, &late) {
		return false, nil
	}
	return err == nil, err
}

// waitReady waits until the database accepts connections, asking every second; a *HostError after timeout.
func waitReady(ctx context.Context, d Docker, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		ready, err := dockerFor(ctx, d, readyAsk, "exec", name, "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app")
		if err != nil {
			return err
		}
		if ready.Code == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return &HostError{Msg: "the database did not get ready", HintText: "see `docker logs " + name + "`"}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// throwawayDatabase is a database for the host's checks and restore drills, its data in memory and the
// job's label on it (the caller removes the container afterwards); its URL.
func (r *HostRunner) throwawayDatabase(ctx context.Context, jobID, name, network, app string, mounts []string) (string, error) {
	password, err := tokenURLSafe(16)
	if err != nil {
		return "", err
	}
	p := pgRun{name: name, network: network, app: app, data: memoryData, jobID: jobID, memoryMB: 512, mounts: mounts}
	started, err := r.startDatabase(ctx, p, password)
	if err != nil {
		return "", err
	}
	if started.Code != 0 {
		return "", &HostError{Msg: "the check's database could not start: " + lastRunes(started.Tail(), 500),
			HintText: "see the Docker daemon's log"}
	}
	if err := waitReady(ctx, r.Docker, name, readyWait); err != nil {
		return "", err
	}
	address, err := r.runningIP(ctx, network, name)
	if err != nil {
		return "", err
	}
	return dbURL(password, address), nil
}

// backup dumps the app's database on the host before a migration.
func (r *HostRunner) backup(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	state, err := r.State(app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	live := orZero(state.Live)
	if _, err := r.dumpDatabase(ctx, app, env, fmt.Sprintf("r%d", live)); err != nil {
		return host.JobResult{}, err
	}
	return host.JobResult{OK: true, Release: live}, nil
}

// dumpDatabase dumps the app's database (pg_dump's own format) into <app folder>/backups/<unix>-<tag>.dump,
// 0600, and keeps the newest keepDumps by name; the dump's path.
func (r *HostRunner) dumpDatabase(ctx context.Context, app string, env host.Environment, tag string) (string, error) {
	name := dbContainer(app, env)
	there, err := r.wakeDatabase(ctx, name)
	if err != nil {
		return "", err
	}
	if !there {
		return "", &HostError{Msg: "the app has no database on this host yet", HintText: "nothing to back up"}
	}
	if err := waitReady(ctx, r.Docker, name, readyWait); err != nil {
		return "", err
	}
	backups := filepath.Join(r.Folder(app, env), "backups")
	target := filepath.Join(backups, fmt.Sprintf("%d-%s.dump", time.Now().Unix(), tag))
	if err := r.dumpTo(ctx, name, target); err != nil {
		return "", err
	}
	return target, pruneDumps(backups)
}

// dumpTo streams pg_dump into target through a new file (0600) beside it, renamed into place only when
// pg_dump succeeded: a failed dump leaves nothing, and nothing is ever written through a link.
func (r *HostRunner) dumpTo(ctx context.Context, name, target string) error {
	if err := privateDir(filepath.Dir(target)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".dump-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once it is renamed
	dumped, err := dockerOutFor(ctx, r.Docker, dumpWait, tmp, "exec", name, "pg_dump", "-U", "app", "-d", "app", "-Fc")
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	switch {
	case err != nil:
		return err
	case dumped.Code != 0:
		return &HostError{Msg: "pg_dump failed: " + lastRunes(dumped.Tail(), 500), HintText: "see `docker logs " + name + "`"}
	}
	return os.Rename(tmp.Name(), target)
}

// pruneDumps keeps the newest keepDumps dumps in backups, by name (<unix>-r<n>.dump sorts by time), and removes the
// parts that a cut-off worker left there.
func pruneDumps(backups string) error {
	entries, err := os.ReadDir(backups)
	if err != nil {
		return err
	}
	var dumps []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".dump") {
			dumps = append(dumps, e.Name())
		}
	}
	slices.Sort(dumps)
	errs := []error{removeDumpParts(backups)}
	for _, old := range dumps[:max(len(dumps)-keepDumps, 0)] {
		errs = append(errs, removeIfThere(filepath.Join(backups, old)))
	}
	return errors.Join(errs...)
}
