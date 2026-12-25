package devicesession

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// The pauses after network trouble: the first, doubled each time up to the most.
const (
	defaultBackoff    = time.Second
	defaultMaxBackoff = 60 * time.Second
)

// maxText is how many characters of an error or a hint the server takes.
const maxText = 2_000

// Device is one session's device: started from the packed commit, then one action at a time. Close always
// comes last and exactly once, also when Start failed or was never reached.
type Device interface {
	Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error)
	Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error)
	Close() error
}

// Problem says the device could not do what was asked; Hint says what may help. During an action it is the
// action's answer, any other error ends the session.
type Problem struct {
	Message, Hint string
}

// Error is the message.
func (p *Problem) Error() string { return p.Message }

// Client runs a machine's device sessions, one after the other (a device is heavy). Set the fields before
// Serve or Run.
type Client struct {
	Prefix string // where the sessions' routes are: "/api/host/devices", "/api/win/devices"
	Work   string // the source waits in <Work>/devices/<id>.tar.gz
	// Send sends one request with the worker's token and headers, follows no redirect (the token stays with
	// Forge Web) and gives back any status; body is nil when there is none. The client closes the answer's body.
	Send func(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error)
	Make func(offer devicewire.DeviceOffer) Device
	Log  *slog.Logger // nil: slog.Default()
	// Backoff is the first pause after network trouble (0: 1 s), MaxBackoff the longest (0: 60 s).
	Backoff, MaxBackoff time.Duration
	MaxSource           int64 // the largest packed source, in bytes; 0: 2 GiB
}

// Serve asks for sessions until ctx ends and runs each; network trouble only slows it down. nil once ctx
// ended and the last session's device is closed.
func (c *Client) Serve(ctx context.Context) error {
	first, most := c.Backoff, c.MaxBackoff
	if first <= 0 {
		first = defaultBackoff
	}
	if most <= 0 {
		most = defaultMaxBackoff
	}
	backoff := first
	for ctx.Err() == nil {
		offer, err := c.poll(ctx)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			c.log().Warn("asking for device sessions failed", "error", err)
			sleep(ctx, backoff)
			backoff = min(2*backoff, most)
			continue
		}
		backoff = first
		if offer != nil {
			c.Run(ctx, *offer)
		}
	}
	return nil
}

// poll is one ask for a session: a valid offer, or nil.
func (c *Client) poll(ctx context.Context) (*devicewire.DeviceOffer, error) {
	var found devicewire.DevicePoll
	if _, err := c.ask(ctx, c.Prefix+"/poll", nil, &found); err != nil {
		return nil, err
	}
	return found.Session, nil
}

// Run is one session of a valid offer from its start to its end; whatever goes wrong ends it, and the server
// hears why, unless ctx ended (the server sees that the worker is gone). The device is closed and the source
// deleted in any case.
func (c *Client) Run(ctx context.Context, offer devicewire.DeviceOffer) {
	device := c.Make(offer)
	source := filepath.Join(c.Work, "devices", offer.ID+".tar.gz")
	defer func() {
		if err := device.Close(); err != nil {
			c.log().Warn("closing a device failed", "session", offer.ID, "error", err)
		}
		if err := os.Remove(source); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.log().Warn("removing a session's source failed", "session", offer.ID, "error", err)
		}
	}()
	err := c.session(ctx, offer, device, source)
	if err == nil || ctx.Err() != nil {
		return
	}
	var problem *Problem
	if !errors.As(err, &problem) {
		c.log().Error("a device session failed", "session", offer.ID, "error", err)
		problem = &Problem{Message: cutBytes("the device stopped: "+err.Error(), 500)}
	}
	c.reportEnd(ctx, offer.ID, *problem)
}

// session fetches the source, starts the device, sends its first answer and relays the actions.
func (c *Client) session(ctx context.Context, offer devicewire.DeviceOffer, device Device, source string) error {
	if err := c.fetch(ctx, c.Prefix+"/"+offer.ID+"/source", source); err != nil {
		return err
	}
	first, err := start(ctx, offer, device, source)
	if err != nil {
		return err
	}
	if _, err := c.answer(ctx, offer.ID, first); err != nil {
		return err // a session that is over already says so at /next
	}
	return c.relay(ctx, offer, device)
}

// start starts the device within the offer's time; a *Problem when only that ran out.
func start(ctx context.Context, offer devicewire.DeviceOffer, device Device, source string) (devicewire.DeviceAnswer, error) {
	startCtx, cancel := context.WithTimeout(ctx, seconds(offer.StartTimeoutS))
	defer cancel()
	first, err := device.Start(startCtx, source)
	if err != nil && errors.Is(startCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return first, &Problem{Message: "the device did not start in time"}
	}
	return first, err
}

// relay hands the agent's actions to the device one by one, until the session ends or its time is up.
func (c *Client) relay(ctx context.Context, offer devicewire.DeviceOffer, device Device) error {
	deadline := time.Now().Add(seconds(offer.MaxS))
	for ctx.Err() == nil && time.Now().Before(deadline) {
		var next devicewire.DeviceNext
		status, err := c.ask(ctx, c.Prefix+"/"+offer.ID+"/next", nil, &next)
		if status == http.StatusConflict {
			return nil // the server forgot the session (a restart): nothing to answer
		}
		if err != nil {
			return err
		}
		if next.Ended || next.Action != nil && next.Action.Kind == devicewire.Stop {
			return nil
		}
		if next.Action == nil {
			continue
		}
		answer, err := act(ctx, device, *next.Action)
		if err != nil {
			return err
		}
		if ended, err := c.answer(ctx, offer.ID, answer); err != nil || ended {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return &Problem{Message: "the session's time is up"}
}

// act has the device do one action; a problem doing it is an answer too.
func act(ctx context.Context, device Device, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	answer, err := device.Act(ctx, action)
	var problem *Problem
	if errors.As(err, &problem) {
		return failed(action.Seq, *problem), nil
	}
	return answer, err
}

// answer hands an answer to the server; whether the session is over. 409 says it is.
func (c *Client) answer(ctx context.Context, sessionID string, answer devicewire.DeviceAnswer) (bool, error) {
	var said answered
	status, err := c.ask(ctx, c.Prefix+"/"+sessionID+"/answer", answer, &said)
	if status == http.StatusConflict {
		return true, nil
	}
	return said.Ended, err
}

// reportEnd tells the server that the device stopped; trouble doing so is only logged.
func (c *Client) reportEnd(ctx context.Context, sessionID string, problem Problem) {
	status, err := c.ask(ctx, c.Prefix+"/"+sessionID+"/ended", failed(0, problem), nil)
	if err != nil && status != http.StatusConflict {
		c.log().Warn("reporting the end of a device session failed", "session", sessionID, "error", err)
	}
}

// failed is the answer that something did not work, within the server's limits.
func failed(seq int, problem Problem) devicewire.DeviceAnswer {
	return devicewire.DeviceAnswer{Seq: seq, Error: firstRunes(problem.Message, maxText),
		Hint: firstRunes(problem.Hint, maxText), MediaType: devicewire.PNG}
}

func (c *Client) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// sleep waits d, or less when ctx ends first.
func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// seconds is a wire's float seconds as a duration.
func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// firstRunes is the start of s, at most n characters (Python's s[:n]).
func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// cutBytes is the start of s, at most n bytes, never cut in the middle of a character.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
