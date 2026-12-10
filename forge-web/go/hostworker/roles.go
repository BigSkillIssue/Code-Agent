package hostworker

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// measure is one usage report's measurement.
type measure func(ctx context.Context) (host.HostUsage, error)

// startRoleLoops starts the loops of the host's roles: reporting what the apps use, or a storage node's
// room for blobs. The other roles have nothing to run yet, and the device loop of --devices is UW07's.
func (c *Client) startRoleLoops(ctx context.Context, tasks *sync.WaitGroup) {
	roles := c.Roles()
	var others []string
	for _, role := range roles {
		if role != host.RoleApps && role != host.RoleStorage {
			others = append(others, string(role))
		}
	}
	if len(others) > 0 {
		c.log().Info(fmt.Sprintf("this host's roles %s have nothing to run yet", strings.Join(others, ", ")))
	}
	var loop measure
	switch {
	case c.hasRole(host.RoleApps):
		loop = c.appsUsage
		if c.Devices {
			c.log().Warn("--devices: this worker runs no emulators yet")
		}
	case c.Devices:
		c.log().Warn("--devices needs the apps role; no emulators run on this host")
	}
	if loop == nil && c.hasRole(host.RoleStorage) {
		loop = c.storageUsage
	}
	if loop == nil {
		return
	}
	tasks.Add(1)
	go func() {
		defer tasks.Done()
		c.reportUsage(ctx, loop)
	}()
}

// appsUsage is what the runner measures of the apps.
func (c *Client) appsUsage(ctx context.Context) (host.HostUsage, error) {
	if c.Runner == nil {
		return host.HostUsage{}, nil
	}
	return c.Runner.Usage(ctx)
}

// storageUsage is a storage node's report: no apps, and the room left for blobs.
func (c *Client) storageUsage(context.Context) (host.HostUsage, error) {
	room, err := c.Blobs.Room()
	if err != nil {
		return host.HostUsage{}, err
	}
	return host.HostUsage{Apps: []host.AppUsage{}, DiskFreeGB: float64(room) / 1e9}, nil
}

// reportUsage tells the server what the apps use every UsageEvery until ctx ends; trouble is only logged.
func (c *Client) reportUsage(ctx context.Context, measure measure) {
	for ctx.Err() == nil {
		if err := c.sendUsage(ctx, measure); err != nil && ctx.Err() == nil {
			c.log().Warn("reporting what the apps use failed: " + err.Error())
		}
		c.sleep(ctx, c.UsageEvery)
	}
}

// sendUsage measures once and sends POST /api/host/metrics.
func (c *Client) sendUsage(ctx context.Context, measure measure) error {
	usage, err := measure(ctx)
	if err != nil {
		return err
	}
	if err := usage.Validate(); err != nil {
		return fmt.Errorf("the usage is not valid: %w", err)
	}
	return c.API.callJSON(ctx, http.MethodPost, "/api/host/metrics", usage, nil)
}
