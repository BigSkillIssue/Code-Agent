package main

import (
	"context"
	"log/slog"
	"net"
	"sync"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// network is the worker's side of what connects the host: Forge's WireGuard network, and the edge that serves
// the apps.
type network struct {
	mesh *hostworker.MeshNode
	edge *hostworker.Edge // nil: no --apps-domain, as on a node without apps
	ask  net.Listener     // where Caddy asks before it gets a certificate; nil: no edge
}

// newNetwork checks the options of the mesh and the edge, before anything runs with them.
func newNetwork(e env, o serveOptions, log *slog.Logger) (*network, error) {
	mesh, err := hostworker.NewMeshNode(o.data, o.wgConfig)
	if err != nil {
		return nil, err
	}
	mesh.Run, mesh.Log = e.command, log
	n := &network{mesh: mesh}
	if o.appsDomain == "" {
		return n, nil
	}
	n.edge, err = hostworker.NewEdge(nil, o.appsDomain, o.legalBase) // listen sets the source
	if err != nil {
		return nil, err
	}
	n.edge.Admin, n.edge.Data, n.edge.Certificates, n.edge.Log = e.caddyAdmin, o.data, o.caddyData, log
	return n, nil
}

// listen connects the client and the runner with the mesh and the edge, and opens the port for Caddy's
// questions: a port in use is the user's to solve, before the first job.
func (n *network) listen(e env, o serveOptions, client *hostworker.Client, runner hostworker.Runner, log *slog.Logger) error {
	client.Mesh = n.mesh
	if n.edge == nil {
		return nil
	}
	r, ok := runner.(*hostworker.HostRunner)
	if !ok { // only a test's runner: it has no releases to serve
		log.Warn("this runner has no apps to serve; --apps-domain is not used")
		n.edge = nil
		return nil
	}
	var config net.ListenConfig
	ask, err := config.Listen(e.ctx, "tcp", e.askAddr)
	if err != nil {
		return err
	}
	if at, ok := ask.Addr().(*net.TCPAddr); ok {
		n.edge.AskPort = at.Port
	}
	n.ask = ask
	n.edge.Downloads = hostworker.NewDownloads(client.API, o.downloads)
	n.edge.Downloads.Log = log
	n.edge.Source = &hostworker.LiveReleases{Runner: r, AppsDomain: o.appsDomain, Downloads: n.edge.Downloads, Log: log}
	r.OnChange = n.edge.Changed
	return nil
}

// start runs the edge next to the client. The returned stop ends it and waits, so that nothing is loaded or
// logged after the program's end.
func (n *network) start(ctx context.Context, log *slog.Logger) (stop func()) {
	if n.edge == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var tasks sync.WaitGroup
	tasks.Go(func() {
		if err := n.edge.ServeAsk(ctx, n.ask); err != nil {
			log.Error("Caddy's questions are not answered any more; apps get no new certificates: " + err.Error())
		}
	})
	tasks.Go(func() { n.edge.KeepFresh(ctx) })
	return func() {
		cancel()
		tasks.Wait()
	}
}
