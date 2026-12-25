package host

import "strings"

// AppHost is where an app answers under the apps domain: <app>.<domain> in production, else
// <app>.staging.<domain>. It checks nothing, as Python's app_host; the edge checks what it hands to Caddy.
func AppHost(app string, env Environment, appsDomain string) string {
	domain := strings.ToLower(strings.Trim(appsDomain, "."))
	if env == Production {
		return app + "." + domain
	}
	return app + ".staging." + domain
}
