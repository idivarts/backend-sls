// Package brandkit turns a brand's design system into CSS custom properties.
//
// Its own package because two callers need it and one of them cannot import
// the other: `ai` builds the system prompt with it, and `ai/tools` answers
// get_brand_kit_css with it — and `ai` imports `ai/tools`, so the shared code
// has to sit below both.
package brandkit

import (
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

// CSS builds a :root block of custom properties from the brand's Design
// System — colours, fonts and every logo variant — for a film to reference.
// fallbackLogo stands in when the Design System has no logo of its own; pass
// the brand's avatar. Returns "" only when there is nothing at all to expose.
func CSS(ds *trendlymodels.BrandDesignSystem, fallbackLogo string) string {
	var vars []string

	logo := fallbackLogo
	if ds != nil {
		for _, l := range ds.Logos {
			if strings.TrimSpace(l.URL) != "" {
				// Prefer the primary variant; otherwise take the first with a URL.
				logo = l.URL
				if l.Variant == "primary" {
					break
				}
			}
		}
	}
	if strings.TrimSpace(logo) != "" {
		vars = append(vars, fmt.Sprintf("--brand-logo:url(%q)", logo))
	}

	// ── Every logo, not just the default one ────────────────────────────
	// A brand kit routinely holds three (primary, white, icon) and a film
	// needs the white one over a photograph and the icon in a corner
	// bug. Only --brand-logo existed, so a model that wanted the reverse
	// mark had no way to name it and either reused the navy one on a dark
	// frame or drew its own. Additive: --brand-logo keeps its meaning.
	if ds != nil {
		seen := map[string]bool{}
		for _, l := range ds.Logos {
			slug := cssIdent(l.Variant)
			if slug == "" || strings.TrimSpace(l.URL) == "" || seen[slug] {
				continue
			}
			seen[slug] = true
			vars = append(vars, fmt.Sprintf("--brand-logo-%s:url(%q)", slug, l.URL))
		}
	}

	if ds != nil {
		// Colors by role, plus a numbered token for every color so nothing is lost.
		roleSeen := map[string]bool{}
		for i, c := range ds.Palette {
			hex := strings.TrimSpace(c.Hex)
			if hex == "" {
				continue
			}
			if role := strings.TrimSpace(c.Role); role != "" && !roleSeen[role] {
				vars = append(vars, fmt.Sprintf("--brand-%s:%s", role, hex))
				roleSeen[role] = true
			}
			vars = append(vars, fmt.Sprintf("--brand-color-%d:%s", i+1, hex))
		}
		// Fonts by role.
		for _, f := range ds.Fonts {
			role := strings.TrimSpace(f.Role)
			family := strings.TrimSpace(f.Family)
			if role == "" || family == "" {
				continue
			}
			stack := family
			if fb := strings.TrimSpace(f.Fallback); fb != "" {
				stack = fmt.Sprintf("'%s',%s", family, fb)
			} else {
				stack = fmt.Sprintf("'%s',sans-serif", family)
			}
			vars = append(vars, fmt.Sprintf("--brand-font-%s:%s", role, stack))
		}
	}

	if len(vars) == 0 {
		return ""
	}
	return ":root{" + strings.Join(vars, ";") + "}"
}

// cssIdent turns a variant name into something that can follow a `--` in a
// custom property: lowercase, letters, digits and dashes, nothing else.
// Returns "" for a name with nothing usable in it, which is skipped rather
// than emitted as `--brand-logo-:url(...)`.
func cssIdent(s string) string {
	var b strings.Builder
	lastDash := true // leading dashes are dropped
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
