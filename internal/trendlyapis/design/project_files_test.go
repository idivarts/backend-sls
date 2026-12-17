package design

import (
	"fmt"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// projectRelPath is the only thing standing between a caller-supplied string
// and an S3 key built from a brand's project prefix, so its refusals are
// worth stating as tests rather than trusting to a reading of path.Clean.

func TestAPlainPathInsideTheProjectIsAccepted(t *testing.T) {
	for _, in := range []string{
		"index.html",
		"compositions/intro.html",
		"assets/logo.png",
		".media/voice-01.mp3",
	} {
		got, ok := projectRelPath(in)
		if !ok {
			t.Fatalf("projectRelPath(%q) refused a path inside the project", in)
		}
		if got != in {
			t.Fatalf("projectRelPath(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestAPathThatClimbsOutIsRefused(t *testing.T) {
	// The one that matters: each of these, concatenated onto a project
	// prefix, names a key belonging to some other design or brand.
	for _, in := range []string{
		"../index.html",
		"assets/../../other-design/index.html",
		"../../../../etc/passwd",
		"..",
	} {
		if _, ok := projectRelPath(in); ok {
			t.Fatalf("projectRelPath(%q) accepted a path that climbs out of the project", in)
		}
	}
}

func TestAnAbsoluteOrEmptyPathIsRefused(t *testing.T) {
	for _, in := range []string{"", "/", "/index.html", "/etc/passwd", "."} {
		if _, ok := projectRelPath(in); ok {
			t.Fatalf("projectRelPath(%q) accepted it", in)
		}
	}
}

// A path is refused rather than rewritten. "assets//logo.png" cleans to
// something we would be willing to serve, and serving it would mean the key
// read is not the key the caller asked for — which is exactly the kind of
// quiet difference a traversal hides in.
func TestANonCanonicalPathIsRefusedRatherThanCleaned(t *testing.T) {
	for _, in := range []string{
		"assets//logo.png",
		"./index.html",
		"compositions/./intro.html",
		"assets/sub/../logo.png",
	} {
		if _, ok := projectRelPath(in); ok {
			t.Fatalf("projectRelPath(%q) accepted a non-canonical path instead of refusing it", in)
		}
	}
}

// Backslashes never appear in an S3 key we write, and accepting one would
// mean trusting the bucket to agree with path.Clean about what a separator
// is.
func TestABackslashIsRefused(t *testing.T) {
	for _, in := range []string{`..\index.html`, `assets\logo.png`} {
		if _, ok := projectRelPath(in); ok {
			t.Fatalf("projectRelPath(%q) accepted a backslash path", in)
		}
	}
}

// Other revisions live under the design's own root. They are real keys that
// pass every traversal check, so they need their own refusal — the same rule
// mediastore.ListPrefix applies when it lists.
func TestAnotherRevisionIsNotAFileOfThisOne(t *testing.T) {
	for _, in := range []string{"revisions", "revisions/3/index.html"} {
		if _, ok := projectRelPath(in); ok {
			t.Fatalf("projectRelPath(%q) accepted another revision's file", in)
		}
	}
}

func TestANulByteIsRefused(t *testing.T) {
	if _, ok := projectRelPath("index.html\x00.png"); ok {
		t.Fatal("projectRelPath accepted a path containing a NUL")
	}
}

// revisionPrefix answers a number that came from a URL, so what it refuses
// matters as much as what it returns.

func designWithRevisions(ns ...int) *trendlymodels.Design {
	d := &trendlymodels.Design{}
	for _, n := range ns {
		d.Revisions = append(d.Revisions, trendlymodels.DesignRevision{
			N:      n,
			Prefix: fmt.Sprintf("design-projects/b/d/revisions/%d", n),
		})
	}
	return d
}

func TestARecordedRevisionResolvesToItsOwnPrefix(t *testing.T) {
	d := designWithRevisions(1, 2, 3)
	got, ok := revisionPrefix(d, "b", "d", "2")
	if !ok {
		t.Fatal("revisionPrefix refused a revision the design records")
	}
	// Its OWN recorded prefix, not one rebuilt from the number: a revision
	// knows where its files are, and a restore is what moves that.
	if got != "design-projects/b/d/revisions/2" {
		t.Fatalf("revisionPrefix = %q, want the recorded prefix", got)
	}
}

func TestAnUnrecordedRevisionIsRefused(t *testing.T) {
	d := designWithRevisions(1, 2)
	// 3 is perfectly plausible and would name a real-looking key. Serving
	// it would mean answering for whatever happens to sit there.
	for _, raw := range []string{"3", "99", "0", "-1", "", "abc", "2x", " 2"} {
		if _, ok := revisionPrefix(d, "b", "d", raw); ok {
			t.Fatalf("revisionPrefix accepted %q, which this design does not record", raw)
		}
	}
}

func TestARevisionWithNoRecordedPrefixFallsBackToItsConventionalOne(t *testing.T) {
	d := &trendlymodels.Design{Revisions: []trendlymodels.DesignRevision{{N: 4}}}
	got, ok := revisionPrefix(d, "brand", "design", "4")
	if !ok {
		t.Fatal("revisionPrefix refused a recorded revision that carries no prefix")
	}
	if got == "" {
		t.Fatal("revisionPrefix returned an empty prefix")
	}
}

// A project file is written into the response body only when it is text.
//
// The rule exists because API Gateway base64-encodes a Lambda's binary
// response body, so inlining a PNG served its base64 as if it were the image.
// Everything that is not on the text allowlist must take the redirect.
func TestIsInlineTextType(t *testing.T) {
	inline := []string{
		"index.html", "page.htm", "styles.css", "app.js", "mod.mjs",
		"manifest.json", "icon.svg", "notes.txt", "README.md",
		"bundle.js.map", "feed.xml",
		// The extension decides, not the directory it sits in.
		"assets/nested/deep/thing.css",
		// Case is not part of the type.
		"INDEX.HTML", "Styles.CSS",
	}
	for _, rel := range inline {
		if !isInlineTextType(rel) {
			t.Errorf("isInlineTextType(%q) = false, want true: a text file must be inlined", rel)
		}
	}

	redirected := []string{
		// Every one of these was materialised as base64 before the fix.
		"assets/brand-logo.png", ".media/images/image_001.jpg", "photo.jpeg",
		".media/audio/sfx/sfx_001.mp3", ".media/audio/bgm/bgm_001.wav",
		"assets/fonts/inter-400.woff2", "old.woff", "out.mp4", "poster.webp",
		// Unknown and extensionless both redirect: the allowlist is closed,
		// so a type nobody considered is served correctly rather than
		// corrupted.
		"data.bin", "something.weird", "LICENSE", "assets/noext",
		// A dot in a directory name must not be read as the file's type.
		"assets/v1.2/logo.png",
	}
	for _, rel := range redirected {
		if isInlineTextType(rel) {
			t.Errorf("isInlineTextType(%q) = true, want false: a binary file must be redirected", rel)
		}
	}
}
