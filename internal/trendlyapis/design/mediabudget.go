package design

// What one design may spend on media.
//
// ── The decision, and why it is this one ──────────────────────────────────
// The plan says "a per-project credit ceiling written from the org balance".
// Taken literally that needs an exchange rate between our AI-token wallet
// and HeyGen credits, and nobody has set one. Inventing a rate here would
// mean inventing what a customer is charged, which is a pricing decision
// with real money attached and not mine to make.
//
// So the ceiling is a FIXED per-design cap, and the wallet is consulted only
// for the question it can actually answer: does this org have standing to
// spend at all?
//
// That is not a compromise on safety. The purpose of a ceiling is to bound
// the blast radius of one bad run — a brief that asks for twelve generated
// shots, a retry loop, a model that declares media it does not need. A fixed
// cap does that exactly as well as a converted one, and it does it without
// pretending to a precision the inputs do not have.
//
// When a rate is agreed, this is the one function to change.

import (
	"os"
	"strconv"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// defaultDesignCreditCeiling is what one design may spend if nothing says
// otherwise.
//
// A catalogue search — the common case — costs nothing, so this only ever
// binds on generation.
//
// ── Sized for a reel, on 3 December 2026 ───────────────────────────────
// It was 20, from when "generated" meant a picture, and that silently
// made the talking-photo feature impossible: every avatar was refused by
// our own ceiling before it ever reached HeyGen. Raised to 250 the same
// day — and that was still too small, which is the part worth writing
// down, because the second number was guessed from the first measurement
// instead of from the thing being bought.
//
// Both measurements, from real runs against the live API:
//
//	 9 words, ~4s  →  77 credits
//	20 words, ~7.5s → 154 credits   (refused at a per-attempt share of 125)
//
// So an avatar costs about 20 credits a second, at $4.83 a minute. The
// right question is not "what does one short clip cost" but "what is the
// most a legitimate film can need", and that is bounded by the film: a
// 60-second reel that is nothing but a talking head is ~1230 credits.
//
// The per-attempt SHARE has to cover that (see MediaCreditCeilingPerAttempt),
// so the base is twice it. 2500 ≈ $10.75 for a design in the worst case,
// and about $0.67 for the 10-second film this was measured on — the
// ceiling only ever binds a runaway, never a film that is the size it
// says it is.
//
// Lower it without a deploy with DESIGN_MEDIA_CREDIT_CEILING; that is
// what the override below is for.
const defaultDesignCreditCeiling = 2500

// MediaCreditCeiling is what to pass the worker for this org's design.
//
// Zero means "no media spending": the worker still resolves from anything
// free, and Hyperframes' own credit-limit refuses every paid call. An org
// out of tokens therefore keeps working — it simply stops buying — which is
// the behaviour the entitlements rule asks for: pre-empt, do not punish.
func MediaCreditCeiling(orgID string) int {
	if orgID == "" || trendlymodels.TokensExhausted(orgID) {
		return 0
	}
	return designCreditCeiling()
}

// MediaCreditCeilingPerAttempt is what to pass the worker for ONE attempt of a
// run that may make several.
//
// ── Why the ceiling is divided and not repeated ───────────────────────────
// The cap above exists to bound the blast radius of one bad run, and the
// comment at the top of this file names "a retry loop" as one of the things it
// is bounding. The authoring job now IS a retry loop: a film the gate refuses
// is written again, and each attempt lands in a fresh revision whose media has
// to be resolved from scratch — the model's document carries no
// data-media-resolved, so nothing is reused.
//
// Handing every attempt the full ceiling would therefore multiply the cap by
// the number of attempts, quietly, for a feature that was supposed to cost
// tokens and not money. Dividing it keeps the guarantee exactly as it was:
// one design, one ceiling, however many times it has to be written.
//
// Integer division floors on purpose. A ceiling smaller than the attempt count
// comes out at zero, which means "resolve from anything free and buy nothing"
// — the same safe degradation an org out of tokens already gets, not a
// failure. In the common case it binds on nothing at all: a catalogue search
// is free, and that is what every design on dev has resolved to so far.
func MediaCreditCeilingPerAttempt(orgID string, attempts int) int {
	return splitCeiling(MediaCreditCeiling(orgID), attempts)
}

// splitCeiling shares one run's ceiling between the attempts it may make.
//
// Separate from the function above so the arithmetic can be tested without
// reading a wallet: the division is the part worth pinning, and a unit test
// that reaches Firestore to check a division is a unit test that fails for
// reasons that have nothing to do with it.
func splitCeiling(ceiling, attempts int) int {
	if ceiling <= 0 {
		return 0
	}
	if attempts < 1 {
		attempts = 1
	}
	return ceiling / attempts
}

// designCreditCeiling reads the cap, so it can be lowered without a deploy
// if a run ever looks expensive.
func designCreditCeiling() int {
	raw := os.Getenv("DESIGN_MEDIA_CREDIT_CEILING")
	if raw == "" {
		return defaultDesignCreditCeiling
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return defaultDesignCreditCeiling
	}
	return n
}
