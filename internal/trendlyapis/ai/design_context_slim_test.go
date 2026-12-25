package ai

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
 * The budget is the point of the phase, so it is the thing with a test.
 *
 * ~300 tokens, where the old context was ~2,900 — resent on every message
 * of every conversation. A block that creeps back over the line does it
 * one helpful sentence at a time, and nobody notices until someone
 * measures a transcript again.
 *
 * Characters, not tokens, because tokenising here would mean shipping a
 * tokeniser to assert a budget. English prose runs about 4 chars a token,
 * so 1,200 characters is the line and the real number is lower.
 */
const slimContextBudget = 1200

func writtenDesign() *trendlymodels.Design {
	return &trendlymodels.Design{
		Name:          "Not a Designer, But You'd Never Know",
		ProjectPrefix: "design-projects/b/d/revisions/3",
		DurationMs:    52900,
		Format:        trendlymodels.DesignFormat{Width: 1080, Height: 1920, FPS: 30},
	}
}

func richVoice() *trendlymodels.BrandDesignSystem {
	return &trendlymodels.BrandDesignSystem{
		Voice: &trendlymodels.DSVoice{
			Adjectives:    []string{"witty", "playful", "knowledgable"},
			POV:           "third_person",
			EmojiPolicy:   "sparingly",
			ReadingLevel:  "simple",
			SamplePhrases: []string{"Plan and execute your social accounts with AI"},
			Guidelines:    "Keep the voice non-salesy or markety. Keep it more action and result oriented.",
		},
		Rules: &trendlymodels.DSContentRules{BannedWords: []string{"revolutionary", "game-changing"}},
	}
}

func TestSlimContextFitsTheBudget(t *testing.T) {
	voice := designSystemVoiceBlock(richVoice()) + "\n\n" + designSystemHardRules(richVoice())
	cases := []struct {
		name    string
		content string
	}{
		// The lookup line is what the brand block adds on top of the voice;
		// measured with the voice because that is what actually goes out.
		{"linked to a post", "contentId: 0o7HesBSZdIsrCxArikk\ntitle: Not a Designer, But You'd Never Know\n" +
			"This film is a deliverable of that post. Call get_content_details for its " +
			"script, caption, platforms and schedule, and treat that as the brief.\n"},
		{"standing on its own", slimContentBlock("b", "")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			total := len(slimFilmBlock(writtenDesign(), "d1")) + len(tc.content) + len(voice) + 260
			if total > slimContextBudget {
				t.Errorf("%d chars (~%d tokens) is over the %d budget", total, total/4, slimContextBudget)
			}
			t.Logf("%d chars ≈ %d tokens", total, total/4)
		})
	}
}

func TestSlimFilmBlock(t *testing.T) {
	t.Run("a film that exists", func(t *testing.T) {
		out := slimFilmBlock(writtenDesign(), "d1")
		for _, want := range []string{"designId: d1", "length: 52.9s", "frame: 1080x1920 at 30fps", "get_design_brief"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		}
		// The whole point: the clips are NOT in here.
		if strings.Contains(out, "track") || strings.Contains(out, "·") {
			t.Errorf("the timeline leaked into the standing context:\n%s", out)
		}
	})

	/*
	 * An empty project must say so and stop. Telling the model to go and
	 * read a timeline that does not exist is how a first message gets
	 * answered with "the film appears to be empty" instead of a film.
	 */
	t.Run("a design with nothing in it", func(t *testing.T) {
		out := slimFilmBlock(&trendlymodels.Design{Name: "New"}, "d2")
		if !strings.Contains(out, "NOTHING IN IT YET") {
			t.Errorf("does not say it is empty:\n%s", out)
		}
		if strings.Contains(out, "get_design_brief") {
			t.Errorf("asks for a timeline that does not exist:\n%s", out)
		}
	})
}

/*
 * The unlinked half used to produce NO block at all, so the agent could
 * not tell "this film is for nothing in particular" from "nobody told me".
 */
func TestSlimContentBlockWithoutAPost(t *testing.T) {
	out := slimContentBlock("b", "")
	if !strings.Contains(out, "NOT linked") {
		t.Errorf("does not say there is no post:\n%s", out)
	}
	if !strings.Contains(out, "get_content_in_timeframe") {
		t.Errorf("does not say how to find one:\n%s", out)
	}
	if !strings.Contains(out, "confirm") {
		t.Errorf("does not ask the user before adopting a post it found:\n%s", out)
	}
}

/*
 * Voice and the hard NEVERs stay inline; everything else becomes a call.
 * A word already written cannot be un-written by a later lookup.
 */
func TestVoiceAndProhibitionsAreSeparable(t *testing.T) {
	ds := richVoice()
	v := designSystemVoiceBlock(ds)
	if !strings.Contains(v, "witty") || !strings.Contains(v, "sparingly") {
		t.Errorf("voice is incomplete:\n%s", v)
	}
	r := designSystemHardRules(ds)
	if !strings.Contains(r, "revolutionary") {
		t.Errorf("banned words are not inline:\n%s", r)
	}
	// Reference material is not duplicated here.
	if strings.Contains(r, "Prefer these terms") {
		t.Errorf("the positive rules should stay fetchable:\n%s", r)
	}

	if designSystemVoiceBlock(nil) != "" || designSystemHardRules(nil) != "" {
		t.Error("a brand with no design system should add nothing")
	}
	empty := &trendlymodels.BrandDesignSystem{}
	if designSystemVoiceBlock(empty) != "" || designSystemHardRules(empty) != "" {
		t.Error("an empty design system should add nothing")
	}
}

/*
 * A design can point at a post that has been deleted: deleting a content
 * clears the link, but a crash between the two writes does not. The first
 * live run of this phase hit one, was told "this film is a deliverable of
 * that post", fetched it, got "not found", and invented a brief from the
 * brand's pitch — the exact behaviour the phase exists to stop.
 *
 * Needs Firestore to exercise the real path, so what is pinned here is the
 * wording: it must not promise a post it has not read.
 */
func TestSlimContentBlockNeverPromisesAnUnreadPost(t *testing.T) {
	// The unlinked branch is the only one reachable without a client, and
	// it must not claim a deliverable either.
	out := slimContentBlock("b", "")
	if strings.Contains(out, "deliverable of that post") {
		t.Errorf("claims a post it does not have:\n%s", out)
	}
}
