package trendlymodels

import "testing"

/*
Every rule in design_export_cost.go is a number nobody sees. A still priced as
a film over-charges by the whole of a ten-second reel and the user is told
nothing; a refund share that rounds the wrong way, or that can be claimed
twice, moves money with no error anywhere. So the arithmetic is pure and these
are its tests.
*/

// The settled decision, and the one that fixes the over-charge: a photograph
// is a browser screenshot with no encode, so it costs nothing.
func TestAnExportWithNothingToEncodeCostsNothing(t *testing.T) {
	if got := DesignExportTokenCost(0, 0); got != 0 {
		t.Fatalf("a still costs %d tokens, want 0 — it is a screenshot", got)
	}
	// A carousel of nothing but photographs is the same arithmetic. Ten
	// screenshots are still ten screenshots.
	if got := DesignExportTokenCost(0, 0); got != 0 {
		t.Fatalf("an all-stills carousel costs %d tokens, want 0", got)
	}
}

// The other half of why videoItems is a separate argument: zero billable
// milliseconds with a film in the plan is a film nobody could measure, and
// pricing THAT at zero would let an unmeasured project render for free.
func TestAnUnmeasuredFilmStillPaysTheFloor(t *testing.T) {
	got := DesignExportTokenCost(0, 1)
	if got <= 0 {
		t.Fatalf("an unmeasured film costs %d tokens, want the film curve's floor", got)
	}
	if want := DesignV3RenderTokenCost(0); got != want {
		t.Fatalf("an unmeasured film costs %d, want %d — the same floor the film path has always used", got, want)
	}
}

// A film must be priced exactly as it is today. The plan gives a film one
// video item spanning the whole timeline, so this is the regression test for
// "nothing observable changed for the path every design in the product takes".
func TestAFilmIsPricedExactlyAsBefore(t *testing.T) {
	for _, ms := range []int{1_000, 10_000, 15_000, 30_000, 60_000} {
		got := DesignExportTokenCost(ms, 1)
		want := DesignV3RenderTokenCost(ms)
		if got != want {
			t.Fatalf("a %dms film costs %d, want %d", ms, got, want)
		}
	}
}

// The worked example in the handoff: a 5-slide carousel, 3 photographs and 2
// motion slides of 4s and 5s, costs what a 9-second film costs — because 9
// seconds is exactly the film it encodes.
func TestAMixedCarouselCostsItsMotionAndNothingElse(t *testing.T) {
	carousel := DesignExportTokenCost(9_000, 2)
	film := DesignV3RenderTokenCost(9_000)
	if carousel != film {
		t.Fatalf("a 3-still + 2-motion carousel costs %d, want %d — the sum of its motion slides",
			carousel, film)
	}
	// And decisively less than the whole timeline it sits on: those five
	// slides span ~20s, which is what it used to be charged.
	if whole := DesignV3RenderTokenCost(20_000); carousel >= whole {
		t.Fatalf("the carousel costs %d and the whole timeline %d; the point of A7 is that it is less",
			carousel, whole)
	}
}

// ── The refund share ───────────────────────────────────────────────────────

func TestRefundShareNeverExceedsTheCharge(t *testing.T) {
	cases := []struct {
		name       string
		charged    int64
		total      int
		unbilled   int
		wantAtMost int64
	}{
		{"everything failed", 1858, 9_000, 9_000, 1858},
		{"more failed than was charged for", 1858, 9_000, 90_000, 1858},
		{"no denominator at all", 1858, 0, 5_000, 1858},
		{"a single millisecond", 1858, 9_000, 1, 1858},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DesignRefundShare(tc.charged, tc.total, tc.unbilled)
			if got > tc.wantAtMost {
				t.Fatalf("refund %d exceeds the %d charged — a refund larger than the payment is money invented",
					got, tc.charged)
			}
			if got < 0 {
				t.Fatalf("refund %d is negative", got)
			}
		})
	}
}

func TestRefundShareIsNothingWhenNothingIsMissing(t *testing.T) {
	if got := DesignRefundShare(1858, 9_000, 0); got != 0 {
		t.Fatalf("a complete export refunds %d, want 0", got)
	}
	if got := DesignRefundShare(0, 9_000, 5_000); got != 0 {
		t.Fatalf("an uncharged export refunds %d, want 0", got)
	}
}

// Slide 4 of 6 failing refunds 4-6 and keeps the charge for 1-3 — the brief's
// own sentence, as arithmetic.
func TestRefundShareIsProportionalAndRoundsToTheUser(t *testing.T) {
	// 9,000ms charged at 1,858 tokens; a 5,000ms motion slide did not render.
	got := DesignRefundShare(1858, 9_000, 5_000)
	// 1858 * 5/9 = 1032.22, rounded up.
	if got != 1033 {
		t.Fatalf("refund = %d, want 1033 (1858 x 5000/9000, rounded in the user's favour)", got)
	}
	// 1032 is the truncation. Rounding is UP on purpose: the direction that is
	// noise to us is the direction that is a grievance to them.
	if truncated := int64(1858 * 5_000 / 9_000); got != truncated+1 {
		t.Fatalf("refund %d is not one above the %d truncation; it rounded away from the user", got, truncated)
	}
}

// ── The claim, including the double-claim ──────────────────────────────────

func failedDesign(charged int64, total, repaid int) *Design {
	return &Design{
		RenderStatus:       DesignRenderFailed,
		ChargedTokens:      charged,
		ChargedBillableMs:  total,
		RefundedBillableMs: repaid,
	}
}

// The guard that is not bookkeeping: refunding a render that is about to
// succeed hands back tokens for work delivered moments later, and nothing
// afterwards ever re-charges it.
func TestARenderStillInFlightOwesNothing(t *testing.T) {
	for _, status := range []string{DesignRenderQueued, DesignRenderRendering, DesignRenderDone, ""} {
		d := failedDesign(1858, 9_000, 0)
		d.RenderStatus = status
		if claim := PlanDesignRefund(d, 5_000, false); claim.Tokens != 0 {
			t.Fatalf("a %q render refunds %d, want 0", status, claim.Tokens)
		}
		if claim := PlanDesignRefund(d, 0, true); claim.Tokens != 0 {
			t.Fatalf("a %q render refunds %d on a whole claim, want 0", status, claim.Tokens)
		}
	}
}

func TestAWholeClaimTakesEverythingStillOwed(t *testing.T) {
	claim := PlanDesignRefund(failedDesign(1858, 9_000, 0), 0, true)
	if claim.Tokens != 1858 {
		t.Fatalf("a retry's claim takes %d, want the whole 1858 — it is about to render every slide again", claim.Tokens)
	}
	if claim.OwedAfter != 0 {
		t.Fatalf("owed after a whole claim = %d, want 0", claim.OwedAfter)
	}
}

// THE CASE THE REFUND PATH EXISTS FOR, and the case that must not pay twice.
func TestClaimingTheSamePartialFailureTwicePaysOnce(t *testing.T) {
	d := failedDesign(1858, 9_000, 0)

	first := PlanDesignRefund(d, 5_000, false)
	if first.Tokens != 1033 {
		t.Fatalf("first claim = %d, want 1033", first.Tokens)
	}
	// Apply it, as the transaction would.
	d.ChargedTokens = first.OwedAfter
	d.RefundedBillableMs = first.RefundedMsAfter

	second := PlanDesignRefund(d, 5_000, false)
	if second.Tokens != 0 {
		t.Fatalf("the same failure claimed again pays %d, want 0 — a desktop that loses the response reports it again",
			second.Tokens)
	}
	if d.ChargedTokens != 825 {
		t.Fatalf("owed after the refund = %d, want 825 — the 4,000ms slide that DID render", d.ChargedTokens)
	}
	// And the two together never exceed what was charged.
	if first.Tokens+second.Tokens > 1858 {
		t.Fatalf("two claims paid %d against a charge of 1858", first.Tokens+second.Tokens)
	}
}

// Slide 3 turned out to have failed too. The later, larger report pays only
// the difference rather than starting the apportionment again.
func TestALargerFailureReportedLaterPaysOnlyTheDifference(t *testing.T) {
	d := failedDesign(1858, 9_000, 0)

	first := PlanDesignRefund(d, 4_000, false)
	d.ChargedTokens = first.OwedAfter
	d.RefundedBillableMs = first.RefundedMsAfter

	second := PlanDesignRefund(d, 9_000, false)
	d.ChargedTokens = second.OwedAfter
	d.RefundedBillableMs = second.RefundedMsAfter

	if total := first.Tokens + second.Tokens; total != 1858 {
		t.Fatalf("the two claims paid %d in all, want exactly the 1858 charged", total)
	}
	if d.ChargedTokens != 0 {
		t.Fatalf("owed after everything failed = %d, want 0", d.ChargedTokens)
	}
	// A third claim finds nothing.
	if third := PlanDesignRefund(d, 9_000, false); third.Tokens != 0 {
		t.Fatalf("a third claim pays %d, want 0", third.Tokens)
	}
}

// A smaller report arriving after a bigger one must not re-open a settled
// claim — RefundedBillableMs only ever grows.
func TestASmallerFailureReportedLaterPaysNothing(t *testing.T) {
	d := failedDesign(1858, 9_000, 0)
	big := PlanDesignRefund(d, 9_000, false)
	d.ChargedTokens = big.OwedAfter
	d.RefundedBillableMs = big.RefundedMsAfter

	if small := PlanDesignRefund(d, 1_000, false); small.Tokens != 0 {
		t.Fatalf("a smaller failure after a bigger one pays %d, want 0", small.Tokens)
	}
}

// A design charged before ChargedBillableMs existed, or one priced at the film
// curve's floor, has no denominator. Undelivered film then accounts for all of
// what is left: the reading that cannot short-change the user.
func TestNoDenominatorRefundsWhatIsLeft(t *testing.T) {
	claim := PlanDesignRefund(failedDesign(2600, 0, 0), 5_000, false)
	if claim.Tokens != 2600 {
		t.Fatalf("a charge with no recorded denominator refunds %d, want all 2600", claim.Tokens)
	}
}

// A still that failed refunds nothing because it was charged nothing. The same
// decision read from the other end — and it must not cost a document write.
func TestAFailureWithNoFilmInItRefundsNothing(t *testing.T) {
	if claim := PlanDesignRefund(failedDesign(0, 0, 0), 0, false); claim.Tokens != 0 {
		t.Fatalf("a failed still refunds %d, want 0", claim.Tokens)
	}
}

// A plan that grew under a render in flight must not turn a partial failure
// into a full refund by arithmetic.
func TestAnOverlongFailureIsClampedToWhatWasCharged(t *testing.T) {
	d := failedDesign(1858, 9_000, 4_000)
	claim := PlanDesignRefund(d, 90_000, false)
	if claim.Tokens > d.ChargedTokens {
		t.Fatalf("refund %d exceeds the %d still owed", claim.Tokens, d.ChargedTokens)
	}
	if claim.RefundedMsAfter > 9_000 {
		t.Fatalf("repaid film = %dms, want it clamped to the 9,000 charged for", claim.RefundedMsAfter)
	}
}
