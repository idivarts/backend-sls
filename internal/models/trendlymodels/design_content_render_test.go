package trendlymodels

import "testing"

/*
Every designV3Ref path must be dotted. A map value replaces the field whole
and takes previewUrl — the OTHER writer's — with it, leaving a post that
plays the render but can no longer be edited back into a film. That failure
is silent and looks like a studio bug, which is why it is a test.

attachments is the exception and is meant to be replaced: a design's render
is the post's video, not one of several.
*/
func TestEveryDesignRefPathInAnAttachIsDotted(t *testing.T) {
	for _, u := range attachRenderUpdates("d1", "https://cdn/x.mp4", 11000, 1080, 1920, 7) {
		if u.Path == "attachments" {
			continue
		}
		if len(u.Path) < len("designV3Ref.") || u.Path[:len("designV3Ref.")] != "designV3Ref." {
			t.Errorf("path %q is neither attachments nor a dotted key under designV3Ref", u.Path)
		}
	}
}

// What the publish pipeline reads. A post with no video attachment has
// nothing to schedule, however finished its film is — so this shape is the
// difference between "rendered" and "publishable".
func TestTheAttachmentIsThePublishablePlayUrl(t *testing.T) {
	got := pathsOf(attachRenderUpdates("d1", "https://cdn/x.mp4", 0, 0, 0, 7))
	att, ok := got["attachments"].([]map[string]any)
	if !ok || len(att) != 1 {
		t.Fatalf("attachments = %#v, want exactly one video", got["attachments"])
	}
	if att[0]["type"] != "video" || att[0]["playUrl"] != "https://cdn/x.mp4" {
		t.Errorf("the attachment is not a playable video: %#v", att[0])
	}
	if got["designV3Ref.renderUrl"] != "https://cdn/x.mp4" {
		t.Errorf("designV3Ref.renderUrl = %v", got["designV3Ref.renderUrl"])
	}
	if got["designV3Ref.renderedAt"] != int64(7) {
		t.Errorf("designV3Ref.renderedAt = %v, want the passed clock", got["designV3Ref.renderedAt"])
	}
}

/*
Zero is "the renderer did not say", not a measurement. Written, it tells the
app the film is 0ms long and 0 wide, and the app lays out a preview box and a
timeline from those numbers.
*/
func TestAnUnmeasuredRenderWritesNoZeroes(t *testing.T) {
	got := pathsOf(attachRenderUpdates("d1", "https://cdn/x.mp4", 0, 0, 0, 7))
	for _, p := range []string{"designV3Ref.durationMs", "designV3Ref.width", "designV3Ref.height"} {
		if _, ok := got[p]; ok {
			t.Errorf("%s was written for a render that measured nothing", p)
		}
	}

	// Half a canvas is not an aspect ratio either.
	half := pathsOf(attachRenderUpdates("d1", "https://cdn/x.mp4", 11000, 1080, 0, 7))
	if _, ok := half["designV3Ref.width"]; ok {
		t.Errorf("width was written without a height")
	}
	if half["designV3Ref.durationMs"] != 11000 {
		t.Errorf("a measured duration was dropped: %v", half["designV3Ref.durationMs"])
	}
}

// previewUrl is the other writer's and must not appear here at all — not
// even as a delete. A Studio render does not mean the player is gone.
func TestAttachingARenderLeavesThePlayerAlone(t *testing.T) {
	got := pathsOf(attachRenderUpdates("d1", "https://cdn/x.mp4", 11000, 1080, 1920, 7))
	if v, ok := got["designV3Ref.previewUrl"]; ok {
		t.Errorf("a render write touched previewUrl (%v), which belongs to the editor", v)
	}
}
