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
