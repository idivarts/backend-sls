package design

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
The sentence a short export shows, and the slide numbers it is built from.
Both are pure, because both are read by a person: a message that counts
("1 slide failed") sends somebody counting tiles, and an off-by-one in the
numbering points them at the wrong scene.
*/

func partialPlan() []PlannedExport {
	return PlanExports(trendlymodels.DesignKindSlides, []trendlymodels.DesignScene{
		chargeScene("s1", 0, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s2", 3_000, 4_000, trendlymodels.DesignSlideMotion),
		chargeScene("s3", 7_000, 3_000, trendlymodels.DesignSlideStill),
		chargeScene("s4", 10_000, 5_000, trendlymodels.DesignSlideMotion),
		chargeScene("s5", 15_000, 2_000, trendlymodels.DesignSlideStill),
		chargeScene("s6", 17_000, 3_000, trendlymodels.DesignSlideMotion),
	}, 20_000)
}

// One-based, because it is shown to a person: the renderer's slide 3 is the
// user's slide 4 and nobody but the code counts from zero.
func TestMissingSlideNumbersAreOneBasedAndInPlanOrder(t *testing.T) {
	plan := partialPlan()
	got := missingSlideNumbers(plan, map[int]bool{0: true, 1: true, 2: true})
	want := []int{4, 5, 6}
	if len(got) != len(want) {
		t.Fatalf("missing = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("missing = %v, want %v", got, want)
		}
	}
}

func TestMissingSlideNumbersIsEmptyForACompleteExport(t *testing.T) {
	plan := partialPlan()
	all := map[int]bool{0: true, 1: true, 2: true, 3: true, 4: true, 5: true}
	if got := missingSlideNumbers(plan, all); len(got) != 0 {
		t.Fatalf("a complete export reports %v missing, want nothing — the handler refuses this case", got)
	}
}

// Named rather than counted, and the count of what DID land is in the sentence
// too: the user's next question after "slide 4 failed" is "what do I still
// have".
func TestThePartialReasonNamesTheSlides(t *testing.T) {
	cases := []struct {
		name    string
		missing []int
		planned int
		want    []string
		absent  []string
	}{
		{
			name:    "one slide",
			missing: []int{4},
			planned: 6,
			want:    []string{"Slide 4", "other 5"},
		},
		{
			name:    "three slides",
			missing: []int{4, 5, 6},
			planned: 6,
			want:    []string{"Slides 4, 5 and 6", "other 3"},
		},
		{
			name:    "everything",
			missing: []int{1, 2, 3},
			planned: 3,
			want:    []string{"no files"},
			// "The other 0 are ready" would be a sentence about nothing.
			absent: []string{"other 0"},
		},
		{
			// A five-slide carousel where only slide 1 landed. Seen on dev:
			// the sentence read "The other 1 are ready", on the one path
			// this endpoint exists to make LESS bewildering.
			name:    "exactly one landed",
			missing: []int{2, 3, 4, 5},
			planned: 5,
			want:    []string{"Slides 2, 3, 4 and 5", "The other one is ready"},
			absent:  []string{"other 1 "},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := partialFailureReason(tc.missing, tc.planned)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Fatalf("reason %q does not contain %q", got, w)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(got, a) {
					t.Fatalf("reason %q should not contain %q", got, a)
				}
			}
		})
	}
}

func TestJoinNumbersReadsLikeASentence(t *testing.T) {
	cases := map[string][]int{
		"":              nil,
		"4":             {4},
		"4 and 5":       {4, 5},
		"4, 5 and 6":    {4, 5, 6},
		"1, 2, 3 and 4": {1, 2, 3, 4},
	}
	for want, ns := range cases {
		if got := joinNumbers(ns); got != want {
			t.Fatalf("joinNumbers(%v) = %q, want %q", ns, got, want)
		}
	}
}
