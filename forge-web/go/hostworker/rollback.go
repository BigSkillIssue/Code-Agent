package hostworker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Which release is live: the switch to a healthy one, the way back to the one before, and the live one once more.

// switchTo makes a healthy release the live one, stops the one before it and drops the one before that. It has a
// time of its own: a job that ends now must not leave two releases running. An error means that nothing changed.
// Once state.json is written the release is live, and what goes wrong after that is only a note.
func (r *HostRunner) switchTo(ctx context.Context, app string, env host.Environment, release int, state AppState) (note string, err error) {
	next := AppState{Live: &release, Previous: state.Previous}
	stops := state.Live != nil && *state.Live != release
	if stops {
		next.Previous = state.Live
	}
	// Written before the old one stops: a worker that dies in between leaves the app served.
	if err := r.save(app, env, next); err != nil {
		return "", err
	}
	fresh, cancel := afterJob(ctx, switchWait)
	defer cancel()
	var notes []string
	if stops {
		if err := r.stopRelease(fresh, app, env, *state.Live); err != nil {
			notes = append(notes, "the release before was not stopped: "+err.Error())
		}
	}
	if oldest := state.Previous; oldest != nil && !is(next.Live, *oldest) && !is(next.Previous, *oldest) {
		if err := r.dropRelease(fresh, app, env, *oldest); err != nil {
			notes = append(notes, "release "+strconv.Itoa(*oldest)+" was not removed: "+err.Error())
		}
	}
	return strings.Join(notes, "\n"), nil
}

// rollback starts the previous release again; the live one stops only when the previous one is healthy.
func (r *HostRunner) rollback(ctx context.Context, app string, env host.Environment) (host.JobResult, error) {
	state, err := r.State(app, env)
	if err != nil {
		return host.JobResult{}, err
	}
	plan, err := r.savedPlan(app, env, state.Previous)
	if err != nil || state.Live == nil || plan == nil {
		return host.JobResult{OK: false, Release: orZero(state.Live), Error: "there is no previous release"}, err
	}
	if err := checkLinks(plan, r.releaseDir(app, env, plan.Release)); err != nil {
		return host.JobResult{}, err
	}
	services, err := r.restart(ctx, plan)
	if err == nil && len(unhealthyNames(services)) > 0 {
		result := host.JobResult{OK: false, Release: int64(*state.Live), Services: services,
			Error: "the previous release did not get healthy; the live one stays"}
		if err := r.stopAgain(ctx, plan); err != nil {
			result.LogTail = "the previous release was not stopped again: " + err.Error()
		}
		return result, nil
	}
	note := ""
	if err == nil {
		note, err = r.switchTo(ctx, app, env, plan.Release, state)
	}
	if err != nil {
		return host.JobResult{}, andThen(err, r.stopAgain(ctx, plan))
	}
	return host.JobResult{OK: true, Release: int64(plan.Release), Services: services, RolledBack: true, LogTail: note}, nil
}

// stopAgain stops a previous release that did not become the live one, also when the job has ended; it is kept for
// the next try.
func (r *HostRunner) stopAgain(ctx context.Context, plan *host.DeployPlan) error {
	fresh, cancel := afterJob(ctx, takeBackWait)
	defer cancel()
	return r.stopRelease(fresh, plan.App, plan.Environment, plan.Release)
}

// restart starts a kept release's containers one by one and checks each one's health.
func (r *HostRunner) restart(ctx context.Context, plan *host.DeployPlan) ([]host.ServiceState, error) {
	return eachService(plan, func(service host.ServicePlan, name string) (bool, error) {
		started, err := r.docker(ctx, "start", name)
		if err != nil || started.Code != 0 {
			return false, err
		}
		return r.healthy(ctx, plan, service, name)
	})
}

// liveAgain is a release job for what is live already: whatever does not run starts, and the health is asked.
// Nothing is removed, stopped or run anew, whatever comes out: the app may well be serving, and no other release
// could take its place. The kept plan counts, since that is how the containers were made.
func (r *HostRunner) liveAgain(ctx context.Context, asked *host.DeployPlan) (host.JobResult, error) {
	plan, err := r.savedPlan(asked.App, asked.Environment, &asked.Release)
	if err != nil {
		return host.JobResult{}, err
	}
	if plan == nil {
		plan = asked
	}
	if err := checkLinks(plan, r.releaseDir(plan.App, plan.Environment, plan.Release)); err != nil {
		return host.JobResult{}, err
	}
	var failing []string
	if plan.Database {
		ready, err := r.databaseReady(ctx, dbContainer(plan.App, plan.Environment))
		if err != nil {
			return host.JobResult{}, err
		}
		if !ready {
			failing = append(failing, "database")
		}
	}
	services, err := r.restart(ctx, plan)
	if err != nil {
		return host.JobResult{}, err
	}
	result := host.JobResult{OK: true, Release: int64(plan.Release), Services: services}
	if failing = append(failing, unhealthyNames(services)...); len(failing) > 0 {
		result.OK = false
		result.Error = strings.Join(failing, ", ") + " did not get healthy; the live release stays as it is"
		result.Hint = "deploy again to get a new release number"
	}
	return result, nil
}

// planPath is where a release's plan is kept.
func (r *HostRunner) planPath(app string, env host.Environment, release int) string {
	return filepath.Join(r.Folder(app, env), "plans", strconv.Itoa(release)+".json")
}

// savedPlan is the plan a release was started with (kept for rollbacks); nil when there is none.
func (r *HostRunner) savedPlan(app string, env host.Environment, release *int) (*host.DeployPlan, error) {
	if release == nil {
		return nil, nil
	}
	data, err := os.ReadFile(r.planPath(app, env, *release))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var plan host.DeployPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

// keepPlan keeps a release's plan next to it.
func (r *HostRunner) keepPlan(plan *host.DeployPlan) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return writeAtomic(r.planPath(plan.App, plan.Environment, plan.Release), data)
}
