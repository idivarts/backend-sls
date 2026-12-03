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
