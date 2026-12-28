package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/mediagen"
	"github.com/idivarts/backend-sls/pkg/mediastore"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// ───────────────────────── Caption (sync HTTP) ─────────────────────────

type captionReq struct {
	BrandID   string `json:"brandId" binding:"required"`
	Topic     string `json:"topic" binding:"required"`
	Platform  string `json:"platform"`
	Format    string `json:"format"`
	Tone      string `json:"tone"`
	ContextID string `json:"contextId"`
	Model     string `json:"model"`

	// Live editor content — the current, possibly-unsaved state of the piece the
	// user is working on. When present it overrides the persisted-doc context so
	// the AI writes with what's on screen now.
	Title       string `json:"title"`
	Description string `json:"description"`
	Caption     string `json:"caption"`
	Hashtags    string `json:"hashtags"`
	Script      string `json:"script"`

	// Every per-platform variation on the piece, plus the specific platform +
	// field this request is generating for (set when enhancing a variation), so
	// the AI tailors the result and stays aware of the sibling variants.
	Variations     []variationBrief `json:"variations"`
	TargetPlatform string           `json:"targetPlatform"`
	TargetField    string           `json:"targetField"`
}

type captionVariant struct {
	Length string `json:"length"`
	Text   string `json:"text"`
}

func HTTPCaption(c *gin.Context) {
	managerID, _ := middlewares.GetUserId(c)
	var req captionReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !verifyBrandAccess(req.BrandID, managerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	brand, err := loadBrand(req.BrandID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brand not found"})
		return
	}

	liveBrief := briefFromFields(req.Title, req.Platform, req.Format, req.Description, req.Caption, req.Hashtags, req.Script)
	liveBrief = enrichLiveBrief(liveBrief, req.Variations, req.TargetPlatform, req.TargetField)
	sys := systemPromptWithLiveContent(brand, req.BrandID, req.ContextID, liveBrief, targetPlatformList(req.TargetPlatform, req.Platform)...)
	model, locked := pickModel(c.Request.Context(), req.BrandID, openrouter.TaskCaption, req.Model)
	if locked {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "task": openrouter.TaskCaption})
		return
	}
	orgID, _ := orgIDForBrand(req.BrandID)
	if aiTokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "reason": "tokens_exhausted", "task": openrouter.TaskCaption})
		return
	}

	user := fmt.Sprintf(
		"Write 3 caption options for a %s %s post. Topic: %s. Tone: %s.\n\nReturn STRICTLY a JSON array of 3 objects with keys \"length\" (\"short\"|\"medium\"|\"long\") and \"text\". No markdown, no commentary.",
		req.Platform, req.Format, req.Topic, req.Tone,
	)

	resp, err := openrouter.ChatCompletion(c.Request.Context(), openrouter.ChatRequest{
		Model:    model,
		Messages: []openrouter.Message{{Role: "system", Content: sys}, {Role: "user", Content: user}},
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	meterAIUsage(orgID, resp.Usage)

	raw := ""
	if len(resp.Choices) > 0 {
		raw = resp.Choices[0].Message.Content
	}
	variants := parseCaptionJSON(raw)

	c.JSON(http.StatusOK, gin.H{
		"variants": variants,
		"model":    model,
		"usage":    resp.Usage,
	})
}

var jsonArrayRe = regexp.MustCompile(`(?s)\[.*\]`)

func parseCaptionJSON(raw string) []captionVariant {
	raw = strings.TrimSpace(raw)
	match := jsonArrayRe.FindString(raw)
	if match == "" {
		return []captionVariant{{Length: "medium", Text: raw}}
	}
	var out []captionVariant
	if err := json.Unmarshal([]byte(match), &out); err != nil {
		return []captionVariant{{Length: "medium", Text: raw}}
	}
	return out
}

// ───────────────────────── Hashtags (sync HTTP) ─────────────────────────

type hashtagReq struct {
	BrandID   string `json:"brandId" binding:"required"`
	Topic     string `json:"topic" binding:"required"`
	Platform  string `json:"platform"`
	ContextID string `json:"contextId"`
	Model     string `json:"model"`

	// Live editor content (see captionReq).
	Title       string `json:"title"`
	Format      string `json:"format"`
	Description string `json:"description"`
	Caption     string `json:"caption"`
	Hashtags    string `json:"hashtags"`
	Script      string `json:"script"`

	// Per-platform variations + the platform/field being generated (see captionReq).
	Variations     []variationBrief `json:"variations"`
	TargetPlatform string           `json:"targetPlatform"`
	TargetField    string           `json:"targetField"`
}

type hashtagGroup struct {
	Tier string   `json:"tier"`
	Tags []string `json:"tags"`
}

func HTTPHashtags(c *gin.Context) {
	managerID, _ := middlewares.GetUserId(c)
	var req hashtagReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !verifyBrandAccess(req.BrandID, managerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}
	brand, err := loadBrand(req.BrandID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brand not found"})
		return
	}

	liveBrief := briefFromFields(req.Title, req.Platform, req.Format, req.Description, req.Caption, req.Hashtags, req.Script)
	liveBrief = enrichLiveBrief(liveBrief, req.Variations, req.TargetPlatform, req.TargetField)
	sys := systemPromptWithLiveContent(brand, req.BrandID, req.ContextID, liveBrief, targetPlatformList(req.TargetPlatform, req.Platform)...)
	model, locked := pickModel(c.Request.Context(), req.BrandID, openrouter.TaskHashtag, req.Model)
	if locked {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "task": openrouter.TaskHashtag})
		return
	}
	orgID, _ := orgIDForBrand(req.BrandID)
	if aiTokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "reason": "tokens_exhausted", "task": openrouter.TaskHashtag})
		return
	}

	user := fmt.Sprintf(
		"Suggest hashtags for a %s post on the topic: %s. Use up-to-date trending hashtags when possible.\n\nReturn STRICTLY a JSON array of 3 objects with keys \"tier\" (\"broad\"|\"niche\"|\"brand\") and \"tags\" (array of strings, no # prefix). 5-7 tags per tier. No markdown, no commentary.",
		req.Platform, req.Topic,
	)

	resp, err := openrouter.ChatCompletion(c.Request.Context(), openrouter.ChatRequest{
		Model:    model,
		Messages: []openrouter.Message{{Role: "system", Content: sys}, {Role: "user", Content: user}},
		Plugins:  []openrouter.Plugin{openrouter.WebSearchPlugin()},
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	meterAIUsage(orgID, resp.Usage)
	raw := ""
	if len(resp.Choices) > 0 {
		raw = resp.Choices[0].Message.Content
	}
	groups := parseHashtagJSON(raw)
	c.JSON(http.StatusOK, gin.H{
		"groups": groups,
		"model":  model,
		"usage":  resp.Usage,
	})
}

func parseHashtagJSON(raw string) []hashtagGroup {
	raw = strings.TrimSpace(raw)
	match := jsonArrayRe.FindString(raw)
	if match == "" {
		return nil
	}
	var out []hashtagGroup
	if err := json.Unmarshal([]byte(match), &out); err != nil {
		return nil
	}
	return out
}

// ───────────────────────── Script (streamed via WS) ─────────────────────────

type scriptPayload struct {
	BrandID    string `json:"brandId"`
	ContextID  string `json:"contextId"`
	VideoType  string `json:"videoType"`
	Topic      string `json:"topic"`
	KeyMessage string `json:"keyMessage"`
	Tone       string `json:"tone"`

	// Live editor content (see captionReq).
	Title       string `json:"title"`
	Platform    string `json:"platform"`
	Format      string `json:"format"`
	Description string `json:"description"`
	Caption     string `json:"caption"`
	Hashtags    string `json:"hashtags"`
	Script      string `json:"script"`
}

// systemPromptWithLiveContent builds the content-module system prompt, preferring
// the live (possibly unsaved) editor brief over the last-saved Firestore doc.
// When a live brief is supplied we suppress the persisted-doc load (contextID)
// so the AI doesn't get two conflicting versions of the same piece.
// Platforms are passed through rather than resolved: suppressing contextID
// above also suppresses the saved-doc lookup the platform playbooks would
// otherwise use, so the live path has to supply them itself.
func systemPromptWithLiveContent(brand *trendlymodels.Brand, brandID, contextID, liveBrief string, platforms ...trendlymodels.Platform) string {
	ctxID := contextID
	if liveBrief != "" {
		ctxID = ""
		// Blanking ctxID also blanks the saved-doc platform lookup inside
		// buildSystemPrompt. Normally the caller has supplied platforms and
		// that is fine; when it has not — an older client that omits the
		// field, or a request built before the editor had one — fall back to
		// the saved doc rather than silently dropping the platform rules.
		if len(platforms) == 0 {
			platforms = platformsForContext(moduleContent, brandID, contextID)
		}
	}
	sys := buildSystemPrompt(brand, "content", brandID, ctxID, platforms...)
	if liveBrief != "" {
		sys += "\nThe content the user is working on right now (may include unsaved edits — treat this as the current state of the piece):\n" + liveBrief + "\n"
	}
	return sys
}

func handleScriptGenWS(req WSRequest) {
	var p scriptPayload
	if err := decodePayload(req.Payload, &p); err != nil {
		wsErrorTo(req.ConnectionID, "invalid payload: "+err.Error())
		return
	}
	if req.BrandID != "" {
		p.BrandID = req.BrandID
	}
	if !verifyBrandAccess(p.BrandID, req.UserID) {
		wsErrorTo(req.ConnectionID, "forbidden")
		return
	}
	brand, err := loadBrand(p.BrandID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "brand not found")
		return
	}
	liveBrief := briefFromFields(p.Title, p.Platform, p.Format, p.Description, p.Caption, p.Hashtags, p.Script)
	sys := systemPromptWithLiveContent(brand, p.BrandID, p.ContextID, liveBrief, platformList(p.Platform, nil)...)
	model, locked := pickModel(context.Background(), p.BrandID, openrouter.TaskScript, req.Model)
	if locked {
		wsSend(req.ConnectionID, map[string]any{"type": "upgrade_required", "task": string(openrouter.TaskScript)})
		return
	}
	orgID, _ := orgIDForBrand(p.BrandID)
	if aiTokensExhausted(orgID) {
		wsSend(req.ConnectionID, map[string]any{"type": "upgrade_required", "reason": "tokens_exhausted", "task": string(openrouter.TaskScript)})
		return
	}

	user := fmt.Sprintf(
		"Write a video script for a %s. Topic: %s. Key message: %s. Tone: %s.\n\nReturn structured markdown with these sections:\n## Hook (first 3 seconds)\n## Body (3-4 scenes with cues)\n## CTA",
		p.VideoType, p.Topic, p.KeyMessage, p.Tone,
	)

	// Accumulate the streamed script so it can be persisted on completion — this
	// makes the result survive a websocket drop and keeps the content doc (and
	// thus the AI chat context) up to date.
	var scriptBuf strings.Builder
	streamErr := openrouter.ChatCompletionStream(context.Background(), openrouter.ChatRequest{
		Model:    model,
		Messages: []openrouter.Message{{Role: "system", Content: sys}, {Role: "user", Content: user}},
	}, openrouter.StreamCallbacks{
		OnDelta: func(delta string) {
			scriptBuf.WriteString(delta)
			wsSend(req.ConnectionID, map[string]any{"type": "token", "delta": delta})
		},
		OnDone: func(u *openrouter.Usage) {
			s := strings.TrimSpace(scriptBuf.String())
			if p.ContextID != "" && s != "" {
				if err := trendlymodels.UpdateContentFields(p.BrandID, p.ContextID, map[string]any{"script": s}); err != nil {
					log.Printf("ai script persist: %v", err)
				}
			}
			meterAIUsage(orgID, u)

			// Deterministic checks on what was just written. These cost no
			// tokens and no model call, so they run on every generation.
			//
			// They are REPORTED, not enforced, and that is a deliberate
			// decision rather than a half-finished one. The obvious design —
			// repair a failing script and persist the repaired version — would
			// diverge from what the user is looking at: the editor holds the
			// streamed text as local state and is not subscribed to the
			// content doc, so Firestore would quietly hold a different script
			// from the one on screen until a reload. The repair turn lands
			// with the Phase 2 panel, which can show a replacement and let the
			// user accept it. Until then the honest move is to surface the
			// problems and leave the text alone.
			done := map[string]any{"type": "done", "usage": u}
			if problems := ValidateScript(s, p.Format); len(problems) > 0 {
				done["problems"] = problems
				log.Printf("ai script validate brand=%s content=%s: %d problem(s), fatal=%v",
					p.BrandID, p.ContextID, len(problems), HasFatal(problems))
			}
			wsSend(req.ConnectionID, done)
		},
		OnError: func(e error) {
			wsErrorTo(req.ConnectionID, e.Error())
		},
	})
	if streamErr != nil {
		log.Printf("ai script stream: %v", streamErr)
	}
}

// ───────────────────────── Image (single + carousel, async via WS) ─────────────────────────

// moduleMedia is the dedicated AI thread for a content's image generate/enhance
// iterations (one conversation per content, contextId = contentId). Isolated
// from the content text chat (module="content").
const moduleMedia = "media"

type imagePayload struct {
	BrandID     string `json:"brandId"`
	ContextID   string `json:"contextId"` // content doc id — where results + status are persisted
	Description string `json:"description"`
	Style       string `json:"style"`
	AspectRatio string `json:"aspectRatio"`
	Count       int    `json:"count"`
	Multi       bool   `json:"multi"` // carousel: append; single: replace the image
	// FocusedSlideIndex is the carousel slide the user focused (0-based), if any.
	// Used as the edit target / base slide. nil → no focus (implicit 0 for single).
	FocusedSlideIndex *int `json:"focusedSlideIndex"`
}

// handleImageGenWS runs a stateful media generation turn. The first time (no
// image and no media thread) it does text-to-image ("Generate"); once an image
// exists (AI-generated OR user-uploaded) it does image-to-image with the media
// thread's context ("Enhance"). For carousels the model decides edit-focused-slide
// vs add-new-slide. Disconnect-proof: status + results persist on the content doc.
func handleImageGenWS(req WSRequest) {
	var p imagePayload
	if err := decodePayload(req.Payload, &p); err != nil {
		wsErrorTo(req.ConnectionID, "invalid payload: "+err.Error())
		return
	}
	if req.BrandID != "" {
		p.BrandID = req.BrandID
	}
	if !verifyBrandAccess(p.BrandID, req.UserID) {
		wsErrorTo(req.ConnectionID, "forbidden")
		return
	}
	if p.Count <= 0 {
		p.Count = 1
	}
	if p.Count > 10 {
		p.Count = 10
	}

	model, locked := pickModel(context.Background(), p.BrandID, openrouter.TaskImage, req.Model)
	if locked {
		wsSend(req.ConnectionID, map[string]any{"type": "upgrade_required", "task": string(openrouter.TaskImage)})
		return
	}
	orgID, _ := orgIDForBrand(p.BrandID)
	if aiTokensExhausted(orgID) {
		wsSend(req.ConnectionID, map[string]any{"type": "upgrade_required", "reason": "tokens_exhausted", "task": string(openrouter.TaskImage)})
		return
	}

	// Load the content doc — its attachments are the source of truth for base
	// images, and it stores the media-thread id.
	var content *trendlymodels.Content
	if p.ContextID != "" {
		if ct, err := trendlymodels.GetContent(p.BrandID, p.ContextID); err == nil {
			content = ct
		}
	}
	var existing []trendlymodels.ContentAttachment
	if content != nil {
		existing = content.Attachments
	}
	baseImages := imageAttachmentURLs(existing)

	// Generate (no image and no prior thread) vs Enhance (image exists or thread
	// exists). Uploaded bases count as "image exists" → enhance.
	mediaConvID := ""
	if content != nil {
		mediaConvID = content.MediaConversationID
	}
	isEnhance := len(baseImages) > 0 || mediaConvID != ""

	// Get or create the dedicated media thread, then append the user's prompt.
	convID, history := ensureMediaConversation(p.BrandID, req.UserID, p.ContextID, content, model)
	if convID != "" {
		_, _ = openrouter.AppendMessage(context.Background(), convID, trendlymodels.AIMessage{
			Role: "user", UserID: req.UserID, BrandID: p.BrandID,
			Content: p.Description, Timestamp: time.Now().UnixMilli(),
		})
	}

	setImageGenStatus(p.BrandID, p.ContextID, map[string]any{
		"status":         "generating",
		"prompt":         p.Description,
		"error":          "",
		"requestedCount": p.Count,
		"completedCount": 0,
		"startedAt":      time.Now().UnixMilli(),
	})

	if isEnhance {
		runMediaEnhance(req, p, model, orgID, convID, existing, baseImages, history)
		return
	}
	runMediaGenerate(req, p, model, orgID, convID, existing)
}

// runMediaGenerate is the first-time, text-to-image path. Single types replace
// the image; carousels append each generated slide. Persisted incrementally so
// the result survives a socket drop.
func runMediaGenerate(req WSRequest, p imagePayload, model, orgID, convID string, existing []trendlymodels.ContentAttachment) {
	size := aspectToSize(p.AspectRatio)
	prompt := p.Description
	if p.Style != "" {
		prompt = fmt.Sprintf("%s. Style: %s.", p.Description, p.Style)
	}

	generated := make([]trendlymodels.ContentAttachment, 0, p.Count)
	completed := 0
	var firstErr error
	var imgCost float64
	for i := 0; i < p.Count; i++ {
		wsSend(req.ConnectionID, map[string]any{"type": "image_status", "index": i, "state": "generating"})
		resp, usage, err := openrouter.GenerateImage(context.Background(), openrouter.ImageRequest{
			Model: model, Prompt: prompt, Size: size, N: 1,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			wsErrorTo(req.ConnectionID, fmt.Sprintf("image %d failed: %v", i, err))
			continue
		}
		if usage != nil {
			imgCost += usage.Cost
		}
		url, uerr := uploadFirstImage(resp, p.BrandID)
		if url == "" {
			if firstErr == nil {
				firstErr = uerr
			}
			wsErrorTo(req.ConnectionID, fmt.Sprintf("image %d: upload failed", i))
			continue
		}
		generated = append(generated, trendlymodels.ContentAttachment{Type: "image", ImageURL: url})
		completed++
		persistGeneratedImages(p.BrandID, p.ContextID, existing, generated, p.Multi)
		setImageGenStatus(p.BrandID, p.ContextID, map[string]any{"status": "generating", "completedCount": completed})
		wsSend(req.ConnectionID, map[string]any{"type": "image", "index": i, "s3Url": url})
	}

	meterAIUsage(orgID, &openrouter.Usage{Cost: imgCost})
	finishMediaTurn(req, p, convID, completed, firstErr, generated, "Generated")
}

// runMediaEnhance is the image-to-image iteration path. It uses the current
// image(s) as visual input plus the thread's textual history, and for carousels
// decides between editing the focused slide (replace at index) and adding a new
// slide (append). Single types always edit/replace.
func runMediaEnhance(req WSRequest, p imagePayload, model, orgID, convID string, existing []trendlymodels.ContentAttachment, baseImages []string, history []trendlymodels.AIMessage) {
	size := aspectToSize(p.AspectRatio)

	// Provenance: a user-uploaded base has no prior assistant image message.
	provenance := "The current image was generated by AI in this thread."
	if !historyHasAssistantImage(history) && len(baseImages) > 0 {
		provenance = "The current image was uploaded by the user (not AI-generated). Treat it as the base to edit."
	}

	// Decide edit vs add (carousel) and the target slide.
	action := "edit"
	targetIndex := 0
	if p.FocusedSlideIndex != nil {
		targetIndex = *p.FocusedSlideIndex
	}
	var inputImages []string
	if p.Multi {
		action, targetIndex = classifyCarouselIntent(model, p.Description, p.FocusedSlideIndex, len(baseImages))
		if action == "add" {
			// Keep all existing slides as visual context for a style-consistent new slide.
			inputImages = baseImages
		} else {
			if targetIndex < 0 || targetIndex >= len(baseImages) {
				targetIndex = 0
			}
			inputImages = []string{baseImages[targetIndex]}
		}
	} else {
		// Single post/story: edit/replace the one image.
		action = "edit"
		targetIndex = 0
		if len(baseImages) > 0 {
			inputImages = []string{baseImages[0]}
		}
	}

	// This path calls the provider directly rather than going through
	// mediagen.Submit, so the seam's licence gate does not cover it. Checked
	// explicitly instead: a stock photo whose terms forbid model input must not
	// become one here just because the call shape is older.
	if bad, why := mediagen.RestrictedRefs(inputImages); bad {
		finishMediaTurn(req, p, convID, 0, nil, nil, "Enhanced")
		wsErrorTo(req.ConnectionID, why)
		return
	}

	prompt := buildEnhancePrompt(p.Description, p.Style, provenance, history)

	wsSend(req.ConnectionID, map[string]any{"type": "image_status", "index": targetIndex, "state": "generating"})
	resp, usage, err := openrouter.GenerateImage(context.Background(), openrouter.ImageRequest{
		Model: model, Prompt: prompt, Size: size, N: 1, InputImages: inputImages,
	})
	if err != nil {
		meterAIUsage(orgID, nil)
		finishMediaTurn(req, p, convID, 0, err, nil, "Enhanced")
		wsErrorTo(req.ConnectionID, "enhance failed: "+err.Error())
		return
	}
	if usage != nil {
		meterAIUsage(orgID, &openrouter.Usage{Cost: usage.Cost})
	}
	url, uerr := uploadFirstImage(resp, p.BrandID)
	if url == "" {
		finishMediaTurn(req, p, convID, 0, uerr, nil, "Enhanced")
		wsErrorTo(req.ConnectionID, "enhance: upload failed")
		return
	}

	att := trendlymodels.ContentAttachment{Type: "image", ImageURL: url}
	var next []trendlymodels.ContentAttachment
	if p.Multi && action == "add" {
		next = append(append([]trendlymodels.ContentAttachment{}, existing...), att)
	} else if p.Multi {
		next = replaceAttachmentAt(existing, targetIndex, att)
	} else {
		next = []trendlymodels.ContentAttachment{att}
	}
	if p.ContextID != "" {
		if err := trendlymodels.UpdateContentFields(p.BrandID, p.ContextID, map[string]any{
			"attachments": next,
			"source":      trendlymodels.ContentSourceAIImage,
		}); err != nil {
			log.Printf("ai media enhance persist: %v", err)
		}
	}
	wsSend(req.ConnectionID, map[string]any{"type": "image", "index": targetIndex, "s3Url": url})

	note := "Enhanced"
	if p.Multi && action == "add" {
		note = "Added a new slide"
	} else if p.Multi {
		note = fmt.Sprintf("Edited slide %d", targetIndex+1)
	}
	finishMediaTurn(req, p, convID, 1, nil, []trendlymodels.ContentAttachment{att}, note)
}

// finishMediaTurn writes the terminal status, appends the assistant message to
// the media thread (with the resulting image URLs), and signals done.
func finishMediaTurn(req WSRequest, p imagePayload, convID string, completed int, firstErr error, generated []trendlymodels.ContentAttachment, verb string) {
	if completed == 0 {
		msg := "image generation failed"
		if firstErr != nil {
			msg = firstErr.Error()
		}
		setImageGenStatus(p.BrandID, p.ContextID, map[string]any{"status": "error", "error": msg})
		wsSend(req.ConnectionID, map[string]any{"type": "done"})
		return
	}
	setImageGenStatus(p.BrandID, p.ContextID, map[string]any{"status": "done", "error": "", "completedCount": completed})

	if convID != "" {
		urls := imageAttachmentURLs(generated)
		_, _ = openrouter.AppendMessage(context.Background(), convID, trendlymodels.AIMessage{
			Role: "assistant", UserID: req.UserID, BrandID: p.BrandID,
			Content: fmt.Sprintf("%s %d image(s).", verb, completed),
			Images:  urls, Timestamp: time.Now().UnixMilli(),
		})
	}
	wsSend(req.ConnectionID, map[string]any{"type": "done"})
}

// ensureMediaConversation returns the content's media thread id (creating it and
// stamping it on the content doc on first use) plus its message history. Returns
// "" when there is no content context (ad-hoc generation not tied to a piece).
func ensureMediaConversation(brandID, userID, contentID string, content *trendlymodels.Content, model string) (string, []trendlymodels.AIMessage) {
	if contentID == "" {
		return "", nil
	}
	ctx := context.Background()
	if content != nil && content.MediaConversationID != "" {
		hist, _ := openrouter.LoadHistory(ctx, content.MediaConversationID)
		return content.MediaConversationID, hist
	}
	title := "Media"
	if content != nil && content.Title != "" {
		title = content.Title
	}
	conv, err := openrouter.CreateConversation(ctx, brandID, userID, moduleMedia, contentID, model, title)
	if err != nil || conv == nil {
		log.Printf("ai media conversation create: %v", err)
		return "", nil
	}
	if err := trendlymodels.UpdateContentFields(brandID, contentID, map[string]any{
		"mediaConversationId": conv.ID,
	}); err != nil {
		log.Printf("ai media conversation stamp: %v", err)
	}
	return conv.ID, nil
}

// classifyCarouselIntent asks the model whether the prompt wants to edit an
// existing slide or add a new one, and which slide to target. Best-effort: on
// any failure it falls back to edit-the-focused-slide (or add when unfocused).
func classifyCarouselIntent(_ string, prompt string, focused *int, slideCount int) (action string, targetIndex int) {
	fallbackAction := "add"
	fallbackIndex := 0
	if focused != nil {
		fallbackAction = "edit"
		fallbackIndex = *focused
	}

	classModel, locked := pickModel(context.Background(), "", openrouter.TaskChat, "")
	if locked || classModel == "" {
		return fallbackAction, fallbackIndex
	}
	focusDesc := "no specific slide"
	if focused != nil {
		focusDesc = fmt.Sprintf("slide index %d", *focused)
	}
	sys := "You classify a carousel image instruction. Respond with ONLY JSON, no prose."
	user := fmt.Sprintf(
		"The carousel has %d slide(s), 0-indexed. The user focused: %s. Instruction: %q.\n"+
			"Decide if they want to EDIT an existing slide or ADD a new slide. "+
			"Return JSON {\"action\":\"edit\"|\"add\",\"targetIndex\":<int 0-based slide to edit, or the focused slide>}.",
		slideCount, focusDesc, prompt,
	)
	resp, err := openrouter.ChatCompletion(context.Background(), openrouter.ChatRequest{
		Model:          classModel,
		Messages:       []openrouter.Message{{Role: "system", Content: sys}, {Role: "user", Content: user}},
		ResponseFormat: &openrouter.ResponseFormat{Type: "json_object"},
	})
	if err != nil || len(resp.Choices) == 0 {
		return fallbackAction, fallbackIndex
	}
	var parsed struct {
		Action      string `json:"action"`
		TargetIndex int    `json:"targetIndex"`
	}
	raw := jsonObjectRe.FindString(resp.Choices[0].Message.Content)
	if raw == "" || json.Unmarshal([]byte(raw), &parsed) != nil {
		return fallbackAction, fallbackIndex
	}
	if parsed.Action != "edit" && parsed.Action != "add" {
		return fallbackAction, fallbackIndex
	}
	return parsed.Action, parsed.TargetIndex
}

var jsonObjectRe = regexp.MustCompile(`(?s)\{.*\}`)

// buildEnhancePrompt folds the provenance note, a short thread-history summary
// and the user's edit instruction into a single image prompt. The base image(s)
// are passed separately as InputImages (the visual channel).
func buildEnhancePrompt(userPrompt, style, provenance string, history []trendlymodels.AIMessage) string {
	var sb strings.Builder
	sb.WriteString(provenance)
	if h := summariseMediaHistory(history); h != "" {
		sb.WriteString("\n\nEarlier in this image thread:\n")
		sb.WriteString(h)
	}
	sb.WriteString("\n\nApply this change to the provided image, keeping everything else consistent: ")
	sb.WriteString(userPrompt)
	if style != "" {
		sb.WriteString(fmt.Sprintf(" (Style: %s.)", style))
	}
	return sb.String()
}

// summariseMediaHistory renders the last few thread turns into a compact textual
// recap so the image model has the iteration context.
func summariseMediaHistory(history []trendlymodels.AIMessage) string {
	if len(history) == 0 {
		return ""
	}
	start := 0
	if len(history) > 6 {
		start = len(history) - 6
	}
	var lines []string
	for _, m := range history[start:] {
		txt := strings.TrimSpace(m.Content)
		if txt == "" {
			continue
		}
		who := "User"
		if m.Role == "assistant" {
			who = "AI"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s", who, txt))
	}
	return strings.Join(lines, "\n")
}

// historyHasAssistantImage reports whether the thread already contains an
// AI-generated image (used to tell uploaded vs generated bases apart).
func historyHasAssistantImage(history []trendlymodels.AIMessage) bool {
	for _, m := range history {
		if m.Role == "assistant" && len(m.Images) > 0 {
			return true
		}
	}
	return false
}

// imageAttachmentURLs returns the image URLs of the given attachments, in order.
func imageAttachmentURLs(atts []trendlymodels.ContentAttachment) []string {
	var out []string
	for _, a := range atts {
		if a.Type == "image" && a.ImageURL != "" {
			out = append(out, a.ImageURL)
		}
	}
	return out
}

// replaceAttachmentAt returns existing with index idx replaced by att (appended
// when idx is out of range).
func replaceAttachmentAt(existing []trendlymodels.ContentAttachment, idx int, att trendlymodels.ContentAttachment) []trendlymodels.ContentAttachment {
	next := append([]trendlymodels.ContentAttachment{}, existing...)
	if idx >= 0 && idx < len(next) {
		next[idx] = att
		return next
	}
	return append(next, att)
}

// uploadFirstImage uploads the first image off a GenerateImage response to S3 and
// returns its CloudFront URL (hosted URL or base64, whichever the model returned).
func uploadFirstImage(resp *openrouter.ImageResponse, brandID string) (string, error) {
	if resp == nil || len(resp.Data) == 0 {
		return "", fmt.Errorf("no image returned")
	}
	d := resp.Data[0]
	if d.URL != "" {
		return uploadFromURL(d.URL, brandID)
	}
	if d.B64JSON != "" {
		return uploadBase64Image(d.B64JSON, brandID)
	}
	return "", fmt.Errorf("empty image data")
}

// setImageGenStatus merge-updates the imageGeneration block on the content doc.
// No-ops when there is no content context (ad-hoc generation not tied to a piece).
func setImageGenStatus(brandID, contentID string, fields map[string]any) {
	if contentID == "" {
		return
	}
	fields["updatedAt"] = time.Now().UnixMilli()
	if err := trendlymodels.UpdateContentFields(brandID, contentID, map[string]any{
		"imageGeneration": fields,
	}); err != nil {
		log.Printf("ai image-gen status update: %v", err)
	}
}

// persistGeneratedImages writes the content doc's attachments so generated
// images are saved without the user pressing Save. Carousels append to the
// existing set; single-image types replace it.
//
// It also stamps source="ai-image" so the app can tell a generated image from an
// uploaded one — both land as a plain image attachment with no designRef, so the
// lane is not derivable from the data alone.
func persistGeneratedImages(brandID, contentID string, existing, generated []trendlymodels.ContentAttachment, multi bool) {
	if contentID == "" {
		return
	}
	var next []trendlymodels.ContentAttachment
	if multi {
		next = append(next, existing...)
		next = append(next, generated...)
	} else {
		next = append(next, generated...)
	}
	if err := trendlymodels.UpdateContentFields(brandID, contentID, map[string]any{
		"attachments": next,
		"source":      trendlymodels.ContentSourceAIImage,
	}); err != nil {
		log.Printf("ai image-gen attachments update: %v", err)
	}
}

func aspectToSize(ratio string) string {
	switch ratio {
	case "1:1":
		return "1024x1024"
	case "4:5":
		return "1024x1280"
	case "16:9":
		return "1792x1024"
	case "9:16":
		return "1024x1792"
	default:
		return "1024x1024"
	}
}

// ───────────────────────── content_gen dispatcher (called from ws.go) ─────────────────────────

func handleContentGenWS(req WSRequest) {
	switch req.Task {
	case "script":
		handleScriptGenWS(req)
	case "image":
		handleImageGenWS(req)
	default:
		wsErrorTo(req.ConnectionID, "unknown content task: "+req.Task)
	}
}

// ───────────────────────── S3 upload helpers ─────────────────────────
//
// ⚠️ These go through pkg/mediastore, which stores the bytes AND files a row in
// the brand's media library in one step. They used to put the object in the
// bucket and stop there, which meant every AI-generated image the product has
// ever made was stored and unfindable: no row, no provenance, no reference
// count, and nothing to pick from when the user wanted the same picture again.
//
// The optional origin argument is variadic so the callers that know what they
// generated can say so without every intermediate helper having to thread it.
// A row with no prompt is still a row; a missing row is a lost asset.

func uploadBase64Image(b64, brandID string, origin ...*trendlymodels.AssetOrigin) (string, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", err
	}
	return uploadBytes(data, "image/png", brandID, "png", origin...)
}

// imageDownloadClient fetches hosted image results. It has an explicit timeout
// so a stalled download can't hang the synchronous WS chat turn until the lambda
// itself times out (which would drop the turn's `done` frame and leave the
// client stuck "streaming").
var imageDownloadClient = &http.Client{Timeout: 60 * time.Second}

func uploadFromURL(url, brandID string, origin ...*trendlymodels.AssetOrigin) (string, error) {
	httpResp, err := imageDownloadClient.Get(url)
	if err != nil {
		return "", err
	}
	defer httpResp.Body.Close()
	data, err := io.ReadAll(httpResp.Body)
	if err != nil {
		return "", err
	}
	ct := httpResp.Header.Get("Content-Type")
	ext := "png"
	if strings.Contains(ct, "jpeg") {
		ext = "jpg"
	} else if strings.Contains(ct, "webp") {
		ext = "webp"
	}
	return uploadBytes(data, ct, brandID, ext, origin...)
}

// uploadBytes stores an image and files it in the brand's library.
//
// The address convention is unchanged — same bucket, the shared `uploads/`
// prefix, the CloudFront URL the apps already render — so a generated image
// still lives alongside a user's own uploads and needs no special handling on
// the client.
func uploadBytes(data []byte, contentType, brandID, ext string, origin ...*trendlymodels.AssetOrigin) (string, error) {
	var org *trendlymodels.AssetOrigin
	if len(origin) > 0 && origin[0] != nil {
		org = origin[0]
	} else {
		org = &trendlymodels.AssetOrigin{Kind: trendlymodels.AssetOriginGenerated}
	}
	stored, err := mediastore.Put(context.Background(), mediastore.Spec{
		BrandID:     brandID,
		Target:      mediastore.TargetImage,
		Filename:    "ai." + ext,
		ContentType: contentType,
		Kind:        trendlymodels.AssetKindImage,
		Source:      trendlymodels.AssetSourceGenerated,
		Origin:      org,
		Title:       org.Prompt,
	}, data)
	if err != nil {
		return "", err
	}
	return stored.URL, nil
}

func decodePayload(in map[string]any, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// contentInstructions scopes the content-detail chat to PLANNING a post.
//
// The post's media — the graphic, the film — is made in the Design Studio,
// which is its own screen with its own canvas, its own chat and its own
// authoring tools. This chat has none of them. Asked to "create this
// content" it therefore improvised: it offered to pick a visual treatment
// ("motion graphics", "talking head"), the user picked one, and nothing was
// ever produced — the only tools on this surface write the script. Telling
// the model what this screen is for is the fix; the handoff it should point
// at is the Design Studio button on the post's media area.
//
// ⚠️ That button opens the studio on this post's film; it does NOT feed the
// studio's AI the caption or the script. The studio chat is deliberately
// scoped to a designId and never reaches back into the content —
// design_studio_chat_test.go asserts exactly that. So the wording below says
// the plan is what the user BRINGS to the studio, not that it travels there
// by itself: a promise this screen cannot keep is one the user finds out
// about the moment they arrive.
//
// It is deliberately NOT a refusal. Everything the user needs to decide
// before the studio can do anything well — the idea, the hook, the script,
// the caption, where it goes out — is exactly what this chat is good at, so
// the redirect comes with the offer to finish that.
const contentInstructions = "\n\nTHIS SCREEN PLANS THE POST. IT DOES NOT MAKE THE POST'S VISUAL. " +
	"Here you help the user settle WHAT the post is: the idea, the angle and the hook, the script " +
	"(write it with update_script), the caption and hashtags, which platforms it targets, and when it " +
	"goes out. The actual media — the graphic, the image, the video/reel — is created in the Design " +
	"Studio, a separate screen with its own canvas and its own AI. You cannot produce it from here, and " +
	"you must never say or imply that you are producing, queuing or rendering it.\n" +
	"So when the user asks you to create, make, design, produce or 'help me create' the content itself " +
	"— the reel, the video, the graphic, the image — do NOT offer visual treatments or styles to choose " +
	"between, and do not ask which look to build. Instead reply briefly and warmly with three things: " +
	"(1) this section is where the post and its details are planned; (2) what is still missing from that " +
	"plan, and an offer to write it with them now (script, caption, hashtags, platforms); (3) that when " +
	"the plan is ready they press the Design Studio button on this post's media area — labelled " +
	"\"Design with AI\" when the post has no media yet, and \"Open Design Studio\" / \"Edit in Design " +
	"Studio\" once it does — which opens the studio on this post's film, where its own AI writes and " +
	"renders the real content from the plan they bring it.\n" +
	"generate_image on this screen produces reference and mood images for the chat and the brand's media " +
	"library. It is NOT the post's media. If you use it while the user is asking for the finished post, " +
	"say which one it is." +
	variationWriteInstructions

// variationWriteInstructions tells the model what to do with write_variations.
//
// Appended to contentInstructions rather than written into it because it is
// about one tool, and because the two are gated the same way: both the prompt
// block and the tool reach exactly the content module.
//
// ── Why the one-call line is in capitals ────────────────────────────────────
// A model handed a tool that takes an array of items will still call it once
// per item unless it is told not to — and five sequential calls on this surface
// is five model steps against maxToolSteps, each one carrying the whole content
// brief. The tool itself cannot prevent it: a single-platform call is perfectly
// valid, and refusing one would break the case where a user asks to redo only
// LinkedIn.
//
// ── Why it must say which platforms were LEFT ───────────────────────────────
// A field left out keeps inheriting, which is the right default and an
// invisible one: nothing in the UI distinguishes "LinkedIn inherits the generic
// caption because that is correct for LinkedIn" from "the AI forgot LinkedIn".
// The closing line is what makes a deliberate omission legible, and it is one
// line because the user is looking at the tabs and can read them.
const variationWriteInstructions = "\n\nWRITING FOR EVERY PLATFORM: this post has a list of target platforms, and each " +
	"one has its own variation — a tailored caption, hashtags and platform-specific options that " +
	"publish INSTEAD of the generic ones. When the user asks you to write for their platforms, to " +
	"tailor or adapt the post, or to write it \"for everywhere it's going\", apply it with " +
	"write_variations. Saying what each platform's version should be is not doing it: the user is " +
	"looking at the variation tabs, and nothing you write in chat reaches them.\n" +
	"Read the post's platforms list. Write a variation for each platform that has none, and for any " +
	"whose caption and hashtags still inherit from the generic post. ONE CALL, with every platform in " +
	"the one `variations` array — never a call per platform.\n" +
	"Respect each platform's caption cap; the tool refuses a caption the field itself would refuse, " +
	"and names the limit when it does. Fill the options a platform genuinely needs and nothing else — " +
	"a youtubeTitle for YouTube, a redditSubreddit and redditTitle for Reddit, a twitterThread when the " +
	"caption is too long for one post. Leave a shared field OUT whenever the generic version is already " +
	"right there: an override that merely copies the generic post freezes it, so a later edit to the " +
	"caption silently stops reaching that platform.\n" +
	"Then say in ONE line which platforms you wrote and which you deliberately left inheriting, and why " +
	"— not the captions again. They can see them."
