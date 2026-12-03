package tools

// search_voices — find the voice a film should speak in.
//
// ── The bug this exists for ─────────────────────────────────────────────
// A talking photo (data-media="avatar") speaks in whatever
// data-media-voice says, and that attribute took "a language or a HeyGen
// voice id". A language is NOT a voice: HeyGen answers one with the first
// voice in it, which is a particular woman — so every talking photo, of
// whoever, spoke as her. And "a voice id" was a field nothing could fill,
// because the catalogue was never in front of the model.
//
// So the catalogue is a tool rather than a list. Nothing about which voices
// exist is written down in this repository: HeyGen holds thousands and
// retires them, and a hardcoded shortlist would be wrong within a release.
// The search takes words — "warm deep indian", "bright and upbeat" — and
// returns them by relevance, which is exactly the shape of the question
// ("what would this person sound like") and not the shape of a list.
//
// The voice id it hands back goes straight into data-media-voice, on an
// avatar or on a voiceover. The render worker passes an id through untouched
// (services/render-worker/src/voices.ts), so a voice chosen here is the
// voice that speaks.

import (
	"context"
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/pkg/heygen"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

func searchVoices() Registered {
	return Registered{
		Tool: openrouter.NewFunctionTool(
			"search_voices",
			"Search HeyGen's voice catalogue for the voice a film should speak in, and get its voice id. "+
				"Call this BEFORE writing data-media-voice on an avatar (a talking photo) or a voiceover: "+
				"without an id the clip is read by whatever voice HeyGen lists first in that language, which "+
				"is one particular woman — so a man in a photograph comes out speaking as her. "+
				"Describe the voice in words ('warm deep indian', 'bright upbeat young woman') and pick from "+
				"what comes back; each result carries a preview you can offer the user. "+
				"An empty result means the words were too specific, not that there is no voice — search again with fewer.",
			openrouter.ObjectSchema(map[string]any{
				"query": openrouter.StringProp(
					"What the voice should sound like, in plain words — searched over voice names and descriptions, " +
						"best match first. Two or three descriptive words work better than a sentence: " +
						"'warm deep indian', 'calm scholarly', 'bright social media'."),
				"gender": openrouter.EnumProp(
					"The register. Set this whenever you know who is speaking — it is the one filter that stops a "+
						"man being voiced by a woman.", []string{"male", "female"}),
				"age": openrouter.StringProp(
					"Any of young, middle_aged, old — comma-separated to accept several."),
				"tags": openrouter.StringProp(
					"The catalogue's own descriptors, comma-separated, e.g. 'Calm,Deep'. Any one matching counts. " +
						"Prefer query unless you are repeating a tag you saw on an earlier result."),
				"language": openrouter.StringProp(
					"A language CODE such as en or hi — never a name ('English' is rejected). Leave it out " +
						"for English, and put an accent in query ('indian', 'scottish') instead."),
				"locale": openrouter.StringProp(
					"A BCP-47 locale such as en-IN or es-MX. Only with language set."),
				"limit": openrouter.NumberProp("How many voices to return (default 6, max 50)."),
			}, nil),
		),
		Handler: func(ctx context.Context, brandID string, args map[string]any) (any, error) {
			if heygen.APIKey() == "" {
				return nil, fmt.Errorf("voice search is not configured in this environment")
			}
			search := heygen.VoiceSearch{
				Query:    argStr(args, "query"),
				Gender:   argStr(args, "gender"),
				Age:      argStr(args, "age"),
				Tags:     argStr(args, "tags"),
				Language: argStr(args, "language"),
				Locale:   argStr(args, "locale"),
				Limit:    argInt(args, "limit", 6),
			}
			voices, err := heygen.SearchVoices(ctx, search)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"count":  len(voices),
				"voices": voiceRows(voices),
				"note": "Put the voice_id you choose in data-media-voice. " +
					"An empty list means the description was too narrow — drop a word and search again.",
			}, nil
		},
	}
}

// voiceRows flattens voices for a model to read.
//
// Only fields that are set, for the same reason mediaRows does it: a search
// result is read in full on the turn it is called, and empty keys are tokens
// spent saying nothing.
//
// PENDING and FAILED voices are dropped. They belong to a workspace's own
// clones rather than the public catalogue, but the filter costs one line and
// a voice that cannot speak must never be offered as one that can.
func voiceRows(voices []heygen.Voice) []map[string]any {
	out := make([]map[string]any, 0, len(voices))
	for _, v := range voices {
		if v.Status != "" && !strings.EqualFold(v.Status, "ACTIVE") {
			continue
		}
		row := map[string]any{"voice_id": v.VoiceID, "name": v.Name}
		for k, s := range map[string]string{
			"gender": v.Gender, "locale": v.Locale, "language": v.Language,
			"preview": v.PreviewURL,
		} {
			if s != "" {
				row[k] = s
			}
		}
		if len(v.Tags) > 0 {
			row["tags"] = v.Tags
		}
		out = append(out, row)
	}
	return out
}
