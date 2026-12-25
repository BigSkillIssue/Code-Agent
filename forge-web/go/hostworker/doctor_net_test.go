package hostworker_test

// The firewall and Caddy checks of `forge-host-worker doctor` (doctor.py firewall_check, caddy_check). Docker's
// checks are UW06b's (dockerchecks_test.go), the data folder's are in doctor_test.go.
//
// Ported from tests/test_host_edge.py:
//   - test_a_ready_host_passes_every_check, its firewall and Caddy part -> TestAReadyHostPassesTheNetworkChecks
//   - test_doctor_names_every_missing_piece_with_its_fix, the same part ->
//     TestTheNetworkChecksNameEveryMissingPiece

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestAReadyHostPassesTheNetworkChecks(t *testing.T) {
	r := &iptablesRecorder{present: map[string]bool{"DOCKER-USER -j FORGE-EGRESS": true, "INPUT -j FORGE-HOST": true}}
	want := hostworker.Check{Name: "firewall", OK: true, Detail: "DOCKER-USER jumps to FORGE-EGRESS, INPUT to FORGE-HOST"}
	if got := hostworker.FirewallCheck(context.Background(), r.run, true); got != want {
		t.Errorf("firewall = %+v, want %+v", got, want)
	}
	ran := []ranCommand{{"iptables -C DOCKER-USER -j FORGE-EGRESS", ""}, {"iptables -C INPUT -j FORGE-HOST", ""}}
	if !reflect.DeepEqual(r.ran, ran) { // it looks and changes nothing
		t.Errorf("ran %q, want %q", r.ran, ran)
	}
	want = hostworker.Check{Name: "Caddy", OK: true, Detail: "Caddy's admin API answers"}
	if got := hostworker.CaddyCheck(context.Background(), newFakeCaddy(t).srv.URL, nil); got != want {
		t.Errorf("Caddy = %+v, want %+v", got, want)
	}
}

func TestTheNetworkChecksNameEveryMissingPiece(t *testing.T) {
	ctx, r := context.Background(), &iptablesRecorder{}
	const fix = "sudo forge-host-worker firewall --apply"
	want := hostworker.Check{Name: "firewall", Detail: "missing: DOCKER-USER -> FORGE-EGRESS, INPUT -> FORGE-HOST", Fix: fix}
	if got := hostworker.FirewallCheck(ctx, r.run, true); got != want {
		t.Errorf("firewall = %+v, want %+v", got, want)
	}
	r.present = map[string]bool{"DOCKER-USER -j FORGE-EGRESS": true}
	want.Detail = "missing: INPUT -> FORGE-HOST"
	if got := hostworker.FirewallCheck(ctx, r.run, true); got != want {
		t.Errorf("one jump missing = %+v, want %+v", got, want)
	}
	r.ran = nil
	want = hostworker.Check{Name: "firewall", OK: true, Detail: "not checked: run doctor as root to check the firewall"}
	if got := hostworker.FirewallCheck(ctx, r.run, false); got != want || len(r.ran) != 0 { // only root can tell
		t.Errorf("without root = %+v after %q, want %+v and no command", got, r.ran, want)
	}
	caddy := newFakeCaddy(t)
	caddy.set(func(c *fakeCaddy) { c.away = true })
	refuses := httptest.NewServer(http.NotFoundHandler())
	defer refuses.Close()
	redirects := httptest.NewServer(http.RedirectHandler(newFakeCaddy(t).srv.URL+"/config/", http.StatusFound))
	defer redirects.Close()
	for name, admin := range map[string]string{"away": caddy.srv.URL, "a 404": refuses.URL, "a redirect": redirects.URL, "no port": "http://127.0.0.1:0"} {
		want := hostworker.Check{Name: "Caddy", Detail: "no Caddy at " + admin,
			Fix: "install Caddy and start it with deploy/host/Caddyfile (docs/EINRICHTUNG.md §11)"}
		if got := hostworker.CaddyCheck(ctx, admin, nil); got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
}

// TestTheCaddyCheckDoesNotHang: doctor ends although something on the port says nothing.
func TestTheCaddyCheckDoesNotHang(t *testing.T) {
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer silent.Close()
	if c := hostworker.CaddyCheck(context.Background(), silent.URL, &http.Client{Timeout: 50 * time.Millisecond}); c.OK {
		t.Errorf("Caddy = %+v", c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if c := hostworker.CaddyCheck(ctx, silent.URL, nil); c.OK {
		t.Errorf("Caddy = %+v", c)
	}
}
