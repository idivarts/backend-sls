package ai

import "testing"

func TestFilmHalfTakesTheContentOffTheEnd(t *testing.T) {
	const content = "\n\nTHE CONTENT THIS FILM IS FOR\ncontentId: C1\nTitle: Winter sale\n"
	brief := "THE FILM ON SCREEN\nname: reel\n" + content

	got := filmHalf(brief, content)

	if want := "THE FILM ON SCREEN\nname: reel\n"; got != want {
		t.Fatalf("film half = %q, want %q", got, want)
	}
}

func TestFilmHalfIsTheWholeBriefWhenNoContentIsLinked(t *testing.T) {
	brief := "THE FILM ON SCREEN\nname: reel\n"

	if got := filmHalf(brief, ""); got != brief {
		t.Fatalf("film half = %q, want the brief unchanged", got)
	}
}

// THE BUG THIS GUARDS: the trim only works while the content block is last.
// If something is appended after it, filmHalf returns the brief whole and the
// panel shows the content under both headings.
func TestFilmHalfLeavesTheContentInWhenItIsNotLast(t *testing.T) {
	const content = "\n\nTHE CONTENT THIS FILM IS FOR\nTitle: Winter sale\n"
	brief := "THE FILM ON SCREEN\n" + content + "\nsomething appended after\n"

	got := filmHalf(brief, content)

	if got != brief {
		t.Fatalf("film half = %q, want the brief unchanged", got)
	}
	// Stated as the consequence, so a reader of a failure knows what breaks.
	if len(got) <= len(brief)-len(content) {
		t.Fatal("expected the content to still be in the film half")
	}
}
