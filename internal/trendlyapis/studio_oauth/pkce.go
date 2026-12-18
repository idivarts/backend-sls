package studio_oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strings"
)

// PKCE, RFC 7636. The client keeps a random verifier, sends only its SHA-256
// hash when it asks for a code, and proves it holds the verifier when it
// redeems one. An attacker who intercepts the code on the loopback redirect
// still cannot exchange it.

// MinVerifierLength and MaxVerifierLength are RFC 7636 §4.1. The lower bound
// is the part that matters: it is what makes the verifier unguessable.
const (
	MinVerifierLength = 43
	MaxVerifierLength = 128
)

// VerifyChallenge reports whether verifier hashes to challenge under S256.
//
// Only S256. "plain" is in the RFC and is worthless here — it puts the secret
// in the authorization request, which is the thing PKCE exists to avoid.
func VerifyChallenge(challenge, verifier string) bool {
	if len(verifier) < MinVerifierLength || len(verifier) > MaxVerifierLength {
		return false
	}
	if !isUnreservedARC(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	// Constant time: the comparison is against a value an attacker supplies
	// and can vary freely, which is the shape a timing attack needs.
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}

// isUnreservedARC checks the verifier's alphabet, RFC 7636 §4.1. A verifier
// outside it did not come from a conforming client.
func isUnreservedARC(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-', r == '.', r == '_', r == '~':
		default:
			return false
		}
	}
	return true
}

// ValidChallenge rejects a malformed challenge at /authorize rather than at
// /token, so a client with a broken PKCE implementation fails before the
// person has signed in rather than after.
func ValidChallenge(challenge, method string) bool {
	if !strings.EqualFold(method, "S256") {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(challenge)
	return err == nil && len(raw) == sha256.Size
}

// RandomToken returns n bytes of crypto randomness, base64url without padding.
// Used for request ids, authorization codes and device codes — every one of
// which is a bearer value for the moment it lives.
func RandomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// userCodeAlphabet leaves out the characters people confuse when reading a
// code off one screen and typing it on another: 0/O, 1/I/L, and anything that
// needs case to be right.
const userCodeAlphabet = "BCDFGHJKMNPQRSTVWXYZ23456789"

// RandomUserCode returns the short code for the device flow, as XXXX-XXXX.
func RandomUserCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, userCodeAlphabet[int(v)%len(userCodeAlphabet)])
	}
	return string(out), nil
}
