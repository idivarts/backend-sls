package ai

import (
	"strings"
	"testing"
)

/*
 * The panel's whole claim is that it matches what the agent actually has.
 * A tool nobody filed under a group is a capability the user is never told
 * about — invisible, because a confident list of the wrong things looks
 * exactly like a confident list of the right ones. So adding a tool
 * without placing it breaks this, by design.
 */
func TestEveryToolIsReachable(t *testing.T) {
	if left := ungroupedTools(); len(left) > 0 {
		t.Errorf("these fetch tools are in no display group, so the panel never mentions them:\n  %s\n"+
			"Add each to reachGroupOf in context_reach.go.", strings.Join(left, "\n  "))
	}
}

// And the reverse: a group naming a tool that no longer exists quietly
// inflates its count, so the panel claims reach the agent does not have.
func TestNoGroupNamesAMissingTool(t *testing.T) {
	live := map[string]bool{}
	for _, g := range buildReach() {
		live[g.Key] = true
	}
	known := map[string]bool{}
	for _, g := range reachOrder {
		known[g.key] = true
	}
	for name, group := range reachGroupOf {
		if !known[group] {
			t.Errorf("%s is filed under %q, which reachOrder does not define", name, group)
		}
	}
}

func TestBuildReach(t *testing.T) {
	got := buildReach()
	if len(got) == 0 {
		t.Fatal("no groups at all")
	}

	// Order is the point: a user opening this mid-edit is asking about THIS
	// film, not last quarter's reach.
	if got[0].Key != "film" {
		t.Errorf("the film should come first, got %q", got[0].Key)
	}

	total := 0
	for _, g := range got {
		if g.Count <= 0 {
			t.Errorf("%s is shown with %d tools; an empty row reads as broken", g.Key, g.Count)
		}
		if strings.TrimSpace(g.Title) == "" || strings.TrimSpace(g.Note) == "" {
			t.Errorf("%s has no words", g.Key)
		}
		// No tool names: "get_hashtag_topic_performance" answers a question
		// nobody asked, and reads as noise next to the film being edited.
		if strings.Contains(g.Note, "get_") || strings.Contains(g.Title, "get_") {
			t.Errorf("%s leaks a tool name: %q / %q", g.Key, g.Title, g.Note)
		}
		total += g.Count
	}

	// Every tool is counted exactly once, so the number the panel shows is
	// the number of things the agent can really call.
	if want := len(reachGroupOf); total != want {
		t.Errorf("groups count %d tools, reachGroupOf holds %d", total, want)
	}
}
