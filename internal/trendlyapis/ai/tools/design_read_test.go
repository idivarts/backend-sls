package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// The four design tools must be in the registry, not merely written: the
// whole point of putting them here rather than in the Design Studio's own
// prompt is that every caller of the registry gets them — the web chat, the
// desktop's agent and the HTTP route alike.
func TestDesignToolsAreRegistered(t *testing.T) {
	for _, want := range []string{
		"get_design", "get_design_brief", "get_designs_for_content", "get_brand_kit_css",
	} {
		if !Has(want) {
			t.Errorf("%q is not registered", want)
		}
	}
}

// designId is not optional, and a missing one must come back as an argument
// error rather than a read of every design in the brand.
func TestDesignToolsRequireTheirIds(t *testing.T) {
	cases := []struct {
		tool string
		arg  string
	}{
		{"get_design", "designId"},
		{"get_design_brief", "designId"},
		{"get_designs_for_content", "contentId"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			_, err := Dispatch(context.Background(), "brand", tc.tool, `{}`)
			if err == nil {
				t.Fatalf("no error for a missing %s", tc.arg)
			}
			if !strings.Contains(err.Error(), tc.arg) {
				t.Errorf("error does not name %s: %v", tc.arg, err)
			}
		})
	}
}

/*
 * get_design_brief is answered by a function variable that package `ai`
 * fills in at init, because the builder lives there and `ai` imports this
 * package. In a binary that does not link `ai` it is nil — this test is
 * such a binary — and the handler must say so rather than panic.
 */
func TestDesignBriefWithoutItsBuilder(t *testing.T) {
	if DesignBrief != nil {
		t.Skip("this binary links package ai, so the builder is wired")
	}
	_, err := Dispatch(context.Background(), "brand", "get_design_brief", `{"designId":"d1"}`)
	if err == nil {
		t.Fatal("expected an error when the builder is not wired")
	}
	if !strings.Contains(err.Error(), "not available") {
		t.Errorf("unhelpful error: %v", err)
	}
}

func TestSummarizeDesign(t *testing.T) {
	t.Run("a design standing on its own", func(t *testing.T) {
		m := summarizeDesign(trendlymodels.Design{ID: "d1", Name: "Teaser"})
		if m["linkedToPost"] != false {
			t.Error("an empty ContentID should read as not linked")
		}
		if _, ok := m["contentId"]; ok {
			t.Error("an empty contentId should be left out, not sent as an empty string")
		}
		if m["hasFilm"] != false {
			t.Error("no ProjectPrefix means no film")
		}
	})

	t.Run("a linked design with a film", func(t *testing.T) {
		m := summarizeDesign(trendlymodels.Design{
			ID:            "d2",
			Name:          "5 Platforms",
			ContentID:     "c9",
			ProjectPrefix: "design-projects/b/d2/revisions/3",
			DurationMs:    44500,
			RenderStatus:  "done",
			Revisions:     make([]trendlymodels.DesignRevision, 3),
		})
		if m["linkedToPost"] != true || m["contentId"] != "c9" {
			t.Errorf("link not reported: %+v", m)
		}
		if m["hasFilm"] != true || m["durationMs"] != 44500 {
			t.Errorf("film not reported: %+v", m)
		}
		if m["revisions"] != 3 {
			t.Errorf("revisions = %v", m["revisions"])
		}
	})

	// A zero duration is "unknown", not "zero seconds": sending 0 invites the
	// model to say the film is empty when it has simply never been measured.
	t.Run("unknowns are left out", func(t *testing.T) {
		m := summarizeDesign(trendlymodels.Design{ID: "d3"})
		for _, k := range []string{"durationMs", "renderStatus", "renderUrl", "variables"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s should be absent when unset", k)
			}
		}
	})
}
