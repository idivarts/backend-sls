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
	got := renderDesignBrief(aFilm(), "D1")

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

	got := renderDesignBrief(d, "D1")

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
	got := renderStudioBrief(aFilm(), "B1", "D1")

	for _, tool := range []string{"read_hyperframes_project", "write_hyperframes_project", "search_voices"} {
		if !strings.Contains(got, tool) {
			t.Errorf("web brief no longer names %q:\n%s", tool, got)
		}
	}
}

func TestFactsStillDescribeTheFilm(t *testing.T) {
	got := renderDesignBrief(aFilm(), "D1")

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

/*
 * The web brief is the id map plus instructions — never the timeline.
 *
 * The clips used to be pasted here on every turn of every conversation,
 * including the ones that only answer a question. They are a lookup now,
 * and this is what stops a well-meaning "the model would answer better if
 * it could see the timeline" putting ~1,500 tokens back on every message.
 */
func TestTheWebBriefNamesTheTimelineRatherThanPastingIt(t *testing.T) {
	d := aFilm()
	d.Clips = []trendlymodels.DesignClip{
		{TrackIndex: 0, Kind: "text", Label: "Hook", ElementID: "e1", StartMs: 0, DurationMs: 3000},
		{TrackIndex: 1, Kind: "image", Label: "Product", ElementID: "e2", StartMs: 3000, DurationMs: 4000},
	}

	got := renderStudioBrief(d, "B1", "D1")

	if !strings.Contains(got, "get_design_brief") {
		t.Errorf("does not say how to see the timeline:\n%s", got)
	}
	for _, leaked := range []string{"timeline (row", "Hook", "e1", "Product"} {
		if strings.Contains(got, leaked) {
			t.Errorf("the timeline is pasted into the standing prompt (%q):\n%s", leaked, got)
		}
	}
}

/*
 * A DECLARED clip looks identical to a resolved one in every list the
 * model is given, and the difference is the whole reason a user hears
 * nothing. A count is four words and the model cannot find it out without
 * being told to go looking, so it survives the shrink.
 */
func TestTheWebBriefStillWarnsAboutUnfetchedMedia(t *testing.T) {
	d := aFilm()
	d.Clips = []trendlymodels.DesignClip{{TrackIndex: 0, Kind: "audio", ElementID: "v1", DurationMs: 2000, Pending: true}}

	got := renderStudioBrief(d, "B1", "D1")
	if !strings.Contains(got, "DECLARED") || !strings.Contains(got, "prepare_design") {
		t.Errorf("no warning about media the player cannot play:\n%s", got)
	}
}

/*
 * An empty film's whole body is one instruction: a first message is a
 * BRIEF, and the thing to do with a brief is queue the job. Writing HTML
 * from it directly is the failure this sentence exists to prevent.
 */
func TestTheWebBriefForAnEmptyFilmQueuesTheJob(t *testing.T) {
	d := aFilm()
	d.ProjectPrefix = ""

	got := renderStudioBrief(d, "B1", "D1")
	if !strings.Contains(got, "NOTHING IN IT YET") {
		t.Errorf("does not say it is empty:\n%s", got)
	}
	if !strings.Contains(got, "start_design_authoring") {
		t.Errorf("does not say to queue the job:\n%s", got)
	}
	// The how-to-edit instructions would be noise in front of a film that
	// does not exist, and read as an alternative to the job.
	if strings.Contains(got, "read_hyperframes_project") {
		t.Errorf("tells it to edit a film that has nothing in it:\n%s", got)
	}
}

/*
 * The one thing Phase 6 could quietly break.
 *
 * The authoring job does not read the post — nothing in design/ loads a
 * content — so the brief handed to start_design_authoring is the ONLY way
 * the post reaches the film. That was free while the whole post was pasted
 * into this prompt. Now it is a fetch, and an instruction that says only
 * "use the user's first message as the brief" means a film written from
 * the words "make it" for a post that already says what it should be.
 */
func TestAnEmptyFilmForAPostFetchesItBeforeQueueing(t *testing.T) {
	d := aFilm()
	d.ProjectPrefix = ""
	d.ContentID = "C1"

	got := renderStudioBrief(d, "B1", "D1")

	fetch := strings.Index(got, "get_content_details")
	queue := strings.Index(got, "start_design_authoring")
	if fetch < 0 {
		t.Fatalf("never tells it to read the post:\n%s", got)
	}
	if queue < 0 {
		t.Fatalf("never tells it to queue the job:\n%s", got)
	}
	if fetch > queue {
		t.Errorf("tells it to queue the job BEFORE reading the post, so the film is "+
			"written from whatever the user typed:\n%s", got)
	}
	// Said out loud, because the model cannot find it out: a brief that
	// leaves the post out produces a film that leaves the post out.
	if !strings.Contains(got, "never reads the post") {
		t.Errorf("does not say the job will not fetch it:\n%s", got)
	}
}

// With no post there is nothing to fetch, and an instruction to go and get
// one would send the model looking for something that does not exist.
func TestAnEmptyFilmWithNoPostJustQueues(t *testing.T) {
	d := aFilm()
	d.ProjectPrefix = ""
	d.ContentID = ""

	got := renderStudioBrief(d, "B1", "D1")
	if strings.Contains(got, "get_content_details") {
		t.Errorf("tells it to fetch a post this film does not have:\n%s", got)
	}
	if !strings.Contains(got, "start_design_authoring") {
		t.Errorf("does not say to queue the job:\n%s", got)
	}
}

// A tool's "required" is advisory, and an empty Firestore path is an error
// worth not making.
func TestBriefsWithNoIdsReadNothing(t *testing.T) {
	if got := designFilmFacts("", "D1"); got != "" {
		t.Errorf("facts with no brand: %q", got)
	}
	if got := designFilmFacts("B1", ""); got != "" {
		t.Errorf("facts with no design: %q", got)
	}
	if got := designStudioBrief("", "D1"); got != "" {
		t.Errorf("web brief with no brand: %q", got)
	}
	if got := designStudioBrief("B1", ""); got != "" {
		t.Errorf("web brief with no design: %q", got)
	}
}
