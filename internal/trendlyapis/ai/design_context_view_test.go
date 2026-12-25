package ai

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
 * The tools the WEB design studio has and the desktop's local agent does
 * not. Naming any of them in a facts-only build is the bug these tests
 * exist for: the agent reads an instruction, finds the tool missing, and
 * reports the failure to the user in the middle of a run that is going
 * fine.
 *
 * Add a tool to the studio, add it here.
 */
var webOnlyTools = []string{
	"start_design_authoring",
	"write_hyperframes_project",
	"read_hyperframes_project",
	"prepare_design",
	"search_voices",
}

// A film with something in it, and no content, so nothing reads Firestore.
func aFilm() *trendlymodels.Design {
	return &trendlymodels.Design{
		Name:          "Winter sale reel",
		ProjectPrefix: "designs/abc/",
		DurationMs:    12000,
		Format:        trendlymodels.DesignFormat{Width: 1080, Height: 1920, FPS: 30},
	}
}

func TestFactsNameNoToolTheLocalAgentLacks(t *testing.T) {
	got := renderDesignBrief(aFilm(), "B1", "D1", false)

	for _, tool := range webOnlyTools {
		if strings.Contains(got, tool) {
			t.Errorf("facts name %q, which the local agent does not have:\n%s", tool, got)
		}
	}
}

// The same, for the case the user actually hit: an EMPTY design, where the
// brief's whole body used to be "call start_design_authoring … and stop".
func TestFactsForAnEmptyFilmNameNoTool(t *testing.T) {
	d := aFilm()
	d.ProjectPrefix = ""

	got := renderDesignBrief(d, "B1", "D1", false)

	for _, tool := range webOnlyTools {
		if strings.Contains(got, tool) {
			t.Errorf("empty-film facts name %q:\n%s", tool, got)
		}
	}
	// Still has to SAY it is empty — that is a fact, and the one that most
	// changes what an agent should do next.
	if !strings.Contains(got, "NOTHING IN IT YET") {
		t.Errorf("empty-film facts do not say it is empty:\n%s", got)
	}
}

// The web brief keeps them. Dropping the instructions everywhere would
// "fix" these tests and break the web studio, which is the failure this
// guards against.
func TestTheWebBriefStillInstructsItsTools(t *testing.T) {
	got := renderDesignBrief(aFilm(), "B1", "D1", true)

	for _, tool := range []string{"read_hyperframes_project", "write_hyperframes_project", "search_voices"} {
		if !strings.Contains(got, tool) {
			t.Errorf("web brief no longer names %q:\n%s", tool, got)
		}
	}
}

func TestFactsStillDescribeTheFilm(t *testing.T) {
	got := renderDesignBrief(aFilm(), "B1", "D1", false)

	for _, want := range []string{"THE FILM ON SCREEN", "designId: D1", "Winter sale reel", "1080x1920"} {
		if !strings.Contains(got, want) {
			t.Errorf("facts missing %q:\n%s", want, got)
		}
	}
}

// The heading this strips is in another file and nothing stops it changing.
// If it does, the fallback keeps the brand kit and only costs a duplicated
// line — but the stutter it was written to avoid is back, so this says so.
func TestBrandKitHeadingStillMatches(t *testing.T) {
	ds := &trendlymodels.BrandDesignSystem{
		Identity: &trendlymodels.DSIdentity{Tagline: "Plan, create & schedule posts"},
	}

	full := designSystemPromptBlock(ds)
	if full == "" {
		t.Fatal("a design system with a tagline rendered as nothing")
	}
	const head = "Brand Design System (the brand's declared standard — every piece you create must follow it):\n"
	if !strings.HasPrefix(full, head) {
		t.Errorf("the heading designSystemContextBlock strips has changed:\n%q", full[:min(len(full), 120)])
	}
}

func TestBrandKitBlockDropsTheStutterAndKeepsTheKit(t *testing.T) {
	ds := &trendlymodels.BrandDesignSystem{
		Identity: &trendlymodels.DSIdentity{
			Tagline:  "Plan, create & schedule posts",
			Audience: "Solo founders",
		},
	}
	full := designSystemPromptBlock(ds)

	// What the endpoint publishes, derived the same way but without the
	// read, so this stays a unit test.
	const head = "Brand Design System (the brand's declared standard — every piece you create must follow it):\n"
	rest, ok := strings.CutPrefix(full, head)
	if !ok {
		t.Fatalf("heading changed, so the strip is dead code:\n%q", full)
	}
	body := "The brand's declared standard. Every piece you make for it must follow it.\n" + rest

	if strings.Contains(body, "Brand Design System (") {
		t.Errorf("the heading survived into the body, which reads as a stutter under the block title:\n%s", body)
	}
	for _, want := range []string{"Plan, create & schedule posts", "Solo founders", "must follow it"} {
		if !strings.Contains(body, want) {
			t.Errorf("the brand kit block lost %q:\n%s", want, body)
		}
	}
}

/*
 * The heading is drawn above the body, so the body must not say it again.
 *
 * Each of these bodies was written as prompt text and opens by announcing
 * itself. Both sheets — the brand app's and the desktop's — render the
 * title and then the body, so the user read "THE FILM ON SCREEN" twice,
 * once in bold and once in monospace directly under it.
 */
func TestStripLeadingHeading(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		title string
		want  string
	}{
		{
			"the film block says its own name",
			"THE FILM ON SCREEN\ndesignId: abc\nname: A film",
			"The film on screen",
			"designId: abc\nname: A film",
		},
		{
			"with a colon, and a blank line after",
			"The content this film is for:\n\ncontentId: xyz",
			"The content this film is for",
			"contentId: xyz",
		},
		{
			"a body that merely starts with a sentence is left alone",
			"The brand's declared standard. Every piece you make for it must follow it.\nIdentity:",
			"Your brand's design system",
			"The brand's declared standard. Every piece you make for it must follow it.\nIdentity:",
		},
		{
			"a one-line body is never emptied, even if it IS the title",
			"The film on screen",
			"The film on screen",
			"The film on screen",
		},
		{"empty", "", "Anything", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripLeadingHeading(tc.body, tc.title); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewContextBlockKeepsKeyAndTitle(t *testing.T) {
	b := newContextBlock("film", "The film on screen", "THE FILM ON SCREEN\nlength: 44.5s")
	if b.Key != "film" || b.Title != "The film on screen" {
		t.Errorf("key/title changed: %+v", b)
	}
	if b.Body != "length: 44.5s" {
		t.Errorf("body = %q", b.Body)
	}
}
