package hostworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The edge's fixed places and its tick.
const (
	AskPort    = 47201                               // where Caddy asks whether a host may get a certificate
	CaddyAdmin = "http://127.0.0.1:2019"             // Caddy's admin API
	CaddyData  = "/var/lib/caddy/.local/share/caddy" // caddy-api's storage (Debian's package)
	EdgeEvery  = 60 * time.Second                    // also brings a restarted Caddy back to the live apps
	hsts       = "max-age=31536000"                  // a year
	badLegal   = "the legal base must be a web address like https://forge.example.com/legal, without a user name"
)

// legalPaths are served from Forge Web for every app, before the app's own routes: an app can neither remove
// nor replace them.
var legalPaths = []string{"/impressum", "/datenschutz", "/melden", "/downloads"}

// What may stand in Caddy's configuration. A "*" matches every host or path, and {...} is a placeholder that
// reads files and the environment, so each value is matched as a whole.
var (
	appSlug   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	edgeRoute = regexp.MustCompile(`^/[A-Za-z0-9/_-]*$`)
	hostNames = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	legalHost = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`) // of a URL's Hostname(): a colon is an IPv6 address's
)

// Upstream is where one route of a live app goes.
type Upstream struct {
	Route, Address string // Address: ip:port on the app's network
}

// LiveApp is an app the edge serves.
type LiveApp struct {
	App         string
	Environment host.Environment
	Host        string
	Upstreams   []Upstream // the longest route first
	Domains     []string   // the customer's own, verified by Forge Web
	Downloads   string     // "" or the folder of the Windows app's files
}

// object is one JSON object of Caddy's configuration.
type object = map[string]any

// legalSite is Forge Web's legal pages as Caddy reaches them.
type legalSite struct {
	dial, host, path string
	tls              bool
}

// CaddyConfig is Caddy's whole JSON configuration for these apps, for POST /load. It checks every value
// itself, whatever the wire types let through, and returns nil and an error of one line instead of a
// configuration with a value that is not what it says it is.
func CaddyConfig(apps []LiveApp, legalBase string, askPort int) ([]byte, error) {
	legal, err := parseLegalBase(legalBase)
	if err != nil {
		return nil, err
	}
	if askPort < 1 || askPort > 65535 {
		return nil, fmt.Errorf("the port for Caddy's questions is %d", askPort)
	}
	routes := make([]object, 0, len(apps)) // [] rather than null when nothing is live
	for _, app := range apps {
		if err := checkLiveApp(app); err != nil {
			return nil, err
		}
		routes = append(routes, appRoute(app, legal))
	}
	return json.Marshal(object{
		"admin": object{"listen": "127.0.0.1:2019"},
		"apps": object{
			"http": object{"servers": object{"apps": object{"listen": []string{":443"}, "routes": routes}}},
			"tls": object{"automation": object{
				"on_demand": object{"permission": object{
					"module": "http", "endpoint": fmt.Sprintf("http://127.0.0.1:%d/ask", askPort)}},
				"policies": []object{{"on_demand": true}},
			}},
		},
	})
}

// parseLegalBase reads --legal-base. Unlike Python it refuses a user name (which ended up in the address) and
// adds the port to an IPv6 address, too. The error never shows the value: it may hold a password.
func parseLegalBase(value string) (legalSite, error) {
	refused := errors.New(badLegal)
	if strings.ContainsFunc(value, unsafeInCaddy) || strings.ContainsFunc(value, unicode.IsSpace) {
		return legalSite{}, refused
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !legalHost.MatchString(u.Hostname()) {
		return legalSite{}, refused
	}
	port := u.Port()
	switch {
	case port == "" && u.Scheme == "https":
		port = "443"
	case port == "":
		port = "80"
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return legalSite{}, refused
	}
	return legalSite{
		dial: net.JoinHostPort(u.Hostname(), port), host: u.Host,
		path: strings.TrimRight(u.EscapedPath(), "/"), tls: u.Scheme == "https",
	}, nil
}

// unsafeInCaddy says whether a character begins or ends a placeholder or is a control character.
func unsafeInCaddy(r rune) bool { return r == '{' || r == '}' || unicode.IsControl(r) }

// checkLiveApp refuses an app with a value Caddy would read as more than it says.
func checkLiveApp(app LiveApp) error {
	if !appSlug.MatchString(app.App) {
		return fmt.Errorf("%q is not an app's name", app.App)
	}
	// Not PlainDomain: the apps domain may be a single label of any kind on a private network.
	if len(app.Host) > 253 || !strings.Contains(app.Host, ".") || !hostNames.MatchString(app.Host) {
		return fmt.Errorf("%s: %q is not a host name", app.App, app.Host)
	}
	for _, domain := range app.Domains {
		if !wire.PlainDomain(domain) {
			return fmt.Errorf("%s: %q is not a domain", app.App, domain)
		}
	}
	for _, up := range app.Upstreams {
		if !edgeRoute.MatchString(up.Route) {
			return fmt.Errorf("%s: %q is not a route", app.App, up.Route)
		}
		if at, err := netip.ParseAddrPort(up.Address); err != nil || at.Addr().Zone() != "" {
			return fmt.Errorf("%s: %q is not an address with a port", app.App, up.Address)
		}
	}
	if strings.ContainsFunc(app.Downloads, unsafeInCaddy) {
		return fmt.Errorf("%s: %q is not a folder Caddy can serve", app.App, app.Downloads)
	}
	return nil
}

// appRoute is one app's hosts: the legal pages from Forge Web first, then the downloads, then its own routes.
func appRoute(app LiveApp, legal legalSite) object {
	routes := append([]object{legalRoute(app.App, legal)}, downloadRoutes(app.Downloads)...)
	for _, up := range app.Upstreams {
		paths := []string{"/*"}
		if up.Route != "/" {
			paths = []string{up.Route, strings.TrimRight(up.Route, "/") + "/*"}
		}
		routes = append(routes, terminal(paths, object{"handler": "reverse_proxy", "upstreams": []object{{"dial": up.Address}}}))
	}
	headers := object{"handler": "headers", "response": object{"set": object{
		"Strict-Transport-Security": []string{hsts}, "X-Content-Type-Options": []string{"nosniff"}}}}
	return object{
		"match":    []object{{"host": append([]string{app.Host}, app.Domains...)}},
		"handle":   []object{headers, {"handler": "subroute", "routes": routes}},
		"terminal": true,
	}
}

// legalRoute sends the legal pages to Forge Web, as <legal path>/<app><path>.
func legalRoute(app string, legal legalSite) object {
	transport := object{"protocol": "http"}
	if legal.tls {
		transport["tls"] = object{}
	}
	return terminal(legalPaths, object{
		"handler":   "reverse_proxy",
		"upstreams": []object{{"dial": legal.dial}},
		"transport": transport,
		"rewrite":   object{"uri": legal.path + "/" + app + "{http.request.uri.path}"},
		"headers":   object{"request": object{"set": object{"Host": []string{legal.host}, "X-Forge-App": []string{app}}}},
	})
}

// downloadRoutes are /downloads/...: the Windows app's files from this host's copy, else nothing at all there.
func downloadRoutes(folder string) []object {
	missing := object{"handler": "static_response", "status_code": 404}
	files := []object{missing}
	if folder != "" {
		files = []object{
			{"handler": "rewrite", "strip_path_prefix": "/downloads/windows"},
			{"handler": "headers", "response": object{"set": object{"Cache-Control": []string{"no-cache"}}}},
			{"handler": "file_server", "root": folder, "hide": []string{Manifest}},
		}
	}
	return []object{terminal([]string{"/downloads/windows/*"}, files...), terminal([]string{"/downloads/*"}, missing)}
}

// terminal is a route for these paths after which Caddy looks at no other.
func terminal(paths []string, handle ...object) object {
	return object{"match": []object{{"path": paths}}, "handle": handle, "terminal": true}
}
