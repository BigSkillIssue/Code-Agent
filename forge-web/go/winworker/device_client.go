package winworker

import (
	"context"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// devicePrefix is where the device sessions' routes are.
const devicePrefix = "/api/win/devices"

// Device is a device the agent works on: started from the packed commit, then one action at a time.
type Device = devicesession.Device

// DeviceProblem says the device could not do what was asked; Hint says what may help.
type DeviceProblem = devicesession.Problem

// DeviceMaker makes the device of one session on the machine's sandbox.
type DeviceMaker func(sandbox *SandboxRunner, offer devicewire.DeviceOffer) Device

// DeviceClient runs this machine's device sessions, one after the other: the loop both workers share, with
// this worker's routes, token and sandbox.
type DeviceClient struct {
	sessions *devicesession.Client
}

// NewDeviceClient is a device client of server with the worker's token, on the machine's sandbox.
func NewDeviceClient(server, token string, sandbox *SandboxRunner, opts Options) *DeviceClient {
	opts = opts.withDefaults()
	return newDeviceClient(newAPI(server, token, opts), sandbox, opts)
}

// newDeviceClient is a device client that shares the job loop's connection to the server.
func newDeviceClient(api *api, sandbox *SandboxRunner, opts Options) *DeviceClient {
	return &DeviceClient{sessions: &devicesession.Client{
		Prefix:     devicePrefix,
		Work:       sandbox.Work,
		Send:       api.send,
		Make:       func(offer devicewire.DeviceOffer) Device { return opts.MakeDevice(sandbox, offer) },
		Log:        api.log,
		Backoff:    opts.Backoff,
		MaxBackoff: opts.MaxBackoff,
	}}
}

// Serve asks for sessions until ctx ends and runs each; network trouble only slows it down. nil once ctx
// is done.
func (d *DeviceClient) Serve(ctx context.Context) error { return d.sessions.Serve(ctx) }

// Run is one session from its start to its end; whatever goes wrong ends it, and the server hears why
// (unless the worker stops). The device is closed and the source deleted in any case.
func (d *DeviceClient) Run(ctx context.Context, offer devicewire.DeviceOffer) {
	d.sessions.Run(ctx, offer)
}
