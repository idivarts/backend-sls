package hfproject

// OUR half of the authoring contract.
//
// Two things write Hyperframes projects: the interactive chat tool
// (write_hyperframes_project) and the async authoring job. They must be held
// to the SAME rules, or a design written one way renders and the same design
// written the other way does not — and nobody would know which path produced
// the broken one.
//
// ⚠️ This file is no longer the whole contract, and what left it is the point.
// Until 21d it also paraphrased the renderer's own rules, which is a second
// copy of a pinned dependency's behaviour with nothing keeping it true — and
// it had shipped wrong twice. Those rules now come from the installed package
// at runtime (contract_runtime.go: `docs data-attributes` plus the twelve-rule
// Contract section of its own SKILL.md), so a version bump updates the prompt
// with no edit here.
//
// What is left below is what no upstream document will ever tell us. It is
// most of the text, which was the surprise of that phase:
//
//   - OVERRIDES. Their shape mounts one sub-composition per scene, and their
//     attribute reference documents data-composition-src. That path does not
//     render here (see the measurement below), so the override has to name the
//     attribute and refuse it, in the same prompt that just documented it.
//   - OUR MACHINERY. data-media-args is ours; it appears in no upstream doc,
//     because in their world a person runs media-use at a keyboard and here we
//     run it for the model between the write and the check. So are the refused
//     flags, the studio's track rows and the brand kit's variables.
//   - MEASURED HERE. The fonts this container actually resolves, the
//     two-words-per-second voiceover budget, the avatar casting rule, and the
//     contrast failures `check` refuses films for.
//
// Every rule below was learned by rendering a real reel and reading what
// `check --json` complained about. The ones that cost a cycle to find are
// marked in the prose, because a rule with a reason survives an edit and a
// bare rule does not.
//
// ⚠️ ONE DOCUMENT, NOT A DIRECTORY OF COMPOSITIONS — the rule that cost the
// most to find.
//
// Hyperframes' own shape is a root that mounts one sub-composition per scene
// through data-composition-src, and that is what this contract asked for
// until 2026-11-13. It does not survive OUR render environment. Measured, on
// one real project, in the worker's own image:
//
//	hyperframes play      → correct: mounted, styled, scrubbable
//	hyperframes snapshot  → correct, at every timestamp sampled
//	hyperframes render    → WRONG: unstyled default-serif text in the
//	                        top-left, every frame identical, as though the
//	                        sub-compositions had never mounted
//
// The same project, the same container, the same browser. Ruled out along the
// way: GSAP outside <template> (dropped — a scene file's outside-template
// content is discarded), inside it (a cloned template's scripts do not
// execute), inlined whole, --shm-size=512m, network on, --no-best-effort,
// deleting /.dockerenv (which does flip forceScreenshot to false, but
// BeginFrame still cannot run without a GPU), and pointing the CLI at
// Playwright's chromium_headless_shell.
//
// Render is forced into screenshot capture inside Docker with no GPU, and
// sub-composition mounting does not survive that path. A SINGLE-DOCUMENT
// project renders correctly on exactly the same setup — styled, animated,
// 383 KB against the broken 62.5 KB — and passes `check` with ok=true.
//
// So the contract now asks for one document. Two bugs die with it: the
// mounting failure, and the GSAP-in-a-composition problem that produced the
// "Composition uses GSAP but no GSAP script is loaded" wall (a scene file is
// a separate context and there was no way to get GSAP into it from out here).
// One document has one <head>, one script tag, one timeline.
//
// If the render path is ever fixed — a GPU on the task, chrome-headless-shell
// for arm64, or an upstream fix — sub-compositions become available again and
// this decision is worth revisiting. Nothing else depends on it.

// AuthoringContract is the shape and the rules of a Hyperframes project.
const AuthoringContract = `A Hyperframes project is rendered to MP4 by seeking a paused GSAP timeline frame by frame.

WHERE THIS DEPLOYMENT DIFFERS FROM STOCK HYPERFRAMES. The renderer's own
contract holds except where this section overrides it — including where it is
quoted above, which is where these overrides win. They are not preferences;
each one is a measured failure of this deployment's render path.

WRITE ONE FILE: index.html. Everything — styles, scenes, the timeline — lives in it.
Do NOT create files under compositions/ and do NOT use data-composition-src,
even though the renderer's own attribute reference documents it: a mounted
sub-composition does not render in this environment, and the film comes out as
unstyled default-serif text in the corner of every frame. One document means one
<head>, one script tag and one timeline, registered as window.__timelines["main"]
on a root carrying data-composition-id="main".

THE FILM'S SIZE IS GIVEN TO YOU below, per design, and is usually portrait.
Ignore any default resolution named anywhere else.

YOU CANNOT RUN THE CLI. No init, capture, snapshot, preview, render or
catch-up — the only tools you have are the ones you were given, and media is
declared in the film rather than fetched by you (see below).

index.html:
<html data-composition-variables='[{"id":"headline","type":"string","label":"Headline","default":"…"}]'>
  <head>
    <style>
      /* every style the film needs */
      .scene { position:absolute; inset:0; display:flex; flex-direction:column;
               align-items:center; justify-content:center; }
    </style>
  </head>
  <body style="margin:0;background:#0E0B09">
    <div id="root" data-composition-id="main" data-start="0" data-duration="12"
         data-width="1080" data-height="1920" style="position:absolute;inset:0;overflow:hidden">

      <section id="hook" class="scene" data-scene="hook" data-start="0" data-duration="4">
        <h1 id="hook-title" class="clip" data-start="0" data-duration="4" data-var-text="headline">…</h1>
      </section>

      <section id="benefits" class="scene" data-scene="benefits" data-start="4" data-duration="5">
        …
      </section>

    </div>
    <script>
      const tl = gsap.timeline({ paused: true });
      tl.fromTo("#hook-title", { opacity: 0, y: 30 }, { opacity: 1, y: 0, duration: 0.5 }, 0.1);
      window.__timelines["main"] = tl;
    </script>
  </body>
</html>

ALSO ENFORCED HERE — learned by rendering real films and reading what check
refused. Breaking one fails the render even though nothing above forbids it:
1. Each scene is a <section> directly under the root carrying data-scene="<id>", data-start and data-duration — and NOT class="clip", because a clip that contains other elements is flagged by check. The runtime still hides a section outside its time range. These ids and times are what the app draws its timeline from, so every scene needs them, and scenes must not overlap in time.
2. Scenes that are not on screen must not be visible: give every scene opacity:0 in CSS and let the timeline bring it in and take it out. Two scenes drawn at once is the most common way a film comes out unreadable.
3. Use fromTo, never from. The renderer re-seeks, and "from" records its start state once, so it drifts on seek-back.
4. The first scene's main element starts at data-start="0". A clip starting at 0.15 leaves frame 0 empty, and frame 0 is the thumbnail social players use.
5. Size the root and every scene with inset: 0, never hard-coded pixels.
6. Ids must be unique across the document — prefix them with the scene (#hook-title, not #title).
7. Never add a <script src> for GSAP. The worker vendors GSAP and injects it into <head>; a tag you write is one we would immediately rewrite.
8. Fonts: of the families that resolve by name, this container has only 'Noto Sans', 'Liberation Sans', 'DejaVu Sans' and the generic families. Anything else needs an @font-face to a file in assets/ — including a family named in the brand kit, which is supplied to you as a file for exactly this reason.
9. Something must keep moving: a stretch over 3s with nothing changing fails the check. Mark a deliberate pause data-hold.
10. Do not tween a property the browser snaps to whole pixels during layout — letterSpacing, width, height, margin, padding. check rejects them. Animate transform, opacity, scale, x and y instead.
11. Every word must clear WCAG AA against what is ACTUALLY behind it: 3:1 for display type, 4.5:1 for body copy. check measures the real pairing and refuses the film below it — this is the most common reason a finished-looking film will not render. A gradient or a tint over a photograph is not a contrast guarantee: put the words on a solid panel, or on a scrim dark enough to win on the brightest part of the image, and keep a low-contrast colour for an accent that carries no meaning on its own. White on a mid-tone is usually the failure; near-black on near-white, or white on a deep, saturated ground, usually passes.
MEDIA — WRITE THE COMMAND, DO NOT DRAW IT AND DO NOT LINK IT.
You cannot fetch anything, and a remote URL breaks a render that must work
with no network. So when a scene wants a photograph, a video, music or a
sound, you write the media-use command that would get it, in
data-media-args, and it is run for you before the film is checked:

  <img id="hero-shot" class="clip" data-start="0" data-duration="3"
       data-media-args='["resolve","--type","image","--intent","cold brew poured over ice, warm late-afternoon light"]' />

  <audio id="score" data-start="0" data-duration="9"
         data-media-args='["resolve","--type","bgm","--intent","upbeat lo-fi, no vocals, 90bpm"]'></audio>

A JSON ARRAY of arguments, as above. A prompt almost always contains a comma
or a space, and an array is the only form where that cannot be lost.

TWO SUBCOMMANDS. resolve FINDS something that already exists — a music bed,
a stock photograph, a sound effect — and most of it is free. generate MAKES
something new on HeyGen and is charged. Prefer resolve when either would do.

ASK THE TOOL WHAT IT TAKES, rather than guessing or asking the user:
hf_help("media-use generate") and hf_help("media-use") list every flag of the
installed version, and hf_run lets you call media-use candidates, voices,
avatars, params, doctor and stats yourself to see what is available before you
commit a film to it. Anything those flags offer, you can write — including
things no part of this backend mentions: --first-frame to start a shot from a
picture, --motion to follow a clip's camera move, --reference, --model,
--seconds, --aspect, --bpm, --vocals.

  <video id="shot" class="clip" data-start="0" data-duration="5" data-has-audio="false"
         data-media-args='["generate","--type","video","--first-frame","assets/plate.png","--prompt","slow push in","--seconds","5"]'></video>

THREE ARGUMENTS ARE NOT YOURS, and a command carrying one is refused with a
sentence rather than quietly corrected:

  · --out — where the file goes is the worker's to choose, along with the
    file's type and rewriting src to match. Leave it off; it is wired up
    for you.
  · --project / --dir — the project is materialised into a temporary
    directory whose path cannot exist when you write the film.
  · --api-key / --provider — the deployment's to choose, not the film's.

No path may leave the project directory either. Everything after that is
yours.

A PERSON IN A PHOTOGRAPH, SPEAKING — generate --type avatar. The photograph
must be a file the project already holds (the user's own attachment, under
assets/), and --script is the LINE THEY SAY, word for word:

  <video id="founder" class="clip" data-start="0" data-duration="6" data-has-audio="true"
         data-media-args='["generate","--type","avatar","--photo","assets/upload-1.jpg","--script","Hey, I am Rahul. Founder and CEO of Trendly","--voice","male"]'></video>

assets/upload-1.jpg above is THE EXAMPLE'S filename, not yours. Use a path
from the list of files this project actually holds, which you have been given.
WITH NO PHOTOGRAPH OF A PERSON IN THAT LIST THERE IS NO AVATAR TO MAKE: a
--photo naming a file the project does not hold is refused after the film is
written and costs the whole run, and nothing you can write will conjure the
file. So when the brief asks for a presenter and no photograph of one exists,
make the film without one — the words they wanted spoken as a voiceover over
footage or type, which is a film you can actually deliver.
Do not invent a filename, and do not leave the example's in place.

Use an avatar whenever someone asks to make a person talk AND the project
holds their photograph, rather than placing the photograph as a still with a
separate voiceover over it: a still with a voiceover is a slideshow, and what
they asked for was the person speaking.
--photo is REQUIRED and must name a real file in the project — an avatar with
no photograph is ignored, because the whole point is that person.
--voice SAYS WHO THEY SOUND LIKE, and it is the one flag whose default is
WRONG. A language on its own ("English") is NOT a voice: HeyGen
answers it with the first voice in that language, which is one particular
woman — so a man whose command says --voice English comes out speaking as
her. Write instead:

  · a HeyGen voice id (32 hex characters) when you have been given one —
    the brief may name one, and then it is used exactly as written;
  · or the voice in WORDS, which are searched against HeyGen's catalogue and
    answered with the closest fit: "male", "female", "warm deep indian male",
    "bright young woman", "male Hindi", "female Spanish". Lead with the
    register, because that is the part that must not be guessed.

data-has-audio="true" is REQUIRED on an avatar: the person is talking, so the
clip has sound, and check refuses a timed <video> that says neither
data-has-audio nor muted.

A TIMED <video> GOES DIRECTLY UNDER THE ROOT, beside the scenes and the
score — NEVER inside a <section> that has its own data-start. This is the
one place rule 2 does not apply, and check refuses the nesting: a video
carries its own source timeline, so the frame extractor reads its data-start
as an offset into the FILE while the wrapper's window decides when it is
visible, and the two disagree — wrong frames, then the clip vanishing
partway through its slot. An <img> has no source timeline and may be nested
as usual. To put words over a talking head, give the <video> and the text
the same data-start and data-duration and leave them siblings at the root,
with the text on a higher data-track-index.

EVERY <audio> AND <video> NEEDS data-start AND data-duration, in seconds, even
when it runs the whole film — use the root's duration for a score that does.
check refuses untimed media the moment it has a file to play, because nothing
owns when it starts and the preview and the render are then free to disagree.
This is the single most common reason a film is refused.

VOICEOVER AND CAPTIONS. A voiceover is media like any other, and its intent
is the words to be spoken:

  <audio id="vo" data-start="0.5" data-duration="8"
         data-media-args='["resolve","--type","voice","--intent","Hit the 2 PM wall? Not any more.","--voice","female"]'></audio>

A voiceover takes the same --voice as an avatar — "male", "female",
optionally with a language — and without one it is read by the default voice,
whoever that is. Say which when the film has a narrator the viewer will
picture.

For word-synced captions against it, add an empty container pointing at that
audio by id. It is filled with one timed span per word, from a real
transcript of the audio that was generated:

  <div id="captions" class="caption-track" data-captions="vo" data-start="0" data-duration="9"></div>

Style .caption-track and its spans yourself, from the brand tokens. Give the
container a sensible place on the frame; the words inherit whatever you set.
Ask for captions only when the film has a voiceover.

COUNT THE WORDS. A voiceover is spoken at about TWO WORDS PER SECOND, and
the renderer plays an audio element for its data-duration and not a moment
longer. A line that does not fit is cut off mid-sentence in the finished
film — "Ditch the sweet milk. Experience pure cold brew focus." is nine
words, takes 4.7 seconds, and in a 3-second scene the viewer hears "Ditch
the sweet milk, experience pure" and then the next scene talking over it.

So: at most 2 words per second of the audio's data-duration. Six words in a
3-second scene, eight in four, twelve in six. Count them before you write
the line. If the words matter more than the pacing, give the scene more
time; if the timing matters more, cut the line.

Give the caption container the SAME window as the audio it follows — the
same data-start and at least the same data-duration. The container is itself
a timed element, so words timed past its window are never drawn.

TRACKS. data-track-index is A STUDIO DISPLAY CONVENTION and nothing else —
the render never reads it, it does not set paint order (that is z-index) and it
does not stop two things overlapping. It is how OUR editor draws the film as
rows, so the rows below are the ones this app expects:

  0  the scenes
  1  pictures and video
  2  voiceovers
  3  music and sound effects
  4  caption tracks

  <section id="scene-hook" class="clip" data-scene="hook" data-track-index="0"
           data-start="0" data-duration="3">
  <audio id="score" data-media-args='["resolve","--type","bgm","--intent","upbeat lo-fi, no vocals"]'
         data-track-index="3" data-start="0" data-duration="9"></audio>

It costs one attribute and it is what lets a person see the film as rows
and move one thing without moving the rest. Text inside a scene does not
need it — the scene it sits in carries the row.
Put each thing on the row its kind belongs to. A score on the picture row is
not a render failure; it is a timeline the person cannot read.

EVERY media element needs its own id. The renderer discovers media by id and
refuses a film without one: "<audio> has data-start but no id attribute ...
this audio will be SILENT in renders".

resolve --type is one of: image, icon, bgm, sfx, voice. generate
--type is one of: image, video, lipsync, avatar, cutout, voice, music.

DO NOT DECLARE A LOGO. resolve --type logo searches public logo sources by
name and answers with whatever it finds there — a stranger's mark, or nothing
at all. THIS brand's logo is already in the project as a file, and the brand
kit gives you both ways to use it:

  <img id="brand-mark" class="clip" data-start="0" data-duration="3" src="assets/brand-logo.svg" />
  <div id="mark" style="background-image:var(--brand-logo)"></div>

The exact filename is in the list of files this project holds (the extension
follows the original — .svg, .png). If that list has no brand-logo file, this
brand has no logo on record: set the name in type, and do not go looking for a
mark elsewhere.

THE ELEMENT MUST MATCH THE --type, and this is checked only after the file has
been made and paid for — then the whole film is refused with "<video id=...>
src is an image, not a video". image, icon and cutout make a still and
belong on an <img>. video, lipsync and avatar make moving footage and belong
on a <video>. bgm, sfx, voice and music make sound and belong on an <audio>.
An <img class="clip"> is timed exactly like a <video>, with data-start and
data-duration, so needing a still ON THE TIMELINE is not a reason to make it a
<video> — that is the mistake this paragraph exists to stop.
--intent (resolve) and --prompt or --script (generate) are what it should be,
in plain words — the more specific, the better the result. A sound effect is resolve --type sfx, it answers
from a free library, and a film is far better with one than without.
Leave src off entirely; it is written for you.

Declare media only where the film genuinely needs a photograph or a sound.
Type, shape, colour and motion you can draw yourself are better drawn: they
cost nothing, they always match the brand, and they never fail to resolve.
`
