package trendlymodels

// What an export of a design costs, and what the part of one that never
// arrived gives back.
//
// ── Why this is not just DesignV3RenderTokenCost ───────────────────────────
// That function prices a FILM: one composition, encoded end to end, so the
// design's own duration is the whole answer. A design is no longer always a
// film.
//
//	a still    one browser screenshot, no encode at all
//	a carousel up to ten artifacts, only SOME of which are encoded — the
//	           motion slides — in a deliberate order
//
// Priced through the film curve, a photograph costs what a ten-second reel
// costs (DesignV3RenderTokenCost floors an unmeasured design at 10s), which is
// the single largest over-charge in the product: the cheapest thing the
// renderer does, billed as the most expensive. That is what this fixes.
//
// ── The rule, in one line ──────────────────────────────────────────────────
// A render is charged for the FILM IT ENCODES. A screenshot is free; a
// carousel costs the sum of its motion slides; a film is unchanged.
//
// ⚠️ PROVISIONAL, like every other Phase-1 billing number — see render_cost.go
// and organization.go PlanLimitsMap, which stay the single source of truth for
// what a token is worth and what a plan allows. Nothing here introduces a
// per-plan constant.

import "math"

// DesignExportTokenCost prices one export of a design, from the plan the
// renderer is about to be handed.
//
// `billableMs` is the summed duration of the plan's VIDEO items and
// `videoItems` is how many there are. Both come from the plan rather than from
// the design, because the plan is what the renderer will actually do — and it
// is computable before anything is queued, which is the whole reason the charge
// can be a gate at all.
//
// ── Why videoItems and not just billableMs ─────────────────────────────────
// Zero billable milliseconds has two meanings and they must not be priced
// alike:
//
//	no video items at all          a still, or a carousel of nothing but
//	                               photographs. Costs NOTHING: there is no
//	                               encode, and a browser screenshot is the same
//	                               capture the free preview already makes six of.
//	video items of unknown length  a film whose duration was never measured.
//	                               Priced at the film curve's own floor, exactly
//	                               as it is today — a zero charge would let an
//	                               unmeasured project render for free.
//
// Collapsing the two would either give every film away or charge every
// photograph, and both failures are silent.
func DesignExportTokenCost(billableMs, videoItems int) int64 {
	if videoItems <= 0 {
		return 0
	}
	// Deliberately the SAME curve a film is priced on, fed the film this
	// export actually encodes. A carousel of two 4-second motion slides costs
	// what an 8-second film costs, which is what it is.
	return DesignV3RenderTokenCost(billableMs)
}

// DesignRefundShare is the part of a charge that belongs to film which was
// never delivered.
//
// `chargedTokens` is the debt still outstanding, `chargedBillableMs` the film
// that debt still covers, and `unbilledMs` the film inside it that did not
// arrive. Slide 4 of 6 failing means slides 4, 5 and 6 never rendered, so
// their summed motion is the `unbilledMs` and what comes back is their share —
// not the whole carousel, and not nothing.
//
// ⚠️ IT CAN NEVER EXCEED THE CHARGE. Every branch either returns zero, the
// whole charge, or a value explicitly capped at it: a refund larger than the
// payment is money created out of a rounding error, and the wallet has no
// ceiling that would stop it.
//
// Rounded UP, in the user's favour. The arithmetic is apportionment of a
// provisional price, so a fraction of a token is noise either way, and the
// direction that is noise to us is the direction that is a grievance to them.
func DesignRefundShare(chargedTokens int64, chargedBillableMs, unbilledMs int) int64 {
	if chargedTokens <= 0 || unbilledMs <= 0 {
		return 0
	}
	// No denominator means no apportionment is possible: the charge came from
	// the film curve's floor, or from a build that recorded no billable figure
	// at all. Undelivered film then accounts for all of what is left, which is
	// the reading that cannot short-change anyone.
	if chargedBillableMs <= 0 || unbilledMs >= chargedBillableMs {
		return chargedTokens
	}
	share := int64(math.Ceil(
		float64(chargedTokens) * float64(unbilledMs) / float64(chargedBillableMs),
	))
	if share > chargedTokens {
		return chargedTokens
	}
	return share
}

// DesignRefundClaim is what one claim against a design's debt comes to.
//
// Split out as a value so the decision — how much comes back, what the
// document should say afterwards — is a pure function of the document and the
// claim, tested without a Firestore. The transaction in design.go applies it;
// it decides nothing itself.
type DesignRefundClaim struct {
	// Tokens is what the caller must now hand back to the wallet. Zero means
	// there is nothing to do and the document must not be written.
	Tokens int64

	// OwedAfter is what remains charged once this claim is paid. Zero clears
	// the debt entirely.
	OwedAfter int64

	// RefundedMsAfter is how much of the charged film will have been repaid.
	// Monotonic: it only ever grows, which is what makes a repeated claim of
	// the same failure a no-op instead of a second payout.
	RefundedMsAfter int
}

// PlanDesignRefund decides what a claim against this design's debt pays out.
//
// `whole` is a retry's claim: the attempt is being redone from the start, so
// everything still owed for it comes back — the user must not pay twice for
// slides that are about to be rendered again. Otherwise it is a partial
// failure's claim and `unbilledMs` names the film that did not arrive.
//
// ⚠️ A RENDER STILL IN FLIGHT OWES NOTHING. The failed-status guard is not
// bookkeeping: refunding a render that is about to succeed hands back tokens
// for work that is delivered moments later, and nothing afterwards would ever
// re-charge it.
//
// ── Why repeated claims are safe ───────────────────────────────────────────
// A partial claim pays the share of what is LEFT: the debt still owed, over
// the film that debt still covers. Claim the same failure twice and the second
// call finds `unbilledMs` already inside RefundedBillableMs, so it pays
// nothing. Claim a larger failure later — slide 3 turned out to have failed
// too — and it pays only the difference. There is no ordering of claims that
// pays out more than was charged, which is the property that matters: this
// runs in a transaction that two impatient retries reach at once.
func PlanDesignRefund(d *Design, unbilledMs int, whole bool) DesignRefundClaim {
	if d == nil || d.ChargedTokens <= 0 || d.RenderStatus != DesignRenderFailed {
		return DesignRefundClaim{}
	}
	if whole {
		return DesignRefundClaim{Tokens: d.ChargedTokens}
	}

	total := d.ChargedBillableMs
	repaid := d.RefundedBillableMs
	if repaid < 0 {
		repaid = 0
	}
	if total > 0 && unbilledMs > total {
		// A plan that grew since the charge — the document was edited under a
		// render in flight. Clamped rather than trusted, so the ratio stays
		// inside [0,1] and a bigger plan cannot turn a partial failure into a
		// full refund by arithmetic.
		unbilledMs = total
	}
	newly := unbilledMs - repaid
	if newly <= 0 {
		return DesignRefundClaim{}
	}

	remaining := total - repaid
	if total <= 0 {
		// No denominator: see DesignRefundShare. Passed through as-is so the
		// one rule lives in one place.
		remaining = 0
	}
	tokens := DesignRefundShare(d.ChargedTokens, remaining, newly)
	if tokens <= 0 {
		return DesignRefundClaim{}
	}
	return DesignRefundClaim{
		Tokens:          tokens,
		OwedAfter:       d.ChargedTokens - tokens,
		RefundedMsAfter: repaid + newly,
	}
}
