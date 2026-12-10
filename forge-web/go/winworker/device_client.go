package winworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// devicePrefix is where the device sessions' routes are.
const devicePrefix = "/api/win/devices"

// Device is a device the agent works on: started from the packed commit, then one action at a time.
type Device interface {
	Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error)
	Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error)
	Close() error
}

// DeviceMaker makes the device of one session on the machine's sandbox.
type DeviceMaker func(sandbox *SandboxRunner, offer devicewire.DeviceOffer) Device

// errStartTimeout is a device that did not start within the offer's start time.
var errStartTimeout = errors.New("the device did not start in time")

// DeviceClient runs this machine's device sessions, one after the other: it asks Forge Web for a session,
// starts the app, hands the agent's actions to it and their answers back until the session ends.
type DeviceClient struct {
	api     *api
	sandbox *SandboxRunner
	opts    Options
}

// NewDeviceClient is a device client of server with the worker's token, on the machine's sandbox.
func NewDeviceClient(server, token string, sandbox *SandboxRunner, opts Options) *DeviceClient {
	opts = opts.withDefaults()
	return &DeviceClient{api: newAPI(server, token, opts), sandbox: sandbox, opts: opts}
}

// Serve asks for sessions until ctx ends and runs each; network trouble only slows it down. nil once ctx
// is done.
func (d *DeviceClient) Serve(ctx context.Context) error {
	backoff := d.opts.Backoff
	for ctx.Err() == nil {
		offer, err := d.poll(ctx)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			d.api.log.Warn("asking for device sessions failed", "error", err)
			if sleep(ctx, backoff) != nil {
				break
			}
			backoff = min(2*backoff, d.opts.MaxBackoff)
			continue
		}
		backoff = d.opts.Backoff
		if offer != nil {
			d.Run(ctx, *offer)
		}
	}
	return nil
}

// poll is one ask for a session: an offer, or nil.
func (d *DeviceClient) poll(ctx context.Context) (*devicewire.DeviceOffer, error) {
	status, data, err := d.api.call(ctx, http.MethodPost, devicePrefix+"/poll", nil)
	if err != nil {
		return nil, err
	}
	if !success(status) {
		return nil, statusError(http.MethodPost, devicePrefix+"/poll", status)
	}
	var found devicewire.DevicePoll
	if err := decodeValid(data, &found); err != nil {
		return nil, err
	}
	return found.Session, nil
}

// Run is one session from its start to its end; whatever goes wrong ends it, and the server hears why
// (unless the worker stops). The device is closed and the source deleted in any case.
func (d *DeviceClient) Run(ctx context.Context, offer devicewire.DeviceOffer) {
	device := d.opts.MakeDevice(d.sandbox, offer)
	source := filepath.Join(d.sandbox.Work, "devices", offer.ID+".tar.gz")
	defer func() {
		if err := device.Close(); err != nil {
			d.api.log.Warn("closing a device failed", "session", offer.ID, "error", err)
		}
		os.Remove(source)
	}()
	err := d.session(ctx, offer, device, source)
	if err == nil || ctx.Err() != nil {
		return
	}
	var problem *DeviceProblem
	switch {
	case errors.As(err, &problem):
		d.reportEnd(ctx, offer.ID, problem.Message, problem.Hint)
	case errors.Is(err, errStartTimeout):
		d.reportEnd(ctx, offer.ID, errStartTimeout.Error(), "")
	default:
		d.api.log.Error("a device session failed", "session", offer.ID, "error", err)
		d.reportEnd(ctx, offer.ID, cutBytes("the device stopped: "+err.Error(), 500), "")
	}
}

// session fetches the source, starts the device, sends its first answer and relays the actions.
func (d *DeviceClient) session(ctx context.Context, offer devicewire.DeviceOffer, device Device, source string) error {
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		return err
	}
	status, err := d.api.download(ctx, devicePrefix+"/"+offer.ID+"/source", source)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return deviceProblem(fmt.Sprintf("the server did not hand over the source (%d)", status))
	}
	startCtx, cancel := context.WithTimeout(ctx, seconds(offer.StartTimeoutS))
	first, err := device.Start(startCtx, source)
	timedOut := errors.Is(startCtx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil && timedOut && ctx.Err() == nil {
		return errStartTimeout
	}
	if err != nil {
		return err
	}
	if _, err := d.send(ctx, offer.ID, "answer", first); err != nil {
		return err
	}
	return d.relay(ctx, offer, device)
}

// relay hands the agent's actions to the device one by one, until the session ends or its time is up.
func (d *DeviceClient) relay(ctx context.Context, offer devicewire.DeviceOffer, device Device) error {
	deadline := time.Now().Add(seconds(offer.MaxS))
	path := devicePrefix + "/" + offer.ID + "/next"
	for ctx.Err() == nil && time.Now().Before(deadline) {
		status, data, err := d.api.call(ctx, http.MethodPost, path, nil)
		if err != nil {
			return err
		}
		if status == http.StatusConflict {
			return nil // the server forgot the session (a restart): nothing to answer
		}
		if !success(status) {
			return statusError(http.MethodPost, path, status)
		}
		var next devicewire.DeviceNext
		if err := decodeValid(data, &next); err != nil {
			return err
		}
		if next.Ended || next.Action != nil && next.Action.Kind == devicewire.Stop {
			return nil
		}
		if next.Action == nil {
			continue
		}
		answer, err := d.act(ctx, device, *next.Action)
		if err != nil {
			return err
		}
		if ended, err := d.send(ctx, offer.ID, "answer", answer); err != nil || ended {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.reportEnd(ctx, offer.ID, "the session's time is up", "")
	return nil
}

// act has the device do one action; a problem doing it is an answer too.
func (d *DeviceClient) act(ctx context.Context, device Device, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	answer, err := device.Act(ctx, action)
	var problem *DeviceProblem
	if errors.As(err, &problem) {
		return devicewire.DeviceAnswer{Seq: action.Seq, Error: firstRunes(problem.Message, 2000),
			Hint: firstRunes(problem.Hint, 2000), MediaType: devicewire.PNG}, nil
	}
	return answer, err
}

// send hands an answer (or the end) to the server; whether the session is over. 409 says it is.
func (d *DeviceClient) send(ctx context.Context, sessionID, what string, answer devicewire.DeviceAnswer) (bool, error) {
	path := devicePrefix + "/" + sessionID + "/" + what
	status, data, err := d.api.call(ctx, http.MethodPost, path, answer)
	if err != nil {
		return false, err
	}
	if status == http.StatusConflict {
		return true, nil
	}
	if !success(status) {
		return false, statusError(http.MethodPost, path, status)
	}
	var found any
	if err := json.Unmarshal(data, &found); err != nil {
		return false, fmt.Errorf("the server's answer cannot be read: %w", err)
	}
	fields, _ := found.(map[string]any)
	return truthy(fields["ended"]), nil
}

// reportEnd tells the server the device stopped; trouble doing so is only logged.
func (d *DeviceClient) reportEnd(ctx context.Context, sessionID, message, hint string) {
	end := devicewire.DeviceAnswer{Seq: 0, Error: firstRunes(message, 2000), Hint: firstRunes(hint, 2000),
		MediaType: devicewire.PNG}
	if _, err := d.send(ctx, sessionID, "ended", end); err != nil {
		d.api.log.Warn("reporting the end of a device session failed", "session", sessionID, "error", err)
	}
}

// cutBytes is the start of s, at most n bytes, never in the middle of a character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	end := n
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
