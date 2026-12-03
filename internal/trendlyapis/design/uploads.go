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

	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	return &uploadSet{Prompt: uploadsPrompt(paths), Files: files}
}

// uploadsPrompt is what the attachments add to the authoring prompt.
//
// Separate from the fetching so it can be tested: this text has shipped a
// stale example twice — once with no data-has-audio, which the gate refused
// AFTER the generation had been paid for, and once with no voice, which cast
// a man as a woman. A prompt nothing can assert on drifts away from the
// contract it is paraphrasing.
func uploadsPrompt(paths []string) string {
	firstPath := paths[0]
	lines := make([]string, 0, len(paths))
	for _, p := range paths {
		lines = append(lines, "  "+p)
	}

	var sb strings.Builder
	sb.WriteString("\n\nTHE USER'S OWN PICTURES — THE FILM MUST USE THEM\n")
	sb.WriteString("These files are ALREADY in this project:\n")
	sb.WriteString(strings.Join(lines, "\n"))
	sb.WriteString("\n\nThey are what the user attached, and attaching one is how a person " +
		"says \"this, the actual thing\" — their own face, their own product. " +
		"**Every film you write here uses them.** A film that mentions the subject " +
		"in text and never shows the picture has thrown away the only thing the " +
		"user could not describe to you, and it will be sent back.\n\n" +
		"Use one with an ordinary src: <img src=\"" + firstPath + "\">.\n" +
		"⚠️ Do NOT give one a data-media attribute, and do NOT describe what is in " +
		"it and declare an image instead: a declaration is a REQUEST, answered by a " +
		"search of a stock catalogue. Someone who attaches their own face and is " +
		"handed a stranger who matches the description has been given the one thing " +
		"they did not ask for.\n\n" +
		"TO MAKE A PERSON IN ONE OF THESE PICTURES TALK — which is the usual reason " +
		"a face is attached — declare an avatar against the file and let it carry " +
		"the line:\n\n" +
		"  <video id=\"speaker\" class=\"clip\" data-start=\"0\" data-duration=\"6\"\n" +
		"         data-media=\"avatar\" data-media-photo=\"" + firstPath + "\"\n" +
		"         data-media-voice=\"male\" data-has-audio=\"true\" data-track-index=\"1\"\n" +
		"         data-media-intent=\"the exact words they should say\"></video>\n\n" +
		"That is a person speaking. A still of them with a voiceover over it is a " +
		"slideshow, and is not what was asked for.\n\n" +
		"It goes DIRECTLY UNDER THE ROOT, beside the scenes — never inside a " +
		"<section> that has its own data-start — and data-has-audio=\"true\" is " +
		"required, because the person is talking.\n\n" +
		"⚠️ Which means the words that go OVER them must move out there too. " +
		"A full-bleed talking head at the root covers everything inside the scene " +
		"below it, so a title left in that <section> is hidden and the film is " +
		"refused (\"Text is hidden beneath an opaque element\"). Put that text at " +
		"the root as the video's SIBLING, with the same data-start and " +
		"data-duration, written AFTER the video in the document — that is what " +
		"puts it on top; data-track-index names the timeline ROW, not the " +
		"stacking — and give it a higher row than the video's so the two read " +
		"correctly as backdrop and words.\n\n" +
		"⚠️ data-media-voice is the one attribute whose default is WRONG. Left off " +
		"— or set to a language — the clip is read by whichever voice HeyGen lists " +
		"first, which is one particular woman, whoever is in the picture. If the " +
		"brief names a voice id (32 hex characters), use it exactly as written. " +
		"If it says who is speaking, write the register: \"male\" or \"female\", " +
		"and add words if the brief gives you any — \"warm deep indian male\" is " +
		"searched against HeyGen's catalogue and gets a voice that fits.\n")

	return sb.String()
}

// unusedUploads is the finding for a film that ignored the user's pictures,
// or "" when it used at least one.
//
// ── Why a check and not more prompt ─────────────────────────────────────
// The first version of this said, clearly, that the attached files were in
// the project and had to be used. The model read it and wrote a title card
// with the person's name on it and no photograph anywhere — the one thing
// the user could not have described to it, dropped silently, while the
// reply said the photo was being turned into a talking avatar.
//
// Instructions are a request. This is the check, and the authoring loop
// rewrites on it exactly as it rewrites on a gate finding, so a film
// cannot quietly throw the attachment away.
func unusedUploads(document string, up *uploadSet) string {
	if up == nil || len(up.Files) == 0 {
		return ""
	}
	var missing []string
	for _, f := range up.Files {
		if strings.Contains(document, f.Path) {
			// One is enough: a film is allowed to use the best of four
			// photographs rather than all of them.
			return ""
		}
		missing = append(missing, f.Path)
	}
	return fmt.Sprintf(
		"The user attached %s and this film does not reference it anywhere. "+
			"An attachment is the one thing they could not describe to you, so a "+
			"film that leaves it out is not the film they asked for. Put it on "+
			"screen: as <img src=%q> if it is a still, or — when they asked for "+
			"the person to speak — as a <video data-media=\"avatar\" "+
			"data-media-photo=%q data-media-intent=\"their line\"> so the "+
			"photograph itself talks. Rewrite the film to use it properly; you "+
			"may change whatever that takes.",
		strings.Join(missing, ", "), missing[0], missing[0])
}
