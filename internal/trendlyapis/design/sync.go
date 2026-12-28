package design

// Design sync: taking a design onto a computer and bringing it back.
//
// The web edits a design one document at a time, through this API. Trendly
// Studio edits it as FILES, on the user's own disk, with an agent that can
// rewrite the whole project in a turn. Both at once has no sensible answer,
// so a design is checked out to one side at a time:
//
//	checkout → the lock, plus a manifest of every file and where to get it
//	push     → the files back, as the design's next revision
//	checkin  → the lock released, and the web editable again
//
// Pull is deliberately NOT an endpoint. The manifest names public URLs and
// the desktop fetches them itself: a project is mostly media, and streaming
// a video through a Lambda to hand it to a client that can reach the CDN
// directly would be slower, dearer and limited by the response size.

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/mediastore"
	"github.com/idivarts/backend-sls/pkg/mysentry"
)

// manifestFile is one file of the project as the desktop will fetch it.
type manifestFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// ETag is S3's own, and `verifiable` says whether it is an MD5 of these
	// bytes — see mediastore.Object. A client that treated a multipart ETag
	// as a checksum would reject every large video it downloaded correctly.
	ETag       string `json:"etag,omitempty"`
	Verifiable bool   `json:"verifiable"`
	URL        string `json:"url"`
	// Source marks the text files that make up the film — the ones a push
	// sends back. Everything else is media, which the desktop may read but
	// returns by leaving alone.
	Source bool `json:"source"`
}

// isSource says whether a path is part of the film's SOURCE rather than its
// media.
//
// The split matters because a push sends source back and leaves media where
// it is: media is already in the bucket, is large, and nothing on the
// desktop changes it. A file wrongly called source would be read as text and
// pushed back as a string — which for a video means a corrupted file written
// over a good one.
func isSource(path string) bool {
	switch {
	case strings.HasSuffix(path, ".html"),
		strings.HasSuffix(path, ".css"),
		strings.HasSuffix(path, ".js"),
		strings.HasSuffix(path, ".json"),
		strings.HasSuffix(path, ".svg"):
		return true
	}
	return false
}

// refuseIfCheckedOut answers the request and returns true when the design is
// on someone's computer.
//
// Every endpoint that writes the PROJECT calls this. Endpoints that write
// the render lifecycle do not — see Design.Locality for why a checked-out
// design must still be able to finish, fail and be swept.
func refuseIfCheckedOut(c *gin.Context, d *trendlymodels.Design) bool {
	if !d.EditsLocked() {
		return false
	}
	c.JSON(http.StatusConflict, gin.H{
		"error":            d.CheckedOutLabel() + ". Check it in from Trendly Studio to edit it here.",
		"reason":           "checked_out",
		"locality":         d.Locality,
		"checkedOutBy":     d.CheckedOutBy,
		"checkedOutName":   d.CheckedOutName,
		"checkedOutDevice": d.CheckedOutDevice,
		"checkedOutAt":     d.CheckedOutAt,
	})
	return true
}

type checkoutRequest struct {
	// Device is what to call this computer in the sentence the web shows.
	Device string `json:"device"`
}

// CheckOutDesign takes the design onto this computer and says what to fetch.
// POST /api/design/brands/:brandId/designs/:designId/checkout
func CheckOutDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req checkoutRequest
	_ = c.ShouldBindJSON(&req)

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("design checkout %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	/*
	 * A design with nothing in it is checked out like any other.
	 *
	 * It used to be refused here, which made sense while the web was the
	 * only editor: on the web a design stays empty until the chat has
	 * written it a film, so "nothing in it yet" meant "come back later".
	 * Trendly Studio does not work that way. There, a design IS a project
	 * directory, and the desktop scaffolds an empty HyperFrames project
	 * the moment it pulls one — so for it, nothing in the design is a
	 * perfectly good starting point, and the refusal was the thing in the
	 * way: every design opened from a content screen before its first film
	 * bounced off this 400 and fell back to the web view.
	 *
	 * What the empty case needs instead is for the two places that reach
	 * into the bucket by prefix to know there is no prefix yet — the
	 * manifest below, and the copy-forward in commitProject. Both of the
	 * mediastore helpers reject "" rather than treating it as the whole
	 * bucket, so an unguarded call is an error, not a disaster; it still
	 * has to be guarded for the push to work at all.
	 */

	who, name := managerOf(c)
	device := strings.TrimSpace(req.Device)
	/*
	 * Was it already ours before this call?
	 *
	 * A checkout from the same manager and device is allowed to repeat —
	 * that is how a desktop that crashed carries on, and how it refreshes
	 * its manifest. Which means the rollback below must know the
	 * difference: releasing a lock we merely RENEWED would hand the web an
	 * editor over a film whose newest copy is sitting unsaved on a laptop,
	 * and the first web edit would write a revision over it.
	 */
	wasOurs := d.EditsLocked() && d.CheckedOutBy == who && d.CheckedOutDevice == device
	if cerr := trendlymodels.CheckOutDesign(ctx, brandID, designID, who, name, device); cerr != nil {
		var busy *trendlymodels.ErrDesignBusy
		if errors.As(cerr, &busy) {
			c.JSON(http.StatusConflict, gin.H{
				"error":  "This design is " + busy.What + ". Try again when it has finished.",
				"reason": "busy",
			})
			return
		}
		var held *trendlymodels.ErrCheckedOutElsewhere
		if errors.As(cerr, &held) {
			label := "Someone"
			if held.Name != "" {
				label = held.Name
			}
			c.JSON(http.StatusConflict, gin.H{
				"error":          label + " already has this design open in Trendly Studio.",
				"reason":         "checked_out",
				"checkedOutBy":   held.By,
				"checkedOutName": held.Name,
				"checkedOutAt":   held.At,
			})
			return
		}
		log.Printf("design checkout %s/%s by %q: %v", brandID, designID, who, cerr)
		mysentry.Capture(cerr, map[string]string{"op": "design.checkout", "designId": designID})
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not check the design out"})
		return
	}

	files, merr := projectManifest(c, d)
	if merr != nil {
		// The lock is taken and the manifest is not. Give it back rather
		// than leave a design locked to a computer that never got the
		// files — but only if this call is what took it. See wasOurs.
		if !wasOurs {
			_ = trendlymodels.CheckInDesign(ctx, brandID, designID, who, true)
		}
		log.Printf("design checkout %s/%s: listing %q: %v", brandID, designID, d.ProjectPrefix, merr)
		mysentry.Capture(merr, map[string]string{"op": "design.checkout.manifest", "designId": designID})
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not list the design's files"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"designId": designID,
		"name":     d.Name,
		"prefix":   d.ProjectPrefix,
		"format":   d.Format,
		// The kind travels with the checkout so the desktop knows what it
		// pulled without a second call. It matters most for recheckout,
		// which has no shelf row to read a kind from.
		"kind":  d.Kind,
		"files": files,
	})
}

// projectManifest describes every file of the design's current project.
func projectManifest(c *gin.Context, d *trendlymodels.Design) ([]manifestFile, error) {
	// Nothing written yet, so nothing to list. ListPrefixDetailed refuses ""
	// — it is not a design project — and that refusal would read to the
	// desktop as a broken checkout rather than as an empty design.
	if d.ProjectPrefix == "" {
		return []manifestFile{}, nil
	}
	objects, err := mediastore.ListPrefixDetailed(c.Request.Context(), mediastore.TargetAttachment, d.ProjectPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]manifestFile, 0, len(objects))
	for _, o := range objects {
		// The player pages are written FROM the project, not part of it.
		// Pulling them down would have the desktop push back a generated
		// file as though a person had authored it.
		if o.Path == "player.html" || o.Path == "preview.html" {
			continue
		}
		url, uerr := mediastore.PublicURL(mediastore.TargetAttachment, d.ProjectPrefix+"/"+o.Path)
		if uerr != nil {
			return nil, uerr
		}
		out = append(out, manifestFile{
			Path:       o.Path,
			Size:       o.Size,
			ETag:       o.ETag,
			Verifiable: o.ETag != "" && !mediastore.MultipartETag(o.ETag),
			URL:        url,
			Source:     isSource(o.Path),
		})
	}
	return out, nil
}

type pushRequest struct {
	Files []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"files"`
	Note string `json:"note"`
}

// PushDesign makes what is on the computer the design's next revision.
// POST /api/design/brands/:brandId/designs/:designId/push
func PushDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req pushRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Files) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "a push needs the project's files"})
		return
	}

	ctx := c.Request.Context()
	d, err := trendlymodels.GetDesign(ctx, brandID, designID)
	if err != nil {
		log.Printf("design push %s/%s: reading the design: %v", brandID, designID, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not read the design"})
		return
	}
	if d == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such design"})
		return
	}
	who, _ := managerOf(c)
	/*
	 * A push is only accepted from the computer that holds the design.
	 *
	 * Not for security — a brand member could check it out and push a
	 * moment later — but because a push REPLACES the film. Accepting one
	 * from a machine that had not checked out means the copy it is pushing
	 * was taken before whatever happened since, and the user would be
	 * returning a stale film without being told they were.
	 */
	if !d.EditsLocked() {
		c.JSON(http.StatusConflict, gin.H{
			"error":  "This design is not checked out. Check it out before pushing it back.",
			"reason": "not_checked_out",
		})
		return
	}
	if d.CheckedOutBy != who {
		c.JSON(http.StatusConflict, gin.H{
			"error":  d.CheckedOutLabel() + ". They have to check it in before you can push.",
			"reason": "checked_out",
		})
		return
	}

	files := make([]hfproject.File, 0, len(req.Files))
	for _, f := range req.Files {
		files = append(files, hfproject.File{Path: f.Path, Content: f.Content})
	}
	note := strings.TrimSpace(req.Note)
	if note == "" {
		note = "Edited in Trendly Studio"
	}

	out, message, theirs, cerr := commitProject(ctx, brandID, designID, d, files, who, note)
	if message != "" {
		status := http.StatusBadGateway
		if theirs {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": message})
		return
	}
	if cerr != nil {
		log.Printf("design push %s/%s by %q: committing %d files: %v",
			brandID, designID, who, len(files), cerr)
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not save the change"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"revision":   out.Revision,
		"previewUrl": out.PreviewURL,
		"durationMs": out.DurationMs,
	})
}

type checkinRequest struct {
	// Force releases a lock the holder cannot. See CheckInDesign.
	Force bool `json:"force"`
}

// CheckInDesign hands the design back to the web.
// POST /api/design/brands/:brandId/designs/:designId/checkin
func CheckInDesign(c *gin.Context) {
	brandID, designID, ok := guard(c, true)
	if !ok {
		return
	}
	var req checkinRequest
	_ = c.ShouldBindJSON(&req)

	ctx := c.Request.Context()
	who, _ := managerOf(c)
	if err := trendlymodels.CheckInDesign(ctx, brandID, designID, who, req.Force); err != nil {
		var held *trendlymodels.ErrCheckedOutElsewhere
		if errors.As(err, &held) {
			label := "Someone else"
			if held.Name != "" {
				label = held.Name
			}
			c.JSON(http.StatusConflict, gin.H{
				"error":  label + " has this design open in Trendly Studio.",
				"reason": "checked_out",
			})
			return
		}
		log.Printf("design checkin %s/%s by %q (force=%v): %v", brandID, designID, who, req.Force, err)
		mysentry.Capture(err, map[string]string{"op": "design.checkin", "designId": designID})
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not check the design in"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"locality": trendlymodels.DesignLocalityWeb})
}

// managerOf is who is asking, and what to call them.
//
// The name is for a sentence on the other side's screen — "Rahul is editing
// this in Trendly Studio" — so an empty one is not an error; the label falls
// back to "Someone" rather than refusing the checkout over a missing
// display name.
//
// ⚠️ THE ID COMES FROM THE MIDDLEWARE'S OWN ACCESSOR, never a raw context
// key. This read used to take a "userId" key off the context — a key NOTHING
// in this repo sets, because ValidateSessionMiddleware stores the uid under
// "firebaseUID". So `id` was always "", and CheckOutDesign refused its own
// precondition (`by == ""`) for every caller: checkout answered 502 "could
// not check the design out" with nothing in the log, and a design "on the
// web" could never be opened in Trendly Studio at all.
//
// The same dead key cost a day on studio_brands.go a week earlier — see
// uid_key_test.go, which now refuses it repo-wide.
func managerOf(c *gin.Context) (id, name string) {
	id, _ = middlewares.GetUserId(c)
	if raw, ok := c.Get("manager"); ok {
		if m, ok := raw.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				name = strings.TrimSpace(n)
			}
		}
	}
	return id, name
}
