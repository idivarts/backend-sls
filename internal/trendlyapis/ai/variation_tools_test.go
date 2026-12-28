package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// The Firestore write needs a database; every DECISION the tool makes does
// not, which is why planVariationWrites takes a format and a target list rather
// than a *Content. These tests are that layer.

func str(s string) *string { return &s }

// planOne runs one entry against a post and returns its plan, so each test
// below varies exactly one thing.
func planOne(t *testing.T, format string, targets []trendlymodels.Platform, e variationWriteEntry) variationPlan {
	t.Helper()
	plans := planVariationWrites(format, targets, []variationWriteEntry{e})
	if len(plans) != 1 {
		t.Fatalf("planVariationWrites returned %d plans, want 1", len(plans))
	}
	return plans[0]
}

var postToIGandLI = []trendlymodels.Platform{
	trendlymodels.PlatformInstagram,
	trendlymodels.PlatformLinkedIn,
}

// ─── overriddenFields: what gets stamped and what does not ───────────────────

// The whole semantic of a variation. A field the model did not send must not be
// flagged, or that platform stops inheriting a caption the user later edits.
func TestWriteVariationsStampsOnlyTheFieldsItWasGiven(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "instagram",
		Caption:  str("A tailored Instagram caption."),
	})

	if plan.Refusal != "" {
		t.Fatalf("refused a valid entry: %s", plan.Refusal)
	}
	if got := plan.Overridden; len(got) != 1 || got[0] != "caption" {
		t.Errorf("overriddenFields = %v, want exactly [caption]", got)
	}
	if _, ok := plan.Fields["hashtags"]; ok {
		t.Error("hashtags was written, but the entry never gave one — it must keep inheriting")
	}
	if plan.Fields["caption"] != "A tailored Instagram caption." {
		t.Errorf("caption = %v, want the text given", plan.Fields["caption"])
	}
}

// An empty hashtags override is a real decision ("no hashtags on LinkedIn") and
// the only way to express it; an empty caption override is not, and publishes
// nothing.
func TestWriteVariationsTreatsEmptyHashtagsAndEmptyCaptionDifferently(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "linkedin",
		Hashtags: str(""),
	})
	if plan.Refusal != "" {
		t.Fatalf("refused a deliberate empty-hashtags override: %s", plan.Refusal)
	}
	if v, ok := plan.Fields["hashtags"]; !ok || v != "" {
		t.Errorf("hashtags = %v (present=%v), want an empty override to be written", v, ok)
	}
	if got := plan.Overridden; len(got) != 1 || got[0] != "hashtags" {
		t.Errorf("overriddenFields = %v, want [hashtags]", got)
	}

	empty := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "linkedin",
		Caption:  str("   "),
	})
	if _, ok := empty.Fields["caption"]; ok {
		t.Error("an empty caption was written — it would publish an empty caption, not inherit")
	}
	if empty.Refusal == "" {
		t.Error("an entry whose only field was dropped should refuse, not report success")
	}
}

// ─── caption limits ──────────────────────────────────────────────────────────

func TestWriteVariationsRefusesACaptionOverThePlatformLimit(t *testing.T) {
	limit := trendlymodels.CaptionLimitFor(trendlymodels.PlatformInstagram)
	if limit == 0 {
		t.Fatal("instagram has no caption limit in the facts table")
	}
	long := strings.Repeat("a", limit+1)

	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "instagram",
		Caption:  str(long),
		Hashtags: str("#one #two"),
	})

	if _, ok := plan.Fields["caption"]; ok {
		t.Error("an over-limit caption was written; the platform would refuse the publish")
	}
	// The hashtags still land: a model that got four fields right should not
	// lose them to the fifth.
	if plan.Fields["hashtags"] != "#one #two" {
		t.Error("the hashtags were lost along with the over-long caption")
	}
	note := strings.Join(plan.Notes, " ")
	if !strings.Contains(note, "2200") || !strings.Contains(note, "2201") {
		t.Errorf("notes must name the limit AND the actual length so the model can fix it in one turn; got %q", note)
	}
}

// A character limit counted in bytes refuses a valid non-Latin caption — the
// brands most likely to write one are exactly this product's market.
func TestWriteVariationsCountsCaptionCharactersNotBytes(t *testing.T) {
	limit := trendlymodels.CaptionLimitFor(trendlymodels.PlatformInstagram)
	// 3 bytes per character: over the limit in bytes, well under in characters.
	devanagari := strings.Repeat("क", limit-1)

	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "instagram",
		Caption:  str(devanagari),
	})
	if _, ok := plan.Fields["caption"]; !ok {
		t.Errorf("a %d-character Devanagari caption was refused under a %d-character limit: %v",
			limit-1, limit, plan.Notes)
	}
}

// ─── which platforms may be written at all ───────────────────────────────────

func TestWriteVariationsRefusesAnUnknownPlatform(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "tiktok",
		Caption:  str("hi"),
	})
	if plan.Refusal == "" {
		t.Fatal("an unknown platform was accepted — it would become a junk document id")
	}
	if !strings.Contains(plan.Refusal, "tiktok") {
		t.Errorf("the refusal must name the platform the model sent; got %q", plan.Refusal)
	}
	if plan.Platform != "" {
		t.Errorf("Platform = %q, want empty for an unrecognised key", plan.Platform)
	}
}

func TestWriteVariationsRefusesAPlatformThePostDoesNotTarget(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "reddit",
		Caption:  str("hi"),
	})
	if plan.Refusal == "" {
		t.Fatal("a variation was planned for a platform the post is not going to — nobody would ever read it")
	}
	// The refusal lists what the post DOES target, so the model can correct
	// itself without another read.
	if !strings.Contains(plan.Refusal, "instagram") || !strings.Contains(plan.Refusal, "linkedin") {
		t.Errorf("the refusal should name the post's real targets; got %q", plan.Refusal)
	}
}

// A legacy document stores "Instagram" capitalised in `platforms`. Comparing a
// normalised entry against it would refuse a platform the app shows as selected.
func TestWriteVariationsNormalisesLegacyTargetKeys(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost,
		[]trendlymodels.Platform{"Instagram"},
		variationWriteEntry{Platform: "instagram", Caption: str("hi")})
	if plan.Refusal != "" {
		t.Errorf("a legacy capitalised target was not recognised: %s", plan.Refusal)
	}
}

func TestWriteVariationsSaysWhenThePostTargetsNothing(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, nil, variationWriteEntry{
		Platform: "instagram",
		Caption:  str("hi"),
	})
	if plan.Refusal == "" {
		t.Fatal("a post with no platforms accepted a variation")
	}
	if !strings.Contains(plan.Refusal, "no platforms") {
		t.Errorf("the refusal should say the post has no platforms yet, so the model asks; got %q", plan.Refusal)
	}
}

func TestWriteVariationsRefusesAFormatThePlatformCannotTake(t *testing.T) {
	// A story publishes to Instagram and Facebook only (FormatPlatformSupport).
	plan := planOne(t, trendlymodels.ContentFormatStory,
		[]trendlymodels.Platform{trendlymodels.PlatformInstagram, trendlymodels.PlatformLinkedIn},
		variationWriteEntry{Platform: "linkedin", Caption: str("hi")})

	if plan.Refusal == "" {
		t.Fatal("a story variation was planned for LinkedIn, which cannot publish one")
	}
	if !strings.Contains(plan.Refusal, trendlymodels.ContentFormatStory) {
		t.Errorf("the refusal should name the format; got %q", plan.Refusal)
	}
}

func TestWriteVariationsRefusesADuplicatePlatformInOneCall(t *testing.T) {
	plans := planVariationWrites(trendlymodels.ContentFormatPost, postToIGandLI, []variationWriteEntry{
		{Platform: "instagram", Caption: str("first")},
		{Platform: "instagram", Caption: str("second")},
	})
	if len(plans) != 2 {
		t.Fatalf("got %d plans, want 2", len(plans))
	}
	if !plans[0].writable() {
		t.Errorf("the first entry should still be written: %s", plans[0].Refusal)
	}
	if plans[1].Refusal == "" {
		t.Error("the second entry for the same platform would silently overwrite the first")
	}
}

// ─── platformOptions ─────────────────────────────────────────────────────────

func TestWriteVariationsFiltersPlatformOptionsByPlatform(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost, postToIGandLI, variationWriteEntry{
		Platform: "instagram",
		PlatformOptions: map[string]any{
			"instagramLocation": "Mumbai, India",
			"youtubeTitle":      "Not an Instagram field",
		},
	})

	opts, ok := plan.Fields["platformOptions"].(map[string]any)
	if !ok {
		t.Fatalf("platformOptions = %v, want the accepted keys", plan.Fields["platformOptions"])
	}
	if opts["instagramLocation"] != "Mumbai, India" {
		t.Errorf("instagramLocation = %v, want it written", opts["instagramLocation"])
	}
	if _, bad := opts["youtubeTitle"]; bad {
		t.Error("a YouTube key was written onto the Instagram variation, where nothing reads it")
	}
	if !strings.Contains(strings.Join(plan.Notes, " "), "youtubeTitle") {
		t.Errorf("the dropped key must be reported by name; notes = %v", plan.Notes)
	}
	// platformOptions is never a shared-field override — it only ever lives on
	// a variation, so flagging it would be meaningless.
	for _, f := range plan.Overridden {
		if f == "platformOptions" {
			t.Error("platformOptions was added to overriddenFields")
		}
	}
}

// A string written where ContentPlatformOptions declares []string makes DataTo
// fail for the whole document, and the publish then silently uses the generic
// post.
func TestWriteVariationsRejectsAnOptionOfTheWrongKind(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost,
		[]trendlymodels.Platform{trendlymodels.PlatformTwitter},
		variationWriteEntry{
			Platform:        "twitter",
			PlatformOptions: map[string]any{"twitterThread": "one long string, not a list"},
		})
	if _, ok := plan.Fields["platformOptions"]; ok {
		t.Error("a string was accepted for twitterThread, which is a []string")
	}
	if !strings.Contains(strings.Join(plan.Notes, " "), "list of strings") {
		t.Errorf("the note should say what the field expects; got %v", plan.Notes)
	}
}

func TestWriteVariationsHoldsThreadEntriesToThePerPostLimit(t *testing.T) {
	long := strings.Repeat("x", trendlymodels.TwitterPerPostMaxLen+1)
	plan := planOne(t, trendlymodels.ContentFormatPost,
		[]trendlymodels.Platform{trendlymodels.PlatformTwitter},
		variationWriteEntry{
			Platform:        "twitter",
			PlatformOptions: map[string]any{"twitterThread": []any{"fine", long}},
		})
	if _, ok := plan.Fields["platformOptions"]; ok {
		t.Error("a thread entry over 280 characters was accepted; X would refuse that post")
	}
	if !strings.Contains(strings.Join(plan.Notes, " "), "280") {
		t.Errorf("the note should name the per-post limit; got %v", plan.Notes)
	}
}

// The caption cap on X is the BODY cap (it auto-splits into a thread), so a
// 1,000-character caption there must not be refused as "over 280".
func TestWriteVariationsAllowsALongTwitterCaption(t *testing.T) {
	plan := planOne(t, trendlymodels.ContentFormatPost,
		[]trendlymodels.Platform{trendlymodels.PlatformTwitter},
		variationWriteEntry{Platform: "twitter", Caption: str(strings.Repeat("y", 1000))})
	if _, ok := plan.Fields["caption"]; !ok {
		t.Errorf("a 1,000-character X caption was refused: %v %s", plan.Notes, plan.Refusal)
	}
}

// ─── partial success ─────────────────────────────────────────────────────────

// Four of five right must not cost the four. This is the reporting contract the
// tool's result is built from.
func TestWriteVariationsReportsPartialSuccess(t *testing.T) {
	targets := []trendlymodels.Platform{
		trendlymodels.PlatformInstagram, trendlymodels.PlatformFacebook,
		trendlymodels.PlatformLinkedIn, trendlymodels.PlatformTwitter,
	}
	plans := planVariationWrites(trendlymodels.ContentFormatPost, targets, []variationWriteEntry{
		{Platform: "instagram", Caption: str("ig")},
		{Platform: "facebook", Caption: str("fb")},
		{Platform: "linkedin", Caption: str("li")},
		{Platform: "twitter", Caption: str("x")},
		{Platform: "reddit", Caption: str("not targeted")},
	})

	var writable, refused int
	for _, p := range plans {
		if p.writable() {
			writable++
		} else {
			refused++
		}
	}
	if writable != 4 || refused != 1 {
		t.Fatalf("got %d writable / %d refused, want 4/1 — a bad entry must not take the good ones with it",
			writable, refused)
	}
}

func TestWriteVariationsSummaryNamesThePlatforms(t *testing.T) {
	msg := variationWriteSummary(
		[]map[string]any{{"platform": "instagram"}, {"platform": "linkedin"}},
		[]map[string]any{{"platform": "reddit"}},
	)
	for _, want := range []string{"instagram", "linkedin", "reddit"} {
		if !strings.Contains(msg, want) {
			t.Errorf("summary %q should name %s — the model has to repeat these to the user", msg, want)
		}
	}
}

// ─── the lock ────────────────────────────────────────────────────────────────

// A scheduled or published post is read-only in the app; the chat must not be a
// way around it. Same predicate as update_script, deliberately: two locks that
// can disagree is one lock that does not hold.
func TestVariationWritesHonourTheSameLockAsTheEditor(t *testing.T) {
	for _, status := range []string{"scheduled", "publishing", "posted", "partially_failed"} {
		if !scriptLocked(status) {
			t.Errorf("status %q is read-only in the app but the chat would write variations to it", status)
		}
	}
	for _, status := range []string{"draft", "", "ready", "failed"} {
		if scriptLocked(status) {
			t.Errorf("status %q is editable in the app but the chat refuses it", status)
		}
	}
}

// ─── the tool's own description ──────────────────────────────────────────────

// The description advertises the limits it enforces, generated from the table.
// If the two ever drift, the model is told one number and refused by another —
// and it has no way to tell which is real.
func TestWriteVariationsToolAdvertisesTheLimitsItEnforces(t *testing.T) {
	tools := variationServerTools()
	if len(tools) != 1 || tools[0].Function.Name != toolWriteVariations {
		t.Fatalf("variationServerTools returned %d tools, want just %s", len(tools), toolWriteVariations)
	}
	desc := tools[0].Function.Description

	for _, p := range []trendlymodels.Platform{
		trendlymodels.PlatformInstagram, trendlymodels.PlatformYouTube, trendlymodels.PlatformReddit,
	} {
		if !strings.Contains(desc, p) {
			t.Errorf("the description never mentions %s", p)
		}
	}
	if !strings.Contains(desc, "2200") || !strings.Contains(desc, "5000") {
		t.Error("the description should carry the real caption caps so the first attempt is not a guess")
	}
	if !strings.Contains(desc, "youtubeTitle*") {
		t.Error("a required option key should be marked in the description")
	}
	if !strings.Contains(desc, "ONE CALL") {
		t.Error("a model given a per-item tool calls it per item unless told otherwise")
	}
}

// The prompt block and the tool must reach the same surfaces: a prompt telling
// the model to call write_variations on a screen that does not offer it is a
// promise it cannot keep.
func TestVariationInstructionsAndToolShareOneGate(t *testing.T) {
	if !moduleHasScript(moduleContent) {
		t.Fatal("the content module no longer opens the script gate the variation tool hangs off")
	}
	if !strings.Contains(contentInstructions, toolWriteVariations) {
		t.Error("contentInstructions never names write_variations, so the model is not told it exists")
	}
	names := map[string]bool{}
	for _, tool := range toolsForModule(moduleContent) {
		names[tool.Function.Name] = true
	}
	if !names[toolWriteVariations] {
		t.Error("write_variations is not registered for the content module")
	}
}

// TestWriteVariationsToolSerialisesToAValidSchema is the only guard on this
// tool's WIRE shape.
//
// write_variations is reachable in exactly one way — a model turn on the
// content chat — so a malformed schema does not fail here, it 400s every
// content-chat turn at the provider, for every user, with an error about a
// tool nobody was using. The verification pass that would have caught it
// cannot be run: driving a real model turn on the account to test something
// is not ours to do. So the shape is pinned here instead.
func TestWriteVariationsToolSerialisesToAValidSchema(t *testing.T) {
	tools := variationServerTools()
	if len(tools) != 1 {
		t.Fatalf("expected exactly one tool, got %d", len(tools))
	}

	raw, err := json.Marshal(tools[0])
	if err != nil {
		t.Fatalf("the tool does not marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("the tool does not round-trip: %v", err)
	}

	fn, ok := back["function"].(map[string]any)
	if !ok {
		t.Fatalf("no function object in %s", raw)
	}
	if fn["name"] != toolWriteVariations {
		t.Fatalf("name = %v, want %q", fn["name"], toolWriteVariations)
	}
	desc, _ := fn["description"].(string)
	if len(desc) < 200 {
		t.Fatalf("the description is %d chars; the generated limits are missing", len(desc))
	}

	params, ok := fn["parameters"].(map[string]any)
	if !ok {
		t.Fatal("no parameters object")
	}
	if params["type"] != "object" {
		t.Fatalf("parameters.type = %v, want object", params["type"])
	}
	req, _ := params["required"].([]any)
	if len(req) != 1 || req[0] != "variations" {
		t.Fatalf("required = %v, want [variations]", req)
	}

	// The array of entries, and the one field an entry cannot do without.
	props, _ := params["properties"].(map[string]any)
	arr, ok := props["variations"].(map[string]any)
	if !ok || arr["type"] != "array" {
		t.Fatalf("variations is not an array: %v", props["variations"])
	}
	items, ok := arr["items"].(map[string]any)
	if !ok {
		t.Fatal("the array declares no items schema; a provider rejects that")
	}
	ireq, _ := items["required"].([]any)
	if len(ireq) != 1 || ireq[0] != "platform" {
		t.Fatalf("item required = %v, want [platform]", ireq)
	}
	iprops, _ := items["properties"].(map[string]any)
	for _, k := range []string{"platform", "caption", "hashtags", "platformOptions"} {
		field, ok := iprops[k].(map[string]any)
		if !ok {
			t.Fatalf("item property %q is missing", k)
		}
		if field["type"] == nil {
			t.Fatalf("item property %q declares no type", k)
		}
	}
}
