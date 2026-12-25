package ai

import (
	"sort"

	"github.com/idivarts/backend-sls/internal/trendlyapis/ai/tools"
)

/*
 * What the assistant can go and GET, as opposed to what it was handed.
 *
 * Phase 4 cut the standing context from ~2,900 tokens to ~270 by replacing
 * pasted material with ids and the names to call. That is strictly more
 * capability — the old block could only hold what someone decided in
 * advance to paste — but it LOOKS like less, and a panel that still says
 * "knows this film, the content it is for, and your brand kit" is now
 * describing a smaller thing than the truth.
 *
 * So the panel gets a second half: the reach. Nine words a group, no tool
 * names, because "get_hashtag_topic_performance" answers a question nobody
 * asked. What matters to someone deciding whether to paste their palette
 * into the prompt is whether the brand kit is in scope at all.
 *
 * ── Why this is derived and not written ─────────────────────────────────
 * The whole claim of this panel is that it matches what the agent actually
 * got. A hand-written list is a SECOND opinion that is right until the day
 * a tool is added, and the failure is invisible: a confident list of the
 * wrong things looks exactly like a confident list of the right ones. So
 * groups are built from the live registry, and a tool with no group makes
 * TestEveryToolIsReachable fail rather than quietly going unmentioned.
 */

// reachGroup is one line of "it can also go and find…".
type reachGroup struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Note  string `json:"note"`
	// Count, not names: the number is what tells a sceptical user this is
	// real, while the names are implementation and read as noise.
	Count int `json:"count"`
}

// reachGroupOf maps a fetch tool to the group a USER would put it in —
// which is not always the group the code is filed under. get_design_system
// and get_brand_kit_css live in different files and both answer "what does
// our brand look like".
var reachGroupOf = map[string]string{
	"get_design":              "film",
	"get_design_brief":        "film",
	"get_designs_for_content": "film",

	"get_content_details":        "plan",
	"get_content_in_timeframe":   "plan",
	"get_content_gaps":           "plan",
	"get_draft_backlog":          "plan",
	"get_content_pillars":        "plan",
	"get_content_pillar_balance": "plan",
	"get_active_strategy":        "plan",
	"get_past_strategies":        "plan",
	"get_strategy_content":       "plan",
	"get_schedule_conflicts":     "plan",
	"suggest_optimal_slot":       "plan",
	"get_publish_failures":       "plan",

	"get_brand_kit_css":   "brand",
	"get_design_system":   "brand",
	"get_brand_profile":   "brand",
	"get_brand_memory":    "brand",
	"get_account_profile": "brand",

	"get_account_overview":          "performance",
	"get_top_performing_posts":      "performance",
	"get_underperformers":           "performance",
	"get_follower_growth":           "performance",
	"get_engagement_trends":         "performance",
	"get_format_performance":        "performance",
	"get_best_posting_times":        "performance",
	"get_hashtag_topic_performance": "performance",
	"compare_periods":               "performance",
	"get_audience_demographics":     "performance",
	"get_post_analytics":            "performance",

	"get_inbox_conversations":  "audience",
	"get_inbox_thread":         "audience",
	"get_post_comments":        "audience",
	"get_unanswered_questions": "audience",
	"get_community_sentiment":  "audience",
	"get_connected_accounts":   "audience",

	"get_media_library":    "media",
	"search_media":         "media",
	"get_footage":          "media",
	"get_generated_assets": "media",
	"search_voices":        "media",

	"get_entitlements_and_usage": "account",
}

// The order groups are shown in: nearest to the film first. A user opening
// this panel mid-edit is asking about THIS film, not last quarter's reach.
var reachOrder = []struct{ key, title, note string }{
	{"film", "This film and its other cuts", "The timeline clip by clip, and any other design made for the same post."},
	{"plan", "The post and the plan around it", "Its script, caption, platforms and schedule — and what else is planned, drafted or clashing."},
	{"brand", "Your brand standard", "Colours, type and every logo as CSS, plus the design system, profile and saved brand memory."},
	{"performance", "How your posts have done", "Reach, growth, engagement, best times, formats and topics — your own numbers, not averages."},
	{"audience", "What people are saying", "Comments, inbox threads, unanswered questions and overall sentiment."},
	{"media", "Your media", "Uploaded images and footage, generated assets, and voices to narrate with."},
	{"account", "Plan and usage", "What your plan allows and what is left of it."},
}

/*
 * buildReach counts the live registry into the display groups.
 *
 * A group with nothing in it is dropped rather than shown as zero: an
 * empty row reads as a capability that is broken, when the truth is that
 * this build simply has no tools of that kind.
 */
func buildReach() []reachGroup {
	counts := map[string]int{}
	for _, t := range tools.AllTools() {
		if g, ok := reachGroupOf[t.Function.Name]; ok {
			counts[g]++
		}
	}
	out := make([]reachGroup, 0, len(reachOrder))
	for _, g := range reachOrder {
		if counts[g.key] == 0 {
			continue
		}
		out = append(out, reachGroup{Key: g.key, Title: g.title, Note: g.note, Count: counts[g.key]})
	}
	return out
}

// ungroupedTools lists registered tools no display group claims. Used by the
// test that keeps this file honest as tools are added.
func ungroupedTools() []string {
	var out []string
	for _, t := range tools.AllTools() {
		if _, ok := reachGroupOf[t.Function.Name]; !ok {
			out = append(out, t.Function.Name)
		}
	}
	sort.Strings(out)
	return out
}
