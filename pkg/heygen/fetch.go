package heygen

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"
)

// ── Why fetching an API-supplied URL needs a guard ──────────────────────────
//
// GenerateVoiceover is handed an `audio_url` by HeyGen and then fetches it.
// That is a request to an address chosen by a response rather than by us,
// made from inside a Lambda that carries an execution role — and in AWS the
// instance metadata service answers on 169.254.169.254 with credentials for
// that role to anything that can reach it. A response pointing there, whether
// through a bug, a compromise or a redirect, would read our IAM credentials
// and hand them back as "audio".
//
// So the fetch refuses to connect to anything that is not a public address.
// The check runs in the dialer's Control hook, which fires AFTER the hostname
// has resolved and BEFORE the connection opens, on the actual IP — so a name
// that resolves to a private address is caught too, and so is one that
// resolves differently on a second lookup. Checking the URL's text instead
// would catch only the literal cases.
var audioClient = &http.Client{
	Timeout: 60 * time.Second,
	Transport: &http.Transport{
		DialContext: (&net.Dialer{
			Timeout: 10 * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return fmt.Errorf("heygen: could not read address %q", address)
				}
				ip := net.ParseIP(host)
				if ip == nil {
					return fmt.Errorf("heygen: could not parse address %q", host)
				}
				if !isPublicIP(ip) {
					return fmt.Errorf("heygen: refusing to fetch audio from non-public address %s", ip)
				}
				return nil
			},
		}).DialContext,
	},
	// A redirect is a second address to check, and the Control hook above
	// checks each one, so redirects are allowed — but not without limit.
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("heygen: too many redirects fetching audio")
		}
		if req.URL.Scheme != "https" {
			return fmt.Errorf("heygen: refusing to follow a redirect to %s", req.URL.Scheme)
		}
		return nil
	},
}

// isPublicIP is a var, not a plain func, for one reason: the guard refuses
// loopback, so a test server on 127.0.0.1 is unreachable and the DOWNLOAD half
// of GenerateVoiceover could not be exercised at all. An untested happy path
// is its own hazard — a guard that wrongly refuses HeyGen's real CDN fails
// just as loudly as one that lets the metadata service through.
//
// Swapped only in this package's tests, and restored by t.Cleanup. Production
// has exactly one implementation.
var isPublicIP = func(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	// 100.64.0.0/10, carrier-grade NAT. AWS uses it for internal service
	// endpoints, and net.IP has no predicate for it.
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return true
}

// fetchAudio downloads generated audio and returns its bytes.
func fetchAudio(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("heygen: unreadable audio_url: %w", err)
	}
	if u.Scheme != "https" {
		return nil, "", fmt.Errorf("heygen: audio_url must be https, got %q", u.Scheme)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := audioClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("heygen: could not fetch audio: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("heygen: fetching audio returned %d", resp.StatusCode)
	}

	// Capped: the length is declared by the same response we are guarding
	// against, so it is not trusted as a size to allocate.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("heygen: could not read audio: %w", err)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("heygen: audio was empty")
	}
	if len(data) > maxAudioBytes {
		return nil, "", fmt.Errorf("heygen: audio exceeded %d bytes", maxAudioBytes)
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "audio/mpeg"
	}
	return data, contentType, nil
}

// FetchSound downloads a catalogue track through the same guard as generated
// speech. Exported because the handler that files a track in a brand's library
// has to fetch it there and then — the catalogue URL is pre-signed and the docs
// say not to cache it.
func FetchSound(ctx context.Context, rawURL string) (*Audio, error) {
	data, contentType, err := fetchAudio(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	return &Audio{Data: data, ContentType: contentType, Ext: extFor(contentType)}, nil
}
