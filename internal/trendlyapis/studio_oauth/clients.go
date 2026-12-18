package studio_oauth

import (
	"net"
	"net/url"
	"strings"
)

// The desktop app is a public client: it ships to users' machines, so it can
// hold no secret and everything here must be safe with the client id known.
// PKCE is what replaces the secret (RFC 7636), and the redirect check below is
// what stops another local program claiming the code.
const ClientIDStudio = "trendly-studio"

// knownClients is a registry rather than a single constant so the CLI and any
// later first-party client get an entry instead of a special case.
var knownClients = map[string]struct{}{
	ClientIDStudio: {},
}

func IsKnownClient(clientID string) bool {
	_, ok := knownClients[clientID]
	return ok
}

// IsLoopbackRedirect reports whether a redirect URI is one a native app may
// use: plain http, to a loopback *address*, on any port.
//
// Any port, because RFC 8252 §7.3 requires it — the app asks the OS for a free
// port at sign-in time and cannot register it in advance.
//
// A loopback address and not "localhost": localhost resolves through the
// machine's name lookup, which a hosts file, a DNS search domain or a captive
// network can point somewhere else, and the authorization code would be
// delivered there. The literal address cannot be redirected. RFC 8252 §8.3
// recommends exactly this, and the desktop app listens on 127.0.0.1 anyway.
func IsLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	// No credentials, no fragment: both would be carried into the redirect.
	if u.User != nil || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	return true
}

// SameRedirect compares the redirect given at /token with the one pinned at
// /authorize. Exact string match: a code issued for one redirect must not be
// redeemable against another, and "equivalent URL" rules are where that kind
// of check goes wrong.
func SameRedirect(pinned, presented string) bool {
	return pinned != "" && pinned == presented
}

// AppendQuery adds the code and state to a redirect URI, keeping whatever
// query the client already put there.
func AppendQuery(raw string, params map[string]string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// SanitizeProviderHint keeps the provider parameter to the three the sign-in
// page knows. It is reflected into the page, so it is whitelisted rather than
// escaped — an unknown value simply shows the picker.
func SanitizeProviderHint(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "google":
		return "google"
	case "apple":
		return "apple"
	case "email":
		return "email"
	default:
		return ""
	}
}
