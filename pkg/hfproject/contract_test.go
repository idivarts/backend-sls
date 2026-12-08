package hfproject

import (
	"strings"
	"testing"
)

// The contrast bar belongs HERE, not in the brand kit.
//
// It used to live only in brandPromptBlock, which is built from a brand's
// design system — so a brand without one was asked to write a film with no
// mention of contrast at all, and then had it refused by a gate measuring
// exactly that. The gate is the same for every design; the instruction has to
// be too.
func TestTheContractNamesTheContrastBarEveryDesignIsHeldTo(t *testing.T) {
	c := AuthoringContract
	for _, want := range []string{"3:1", "4.5:1", "WCAG AA"} {
		if !strings.Contains(c, want) {
			t.Fatalf("the authoring contract never mentions %q, but check measures it", want)
		}
	}
	// Naming the threshold is not enough: a tint over a photograph is the
	// pairing that actually fails, and a model told only the number keeps
	// reaching for it.
	if !strings.Contains(c, "scrim") && !strings.Contains(c, "solid panel") {
		t.Fatal("the contract names the bar but not how to clear it over an image")
	}
}

// Every rule in the list is enforced by check, so the list has to stay a list:
// a rule appended without a number reads as prose and gets skimmed.
// ⚠️ 11, not 16. Phase 21d deleted five of them — the ones that were a
// paraphrase of the renderer's own rules (real time, tweening
// display/visibility, the film's length, the safe-area box, and the generic
// half of the font rule). Those now reach the model from the installed
// package itself. The count is asserted rather than the list because a GAP is
// the failure that matters: a rule deleted from the middle leaves the prompt
// telling the model to obey a rule 7 that is not there.
func TestTheContractRulesAreNumberedWithoutAGap(t *testing.T) {
	const rules = 11
	for n := 1; n <= rules; n++ {
		marker := "\n" + itoa(n) + ". "
		if !strings.Contains(AuthoringContract, marker) {
			t.Fatalf("rule %d is missing from the contract", n)
		}
	}
	if strings.Contains(AuthoringContract, "\n"+itoa(rules+1)+". ") {
		t.Fatalf("there is a rule %d; update this test's count with it", rules+1)
	}
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// ⚠️ The contract's own examples are copied by the model, so an example that
// fails the gate fails every film that follows it.
//
// This is not hypothetical. The <audio> examples carried no data-start, and
// check refuses untimed media the moment it has a file to play — so the first
// design authored after the rewrite loop shipped was refused with
// `<audio id="bgm"> has src but no data-start`, which is exactly what the
// contract had told it to write.
func TestEveryMediaExampleInTheContractIsTimed(t *testing.T) {
	c := AuthoringContract
	els := mediaElements(c)
	// A finder that finds nothing passes every assertion below it.
	if len(els) < 3 {
		t.Fatalf("found %d media examples; the contract shows an image, a score and a voiceover", len(els))
	}
	for _, el := range els {
		if !strings.Contains(el, "data-start") {
			t.Errorf("this example is untimed, and check refuses untimed media:\n  %s", el)
		}
		if !strings.Contains(el, "data-duration") {
			t.Errorf("this example has a start but no duration:\n  %s", el)
		}
	}
	// A caption track is timed too, and it declares no media of its own.
	if !strings.Contains(c, `data-captions="vo" data-start=`) {
		t.Error("the caption-track example is untimed")
	}
	// And the rule is stated, not only demonstrated: a model that copies the
	// example gets it right, a model that writes its own needs telling.
	if !strings.Contains(c, "untimed media") {
		t.Error("the contract shows timed media but never says it is required")
	}
}

// mediaElements returns the full text of every element in the contract that
// declares media — from its opening "<" to the ">" that closes the tag, so a
// declaration wrapped across lines is still read as one thing.
func mediaElements(c string) []string {
	var out []string
	for i := 0; ; {
		// Phase 21b: the film carries the COMMAND, so this is the attribute
		// that marks a media example now. The old data-media pair is still
		// read by the worker (every design in S3 has it) but the contract no
		// longer teaches it, and an example nobody is shown cannot be copied.
		j := strings.Index(c[i:], `data-media-args=`)
		if j < 0 {
			return out
		}
		at := i + j
		start := strings.LastIndex(c[:at], "<")
		end := strings.Index(c[at:], ">")
		if start < 0 || end < 0 {
			return out
		}
		out = append(out, strings.Join(strings.Fields(c[start:at+end+1]), " "))
		i = at + end + 1
	}
}

// The contract tells the model how to make a person in a photograph talk.
//
// ── Why this is pinned ───────────────────────────────────────────────────
// Asked to make an uploaded photo speak, the studio wrote a still and a
// separate voiceover over it — a slideshow — because nothing in the
// contract said there was another way to ask. The avatar declaration is
// that other way, and three parts of it carry the whole behaviour: the
// type, the REQUIRED photo, and the instruction to prefer it over a still
// with a voiceover.
func TestTheContractExplainsHowToMakeAPersonTalk(t *testing.T) {
	c := AuthoringContract
	for _, want := range []string{
		`"--type","avatar"`,
		"--photo",
		"--voice",
		"rather than placing the",
	} {
		if !strings.Contains(c, want) {
			t.Fatalf("the contract never mentions %q, so the model cannot ask for one", want)
		}
	}
	// The photo is what makes it THIS person; an avatar without one is
	// dropped by the worker, so the contract must say it is required.
	if !strings.Contains(c, "--photo is REQUIRED") {
		t.Fatal("the contract does not say the photograph is required")
	}
}

// An avatar talks, and the example has to say so.
//
// ── Why this is pinned ───────────────────────────────────────────────────
// The first real talking photo on dev generated correctly — and then the
// whole film was refused:
//
//	<video id="founder-talk"> has data-start but declares neither muted nor
//	data-has-audio
//
// The element had been copied, attribute for attribute, from the example in
// this contract, which did not carry data-has-audio. So every avatar the
// model wrote was refused by the gate AFTER the generation had been paid
// for. The worker now writes the attribute too (soundDeclaration, in
// media.ts) — belt and braces, because the two failures have different
// causes: the model writing a bad element, and an element authored some
// other way.
func TestTheContractsAvatarDeclaresItsSound(t *testing.T) {
	c := AuthoringContract
	// The example itself, since that is what gets copied.
	block := c[strings.Index(c, `<video id="founder"`):]
	block = block[:strings.Index(block, "</video>")]
	if !strings.Contains(block, `data-has-audio="true"`) {
		t.Errorf("the avatar example has no data-has-audio, and check refuses it:\n  %s", strings.Join(strings.Fields(block), " "))
	}
	// And the rule in words, for a model that writes its own element.
	if !strings.Contains(c, `data-has-audio="true" is REQUIRED on an avatar`) {
		t.Error("the contract shows the attribute but never says it is required")
	}
}

// A timed <video> may not live inside a timed scene.
//
// ── Why this is pinned ───────────────────────────────────────────────────
// Rule 2 tells the model that every timed element goes INSIDE a scene, and
// for text and images that is right. A <video> is the exception, because it
// carries a source timeline of its own: check refuses it with
//
//	<video> with data-start is nested inside <section id="founder"> which
//	also has data-start
//
// and explains that the frame extractor reads the video's data-start as an
// offset into the FILE while the wrapper decides visibility. Measured on
// dev, on the run straight after the avatar's audio was fixed — the film a
// model would naturally build, scene by scene, cannot hold an avatar.
func TestTheContractKeepsATimedVideoOutOfATimedScene(t *testing.T) {
	c := AuthoringContract
	if !strings.Contains(c, "A TIMED <video> GOES DIRECTLY UNDER THE ROOT") {
		t.Fatal("the contract never says where a timed video goes, and rule 2 sends it into a scene")
	}
	// Rule 2 is the thing being excepted, so the exception has to name it:
	// a model reading two rules that contradict each other picks one.
	if !strings.Contains(c, "rule 2 does not apply") {
		t.Error("the exception does not say which rule it is an exception to")
	}
	// And an <img> must NOT be swept up in it — every scene with a
	// photograph in it nests one, and they pass.
	if !strings.Contains(c, "An <img> has no source timeline") {
		t.Error("the contract does not say images are still nested, so the model will hoist them too")
	}
}

// A language is not a voice.
//
// ── Why this is pinned ───────────────────────────────────────────────────
// The first working talking photo on dev (3 December 2026) was a man, and
// he spoke as a woman. Nothing failed: the film said
// data-media-voice="English", which this contract had offered as one of the
// two things that attribute takes, and `media-use` reads a language as
// "HeyGen's FIRST public voice in it" — Leanne, female. Every avatar in
// every film, whoever was in the picture, was Leanne.
//
// The other thing it offered — "a HeyGen voice id" — was a field nothing
// could fill, because no catalogue was ever in front of the model. So the
// contract now asks for the voice in WORDS, which the worker searches
// (services/render-worker/src/voices.ts), and the chat has search_voices
// for picking a specific one.
func TestTheContractAsksWhoTheAvatarSoundsLike(t *testing.T) {
	c := AuthoringContract

	// The example is what gets copied, so the example must carry a register.
	block := c[strings.Index(c, `<video id="founder"`):]
	block = block[:strings.Index(block, "</video>")]
	if !strings.Contains(block, `"--voice","male"`) {
		t.Errorf("the avatar example names no register:\n  %s", strings.Join(strings.Fields(block), " "))
	}

	// And the trap in words, because a model that writes its own element
	// will otherwise reach for the language it knows the film is in.
	for _, marker := range []string{
		`A language on its own ("English") is NOT a voice`,
		"searched against HeyGen's catalogue",
		"register, because that is the part that must not be guessed",
	} {
		if !strings.Contains(c, marker) {
			t.Errorf("the contract never says %q, so a language will be written again", marker)
		}
	}
}

// ── Phase 21b: the contract stops being a mirror of the CLI ──────────────
//
// It used to enumerate seven media types and the handful of flags the worker
// happened to translate, which meant every capability the CLI gained was
// invisible until somebody edited this string. The model can read the CLI's
// own help now, so the contract's job is to say THAT, plus the three things
// the help cannot know: which arguments are not the film's to choose.
func TestTheContractTellsTheModelToAskTheToolWhatItTakes(t *testing.T) {
	c := AuthoringContract
	for _, want := range []string{
		`hf_help("media-use generate")`,
		"hf_run",
		"data-media-args",
	} {
		if !strings.Contains(c, want) {
			t.Fatalf("the contract never mentions %q, so the model cannot find the flags itself", want)
		}
	}
}

// A command carrying one of these is refused, so the contract must say so
// before the film is written rather than after it is rejected.
func TestTheContractNamesTheArgumentsThatAreNotTheFilmsToChoose(t *testing.T) {
	c := AuthoringContract
	for _, want := range []string{"--out", "--project", "--api-key", "--provider"} {
		if !strings.Contains(c, want) {
			t.Fatalf("the contract does not say %q is refused, so a film will carry it and be refused", want)
		}
	}
	if !strings.Contains(c, "No path may leave the project directory") {
		t.Fatal("the contract does not mention the path rule the worker enforces")
	}
}

// The JSON array form, and WHY it is the recommended one.
//
// A prompt almost always contains a comma or a space. In the string form both
// have to survive HTML parsing and then argv splitting, and a model that
// writes the string form without quotes loses half its prompt silently — the
// film gets the wrong music and nothing reports a fault.
func TestTheContractRecommendsTheUnambiguousForm(t *testing.T) {
	c := AuthoringContract
	if !strings.Contains(c, "A JSON ARRAY of arguments") {
		t.Fatal("the contract does not say which form to write the command in")
	}
	if !strings.Contains(c, "cannot be lost") {
		t.Fatal("the contract does not say why the array form matters")
	}
}

// Resolve is mostly free and generate is charged, and a model that does not
// know the difference reaches for the expensive one by habit.
func TestTheContractSaysWhichSubcommandCostsMoney(t *testing.T) {
	c := AuthoringContract
	for _, want := range []string{"resolve", "generate", "charged", "Prefer resolve"} {
		if !strings.Contains(c, want) {
			t.Fatalf("the contract never says %q", want)
		}
	}
}
