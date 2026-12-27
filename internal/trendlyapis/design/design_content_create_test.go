package design

import (
	"encoding/json"
	"strings"
	"testing"
)

// The script field is rich text: the web stores what the Lexical editor
// produces as HTML, and trendly-brands renders it through
// react-native-render-html, falling back to plain text only when it finds no
// tags. Newline-separated lines would therefore arrive as one collapsed
// paragraph, which is a script nobody can read.
func TestCreateContentScriptIsOneParagraphPerLine(t *testing.T) {
	got := scriptParagraphs([]string{"Tired of guessing?", "Here is the fix."})
	want := "<p>Tired of guessing?</p><p>Here is the fix.</p>"
	if got != want {
		t.Errorf("scriptParagraphs = %q, want %q", got, want)
	}

	// Blank lines are not paragraphs. A film's root composition and its
	// wrappers read as empty strings, and an empty <p> per wrapper is a
	// script of mostly nothing.
	if got := scriptParagraphs([]string{"  ", "Only line", ""}); got != "<p>Only line</p>" {
		t.Errorf("scriptParagraphs = %q, want the blanks dropped", got)
	}
	// And a film nobody has written has an empty script, not an empty
	// paragraph — the seed drops the field entirely when it is blank.
	if got := scriptParagraphs(nil); got != "" {
		t.Errorf("scriptParagraphs(nil) = %q, want nothing at all", got)
	}
}

// These are a person's words. An ampersand in a headline is copy, not markup,
// and an unescaped one breaks every paragraph after it.
func TestCreateContentScriptEscapesThePersonsWords(t *testing.T) {
	got := scriptParagraphs([]string{`Tom & Jerry <3`, `"quoted"`})
	for _, raw := range []string{"& ", "<3"} {
		if strings.Contains(got, raw) {
			t.Errorf("scriptParagraphs left %q unescaped: %s", raw, got)
		}
	}
	if !strings.Contains(got, "Tom &amp; Jerry &lt;3") {
		t.Errorf("scriptParagraphs = %q, want the copy escaped and intact", got)
	}
}

// nil and [] are different answers and the difference is the user's: absent is
// "I did not say", which takes every platform the format supports, while an
// explicit [] is a brand planning a post before deciding where it goes.
// Binding them to the same value would overrule a choice they made.
func TestCreateContentRequestKeepsAnExplicitEmptyPlatformList(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantNil    bool
		wantLen    int
	}{
		{"an empty body", `{}`, true, 0},
		{"no platforms key", `{"title":"x"}`, true, 0},
		{"an explicit empty list", `{"platforms":[]}`, false, 0},
		{"a chosen platform", `{"platforms":["instagram"]}`, false, 1},
	} {
		var req createContentForDesignRequest
		if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if (req.Platforms == nil) != tc.wantNil {
			t.Errorf("%s: platforms nil = %v, want %v", tc.name, req.Platforms == nil, tc.wantNil)
			continue
		}
		if req.Platforms != nil && len(*req.Platforms) != tc.wantLen {
			t.Errorf("%s: %d platforms, want %d", tc.name, len(*req.Platforms), tc.wantLen)
		}
	}
}
