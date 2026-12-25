package hostworker

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// HealthTimeout is how long a service may take to answer its health check (Python's HEALTH_TIMEOUT_S).
const HealthTimeout = 120 * time.Second

// healthy says whether the service answers its health path on the app's network. A yes counts also when ctx ended
// during the check: the release is up, and only a job that is not done yet can be cut off.
func (r *HostRunner) healthy(ctx context.Context, plan *host.DeployPlan, service host.ServicePlan, name string) (bool, error) {
	found, err := r.askAddress(ctx, appNetwork(plan.App, plan.Environment), name)
	if err != nil {
		return false, err
	}
	address := strings.TrimSpace(found.Out)
	if found.Code != 0 || address == "" {
		return false, nil
	}
	check, timeout := r.Health, r.HealthTimeout
	if check == nil {
		check = HTTPHealth
	}
	if timeout <= 0 {
		timeout = HealthTimeout
	}
	if check(ctx, fmt.Sprintf("http://%s:%d%s", address, service.Port, service.Health), timeout) {
		return true, nil
	}
	return false, ctx.Err()
}

// HTTPHealth says whether url answers below 500 (a redirect counts and is not followed) within timeout,
// asked every second, 5 s per request, without a proxy; false when the time is up or ctx ends.
func HTTPHealth(ctx context.Context, url string, timeout time.Duration) bool {
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	deadline := time.Now().Add(timeout)
	for {
		if answered(ctx, client, url) {
			return true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
}

// answered says whether one GET of url answered below 500; the body is closed unread.
func answered(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < http.StatusInternalServerError
}
