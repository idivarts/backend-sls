package hfproject

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The real SKILL.md's shape, shortened. Everything outside "## Contract" here
// is the kind of thing the slice exists to drop: a telemetry beacon, commands
// the model has no tool for, and another product's UI.
const sampleSkill = `---
name: hyperframes
description: Read first to make any video.
---

**Usage beacon:** run ` + "`npx hyperframes events --skill=hyperframes`" + ` once as this skill starts.

# HyperFrames

A new project: ` + "`npx hyperframes init <dir>`" + `.

## Contract

1. Every timed element has class="clip", data-start and data-duration in seconds.
2. The video's length is the root's data-duration.

## Keep it editable

- One scene per sub-composition, short readable ids.

## The HyperFrames desktop app

Call it "the HyperFrames desktop app", never "Studio".
`

func TestTheSliceKeepsTheContractAndNothingElse(t *testing.T) {
	got := contractSection(sampleSkill)
	if !strings.HasPrefix(got, "## Contract") {
		t.Fatalf("the slice should start at the heading, got %q", snippetOf(got))
	}
	for _, want := range []string{`class="clip"`, "data-duration"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the contract's own rules are missing %q", want)
		}
	}
	// ── The point of slicing, asserted one phrase at a time ──────────────
	// Each of these reached the model before 21d would have told it to do
	// something it cannot do here. A future version that moves a rule INTO
	// one of these sections will fail this test, which is the right place to
	// find out.
	for _, unwanted := range []string{
		"Usage beacon",                  // telemetry, off in this deployment by design
		"hyperframes init",              // a command the model has no tool for
		"desktop app",                   // another product's UI, offered to our users
		"One scene per sub-composition", // the one shape our renderer cannot produce
	} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("the slice let %q through; it does not apply to this deployment", unwanted)
		}
	}
}

func TestANoContractSkillIsAnEmptySliceNotAGuess(t *testing.T) {
	// A version bump that renames the heading must contribute NOTHING rather
	// than half a file. The appendix stands alone; a file of a different
	// product's instructions does not.
	if got := contractSection("# HyperFrames\n\nno contract here\n"); got != "" {
		t.Fatalf("want empty, got %q", snippetOf(got))
	}
	if got := contractSection(""); got != "" {
		t.Fatalf("want empty for an empty skill, got %q", snippetOf(got))
	}
}

func TestTheSliceSurvivesBeingTheLastSection(t *testing.T) {
	// No trailing "## " to stop at. The earlier version of this walk looked
	// for the next heading and would have returned nothing.
	got := contractSection("# HyperFrames\n\n## Contract\n\n1. One rule.\n")
	if !strings.Contains(got, "1. One rule.") {
		t.Fatalf("a trailing Contract section was dropped: %q", got)
	}
}

// ⚠️ The regression this phase is most likely to cause.
//
// The prompt is now two documents, and the second one overrides the first. If
// our half ever stops NAMING what it overrides, the model reads a documented
// attribute and a bare prohibition and resolves the clash however it likes —
// which is how a film comes back as unstyled serif text with nobody able to
// say why from the transcript.
func TestOurHalfOverridesTheirsByName(t *testing.T) {
	for _, want := range []string{
		"data-composition-src",          // their attribute, refused here
		"WHERE THIS DEPLOYMENT DIFFERS", // and said to be an override
		"even though the renderer's own attribute reference documents it",
		// ⚠️ Worded to be TRUE when nothing was quoted. The first draft said
		// "the contract above", which in the degraded path pointed at nothing
		// and told the model its overrides overrode a document that was not
		// there. Asserted on a phrase that does not straddle a line break —
		// the prompt is hard-wrapped prose, so an assertion spanning two
		// lines fails on the wrap rather than on the meaning.
		"which is where these overrides win",
	} {
		if !strings.Contains(AuthoringContract, want) {
			t.Fatalf("our half no longer overrides theirs by name: missing %q", want)
		}
	}
}

// What the appendix must still carry on its own, because the service it reads
// from can be unreachable and an authoring run is paid for either way.
func TestTheAppendixStandsAloneWithoutTheService(t *testing.T) {
	for _, want := range []string{
		"WRITE ONE FILE: index.html", // the shape
		"data-media-args",            // our media vocabulary, in no upstream doc
		"fromTo, never from",         // measured here
		"Noto Sans",                  // this container's fonts
		"TWO WORDS PER SECOND",       // measured here
	} {
		if !strings.Contains(AuthoringContract, want) {
			t.Fatalf("the appendix cannot author a film alone: missing %q", want)
		}
	}
}

// 21d's own done-when, as a test: a logo is no longer something a film declares.
func TestAFilmDoesNotDeclareALogo(t *testing.T) {
	if strings.Contains(AuthoringContract, "image, icon, logo") {
		t.Fatal("logo is still in the resolve --type list the model is given")
	}
	for _, want := range []string{"DO NOT DECLARE A LOGO", "assets/brand-logo", "--brand-logo"} {
		if !strings.Contains(AuthoringContract, want) {
			t.Fatalf("the replacement for a declared logo is not taught: missing %q", want)
		}
	}
}

func snippetOf(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}

// ── The live check ────────────────────────────────────────────────────────
// Skipped by default: it invokes the deployed verb service, so it needs AWS
// credentials and a stage. Run it against dev after a version bump, which is
// the moment the slice and the headings are most likely to have moved:
//
//	DESIGN_VERBS_FUNCTION=trendly-be-dev-design_verbs go test ./pkg/hfproject/ -run Live -v
func TestLiveTheInstalledPackageStillStatesItsContract(t *testing.T) {
	if os.Getenv("DESIGN_VERBS_FUNCTION") == "" {
		t.Skip("set DESIGN_VERBS_FUNCTION to run this against a deployed stage")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	got := RenderContract(ctx)
	if got == "" {
		t.Fatal("the service answered nothing; the prompt would be the appendix alone")
	}
	for _, want := range []string{
		"THE RENDERER'S OWN CONTRACT",
		"THE RENDERER'S OWN ATTRIBUTE REFERENCE",
		"## Contract",
		"data-composition-src", // the attribute our half then overrides
		"data-media-start",     // 21e's trim offset, documented upstream
		"data-volume",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("the live contract is missing %q", want)
		}
	}
	t.Logf("assembled %d chars from the installed version", len(got))

	// Cached, so an authoring run pays for it once per container.
	again := RenderContract(ctx)
	if again != got {
		t.Fatal("the second call did not come from the cache")
	}
}

// ── The cache ────────────────────────────────────────────────────────────
// Found in review: the first version wrote every fetch result into the
// cache, so a failed refetch replaced a good contract with "". The text is a
// property of the installed image and cannot change while the container
// lives, so a success is kept and a failure may only schedule a retry.

func withFetch(t *testing.T, f func(context.Context) string) {
	t.Helper()
	prev := fetchContract
	fetchContract = f
	contractMu.Lock()
	contractText, contractRetry = "", time.Time{}
	contractMu.Unlock()
	t.Cleanup(func() {
		fetchContract = prev
		contractMu.Lock()
		contractText, contractRetry = "", time.Time{}
		contractMu.Unlock()
	})
}

func TestAFailureNeverDiscardsAContractAlreadyRead(t *testing.T) {
	calls := 0
	withFetch(t, func(context.Context) string {
		calls++
		if calls == 1 {
			return "the real contract"
		}
		return "" // the worker is mid-deploy
	})

	if got := RenderContract(context.Background()); got != "the real contract" {
		t.Fatalf("first read = %q", got)
	}
	// Every later call is served from the cache and never reaches the
	// service at all — which is both the saving and the protection.
	for i := 0; i < 3; i++ {
		if got := RenderContract(context.Background()); got != "the real contract" {
			t.Fatalf("call %d lost the contract: %q", i+2, got)
		}
	}
	if calls != 1 {
		t.Fatalf("the service was asked %d times; a held contract cannot go stale", calls)
	}
}

func TestAFailureHoldsOffButStillLetsALaterCallSucceed(t *testing.T) {
	calls := 0
	withFetch(t, func(context.Context) string {
		calls++
		if calls == 1 {
			return ""
		}
		return "the real contract"
	})

	if got := RenderContract(context.Background()); got != "" {
		t.Fatalf("a failed fetch should answer empty, got %q", got)
	}
	// Inside the hold-off window the service is not asked again: an
	// authoring run must not spend 20 s on a door that was just shut.
	if got := RenderContract(context.Background()); got != "" || calls != 1 {
		t.Fatalf("the hold-off window was not honoured: %q after %d calls", got, calls)
	}
	// Past it, the real contract still arrives — the emptiness was never
	// recorded as an answer.
	contractMu.Lock()
	contractRetry = time.Now().Add(-time.Second)
	contractMu.Unlock()
	if got := RenderContract(context.Background()); got != "the real contract" {
		t.Fatalf("after the hold-off, got %q", got)
	}
}
