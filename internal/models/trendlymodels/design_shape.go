package trendlymodels

// What a design IS, where it is laid out, and what came out of it.
//
// Three things that used to be one. A design was a film: one composition, one
// canvas, one MP4, attached to its post as a single video. These types are the
// three axes that assumption collapsed:
//
//	Kind     what the design is        film | still | slides
//	Cuts     where it is laid out      one root document per platform
//	Exports  what came out of it       an ordered list of files, tagged by cut
//
// ── The one seam between them ───────────────────────────────────────────────
// A CUT says where a design is laid out. An EXPORT is what came out of it. The
// two meet in exactly one field, DesignExport.CutKey, and nothing else between
// them is duplicated:
//
//   - a film cut yields ONE export;
//   - a carousel cut yields N exports sharing a cut key, ordered by Index;
//   - a per-platform carousel is therefore legal and needs no third structure.
//
// Which is why there is one uploader, one render sweep, one studio-render/done
// (taking cut and index) and one resolver that builds a platform's attachments
// from the exports of whichever cut serves it, in Index order. Two features —
// photos/carousels and per-platform cuts — were each about to grow their own
// list of rendered files; this is the list they share.
//
// ── Why they are fields on the document, not subcollections ─────────────────
// Both are bounded in practice (ten slides, five or six cuts) and both are read
// on every single read of a design, which the app already subscribes to in
// order to draw the studio. A subcollection would make the studio wait on a
// second query to know what the film is made of.

// Design kinds. A design is one of exactly three things, and the kind decides
// which export path runs.
//
// The empty string reads as DesignKindFilm everywhere: every design made before
// this field existed is a film, and backfilling a collection to say so would be
// a bulk rewrite for a value the zero value already carries. Use NormalizeDesignKind
// rather than comparing to the constant directly.
const (
	// DesignKindFilm is one composition, played. Exports one MP4.
	DesignKindFilm = "film"
	// DesignKindStill is one composition, frozen. Exports one PNG, snapshotted
	// at the END of the scene — a mid-scene snapshot catches text mid-flight.
	DesignKindStill = "still"
	// DesignKindSlides is one composition whose TOP-LEVEL SCENES are the
	// slides. Exports one artifact per scene, PNG or a short MP4.
	//
	// ⚠️ MIXING THE TWO DOES NOT PUBLISH YET, and this comment is the one place
	// that would otherwise promise it does. Instagram's API takes a mixed
	// carousel — a child container with media_type=VIDEO and
	// is_carousel_item=true — but ours does not build one: publishToInstagram's
	// `case "carousel"` collects children from imageURLs(ct), which selects on
	// ImageURL != "", and pkg/instagram.CreateCarouselItem sends only
	// image_url. So a motion slide is dropped SILENTLY, and ToAttachment
	// putting a video's poster in thumbUrl — right for the child contract — is
	// what hides it. Worse, a two-slide carousel with one motion slide then
	// fails the `len(urls) < 2` guard and reports "carousel needs at least 2
	// images" about a carousel that has two. Until the video child container
	// lands (feature A4), a slides design is only safe while every slide is a
	// still.
	//
	// ⚠️ Top-level scenes in ONE root document — not sub-compositions and not
	// separate files. Mounted sub-compositions (data-composition-src) do not
	// render in our container; see pkg/hfproject/contract.go. Nobody "fixes"
	// slides by reaching for them.
	DesignKindSlides = "slides"
)

// AllDesignKinds lists every valid kind, in canonical order.
var AllDesignKinds = []string{DesignKindFilm, DesignKindStill, DesignKindSlides}

// NormalizeDesignKind coerces a free-form kind, falling back to film.
//
// The fallback is not laziness: "" is what every design predating this field
// carries, and an unknown string from a client is a client that is ahead of or
// behind this build. Both are films as far as the export path is concerned, and
// refusing them would break designs that work today.
func NormalizeDesignKind(v string) string {
	switch v {
	case DesignKindStill, DesignKindSlides:
		return v
	default:
		return DesignKindFilm
	}
}

// IsValidDesignKind reports whether v is a kind a client may ASK for. Unlike
// NormalizeDesignKind it refuses the empty string, because a create request
// that names a kind and gets it wrong should hear about it.
func IsValidDesignKind(v string) bool {
	switch v {
	case DesignKindFilm, DesignKindStill, DesignKindSlides:
		return true
	default:
		return false
	}
}

// DesignKindForContentFormat derives a design's kind from the post it is for.
//
// Beside the format helpers rather than in the handler because the web derives
// the CANVAS from the same value (canonicalSize in trendly-brands) and the two
// answers have to agree: a carousel laid out on a reel's canvas is a carousel
// Instagram will crop. A format with no opinion — text, live — is a film, which
// is what a design made for one would have been before this existed.
func DesignKindForContentFormat(f ContentFormat) string {
	switch f {
	case ContentFormatPost, ContentFormatStory:
		return DesignKindStill
	case ContentFormatCarousel:
		return DesignKindSlides
	default:
		return DesignKindFilm
	}
}

// ContentFormatForDesignKind is the inverse, for a post created FROM a design.
//
// Not a total inverse and cannot be: a still could be a post or a story, and a
// film could be a reel or a landscape video. This returns the one a design of
// that kind is most likely for, and the caller refines it from the canvas —
// 9:16 film → reel, otherwise video. See the design→content create path.
func ContentFormatForDesignKind(kind string) ContentFormat {
	switch NormalizeDesignKind(kind) {
	case DesignKindStill:
		return ContentFormatPost
	case DesignKindSlides:
		return ContentFormatCarousel
	default:
		return ContentFormatVideo
	}
}

// Slide kinds, carried on a scene of a slides design as data-slide.
//
// No attribute means DesignSlideStill — the common case by a distance, and a
// carousel of photographs should not have to say so ten times.
const (
	// DesignSlideStill exports this scene as a PNG, snapshotted at the END of
	// the scene.
	DesignSlideStill = "still"
	// DesignSlideMotion exports this scene as an MP4 of its own time range.
	DesignSlideMotion = "motion"
)

// NormalizeSlideKind coerces data-slide, defaulting to still.
func NormalizeSlideKind(v string) string {
	if v == DesignSlideMotion {
		return DesignSlideMotion
	}
	return DesignSlideStill
}

// NormalizeExportType coerces an export's media type.
//
// Empty means video, which is what every export before this field existed was
// and what the single-film path still sends. The fallback is not politeness:
// ContentAttachment.Type is read by the publish pipeline, and an attachment
// with type "" matches neither the image nor the video branch — it publishes
// NOTHING and reports no error, which looks to the user like a post that
// silently refused to go out.
func NormalizeExportType(v string) string {
	if v == DesignExportImage {
		return DesignExportImage
	}
	return DesignExportVideo
}

// Export media types. Deliberately the same two strings ContentAttachment.Type
// uses, because an export becomes an attachment and a translation table between
// the two would be one more place for them to disagree.
const (
	DesignExportImage = "image"
	DesignExportVideo = "video"
)

// DesignExport is one file a design produced.
//
// ── Why a list replaced a single URL ────────────────────────────────────────
// Design.RenderURL is one string, and AttachRenderToContent wrote exactly one
// attachment from it:
//
//	{Path: "attachments", Value: []map[string]any{{"type": "video", "playUrl": url}}}
//
// One element, always. A carousel is N files in a deliberate order, and a
// per-platform cut is N files that belong to different destinations — neither
// fits in a string. RenderURL stays, and stays authoritative for the master
// cut's single film, so every reader that knows only about it keeps working.
type DesignExport struct {
	// Index is the publish order, 0-based, WITHIN the cut. It is the carousel's
	// slide order, and it is what the resolver sorts on — not the order the
	// renders happened to finish in, because slide 4 of 6 can be retried after
	// slide 5 has landed.
	Index int `json:"index" firestore:"index"`

	// CutKey says which cut produced this file. Empty is the master cut — the
	// design's own index.html, laid out for nowhere in particular — which is
	// what every design has and most designs only ever have.
	CutKey string `json:"cutKey,omitempty" firestore:"cutKey,omitempty"`

	// Type is DesignExportImage or DesignExportVideo. A carousel may hold both.
	Type string `json:"type" firestore:"type"`

	URL string `json:"url" firestore:"url"`

	// PosterURL is a still for a video export, where one was made. A carousel's
	// image exports have none: they ARE the still.
	PosterURL string `json:"posterUrl,omitempty" firestore:"posterUrl,omitempty"`

	// ThumbURL is a small copy for the strips and chips that draw a 1080px file
	// at ~128px. Optional: nothing breaks without it, the strip just downloads
	// the full file.
	ThumbURL string `json:"thumbUrl,omitempty" firestore:"thumbUrl,omitempty"`

	Width  int `json:"width,omitempty" firestore:"width,omitempty"`
	Height int `json:"height,omitempty" firestore:"height,omitempty"`

	// DurationMs is set on a video export only. Zero on an image is "not a
	// duration", not "a zero-length film" — the same rule the mirror and the
	// attach path already follow.
	DurationMs int `json:"durationMs,omitempty" firestore:"durationMs,omitempty"`

	// SceneID is the scene this file came out of, on a slides design. Kept so a
	// per-slide re-export can find the entry it replaces without counting, and
	// so the editor can say WHICH slide failed rather than "slide 4".
	SceneID string `json:"sceneId,omitempty" firestore:"sceneId,omitempty"`

	Bytes int64 `json:"bytes,omitempty" firestore:"bytes,omitempty"`

	// CreatedAt is when this file landed. Used to decide whether a cut has been
	// re-exported since its document last changed.
	CreatedAt int64 `json:"createdAt,omitempty" firestore:"createdAt,omitempty"`
}

// IsVideo reports whether this export publishes as a video.
func (e DesignExport) IsVideo() bool { return e.Type == DesignExportVideo }

// ToAttachment turns an export into the attachment a post publishes.
//
// ⚠️ The field an attachment carries the URL in depends on its type: an image
// is imageUrl and a video is playUrl, and the publish pipeline reads exactly
// one of them per type (imageURLs / firstVideoURL in publishing/publish.go).
// Writing a video's URL into imageUrl produces a post that publishes nothing
// and says nothing about why.
func (e DesignExport) ToAttachment() ContentAttachment {
	a := ContentAttachment{Type: e.Type, ThumbURL: e.ThumbURL}
	if e.IsVideo() {
		a.PlayURL = e.URL
		// A video's poster is its image side, and Instagram's carousel child
		// for a video needs no image — but the app's strips draw one.
		if e.PosterURL != "" && e.ThumbURL == "" {
			a.ThumbURL = e.PosterURL
		}
	} else {
		a.ImageURL = e.URL
	}
	return a
}

// Cut render states. The same four-word lifecycle the design statuses use, so
// a chip and a design header can be drawn from one vocabulary.
const (
	// DesignCutPending — created, never rendered. The state every cut starts
	// in, because creating cuts is not rendering them.
	DesignCutPending = "pending"
	// DesignCutRendering — a render is in flight for this cut.
	DesignCutRendering = "rendering"
	// DesignCutRendered — rendered, and the document has not changed since.
	DesignCutRendered = "rendered"
	// DesignCutStale — rendered, then edited. The file is real but it is not
	// what the cut says any more.
	DesignCutStale = "stale"
	// DesignCutFailed — the last render of this cut did not produce a file.
	DesignCutFailed = "failed"
)

// DesignCut is one platform's layout of a design.
//
// ── Why a cut is a platform and not an aspect ───────────────────────────────
// Reels, TikTok and Shorts all take 1080x1920 and the renderer ships THREE
// different safe-zone presets for them, because TikTok's action rail is wider
// and each app's caption and CTA furniture sits differently. One shared 9:16
// film could only be laid out to the intersection — the narrowest of the three
// — while a cut per platform uses that platform's own, wider band. So the key
// is the platform, Platforms usually holds exactly one entry, and three cuts
// that merely share a shape is the correct answer rather than a redundancy.
//
// ── What a cut is NOT ───────────────────────────────────────────────────────
// A cut is not where the film lives. It says where a design is LAID OUT; what
// comes out of it is an entry in Exports tagged with this cut's key. The cut
// carries RenderStatus and nothing else about its output.
//
// Design.Format stays what it is: the master cut, index.html, the one the
// studio opens by default.
type DesignCut struct {
	// Key is the platform this cut is for — "instagram", "tiktok",
	// "youtube". It is the join to DesignExport.CutKey and it must never
	// be empty: "" is reserved for the master.
	Key string `json:"key" firestore:"key"`

	// Name is what the chip says: "Instagram Reels", "TikTok".
	Name string `json:"name,omitempty" firestore:"name,omitempty"`

	// Src is the root document inside the project, a SIBLING of index.html —
	// e.g. "cuts/instagram-feed.html".
	//
	// ⚠️ It must be a ROOT-SHAPED document. A <template>-wrapped scene under
	// compositions/ is mounted into index.html via data-composition-src and
	// refuses to render standalone; the renderer says so by name. The renderer
	// enters the named document and reads ITS data-width/data-height, ignoring
	// index.html's — which is the whole reason per-platform cuts need no fork
	// and no new renderer.
	Src string `json:"src" firestore:"src"`

	// The canvas this cut is laid out at, read off its own document exactly as
	// Format is read off index.html's.
	Width  int `json:"width,omitempty" firestore:"width,omitempty"`
	Height int `json:"height,omitempty" firestore:"height,omitempty"`

	// DurationMs is this cut's own length. A 16:9 version is often longer than
	// the vertical, which is why it is here rather than shared with Format.
	DurationMs int `json:"durationMs,omitempty" firestore:"durationMs,omitempty"`

	// Platforms are the destinations this cut serves. Usually one — see the
	// note above on why — but a list, because two destinations can genuinely
	// share a layout (a personal LinkedIn and a LinkedIn page).
	Platforms []Platform `json:"platforms,omitempty" firestore:"platforms,omitempty"`

	// RenderStatus is one of the DesignCut* values above.
	RenderStatus string `json:"renderStatus,omitempty" firestore:"renderStatus,omitempty"`

	// RenderedAt is when this cut last produced a file, and RenderedPrefix the
	// revision it was produced from. The pair is what makes "rendered, then
	// edited" distinguishable from "rendered" — the same trick CheckedPrefix
	// plays for the gate's warnings, and for the same reason: a timestamp alone
	// cannot tell the two apart across an edit.
	RenderedAt     int64  `json:"renderedAt,omitempty" firestore:"renderedAt,omitempty"`
	RenderedPrefix string `json:"renderedPrefix,omitempty" firestore:"renderedPrefix,omitempty"`

	// CheckWarnings is what the safe-zone gate said about this cut, by name.
	// A failing cut is WARNED ABOUT, never blocked: the renderer treats it as a
	// warning, and a decorative shape inside the band is no reason to refuse
	// somebody's export.
	CheckWarnings []string `json:"checkWarnings,omitempty" firestore:"checkWarnings,omitempty"`

	// ThumbURL is a real frame of this cut's own film, written by
	// `snapshot <cut> --frames 1` — which costs no render. Without it a chip
	// can only show an aspect-ratio icon.
	ThumbURL string `json:"thumbUrl,omitempty" firestore:"thumbUrl,omitempty"`

	CreatedAt int64 `json:"createdAt,omitempty" firestore:"createdAt,omitempty"`
	UpdatedAt int64 `json:"updatedAt,omitempty" firestore:"updatedAt,omitempty"`
}

// ExportsForCut returns a design's exports for one cut, sorted by Index.
//
// ⚠️ SORTED HERE, not trusted from the document. Exports are appended as
// renders land and a retried slide lands after its successors, so document
// order is finish order and publish order is Index order. A carousel built
// from the wrong one is published in the wrong order, which is invisible until
// someone looks at the post.
//
// An empty cutKey asks for the master's exports, which is what a design with no
// cuts has.
func (d *Design) ExportsForCut(cutKey string) []DesignExport {
	if d == nil || len(d.Exports) == 0 {
		return nil
	}
	var out []DesignExport
	for _, e := range d.Exports {
		if e.CutKey == cutKey {
			out = append(out, e)
		}
	}
	// nil, not an empty slice. Callers branch on "did this cut produce
	// anything" and `len(x) == 0` is not the only test they make: an empty
	// non-nil slice marshals to `[]` and would write an EMPTY attachments
	// array onto a post, clearing the film instead of leaving it alone.
	sortExportsByIndex(out)
	return out
}

// CutForPlatform returns the cut that serves a platform, or nil when the
// master film does.
//
// Checked against Platforms and not against Key, even though the key IS a
// platform: a cut may serve two destinations, and a design whose cut keys were
// written by an older build should still route by what the cut says it serves.
func (d *Design) CutForPlatform(platform Platform) *DesignCut {
	if d == nil {
		return nil
	}
	for i := range d.Cuts {
		for _, p := range d.Cuts[i].Platforms {
			if p == platform {
				return &d.Cuts[i]
			}
		}
	}
	return nil
}

// CutByKey finds a cut by its key. Returns nil for the master ("") and for a
// key no cut carries — a studio-render/done naming a cut that was deleted while
// its render was in flight, which must land somewhere rather than 500.
func (d *Design) CutByKey(key string) *DesignCut {
	if d == nil || key == "" {
		return nil
	}
	for i := range d.Cuts {
		if d.Cuts[i].Key == key {
			return &d.Cuts[i]
		}
	}
	return nil
}

// sortExportsByIndex is an insertion sort, which is the right one here: the
// slices are at most ten long and very nearly sorted already.
func sortExportsByIndex(xs []DesignExport) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j].Index < xs[j-1].Index; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// ─── The canvas a design for a post is laid out on ───────────────────────────

// Canvas sizes, as the web derives them. 1080 on the short edge, the long edge
// from the format's first aspect ratio — canonicalSize in media-spec.ts.
const (
	canvasSquareW, canvasSquareH       = 1080, 1080
	canvasPortraitW, canvasPortraitH   = 1080, 1920
	canvasLandscapeW, canvasLandscapeH = 1920, 1080
)

// CanvasForContentFormat is the canvas a design made for this post should be
// laid out on.
//
// ⚠️ IT TRAVELS WITH DesignKindForContentFormat AND MUST AGREE WITH IT. The
// kind says a carousel is slides; this says a carousel is square. Deriving one
// without the other is how a carousel ends up laid out on a reel's canvas —
// which Instagram crops, and which the studio then shows as a 9:16 carousel
// nobody asked for. That is not hypothetical: it is what the first dev run of
// the server-side kind derivation produced, because only the kind was derived
// and the canvas kept its 1080x1920 default.
//
// Mirrors canonicalSize in trendly-brands/components/contents/detail/media-spec.ts:
// 1080 on the short edge, the long edge from the format's first aspect ratio.
// The two are tested against each other rather than merely commented.
//
// ok is false for a format with no media of its own (text, live) and for one
// this build does not know — the caller keeps its own default rather than
// being handed a guess.
func CanvasForContentFormat(f ContentFormat) (width, height int, ok bool) {
	switch f {
	case ContentFormatPost, ContentFormatCarousel:
		return canvasSquareW, canvasSquareH, true // 1:1
	case ContentFormatReel, ContentFormatStory:
		return canvasPortraitW, canvasPortraitH, true // 9:16
	case ContentFormatVideo:
		return canvasLandscapeW, canvasLandscapeH, true // 16:9
	default:
		return 0, 0, false
	}
}
