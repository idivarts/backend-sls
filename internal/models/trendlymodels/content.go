package trendlymodels

import (
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/firestore"
	firestoredb "github.com/idivarts/backend-sls/pkg/firebase/firestore"
	"google.golang.org/api/iterator"
)

// Content mirrors the brand-app content document at
// brands/{brandId}/contents/{contentId}. Only the fields the backend
// publishing pipeline needs are modelled here.

// Media-lane values for Content.Source — how the current media was produced.
// Keep in sync with shared-libs firestore/trendly-pro/models/contents.ts.
const (
	// ContentSourceAIDesign is an HTML design authored in the Design Studio.
	ContentSourceAIDesign = "ai"
	// ContentSourceAIImage is photoreal image(s) from AI image generation.
	ContentSourceAIImage = "ai-image"
	// ContentSourceUpload is asset(s) the user picked themselves.
	ContentSourceUpload = "upload"
	// ContentSourceCanva is a design made in Canva via the deep-edit bridge.
	ContentSourceCanva = "canva"
)

type ContentAttachment struct {
	Type     string `json:"type" firestore:"type"`
	ImageURL string `json:"imageUrl,omitempty" firestore:"imageUrl"`
	PlayURL  string `json:"playUrl,omitempty" firestore:"playUrl"`
	AppleURL string `json:"appleUrl,omitempty" firestore:"appleUrl"`
	// ThumbURL is a small WebP copy of ImageURL written by the render worker,
	// for the strips and calendars that draw a 1080px render at ~128px.
	// Optional everywhere: uploads and older renders have none.
	ThumbURL string `json:"thumbUrl,omitempty" firestore:"thumbUrl,omitempty"`
}

type ContentDestination struct {
	SocialAccountID string `json:"socialAccountId" firestore:"socialAccountId"`
	Platform        string `json:"platform" firestore:"platform"`
	Username        string `json:"username,omitempty" firestore:"username"`
}

// ContentPlatformOptions holds per-platform publishing extras that don't fit the
// shared caption/attachment model. Optional; only the fields for a content's
// targeted platforms are read at publish time. Mirrors the frontend
// IPlatformOptions (a flat, prefix-namespaced bag) — keep the two in sync.
type ContentPlatformOptions struct {
	// Instagram
	InstagramLocation     string `json:"instagramLocation,omitempty" firestore:"instagramLocation,omitempty"`
	InstagramAltText      string `json:"instagramAltText,omitempty" firestore:"instagramAltText,omitempty"`
	InstagramFirstComment string `json:"instagramFirstComment,omitempty" firestore:"instagramFirstComment,omitempty"`
	// Facebook
	FacebookFirstComment string `json:"facebookFirstComment,omitempty" firestore:"facebookFirstComment,omitempty"`
	// LinkedIn (personal + page)
	LinkedInVisibility   string `json:"linkedinVisibility,omitempty" firestore:"linkedinVisibility,omitempty"` // PUBLIC|CONNECTIONS|LOGGED_IN
	LinkedInFirstComment string `json:"linkedinFirstComment,omitempty" firestore:"linkedinFirstComment,omitempty"`
	LinkedInAltText      string `json:"linkedinAltText,omitempty" firestore:"linkedinAltText,omitempty"`
	// Twitter / X — a thread of >1 entry publishes as a self-reply chain.
	TwitterThread        []string `json:"twitterThread,omitempty" firestore:"twitterThread,omitempty"`
	TwitterReplySettings string   `json:"twitterReplySettings,omitempty" firestore:"twitterReplySettings,omitempty"`
	TwitterQuoteTweetID  string   `json:"twitterQuoteTweetId,omitempty" firestore:"twitterQuoteTweetId,omitempty"`
	TwitterAltText       string   `json:"twitterAltText,omitempty" firestore:"twitterAltText,omitempty"`
	// YouTube — a video needs a title + visibility distinct from the caption.
	YouTubeTitle       string   `json:"youtubeTitle,omitempty" firestore:"youtubeTitle,omitempty"`
	YouTubeDescription string   `json:"youtubeDescription,omitempty" firestore:"youtubeDescription,omitempty"`
	YouTubeTags        []string `json:"youtubeTags,omitempty" firestore:"youtubeTags,omitempty"`
	YouTubeCategoryID  string   `json:"youtubeCategoryId,omitempty" firestore:"youtubeCategoryId,omitempty"`
	YouTubePrivacy     string   `json:"youtubePrivacy,omitempty" firestore:"youtubePrivacy,omitempty"` // public|private|unlisted
	YouTubeMadeForKids bool     `json:"youtubeMadeForKids,omitempty" firestore:"youtubeMadeForKids,omitempty"`
	YouTubePlaylistID  string   `json:"youtubePlaylistId,omitempty" firestore:"youtubePlaylistId,omitempty"`
	// Reddit — a submission needs a target subreddit + title (+ optional flair).
	RedditSubreddit   string `json:"redditSubreddit,omitempty" firestore:"redditSubreddit,omitempty"`
	RedditTitle       string `json:"redditTitle,omitempty" firestore:"redditTitle,omitempty"`
	RedditFlairID     string `json:"redditFlairId,omitempty" firestore:"redditFlairId,omitempty"`
	RedditFlairText   string `json:"redditFlairText,omitempty" firestore:"redditFlairText,omitempty"`
	RedditNSFW        bool   `json:"redditNsfw,omitempty" firestore:"redditNsfw,omitempty"`
	RedditSpoiler     bool   `json:"redditSpoiler,omitempty" firestore:"redditSpoiler,omitempty"`
	RedditSendReplies bool   `json:"redditSendReplies,omitempty" firestore:"redditSendReplies,omitempty"`
}

// ContentPublishResult is the per-destination outcome of a publish run, written
// back onto the content doc so the brand app can show which socials went live,
// which are still in flight, and which failed (with a human error). One entry
// per targeted destination. The frontend renders these rows live via its
// Firestore subscription; see trendly-brands PublishStatusPanel.
type ContentPublishResult struct {
	SocialAccountID string `json:"socialAccountId,omitempty" firestore:"socialAccountId,omitempty"`
	Platform        string `json:"platform" firestore:"platform"`
	Username        string `json:"username,omitempty" firestore:"username,omitempty"`
	// Status: "publishing" (in flight) | "published" | "failed" | "skipped".
	Status string `json:"status" firestore:"status"`
	PostID string `json:"postId,omitempty" firestore:"postId,omitempty"`
	URL    string `json:"url,omitempty" firestore:"url,omitempty"`
	Error  string `json:"error,omitempty" firestore:"error,omitempty"`
	// ErrorKind lets the UI pick the right recovery action:
	// "validation" (user must fix the content) | "transient" (retry) | "auth"
	// (reconnect the account).
	ErrorKind string `json:"errorKind,omitempty" firestore:"errorKind,omitempty"`
	At        int64  `json:"at,omitempty" firestore:"at,omitempty"`
}

// ContentImageGeneration tracks the live state of an AI image-generation job on
// the content doc. It is written by the websocket image handler so the brand app
// can render progress and the finished image from its Firestore subscription —
// independent of the websocket connection that kicked the job off.
type ContentImageGeneration struct {
	Status         string `json:"status" firestore:"status"` // "generating" | "done" | "error"
	Prompt         string `json:"prompt,omitempty" firestore:"prompt"`
	Error          string `json:"error,omitempty" firestore:"error"`
	RequestedCount int    `json:"requestedCount,omitempty" firestore:"requestedCount"`
	CompletedCount int    `json:"completedCount,omitempty" firestore:"completedCount"`
	StartedAt      int64  `json:"startedAt,omitempty" firestore:"startedAt"`
	UpdatedAt      int64  `json:"updatedAt,omitempty" firestore:"updatedAt"`
}

type Content struct {
	ID            string        `json:"id,omitempty" firestore:"-"`
	Title         string        `json:"title" firestore:"title"`
	Caption       string        `json:"caption,omitempty" firestore:"caption"`
	Hashtags      string        `json:"hashtags,omitempty" firestore:"hashtags"`
	Script        string        `json:"script,omitempty" firestore:"script"`
	Description   string        `json:"description,omitempty" firestore:"description"`
	Status        string        `json:"status" firestore:"status"`
	ContentFormat ContentFormat `json:"contentFormat" firestore:"contentFormat"`
	// Platforms this content is planned for (the publishing INTENT). Each
	// Destination below must target one of these platforms.
	Platforms []Platform `json:"platforms,omitempty" firestore:"platforms"`
	// Platform is the deprecated legacy single-platform field (capitalised
	// string, e.g. "Instagram"). Superseded by Platforms; read for back-compat
	// coercion of old docs only — never written by new code.
	Platform   string `json:"platform,omitempty" firestore:"platform"`
	ManagerID  string `json:"managerId,omitempty" firestore:"managerId"`
	StrategyID string `json:"strategyId,omitempty" firestore:"strategyId"`
	// ContentPillars is AI-write-only: populated when content is authored by AI
	// (push-to-calendar or the calendar chat's create_content tool). No UI may
	// let a user add or edit this field.
	ContentPillars   []string                `json:"contentPillars,omitempty" firestore:"contentPillars,omitempty"`
	PostingTimeStamp int64                   `json:"postingTimeStamp,omitempty" firestore:"postingTimeStamp"`
	IsArchived       bool                    `json:"isArchived,omitempty" firestore:"isArchived"`
	Attachments      []ContentAttachment     `json:"attachments,omitempty" firestore:"attachments"`
	Destinations     []ContentDestination    `json:"destinations,omitempty" firestore:"destinations"`
	PlatformOptions  *ContentPlatformOptions `json:"platformOptions,omitempty" firestore:"platformOptions,omitempty"`
	ImageGeneration  *ContentImageGeneration `json:"imageGeneration,omitempty" firestore:"imageGeneration"`
	// MediaConversationID is the dedicated AI thread (ai_conversations doc,
	// module="media") for this content's image generate/enhance iterations.
	// Stamped on first generation, loaded directly on enhance (no index needed).
	MediaConversationID string `json:"mediaConversationId,omitempty" firestore:"mediaConversationId,omitempty"`

	// ── AI Studio (HTML design editor) ──
	// Source records how the current media was produced — the authoritative
	// "media lane" of a content, driving which creation surface the app shows:
	//   "ai"       → HTML design authored in the Design Studio (render via DesignRef)
	//   "ai-image" → photoreal image(s) from AI image generation (see ImageGeneration)
	//   "upload"   → asset(s) the user picked themselves
	//   "canva"    → designed in Canva via the deep-edit bridge
	//   ""         → legacy content written before this field was stamped; the app
	//                falls back to deriving the lane from DesignRef/Attachments.
	// Keep in sync with shared-libs firestore/trendly-pro/models/contents.ts.
	Source string `json:"source,omitempty" firestore:"source,omitempty"`
	// DesignRef points at the CURRENT HTML design revision + its captured render.
	DesignRef *ContentDesignRef `json:"designRef,omitempty" firestore:"designRef,omitempty"`
	// CompositionRef points at the CURRENT composition (timeline) revision.
	//
	// Present only once something has AUTHORED a timeline. A video content with
	// a design and no composition still renders through the composition path —
	// the worker derives a single-clip composition from the design in memory —
	// so the absence of this field means "nobody has edited the timeline", not
	// "this content predates timelines".
	CompositionRef *ContentCompositionRef `json:"compositionRef,omitempty" firestore:"compositionRef,omitempty"`
	// DesignV3Ref points at this content's Design Studio v3 film.
	//
	// Unrelated to DesignRef and CompositionRef above, which are v2: those point
	// at revisions stored UNDER this content, while a v3 design is its own
	// document at brands/{brandId}/designs/{designId} and merely carries this
	// content's id. A content has one kind or the other, because only one
	// surface authored it.
	//
	// See design_content.go — it has two writers and they merge.
	DesignV3Ref *ContentDesignV3Ref `json:"designV3Ref,omitempty" firestore:"designV3Ref,omitempty"`
	// StudioRef points at the content's Design Studio document.
	//
	// The studio supersedes DesignRef + CompositionRef: those two were a
	// single HTML document and a separate timeline that both claimed to say
	// what scene 3 was. Both stay for content authored before the studio, and
	// Phase 5 retires them.
	//
	// ⚠️ The counts on it are a CACHE, and the document is client-writable.
	// Anything that charges or publishes recomputes from the scenes.
	StudioRef *StudioRef `json:"studioRef,omitempty" firestore:"studioRef,omitempty"`
	// Audio holds the generated music/voiceover attached to a video content.
	Audio *ContentAudio `json:"audio,omitempty" firestore:"audio,omitempty"`
	// Canva deep-edit bridge references (Module 3).
	CanvaDesignID    string `json:"canvaDesignId,omitempty" firestore:"canvaDesignId,omitempty"`
	ExportedAssetRef string `json:"exportedAssetRef,omitempty" firestore:"exportedAssetRef,omitempty"`

	ScheduleMode         string            `json:"scheduleMode,omitempty" firestore:"scheduleMode"`
	ScheduledAt          int64             `json:"scheduledAt,omitempty" firestore:"scheduledAt"`
	ScheduleExecutionArn string            `json:"scheduleExecutionArn,omitempty" firestore:"scheduleExecutionArn"`
	PublishedIds         map[string]string `json:"publishedIds,omitempty" firestore:"publishedIds"`
	PublishError         string            `json:"publishError,omitempty" firestore:"publishError"`
	// PublishResults holds the per-destination outcome of the latest publish run
	// (in-flight, published, or failed with a reason). Source of truth for the
	// brand app's per-social publish status UI.
	PublishResults []ContentPublishResult `json:"publishResults,omitempty" firestore:"publishResults"`
	PostedURL      string                 `json:"postedUrl,omitempty" firestore:"postedUrl"`
	Metrics        map[string]interface{} `json:"metrics,omitempty" firestore:"metrics"`
	CreatedAt      int64                  `json:"createdAt,omitempty" firestore:"createdAt"`
	UpdatedAt      int64                  `json:"updatedAt,omitempty" firestore:"updatedAt"`
}

func contentsCollection(brandID string) *firestore.CollectionRef {
	return firestoredb.Client.Collection(fmt.Sprintf("brands/%s/contents", brandID))
}

// normalize back-fills the new shape from legacy fields on read so old
// documents (which stored a single capitalised `platform` string) behave like
// new ones. Mutates the receiver in place.
func (ct *Content) normalize() {
	if len(ct.Platforms) == 0 && ct.Platform != "" {
		if p, ok := NormalizePlatform(ct.Platform); ok {
			ct.Platforms = []Platform{p}
		}
	}
	if ct.ContentFormat != "" {
		ct.ContentFormat = NormalizeContentFormat(ct.ContentFormat)
	}
}

// GetContent reads a single content document for a brand, populating ID.
func GetContent(brandID, contentID string) (*Content, error) {
	doc, err := contentsCollection(brandID).Doc(contentID).Get(context.Background())
	if err != nil {
		return nil, err
	}
	var ct Content
	if err := doc.DataTo(&ct); err != nil {
		return nil, err
	}
	ct.ID = doc.Ref.ID
	ct.normalize()
	return &ct, nil
}

// CreateContent adds a new content document and returns its generated id. The
// caller supplies the field map (calendar/onboarding/push-to-calendar all stamp
// their own seed fields); createdAt/updatedAt are filled in only when absent.
func CreateContent(ctx context.Context, brandID string, fields map[string]interface{}) (string, error) {
	now := time.Now().UnixMilli()
	if _, ok := fields["createdAt"]; !ok {
		fields["createdAt"] = now
	}
	if _, ok := fields["updatedAt"]; !ok {
		fields["updatedAt"] = now
	}
	ref, _, err := contentsCollection(brandID).Add(ctx, fields)
	if err != nil {
		return "", err
	}
	return ref.ID, nil
}

// UpsertContentAt writes a content document at a caller-chosen id, creating it
// if absent and merging into it if present.
//
// CreateContent generates an id, which is right for anything a user makes. A
// fixture needs the opposite: a stable id it can look up and rewrite across
// runs, so repeated seeding does not pile up near-identical documents. Merge
// semantics mean re-seeding refreshes the fields it names and leaves anything
// a test wrote afterwards alone.
func UpsertContentAt(ctx context.Context, brandID, contentID string, fields map[string]interface{}) error {
	now := time.Now().UnixMilli()
	if _, ok := fields["createdAt"]; !ok {
		fields["createdAt"] = now
	}
	fields["updatedAt"] = now
	_, err := contentsCollection(brandID).Doc(contentID).Set(ctx, fields, firestore.MergeAll)
	return err
}

// UpdateContent applies a partial update to a content document, always bumping
// updatedAt. Callers build the []firestore.Update; the Firestore call lives here.
func UpdateContent(ctx context.Context, brandID, contentID string, updates []firestore.Update) error {
	updates = append(updates, firestore.Update{Path: "updatedAt", Value: time.Now().UnixMilli()})
	_, err := contentsCollection(brandID).Doc(contentID).Update(ctx, updates)
	return err
}

// UpdateContentFields merge-updates the given fields on a content document and
// always bumps updatedAt.
func UpdateContentFields(brandID, contentID string, fields map[string]interface{}) error {
	fields["updatedAt"] = time.Now().UnixMilli()
	_, err := contentsCollection(brandID).
		Doc(contentID).
		Set(context.Background(), fields, firestore.MergeAll)
	return err
}

// ListContentInRange returns a brand's content whose postingTimeStamp falls in
// [start, end), ordered ascending. When includeArchived is false, archived
// (soft-deleted) items are skipped. Each item carries its document ID.
// ListRecentContent returns a brand's most recently touched content.
//
// Ordered by updatedAt rather than filtered by postingTimeStamp, and that is
// the whole point of it existing beside ListContentInRange. A Firestore range
// filter SKIPS documents missing the field entirely, so a posting-time range
// cannot see an unscheduled draft at all — and on a real dev brand that was 0
// of 10 contents, while updatedAt covered 10 of 10 and 109 of 109 on another.
// Anything that wants "what has this brand got", rather than "what is on the
// calendar between these dates", has to come through here.
func ListRecentContent(ctx context.Context, brandID string, limit int) ([]Content, error) {
	if limit <= 0 {
		limit = 60
	}
	iter := contentsCollection(brandID).
		OrderBy("updatedAt", firestore.Desc).
		Limit(limit).
		Documents(ctx)
	defer iter.Stop()

	out := []Content{}
	for {
		doc, err := iter.Next()
		if err != nil {
			break
		}
		var ct Content
		if err := doc.DataTo(&ct); err != nil {
			continue
		}
		ct.ID = doc.Ref.ID
		out = append(out, ct)
	}
	return out, nil
}

func ListContentInRange(ctx context.Context, brandID string, start, end int64, includeArchived bool) ([]Content, error) {
	iter := contentsCollection(brandID).
		Where("postingTimeStamp", ">=", start).
		Where("postingTimeStamp", "<", end).
		OrderBy("postingTimeStamp", firestore.Asc).
		Documents(ctx)
	defer iter.Stop()

	out := []Content{}
	for {
		doc, err := iter.Next()
		if err != nil {
			break
		}
		var ct Content
		if err := doc.DataTo(&ct); err != nil {
			continue
		}
		if ct.IsArchived && !includeArchived {
			continue
		}
		ct.ID = doc.Ref.ID
		ct.normalize()
		out = append(out, ct)
	}
	return out, nil
}

// protectedContentStatuses are content lifecycle states that push-to-calendar's
// "replace existing window" path must NEVER delete. Anything the user has already
// committed to publishing — scheduled, approved-for-scheduling, or already
// posted — is preserved; only unscheduled drafts get cleared.
var protectedContentStatuses = map[string]bool{
	"scheduled": true,
	"approved":  true,
	"posted":    true,
}

// DeleteContentInRange deletes content documents whose postingTimeStamp falls in
// [start, end), skipping any item the user has already committed to publishing
// (scheduled / approved / posted, or anything with an active schedule execution
// or published platform ids). Returns the deleted document ids. Used by
// push-to-calendar's "replace existing window" path.
func DeleteContentInRange(ctx context.Context, brandID string, start, end int64) ([]string, error) {
	iter := contentsCollection(brandID).
		Where("postingTimeStamp", ">=", start).
		Where("postingTimeStamp", "<", end).
		Documents(ctx)
	defer iter.Stop()

	removed := []string{}
	for {
		doc, err := iter.Next()
		if err != nil {
			break
		}
		var ct Content
		if err := doc.DataTo(&ct); err != nil {
			// Couldn't decode — err on the safe side and leave it untouched.
			continue
		}
		// Never delete content that's scheduled or already posted.
		if protectedContentStatuses[ct.Status] || ct.ScheduleExecutionArn != "" || len(ct.PublishedIds) > 0 {
			continue
		}
		// Designs outlive the content they were made for.
		//
		// A v3 design lives at brands/{brandId}/designs/{designId} and points
		// back with an optional contentId. Deleting the content must CLEAR
		// that field, never take the design with it — that is the entire
		// meaning of "a design is an independent object", and this is the one
		// place the data layer can honour it.
		//
		// Done BEFORE the delete: unlinking after would leave a window where
		// the content is gone and the designs still point at a dead id, and
		// if the process died in that window they would point at it for ever.
		// A failure here skips the delete rather than orphaning them.
		if _, uerr := UnlinkBrandDesignsFromContent(ctx, brandID, doc.Ref.ID); uerr != nil {
			continue
		}
		if _, e := doc.Ref.Delete(ctx); e == nil {
			removed = append(removed, doc.Ref.ID)
		}
	}
	return removed, nil
}

// ContentUsage summarises how much content a brand has produced. Used by the
// admin Brand CRM to profile product usage.
type ContentUsage struct {
	Total int `json:"total"`
	// ByStatus counts documents per lifecycle status ("draft", "scheduled",
	// "approved", "posted", …). Content with no status set is bucketed as
	// "draft", which is how the apps treat it.
	ByStatus map[string]int `json:"byStatus"`
	// FromStrategy counts content that originated from a strategy's
	// push-to-calendar (i.e. carries a strategyId). Push-to-calendar keeps no
	// event log of its own, so this is the closest available proxy for how
	// often that flow is used — it under-counts pushes that replaced an
	// existing window without creating new documents.
	FromStrategy int `json:"fromStrategy"`
}

// CountContent returns how many content documents a brand has.
func CountContent(ctx context.Context, brandID string) (int, error) {
	return CountQuery(ctx, contentsCollection(brandID).Query)
}

// GetContentUsage returns the brand's content total, its per-status breakdown
// and its strategy-originated count.
//
// Deliberately one pass: a projection over just `status` and `strategyId`
// answers all three, where per-status COUNT aggregations would need a query per
// status and still miss statuses we didn't think to ask for.
func GetContentUsage(ctx context.Context, brandID string) (*ContentUsage, error) {
	iter := contentsCollection(brandID).
		Select("status", "strategyId").
		Documents(ctx)
	defer iter.Stop()

	usage := &ContentUsage{ByStatus: map[string]int{}}
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}

		usage.Total++

		data := doc.Data()
		status, _ := data["status"].(string)
		if status == "" {
			status = "draft"
		}
		usage.ByStatus[status]++

		if strategyID, _ := data["strategyId"].(string); strategyID != "" {
			usage.FromStrategy++
		}
	}
	return usage, nil
}

// ListContentByStatus returns a brand's content documents in the given status
// (e.g. "posted"). Each item carries its document ID.
func ListContentByStatus(ctx context.Context, brandID, status string) ([]Content, error) {
	iter := contentsCollection(brandID).
		Where("status", "==", status).
		Documents(ctx)
	defer iter.Stop()

	out := []Content{}
	for {
		doc, err := iter.Next()
		if err != nil {
			break
		}
		var ct Content
		if err := doc.DataTo(&ct); err != nil {
			continue
		}
		ct.ID = doc.Ref.ID
		ct.normalize()
		out = append(out, ct)
	}
	return out, nil
}
