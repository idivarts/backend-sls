package trendlymodels

import (
	"context"
	"errors"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
)

// Transient records for the desktop app's OAuth 2.0 sign-in (RFC 8252: a
// native client, the system browser, a loopback redirect and PKCE).
//
// Three collections, all backend-only and all denied to clients in
// firestore.rules — a client that could read oauthCodes could steal a sign-in
// in flight. Every lookup here is by document id, so none of them needs an
// index in either index file.
//
// They are short-lived by design and deleted on use. Nothing sweeps the ones
// that are never redeemed: an abandoned sign-in leaves a document that is
// already expired, so it can never authenticate anyone. Worth a TTL policy if
// the volume ever justifies it, not worth a scheduled job now.

const (
	oauthRequestsCollection = "oauthRequests"
	oauthCodesCollection    = "oauthCodes"
	oauthDeviceCollection   = "oauthDeviceCodes"
	// Separate from the device codes themselves. Sharing one collection made
	// a pointer reachable through every API that takes a device code — never
	// exploitable, since a pointer carries no approvedUid the real flow
	// reads, but one id space addressable through another's API is not a
	// thing to leave in auth code.
	oauthUserCodeCollection = "oauthUserCodes"
)

// ErrOAuthNotFound is returned instead of the raw Firestore error so callers
// can answer "invalid_grant" without inspecting gRPC codes.
var ErrOAuthNotFound = errors.New("oauth record not found")

// ErrOAuthAlreadyUsed means the record existed and had already been redeemed.
// Distinguished from "not found" because a replayed code is worth logging: it
// is either a bug in a client or someone replaying an intercepted redirect.
var ErrOAuthAlreadyUsed = errors.New("oauth record already used")

// OAuthRequest is an authorization request waiting for the person to finish
// signing in in their browser. Its id travels through the sign-in page, so it
// is a random value and never guessable.
type OAuthRequest struct {
	ClientID string `json:"clientId" firestore:"clientId"`
	// RedirectURI is pinned here at /authorize and compared again at /token.
	// Without that second comparison a code could be redeemed against a
	// different redirect than the one it was issued for.
	RedirectURI string `json:"redirectUri" firestore:"redirectUri"`
	// CodeChallenge is the S256 hash of the verifier the client kept. The
	// verifier never crosses the network until the token call.
	CodeChallenge string `json:"codeChallenge" firestore:"codeChallenge"`
	State         string `json:"state,omitempty" firestore:"state,omitempty"`
	Scope         string `json:"scope,omitempty" firestore:"scope,omitempty"`
	CreatedAt     int64  `json:"createdAt" firestore:"createdAt"`
	ExpiresAt     int64  `json:"expiresAt" firestore:"expiresAt"`
	ConsumedAt    *int64 `json:"consumedAt,omitempty" firestore:"consumedAt,omitempty"`
}

// OAuthCode is an authorization code, issued once the person has signed in and
// redeemable exactly once for a session.
type OAuthCode struct {
	ClientID      string `json:"clientId" firestore:"clientId"`
	UID           string `json:"uid" firestore:"uid"`
	RedirectURI   string `json:"redirectUri" firestore:"redirectUri"`
	CodeChallenge string `json:"codeChallenge" firestore:"codeChallenge"`
	CreatedAt     int64  `json:"createdAt" firestore:"createdAt"`
	ExpiresAt     int64  `json:"expiresAt" firestore:"expiresAt"`
	UsedAt        *int64 `json:"usedAt,omitempty" firestore:"usedAt,omitempty"`
}

// OAuthDeviceCode backs the device flow, for the CLI and anything else with no
// browser of its own. The person types UserCode on another device.
type OAuthDeviceCode struct {
	ClientID  string `json:"clientId" firestore:"clientId"`
	UserCode  string `json:"userCode" firestore:"userCode"`
	CreatedAt int64  `json:"createdAt" firestore:"createdAt"`
	ExpiresAt int64  `json:"expiresAt" firestore:"expiresAt"`
	// Interval is the seconds a client must wait between polls. Raised when a
	// client polls too fast, which is how RFC 8628's slow_down is enforced.
	Interval int64 `json:"interval" firestore:"interval"`
	// LastPolledAt lets the token endpoint answer slow_down rather than let a
	// hot loop hammer Firestore.
	LastPolledAt int64 `json:"lastPolledAt,omitempty" firestore:"lastPolledAt,omitempty"`
	// ApprovedUID is set once the person signs in and approves. Empty means
	// still pending; the client keeps polling.
	ApprovedUID string `json:"approvedUid,omitempty" firestore:"approvedUid,omitempty"`
	DeniedAt    *int64 `json:"deniedAt,omitempty" firestore:"deniedAt,omitempty"`
	UsedAt      *int64 `json:"usedAt,omitempty" firestore:"usedAt,omitempty"`
}

func notFound(err error) bool {
	return status.Code(err) == codes.NotFound
}

// ── requests ──────────────────────────────────────────────────────────────

func InsertOAuthRequest(ctx context.Context, id string, req *OAuthRequest) error {
	_, err := firestoredb.Client.Collection(oauthRequestsCollection).Doc(id).Set(ctx, req)
	return err
}

func GetOAuthRequest(ctx context.Context, id string) (*OAuthRequest, error) {
	snap, err := firestoredb.Client.Collection(oauthRequestsCollection).Doc(id).Get(ctx)
	if err != nil {
		if notFound(err) {
			return nil, ErrOAuthNotFound
		}
		return nil, err
	}
	var req OAuthRequest
	if err := snap.DataTo(&req); err != nil {
		return nil, err
	}
	return &req, nil
}

// ConsumeOAuthRequest marks a request finished, in a transaction, so two
// browser tabs finishing the same sign-in cannot both mint a code.
func ConsumeOAuthRequest(ctx context.Context, id string, now int64) (*OAuthRequest, error) {
	ref := firestoredb.Client.Collection(oauthRequestsCollection).Doc(id)
	var req OAuthRequest
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if notFound(err) {
				return ErrOAuthNotFound
			}
			return err
		}
		if err := snap.DataTo(&req); err != nil {
			return err
		}
		if req.ConsumedAt != nil {
			return ErrOAuthAlreadyUsed
		}
		if req.ExpiresAt <= now {
			return ErrOAuthNotFound
		}
		return tx.Update(ref, []firestore.Update{{Path: "consumedAt", Value: now}})
	})
	if err != nil {
		return nil, err
	}
	return &req, nil
}

// ── codes ─────────────────────────────────────────────────────────────────

func InsertOAuthCode(ctx context.Context, code string, rec *OAuthCode) error {
	_, err := firestoredb.Client.Collection(oauthCodesCollection).Doc(code).Set(ctx, rec)
	return err
}

// RedeemOAuthCode hands back the code's record and marks it used, atomically.
// An authorization code is single-use, and "single" has to survive two token
// requests racing — so the check and the mark are one transaction, not a read
// followed by a write.
func RedeemOAuthCode(ctx context.Context, code string, now int64) (*OAuthCode, error) {
	ref := firestoredb.Client.Collection(oauthCodesCollection).Doc(code)
	var rec OAuthCode
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if notFound(err) {
				return ErrOAuthNotFound
			}
			return err
		}
		if err := snap.DataTo(&rec); err != nil {
			return err
		}
		if rec.UsedAt != nil {
			return ErrOAuthAlreadyUsed
		}
		if rec.ExpiresAt <= now {
			return ErrOAuthNotFound
		}
		return tx.Update(ref, []firestore.Update{{Path: "usedAt", Value: now}})
	})
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func DeleteOAuthCode(ctx context.Context, code string) {
	// Best effort. The record is already marked used, so a failure here leaves
	// a dead document rather than a redeemable one.
	_, _ = firestoredb.Client.Collection(oauthCodesCollection).Doc(code).Delete(ctx)
}

// ── device codes ──────────────────────────────────────────────────────────

func InsertOAuthDeviceCode(ctx context.Context, deviceCode string, rec *OAuthDeviceCode) error {
	_, err := firestoredb.Client.Collection(oauthDeviceCollection).Doc(deviceCode).Set(ctx, rec)
	return err
}

func GetOAuthDeviceCode(ctx context.Context, deviceCode string) (*OAuthDeviceCode, error) {
	snap, err := firestoredb.Client.Collection(oauthDeviceCollection).Doc(deviceCode).Get(ctx)
	if err != nil {
		if notFound(err) {
			return nil, ErrOAuthNotFound
		}
		return nil, err
	}
	var rec OAuthDeviceCode
	if err := snap.DataTo(&rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

// FindOAuthDeviceCodeByUserCode resolves the short code the person types.
//
// The user code is the document id of a pointer document rather than a field,
// again so that no query — and so no index — is needed. The pointer expires
// with the device code it names.
func FindOAuthDeviceCodeByUserCode(ctx context.Context, userCode string) (string, error) {
	snap, err := firestoredb.Client.Collection(oauthUserCodeCollection).Doc(userCode).Get(ctx)
	if err != nil {
		if notFound(err) {
			return "", ErrOAuthNotFound
		}
		return "", err
	}
	deviceCode, _ := snap.Data()["deviceCode"].(string)
	if deviceCode == "" {
		return "", ErrOAuthNotFound
	}
	return deviceCode, nil
}

func InsertOAuthUserCodePointer(ctx context.Context, userCode, deviceCode string, expiresAt int64) error {
	_, err := firestoredb.Client.Collection(oauthUserCodeCollection).Doc(userCode).Set(ctx, map[string]interface{}{
		"deviceCode": deviceCode,
		"expiresAt":  expiresAt,
	})
	return err
}

func ApproveOAuthDeviceCode(ctx context.Context, deviceCode, uid string, now int64) error {
	ref := firestoredb.Client.Collection(oauthDeviceCollection).Doc(deviceCode)
	return firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if notFound(err) {
				return ErrOAuthNotFound
			}
			return err
		}
		var rec OAuthDeviceCode
		if err := snap.DataTo(&rec); err != nil {
			return err
		}
		if rec.ExpiresAt <= now {
			return ErrOAuthNotFound
		}
		if rec.ApprovedUID != "" || rec.UsedAt != nil {
			return ErrOAuthAlreadyUsed
		}
		return tx.Update(ref, []firestore.Update{{Path: "approvedUid", Value: uid}})
	})
}

// RedeemOAuthDeviceCode marks an approved device code used, atomically.
func RedeemOAuthDeviceCode(ctx context.Context, deviceCode string, now int64) (*OAuthDeviceCode, error) {
	ref := firestoredb.Client.Collection(oauthDeviceCollection).Doc(deviceCode)
	var rec OAuthDeviceCode
	err := firestoredb.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, err := tx.Get(ref)
		if err != nil {
			if notFound(err) {
				return ErrOAuthNotFound
			}
			return err
		}
		if err := snap.DataTo(&rec); err != nil {
			return err
		}
		if rec.ExpiresAt <= now {
			return ErrOAuthNotFound
		}
		if rec.UsedAt != nil {
			return ErrOAuthAlreadyUsed
		}
		if rec.ApprovedUID == "" {
			// Still pending. Record the poll so the next one can be told to
			// slow down, and report "not yet" through a sentinel the handler
			// turns into authorization_pending.
			if err := tx.Update(ref, []firestore.Update{{Path: "lastPolledAt", Value: now}}); err != nil {
				return err
			}
			return errDevicePending
		}
		return tx.Update(ref, []firestore.Update{{Path: "usedAt", Value: now}})
	})
	if err != nil {
		return &rec, err
	}
	return &rec, nil
}

// errDevicePending is internal: the handler maps it to RFC 8628's
// authorization_pending rather than an error.
var errDevicePending = errors.New("device authorization pending")

// IsDevicePending reports whether a RedeemOAuthDeviceCode error just means the
// person has not finished signing in yet.
func IsDevicePending(err error) bool { return errors.Is(err, errDevicePending) }

// NowMillis is the clock these records are stamped with, in one place so the
// handlers and the model cannot disagree about units.
func NowMillis() int64 { return time.Now().UnixMilli() }
