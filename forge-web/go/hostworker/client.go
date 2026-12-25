package hostworker

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The answers to jobs this host has no role for, word for word as the Python worker sends them.
const (
	NotApps    = "this host does not have the apps role, so it runs no apps"
	NotStorage = "this host does not have the storage role, so it keeps no blobs"
)

const (
	usageEvery = 300 * time.Second // USAGE_EVERY_S
	maxBackoff = 60 * time.Second
	maxSlots   = 8 // the server refuses free_slots above 8
)

// Client takes jobs from one Forge Web server and runs them on this host. The worker only ever connects
// out, so the host needs no port open to Forge Web. Set the fields before Serve; they are not changed
// while it runs.
type Client struct {
	API        *API
	Key        [32]byte      // the host's X25519 private key; the secrets are sealed to it
	Runner     Runner        // apps jobs
	DataDir    string        // uploads wait in <DataDir>/outgoing/<job id>.fbk (archive) and .aab (android)
	Slots      int           // 1..8
	Blobs      *BlobStore    // the storage role's
	Mesh       MeshSync      // nil: none
	Devices    bool          // --devices
	UsageEvery time.Duration // the usage loop's interval
	// MakeDevice makes the device of one session, with Devices on an apps host. nil: this host runs none.
	MakeDevice func(offer devicewire.DeviceOffer) devicesession.Device
	// Sleep is every wait (backoff and the usage interval); it returns early when ctx ends. nil: a timer.
	Sleep func(ctx context.Context, d time.Duration)
	Log   *slog.Logger // nil: slog.Default()

	mu       sync.Mutex
	roles    []host.Role         // as the server's last answer names them
	revision int64               // the mesh revision of the last answer
	running  map[string]struct{} // the ids of the jobs being worked on
}

// NewClient is a client with Python's defaults: 2 slots, a usage report every 300 s, the blobs in
// <dataDir>/blobs, no mesh and no devices.
func NewClient(api *API, key [32]byte, runner Runner, dataDir string) *Client {
	return &Client{
		API:        api,
		Key:        key,
		Runner:     runner,
		DataDir:    dataDir,
		Slots:      2,
		Blobs:      NewBlobStore(filepath.Join(dataDir, "blobs")),
		UsageEvery: usageEvery,
		running:    map[string]struct{}{},
	}
}

// Serve asks for jobs until ctx ends, then cancels the running jobs and the role loops, waits for them and
// returns nil. Network trouble only slows it down (1, 2, 4 ... at most 60 s between polls); with every slot
// busy it does not poll until a job ends. The role loops start once, after the first answer that names
// roles. Every job gets a result, also when it fails, unless the stop cuts it short: then the server
// offers it again, since it is no longer in the poll's running list.
func (c *Client) Serve(ctx context.Context) error {
	var tasks sync.WaitGroup
	defer tasks.Wait()
	freed := make(chan struct{}, 1) // a job ended: there may be a free slot
	backoff := time.Second
	loops := false
	for ctx.Err() == nil {
		if c.busy() >= c.slots() {
			select {
			case <-freed:
			case <-ctx.Done():
			}
			continue
		}
		job, err := c.Poll(ctx)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			c.log().Warn("asking the server for work failed: " + err.Error())
			c.sleep(ctx, backoff)
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = time.Second
		if !loops && len(c.Roles()) > 0 {
			loops = true
			c.startRoleLoops(ctx, &tasks)
		}
		c.syncMesh(ctx)
		if job != nil {
			c.start(ctx, *job, &tasks, freed)
		}
	}
	return nil
}

// syncMesh keeps the mesh at the last answer's revision; every role is in the network.
func (c *Client) syncMesh(ctx context.Context) {
	if c.Mesh == nil {
		return
	}
	c.mu.Lock()
	revision := c.revision
	c.mu.Unlock()
	if err := c.Mesh.Sync(ctx, c.API, revision); err != nil && ctx.Err() == nil {
		c.log().Warn("keeping the mesh in step failed: " + err.Error())
	}
}

// start runs a job in a goroutine of its own; it counts as running until its result is sent.
func (c *Client) start(ctx context.Context, job host.HostJob, tasks *sync.WaitGroup, freed chan<- struct{}) {
	c.mu.Lock()
	if c.running == nil {
		c.running = map[string]struct{}{}
	}
	c.running[job.ID] = struct{}{}
	c.mu.Unlock()
	tasks.Add(1)
	go func() {
		defer tasks.Done()
		c.handle(ctx, job)
		c.mu.Lock()
		delete(c.running, job.ID)
		c.mu.Unlock()
		select {
		case freed <- struct{}{}:
		default: // a wake-up is pending already
		}
	}()
}

// Roles are the roles of the last answer (an answer without roles: [apps]; unknown roles left out).
func (c *Client) Roles() []host.Role {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.roles)
}

// hasRole says whether the last answer gave this host the role.
func (c *Client) hasRole(role host.Role) bool {
	return slices.Contains(c.Roles(), role)
}

// runningIDs are the running jobs' ids, sorted, never nil (the poll sends [] rather than null).
func (c *Client) runningIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := make([]string, 0, len(c.running))
	for id := range c.running {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (c *Client) busy() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.running)
}

// slots is Slots within what the server takes.
func (c *Client) slots() int { return min(max(c.Slots, 1), maxSlots) }

func (c *Client) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// sleep waits d, or less when ctx ends first.
func (c *Client) sleep(ctx context.Context, d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(ctx, d)
		return
	}
	wait(ctx, d)
}

// wait waits d, or less when ctx ends first.
func wait(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}
