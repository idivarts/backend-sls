package brandkit

import "testing"

func TestCSSIdent(t *testing.T) {
	cases := map[string]string{
		"primary":          "primary",
		"White":            "white",
		"icon only":        "icon-only",
		"Reverse / mono":   "reverse-mono",
		"  padded  ":       "padded",
		"--leading":        "leading",
		"trailing--":       "trailing",
		"✨":                "",
		"":                 "",
		"Logo (1) [small]": "logo-1-small",
	}
	for in, want := range cases {
		if got := cssIdent(in); got != want {
			t.Errorf("cssIdent(%q) = %q, want %q", in, got, want)
		}
	}
}
