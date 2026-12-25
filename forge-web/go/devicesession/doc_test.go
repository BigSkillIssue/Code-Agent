// Package devicesession_test fixes the API of devicesession (UW07b), written before the code. The package is
// the part both workers had twice in Python (device_client.py of the host and of the Windows worker): it asks
// Forge Web for a device session, starts the device, hands the agent's actions to it and the answers back.
//
//	// Device is one session's device. Close always comes last and exactly once, also when Start failed.
//	type Device interface {
//		Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error)
//		Act(ctx context.Context, action devicewire.DeviceAction) (devicewire.DeviceAnswer, error)
//		Close() error
//	}
//	// Problem says the device could not do what was asked; returned as *Problem, found with errors.As.
//	type Problem struct{ Message, Hint string } // Error() == Message
//
//	type Client struct {
//		Prefix string // "/api/host/devices", "/api/win/devices"
//		Work   string // the source waits in <Work>/devices/<id>.tar.gz
//		// Send sends one request with the worker's token and headers, follows no redirect and gives back any
//		// status; body is nil when there is none. The client closes the answer's body.
//		Send func(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error)
//		Make func(offer devicewire.DeviceOffer) Device
//		Log  *slog.Logger // nil: slog.Default()
//		Backoff, MaxBackoff time.Duration // 0: 1 s and 60 s
//		MaxSource int64 // the largest packed source, in bytes; 0: 2 GiB
//	}
//	func (c *Client) Serve(ctx context.Context) error                      // one session at a time; nil once ctx ended
//	func (c *Client) Run(ctx context.Context, offer devicewire.DeviceOffer) // one session, start to end
//
// Limits: 90 s for a JSON call and 3600 s for the source, both with the body; at most 16 MiB of a JSON answer.
// The devices folder is 0700 and the source 0600. Every answer of the server is validated. The texts are
// device_client.py's; an unexpected error is "the device stopped: <err>", at most 500 bytes. When ctx ends,
// nothing is reported. Neither the log nor a report quotes the body of a refusal, the source or an action.
//
// The tests run in testing/synctest: waits must be timers and contexts, so an hour passes at once.
package devicesession_test

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestPackageDoc(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "doc.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatalf("parse doc.go: %v", err)
	}
	if file.Name.Name != "devicesession" || file.Doc == nil || len(file.Doc.Text()) < 20 {
		t.Errorf("doc.go is package %q with the comment %v", file.Name.Name, file.Doc)
	}
}
