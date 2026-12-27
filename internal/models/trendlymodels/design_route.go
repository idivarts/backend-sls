package trendlymodels

// Where a cut's exports land.
//
// One question, asked by every render completion: a file just arrived, tagged
// with a cut key — does it go on the post, or on a per-platform variation, and
// which? The answer is a function of the design document alone, so it is a pure
// function here rather than a branch inside the handler, and the three cases
// below are tested without a Firestore.

import "log"

// RouteExportsForCut says where the exports of one cut belong.
//
// It returns either a list of platforms whose VARIATIONS take the files, or
// generic=true meaning the post's own `attachments` and `designV3Ref` take
// them — which is exactly what every design did before cuts existed.
//
//	cutKey ""                  → generic. The master cut: the design's own
//	                             index.html, laid out for nowhere in
//	                             particular, which is what every design has
//	                             and most designs only ever have.
//	a cut carrying Platforms   → those platforms' variations.
//	a cut carrying none        → generic, and logged. A cut that serves no
//	                             destination has nowhere of its own to land.
//	a key no cut carries       → generic, and logged.
//
// ⚠️ THE LAST TWO CASES MUST NOT BE ERRORS. A studio-render/done naming a cut
// that was deleted while its render was in flight is a real sequence — the user
// removed the TikTok cut, the file finished uploading anyway — and the file is
// real, paid for and already in the bucket. Refusing it would turn a tidy-up
// into a 500 and lose the render; landing it on the post is wrong in a way the
// user can see and fix. CutByKey already returns nil for both, which is why
// this reads as one branch.
func RouteExportsForCut(d *Design, cutKey string) (platforms []Platform, generic bool) {
	if cutKey == "" {
		return nil, true
	}
	cut := d.CutByKey(cutKey)
	if cut == nil {
		log.Printf("design exports: cut %q is not on this design (has %v); landing on the post instead",
			cutKey, designCutKeys(d))
		return nil, true
	}
	if len(cut.Platforms) == 0 {
		log.Printf("design exports: cut %q serves no platform; landing on the post instead", cutKey)
		return nil, true
	}
	return cut.Platforms, false
}

// designCutKeys is for the log line above — the keys the design DOES carry,
// which is the one thing that makes "cut tiktok is not on this design"
// actionable rather than just true.
func designCutKeys(d *Design) []string {
	if d == nil {
		return nil
	}
	keys := make([]string, 0, len(d.Cuts))
	for _, c := range d.Cuts {
		keys = append(keys, c.Key)
	}
	return keys
}
