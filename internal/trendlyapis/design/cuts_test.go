package design

import (
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
The chip row is drawn from this payload by two studios, so what it says about
each cut has to be right here rather than in either of them. The failures are
quiet: a chip that says "pending" over a rendered film, or "rendered" over one
whose document moved on, looks exactly like a chip that is correct.
*/

func TestTheMasterRowSpeaksTheChipVocabulary(t *testing.T) {
	cases := []struct {
		name      string
		status    string
		renderURL string
		want      string
	}{
		{"never rendered", "", "", trendlymodels.DesignCutPending},
		{"queued", trendlymodels.DesignRenderQueued, "", trendlymodels.DesignCutRendering},
		{"rendering", trendlymodels.DesignRenderRendering, "", trendlymodels.DesignCutRendering},
		{"failed", trendlymodels.DesignRenderFailed, "", trendlymodels.DesignCutFailed},
		{"rendered", trendlymodels.DesignRenderDone, "https://cdn/f.mp4", trendlymodels.DesignCutRendered},
		// "done" with no file is not a film. It is the state a render that
		// finished and produced nothing leaves behind, and a chip claiming a
		// film there sends someone looking for a video that is not anywhere.
		{"done with no file", trendlymodels.DesignRenderDone, "", trendlymodels.DesignCutPending},
	}
	for _, tc := range cases {
		d := &trendlymodels.Design{RenderStatus: tc.status, RenderURL: tc.renderURL}
		if got := masterCutView(d).State; got != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The master is index.html at the design's own format — the one the studio
// opens — and it is never a DesignCut.
func TestTheMasterRowIsTheDesignsOwnFormat(t *testing.T) {
	d := &trendlymodels.Design{
		Format:     trendlymodels.DesignFormat{Width: 1080, Height: 1920, FPS: 30},
		DurationMs: 8000,
		PosterURL:  "https://cdn/poster.png",
	}
	m := masterCutView(d)
	if m.Src != "index.html" {
		t.Errorf("src = %q, want index.html", m.Src)
	}
	if m.Width != 1080 || m.Height != 1920 || m.DurationMs != 8000 {
		t.Errorf("master = %dx%d/%dms, want the design's own", m.Width, m.Height, m.DurationMs)
	}
	if m.ThumbURL != "https://cdn/poster.png" {
		t.Errorf("thumb = %q, want the design's poster", m.ThumbURL)
	}
}

// The master's exports are the ones with an empty cut key, and nobody else's.
// Counting the whole list would report a six-slide Instagram cut as the
// master's six files.
func TestTheMasterCountsOnlyItsOwnExports(t *testing.T) {
	d := &trendlymodels.Design{
		Exports: []trendlymodels.DesignExport{
			{Index: 0, URL: "a"},
			{Index: 0, CutKey: "instagram", URL: "b"},
			{Index: 1, CutKey: "instagram", URL: "c"},
		},
		Cuts: []trendlymodels.DesignCut{{Key: "instagram", Src: "cuts/instagram.html"}},
	}
	if got := masterCutView(d).Exports; got != 1 {
		t.Errorf("master exports = %d, want 1", got)
	}
	views := cutViews(d)
	if len(views) != 1 || views[0].Exports != 2 {
		t.Fatalf("cut exports = %+v, want instagram with 2", views)
	}
}

// ⚠️ The view reports the DERIVED state, not the stored one. A client drawing
// renderStatus cannot know about the edit that made the film stale, which is
// the entire reason this field is on the payload.
func TestACutViewReportsTheDerivedState(t *testing.T) {
	d := &trendlymodels.Design{
		ProjectPrefix: "design-projects/b/d/4",
		Cuts: []trendlymodels.DesignCut{{
			Key:            "instagram",
			Src:            "cuts/instagram.html",
			RenderStatus:   trendlymodels.DesignCutRendered,
			RenderedPrefix: "design-projects/b/d/3",
		}},
	}
	v := cutViews(d)[0]
	if v.State != trendlymodels.DesignCutStale {
		t.Errorf("state = %q, want %q", v.State, trendlymodels.DesignCutStale)
	}
	// …and the stored status is still reported beside it, so a client can tell
	// "stale" from "never rendered" without a second call.
	if v.RenderStatus != trendlymodels.DesignCutRendered {
		t.Errorf("renderStatus = %q, want the stored %q", v.RenderStatus, trendlymodels.DesignCutRendered)
	}
}

// A design with no cuts answers with an empty row rather than a null one: the
// chip row is `master` plus `cuts`, and a client mapping over null is the
// shell-killer this codebase has already met once.
func TestADesignWithNoCutsStillHasARow(t *testing.T) {
	payload := cutsPayload(&trendlymodels.Design{}, nil, false)
	cuts, ok := payload["cuts"].([]designCutView)
	if !ok {
		t.Fatalf("cuts = %T, want a slice", payload["cuts"])
	}
	if cuts == nil || len(cuts) != 0 {
		t.Fatalf("cuts = %v, want an empty slice and not nil", cuts)
	}
	if _, ok := payload["master"].(designMasterView); !ok {
		t.Fatalf("master = %T, want a master row", payload["master"])
	}
}

// `created` is always an array, for the same reason.
func TestCreatedIsAlwaysAnArray(t *testing.T) {
	got := withCreated(map[string]any{}, nil)["created"]
	keys, ok := got.([]string)
	if !ok || keys == nil {
		t.Fatalf("created = %#v, want an empty slice and not nil", got)
	}
	if len(keys) != 0 {
		t.Fatalf("created = %v, want empty", keys)
	}
}
