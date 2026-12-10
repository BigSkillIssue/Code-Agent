//go:build windows

package winworker_test

// The service's handler, driven with its own channels instead of the service control manager.

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

func status(t *testing.T, changes <-chan svc.Status) svc.Status {
	t.Helper()
	select {
	case s := <-changes:
		return s
	case <-time.After(10 * time.Second):
		t.Fatalf("no status from the handler")
	}
	return svc.Status{}
}

func TestServiceStartsAndStops(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown} {
		stopped := make(chan struct{})
		service := &winworker.Service{Run: func(ctx context.Context) error {
			<-ctx.Done()
			close(stopped)
			return nil
		}, StopWait: 5 * time.Second}
		requests := make(chan svc.ChangeRequest)
		changes := make(chan svc.Status, 16)
		type exit struct {
			special bool
			code    uint32
		}
		done := make(chan exit, 1)
		go func() {
			special, code := service.Execute(nil, requests, changes)
			done <- exit{special, code}
		}()
		if s := status(t, changes); s.State != svc.StartPending {
			t.Errorf("first status = %v, want StartPending", s.State)
		}
		running := status(t, changes)
		if running.State != svc.Running || running.Accepts != svc.AcceptStop|svc.AcceptShutdown {
			t.Errorf("second status = %+v, want Running accepting Stop and Shutdown", running)
		}
		requests <- svc.ChangeRequest{Cmd: svc.Interrogate, CurrentStatus: running}
		if s := status(t, changes); s.State != svc.Running {
			t.Errorf("Interrogate answered %v", s.State)
		}
		requests <- svc.ChangeRequest{Cmd: cmd}
		if s := status(t, changes); s.State != svc.StopPending {
			t.Errorf("after %v: %v, want StopPending", cmd, s.State)
		}
		if s := status(t, changes); s.State != svc.Stopped {
			t.Errorf("then %v, want Stopped", s.State)
		}
		select {
		case <-stopped:
		default:
			t.Errorf("the worker's context was not ended")
		}
		if e := <-done; e.special || e.code != 0 {
			t.Errorf("Execute = %v, %d; want false, 0", e.special, e.code)
		}
	}
	if winworker.ServiceName != "ForgeWinWorker" {
		t.Errorf("ServiceName = %q", winworker.ServiceName)
	}
}

func TestAServiceWhoseWorkerFails(t *testing.T) {
	service := &winworker.Service{Run: func(context.Context) error { return errors.New("no token file") }}
	changes := make(chan svc.Status, 16)
	special, code := service.Execute(nil, make(chan svc.ChangeRequest), changes)
	close(changes)
	var last svc.State
	for s := range changes {
		last = s.State
	}
	if special || code != 1 || last != svc.Stopped {
		t.Errorf("Execute = %v, %d, last status %v; want false, 1, Stopped", special, code, last)
	}
}
