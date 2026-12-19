package heygen

import (
	"context"
	"net"
	"strings"
	"testing"
)

// ── The guard this file exists for ──────────────────────────────────────────
// GenerateVoiceover fetches a URL chosen by HeyGen's response, from inside a
// Lambda holding an execution role. In AWS, 169.254.169.254 hands that role's
// credentials to anything that asks. If this table ever goes green on a
// private address, a bad or spoofed response can read our IAM credentials and
// return them as "audio".
func TestOnlyPublicAddressesAreFetchable(t *testing.T) {
	blocked := map[string]string{
		"169.254.169.254": "EC2/ECS instance metadata — the credential endpoint",
		"127.0.0.1":       "loopback",
		"::1":             "loopback, v6",
		"10.0.0.5":        "private, class A",
		"172.16.0.5":      "private, class B",
		"192.168.1.5":     "private, class C",
		"fd00::1":         "unique local, v6",
		"fe80::1":         "link-local, v6",
		"0.0.0.0":         "unspecified",
		"100.64.0.1":      "carrier-grade NAT, which AWS uses internally",
		"100.127.255.255": "carrier-grade NAT, top of range",
		"224.0.0.1":       "multicast",
	}
	for addr, why := range blocked {
		ip := net.ParseIP(addr)
		if ip == nil {
			t.Fatalf("test bug: %q is not an IP", addr)
		}
		if isPublicIP(ip) {
			t.Errorf("%s (%s) was treated as public — it must be refused", addr, why)
		}
	}

	allowed := []string{"1.1.1.1", "8.8.8.8", "52.84.1.1", "2606:4700::1111", "99.255.255.255", "101.0.0.1"}
	for _, addr := range allowed {
		ip := net.ParseIP(addr)
		if !isPublicIP(ip) {
			t.Errorf("%s is a public address and must be fetchable", addr)
		}
	}
}

// The scheme check runs before any connection, so a plain-http URL never even
// reaches the dialer.
func TestFetchRefusesNonHTTPS(t *testing.T) {
	for _, u := range []string{
		"http://files.heygen.ai/a.mp3",
		"file:///etc/passwd",
		"gopher://example.com/",
	} {
		if _, _, err := fetchAudio(context.Background(), u); err == nil {
			t.Errorf("%s was accepted; only https may be fetched", u)
		}
	}
}

// A literal private address is refused at dial time, with the reason named.
func TestFetchRefusesMetadataAddress(t *testing.T) {
	_, _, err := fetchAudio(context.Background(), "https://169.254.169.254/latest/meta-data/iam/security-credentials/")
	if err == nil {
		t.Fatal("fetching the instance-metadata address succeeded; it must not")
	}
	if !strings.Contains(err.Error(), "non-public") {
		t.Errorf("error should say why it refused, got %q", err)
	}
}

func TestExtFollowsContentType(t *testing.T) {
	for ct, want := range map[string]string{
		"audio/mpeg":  "mp3",
		"audio/wav":   "wav",
		"audio/x-wav": "wav",
		"audio/ogg":   "ogg",
		"":            "mp3",
		"nonsense":    "mp3",
	} {
		if got := extFor(ct); got != want {
			t.Errorf("extFor(%q) = %q, want %q", ct, got, want)
		}
	}
}
