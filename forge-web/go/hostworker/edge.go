package hostworker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	caddyWait = 30 * time.Second // Caddy's answer to a new configuration
	askWait   = 5 * time.Second  // one TLS question, from its first byte to its answer
)

// LiveSource says which apps are live on this host. An error is not an empty list: the edge then keeps what
// Caddy serves.
type LiveSource interface {
	LiveApps(ctx context.Context) ([]LiveApp, error)
}

// Edge keeps Caddy's configuration in step with the live apps and answers its TLS questions. Make it with
// NewEdge and set the fields before its first use.
type Edge struct {
	Source       LiveSource
	AppsDomain   string
	LegalBase    string
	Admin        string                                     // Caddy's admin API
	AskPort      int                                        // what the configuration names for Caddy's questions
	Data         string                                     // the worker's data folder: apps/ and edge-domains.json
	Certificates string                                     // Caddy's storage; "": no certificates are removed
	Downloads    *Downloads                                 // the Windows apps' files; nil: none
	HTTP         *http.Client                               // nil: its own: 30 s, no proxy
	Every        time.Duration                              // between two refreshes
	Sleep        func(ctx context.Context, d time.Duration) // nil: a timer
	Log          *slog.Logger                               // nil: slog.Default()

	turn  chan struct{} // held by the one refresh that runs
	mu    sync.Mutex
	hosts map[string]bool // the hosts of the last configuration Caddy took
}

// NewEdge is an edge with Python's defaults; an error for a legal base CaddyConfig refuses or an apps domain
// that is not one.
func NewEdge(source LiveSource, appsDomain, legalBase string) (*Edge, error) {
	if domain := plainAppsDomain(appsDomain); len(domain) > 253 || !hostNames.MatchString(domain) {
		return nil, fmt.Errorf("%q is not a domain apps can be under", appsDomain)
	}
	if _, err := parseLegalBase(legalBase); err != nil {
		return nil, err
	}
	return &Edge{Source: source, AppsDomain: appsDomain, LegalBase: legalBase, Admin: CaddyAdmin, AskPort: AskPort,
		Every: EdgeEvery, turn: make(chan struct{}, 1)}, nil
}

// plainAppsDomain is the apps domain as AppHost writes it.
func plainAppsDomain(domain string) string { return strings.ToLower(strings.Trim(domain, ".")) }

// Refresh loads the current apps into Caddy, their downloads fetched first, and returns them. One refresh runs
// at a time, or an older list could be loaded after a newer one. An error leaves Caddy, the hosts that may get
// a certificate and the certificates as they are.
func (e *Edge) Refresh(ctx context.Context) ([]LiveApp, error) {
	done, err := acquire(ctx, e.turn)
	if err != nil {
		return nil, err
	}
	defer done()
	if e.Downloads != nil {
		if err := e.Downloads.Sync(ctx); err != nil && ctx.Err() == nil {
			e.log().Warn("the downloads could not be brought up to date: " + err.Error())
		}
	}
	found, err := e.Source.LiveApps(ctx)
	if err != nil {
		return nil, fmt.Errorf("the live apps could not be listed, Caddy keeps what it serves: %w", err)
	}
	apps := e.servable(found)
	config, err := CaddyConfig(apps, e.LegalBase, e.AskPort)
	if err != nil {
		return nil, fmt.Errorf("Caddy's configuration could not be made: %w", err)
	}
	if err := e.load(ctx, config); err != nil {
		return nil, fmt.Errorf("the edge could not reach Caddy: %w", err)
	}
	e.serves(apps)
	e.forgetCertificates()
	return apps, nil
}

// servable are the apps CaddyConfig takes: one with a bad value is left out, or it would take every other app
// off the web.
func (e *Edge) servable(found []LiveApp) []LiveApp {
	apps := make([]LiveApp, 0, len(found))
	for _, app := range found {
		if err := checkLiveApp(app); err != nil {
			e.log().Warn("the edge does not serve an app: " + err.Error())
			continue
		}
		apps = append(apps, app)
	}
	return apps
}

// load hands Caddy a configuration (which skips one that changes nothing). Any answer but a success is an
// error with its status and the beginning of what Caddy said.
func (e *Edge) load(ctx context.Context, config []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.Admin, "/")+"/load", bytes.NewReader(config))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := adminClient(e.HTTP, caddyWait).Do(req)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, maxDetail))
	return fmt.Errorf("it answered %s: %s", resp.Status, cutRunes(strings.ToValidUTF8(string(said), "�"), 500))
}

// adminClient is given, or a client for Caddy's admin API on this machine: no proxy, and no connection kept
// for one request a minute. Neither follows redirects: the admin API sends none.
func adminClient(given *http.Client, timeout time.Duration) *http.Client {
	client := http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}}
	if given != nil {
		client = *given
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

// serves remembers the hosts Caddy has now.
func (e *Edge) serves(apps []LiveApp) {
	hosts := map[string]bool{}
	for _, app := range apps {
		hosts[app.Host] = true
		for _, domain := range app.Domains {
			hosts[domain] = true
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.hosts = hosts
}

// Changed refreshes after a job that changed what runs. Trouble is logged, not a failed job: the next tick
// tries again.
func (e *Edge) Changed(ctx context.Context) {
	if _, err := e.Refresh(ctx); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		e.log().Warn(err.Error())
	}
}

// KeepFresh refreshes at once and every Every until ctx ends; no error ends it.
func (e *Edge) KeepFresh(ctx context.Context) {
	for ctx.Err() == nil {
		e.Changed(ctx)
		if e.Sleep != nil {
			e.Sleep(ctx, e.Every)
		} else {
			wait(ctx, e.Every)
		}
	}
}

// Allowed says whether Caddy may get a certificate for this host: only for one it serves for a live app.
func (e *Edge) Allowed(domain string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.hosts[strings.ToLower(strings.Trim(domain, "."))]
}

// AskHandler answers `GET /ask?domain=...`: 200 for a live app's host, 404 for everything else.
func (e *Edge) AskHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "0")
		w.Header().Set("Connection", "close")
		if r.Method == http.MethodGet && r.URL.Path == "/ask" && e.Allowed(r.URL.Query().Get("domain")) {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
}

// ServeAsk answers Caddy's TLS questions on l until ctx ends (nil); it closes l.
func (e *Edge) ServeAsk(ctx context.Context, l net.Listener) error {
	server := &http.Server{
		Handler:                      e.AskHandler(),
		ReadTimeout:                  askWait,
		WriteTimeout:                 askWait,
		MaxHeaderBytes:               8 << 10, // a question is one short line
		ErrorLog:                     slog.NewLogLogger(e.log().Handler(), slog.LevelDebug),
		DisableGeneralOptionsHandler: true, // `OPTIONS *` gets the 404, too
	}
	// Close, not Shutdown: a client that connected and says nothing must not hold the stop.
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	err := server.Serve(l)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (e *Edge) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}
