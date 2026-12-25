package hostworker_test

// dockerStandIn is tests/docker_standin.py's FakeDocker in Go: Docker that runs nothing, remembers
// containers, networks and volumes, records every call and reads each --env-file when it is run. It is both
// hostworker.Docker and hostworker.DockerStream. (metrics_test.go's fakeDocker of UW05 only lists; this one
// is the runner's.) Besides Python's switches (fail, failing) it has a hook for single answers, a block for
// commands that wait for their context (a cancelled job), overtime for those that outlive their own time
// limit, and a delay (races). As the real daemon it keeps a network a running container is on, and as
// DockerCLI it keeps only the end of a long stdout in Run, but passes all of it on in RunOut. Networks and
// addresses are in docker_fake_networks_test.go, the plan, job and source helpers of docker_standin.py in
// plan_helpers_test.go, those of the throwaway jobs in throwaway_helpers_test.go.

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// sawEnv is an --env-file as it was when docker read it.
type sawEnv struct {
	path, text string
	mode       os.FileMode // Lstat's mode
}

// standInContainer is one container the stand-in remembers.
type standInContainer struct {
	labels  map[string]string
	running bool
	network string   // --network
	fixed   string   // --ip
	address string   // on its network, while it runs
	mounts  []string // its -v values; a volume one of them names cannot be removed
}

type dockerStandIn struct {
	mu           sync.Mutex
	runtimes     []string
	userns       bool
	volumes      map[string]bool
	failing      map[string]bool // arguments whose `run` fails (failing tests, say)
	fail         map[string]bool // images whose `run` fails (a broken build)
	onceEnvFiles []string        // the --env-file of each throwaway (`--rm`) run
	envFiles     map[string]string
	envSeen      []sawEnv
	calls        [][]string
	limits       []time.Duration // the time each call had (its context's deadline), 0 for none
	containers   map[string]*standInContainer
	order        []string // container names in the order they were made
	networks     map[string]*standInNetwork
	logs         map[string]string // container -> what `docker logs` prints
	health       []string          // the URLs the runner's health check asked
	healthWait   []time.Duration
	rmN          int

	// hook answers a call before the stand-in does (ok true); it runs outside the lock.
	hook func(ctx context.Context, args []string) (hostworker.DockerResult, error, bool)
	// block makes a matching `run --rm` or exec wait until its context ends; the container stays, as a real
	// one does when only the docker client is killed. Each blocked call is sent to blocked (if not nil).
	block   func(args []string) bool
	blocked chan []string
	// overtime makes a matching `run --rm` or exec end as one that outlived its own time limit: exit 124
	// with dockerFor's text, the container of a run still there.
	overtime func(args []string) bool
	// delay makes a matching call take this long (outside the lock), to open races.
	delay func(args []string) time.Duration
}

func newDockerStandIn() *dockerStandIn {
	return &dockerStandIn{
		runtimes:   []string{"runc", "runsc"},
		volumes:    map[string]bool{},
		failing:    map[string]bool{},
		fail:       map[string]bool{},
		envFiles:   map[string]string{},
		containers: map[string]*standInContainer{},
		networks:   builtIn(),
		logs:       map[string]string{},
	}
}

func res(code int, out, err string) hostworker.DockerResult {
	return hostworker.DockerResult{Code: code, Out: out, Err: err}
}

// Run answers a call, with the last 64 KiB of stdout only, as DockerCLI keeps them.
func (d *dockerStandIn) Run(ctx context.Context, args ...string) (hostworker.DockerResult, error) {
	r, err := d.answer(ctx, args)
	r.Out = r.Out[max(len(r.Out)-64<<10, 0):]
	return r, err
}

// answer records the call and answers it; a context that has ended is an error, and the call is not
// recorded (docker never ran).
func (d *dockerStandIn) answer(ctx context.Context, args []string) (hostworker.DockerResult, error) {
	if err := ctx.Err(); err != nil {
		return hostworker.DockerResult{}, err
	}
	d.mu.Lock()
	d.calls = append(d.calls, slices.Clone(args))
	limit := time.Duration(0)
	if deadline, ok := ctx.Deadline(); ok {
		limit = time.Until(deadline)
	}
	d.limits = append(d.limits, limit)
	hook, delay, block, blocked, overtime := d.hook, d.delay, d.block, d.blocked, d.overtime
	d.mu.Unlock()
	if hook != nil {
		if r, err, ok := hook(ctx, args); ok {
			return r, err
		}
	}
	if delay != nil {
		if wait := delay(args); wait > 0 {
			time.Sleep(wait)
		}
	}
	if len(args) > 0 && args[0] == "run" {
		return d.doRun(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "exec" {
		if overtime != nil && overtime(args) {
			return tookTooLong(ctx, "exec"), nil
		}
		if block != nil && block(args) {
			return d.waitForEnd(ctx, args, blocked)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(args) == 0 {
		return res(0, "", ""), nil
	}
	rest := args[1:]
	switch args[0] {
	case "info":
		return d.doInfo(rest), nil
	case "network":
		return d.doNetwork(rest), nil
	case "volume":
		return d.doVolume(rest), nil
	case "container":
		return d.doInspect(rest[1:]), nil // container inspect is the only one asked
	case "inspect":
		return d.doInspect(rest), nil
	case "rm":
		for _, name := range rest {
			if !strings.HasPrefix(name, "-") {
				delete(d.containers, name)
				d.order = slices.DeleteFunc(d.order, func(n string) bool { return n == name })
			}
		}
		return res(0, "", ""), nil
	case "start", "stop":
		for _, name := range rest {
			c, ok := d.containers[name]
			if !ok {
				return res(1, "", "Error response from daemon: No such container: "+name), nil
			}
			if wrong := d.startOrStop(c, args[0] == "start"); wrong != "" {
				return res(1, "", wrong), nil
			}
		}
		return res(0, "", ""), nil
	case "ps":
		return d.doPs(rest), nil
	case "logs":
		name := rest[len(rest)-1]
		if _, ok := d.containers[name]; !ok { // as the real daemon: after `rm` the log is gone
			return res(1, "", "Error response from daemon: No such container: "+name), nil
		}
		return res(0, d.logs[name], ""), nil
	case "stats":
		var lines []string
		for _, name := range rest {
			if _, ok := d.containers[name]; ok {
				line, _ := json.Marshal(map[string]string{"Name": name})
				lines = append(lines, string(line))
			}
		}
		return res(0, strings.Join(lines, "\n"), ""), nil
	case "system":
		names := make([]string, 0, len(d.volumes))
		for v := range d.volumes {
			names = append(names, v)
		}
		slices.Sort(names)
		vols := []map[string]string{}
		for _, v := range names {
			vols = append(vols, map[string]string{"Name": v, "Size": "0B"})
		}
		out, _ := json.Marshal(vols)
		return res(0, string(out), ""), nil
	}
	return res(0, "", ""), nil // exec and the rest
}

// startOrStop starts or stops a container; what the daemon says when it cannot. The lock is held.
func (d *dockerStandIn) startOrStop(c *standInContainer, start bool) string {
	if start == c.running {
		return ""
	}
	if start {
		if wrong := d.join(c); wrong != "" {
			return wrong
		}
	} else {
		c.address = ""
	}
	c.running = start
	return ""
}

// waitForEnd reports the call as blocked and waits until its context ends.
func (d *dockerStandIn) waitForEnd(ctx context.Context, args []string, blocked chan []string) (hostworker.DockerResult, error) {
	if blocked != nil {
		blocked <- slices.Clone(args)
	}
	<-ctx.Done()
	return hostworker.DockerResult{}, ctx.Err()
}

// tookTooLong is what dockerFor makes of a command that outlived its own time limit.
func tookTooLong(ctx context.Context, command string) hostworker.DockerResult {
	limit := 0.0
	if deadline, ok := ctx.Deadline(); ok {
		limit = math.Round(time.Until(deadline).Seconds())
	}
	return res(124, "", fmt.Sprintf("docker %s took longer than %.0fs", command, limit))
}

// RunOut is Run with stdout into w, all of it: an app's files packed as a tar, a dump for pg_dump, else
// what the command printed (also a failed one's).
func (d *dockerStandIn) RunOut(ctx context.Context, w io.Writer, args ...string) (hostworker.DockerResult, error) {
	r, err := d.answer(ctx, args)
	if err != nil {
		return r, err
	}
	packs := slices.Contains(args, "tar") && slices.Contains(args, "-cf") && r.Out == "built"
	if r.Out != "" && !packs {
		_, err := io.WriteString(w, r.Out)
		r.Out = ""
		return r, err
	}
	if packs {
		tw := tar.NewWriter(w)
		_ = tw.WriteHeader(&tar.Header{Name: "./photo.jpg", Mode: 0o644, Size: 4, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("JPEG"))
		_ = tw.Close()
	} else if r.Code == 0 && slices.Contains(args, "pg_dump") {
		_, _ = w.Write([]byte("PGDMP a dump of " + args[1]))
	}
	r.Out = ""
	return r, nil
}

func (d *dockerStandIn) doInfo(args []string) hostworker.DockerResult {
	if slices.Contains(args, "{{json .SecurityOptions}}") {
		options := []string{"name=seccomp,profile=builtin"}
		if d.userns {
			options = append(options, "name=userns")
		}
		out, _ := json.Marshal(options)
		return res(0, string(out), "")
	}
	runtimes := map[string]any{}
	for _, name := range d.runtimes {
		runtimes[name] = map[string]any{}
	}
	out, _ := json.Marshal(runtimes)
	return res(0, string(out), "")
}

func (d *dockerStandIn) doVolume(args []string) hostworker.DockerResult {
	switch args[0] {
	case "inspect":
		if d.volumes[args[1]] {
			return res(0, "", "")
		}
		return res(1, "", "Error response from daemon: get "+args[1]+": no such volume")
	case "rm":
		for _, name := range args[1:] {
			if strings.HasPrefix(name, "-") {
				continue
			}
			if user := d.userOf(name); user != "" {
				return res(1, "", "Error response from daemon: remove "+name+": volume is in use - ["+user+"]")
			}
			delete(d.volumes, name)
		}
		return res(0, "", "")
	}
	d.volumes[args[len(args)-1]] = true
	return res(0, "", "")
}

// userOf is a container that mounts the volume ("" for none).
func (d *dockerStandIn) userOf(volume string) string {
	for name, c := range d.containers {
		if slices.ContainsFunc(c.mounts, func(m string) bool { return strings.HasPrefix(m, volume+":") }) {
			return name
		}
	}
	return ""
}

func itoa(n int) string { return strconv.Itoa(n) }

// labelsOf are the --label values of a docker run.
func labelsOf(args []string) map[string]string {
	labels := map[string]string{}
	for _, label := range valuesOf(args, "--label") {
		k, v, _ := strings.Cut(label, "=")
		labels[k] = v
	}
	return labels
}

// valuesOf are the arguments after each flag.
func valuesOf(args []string, flag string) []string {
	var values []string
	for i := 1; i < len(args); i++ {
		if args[i-1] == flag {
			values = append(values, args[i])
		}
	}
	return values
}

// missingSource is what docker says of a --mount whose file is not there (-v would make a folder of it).
func missingSource(args []string) string {
	for _, mount := range valuesOf(args, "--mount") {
		for _, part := range strings.Split(mount, ",") {
			if path, ok := strings.CutPrefix(part, "source="); ok {
				if _, err := os.Stat(path); err != nil {
					return `Error response from daemon: invalid mount config for type "bind": bind source path does not exist: ` + path
				}
			}
		}
	}
	return ""
}

func (d *dockerStandIn) doRun(ctx context.Context, args []string) (hostworker.DockerResult, error) {
	d.mu.Lock()
	image := ""
	for _, a := range args {
		if strings.HasPrefix(a, "runtime/") || strings.HasPrefix(a, "postgres:") || strings.HasPrefix(a, "mirror.gcr.io/") {
			image = a
			break
		}
	}
	if d.fail[image] {
		d.mu.Unlock()
		return res(1, "", "npm ERR! build failed"), nil
	}
	for _, a := range args {
		if d.failing[a] {
			d.mu.Unlock()
			return res(1, "", "FAILED tests/test_auth.py::test_sign_in - 1 failed"), nil
		}
	}
	envText := ""
	if i := slices.Index(args, "--env-file"); i >= 0 {
		path := args[i+1]
		data, _ := os.ReadFile(path)
		envText = string(data)
		seen := sawEnv{path: path, text: envText}
		if info, err := os.Lstat(path); err == nil {
			seen.mode = info.Mode()
		}
		d.envSeen = append(d.envSeen, seen)
	}
	made := &standInContainer{labels: labelsOf(args), network: argAfter(args, "--network"), fixed: argAfter(args, "--ip"),
		mounts: valuesOf(args, "-v")}
	wrong := missingSource(args)
	if wrong == "" {
		wrong = d.join(made)
	}
	if wrong != "" {
		d.mu.Unlock()
		return res(125, "", "docker: "+wrong), nil
	}
	made.running = true
	if slices.Contains(args, "--rm") {
		if slices.Contains(args, "--env-file") {
			d.onceEnvFiles = append(d.onceEnvFiles, envText)
		}
		d.rmN++
		name := "rm-" + itoa(d.rmN)
		d.containers[name] = made
		d.order = append(d.order, name)
		block, blocked := d.block, d.blocked
		if d.overtime != nil && d.overtime(args) {
			d.mu.Unlock()
			return tookTooLong(ctx, "run"), nil
		}
		if block != nil && block(args) {
			d.mu.Unlock()
			return d.waitForEnd(ctx, args, blocked)
		}
		delete(d.containers, name)
		d.mu.Unlock()
		return res(0, "built", ""), nil
	}
	defer d.mu.Unlock()
	i := slices.Index(args, "--name")
	if i < 0 {
		return res(125, "", "the stand-in needs --name"), nil
	}
	name := args[i+1]
	if slices.Contains(args, "--env-file") {
		d.envFiles[name] = envText
	}
	if _, ok := d.containers[name]; !ok {
		d.order = append(d.order, name)
	}
	d.containers[name] = made
	return res(0, "c0ffee", ""), nil
}

func (d *dockerStandIn) doPs(args []string) hostworker.DockerResult {
	type filter struct {
		key, value string
		eq         bool
	}
	var wanted []filter
	for i := 1; i < len(args); i++ {
		if args[i-1] == "--filter" {
			k, v, eq := strings.Cut(strings.TrimPrefix(args[i], "label="), "=")
			wanted = append(wanted, filter{k, v, eq})
		}
	}
	all := slices.Contains(args, "-a") || slices.Contains(args, "-aq")
	tabs := slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "\t") })
	var lines []string
	for _, name := range d.order {
		c, ok := d.containers[name]
		if !ok || (!all && !c.running) {
			continue
		}
		match := true
		for _, f := range wanted {
			v, has := c.labels[f.key]
			if !has || (f.eq && v != f.value) {
				match = false
			}
		}
		if !match {
			continue
		}
		if !tabs {
			lines = append(lines, name)
			continue
		}
		state := "exited"
		if c.running {
			state = "running"
		}
		lines = append(lines, strings.Join([]string{name, c.labels["forge.app"], c.labels["forge.env"], c.labels["forge.role"], state}, "\t"))
	}
	return res(0, strings.Join(lines, "\n"), "")
}
