package design

import (
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// A film that ignores what the user attached is sent back.
//
// ── The run this is written from ─────────────────────────────────────────
// Someone attached a photograph of themselves and asked for that person to
// talk. The file reached the project — the log says "carrying 1 attached
// picture(s)" — and the model wrote a title card with their name on it, no
// photograph anywhere, while the chat told them their photo was being
// turned into a talking avatar. The prompt had already asked for the file
// to be used. Asking was not enough.
func TestUnusedUploadsCatchesAFilmThatDroppedThePhoto(t *testing.T) {
	up := &uploadSet{Files: []hfproject.File{{Path: "assets/upload-1.jpg"}}}

	card := `<html><body><div class="scene"><h1>Rahul</h1><p>Founder &amp; CEO</p></div></body></html>`
	got := unusedUploads(card, up)
	if got == "" {
		t.Fatal("a film with no reference to the attachment was accepted")
	}
	// The finding has to carry the path and both ways to use it, or the
	// rewrite is just told off without being told what to do.
	for _, want := range []string{"assets/upload-1.jpg", "avatar", "data-media-photo"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the finding does not mention %q:\n%s", want, got)
		}
	}
}

// Using it is enough, however it is used.
func TestUnusedUploadsAcceptsEitherWayOfUsingIt(t *testing.T) {
	up := &uploadSet{Files: []hfproject.File{{Path: "assets/upload-1.jpg"}}}

	still := `<img src="assets/upload-1.jpg" class="clip">`
	if got := unusedUploads(still, up); got != "" {
		t.Fatalf("a still of the photograph is using it: %s", got)
	}
	talking := `<video data-media="avatar" data-media-photo="assets/upload-1.jpg"></video>`
	if got := unusedUploads(talking, up); got != "" {
		t.Fatalf("an avatar built on the photograph is using it: %s", got)
	}
}

// Several attachments, one used, is fine — a film may pick the best of four.
func TestUnusedUploadsIsSatisfiedByOneOfSeveral(t *testing.T) {
	up := &uploadSet{Files: []hfproject.File{
		{Path: "assets/upload-1.jpg"},
		{Path: "assets/upload-2.jpg"},
	}}
	if got := unusedUploads(`<img src="assets/upload-2.jpg">`, up); got != "" {
		t.Fatalf("using the second picture is using one: %s", got)
	}
}

// And a film with no attachments is never bothered.
func TestUnusedUploadsIsSilentWithNothingAttached(t *testing.T) {
	if got := unusedUploads(`<html></html>`, nil); got != "" {
		t.Fatalf("nothing was attached, so there is nothing to miss: %s", got)
	}
	if got := unusedUploads(`<html></html>`, &uploadSet{}); got != "" {
		t.Fatalf("an empty upload set is nothing to miss: %s", got)
	}
}

// The avatar example in the attachment prompt must be one a model can copy
// verbatim and have the film render.
//
// ── Why this is pinned ───────────────────────────────────────────────────
// It has shipped broken twice. First with no data-has-audio: the model
// copied it, HeyGen was paid to make the clip, and Hyperframes' check then
// refused the whole film for a timed <video> that declared neither
// data-has-audio nor muted. Then with no voice: the clip was read by
// whichever voice HeyGen lists first — one particular woman — so a man who
// attached his own photograph was voiced as her.
//
// Both were a paraphrase of the authoring contract drifting away from it.
// The contract has its own tests; this is the paraphrase's.
func TestTheAttachmentPromptsAvatarIsCopyable(t *testing.T) {
	p := uploadsPrompt([]string{"assets/upload-1.jpg", "assets/upload-2.png"})

	// It names every file, and the example is built on the first.
	for _, path := range []string{"assets/upload-1.jpg", "assets/upload-2.png"} {
		if !strings.Contains(p, path) {
			t.Errorf("the prompt never names %s", path)
		}
	}

	block := p[strings.Index(p, "<video id=\"speaker\""):]
	block = block[:strings.Index(block, "</video>")]
	for _, attr := range []string{
		`data-media="avatar"`,
		`data-media-photo="assets/upload-1.jpg"`,
		`data-has-audio="true"`,   // or the gate refuses the film, after paying
		`data-media-voice="male"`, // or whoever is in the picture speaks as a woman
		`data-start="0"`,
		`data-duration="6"`,
	} {
		if !strings.Contains(block, attr) {
			t.Errorf("the avatar example has no %s:\n  %s", attr, strings.Join(strings.Fields(block), " "))
		}
	}

	// And the traps in words, for a model that writes its own element.
	for _, marker := range []string{
		"DIRECTLY UNDER THE ROOT",
		"data-media-voice is the one attribute whose default is WRONG",
		// ── Measured on dev ─────────────────────────────────────────────
		// Telling the model to move the video to the root without saying
		// what becomes of the text is half a rule. A film authored from
		// this prompt put a lower-third sign inside the scene and the
		// full-bleed talking head at the root above it; the preview gate
		// refused the whole film with "Text is hidden beneath an opaque
		// element", so an attached face produced nothing playable.
		// Measured again on the re-run: the film that PASSED put its caption
		// after the video in the document and left it on track 0. Nothing maps
		// data-track-index to a z-index — it names the timeline row — so the
		// prompt has to say what actually stacks, or it is advice that happens
		// to work.
		"AFTER the video in the document",
		"names the timeline ROW, not the",
		"Text is hidden beneath an opaque element",
	} {
		if !strings.Contains(p, marker) {
			t.Errorf("the prompt never says %q", marker)
		}
	}
}
