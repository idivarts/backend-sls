package ai

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

/*
 * Every logo, not just the first one.
 *
 * A brand kit routinely holds three — primary, white, icon — and a film
 * needs the white mark over a photograph and the icon as a corner bug.
 * brandKitCSS emitted only --brand-logo, so a model that wanted the reverse
 * mark had no name for it and either reused the navy one on a dark frame or
 * drew its own.
 */
func TestBrandKitCSSNamesEveryLogo(t *testing.T) {
	ds := &trendlymodels.BrandDesignSystem{
		Logos: []trendlymodels.DSLogo{
			{Variant: "white", URL: "https://cdn/white.png"},
			{Variant: "primary", URL: "https://cdn/navy.png"},
			{Variant: "icon", URL: "https://cdn/icon.png"},
			// No URL: nothing to point at, so no variable.
			{Variant: "stacked"},
		},
	}
	css := brandKitCSS(ds, "https://cdn/avatar.png")

	for _, want := range []string{
		// --brand-logo stays the DEFAULT, and primary wins it even though
		// white comes first in the array.
		`--brand-logo:url("https://cdn/navy.png")`,
		`--brand-logo-primary:url("https://cdn/navy.png")`,
		`--brand-logo-white:url("https://cdn/white.png")`,
		`--brand-logo-icon:url("https://cdn/icon.png")`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %s\ngot: %s", want, css)
		}
	}
	if strings.Contains(css, "--brand-logo-stacked") {
		t.Error("emitted a variable for a logo with no URL")
	}
	if strings.Contains(css, "avatar.png") {
		t.Error("fell back to the brand avatar when the kit has logos of its own")
	}
}

// With no kit at all the avatar is still worth having: it is the only mark
// the brand has, and a film with the wrong logo beats a film with none.
func TestBrandKitCSSFallsBackToTheAvatar(t *testing.T) {
	css := brandKitCSS(nil, "https://cdn/avatar.png")
	if !strings.Contains(css, `--brand-logo:url("https://cdn/avatar.png")`) {
		t.Errorf("no fallback logo: %s", css)
	}
	if strings.Contains(css, "--brand-logo-") {
		t.Error("invented a variant for the avatar")
	}
}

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
