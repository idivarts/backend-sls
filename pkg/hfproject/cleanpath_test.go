package hfproject

import "testing"

// CleanPath builds an S3 key from client input, so these are the cases that
// decide whether one design can write outside its own prefix.
func TestCleanPathRefusesAnythingThatEscapes(t *testing.T) {
	for _, p := range []string{
		"", "   ", "/etc/passwd", "../other-design/index.html",
		"..", "../../../../root", "a/../../b", ".",
		"media\\clip.mp4", "/", "./..",
	} {
		if got, err := CleanPath(p); err == nil {
			t.Errorf("CleanPath(%q) = %q, want an error", p, got)
		}
	}
}

func TestCleanPathKeepsWhatAProjectActuallyHas(t *testing.T) {
	for in, want := range map[string]string{
		"index.html":             "index.html",
		"compositions/hook.html": "compositions/hook.html",
		"  media/clip.mp4  ":     "media/clip.mp4",
		"./index.html":           "index.html",
		"a/b/../c.png":           "a/c.png",
		"assets/img/logo.svg":    "assets/img/logo.svg",
	} {
		got, err := CleanPath(in)
		if err != nil {
			t.Errorf("CleanPath(%q) errored: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("CleanPath(%q) = %q, want %q", in, got, want)
		}
	}
}
