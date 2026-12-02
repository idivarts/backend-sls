package trendlymodels

import (
	"fmt"
	"strings"
)

type AIConversation struct {
	ID           string `json:"id,omitempty" firestore:"-"`
	BrandID      string `json:"brandId" firestore:"brandId"`
	UserID       string `json:"userId" firestore:"userId"`
	Module       string `json:"module" firestore:"module"`
	ContextID    string `json:"contextId,omitempty" firestore:"contextId,omitempty"`
	Title        string `json:"title" firestore:"title"`
	CurrentModel string `json:"currentModel" firestore:"currentModel"`
	CreatedAt    int64  `json:"createdAt" firestore:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt" firestore:"updatedAt"`
	// CancelRequestedAt is set (epoch millis) when the user asks to interrupt the
	// in-flight AI turn. A running turn started before this timestamp cooperatively
	// aborts (see the ai chat streaming loop). Stale values are harmless: a new
	// turn only honors a marker whose timestamp is >= its own start time.
	CancelRequestedAt int64 `json:"cancelRequestedAt,omitempty" firestore:"cancelRequestedAt,omitempty"`
}

type AIMessage struct {
	Role string `json:"role" firestore:"role"`
	// UserID/BrandID are denormalized onto every message doc so the Firestore
	// security rules can authorize a client read without a get() on the parent
	// conversation. Stamped by AppendMessage (falls back to the conversation's
	// own values when a caller leaves them empty).
	UserID  string `json:"userId,omitempty" firestore:"userId,omitempty"`
	BrandID string `json:"brandId,omitempty" firestore:"brandId,omitempty"`
	// ClientMsgID echoes the id the client generated for an optimistic user
	// bubble, so the Firestore snapshot can reconcile (dedupe) it on arrival.
	ClientMsgID string `json:"clientMsgId,omitempty" firestore:"clientMsgId,omitempty"`
	Content     string `json:"content" firestore:"content"`
	Model       string `json:"model,omitempty" firestore:"model,omitempty"`
	// FocusedText is the legacy plain-string focus (kept for back-compat). New
	// clients send the structured Focus list below; the string is still derived
	// and sent as a prompt fallback so an un-migrated backend/reader still works.
	FocusedText string `json:"focusedText,omitempty" firestore:"focusedText,omitempty"`
	// Focus is the structured "what the user pointed the AI at" for this message
	// (design element / strategy passage / calendar post / comment, with optional
	// inheritance). Persisted so the reference survives reload and can be rendered
	// back into the UI. Mirror of the frontend `Focus` type (types/focus.ts).
	Focus []AIFocus `json:"focus,omitempty" firestore:"focus,omitempty"`
	// ImageURL is the legacy single-image field (kept for back-compat). New code
	// uses Images (multi). On a user message Images are vision input the user
	// attached; on an assistant message they are generated/referenced image URLs.
	// Shared by the AIChatPanel-images and MediaStage threaded-generation flows —
	// always CloudFront/S3 URLs, never base64.
	ImageURL   string     `json:"imageUrl,omitempty" firestore:"imageUrl,omitempty"`
	Images     []string   `json:"images,omitempty" firestore:"images,omitempty"`
	TokenCount int        `json:"tokenCount,omitempty" firestore:"tokenCount,omitempty"`
	Timestamp  int64      `json:"timestamp" firestore:"timestamp"`
	Control    *AIControl `json:"control,omitempty" firestore:"control,omitempty"`
}

// AIControl is an optional structured answer control attached to an assistant
// message. It lets the AI ask a question with real UI controls instead of plain
// text — either a set of selectable options or a typed/validated input field.
// Available to every module (see ai package client tools ask_options/ask_input).
type AIControl struct {
	// Kind is "options" or "input".
	Kind string `json:"kind" firestore:"kind"`

	// Options-control fields.
	SelectionType string            `json:"selectionType,omitempty" firestore:"selectionType,omitempty"` // "single" | "multi"
	Options       []AIControlOption `json:"options,omitempty" firestore:"options,omitempty"`
	AllowCustom   bool              `json:"allowCustom,omitempty" firestore:"allowCustom,omitempty"`

	// Input-control fields.
	InputType   string `json:"inputType,omitempty" firestore:"inputType,omitempty"` // "text" | "phone" | "url" | "email"
	Placeholder string `json:"placeholder,omitempty" firestore:"placeholder,omitempty"`
	Optional    bool   `json:"optional,omitempty" firestore:"optional,omitempty"`
}

type AIControlOption struct {
	Label string `json:"label" firestore:"label"`
	Value string `json:"value" firestore:"value"`
}

// AIFocus mirrors the frontend `Focus` (types/focus.ts): a structured target the
// user pointed the AI at, plus its human display label.
type AIFocus struct {
	ID        string      `json:"id,omitempty" firestore:"id,omitempty"`
	FocusText string      `json:"focusText,omitempty" firestore:"focusText,omitempty"`
	FocusArea AIFocusArea `json:"focusArea" firestore:"focusArea"`
}

// AIFocusArea mirrors the frontend `FocusArea` discriminated union. Fields are
// flattened with a `Type` discriminator; only the fields relevant to a given
// Type are populated. `Inherits` supports a comment focus that itself points at
// another area (a design element, a strategy passage, …).
type AIFocusArea struct {
	Type string `json:"type" firestore:"type"`

	// content / design / calendar
	ContentID   string `json:"contentId,omitempty" firestore:"contentId,omitempty"`
	Title       string `json:"title,omitempty" firestore:"title,omitempty"`
	ContentType string `json:"contentType,omitempty" firestore:"contentType,omitempty"`
	Date        string `json:"date,omitempty" firestore:"date,omitempty"`

	// film-element — an element of a Design Studio v3 FILM.
	//
	// Separate from design-element, which addresses an element of a
	// CONTENT's own HTML design revision by contentId. A film is a
	// first-class object with its own id, and putting a designId in
	// ContentID would have every reader of a focus — the prompt, the
	// tools, the message history — believing a content exists that does
	// not.
	DesignID string `json:"designId,omitempty" firestore:"designId,omitempty"`
	SceneID  string `json:"sceneId,omitempty" firestore:"sceneId,omitempty"`
	Tag      string `json:"tag,omitempty" firestore:"tag,omitempty"`

	// AssetID names a piece of the brand's media the user pointed at —
	// today a video they attached to the message. The bytes never go in
	// the prompt: the model reads what was learned about the footage with
	// get_footage, which is the whole reason an attached video is a focus
	// and not an image URL.
	AssetID string `json:"assetId,omitempty" firestore:"assetId,omitempty"`

	// design-element
	RevisionID string `json:"revisionId,omitempty" firestore:"revisionId,omitempty"`
	ElementID  string `json:"elementId,omitempty" firestore:"elementId,omitempty"`
	SlideIndex *int   `json:"slideIndex,omitempty" firestore:"slideIndex,omitempty"`
	SlideCount *int   `json:"slideCount,omitempty" firestore:"slideCount,omitempty"`
	DocType    string `json:"docType,omitempty" firestore:"docType,omitempty"`
	Text       string `json:"text,omitempty" firestore:"text,omitempty"`

	// strategy-snippet
	StrategyID  string `json:"strategyId,omitempty" firestore:"strategyId,omitempty"`
	Snippet     string `json:"snippet,omitempty" firestore:"snippet,omitempty"`
	AnchorStart *int   `json:"anchorStart,omitempty" firestore:"anchorStart,omitempty"`
	AnchorEnd   *int   `json:"anchorEnd,omitempty" firestore:"anchorEnd,omitempty"`

	// comment
	CommentID string       `json:"commentId,omitempty" firestore:"commentId,omitempty"`
	Inherits  *AIFocusArea `json:"inherits,omitempty" firestore:"inherits,omitempty"`
}

func clipFocusStr(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// Describe returns a precise human description of a focus target. Mirror of the
// frontend describeFocusArea (types/focus.ts).
func (a AIFocusArea) Describe() string {
	switch a.Type {
	case "design-element":
		where := ""
		if a.SlideIndex != nil {
			where = fmt.Sprintf(" on slide %d", *a.SlideIndex+1)
			if a.SlideCount != nil {
				where += fmt.Sprintf("/%d", *a.SlideCount)
			}
		}
		reads := ""
		if strings.TrimSpace(a.Text) != "" {
			reads = fmt.Sprintf(", which reads: %q", clipFocusStr(a.Text, 160))
		}
		return fmt.Sprintf("a design element (id: %s)%s of content %s%s", a.ElementID, where, a.ContentID, reads)
	case "footage":
		// ── Why this says so much ───────────────────────────────────────
		// A model handed "a video" does nothing with it. It has no eyes on
		// the file and no reason to believe anything knows what is in it,
		// so it asks the user to describe their own upload. The one thing
		// that changes that is being told the id and the verb.
		name := strings.TrimSpace(a.Text)
		if name == "" {
			name = "a video"
		}
		return fmt.Sprintf("%s, a video the user ATTACHED to this message "+
			"(assetId %s). You cannot see it, but it has been analysed: call "+
			"get_footage to read its length, its transcript and a shot list "+
			"saying what is on screen and when. Do that before answering "+
			"anything about it, and never ask the user to describe it.",
			name, a.AssetID)

	case "film-element":
		// Named by the scene it is in, because that is how a person refers
		// to it — "the headline in the hook", not "#h1".
		where := ""
		if strings.TrimSpace(a.SceneID) != "" {
			where = fmt.Sprintf(" in the %s scene", a.SceneID)
		}
		reads := ""
		if strings.TrimSpace(a.Text) != "" {
			reads = fmt.Sprintf(", which reads: %q", clipFocusStr(a.Text, 160))
		}
		tag := a.Tag
		if tag == "" {
			tag = "element"
		}
		return fmt.Sprintf("the <%s> with id %s%s of film %s%s — change THAT and nothing else",
			tag, a.ElementID, where, a.DesignID, reads)
	case "strategy-snippet":
		return fmt.Sprintf("a passage in strategy %s: %q", a.StrategyID, clipFocusStr(a.Snippet, 160))
	case "calendar-content":
		bits := []string{}
		if a.Title != "" {
			bits = append(bits, fmt.Sprintf("%q", clipFocusStr(a.Title, 80)))
		}
		if a.ContentType != "" {
			bits = append(bits, a.ContentType)
		}
		if a.Date != "" {
			bits = append(bits, a.Date)
		}
		extra := ""
		if len(bits) > 0 {
			extra = " (" + strings.Join(bits, ", ") + ")"
		}
		return fmt.Sprintf("the scheduled post %s%s", a.ContentID, extra)
	case "content":
		title := ""
		if a.Title != "" {
			title = fmt.Sprintf(" (%q)", clipFocusStr(a.Title, 80))
		}
		return fmt.Sprintf("content %s%s", a.ContentID, title)
	case "comment":
		t := ""
		if strings.TrimSpace(a.Text) != "" {
			t = fmt.Sprintf(": %q", clipFocusStr(a.Text, 160))
		}
		inh := ""
		if a.Inherits != nil {
			inh = ", which refers to " + a.Inherits.Describe()
		}
		return fmt.Sprintf("comment %s%s%s", a.CommentID, t, inh)
	default:
		return "the referenced item"
	}
}

// RenderFocusList joins a focus list into one description string.
func RenderFocusList(focus []AIFocus) string {
	if len(focus) == 0 {
		return ""
	}
	parts := make([]string, 0, len(focus))
	for _, f := range focus {
		parts = append(parts, f.FocusArea.Describe())
	}
	return strings.Join(parts, "; ")
}

// FocusNote is the compact inline prefix carrying a (user) message's focus into
// the conversation history the model reads — so a focused reference persists
// across turns (a later "move this" still knows which element/slide). Empty when
// the message has no focus. Prefers the structured focus, falls back to the
// legacy plain string.
func (m AIMessage) FocusNote() string {
	if s := RenderFocusList(m.Focus); s != "" {
		return "[Focused on: " + s + "]"
	}
	if s := strings.TrimSpace(m.FocusedText); s != "" {
		return "[Focused on: " + s + "]"
	}
	return ""
}
