package studio_oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"
)

// Trendly's own identity stays Firebase Auth. This endpoint is a front door
// for a native client, not a second identity system: the code it issues is
// redeemed for a Firebase session, so every existing API and
// middlewares.TrendlyMiddleware keep working with no change at all.
//
// The exchange happens here rather than in the desktop app so the app talks to
// one host — ours — and never needs the Firebase web key or its own Firebase
// SDK. It also means a later move off Firebase changes this file and nothing
// the app ships.

// webAPIKey is Firebase's public web key. Public in the sense that it
// identifies the project rather than authorising anything (it is in every
// shipped web bundle), but it is still configuration, so it is read from the
// environment rather than written into the repository — matching how the apps
// keep firebase-config.js out of git.
func webAPIKey() string { return os.Getenv("FIREBASE_WEB_API_KEY") }

// ErrNoWebAPIKey is returned when the deploy has no key configured. Reported
// to the client as a 503 with this text, because a silent failure here looks
// to a user exactly like "sign-in is broken" with nothing in the logs.
var ErrNoWebAPIKey = errors.New("FIREBASE_WEB_API_KEY is not configured on this deploy, so sign-in cannot complete")

// restClient has a timeout because a Lambda that hangs on Google is a Lambda
// that burns its whole budget and then 502s.
var restClient = &http.Client{Timeout: 15 * time.Second}

// FirebaseSession is what a client gets for a redeemed code: an ID token it
// sends as the bearer on every Trendly API call, and a refresh token it keeps.
type FirebaseSession struct {
	IDToken      string
	RefreshToken string
	ExpiresIn    int64
	UID          string
}

type identityError struct {
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// decodeIdentityError pulls Google's own reason out of a failed response.
// Worth the effort: "INVALID_CUSTOM_TOKEN" and "TOKEN_EXPIRED" are the two
// failures that actually happen, and they need different fixes.
func decodeIdentityError(status int, body []byte) error {
	var ie identityError
	if err := json.Unmarshal(body, &ie); err == nil && ie.Error.Message != "" {
		return fmt.Errorf("firebase identity %d: %s", status, ie.Error.Message)
	}
	return fmt.Errorf("firebase identity %d", status)
}

// ExchangeCustomToken turns a custom token minted by the Admin SDK into a real
// session. This is the step that makes the issued session indistinguishable
// from one the web app would have produced.
func ExchangeCustomToken(ctx context.Context, customToken string) (*FirebaseSession, error) {
	key := webAPIKey()
	if key == "" {
		return nil, ErrNoWebAPIKey
	}

	payload, _ := json.Marshal(map[string]interface{}{
		"token":             customToken,
		"returnSecureToken": true,
	})
	endpoint := "https://identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken?key=" + url.QueryEscape(key)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := restClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, decodeIdentityError(res.StatusCode, body)
	}

	var out struct {
		IDToken      string `json:"idToken"`
		RefreshToken string `json:"refreshToken"`
		ExpiresIn    string `json:"expiresIn"`
		LocalID      string `json:"localId"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	expires, _ := strconv.ParseInt(out.ExpiresIn, 10, 64)
	return &FirebaseSession{
		IDToken:      out.IDToken,
		RefreshToken: out.RefreshToken,
		ExpiresIn:    expires,
		UID:          out.LocalID,
	}, nil
}

// RefreshSession trades a refresh token for a fresh ID token.
//
// Firebase rotates the refresh token itself and invalidates the old one when
// the account's tokens are revoked, which is what makes sign-out on one device
// reach the others. So refresh rotation is Firebase's, not ours — there is no
// second rotation scheme here to get subtly wrong.
func RefreshSession(ctx context.Context, refreshToken string) (*FirebaseSession, error) {
	key := webAPIKey()
	if key == "" {
		return nil, ErrNoWebAPIKey
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	endpoint := "https://securetoken.googleapis.com/v1/token?key=" + url.QueryEscape(key)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	res, err := restClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return nil, decodeIdentityError(res.StatusCode, body)
	}

	var out struct {
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    string `json:"expires_in"`
		UserID       string `json:"user_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	expires, _ := strconv.ParseInt(out.ExpiresIn, 10, 64)
	return &FirebaseSession{
		IDToken:      out.IDToken,
		RefreshToken: out.RefreshToken,
		ExpiresIn:    expires,
		UID:          out.UserID,
	}, nil
}
