package design

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The wire shape has to match what the brand app writes, field for field.
//
// Both editors write the same Firestore document, and this one replaces it
// wholesale. A field this API spells differently would not fail — it would
// save, and silently drop whatever the brand app had stored under the right
// name. So the JSON tags are the contract, and they are checked rather than
// trusted.
func TestDesignSystemJSONMatchesTheStoredDocument(t *testing.T) {
	// A document as the brand app's editor produces one.
	const fromTheWebApp = `{
	  "identity": {"tagline": "t", "personality": ["bold"]},
	  "palette": [{"name": "Navy", "role": "primary", "hex": "#054463"}],
	  "fonts": [{"role": "heading", "family": "Quicksand", "source": "google"}],
	  "logos": [{"variant": "primary", "url": "https://x/y.svg"}],
	  "assets": [{"type": "pattern", "url": "https://x/p.png"}],
	  "logoGuidelines": "keep clear space",
	  "imagery": {"moodKeywords": ["warm"], "styleType": "photo", "avoid": ["clipart"]},
	  "voice": {"adjectives": ["direct"], "tone": {"formality": 30}, "pov": "we",
	            "emojiPolicy": "minimal", "samplePhrases": ["hello"], "guidelines": "g"},
	  "rules": {"preferredTerms": ["creator"], "bannedWords": ["cheap"],
	            "hashtag": {"branded": ["#trendly"], "maxCount": 5}, "dos": ["d"], "donts": ["x"]},
	  "platformOverrides": {"instagram": {"captionLength": "short", "contentPillars": ["p"]}},
	  "updatedAt": 1766000000000
	}`

	var body designSystemBody
	if err := json.Unmarshal([]byte(`{"designSystem":`+fromTheWebApp+`}`), &body); err != nil {
		t.Fatalf("could not read a document the brand app would write: %v", err)
	}
	ds := body.DesignSystem
	if ds == nil {
		t.Fatal("designSystem came back nil")
	}
	if ds.Identity == nil || ds.Identity.Tagline != "t" || len(ds.Identity.Personality) != 1 {
		t.Errorf("identity did not survive: %+v", ds.Identity)
	}
	if len(ds.Palette) != 1 || ds.Palette[0].Hex != "#054463" {
		t.Errorf("palette did not survive: %+v", ds.Palette)
	}
	if len(ds.Fonts) != 1 || ds.Fonts[0].Family != "Quicksand" {
		t.Errorf("fonts did not survive: %+v", ds.Fonts)
	}
	if len(ds.Logos) != 1 || len(ds.Assets) != 1 || ds.LogoGuidelines == "" {
		t.Errorf("logo section did not survive")
	}
	if ds.Imagery == nil || ds.Imagery.StyleType != "photo" || len(ds.Imagery.Avoid) != 1 {
		t.Errorf("imagery did not survive: %+v", ds.Imagery)
	}
	if ds.Voice == nil || ds.Voice.POV != "we" || ds.Voice.Tone == nil ||
		ds.Voice.Tone.Formality == nil || *ds.Voice.Tone.Formality != 30 {
		t.Errorf("voice did not survive: %+v", ds.Voice)
	}
	if ds.Rules == nil || ds.Rules.Hashtag == nil || ds.Rules.Hashtag.MaxCount == nil ||
		*ds.Rules.Hashtag.MaxCount != 5 {
		t.Errorf("rules did not survive: %+v", ds.Rules)
	}
	if ov, found := ds.PlatformOverrides["instagram"]; !found || ov.CaptionLength != "short" {
		t.Errorf("platform overrides did not survive: %+v", ds.PlatformOverrides)
	}

	// And back out again, unchanged where it was set.
	out, err := json.Marshal(ds)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{
		`"tagline":"t"`, `"hex":"#054463"`, `"family":"Quicksand"`,
		`"logoGuidelines":"keep clear space"`, `"styleType":"photo"`,
		`"pov":"we"`, `"formality":30`, `"maxCount":5`, `"captionLength":"short"`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("round trip lost %s\ngot %s", want, out)
		}
	}
}

// A zero tone dial is a position, not an absent one.
//
// The dials are *int for exactly this reason: 0 means "all the way casual",
// and a plain int would make that indistinguishable from never set — so
// omitempty would drop it and the slider would spring back to neutral the
// next time the page opened.
func TestZeroToneDialSurvivesTheRoundTrip(t *testing.T) {
	var body designSystemBody
	if err := json.Unmarshal([]byte(`{"designSystem":{"voice":{"tone":{"formality":0}}}}`), &body); err != nil {
		t.Fatal(err)
	}
	tone := body.DesignSystem.Voice.Tone
	if tone.Formality == nil {
		t.Fatal("a formality of 0 was read as unset")
	}
	if *tone.Formality != 0 {
		t.Fatalf("formality = %d, want 0", *tone.Formality)
	}
	out, _ := json.Marshal(body.DesignSystem)
	if !strings.Contains(string(out), `"formality":0`) {
		t.Errorf("a formality of 0 was dropped on the way out: %s", out)
	}
}

// The routes are registered. A handler nothing reaches is not a feature.
func TestTheDesignSystemRoutesAreRegistered(t *testing.T) {
	src, err := os.ReadFile("init.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`g.GET("/brands/:brandId/system", GetBrandDesignSystem)`,
		`g.PUT("/brands/:brandId/system", PutBrandDesignSystem)`,
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("missing route: %s", want)
		}
	}
}

// The save goes through the transactional model function, not a read
// followed by a separate write.
//
// A read, a comparison and then a Set passes review and works in testing,
// because the window between them is small — and it is exactly the window
// two editors on one document will eventually land in, with no 409 and
// nothing on screen to show that someone's edits were discarded. This is
// checked as source rather than behaviour because reproducing the race
// needs two live Firestore clients.
func TestTheSaveIsTransactional(t *testing.T) {
	src, err := os.ReadFile("design_system.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "SaveDesignSystemIfUnchanged") {
		t.Error("PutBrandDesignSystem no longer uses the transactional save")
	}
	if strings.Contains(string(src), "UpsertDesignSystem") {
		t.Error("PutBrandDesignSystem writes through UpsertDesignSystem, which does not " +
			"check updatedAt — the conflict guard can be stepped over")
	}
}
