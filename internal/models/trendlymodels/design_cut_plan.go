package trendlymodels

// What Export offers to cut, and when it offers nothing at all.
//
// ── Why this is a model function and not a handler branch ───────────────────
// Three surfaces ask the same question — the desktop's Export prompt, the web
// studio's, and the chip row that has to know whether a cut is missing — and
// the answer is a function of two documents (the design and its post) and
// nothing else. Three copies of it would disagree the first time a rule
// changed, and the symptom would be a prompt offering a cut the backend then
// refuses to create.
//
// ── The rule that is easiest to get wrong ───────────────────────────────────
// ⚠️ CREATING CUTS IS NOT RENDERING THEM, and the offer is not the action
// (§7.5, settled). Everything here answers "should we ASK", produces the list
// we would ask about, and renders nothing. A design never gains a cut without
// someone pressing for it, and the assistant never cuts on its own initiative.

import "sort"

// Why an offer was not made. Machine-readable, so a client can choose its own
// wording and a new reason cannot be silently mistaken for an old one — the
// same reason the entitlement gates carry a `reason` rather than a sentence.
const (
	// CutOfferNoPost — the design has no linked post, so there is nothing to
	// cut FOR. §7.9.3: no offer is made and there is no hand-made way to name
	// aspects either. Link or create a post first (which is what the
	// design→content endpoint is for) and the offer appears from then on.
	CutOfferNoPost = "no_post"
	// CutOfferPostMissing — the design points at a post that is gone. A real
	// state rather than a corruption: deleting a content clears the link, but a
	// crash between the two writes does not.
	CutOfferPostMissing = "post_missing"
	// CutOfferNoPlatforms — the post targets nowhere yet. An empty platforms
	// list already means "undecided" everywhere else in the model.
	CutOfferNoPlatforms = "no_platforms"
	// CutOfferSinglePlatform — one destination, so the master film IS the cut
	// for it. A single-platform post must behave exactly as it does today: no
	// chips, no variation document, no second render.
	CutOfferSinglePlatform = "single_platform"
	// CutOfferCutsExist — the design already has cuts, so Export renders every
	// one of them without asking again.
	CutOfferCutsExist = "cuts_exist"
)

// DesignCutPlan is one cut Export would create.
//
// It is NOT a DesignCut: it carries SafeZone and Exists, which a cut does not,
// and it carries no history at all. The prompt needs to say "Instagram Reels,
// 1080x1920, reels safe area" and to grey out the ones that are already there;
// the document needs none of that.
type DesignCutPlan struct {
	Key       string     `json:"key"`
	Name      string     `json:"name"`
	Src       string     `json:"src"`
	Width     int        `json:"width"`
	Height    int        `json:"height"`
	SafeZone  string     `json:"safeZone"`
	Platforms []Platform `json:"platforms"`
	// Exists is true when the design already has a cut with this key, so the
	// prompt can say what it would ADD rather than claiming to create four
	// cuts when three are already there.
	Exists bool `json:"exists"`
}

// ToDesignCut is the document this plan would write.
//
// Identity only — no render status, no warnings, no thumbnail. AddDesignCuts
// starts a new cut at DesignCutPending and leaves an existing cut's history
// alone, which is what makes pressing Export twice create nothing the second
// time.
func (p DesignCutPlan) ToDesignCut() DesignCut {
	return DesignCut{
		Key:       p.Key,
		Name:      p.Name,
		Src:       p.Src,
		Width:     p.Width,
		Height:    p.Height,
		Platforms: p.Platforms,
	}
}

// DesignCutOffer is the whole answer to "should Export ask about cuts?".
type DesignCutOffer struct {
	// Offer is whether to show the prompt at all.
	Offer bool `json:"offer"`
	// Reason is why not, one of the CutOffer* constants. Empty when Offer.
	Reason string `json:"reason,omitempty"`
	// Plan is what accepting would create, in chip order. Present even when
	// Offer is false for CutOfferCutsExist, because that is the case where the
	// chip row still wants to know whether a targeted platform has no cut.
	Plan []DesignCutPlan `json:"plan,omitempty"`
}

// PlanDesignCuts groups a post's platforms into the cuts a design should have.
//
// One cut per platform, in chip order, with the LinkedIn pair folded into one
// (CutGroupFor — the only two destinations that are genuinely the same posting
// surface). Reels, TikTok and Shorts are deliberately NOT folded despite
// sharing a canvas; see CutGroupFor for why that is the point rather than an
// oversight.
//
// `platforms` is the post's own list. Unknown values are kept rather than
// dropped: a platform this build does not have facts for still gets a cut at
// the design's own canvas, which is a cut somebody can reframe, where dropping
// it would silently leave a destination with no film and no explanation.
func PlanDesignCuts(d *Design, platforms []Platform) []DesignCutPlan {
	if d == nil || len(platforms) == 0 {
		return nil
	}
	kind := NormalizeDesignKind(d.Kind)

	// Group, preserving first-seen order inside each group so a cut's
	// Platforms list reads the way the post's does.
	order := make([]Platform, 0, len(platforms))
	grouped := make(map[Platform][]Platform, len(platforms))
	for _, p := range platforms {
		key := CutGroupFor(NormalizeDesignCutKey(string(p)))
		if key == "" {
			continue
		}
		if _, seen := grouped[key]; !seen {
			order = append(order, key)
		}
		// A post listing the same platform twice is not worth a cut twice.
		dup := false
		for _, q := range grouped[key] {
			if q == p {
				dup = true
				break
			}
		}
		if !dup {
			grouped[key] = append(grouped[key], p)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		ri, rj := platformCutRank(order[i]), platformCutRank(order[j])
		if ri != rj {
			return ri < rj
		}
		return order[i] < order[j]
	})

	out := make([]DesignCutPlan, 0, len(order))
	for _, key := range order {
		members := grouped[key]
		w, h := cutCanvasFor(d, kind, key)
		out = append(out, DesignCutPlan{
			Key:       string(key),
			Name:      DesignCutName(kind, members),
			Src:       CutSrcForKey(string(key)),
			Width:     w,
			Height:    h,
			SafeZone:  SafeZonePresetFor(key),
			Platforms: members,
			Exists:    d.CutByKey(string(key)) != nil,
		})
	}
	return out
}

// cutCanvasFor is the canvas a new cut for this platform starts at.
//
// ── A film takes the platform's primary video canvas ────────────────────────
// PlatformFormats carries one per surface, which is the reviewed figure and the
// whole reason the facts table exists.
//
// ── A still or a carousel takes the DESIGN'S OWN canvas, deliberately ────────
// We have no reviewed per-platform IMAGE geometry, and inventing one is exactly
// what platform_formats.go refuses to do: a number nobody verified is worse
// than no number, because nothing downstream can tell the difference. A still
// cut therefore starts at the master's canvas and is reframed by hand or by
// asking — which is what a cut is for. It is also the conservative answer for a
// carousel, where every slide must share one canvas anyway (Instagram crops
// every child to the first item's aspect ratio).
//
// Falls back to the design's canvas whenever the table has no figure, which is
// the case for every surface that takes no video at all.
func cutCanvasFor(d *Design, kind string, p Platform) (int, int) {
	if kind == DesignKindFilm {
		if f, ok := PlatformFormats[p]; ok && f.CutWidth > 0 && f.CutHeight > 0 {
			return f.CutWidth, f.CutHeight
		}
	}
	return d.Format.Width, d.Format.Height
}

// OfferDesignCuts decides whether Export should ask about cuts, and what for.
//
// `platforms` is the linked post's list; pass nil when the design has no post
// or the post could not be read, and say which with `postMissing`.
func OfferDesignCuts(d *Design, platforms []Platform, postMissing bool) DesignCutOffer {
	if d == nil {
		return DesignCutOffer{Reason: CutOfferNoPost}
	}
	if d.ContentID == "" {
		return DesignCutOffer{Reason: CutOfferNoPost}
	}
	if postMissing {
		return DesignCutOffer{Reason: CutOfferPostMissing}
	}

	plan := PlanDesignCuts(d, platforms)
	switch {
	case len(plan) == 0:
		return DesignCutOffer{Reason: CutOfferNoPlatforms}
	case len(plan) == 1:
		// ⚠️ Counted AFTER grouping, not before. A post going to a personal
		// LinkedIn and a LinkedIn page targets two platforms and needs ONE cut,
		// which the master already is — offering a cut there would charge a
		// second render to produce the identical file.
		return DesignCutOffer{Reason: CutOfferSinglePlatform, Plan: plan}
	case len(d.Cuts) > 0:
		// Cuts exist, so Export renders them all without asking again. The plan
		// still comes back: it is how a chip row knows that a platform the post
		// gained since the cuts were made has no cut of its own.
		return DesignCutOffer{Reason: CutOfferCutsExist, Plan: plan}
	}
	return DesignCutOffer{Offer: true, Plan: plan}
}

// MissingCutPlans are the planned cuts a design does not have yet.
//
// What "Create the cuts" actually writes, and what a chip row shows as absent.
// Separate from the plan so a second press creates nothing: the filter is on
// Exists, which PlanDesignCuts reads off the design itself.
func MissingCutPlans(plan []DesignCutPlan) []DesignCutPlan {
	out := make([]DesignCutPlan, 0, len(plan))
	for _, p := range plan {
		if !p.Exists {
			out = append(out, p)
		}
	}
	return out
}
