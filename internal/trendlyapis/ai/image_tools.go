package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mediagen"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// moduleContent / moduleChat are the conversation modules in which the AI chat
// (AIChatPanel) can both see images (vision input) and produce them. Image
// generation is offered on the content-creation surfaces (content detail +
// calendar); the text-workflow modules (onboarding, strategy) deliberately do
// not get the generate_image tool so they stay focused.
// moduleContent is the content-detail chat module (moduleCalendar lives in
// calendar_tools.go). Both unlock image generation.
const moduleContent = "content"

const toolGenerateImage = "generate_image"

// moduleHasImageGen reports whether a module's chat may call generate_image.
func moduleHasImageGen(module string) bool {
	return module == moduleContent || module == moduleCalendar
}

// imageGenServerTools is the chat-side image tool, attached to content/calendar
// conversations. The model calls it to create or edit an image; the backend
// generates + uploads to S3 and returns the resulting URLs both as the tool
// result (so the model can keep talking about them) and to the caller (so they
// land on the assistant message's Images).
func imageGenServerTools() []openrouter.Tool {
	return []openrouter.Tool{
		openrouter.NewFunctionTool(
			toolGenerateImage,
			"Generate or edit an image for the user. Call this when the user asks you to "+
				"create, generate, draw, design, or edit an image/visual/graphic. Provide a "+
				"detailed visual prompt. To EDIT or transform an existing image (one the user "+
				"attached this turn, or an image already on the content), pass its URL(s) in "+
				"inputImages for image-to-image. Do NOT call this for non-visual requests.",
			openrouter.ObjectSchema(map[string]any{
				"prompt": openrouter.StringProp("A detailed description of the image to generate or the edit to apply."),
				"aspectRatio": openrouter.EnumProp(
					"Aspect ratio of the image.",
					[]string{"1:1", "4:5", "16:9", "9:16"},
				),
				"inputImages": openrouter.ArrayProp(
					"Optional URLs of base/reference images to edit or build from (image-to-image). "+
						"Use URLs the user attached this turn or image URLs from the content context.",
					openrouter.StringProp("An https image URL."),
				),
			}, []string{"prompt"}),
		),
	}
}

type generateImageArgs struct {
	Prompt      string   `json:"prompt"`
	AspectRatio string   `json:"aspectRatio"`
	InputImages []string `json:"inputImages"`
}

// runChatImageTool executes a generate_image call inside the chat agentic loop.
// It returns the JSON tool result fed back to the model, the resulting image
// URLs (to attach to the assistant message), and any hard error. Plan/token
// gating is enforced here (STANDING RULE — backend gate), and an upgrade_required
// frame is pushed to the client so the UI can react in-context; the tool result
// also tells the model so it can explain to the user.
func runChatImageTool(ctx context.Context, brandID, orgID, contentID, connID, convID, requestedModel, arguments string) (string, []string, error) {
	var a generateImageArgs
	if arguments != "" {
		if err := json.Unmarshal([]byte(arguments), &a); err != nil {
			return jsonResult(map[string]any{"ok": false, "error": "could not parse arguments"}), nil, nil
		}
	}
	prompt := strings.TrimSpace(a.Prompt)
	if prompt == "" {
		return jsonResult(map[string]any{"ok": false, "error": "prompt is required"}), nil, nil
	}
	// Fold the brand's imagery style (mood, treatment, palette) and its "avoid"
	// list into the prompt so generated visuals stay on-brand.
	prompt = designSystemImageryGuidance(loadDesignSystem(brandID), prompt)

	// Premium gate: image generation needs a plan that unlocks an image model.
	model, locked := pickModel(ctx, brandID, openrouter.TaskImage, requestedModel)
	if locked {
		wsSend(connID, map[string]any{
			"type":           "upgrade_required",
			"conversationId": convID,
			"task":           string(openrouter.TaskImage),
		})
		return jsonResult(map[string]any{
			"ok":    false,
			"error": "image generation needs a higher plan; tell the user to upgrade to generate images",
		}), nil, nil
	}
	if aiTokensExhausted(orgID) {
		wsSend(connID, map[string]any{
			"type":           "upgrade_required",
			"reason":         "tokens_exhausted",
			"conversationId": convID,
			"task":           string(openrouter.TaskImage),
		})
		return jsonResult(map[string]any{
			"ok":    false,
			"error": "the brand is out of AI tokens this month; tell the user to upgrade or add a top-up",
		}), nil, nil
	}

	// Heartbeat before the slow, silent image-gen call: it lets the client show
	// "generating an image…" and keeps its streaming watchdog from tripping
	// during the gap (no token deltas flow while the image renders).
	wsSend(connID, map[string]any{
		"type":           "image_status",
		"conversationId": convID,
		"state":          "generating",
	})

	// Through the mediagen seam rather than straight at the provider. Plan
	// gating and model choice above are unchanged — what moves is only WHERE
	// the call goes, so the seam is proven by an existing, exercised path
	// before anything new depends on it.
	inputs := cleanStrings(a.InputImages)
	// Some stock licences forbid their photos being used as model input. The
	// seam refuses them anyway, but refusing HERE is what lets the model tell
	// the user what to do instead rather than reporting a generation failure.
	if bad, why := mediagen.RestrictedRefs(inputs); bad {
		return jsonResult(map[string]any{
			"ok":    false,
			"error": why + " Tell the user this, and offer to generate the image from the prompt alone instead.",
		}), nil, nil
	}
	refs := make([]mediagen.AssetRef, 0, len(inputs))
	for _, u := range inputs {
		refs = append(refs, mediagen.AssetRef{URL: u})
	}
	res, err := mediagen.Submit(ctx, "openrouter", mediagen.Spec{
		Kind:        mediagen.KindImage,
		ModelID:     model,
		Prompt:      prompt,
		AspectRatio: a.AspectRatio,
		ImageRefs:   refs,
		Count:       1,
	})
	if err != nil {
		// A licence refusal is not a failure to report as one: it has a cause
		// the user can act on, and no error should be surfaced to support.
		if errors.Is(err, mediagen.ErrRestrictedRef) {
			return jsonResult(map[string]any{
				"ok":    false,
				"error": err.Error() + "; tell the user and offer to generate from the prompt alone",
			}), nil, nil
		}
		return jsonResult(map[string]any{"ok": false, "error": "image generation failed: " + err.Error()}), nil, err
	}
	if res.Status == mediagen.StatusFailed {
		return jsonResult(map[string]any{"ok": false, "error": "image generation failed: " + res.Error}), nil, nil
	}
	if res.Usage != nil {
		meterAIUsage(orgID, &openrouter.Usage{Cost: res.Usage.CostUSD})
	}

	var urls []string
	for _, asset := range res.Assets {
		if s3url, uerr := hostAsset(asset.URL, brandID); uerr == nil && s3url != "" {
			urls = append(urls, s3url)
			// Into the brand's library as well as onto this post. An image
			// generated while editing one content is reusable in another, and
			// it is only reusable if something recorded it.
			recordLibraryAsset(ctx, brandID, &trendlymodels.Asset{
				Kind:            trendlymodels.AssetKindImage,
				Source:          trendlymodels.AssetSourceGenerated,
				URL:             s3url,
				MimeType:        asset.MimeType,
				Title:           prompt,
				Provider:        "openrouter",
				OriginContentID: contentID,
			})
		}
	}
	if len(urls) == 0 {
		return jsonResult(map[string]any{"ok": false, "error": "image upload failed"}), nil, nil
	}

	// A generated image used to be wrapped in a design document and dropped
	// onto the content's canvas, so it landed in the design lane and could be
	// captioned or restyled. There is no content-scoped canvas any more: a
	// film is written in Design Studio, from its own media panel. So the
	// image goes where it is still useful — the chat, and the brand's media
	// library, which is what makes it reachable from any post afterwards.

	// Push the images to the client immediately so the assistant bubble can show
	// them before the committed Firestore doc syncs.
	wsSend(connID, map[string]any{
		"type":           "chat_image",
		"conversationId": convID,
		"images":         urls,
	})

	note := fmt.Sprintf(
		"%d image(s) generated and shown to the user, and filed in the brand's "+
			"media library; reference them naturally in your reply.", len(urls))
	return jsonResult(map[string]any{
		"ok":     true,
		"images": urls,
		"note":   note,
	}), urls, nil
}

// hostAsset copies a provider's asset to our own storage and returns OUR url.
//
// Every driver's output goes through here, and that is deliberate: a provider
// URL is typically signed and expires within the hour, so a design that still
// points at one cannot be re-rendered next week. Hosting is also the one
// decision that must be identical for every provider, which is why the drivers
// return "where the bytes are right now" and nothing more.
//
// It takes both a plain URL and a data: URI, because providers differ on which
// they hand back and callers should not have to care.
// The optional origin travels with the bytes into the media library, so a
// generated image is findable afterwards by what it was asked to be.
func hostAsset(src, brandID string, origin ...*trendlymodels.AssetOrigin) (string, error) {
	const dataPNG = "data:image/png;base64,"
	if strings.HasPrefix(src, dataPNG) {
		return uploadBase64Image(strings.TrimPrefix(src, dataPNG), brandID, origin...)
	}
	if src == "" {
		return "", nil
	}
	return uploadFromURL(src, brandID, origin...)
}

// recordLibraryAsset files a generated image in the brand's media library.
//
// Never allowed to fail the thing that produced it: the image is already paid
// for, so losing a library row is the smaller harm. Deduplicated by URL inside
// RecordAsset.
func recordLibraryAsset(ctx context.Context, brandID string, a *trendlymodels.Asset) {
	if a == nil || a.URL == "" {
		return
	}
	if _, _, err := trendlymodels.RecordAsset(ctx, brandID, a); err != nil {
		log.Printf("asset library: could not record %s asset: %v", a.Source, err)
	}
}
