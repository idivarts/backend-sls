package ai

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	readtools "github.com/idivarts/backend-sls/internal/trendlyapis/ai/tools"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// maxToolSteps caps the agentic loop so a misbehaving model can't spin forever
// calling server tools without ever producing a user-facing turn.
//
// 14, not 8, since design work became a render-and-look loop: authoring costs a
// step, every look costs another, and a correction costs a third, so even two
// rounds of "render, inspect, fix" plus a get_design_html and the closing reply
// runs past 8. The real ceiling on a runaway turn is the WS Lambda's 900s
// timeout; this only has to stop a model that loops with nothing to say.
const maxToolSteps = 14

// handleStopWS records a cancel request for the conversation's in-flight turn.
// The turn runs synchronously in a different WS (Lambda) invocation, so we can't
// touch its context directly — we drop a Firestore marker the streaming loop
// polls and honors. The client returns control to the user immediately on its
// side; this just makes the server actually stop generating (and stop billing
// tokens) instead of running to completion in the background.
func handleStopWS(req WSRequest) {
	ctx := context.Background()
	if req.ConversationID == "" {
		wsErrorTo(req.ConnectionID, "conversationId is required")
		return
	}
	conv, err := openrouter.GetConversation(ctx, req.ConversationID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "conversation not found")
		return
	}
	if conv.UserID != req.UserID {
		wsErrorTo(req.ConnectionID, "forbidden")
		return
	}
	if err := openrouter.RequestCancel(ctx, conv.ID); err != nil {
		log.Printf("ai chat: request cancel: %v", err)
	}
	// Ack so the client knows the stop was received. The running turn emits its
	// own terminal `done` (with `stopped: true`) once it actually breaks; if the
	// turn had already finished, this ack is the only reply — harmless.
	wsSend(req.ConnectionID, map[string]any{
		"type":           "stop_ack",
		"conversationId": conv.ID,
	})
}

func handleMessageWS(req WSRequest) {
	ctx := context.Background()
	if req.ConversationID == "" {
		wsErrorTo(req.ConnectionID, "conversationId is required")
		return
	}

	conv, err := openrouter.GetConversation(ctx, req.ConversationID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "conversation not found")
		return
	}
	if conv.UserID != req.UserID {
		wsErrorTo(req.ConnectionID, "forbidden")
		return
	}

	brand, err := loadBrand(conv.BrandID)
	if err != nil {
		wsErrorTo(req.ConnectionID, "brand not found")
		return
	}

	// Keep the client's streaming watchdog alive for the whole turn. The turn
	// runs synchronously here and can go silent for a while (a slow server tool,
	// a slow model round-trip between tool steps) with no token deltas; the
	// heartbeat means the watchdog only fires when the turn is genuinely dead.
	stopHeartbeat := startHeartbeat(req.ConnectionID, conv.ID)
	defer stopHeartbeat()

	history, _ := openrouter.LoadHistory(ctx, conv.ID)

	systemPrompt := buildSystemPrompt(brand, conv.Module, conv.BrandID, conv.ContextID)
	// Content module: prefer the live (possibly unsaved) editor state the client
	// sends with the message over the last-saved Firestore doc, so the AI reasons
	// about exactly what's on screen right now (same pattern as content generation).
	if conv.Module == moduleContent && len(req.Payload) > 0 {
		var live liveContentPayload
		if err := decodePayload(req.Payload, &live); err == nil {
			if brief := briefFromLiveContent(live); brief != "" {
				systemPrompt = systemPromptWithLiveContent(brand, conv.BrandID, conv.ContextID, brief,
					platformList(live.Platform, live.Platforms)...)
			}
		}
	}
	// Tell the content chat there's a design and how to work with it — a small
	// REFERENCE only (revision id + shape), not the HTML itself. The model fetches
	// the full HTML on demand via get_design_html so a large design never truncates
	// the prompt.
	if conv.Module == moduleContent && conv.ContextID != "" {
		if design := currentDesignBrief(conv.BrandID, conv.ContextID); design != "" {
			systemPrompt = systemPrompt + "\n\n" + design
		}
		systemPrompt = systemPrompt + "\n\n" + scriptEditBrief
	}
	// The studio chat's context IS a film: its shape, its timeline and how to
	// change it. A reference only — the HTML comes from read_hyperframes_project
	// when the model needs it, for the same reason the content surface fetches
	// its design on demand rather than inlining it.
	if moduleIsDesignStudio(conv.Module) && conv.ContextID != "" {
		if film := designStudioBrief(conv.BrandID, conv.ContextID); film != "" {
			systemPrompt = systemPrompt + "\n\n" + film
		}
	}

	msgs := make([]openrouter.Message, 0, len(history)+2)
	msgs = append(msgs, openrouter.Message{Role: "system", Content: systemPrompt})
	msgs = append(msgs, openrouter.ToOpenRouterMessages(history)...)
	// Attach the focus to THIS (latest) user turn — not the system prompt. Models
	// weight the newest message most, so a "[Focused on: …]" prefix on the current
	// turn is respected, whereas the same info in the system prompt is often
	// treated as stale and the model re-asks "which one?".
	userContent := req.Content
	if note := (trendlymodels.AIMessage{Focus: req.Focus, FocusedText: req.FocusedText}).FocusNote(); note != "" {
		userContent = note + "\n" + req.Content
	}
	// When the user attached images, send the turn as multimodal vision input.
	if len(req.Images) > 0 {
		msgs = append(msgs, openrouter.UserMessageWithImages(userContent, req.Images))
	} else {
		msgs = append(msgs, openrouter.Message{Role: "user", Content: userContent})
	}

	if _, err := openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
		Role:        "user",
		UserID:      conv.UserID,
		BrandID:     conv.BrandID,
		ClientMsgID: req.ClientMsgID,
		Content:     req.Content,
		Images:      req.Images,
		FocusedText: req.FocusedText,
		Focus:       req.Focus,
		Timestamp:   time.Now().UnixMilli(),
	}); err != nil {
		log.Printf("ai chat: persist user msg: %v", err)
	}

	if strings.TrimSpace(conv.Title) == "" || conv.Title == "New chat" {
		title := req.Content
		if len(title) > 60 {
			title = title[:60]
		}
		_ = openrouter.UpdateConversationTitle(ctx, conv.ID, title)
	}

	// Image-bearing turns must run on a vision-capable model — route them through
	// the multimodal task (its allowed models are all vision-capable).
	chatTask := TaskForModule(conv.Module)
	switch {
	case chatTask == openrouter.TaskDesign:
		// The design surfaces author HTML layouts and animation timings, which a
		// fast chat model is measurably worse at than a reasoning one — and they
		// have to be able to SEE their own render to correct them. TaskDesign is
		// both: reasoning-grade and all vision-capable, so it also covers an
		// image-bearing turn without falling back to the multimodal lane.
		//
		// ⚠️ The studio chat is a CHAT, so TaskChat is the obvious lane and the
		// wrong one. Resolve takes the first allowed model the plan unlocks;
		// TaskDesign leads with anthropic/claude-opus-4.8 and TaskChat with
		// google/gemini-3.5-flash. Routing the studio to TaskChat would drop it
		// from Opus to Flash with nothing on screen saying so.
		chatTask = openrouter.TaskDesign
	case len(req.Images) > 0:
		chatTask = openrouter.TaskMultimodal
	}
	model, locked := pickModel(ctx, conv.BrandID, chatTask, req.Model)
	if locked {
		wsSend(req.ConnectionID, map[string]any{
			"type":           "upgrade_required",
			"conversationId": conv.ID,
			"task":           string(chatTask),
		})
		return
	}
	orgID, _ := orgIDForBrand(conv.BrandID)
	if aiTokensExhausted(orgID) {
		wsSend(req.ConnectionID, map[string]any{
			"type":           "upgrade_required",
			"reason":         "tokens_exhausted",
			"conversationId": conv.ID,
			"task":           string(chatTask),
		})
		return
	}
	if model != conv.CurrentModel {
		_ = openrouter.UpdateConversationModel(ctx, conv.ID, model)
	}

	tools := toolsForModule(conv.Module)

	// ── Cooperative cancellation ──────────────────────────────────────────
	// The user can interrupt this turn from the composer (Stop button). The stop
	// arrives on a separate WS invocation as a `cancelRequestedAt` marker on the
	// conversation; we poll it (throttled to ~1/s so it costs ~one Firestore read
	// per second of streaming) and, when it's newer than this turn's start, cancel
	// the model stream and break — committing whatever streamed so far.
	turnStart := time.Now().UnixMilli()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	cancelled := false
	lastCancelCheck := time.Now()
	checkCancel := func() {
		if cancelled {
			return
		}
		if time.Since(lastCancelCheck) < time.Second {
			return
		}
		lastCancelCheck = time.Now()
		if at, err := openrouter.GetCancelRequestedAt(ctx, conv.ID); err == nil && at >= turnStart {
			cancelled = true
			cancelStream()
		}
	}

	var fullText strings.Builder // cumulative across steps — matches what the client accumulates
	// Usage ACCUMULATED across every step of the tool loop, not just the last.
	//
	// This used to be a single `finalUsage` that each step overwrote, so a turn
	// that wrote a design, rendered a preview, inspected it and replied — four
	// model calls, up to maxToolSteps of them — was billed for ONE: the closing
	// reply, which is reliably the cheapest of the lot. The expensive steps,
	// the ones carrying the whole design document in context, were free.
	//
	// `lastUsage` is kept beside it because the WS payload reports the final
	// step's token counts to the client, which is a different question from
	// what the turn cost.
	var turnUsage openrouter.Usage
	var lastUsage *openrouter.Usage
	var pendingControl *trendlymodels.AIControl
	// Images produced by generate_image tool calls this turn — attached to the
	// committed assistant message so the chat bubble renders them from Firestore.
	var genImages []string
	// Rendered design frames produced by render_design_preview this step. They
	// are handed to the model as a following user turn, not stored on the
	// message: they are the model's working view of its own output, not content
	// the brand manager asked for.
	var previewFrames []string
	// completed is set by a terminal server tool (complete_onboarding /
	// generate_strategy_doc); the matching WS signal is chosen by module below.
	completed := false

	for step := 0; step < maxToolSteps; step++ {
		// Honor a cancel requested between steps (e.g. during a token-silent
		// server-tool phase, where OnDelta isn't firing).
		checkCancel()
		if cancelled {
			break
		}

		var stepText strings.Builder
		var toolCalls []openrouter.ToolCall
		var streamErr error

		err := openrouter.ChatCompletionStream(streamCtx, openrouter.ChatRequest{
			Model:     model,
			Messages:  msgs,
			Tools:     tools,
			Reasoning: reasoningFor(chatTask),
			MaxTokens: maxTokensFor(chatTask),
		}, openrouter.StreamCallbacks{
			OnDelta: func(delta string) {
				stepText.WriteString(delta)
				fullText.WriteString(delta)
				wsSend(req.ConnectionID, map[string]any{
					"type":           "token",
					"conversationId": conv.ID,
					"delta":          delta,
				})
				checkCancel()
			},
			OnToolCall: func(call openrouter.ToolCall) {
				toolCalls = append(toolCalls, call)
			},
			OnDone: func(u *openrouter.Usage) {
				lastUsage = u
				if u != nil {
					turnUsage.Cost += u.Cost
					turnUsage.PromptTokens += u.PromptTokens
					turnUsage.CompletionTokens += u.CompletionTokens
					turnUsage.TotalTokens += u.TotalTokens
				}
			},
			OnError: func(e error) { streamErr = e },
		})
		if err != nil {
			streamErr = err
		}
		// A cancel tears down streamCtx, which surfaces as a context error here —
		// that's an intended stop, not a failure. Break and commit the partial.
		if cancelled {
			break
		}
		if streamErr != nil {
			// The full error (status + provider body) goes to CloudWatch; the
			// user gets a sentence. Sending the raw body would be worse than the
			// silence it replaces — a 402's is several hundred characters of
			// nested JSON.
			log.Printf("ai chat stream: model=%s task=%s: %v", model, chatTask, streamErr)
			if msg := userFacingStreamError(streamErr); msg != "" {
				wsErrorTo(req.ConnectionID, msg)
			}
			return
		}

		// Partition tool calls: the first client tool is terminal; server tools
		// execute and (when alone) loop back into the model.
		var clientCall *openrouter.ToolCall
		var serverCalls []openrouter.ToolCall
		for i := range toolCalls {
			if isClientTool(toolCalls[i].Function.Name) {
				if clientCall == nil {
					c := toolCalls[i]
					clientCall = &c
				}
			} else {
				serverCalls = append(serverCalls, toolCalls[i])
			}
		}

		// Execute any server tools (e.g. set_brand_fields, complete_onboarding).
		if len(serverCalls) > 0 {
			// Echo back only the server calls we will answer, stripped of the
			// streaming-only index, so the assistant/tool messages stay balanced
			// even if a terminal client tool also appeared this step.
			echo := make([]openrouter.ToolCall, 0, len(serverCalls))
			for _, sc := range serverCalls {
				echo = append(echo, openrouter.ToolCall{
					ID:       sc.ID,
					Type:     sc.Type,
					Function: sc.Function,
				})
			}
			msgs = append(msgs, openrouter.Message{
				Role:      "assistant",
				Content:   stepText.String(),
				ToolCalls: echo,
			})
			for _, sc := range serverCalls {
				// Tell the user what's happening during this (token-silent) tool
				// call — also re-arms the client watchdog.
				wsStatus(req.ConnectionID, conv.ID, toolStatusLabel(sc.Function.Name))
				var result string
				var complete bool
				var derr error
				if sc.Function.Name == toolGenerateImage {
					var urls []string
					result, urls, derr = runChatImageTool(ctx, conv.BrandID, orgID, conv.ContextID, req.ConnectionID, conv.ID, req.Model, sc.Function.Arguments)
					genImages = append(genImages, urls...)
				} else if sc.Function.Name == toolRenderDesignPreview {
					// The frames are collected here and appended as a user turn
					// below, because a tool message carries text only.
					result, previewFrames, derr = runRenderDesignPreview(ctx, conv.BrandID, conv.ContextID, sc.Function.Arguments)
				} else {
					result, complete, derr = dispatchServerTool(ctx, conv.BrandID, conv.UserID, conv.ContextID, sc.Function.Name, sc.Function.Arguments, req.Images)
				}
				if derr != nil {
					log.Printf("ai server tool %s: %v", sc.Function.Name, derr)
				}
				if complete {
					completed = true
				}
				msgs = append(msgs, openrouter.Message{
					Role:       "tool",
					ToolCallID: sc.ID,
					Name:       sc.Function.Name,
					Content:    result,
				})
			}
			// Rendered design frames can't travel on the tool message — the
			// OpenAI-compatible tool role is text-only — so they follow as a user
			// turn carrying image parts. Without this the model gets a tool
			// result that says "here are the frames" and no frames, and
			// cheerfully reports on a design it has not seen.
			//
			// This runs AFTER every tool result is appended, not beside the one
			// that produced the frames: a provider requires one tool message per
			// tool_call_id contiguously after the assistant message, and slipping
			// a user turn into the middle of that block is a 400.
			if len(previewFrames) > 0 {
				msgs = append(msgs, openrouter.UserMessageWithImages(
					"Rendered frames of the current design, in the order listed by "+
						toolRenderDesignPreview+". Inspect them and fix anything wrong.",
					previewFrames,
				))
				previewFrames = nil
				// Looking is only worth anything on a model that can see. The
				// design lane is all vision-capable, so this is normally a no-op
				// — but it is NOT unconditional, because the multimodal lane is
				// not always the better model. Swapping a Pro brand's Opus for
				// the multimodal fallback would buy sight at the cost of the
				// reasoning that made the design good. Only rescue a model that
				// genuinely cannot see.
				if !openrouter.SupportsVision(model) {
					if visionModel, locked := pickModel(ctx, conv.BrandID, openrouter.TaskMultimodal, ""); !locked && visionModel != model {
						model = visionModel
					}
				}
			}
		}

		// A client tool ends the turn — build the control and stop.
		if clientCall != nil {
			control, question, ok := buildControl(*clientCall)
			if ok {
				if stepText.Len() == 0 && question != "" {
					// The model emitted no prose, only the tool call. Surface the
					// question text so the user sees what's being asked.
					fullText.WriteString(question)
					wsSend(req.ConnectionID, map[string]any{
						"type":           "token",
						"conversationId": conv.ID,
						"delta":          question,
					})
				}
				pendingControl = control
			}
			break
		}

		// Only server tools this step → loop so the model can use their results.
		if len(serverCalls) > 0 {
			continue
		}

		// Plain text answer, no tools → done.
		break
	}

	tokens := turnUsage.TotalTokens
	// Billed on the WHOLE turn. A cancelled turn still bills what it spent:
	// the model calls that ran were paid for either way, and only the reply
	// was thrown away.
	meterAIUsage(orgID, &turnUsage)
	// On a cancel we still persist whatever streamed so it isn't lost — unless
	// nothing came through yet (interrupted during "Thinking…"), in which case
	// there's no assistant bubble to write.
	var assistantMsgID string
	if !(cancelled && strings.TrimSpace(fullText.String()) == "" && len(genImages) == 0 && pendingControl == nil) {
		assistantMsgID, _ = openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
			Role:       "assistant",
			UserID:     conv.UserID,
			BrandID:    conv.BrandID,
			Content:    fullText.String(),
			Images:     genImages,
			Model:      model,
			TokenCount: tokens,
			Control:    pendingControl,
			Timestamp:  time.Now().UnixMilli(),
		})
	}

	if pendingControl != nil {
		wsSend(req.ConnectionID, map[string]any{
			"type":           "control",
			"conversationId": conv.ID,
			"control":        pendingControl,
		})
	}
	if completed {
		signal := "onboarding_complete"
		if conv.Module == moduleStrategy {
			signal = "strategy_ready"
		}
		wsSend(req.ConnectionID, map[string]any{
			"type":           signal,
			"conversationId": conv.ID,
		})
	}

	// The client reconciles its optimistic bubbles against Firestore using these
	// ids: messageId = the committed assistant doc, clientMsgId = the user's
	// optimistic bubble it can now drop in favor of the synced doc.
	wsSend(req.ConnectionID, map[string]any{
		"type":           "done",
		"conversationId": conv.ID,
		"messageId":      assistantMsgID,
		"clientMsgId":    req.ClientMsgID,
		"images":         genImages,
		"usage":          lastUsage,
		"stopped":        cancelled,
	})
}

// toolsForModule returns the tools available to a conversation. Answer-control
// tools (ask_options / ask_input) are available everywhere; onboarding adds the
// brand-building server tools.
func toolsForModule(module string) []openrouter.Tool {
	tools := clientTools()
	// The brand-memory tool is available in every module so the AI can capture
	// durable brand facts from any conversation.
	tools = append(tools, memoryServerTools()...)
	if module == moduleOnboarding {
		tools = append(tools, onboardingServerTools()...)
	}
	if module == moduleStrategy {
		tools = append(tools, strategyServerTools()...)
	}
	if module == moduleCalendar {
		tools = append(tools, calendarServerTools()...)
	}
	// Image generation is offered on the content-creation chat surfaces.
	if moduleHasImageGen(module) {
		tools = append(tools, imageGenServerTools()...)
	}
	// The AI-Studio HTML design editor + audio generation live on the content module.
	if moduleHasStudio(module) {
		tools = append(tools, designServerTools()...)
		// Design Studio v3 authoring, offered alongside v2 rather than in
		// place of it. Both are live until Phase 6, and the model picks by
		// which it was given: write_hyperframes_project takes a designId,
		// generate_design works on the content's own design revision.
		tools = append(tools, hyperframesServerTools()...)
		tools = append(tools, audioServerTools()...)
		// The timeline. `get_footage` could already say which part of a take
		// was the good part and then do nothing about it; these two let the
		// model place it.
		tools = append(tools, timelineServerTools()...)
		// The script lives on the same surface as the design and had no way to
		// be edited from the chat, so asking for a tighter hook produced a good
		// revision in the conversation and nothing in the editor.
		tools = append(tools, scriptServerTools()...)
	}
	// ── The Design Studio's own film ─────────────────────────────────────
	// Deliberately NOT the v2 design tools above: those work on a content's
	// own HTML design revision, this works on a v3 Hyperframes project, and
	// a model handed both would call generate_design on a designId it has no
	// business with and quietly replace a film with a slide.
	if moduleIsDesignStudio(module) {
		tools = append(tools, designStudioTools()...)
	}
	// On-demand read-only fetch tools (content, analytics, inbox, strategy,
	// account, assets, billing) let the AI ground its output in the brand's real
	// data. Available on the planner surfaces — not during onboarding (no data
	// yet) nor on the lean media image-gen surface.
	if module != moduleOnboarding && module != moduleMedia {
		tools = append(tools, readtools.AllTools()...)
	}
	return tools
}

type httpMessageReq struct {
	Content     string                  `json:"content" binding:"required"`
	FocusedText string                  `json:"focusedText"`
	Focus       []trendlymodels.AIFocus `json:"focus"`
	Model       string                  `json:"model"`
}

func HTTPMessage(c *gin.Context) {
	conversationID := c.Param("conversationId")
	if conversationID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "conversationId required"})
		return
	}
	managerID, _ := middlewares.GetUserId(c)

	var req httpMessageReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx := c.Request.Context()
	conv, err := openrouter.GetConversation(ctx, conversationID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "conversation not found"})
		return
	}
	if conv.UserID != managerID {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}

	brand, err := loadBrand(conv.BrandID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brand not found"})
		return
	}

	history, _ := openrouter.LoadHistory(ctx, conv.ID)
	systemPrompt := buildSystemPrompt(brand, conv.Module, conv.BrandID, conv.ContextID)

	msgs := []openrouter.Message{{Role: "system", Content: systemPrompt}}
	msgs = append(msgs, openrouter.ToOpenRouterMessages(history)...)
	// Attach focus to the latest user turn (not the system prompt) — see the WS
	// handler for why.
	httpUserContent := req.Content
	if note := (trendlymodels.AIMessage{Focus: req.Focus, FocusedText: req.FocusedText}).FocusNote(); note != "" {
		httpUserContent = note + "\n" + req.Content
	}
	msgs = append(msgs, openrouter.Message{Role: "user", Content: httpUserContent})

	httpTask := TaskForModule(conv.Module)
	model, locked := pickModel(ctx, conv.BrandID, httpTask, req.Model)
	if locked {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "task": httpTask})
		return
	}

	orgID, _ := orgIDForBrand(conv.BrandID)
	if aiTokensExhausted(orgID) {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": "upgrade_required", "reason": "tokens_exhausted", "task": httpTask})
		return
	}

	resp, err := openrouter.ChatCompletion(ctx, openrouter.ChatRequest{
		Model:    model,
		Messages: msgs,
	})
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	meterAIUsage(orgID, resp.Usage)

	answer := ""
	if len(resp.Choices) > 0 {
		answer = resp.Choices[0].Message.Content
	}

	_, _ = openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
		Role: "user", Content: req.Content, FocusedText: req.FocusedText, Focus: req.Focus,
		Timestamp: time.Now().UnixMilli(),
	})
	_, _ = openrouter.AppendMessage(ctx, conv.ID, trendlymodels.AIMessage{
		Role: "assistant", Content: answer, Model: model,
		Timestamp: time.Now().UnixMilli(),
	})
	_ = openrouter.UpdateConversationModel(ctx, conv.ID, model)

	c.JSON(http.StatusOK, gin.H{
		"conversationId": conv.ID,
		"content":        answer,
		"model":          model,
		"usage":          resp.Usage,
	})
}
