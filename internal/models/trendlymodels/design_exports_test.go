package trendlymodels

import "testing"

/*
The export list is one array field written by six near-simultaneous renders,
and every rule below fails SILENTLY when it is wrong: the write succeeds, the
document looks plausible, and the post publishes the wrong files in the wrong
order. So the merge is a pure function and these are its tests.
*/

func exportAt(cut string, index int, url string) DesignExport {
	return DesignExport{CutKey: cut, Index: index, Type: DesignExportImage, URL: url}
}

func urlsOf(xs []DesignExport) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		out = append(out, x.URL)
	}
	return out
}

func sameURLs(t *testing.T, got []DesignExport, want ...string) {
	t.Helper()
	g := urlsOf(got)
	if len(g) != len(want) {
		t.Fatalf("exports = %v, want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("exports = %v, want %v", g, want)
		}
	}
}

// A slide is re-exported whenever its scene is edited. A second entry at the
// same index would publish that slide twice and push the rest of the carousel
// along by one.
func TestMergeExportReplacesTheEntryAtTheSameCutAndIndex(t *testing.T) {
	existing := []DesignExport{
		exportAt("", 0, "a.png"),
		exportAt("", 1, "b.png"),
		exportAt("", 2, "c.png"),
	}
	got := mergeExport(existing, exportAt("", 1, "b2.png"))

	// Replaced in place: document order is not publish order, but a list that
	// reshuffles on every re-render is one nobody can read while debugging.
	sameURLs(t, got, "a.png", "b2.png", "c.png")
	if len(existing) != 3 || existing[1].URL != "b.png" {
		t.Errorf("the caller's slice was mutated: %v", urlsOf(existing))
	}
}

func TestMergeExportAppendsANewIndexAndKeepsOrder(t *testing.T) {
	got := mergeExport([]DesignExport{exportAt("", 0, "a.png")}, exportAt("", 1, "b.png"))
	sameURLs(t, got, "a.png", "b.png")

	// And onto nothing at all, which is every design's first export.
	sameURLs(t, mergeExport(nil, exportAt("", 0, "a.png")), "a.png")
}

/*
The (cut, index) PAIR is the identity, not the index. Index 3 of the TikTok cut
and index 3 of the master are different files for different destinations —
which is the one seam that lets a per-platform carousel need no third
structure. Matching on the index alone would have the TikTok render overwrite
the Instagram one.
*/
func TestMergeExportLeavesOtherCutsAlone(t *testing.T) {
	existing := []DesignExport{
		exportAt("", 0, "master-0.png"),
		exportAt("tiktok", 0, "tiktok-0.mp4"),
		exportAt("instagram", 0, "ig-0.mp4"),
	}
	got := mergeExport(existing, exportAt("tiktok", 0, "tiktok-0-v2.mp4"))
	sameURLs(t, got, "master-0.png", "tiktok-0-v2.mp4", "ig-0.mp4")
}

// Duplicates should not exist — that is what the transaction is for — but a
// design written before these writes were transactional can carry them, and
// publishing a slide twice is worse than healing the list on the next write.
func TestMergeExportDropsADuplicatePairItFinds(t *testing.T) {
	existing := []DesignExport{
		exportAt("", 0, "a.png"),
		exportAt("", 1, "b-old.png"),
		exportAt("", 1, "b-older.png"),
		exportAt("", 2, "c.png"),
	}
	sameURLs(t, mergeExport(existing, exportAt("", 1, "b-new.png")),
		"a.png", "b-new.png", "c.png")
}

/*
A re-export of a whole carousel can produce FEWER slides than the run before
it. Upserting each entry would leave slide 6 of the previous run behind, and
the post would publish a slide the design no longer has.
*/
func TestExportsForOneCutAreReplacedWholesale(t *testing.T) {
	existing := []DesignExport{
		exportAt("", 0, "master.mp4"),
		exportAt("tiktok", 0, "t0.png"),
		exportAt("tiktok", 1, "t1.png"),
		exportAt("tiktok", 2, "t2.png"),
		exportAt("instagram", 0, "i0.png"),
	}
	got := replaceExportsForCut(existing, "tiktok", []DesignExport{
		exportAt("tiktok", 0, "new0.png"),
		exportAt("tiktok", 1, "new1.png"),
	}, 99)
	sameURLs(t, got, "master.mp4", "i0.png", "new0.png", "new1.png")
}

/*
ExportsForCut filters on CutKey alone, so an entry tagged with the wrong cut
exists, costs tokens, and is invisible to everything that would publish it.
Forcing the key is the only way a caller cannot make that mistake.
*/
func TestExportCutKeyIsForcedOnReplacement(t *testing.T) {
	got := replaceExportsForCut(nil, "tiktok", []DesignExport{
		{Index: 0, Type: DesignExportVideo, URL: "x.mp4"},                      // no key at all
		{CutKey: "instagram", Index: 1, Type: DesignExportVideo, URL: "y.mp4"}, // the wrong one
	}, 99)
	for _, e := range got {
		if e.CutKey != "tiktok" {
			t.Errorf("export %d landed under cut %q, where this cut can never find it", e.Index, e.CutKey)
		}
	}
}

func TestExportsForACutAreClearedWithoutTouchingTheRest(t *testing.T) {
	existing := []DesignExport{
		exportAt("", 0, "master.mp4"),
		exportAt("tiktok", 0, "t0.png"),
		exportAt("instagram", 0, "i0.png"),
	}
	sameURLs(t, clearExportsForCut(existing, "tiktok"), "master.mp4", "i0.png")

	// And the master, whose key is the empty string, is clearable too — it is
	// a cut like any other as far as this list is concerned.
	sameURLs(t, clearExportsForCut(existing, ""), "t0.png", "i0.png")
}

/*
An attachment with type "" matches neither the image nor the video branch of
the publish pipeline: the post publishes NOTHING and reports no error, which
reads to the user as a post that silently refused to go out.
*/
func TestExportTypeDefaultsToVideo(t *testing.T) {
	if got := stampedExport(DesignExport{URL: "x.mp4"}, 7).Type; got != DesignExportVideo {
		t.Errorf("an untyped export is %q, want a video — every export before this field was one", got)
	}
	if got := stampedExport(DesignExport{Type: DesignExportImage, URL: "x.png"}, 7).Type; got != DesignExportImage {
		t.Errorf("an image export was retyped as %q", got)
	}
	if got := NormalizeExportType("gif"); got != DesignExportVideo {
		t.Errorf("an unknown type is %q; a client ahead of this build must still publish", got)
	}
}

// CreatedAt is how "re-exported since the document last changed" is decided, so
// an entry without one reads as older than everything else forever — but a
// caller that already knows when its file landed is not second-guessed.
func TestExportCreatedAtIsStampedOnlyWhenAbsent(t *testing.T) {
	if got := stampedExport(DesignExport{URL: "x.mp4"}, 7).CreatedAt; got != 7 {
		t.Errorf("createdAt = %d, want the passed clock", got)
	}
	if got := stampedExport(DesignExport{URL: "x.mp4", CreatedAt: 3}, 7).CreatedAt; got != 3 {
		t.Errorf("createdAt = %d, want the caller's 3", got)
	}
}

// The guards that run before any Firestore call. A render arriving with no
// file is a bug in the caller, and writing it would put an attachment with no
// URL on a post.
func TestExportWritesRefuseWhatIsNotAFile(t *testing.T) {
	if err := UpsertDesignExport(nil, "b1", "d1", DesignExport{Index: 0}); err == nil {
		t.Error("an export with no URL was accepted")
	}
	if err := UpsertDesignExport(nil, "b1", "d1", DesignExport{Index: -1, URL: "x.mp4"}); err == nil {
		t.Error("a negative index was accepted")
	}
	if err := UpsertDesignExport(nil, "", "d1", DesignExport{Index: 0, URL: "x.mp4"}); err == nil {
		t.Error("an export with no brand was accepted")
	}
	if err := ReplaceDesignExportsForCut(nil, "b1", "d1", "tiktok",
		[]DesignExport{{Index: 0, URL: "a.mp4"}, {Index: 1}}); err == nil {
		t.Error("a replacement carrying a file-less entry was accepted")
	}
}
