package design

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
)

func TestIsSourceSplitsFilmFromMedia(t *testing.T) {
	source := []string{"index.html", "compositions/opening.html", "styles.css", "app.js", "data.json", "logo.svg"}
	for _, p := range source {
		if !isSource(p) {
			t.Fatalf("%q should be source: a push that left it behind would lose the edit", p)
		}
	}
	// Read as text and pushed back as a string, a video is destroyed — and
	// the push would overwrite a good file in the bucket with the wreckage.
	media := []string{"media/clip.mp4", "media/photo.jpg", "media/voice.mp3", "fonts/Inter.woff2", "media/shot.PNG"}
	for _, p := range media {
		if isSource(p) {
			t.Fatalf("%q must not be treated as source", p)
		}
	}
}

func TestRefuseIfCheckedOutSaysWhoHasIt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	d := &trendlymodels.Design{
		Locality:         trendlymodels.DesignLocalityDesktop,
		CheckedOutName:   "Rahul",
		CheckedOutDevice: "Rahul's MacBook",
	}
	if !refuseIfCheckedOut(c, d) {
		t.Fatal("a checked-out design must refuse a web write")
	}
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	// The app branches on `reason`; a message alone would have it guessing
	// from prose.
	if body["reason"] != "checked_out" {
		t.Fatalf("reason = %v", body["reason"])
	}
	msg, _ := body["error"].(string)
	if msg == "" || !contains(msg, "Rahul") || !contains(msg, "Trendly Studio") {
		t.Fatalf("message does not say who has it: %q", msg)
	}
}

func TestRefuseIfCheckedOutLetsTheWebThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	for _, d := range []*trendlymodels.Design{
		{}, // made before sync existed
		{Locality: trendlymodels.DesignLocalityWeb}, //
	} {
		if refuseIfCheckedOut(c, d) {
			t.Fatalf("a design on the web must not be refused: %+v", d)
		}
	}
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("nothing should have been written: %d %q", rec.Code, rec.Body.String())
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

/*
 * A design that has never been written can still be opened in the desktop.
 *
 * CheckOutDesign used to answer 400 "This design has nothing in it yet."
 * whenever ProjectPrefix was empty, which is every design made from a
 * content screen before its first film. In Trendly Studio that is the
 * ordinary way to start one: the desktop scaffolds an empty HyperFrames
 * project on pull, so an empty design is a starting point rather than an
 * error. Opening one bounced off the 400 and fell back to the web view.
 *
 * The manifest is what has to know: ListPrefixDetailed REFUSES "" — it is
 * not a design project — so without this the checkout would answer 502 and
 * the refusal would simply have moved.
 */
func TestAnEmptyDesignManifestsAsNoFilesRatherThanAnError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/checkout", nil)

	files, err := projectManifest(c, &trendlymodels.Design{ProjectPrefix: ""})
	if err != nil {
		t.Fatalf("an empty design should manifest cleanly, got %v", err)
	}
	if files == nil {
		t.Fatal("the manifest must be an empty list, not nil: it is marshalled straight to JSON, and nil becomes null, which the desktop reads as a missing field rather than as no files")
	}
	if len(files) != 0 {
		t.Fatalf("an empty design has no files, got %d", len(files))
	}
}

/*
 * And the refusal itself is gone, not merely routed around.
 *
 * Source-level, because exercising CheckOutDesign needs Firestore: the
 * point is that nobody re-adds the guard while fixing something else. The
 * same sentence is a legitimate answer from the AI-edit handlers, which
 * genuinely cannot edit a film that does not exist — this pins only the
 * checkout.
 */
func TestCheckOutNoLongerRefusesADesignWithNoProject(t *testing.T) {
	src, err := os.ReadFile("sync.go")
	if err != nil {
		t.Fatalf("reading sync.go: %v", err)
	}
	start := bytes.Index(src, []byte("func CheckOutDesign("))
	if start < 0 {
		t.Fatal("CheckOutDesign is gone from sync.go")
	}
	end := bytes.Index(src[start:], []byte("\nfunc "))
	if end < 0 {
		end = len(src) - start
	}
	body := src[start : start+end]
	if bytes.Contains(body, []byte(`gin.H{"error": "This design has nothing in it yet."}`)) {
		t.Error("CheckOutDesign refuses a design with no project again; the desktop scaffolds one, so this makes every design opened before its first film fall back to the web view")
	}
}
