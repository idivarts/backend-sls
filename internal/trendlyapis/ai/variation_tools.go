package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// Writing per-platform variations from the content chat.
//
// Variations have existed, and published, for a while: EffectiveForPlatform
// merges generic ⊕ variation per destination, scheduled posts included. What
// never existed was a way to FILL them. Every variation was typed by hand, one
// tab at a time, and this chat's only write tool was update_script — so a model
// that could SEE all five variations in its context (they ride the content
// brief) could not touch one of them. "Write this for everywhere it's going"
// was five manual tabs instead of one turn.
//
// Built the way update_script is built, including scriptLocked and the
// jsonResult convention, because the two tools write to the same content and a
// user who cannot edit a scheduled post from the editor must not be able to
// edit it from the chat either.
//
// ── Why the tool enforces the rules and the prompt does not ─────────────────
// Every refusal below is something a model gets wrong confidently: a caption
// four hundred characters over Instagram's limit, a variation for a platform
// the post is not going to, a YouTube title on the Instagram document. A prompt
// line asking it not to is advice; a refusal that names the limit and the
// actual length is a fix it can apply in one more turn. The limits themselves
// live in trendlymodels.PlatformFormats, beside the content-format matrix.
const toolWriteVariations = "write_variations"

// variationWriteEntry is one platform's worth of a write_variations call.
//
// The shared fields are POINTERS on purpose: nil means "not given, keep
// inheriting from the generic post", which is the distinction the whole
// override model rests on. A plain string could not tell "leave LinkedIn's
// hashtags alone" apart from "LinkedIn gets no hashtags" — and those two write
// different documents.
type variationWriteEntry struct {
	Platform        string         `json:"platform"`
	Caption         *string        `json:"caption"`
	Hashtags        *string        `json:"hashtags"`
	PlatformOptions map[string]any `json:"platformOptions"`
}

type writeVariationsArgs struct {
	Variations []variationWriteEntry `json:"variations"`
}

// variationPlatformOrder exists only so the generated brief below is
// deterministic. It is not a source of truth about anything — which platforms a
// piece may target is FormatPlatformSupport's business.
var variationPlatformOrder = []trendlymodels.Platform{
	trendlymodels.PlatformInstagram,
	trendlymodels.PlatformFacebook,
	trendlymodels.PlatformLinkedIn,
	trendlymodels.PlatformTwitter,
	trendlymodels.PlatformYouTube,
	trendlymodels.PlatformReddit,
}

// captionLimitsLine renders the caption caps as one compact line.
//
// GENERATED from the table rather than typed into the description, so the tool
// can never advertise a limit it then refuses on. Worth the ~30 tokens it costs
// every turn: without it the model's first attempt on YouTube or X is a guess,
// and a guess costs a full round trip plus a refusal the user watches happen.
func captionLimitsLine() string {
	parts := make([]string, 0, len(variationPlatformOrder))
	for _, p := range variationPlatformOrder {
		f, ok := trendlymodels.FormatFactsForPlatform(p)
		if !ok {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %d (%s)", p, f.CaptionMaxLen, strings.ToLower(f.CaptionLabel)))
	}
	return strings.Join(parts, " · ")
}

// platformOptionsLine renders which option keys belong to which platform, with
// the required ones marked. Same reasoning as captionLimitsLine: a rejected key
// is a wasted turn, and the prefix on a key ("youtubeTitle") tells the model
// nothing about whether it is allowed on the document it is writing.
func platformOptionsLine() string {
	var out []string
	for _, p := range variationPlatformOrder {
		fields := trendlymodels.PlatformOptionFieldsByPlatform[p]
		if len(fields) == 0 {
			continue
		}
		keys := make([]string, 0, len(fields))
		for _, f := range fields {
			k := f.Key
			if f.Required {
				k += "*"
			}
			keys = append(keys, k)
		}
		out = append(out, p+": "+strings.Join(keys, ", "))
	}
	return strings.Join(out, "; ")
}

func variationServerTools() []openrouter.Tool {
	return []openrouter.Tool{
		openrouter.NewFunctionTool(
			toolWriteVariations,
			"Write the per-platform variations of this post — the tailored caption, hashtags "+
				"and platform-specific options that actually publish to each platform. A field "+
				"you leave out keeps inheriting from the generic post, which is the point: only "+
				"write what is genuinely different for that platform.\n"+
				"SEND EVERY PLATFORM IN ONE CALL, as one array. Do not call this once per "+
				"platform — one call writes them all and reports per platform what landed.\n"+
				"Caption caps (characters, by platform): "+captionLimitsLine()+". A caption over "+
				"the cap is refused, not truncated — write to the cap.\n"+
				"platformOptions is a flat bag; only that platform's own keys are accepted "+
				"(* = required for a valid publish): "+platformOptionsLine()+".\n"+
				"Only platforms this post actually targets can be written, and only if they "+
				"support its format.",
			map[string]any{
				"type": "object",
				"properties": map[string]any{
					"variations": map[string]any{
						"type": "array",
						"description": "One entry per platform. Include every platform you are writing " +
							"for in this single array.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"platform": openrouter.StringProp(
									"Platform key: instagram, facebook, linkedin, twitter, youtube or reddit.",
								),
								"caption": openrouter.StringProp(
									"The caption/body for THIS platform. Omit to keep inheriting the generic caption.",
								),
								"hashtags": openrouter.StringProp(
									"Hashtags for THIS platform. Omit to inherit; send an empty string to " +
										"deliberately publish none there (e.g. LinkedIn, Reddit).",
								),
								"platformOptions": map[string]any{
									"type": "object",
									"description": "Platform-specific extras, by key — e.g. {\"youtubeTitle\": \"…\"} " +
										"or {\"redditSubreddit\": \"startups\"}. Only this platform's keys.",
								},
							},
							"required": []string{"platform"},
						},
					},
				},
				"required": []string{"variations"},
			},
		),
	}
}

// ─── The decision layer ──────────────────────────────────────────────────────

// variationPlan is what the tool decided about ONE entry before anything is
// written. Separated from the write so every rule above is a pure function:
// the Firestore write needs a database, the decisions do not, and the
// decisions are where the bugs are.
type variationPlan struct {
	// Raw is what the model sent, for naming it back in a refusal — a model
	// told "unknown platform" without being told WHICH one cannot fix it.
	Raw string
	// Platform is the normalised key, "" when the entry was refused outright.
	Platform string
	// Fields is the nested document payload for UpsertContentVariation.
	Fields map[string]any
	// Overridden is the shared-field names to flag. A subset of Fields' keys:
	// platformOptions is never an override, it only ever lives on a variation.
	Overridden []string
	// Options are the accepted option keys, for the report.
	Options []string
	// Notes are field-level refusals. The rest of the entry still lands — a
	// model that got the caption wrong should not lose the hashtags with it.
	Notes []string
	// Refusal, when set, means nothing at all is written for this entry.
	Refusal string
}

// writable reports whether this plan has anything to write.
func (p variationPlan) writable() bool {
	return p.Refusal == "" && len(p.Fields) > 0
}

// planVariationWrites decides every entry of one call.
//
// Takes the content's format and targeted platforms rather than the Content
// itself so the rules are testable without a database, and returns one plan per
// entry in the order they arrived — the report is read beside the call that
// produced it.
func planVariationWrites(format string, targets []trendlymodels.Platform, entries []variationWriteEntry) []variationPlan {
	// Normalised because a document written before the platform keys were
	// canonicalised still holds "Instagram", and comparing a normalised entry
	// against a legacy target would refuse a platform the post really does
	// target — a refusal the user cannot act on because the app shows the
	// platform as selected.
	allowed := map[trendlymodels.Platform]bool{}
	for _, p := range trendlymodels.NormalizePlatforms(targets) {
		allowed[p] = true
	}

	seen := map[string]bool{}
	out := make([]variationPlan, 0, len(entries))
	for _, e := range entries {
		plan := planVariationWrite(format, allowed, e)
		// A platform listed twice in one call: the second write would silently
		// overwrite the first, so the model is told instead of being left to
		// wonder which of its two captions is live.
		if plan.Platform != "" {
			if seen[plan.Platform] {
				// Fields are cleared rather than the plan rebuilt, so any notes
				// about this entry survive into the report beside the refusal.
				plan.Fields = nil
				plan.Overridden = nil
				plan.Options = nil
				plan.Refusal = fmt.Sprintf("%s is listed twice in this call — send one entry per platform, "+
					"with everything that platform needs in it", plan.Platform)
			} else {
				seen[plan.Platform] = true
			}
		}
		out = append(out, plan)
	}
	return out
}

func planVariationWrite(format string, allowed map[trendlymodels.Platform]bool, e variationWriteEntry) variationPlan {
	plan := variationPlan{Raw: strings.TrimSpace(e.Platform)}

	platform, ok := trendlymodels.NormalizePlatform(e.Platform)
	if !ok {
		plan.Refusal = fmt.Sprintf("%q is not a platform Trendly can publish to. Valid keys: %s",
			plan.Raw, strings.Join(variationPlatformOrder, ", "))
		return plan
	}
	plan.Platform = platform

	// A variation for somewhere the post is not going is a document nobody
	// reads: the publish resolver walks the content's destinations, so an
	// untargeted variation is invisible work the model will report as done.
	if !allowed[platform] {
		if len(allowed) == 0 {
			plan.Refusal = "this post targets no platforms yet, so there is nothing to tailor — " +
				"ask the user which platforms it is going out on first"
			return plan
		}
		plan.Refusal = fmt.Sprintf("this post does not target %s. It targets: %s", platform,
			strings.Join(sortedPlatformKeys(allowed), ", "))
		return plan
	}

	// The format gate, from the one matrix that owns it. A reel variation for
	// Reddit would publish nowhere and the refusal would come from the
	// platform's API at post time, hours after the chat said it was handled.
	if format != "" && !trendlymodels.IsFormatPlatformCompatible(format, platform) {
		plan.Refusal = fmt.Sprintf("%s does not support this post's format (%s)", platform, format)
		return plan
	}

	fields := map[string]any{}

	if e.Caption != nil {
		caption := strings.TrimSpace(*e.Caption)
		limit := trendlymodels.CaptionLimitFor(platform)
		switch {
		case caption == "":
			// An empty caption override publishes an empty caption — it does
			// NOT fall back to the generic one. Dropped rather than written,
			// because a model sending "" almost always means "nothing to add
			// here", and that is spelled by leaving the field out.
			plan.Notes = append(plan.Notes,
				"caption was empty and was not written — leave it out to keep inheriting the generic caption")
		case limit > 0 && captionLength(caption) > limit:
			plan.Notes = append(plan.Notes, fmt.Sprintf(
				"caption not written: %d characters, and %s accepts %d — send this platform's caption again, cut to the limit",
				captionLength(caption), platform, limit))
		default:
			fields[trendlymodels.VariationFieldCaption] = caption
			plan.Overridden = append(plan.Overridden, trendlymodels.VariationFieldCaption)
		}
	}

	if e.Hashtags != nil {
		// Unlike a caption, an EMPTY hashtags override is meaningful and kept:
		// "no hashtags on LinkedIn" is a real editorial decision, and the only
		// way to express it is an override that holds nothing.
		fields[trendlymodels.VariationFieldHashtags] = strings.TrimSpace(*e.Hashtags)
		plan.Overridden = append(plan.Overridden, trendlymodels.VariationFieldHashtags)
	}

	if len(e.PlatformOptions) > 0 {
		opts, notes := planPlatformOptions(platform, e.PlatformOptions)
		plan.Notes = append(plan.Notes, notes...)
		if len(opts) > 0 {
			fields["platformOptions"] = opts
			plan.Options = sortedKeysOf(opts)
		}
	}

	if len(fields) == 0 {
		// Two different mistakes, and a model cannot fix the first if it is
		// told the second: an entry that named a platform and nothing else is
		// an empty call, while an entry whose every field was dropped already
		// has notes saying which and why.
		if len(plan.Notes) == 0 {
			plan.Refusal = fmt.Sprintf("no fields given for %s — send a caption, hashtags or platformOptions, "+
				"or leave the platform out to keep it inheriting the generic post", platform)
		} else {
			plan.Refusal = fmt.Sprintf("nothing could be written for %s", platform)
		}
		return plan
	}
	plan.Fields = fields
	return plan
}

// planPlatformOptions filters an options bag down to the keys that belong to
// the platform and hold the right kind of value, returning a note for each key
// it drops.
//
// The kind check is not pedantry: ContentPlatformOptions declares twitterThread
// as a []string, and a plain string written there makes DataTo fail for the
// WHOLE variation document. The publish resolver then sees no variation and
// publishes the generic post to that platform — no error anywhere, just the
// wrong post.
func planPlatformOptions(platform trendlymodels.Platform, in map[string]any) (map[string]any, []string) {
	out := map[string]any{}
	var notes []string

	for _, key := range sortedKeysOf(in) {
		value := in[key]
		field, ok := trendlymodels.PlatformOptionFieldFor(platform, key)
		if !ok {
			notes = append(notes, fmt.Sprintf("%s is not a %s option and was dropped. %s accepts: %s",
				key, platform, platform, strings.Join(trendlymodels.PlatformOptionKeysFor(platform), ", ")))
			continue
		}
		cleaned, err := coerceOptionValue(field, value)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %s", key, err.Error()))
			continue
		}
		if cleaned == nil {
			continue
		}
		out[key] = cleaned
	}
	return out, notes
}

// coerceOptionValue checks one option value against its declared kind. A nil
// result with no error means "nothing worth writing" (an empty string, an empty
// list) — dropped silently, because an empty option is the same as an absent
// one and saying so for each would bury the notes that matter.
func coerceOptionValue(field trendlymodels.PlatformOptionField, value any) (any, error) {
	switch field.Kind {
	case trendlymodels.PlatformOptionBool:
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("expects true or false")
		}
		return b, nil

	case trendlymodels.PlatformOptionStrings:
		raw, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("expects a list of strings")
		}
		list := make([]string, 0, len(raw))
		for i, item := range raw {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("entry %d is not text", i+1)
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if field.MaxLen > 0 && captionLength(s) > field.MaxLen {
				return nil, fmt.Errorf("entry %d is %d characters and the limit is %d",
					i+1, captionLength(s), field.MaxLen)
			}
			list = append(list, s)
		}
		if len(list) == 0 {
			return nil, nil
		}
		return list, nil

	default:
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("expects text")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		if field.MaxLen > 0 && captionLength(s) > field.MaxLen {
			return nil, fmt.Errorf("is %d characters and %d is the limit", captionLength(s), field.MaxLen)
		}
		return s, nil
	}
}

// captionLength counts CHARACTERS, not bytes.
//
// len() on a Go string is bytes, and every platform's cap is characters. A
// Hindi or Marathi caption is ~3 bytes per character, so a byte count refuses a
// perfectly valid 800-character Devanagari caption as "2,400 over the limit" —
// against brands whose captions are most likely to be non-Latin. (Platforms
// that count graphemes rather than code points will still disagree slightly
// about emoji; erring low is the safe direction, because the tool refuses
// rather than truncates.)
func captionLength(s string) int { return utf8.RuneCountInString(s) }

func sortedPlatformKeys(set map[trendlymodels.Platform]bool) []string {
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func sortedKeysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ─── The tool ────────────────────────────────────────────────────────────────

func runWriteVariations(ctx context.Context, brandID, contentID, arguments string) (string, error) {
	if contentID == "" {
		return jsonResult(map[string]any{"ok": false, "error": "no content in context"}), nil
	}
	content, err := trendlymodels.GetContent(brandID, contentID)
	if err != nil || content == nil {
		return jsonResult(map[string]any{"ok": false, "error": "content not found"}), nil
	}
	// The same lock update_script honours, and for the same reason: a
	// scheduled or published post is read-only in the app, and a variation
	// rewritten from the chat would change what goes out — or what already
	// went out — with nothing on screen to say so.
	if scriptLocked(content.Status) {
		return jsonResult(map[string]any{
			"ok": false,
			"error": "this content is " + content.Status +
				" and is read-only. Tell the user it must be unscheduled before its variations can change.",
		}), nil
	}

	var a writeVariationsArgs
	if err := json.Unmarshal([]byte(arguments), &a); err != nil {
		return jsonResult(map[string]any{"ok": false, "error": "could not parse arguments"}), nil
	}
	if len(a.Variations) == 0 {
		return jsonResult(map[string]any{
			"ok":    false,
			"error": "no variations given: send one entry per platform, all in the `variations` array",
		}), nil
	}

	plans := planVariationWrites(content.ContentFormat, content.Platforms, a.Variations)

	var wrote []map[string]any
	var refused []map[string]any
	for _, plan := range plans {
		if !plan.writable() {
			entry := map[string]any{"platform": plan.Platform, "reason": plan.Refusal}
			if plan.Platform == "" {
				entry["platform"] = plan.Raw
			}
			if len(plan.Notes) > 0 {
				entry["notes"] = plan.Notes
			}
			refused = append(refused, entry)
			continue
		}
		// Written one platform at a time, and a failure refuses only that
		// platform. Partial success is the right answer here: a model that got
		// four of five right should not lose the four to the fifth.
		// The generic bag goes with it. A variation that holds any options at
		// all replaces the content's whole bag at publish time, so writing
		// only a youtubeTitle would drop the privacy and playlist the user
		// picked on the post itself — see seedVariationOptions.
		if err := trendlymodels.UpsertContentVariation(
			ctx, brandID, contentID, plan.Platform, plan.Fields, plan.Overridden,
			trendlymodels.PlatformOptionsToMap(content.PlatformOptions),
		); err != nil {
			// Reported, not returned. update_script hands a write failure back
			// as a hard error because it has one document to write; here a
			// returned error would abandon the platforms still in the loop, and
			// the user would be told nothing was done when four of five were.
			refused = append(refused, map[string]any{
				"platform": plan.Platform,
				"reason":   "could not be saved: " + err.Error(),
			})
			continue
		}
		entry := map[string]any{
			"platform": plan.Platform,
			"wrote":    sortedKeysOf(plan.Fields),
		}
		if len(plan.Overridden) > 0 {
			entry["overriddenFields"] = plan.Overridden
		}
		if len(plan.Options) > 0 {
			entry["platformOptions"] = plan.Options
		}
		if len(plan.Notes) > 0 {
			entry["notes"] = plan.Notes
		}
		wrote = append(wrote, entry)
	}

	out := map[string]any{
		"ok":        len(wrote) > 0,
		"contentId": contentID,
		"message":   variationWriteSummary(wrote, refused),
	}
	if len(wrote) > 0 {
		out["written"] = wrote
	}
	if len(refused) > 0 {
		out["refused"] = refused
	}
	return jsonResult(out), nil
}

// variationWriteSummary is the one line the model reads first. It names the
// platforms rather than counting them, because the next thing it has to do is
// tell the user which platforms were written — and a count cannot be repeated
// to a user who wants to know whether LinkedIn got its own copy.
func variationWriteSummary(wrote, refused []map[string]any) string {
	names := func(rows []map[string]any) string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			if p, ok := r["platform"].(string); ok && p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, ", ")
	}
	switch {
	case len(wrote) > 0 && len(refused) > 0:
		return fmt.Sprintf("Wrote %s. Refused %s — see `refused` for why.", names(wrote), names(refused))
	case len(wrote) > 0:
		return fmt.Sprintf("Wrote %s. They are live in the user's variation tabs.", names(wrote))
	default:
		return fmt.Sprintf("Nothing was written. Refused %s — see `refused` for why.", names(refused))
	}
}
