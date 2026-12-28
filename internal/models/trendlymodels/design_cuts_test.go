package trendlymodels

import "testing"

/*
Every rule in design_cuts.go fails SILENTLY when it is wrong. The write
succeeds, the document looks plausible, and the only symptom is a chip that
says the wrong thing about a film — "pending" over a rendered one, "rendered"
over one whose document moved on two revisions ago. So the list arithmetic and
the state derivation are pure functions and these are their tests.
*/

func cut(key string) DesignCut {
	return DesignCut{Key: key, Src: CutSrcForKey(key), Platforms: []Platform{key}}
}

func keysOf(cs []DesignCut) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Key)
	}
	return out
}

func sameKeys(t *testing.T, got []DesignCut, want ...string) {
	t.Helper()
	g := keysOf(got)
	if len(g) != len(want) {
		t.Fatalf("cuts = %v, want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("cuts = %v, want %v", g, want)
		}
	}
}

func mustUpsert(t *testing.T, existing, incoming []DesignCut, replace bool) []DesignCut {
	t.Helper()
	out, err := upsertCuts(existing, incoming, replace, 1000)
	if err != nil {
		t.Fatalf("upsertCuts: %v", err)
	}
	return out
}

// ─── The identity / history split ────────────────────────────────────────────

// THE test of this file. A reconcile knows a cut's key, src and canvas and
// knows nothing about whether it was rendered — so if the list writer wrote the
// history too, every push would put every chip back to "pending" with the films
// still sitting in Exports. That is the exact bug this file exists to close,
// reintroduced by the function meant to close it.
func TestUpsertKeepsAnExistingCutsRenderHistory(t *testing.T) {
	rendered := cut("instagram")
	rendered.RenderStatus = DesignCutRendered
	rendered.RenderedAt = 42
	rendered.RenderedPrefix = "design-projects/b/d/3"
	rendered.ThumbURL = "https://cdn/thumb.png"
	rendered.CheckWarnings = []string{"text leaves the band at 1.2s"}
	rendered.CreatedAt = 7

	// The same key coming back from a reconcile, carrying identity only.
	fresh := cut("instagram")
	fresh.Width, fresh.Height = 1080, 1920

	got := mustUpsert(t, []DesignCut{rendered}, []DesignCut{fresh}, false)
	if len(got) != 1 {
		t.Fatalf("cuts = %v, want one", keysOf(got))
	}
	c := got[0]
	if c.RenderStatus != DesignCutRendered {
		t.Errorf("renderStatus = %q, want %q", c.RenderStatus, DesignCutRendered)
	}
	if c.RenderedAt != 42 || c.RenderedPrefix != "design-projects/b/d/3" {
		t.Errorf("renderedAt/Prefix = %d/%q, want 42/design-projects/b/d/3", c.RenderedAt, c.RenderedPrefix)
	}
	if c.ThumbURL != "https://cdn/thumb.png" || len(c.CheckWarnings) != 1 {
		t.Errorf("thumb/warnings = %q/%v, want them carried", c.ThumbURL, c.CheckWarnings)
	}
	if c.CreatedAt != 7 {
		t.Errorf("createdAt = %d, want the original 7", c.CreatedAt)
	}
	// …and the identity IS taken from the incoming entry.
	if c.Width != 1080 || c.Height != 1920 {
		t.Errorf("canvas = %dx%d, want 1080x1920 from the incoming cut", c.Width, c.Height)
	}
	if c.UpdatedAt != 1000 {
		t.Errorf("updatedAt = %d, want the write's clock", c.UpdatedAt)
	}
}

// A new cut starts pending and never anything else: "created, never rendered"
// is the state the whole create-cuts action depends on being distinguishable.
func TestUpsertStartsANewCutPending(t *testing.T) {
	got := mustUpsert(t, nil, []DesignCut{cut("tiktok")}, false)
	if got[0].RenderStatus != DesignCutPending {
		t.Fatalf("renderStatus = %q, want %q", got[0].RenderStatus, DesignCutPending)
	}
	if got[0].CreatedAt != 1000 || got[0].UpdatedAt != 1000 {
		t.Fatalf("created/updated = %d/%d, want the write's clock", got[0].CreatedAt, got[0].UpdatedAt)
	}
}

// A new cut arriving with a render status it has no business carrying — a
// client echoing a document back — must not be believed.
func TestUpsertRefusesToBelieveANewCutsClaimedStatus(t *testing.T) {
	claiming := cut("youtube")
	claiming.RenderStatus = DesignCutRendered
	claiming.RenderedPrefix = "whatever"

	got := mustUpsert(t, nil, []DesignCut{claiming}, false)
	if got[0].RenderStatus != DesignCutPending {
		t.Fatalf("renderStatus = %q, want %q — a cut is rendered by rendering it",
			got[0].RenderStatus, DesignCutPending)
	}
}

// ─── Add versus replace ──────────────────────────────────────────────────────

// Pressing "Create the cuts" twice must create nothing the second time, the
// same way pressing "post this design" twice returns the first post's id.
func TestAddLeavesCutsItDoesNotNameAlone(t *testing.T) {
	existing := []DesignCut{cut("instagram"), cut("youtube")}
	got := mustUpsert(t, existing, []DesignCut{cut("instagram")}, false)
	sameKeys(t, got, "instagram", "youtube")
}

// The reconcile case: the project's own files are the truth about which cuts
// exist, so a cut whose document was deleted stops showing a chip.
func TestReplaceDropsCutsItDoesNotName(t *testing.T) {
	existing := []DesignCut{cut("instagram"), cut("youtube")}
	got := mustUpsert(t, existing, []DesignCut{cut("instagram")}, true)
	sameKeys(t, got, "instagram")
}

// Existing order is preserved and new cuts go on the end, so the chip row does
// not reshuffle itself every time a project is pushed.
func TestUpsertKeepsOrderAndAppendsNewCuts(t *testing.T) {
	existing := []DesignCut{cut("youtube"), cut("instagram")}
	got := mustUpsert(t, existing, []DesignCut{cut("linkedin"), cut("instagram")}, false)
	sameKeys(t, got, "youtube", "instagram", "linkedin")
}

func TestUpsertRemovesACutByKey(t *testing.T) {
	existing := []DesignCut{cut("instagram"), cut("youtube")}
	got, found := withoutCut(existing, "instagram")
	if !found {
		t.Fatal("withoutCut did not find instagram")
	}
	sameKeys(t, got, "youtube")
	if _, found := withoutCut(got, "instagram"); found {
		t.Fatal("withoutCut found instagram twice")
	}
}

// ─── Validation: the three documents a cut can never be ──────────────────────

func TestUpsertRefusesASrcThatCannotRender(t *testing.T) {
	cases := map[string]string{
		"a mounted sub-composition": "compositions/hook.html",
		"the master itself":         "index.html",
		"not a document":            "cuts/instagram.mp4",
		"outside the project":       "../../index.html",
		"absolute":                  "/cuts/instagram.html",
		"empty":                     "",
	}
	for name, src := range cases {
		bad := cut("instagram")
		bad.Src = src
		if _, err := upsertCuts(nil, []DesignCut{bad}, false, 1); err == nil {
			t.Errorf("%s (%q) was accepted", name, src)
		}
	}
}

func TestUpsertRefusesAKeyThatIsNotAPlatformKey(t *testing.T) {
	for _, key := range []string{"", "cuts/instagram", "Insta gram", "../x", "a.b"} {
		bad := cut("instagram")
		bad.Key = key
		bad.Src = "cuts/x.html"
		if _, err := upsertCuts(nil, []DesignCut{bad}, false, 1); err == nil {
			t.Errorf("key %q was accepted", key)
		}
	}
}

// The key is a filename, a Firestore value and the join column against
// DesignExport.CutKey all at once. "Instagram" and "instagram" being two cuts
// would publish one film twice and draw two chips for one platform.
func TestUpsertNormalisesTheKeyBeforeMatching(t *testing.T) {
	existing := []DesignCut{cut("instagram")}
	shouty := cut("instagram")
	shouty.Key = "  Instagram  "
	got := mustUpsert(t, existing, []DesignCut{shouty}, false)
	sameKeys(t, got, "instagram")
}

func TestUpsertRefusesTheSameKeyTwiceInOneCall(t *testing.T) {
	if _, err := upsertCuts(nil, []DesignCut{cut("instagram"), cut("instagram")}, false, 1); err == nil {
		t.Fatal("a call naming instagram twice was accepted")
	}
}

// Every cut is a charged render at Export, so a list that can grow without
// bound is a bill that can.
func TestUpsertRefusesMoreCutsThanTheCap(t *testing.T) {
	many := make([]DesignCut, 0, MaxDesignCuts+1)
	for i := 0; i <= MaxDesignCuts; i++ {
		many = append(many, cut(string(rune('a'+i))))
	}
	if _, err := upsertCuts(nil, many, false, 1); err == nil {
		t.Fatalf("%d cuts were accepted over a cap of %d", len(many), MaxDesignCuts)
	}
}

// ─── The state a chip shows ──────────────────────────────────────────────────

// Stale is DERIVED, never stored: storing it would need a writer on every
// project edit, nothing in the revision path knows about cuts, and the field
// would sit at "rendered" forever while the document moved on.
func TestARenderedCutFromAnOlderRevisionReadsStale(t *testing.T) {
	c := cut("instagram")
	c.RenderStatus = DesignCutRendered
	c.RenderedPrefix = "design-projects/b/d/3"

	if got := CutRenderState(c, "design-projects/b/d/4"); got != DesignCutStale {
		t.Errorf("state = %q, want %q", got, DesignCutStale)
	}
	if got := CutRenderState(c, "design-projects/b/d/3"); got != DesignCutRendered {
		t.Errorf("state = %q, want %q", got, DesignCutRendered)
	}
}

// A cut rendered before RenderedPrefix was written has an empty one. Calling
// that stale would mark every pre-existing cut stale at once, on a build whose
// only change was to start reading the field.
func TestAnUnknownRevisionIsNotStale(t *testing.T) {
	c := cut("instagram")
	c.RenderStatus = DesignCutRendered
	if got := CutRenderState(c, "design-projects/b/d/4"); got != DesignCutRendered {
		t.Errorf("state with no renderedPrefix = %q, want %q", got, DesignCutRendered)
	}
	c.RenderedPrefix = "design-projects/b/d/3"
	if got := CutRenderState(c, ""); got != DesignCutRendered {
		t.Errorf("state with no projectPrefix = %q, want %q", got, DesignCutRendered)
	}
}

func TestAnEmptyStatusReadsPending(t *testing.T) {
	if got := CutRenderState(cut("instagram"), "p"); got != DesignCutPending {
		t.Errorf("state = %q, want %q", got, DesignCutPending)
	}
	// And an unknown value from a newer build reads pending too, rather than
	// being echoed into a chip nothing knows how to draw.
	c := cut("instagram")
	c.RenderStatus = "uploading"
	if got := CutRenderState(c, "p"); got != DesignCutPending {
		t.Errorf("state = %q, want %q", got, DesignCutPending)
	}
}

// Rendering and failed are shown as stored: a cut mid-render from an older
// revision is still mid-render, not stale.
func TestRenderingAndFailedAreNotReinterpreted(t *testing.T) {
	for _, s := range []string{DesignCutRendering, DesignCutFailed} {
		c := cut("instagram")
		c.RenderStatus = s
		c.RenderedPrefix = "old"
		if got := CutRenderState(c, "new"); got != s {
			t.Errorf("state = %q, want %q", got, s)
		}
	}
}

func TestCutStateReadsOffTheDesign(t *testing.T) {
	c := cut("instagram")
	c.RenderStatus = DesignCutRendered
	c.RenderedPrefix = "old"
	d := &Design{ProjectPrefix: "new", Cuts: []DesignCut{c}}

	if got := d.CutState("INSTAGRAM"); got != DesignCutStale {
		t.Errorf("CutState = %q, want %q", got, DesignCutStale)
	}
	// The master has no entry in this list, and neither does a key the design
	// does not carry — both read as nothing rather than as pending, so a caller
	// can tell "no such cut" from "a cut with no film".
	if got := d.CutState(""); got != "" {
		t.Errorf("CutState(master) = %q, want empty", got)
	}
	if got := d.CutState("tiktok"); got != "" {
		t.Errorf("CutState(absent) = %q, want empty", got)
	}
}

// ─── patchCut ────────────────────────────────────────────────────────────────

func TestPatchCutTouchesOnlyTheNamedCut(t *testing.T) {
	existing := []DesignCut{cut("instagram"), cut("youtube")}
	got, found := patchCut(existing, "youtube", 99, func(c *DesignCut) {
		c.RenderStatus = DesignCutRendering
	})
	if !found {
		t.Fatal("patchCut did not find youtube")
	}
	if got[0].RenderStatus != "" {
		t.Errorf("instagram status = %q, want untouched", got[0].RenderStatus)
	}
	if got[1].RenderStatus != DesignCutRendering || got[1].UpdatedAt != 99 {
		t.Errorf("youtube = %q/%d, want rendering at 99", got[1].RenderStatus, got[1].UpdatedAt)
	}
	// The input slice is not mutated: the caller is holding a decoded document
	// it may still read.
	if existing[1].RenderStatus != "" {
		t.Error("patchCut mutated the slice it was given")
	}
}

func TestPatchCutReportsAMissingCut(t *testing.T) {
	if _, found := patchCut([]DesignCut{cut("instagram")}, "tiktok", 1, func(*DesignCut) {}); found {
		t.Fatal("patchCut claimed to find a cut that is not there")
	}
}
