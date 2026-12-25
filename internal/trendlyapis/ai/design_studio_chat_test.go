package ai

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/pkg/hfproject"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

// ⚠️ The studio chat must not run on the chat lane.
//
// It IS a chat, so TaskChat is the obvious answer and the wrong one:
// Resolve takes the first allowed model the plan unlocks, and the two task
// lists start differently. Routing the studio to TaskChat silently drops
// it from Opus to Flash, with the dropdown still naming Opus.
func TestDesignStudioRunsOnTheDesignLane(t *testing.T) {
	if got := TaskForModule(moduleDesign); got != openrouter.TaskDesign {
		t.Fatalf("the studio chat runs on %q, want %q", got, openrouter.TaskDesign)
	}
	// The content surface used to be on this lane too, because it drove the
	// v2 HTML design editor. It designs nothing now, so it belongs with the
	// other planner surfaces — and the frontend's taskForModule has to agree,
	// or a model the task does not allow is silently swapped while the
	// dropdown goes on naming it.
	for _, m := range []string{moduleContent, moduleStrategy, moduleCalendar, moduleOnboarding, "general", ""} {
		if got := TaskForModule(m); got != openrouter.TaskChat {
			t.Fatalf("module %q should be an ordinary chat, got %q", m, got)
		}
	}
}

// The default model for a film is Claude Opus 4.8, and it is the task list
// that decides it — Resolve takes the first allowed entry.
func TestTheStudioLeadsWithOpus(t *testing.T) {
	// Read from the built-in registry's own source rather than a live
	// lookup: Firestore's ai_config REPLACES this at runtime, so a test
	// against the live registry would pass or fail on a document rather
	// than on the decision recorded here.
	raw, err := os.ReadFile("../../../pkg/openrouter/models.go")
	if err != nil {
		t.Fatalf("could not read the registry: %v", err)
	}
	line := ""
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.Contains(l, "TaskDesign:") && strings.Contains(l, "Allowed") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatal("the design task is not in the built-in registry")
	}
	first := strings.Index(line, "Allowed: []string{\"")
	if first < 0 {
		t.Fatalf("could not read the design task's model list: %s", line)
	}
	rest := line[first+len("Allowed: []string{\""):]
	lead := rest[:strings.Index(rest, "\"")]
	if lead != "anthropic/claude-opus-4.8" {
		t.Fatalf("the studio leads with %q; the decision on record is anthropic/claude-opus-4.8", lead)
	}
}

// The studio gets the tools that change ITS film, and not the ones that
// change a content's design.
func TestDesignStudioToolsAreTheRightOnes(t *testing.T) {
	have := map[string]bool{}
	for _, tool := range toolsForModule(moduleDesign) {
		have[tool.Function.Name] = true
	}
	for _, want := range []string{toolReadHyperframesProject, toolWriteHyperframesProject, toolStartDesignAuthoring} {
		if !have[want] {
			t.Fatalf("the studio chat cannot %s", want)
		}
	}
	// The v2 design tools used to be checked for here, because offering them
	// beside these would have let a model call generate_design with a
	// designId it had no business with. They no longer exist, so the guard
	// is now that nothing names a CONTENT: every tool on this surface takes
	// a designId, and one that took a contentId would be reaching back into
	// the retired document model.
	for _, tool := range designStudioTools() {
		if strings.Contains(strings.ToLower(tool.Function.Description), "contentid") {
			t.Fatalf("studio tool %s mentions a contentId", tool.Function.Name)
		}
	}
	// Read before write: the write tool replaces the project whole.
	var desc string
	for _, tool := range designStudioTools() {
		if tool.Function.Name == toolReadHyperframesProject {
			desc = tool.Function.Description
		}
	}
	if !strings.Contains(strings.ToLower(desc), "before write_hyperframes_project") {
		t.Fatal("the read tool does not tell the model to read before it writes")
	}

	// ⚠️ A first authoring is a JOB, and the model must be told which tool
	// is which. Writing a film inside the turn means it dies with the
	// socket — every disconnect a lost film the org already paid for.
	var authorDesc string
	for _, tool := range designStudioTools() {
		if tool.Function.Name == toolStartDesignAuthoring {
			authorDesc = strings.ToLower(tool.Function.Description)
		}
	}
	for _, phrase := range []string{"not write_hyperframes_project", "background job"} {
		if !strings.Contains(authorDesc, phrase) {
			t.Fatalf("the authoring tool does not say %q, so the model will write inline instead", phrase)
		}
	}
}

// The project read hands back the film's source and not its media.
func TestProjectReadSkipsMedia(t *testing.T) {
	for _, src := range []string{"index.html", "compositions/hook.html", "style.css", "data.json"} {
		if !isProjectSource(src) {
			t.Fatalf("%q is part of the project the model writes", src)
		}
	}
	for _, asset := range []string{
		".media/audio/bgm/bgm_001.wav", "assets/pour.jpg", "player.html", "", "frames/0001.png",
	} {
		if isProjectSource(asset) {
			t.Fatalf("%q is not source; handing a model its bytes spends the context on nothing", asset)
		}
	}
}

// A file's key is the prefix joined to its relative path.
//
// ── Why this test exists ─────────────────────────────────────────────────
// mediastore.ListPrefix returns paths RELATIVE to the prefix and
// mediastore.Get takes a FULL key, and the read tool passed the first
// straight into the second. The bucket was asked for "index.html" at its
// root, every source came back unreadable, and the file LIST still looked
// right — so the model saw a film it could not open and said it must still
// be being written. The studio chat could not read a single film from the
// day it shipped.
func TestProjectKeyIsAbsolute(t *testing.T) {
	const prefix = "design-projects/brand1/design1/revisions/3"

	for _, c := range []struct{ rel, want string }{
		{"index.html", prefix + "/index.html"},
		{"compositions/hook.html", prefix + "/compositions/hook.html"},
		// A leading slash on either side must not double up.
		{"/index.html", prefix + "/index.html"},
	} {
		if got := projectKey(prefix, c.rel); got != c.want {
			t.Fatalf("projectKey(%q, %q) = %q, want %q", prefix, c.rel, got, c.want)
		}
	}
	if projectKey(prefix+"/", "index.html") != prefix+"/index.html" {
		t.Fatal("a trailing slash on the prefix must not double up")
	}
	// The bug, named: the key must never be the bare relative path.
	if projectKey(prefix, "index.html") == "index.html" {
		t.Fatal("the key is the relative path — Get would look at the bucket root")
	}
}

// Media a project ASKS for is not media it HAS.
//
// ── Why this matters ─────────────────────────────────────────────────────
// A project declares media as an element with data-media-intent and no src,
// and a later pass fetches the file and fills the src in. Authoring runs
// that pass; the chat's write did not. A user asked for music, the model
// correctly declared `<audio data-media="bgm" data-media-intent="warm,
// minimal, no vocals">`, said it had added the track — and the film played
// in silence, because no file was ever fetched. Counting the declarations
// is what lets the write queue the fetch and stop the model claiming the
// music is already there.
func TestUnresolvedMediaCountsDeclarationsOnly(t *testing.T) {
	p := &hfproject.Project{Clips: []hfproject.Clip{
		// Declared, no file: these are the ones that need fetching.
		{Kind: hfproject.ClipMusic, ElementID: "score"},
		{Kind: hfproject.ClipVoice, ElementID: "vo-1"},
		{Kind: hfproject.ClipImage, ElementID: "hero", Src: "   "},
		// Resolved: a file is already behind them.
		{Kind: hfproject.ClipVideo, ElementID: "b-roll", Src: ".media/video/1.mp4"},
		{Kind: hfproject.ClipSound, ElementID: "whoosh", Src: ".media/audio/sfx/1.wav"},
		// Not media at all — a scene has no file and never will.
		{Kind: hfproject.ClipScene, ElementID: "scene-1"},
		{Kind: hfproject.ClipCaptions, ElementID: "cc"},
	}}
	if got := unresolvedMedia(p); got != 3 {
		t.Fatalf("unresolvedMedia = %d, want 3 (the music, the voiceover and the image)", got)
	}
	if got := unresolvedMedia(&hfproject.Project{}); got != 0 {
		t.Fatalf("a project with no clips has nothing pending, got %d", got)
	}
}

// A reference the film cannot satisfy is caught while the model can still
// change it.
//
// The alternative is the gate finding it minutes later — "404 loading
// assets/fonts/space-grotesk-700.woff2" in a red banner over a film that
// will not finish. The model cannot upload a woff2, so the only useful
// moment to say so is while it is being told what it just saved.
func TestDanglingAssetsNamesWhatIsMissing(t *testing.T) {
	project := &hfproject.Project{Files: []hfproject.File{{
		Path: "index.html",
		Content: `<style>@font-face{src:url('assets/fonts/space-grotesk-700.woff2')}` +
			`:root{--brand-logo:url('assets/brand-logo.png')}</style>` +
			`<img src="assets/fonts/inter-400.woff2">`,
	}}}
	kept := map[string]bool{"assets/fonts/inter-400.woff2": true}

	got := danglingAssets(project, kept)
	if len(got) != 2 {
		t.Fatalf("danglingAssets = %v, want the font and the logo", got)
	}
	for _, want := range []string{"assets/fonts/space-grotesk-700.woff2", "assets/brand-logo.png"} {
		found := false
		for _, g := range got {
			if g == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%q is referenced and not in the film, but was not reported: %v", want, got)
		}
	}
	// A file the film DOES have is not a problem, and must not be reported
	// — a warning that cries wolf is one the model learns to write past.
	for _, g := range got {
		if g == "assets/fonts/inter-400.woff2" {
			t.Fatal("a file carried forward into the revision was reported as missing")
		}
	}
	if n := len(danglingAssets(project, map[string]bool{
		"assets/fonts/space-grotesk-700.woff2": true,
		"assets/brand-logo.png":                true,
		"assets/fonts/inter-400.woff2":         true,
	})); n != 0 {
		t.Fatalf("nothing is missing, got %d", n)
	}
}

// The chat is told what is wrong with the film, because it is the only
// party that can fix it.
func TestDesignFaultCarriesTheGateFindings(t *testing.T) {
	d := &trendlymodels.Design{
		PreviewStatus:   trendlymodels.DesignPreviewFailed,
		PreviewError:    "404 loading assets/fonts/space-grotesk-700.woff2",
		PreviewFindings: []string{"404 loading assets/fonts/space-grotesk-700.woff2"},
	}
	got := designFault(d)
	for _, want := range []string{"FAILED", "space-grotesk-700.woff2", "assets/"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the fault does not mention %q:\n%s", want, got)
		}
	}
	if designFault(&trendlymodels.Design{}) != "" {
		t.Fatal("a film with nothing wrong with it says nothing")
	}
}

// Declared media and real media look identical on a timeline; only one of
// them plays.
func TestPendingMediaCountsWhatThePlayerCannotPlay(t *testing.T) {
	got := pendingMedia([]trendlymodels.DesignClip{
		{Kind: "music"},                          // declared
		{Kind: "voice", Src: " "},                // declared, blank src
		{Kind: "image", Src: ".media/img/1.png"}, // real
		{Kind: "scene"},                          // never has a file
		{Kind: "captions"},                       // nor this
	})
	if got != 2 {
		t.Fatalf("pendingMedia = %d, want 2 (the music and the voiceover)", got)
	}
}

// The studio chat can ask for a film to be finished.
func TestPrepareToolIsOffered(t *testing.T) {
	var desc string
	for _, tool := range designStudioTools() {
		if tool.Function.Name == toolPrepareDesign {
			desc = strings.ToLower(tool.Function.Description)
		}
	}
	if desc == "" {
		t.Fatal("prepare_design is not offered, so the model cannot fetch declared media")
	}
	// The description has to say WHY, or the model will not reach for it:
	// a declaration looks like a finished clip from where it is standing.
	for _, phrase := range []string{"declare", "silent", "queued"} {
		if !strings.Contains(desc, phrase) {
			t.Fatalf("the prepare tool does not mention %q", phrase)
		}
	}
}

// Deleting an @font-face is not how you fix a missing font.
//
// ── The loop this closes ─────────────────────────────────────────────────
// On dev the chat was asked to fix a film failing on a dangling woff2. It
// removed both @font-face rules, said the film should render — and the
// gate came back with "Font family used without @font-face declaration:
// space grotesk", because the families were still named. A family is only
// safe when the project declares it, the document links it from Google
// Fonts, or the renderer bundles it.
func TestUndeclaredFontsCatchesTheNamedButNotDeclared(t *testing.T) {
	p := &hfproject.Project{Files: []hfproject.File{{
		Path: "index.html",
		Content: `<style>` +
			`@font-face{font-family:'Brand Sans';src:url('assets/fonts/brand.woff2')}` +
			`h1{font-family:'Space Grotesk',sans-serif}` +
			`h2{font-family:'Brand Sans',sans-serif}` +
			`p{font-family:Inter,sans-serif}` +
			`small{font-family:var(--brand-font-body)}` +
			`</style>`,
	}}}
	got := undeclaredFonts(p)
	if len(got) != 1 || got[0] != "space grotesk" {
		t.Fatalf("undeclaredFonts = %v, want only [space grotesk]", got)
	}
}

// A family the document links from Google Fonts is fine, and so is one the
// renderer bundles — flagging either would be a warning that cries wolf.
func TestUndeclaredFontsAcceptsLinkedAndBundled(t *testing.T) {
	p := &hfproject.Project{Files: []hfproject.File{{
		Path: "index.html",
		Content: `<link href="https://fonts.googleapis.com/css2?family=Space+Grotesk:wght@700">` +
			`<style>h1{font-family:'Space Grotesk'}h2{font-family:Poppins}` +
			`h3{font-family:"Playfair Display",serif}</style>`,
	}}}
	if got := undeclaredFonts(p); len(got) != 0 {
		t.Fatalf("nothing here is unresolvable, got %v", got)
	}
}

// What the studio chat is told about voices, both halves of it measured.
//
// A film that names a LANGUAGE is read by HeyGen's first voice in it — one
// particular woman — which is how the first working talking photo on dev
// came out as a man speaking as her. And a clip that already has a file
// keeps it, so rewriting data-media-voice on its own changes nothing
// audible: the resolver skips anything whose data-media-resolved agrees
// with its src.
func TestTheStudioIsToldHowToCastAndRecastAVoice(t *testing.T) {
	for _, marker := range []string{
		"search_voices",       // the catalogue is a search, not a list
		"data-media-voice",    // where the answer goes
		"a LANGUAGE",          // and why a language is not an answer
		"preview URL",         // so the user can hear it first
		"emptying its src",    // or the old recording survives
		"data-media-resolved", // the other half of "made again"
		"prepare_design",      // what actually re-fetches it
	} {
		if !strings.Contains(voiceGuidance, marker) {
			t.Errorf("the studio is never told %q, so a voice change will do nothing", marker)
		}
	}

	// It is a fragment of a prompt, so it must not start a line mid-sentence
	// against whatever was written before it.
	if !strings.HasPrefix(voiceGuidance, "\n") {
		t.Error("the guidance runs into the line above it")
	}
}

// ── Why a literal voice id must never appear in a prompt ────────────────────
// This test exists because one did. The authoring tool's description
// illustrated "pass its id" with a real 32-hex id — Raghavan's, the voice a
// live search had just returned — and an example in a prompt is a default: a
// model that is told to search but shown an id it can copy will copy it, and
// every speaker in every film comes out as the same man. Which is the exact
// bug the search replaced, with a different voice.
//
// It is also the rule the whole feature rests on: NOTHING in this repository
// records which voices exist, because HeyGen holds thousands and retires them,
// so an id written down here is wrong from the day it is written.
func TestNoPromptCarriesALiteralVoiceID(t *testing.T) {
	voiceID := regexp.MustCompile(`\b[0-9a-f]{32}\b`)

	texts := map[string]string{"voiceGuidance": voiceGuidance}
	for _, tool := range designStudioTools() {
		texts["tool "+tool.Function.Name] = tool.Function.Description
	}
	for where, text := range texts {
		if hit := voiceID.FindString(text); hit != "" {
			t.Errorf("%s hands the model a voice id to copy (%s) instead of making it search", where, hit)
		}
	}

	// And the authoring tool must still say where an id comes from, or the
	// casting it is asked to do has no mechanism.
	for _, tool := range designStudioTools() {
		if tool.Function.Name != toolStartDesignAuthoring {
			continue
		}
		for _, phrase := range []string{"search_voices", "voice_id"} {
			if !strings.Contains(tool.Function.Description, phrase) {
				t.Errorf("the authoring tool never says %q, so a brief cannot cast a voice", phrase)
			}
		}
	}
}

// TestDesktopPromptDoesNotCarryWebTools guards the fix for the desktop studio
// doing nothing when asked for an edit or for media.
//
// The desktop ran on the WEB studio's instructions, which name three things it
// has not got — start_design_authoring, prepare_design, and declaring media as
// data-media attributes. A model told to use tools that do not exist either
// tries them and gives up, or describes a change it never made.
func TestDesktopPromptDoesNotCarryWebTools(t *testing.T) {
	got := buildSystemPrompt(nil, moduleDesignDesktop, "", "")
	for _, banned := range []string{
		"start_design_authoring",
		"prepare_design",
		"data-media-intent",
	} {
		if strings.Contains(got, banned) {
			t.Fatalf("the desktop prompt names %q, which does not exist on the desktop", banned)
		}
	}
	for _, needed := range []string{
		"write_project_file",
		"hf_run",
		"media-use resolve",
		"studio_look",
		"changed\": false",
	} {
		if !strings.Contains(got, needed) {
			t.Fatalf("the desktop prompt never mentions %q", needed)
		}
	}
}

// TestWebPromptIsUnchanged makes sure the desktop's tail did not displace the
// web studio's own — the two surfaces share a module and a thread, and only
// the instructions differ.
func TestWebPromptIsUnchanged(t *testing.T) {
	got := buildSystemPrompt(nil, moduleDesign, "", "")
	if !strings.Contains(got, "start_design_authoring") {
		t.Fatal("the web studio lost its own authoring instructions")
	}
	if strings.Contains(got, "write_project_file") {
		t.Fatal("the web studio was given the desktop's file tools")
	}
}

// TestDesktopIsStillTheDesignStudio keeps the craft standards and the brand
// kit on the desktop: it is authoring the same kind of thing.
func TestDesktopIsStillTheDesignStudio(t *testing.T) {
	if !moduleIsDesignStudio(moduleDesignDesktop) {
		t.Fatal("the desktop stopped counting as the design studio")
	}
	if !strings.Contains(buildSystemPrompt(nil, moduleDesignDesktop, "", ""), "DESIGN STANDARDS") {
		t.Fatal("the desktop lost the craft standards")
	}
}

/*
 * A facts-only build must not carry the post.
 *
 * HTTPDesignContext calls designFilmFacts (tools=false) and then publishes
 * designContentBlock as a block of its own. The tail write here was not
 * gated, so the local agent was sent the whole post twice: on a real design
 * that was 6,782 chars of verbatim duplicate inside a 16,617-char context —
 * ~1,700 tokens on every turn — and the "what the assistant knows" panel
 * showed it twice under two headings.
 *
 * Both paths through renderDesignBrief have to be covered, because the
 * empty-design path returns early and was already gated while the tail was
 * not. A design with a ContentID and tools=false must also make no Firestore
 * call, which is what lets this test exist without a client.
 */
func TestFactsOnlyBriefNeverCarriesTheContent(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    *trendlymodels.Design
	}{
		{"empty design", &trendlymodels.Design{ContentID: "EbCkEdmUGgsxSUHZPOXq"}},
		{"written design", &trendlymodels.Design{
			ContentID:     "EbCkEdmUGgsxSUHZPOXq",
			ProjectPrefix: "design-projects/b/d/revisions/3",
			DurationMs:    34200,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := renderDesignBrief(tc.d, "brand", "design", false)
			if strings.Contains(out, "THE CONTENT THIS FILM IS FOR") {
				t.Error("a facts-only brief carried the content block; the context endpoint adds it separately")
			}
			if strings.Contains(out, "contentId:") {
				t.Error("a facts-only brief named the contentId in the film block")
			}
		})
	}
}
