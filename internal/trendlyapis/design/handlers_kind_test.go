package design

import (
	"encoding/json"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
A design is a film, a still, or a carousel of slides, and CreateDesign is the
only place a client gets to say which. These are the four answers the handler
can give a caller, in the order they matter.
*/

// The point of the field. A carousel post has to be able to ASK for a
// carousel: nothing downstream can work it out from the canvas, because a
// still and a carousel of stills share one.
func TestKindAskedForIsStored(t *testing.T) {
	for _, want := range trendlymodels.AllDesignKinds {
		got, ok := designKindForCreate(want)
		if !ok {
			t.Fatalf("designKindForCreate(%q) refused a kind the model says is valid", want)
		}
		if got != want {
			t.Fatalf("designKindForCreate(%q) = %q, want it stored as asked", want, got)
		}
	}
}

/*
Absent stores NOTHING — not "film".

The empty string already reads as film everywhere (NormalizeDesignKind), which
is why the designs made before this field existed needed no backfill. Writing
"film" for a caller who said nothing would split one meaning across two stored
values, and `kind == ""` would start meaning "old" rather than "film".
*/
func TestKindAbsentStaysEmptyRatherThanBecomingFilm(t *testing.T) {
	got, ok := designKindForCreate("")
	if !ok {
		t.Fatal("a create request that names no kind must be accepted — most do not name one")
	}
	if got != "" {
		t.Fatalf("designKindForCreate(\"\") = %q, want \"\": the zero value is already a film", got)
	}
	if trendlymodels.NormalizeDesignKind(got) != trendlymodels.DesignKindFilm {
		t.Fatalf("what we store for an absent kind does not read back as a film: %q", got)
	}
}

/*
A caller that names a kind and gets it wrong hears about it.

The alternative — quietly normalising to film — is the failure this refusal
exists to prevent: a typo'd "carousel" would create a FILM, the user would be
shown one, and nothing anywhere would mention the kind they asked for. The
valid strings are the model's own, so "carousel" (the content format) and
"image" (MEDIA_SPEC's kind) are both wrong here, and both are plausible
mistakes from the web.
*/
func TestKindInvalidIsRefused(t *testing.T) {
	for _, bad := range []string{
		"carousel", // the CONTENT format, not the design kind
		"image",    // MEDIA_SPEC.kind, which is a different vocabulary
		"video",
		"photo",
		"Film",  // exact match only; no case folding
		"film ", // and no trimming — a trailing space is a client bug
		"FILM",
		"slide",
		"stills",
		"nonsense",
	} {
		if _, ok := designKindForCreate(bad); ok {
			t.Fatalf("designKindForCreate(%q) was accepted; a named kind that does not exist must 400", bad)
		}
	}
}

/*
The wire name, which is the whole contract with the apps.

`kind` is what trendly-brands' newDesignBody and Trendly Studio both send; a
rename or a typo in the tag makes every create silently fall back to film, and
the only symptom is a carousel that exports one MP4.
*/
func TestCreateDesignRequestBindsKindFromJSON(t *testing.T) {
	var req createDesignRequest
	body := `{"name":"Launch carousel","contentId":"c1","width":1080,"height":1350,"fps":30,"kind":"slides"}`
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("the body the web sends does not parse: %v", err)
	}
	if req.Kind != trendlymodels.DesignKindSlides {
		t.Fatalf("req.Kind = %q, want %q — is the json tag still `kind`?", req.Kind, trendlymodels.DesignKindSlides)
	}

	// And a body from a client that predates the field, which is every build
	// currently installed: no kind, no error, no kind stored.
	var old createDesignRequest
	if err := json.Unmarshal([]byte(`{"name":"x","width":1080,"height":1920,"fps":30}`), &old); err != nil {
		t.Fatalf("an older client's body does not parse: %v", err)
	}
	if got, ok := designKindForCreate(old.Kind); !ok || got != "" {
		t.Fatalf("an older client's create was refused or stored a kind: got %q ok=%v", got, ok)
	}
}

// TestAnEmptyKindIsWhatLetsTheContentDecide pins the precedence CreateDesign
// relies on: designKindForCreate hands back "" for a request that named no
// kind, and that "" is the signal to derive one from the linked post. A
// helper that defaulted to "film" here instead would make the derivation
// unreachable and file every carousel's design as a film.
func TestAnEmptyKindIsWhatLetsTheContentDecide(t *testing.T) {
	kind, ok := designKindForCreate("")
	if !ok {
		t.Fatal("an absent kind must be accepted, not refused")
	}
	if kind != "" {
		t.Fatalf("an absent kind came back as %q; CreateDesign only consults the post when this is empty", kind)
	}

	// And an explicit kind must survive, so a caller that knows better than
	// the post's format (a still made for a reel's canvas) is not overruled.
	for _, asked := range trendlymodels.AllDesignKinds {
		got, ok := designKindForCreate(asked)
		if !ok || got != asked {
			t.Fatalf("designKindForCreate(%q) = %q, %v; an explicit kind must win over the post", asked, got, ok)
		}
	}
}

// TestEveryContentFormatDerivesAKindTheCreatePathAccepts closes the loop
// between the two: whatever DesignKindForContentFormat answers for a post has
// to be a kind this endpoint would have accepted from a client. If the two
// lists ever drift, a design derived from a post would carry a kind the
// create path itself calls invalid.
func TestEveryContentFormatDerivesAKindTheCreatePathAccepts(t *testing.T) {
	for _, f := range trendlymodels.AllContentFormats {
		derived := trendlymodels.DesignKindForContentFormat(f)
		if !trendlymodels.IsValidDesignKind(derived) {
			t.Fatalf("content format %q derives kind %q, which CreateDesign would refuse", f, derived)
		}
	}
}
