package design

// The pictures the user attached, as files in the film.
//
// ── The bug this exists for ─────────────────────────────────────────────
// Someone uploaded a photo of themselves and asked for a film of that
// person talking. What they got was a stock portrait of a stranger by the
// sea. Nothing errored: the chat model could SEE the photo, the authoring
// job could not — start_design_authoring carries a brief and a brief is a
// string — so the only way to pass the picture along was to describe it,
// and `media-use resolve` did what a description asks for and searched a
// catalogue.
//
// A described photo is a different photo. So an attachment travels as a
// FILE, lands in the project before the model writes a line, and the
// prompt tells it the file is already there.
//
// ── Why this mirrors the brand kit ──────────────────────────────────────
// buildBrandKit already solves exactly this shape — fetch bytes, name them
// deterministically under assets/, hand back a prompt fragment and a file
// list that author.go merges in two known places. Uploads ride the same
// rails rather than inventing a second set.

import (
	"context"
	"fmt"
	"strings"

	"github.com/idivarts/backend-sls/pkg/hfproject"
)

// maxUploadBytes bounds what attachments may add to one project.
//
// Separate from the kit's budget so a person attaching four photographs
// cannot squeeze out the brand's own fonts and logo, which the film needs
// to look like itself.
const maxUploadBytes = 12 << 20

// maxUploads is how many attachments one authoring run will carry.
const maxUploads = 6

// uploadSet is what the attachments contribute to a project.
type uploadSet struct {
	// Prompt is appended to the authoring system prompt.
	Prompt string
	// Files are the fetched pictures, at their project paths.
	Files []hfproject.File
}

// buildUploads fetches the user's attachments into project files.
//
// Returns nil when there is nothing to carry, which is the common case and
// must stay unremarkable: authoring then behaves exactly as it did before
// this existed.
func buildUploads(ctx context.Context, urls []string) *uploadSet {
	var files []hfproject.File
	var lines []string
	budget := maxUploadBytes

	for _, raw := range urls {
		u := strings.TrimSpace(raw)
		if u == "" || len(files) >= maxUploads {
			continue
		}
		body, ok := fetchAsset(ctx, u)
		if !ok || len(body) > budget {
			// Skipped rather than failed: a film missing one of four
			// photographs is still a film, and the prompt below only
			// names the ones that actually arrived.
			continue
		}
		budget -= len(body)
		name := fmt.Sprintf("assets/upload-%d%s", len(files)+1, imageExt(u))
		files = append(files, hfproject.File{Path: name, Content: string(body)})
		lines = append(lines, "  "+name)
	}
	if len(files) == 0 {
		return nil
	}

	var sb strings.Builder
	sb.WriteString("\n\nTHE USER'S OWN PICTURES\n")
	sb.WriteString("These files are ALREADY in this project:\n")
	sb.WriteString(strings.Join(lines, "\n"))
	sb.WriteString("\n\nThey are what the user attached to their message, and they are " +
		"almost always the point of the film — a photograph of themselves, their " +
		"product, their place.\n" +
		"⚠️ Use them with an ordinary src: <img src=\"assets/upload-1.jpg\">. Do NOT " +
		"give one a data-media attribute and do NOT describe what is in it and " +
		"declare an image: a declaration is a REQUEST, and the resolver answers it " +
		"by searching a stock catalogue. A user who attaches their own face and is " +
		"handed a stranger who matches the description has been given the one thing " +
		"they did not ask for.\n" +
		"To make a person in one of these pictures SPEAK, declare an avatar against " +
		"the file — see the media contract — rather than placing it as a still.\n")

	return &uploadSet{Prompt: sb.String(), Files: files}
}
