package publishing

import (
	"context"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/trendlyapis/rendering"
)

/*
 * The gate's first question is "is there a film on this post", not "does the
 * design have a current render".
 *
 * Those came apart in the wild. A post whose film had been rendered, and
 * whose design was then edited, carried a perfectly playable MP4 while the
 * design's renderUrl had been cleared to put the Render button back. The gate
 * asked the design, started a render at publish time, and the post failed on
 * all five destinations.
 *
 * ensureRendered reads Firestore the moment it gets past this check, so these
 * cases are the ones that must NOT get past it — which is also what makes
 * them testable without a client.
 */
func TestAPostThatAlreadyCarriesAFilmIsNotDeferred(t *testing.T) {
	ct := &trendlymodels.Content{
		Attachments: []trendlymodels.ContentAttachment{
			{Type: "video", PlayURL: "https://cdn.example/design-renders/b/d/1-abc.mp4"},
		},
		// The pointer says a design is attached, and its renderUrl has been
		// cleared by a later revision — exactly the state that used to send
		// this post to the render queue.
		DesignV3Ref: &trendlymodels.ContentDesignV3Ref{DesignID: "a2EeKdztqWl0nNvxoJLx"},
	}
	// The design must never be read: reading it is what used to produce the
	// wrong answer, and a bogus brand id would otherwise hide that by
	// failing the read and returning the right answer for the wrong reason.
	orig := resolveFilmTarget
	t.Cleanup(func() { resolveFilmTarget = orig })
	resolveFilmTarget = func(context.Context, string, *trendlymodels.Content) (*rendering.FilmTarget, error) {
		t.Error("read the design for a post that already carries a playable film")
		return nil, nil
	}

	deferred, err := ensureRendered("brand", "content", ct, 0)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if deferred {
		t.Fatal("deferred a post that already has a playable film attached")
	}
}

// And the other side of it: with nothing to send, the design IS consulted.
// Without this, deleting the design read entirely would still pass.
func TestAPostWithNoFilmStillConsultsTheDesign(t *testing.T) {
	ct := &trendlymodels.Content{
		Attachments: []trendlymodels.ContentAttachment{{Type: "image", ImageURL: "https://cdn/x.png"}},
		DesignV3Ref: &trendlymodels.ContentDesignV3Ref{DesignID: "a2EeKdztqWl0nNvxoJLx"},
	}
	orig := resolveFilmTarget
	t.Cleanup(func() { resolveFilmTarget = orig })
	called := false
	resolveFilmTarget = func(_ context.Context, brandID string, got *trendlymodels.Content) (*rendering.FilmTarget, error) {
		called = true
		if brandID != "brand" || got != ct {
			t.Errorf("resolved the wrong thing: brand %q", brandID)
		}
		// Already rendered, so the gate should let it through.
		return &rendering.FilmTarget{DesignID: "a2EeKdztqWl0nNvxoJLx", RenderURL: "https://cdn/x.mp4"}, nil
	}

	deferred, err := ensureRendered("brand", "content", ct, 0)
	if err != nil || deferred {
		t.Fatalf("ensureRendered = (%v, %v), want (false, nil)", deferred, err)
	}
	if !called {
		t.Fatal("never read the design for a post with no film on it")
	}
}

// A post with no film and an unrendered design is the case the gate exists
// for: it must defer, not publish something blank.
func TestAPostWithNoFilmAndNoRenderIsDeferred(t *testing.T) {
	ct := &trendlymodels.Content{DesignV3Ref: &trendlymodels.ContentDesignV3Ref{DesignID: "d"}}
	orig := resolveFilmTarget
	t.Cleanup(func() { resolveFilmTarget = orig })
	resolveFilmTarget = func(context.Context, string, *trendlymodels.Content) (*rendering.FilmTarget, error) {
		return &rendering.FilmTarget{DesignID: "d", RenderStatus: "rendering"}, nil
	}
	deferred, err := ensureRendered("brand", "content", ct, 0)
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !deferred {
		t.Fatal("published a post whose film is still rendering and has nothing attached")
	}
}

func TestHasPlayableVideo(t *testing.T) {
	cases := []struct {
		name string
		atts []trendlymodels.ContentAttachment
		want bool
	}{
		{"no attachments", nil, false},
		{"image only", []trendlymodels.ContentAttachment{{Type: "image", ImageURL: "https://cdn/x.png"}}, false},
		{"playUrl", []trendlymodels.ContentAttachment{{Type: "video", PlayURL: "https://cdn/x.mp4"}}, true},
		{"appleUrl only", []trendlymodels.ContentAttachment{{Type: "video", AppleURL: "https://cdn/x.m3u8"}}, true},
		{"image then video", []trendlymodels.ContentAttachment{
			{Type: "image", ImageURL: "https://cdn/x.png"},
			{Type: "video", PlayURL: "https://cdn/x.mp4"},
		}, true},
		// A video attachment with neither URL is a placeholder the render
		// worker has not filled in: it is not something that can be sent.
		{"video with no url", []trendlymodels.ContentAttachment{{Type: "video"}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := hasPlayableVideo(&trendlymodels.Content{Attachments: c.atts}); got != c.want {
				t.Fatalf("hasPlayableVideo = %v, want %v", got, c.want)
			}
		})
	}
	if hasPlayableVideo(nil) {
		t.Fatal("hasPlayableVideo(nil) = true")
	}
}
