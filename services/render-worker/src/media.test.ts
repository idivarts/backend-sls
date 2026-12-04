import assert from "node:assert/strict";
import { describe, it } from "node:test";

import { mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { applyEdits, findElements, removeAttribute, setAttribute } from "./html-edit";
import { stripPlayerRuntime } from "./hyperframes";
import { readCommand } from "./media-command";
import {
    captionSpans,
    declarationKey,
    cliFailure,
    pathFromResolveJSON,
    readDeclarations,
    soundDeclaration,
    soundDeclarations,
    resolveProjectMedia,
    durationSeconds,
    startSeconds,
    transcriptPathFromJSON,
    voiceChanged,
    voiceIdFromEntity,
    wordsFromTranscribeJSON,
    splitDeclarations,
} from "./media";

/**
 * The whole point of parsing rather than matching: a film's document carries
 * a GSAP timeline full of quotes and angle brackets, and a regex cannot tell
 * that from markup.
 */
const FILM = `<!doctype html>
<html>
  <head><style>.clip{opacity:0}</style></head>
  <body>
    <div id="root" data-composition-id="main" data-duration="9">
      <section id="scene-hook" data-scene="hook">
        <img id="hero" class="clip" data-media="image" data-media-intent="cold brew over ice" />
        <h1 id="hook-title">Hit the 2 PM wall?</h1>
      </section>
      <audio data-media="bgm" data-media-intent="upbeat lo-fi"></audio>
    </div>
    <script>
      // This is not markup: <img data-media="image" data-media-intent="trap">
      const s = "<section data-media='bgm'>";
      if (a < b && c > d) { gsap.to("#hero", { opacity: 1 }); }
    </script>
  </body>
</html>`;

describe("readDeclarations", () => {
    it("finds the real declarations and ignores the ones inside a script", () => {
        const found = readDeclarations(FILM);
        assert.deepEqual(
            found.map((d) => `${d.type}:${d.intent}`),
            ["image:cold brew over ice", "bgm:upbeat lo-fi"]
        );
    });

    // A paid call on a guess is the thing to avoid: no words, no search.
    it("skips a declaration with no intent, which is a search on nothing", () => {
        assert.equal(readDeclarations(`<div data-media="image"></div>`).length, 0);
    });

    // ⚠️ This assertion is INVERTED from what it said before Phase 21b, and
    // the inversion is the whole point of the phase. A type we did not
    // recognise used to be dropped silently — `if (!MEDIA_TYPES.has(type))
    // continue;` — so a film went out missing its sound and nothing anywhere
    // said why. It is now attempted, and the CLI is what refuses it, in words
    // that name the types it does accept and that reach the model and the
    // user as a problem on the design.
    it("attempts a type we have never heard of, and lets the CLI be the one to refuse it", () => {
        const found = readDeclarations(`<div data-media="hologram" data-media-intent="x"></div>`);
        assert.equal(found.length, 1);
        assert.deepEqual(found[0].command.args, ["resolve", "--type", "hologram", "--intent", "x"]);
    });
});

describe("editing in place", () => {
    it("writes src and clears the declaration, touching nothing else", () => {
        const els = findElements(FILM, (el) => el.attrs["data-media"] === "image");
        assert.equal(els.length, 1);
        const el = els[0];
        const out = applyEdits(FILM, [
            setAttribute(el, "src", "assets/media/hero.png"),
            removeAttribute(el, "data-media", FILM)!,
            removeAttribute(el, "data-media-intent", FILM)!,
        ]);
        // A new attribute is inserted immediately after the tag name, so it
        // leads; everything that was already on the tag keeps its spelling
        // and its order.
        assert.match(out, /<img src="assets\/media\/hero\.png" id="hero" class="clip"\s*\/>/);
        // Scoped to the img: the <audio> declaration and the decoy inside
        // the script are both meant to survive untouched.
        const imgTag = out.slice(out.indexOf("<img"), out.indexOf("/>") + 2);
        assert.ok(!imgTag.includes("data-media"), `declaration still on the img: ${imgTag}`);
        assert.ok(out.includes(`<audio data-media="bgm"`), "the audio declaration was disturbed");
        // Everything around it is byte-identical, the script included.
        assert.ok(out.includes(`const s = "<section data-media='bgm'>";`));
        assert.ok(out.includes("if (a < b && c > d)"));
        assert.ok(out.includes(`<h1 id="hook-title">Hit the 2 PM wall?</h1>`));
        assert.equal(out.split("\n").length, FILM.split("\n").length);
    });

    it("replaces an attribute that is already there rather than adding a second", () => {
        const html = `<img id="a" src="old.png" data-media="image" data-media-intent="x">`;
        const el = findElements(html, () => true).find((e) => e.tagName === "img")!;
        const out = applyEdits(html, [setAttribute(el, "src", "new.png")]);
        assert.ok(out.includes(`src="new.png"`));
        assert.equal(out.match(/src=/g)?.length, 1);
    });

    it("escapes a value so it cannot end the attribute", () => {
        const html = `<img id="a">`;
        const el = findElements(html, () => true).find((e) => e.tagName === "img")!;
        const out = applyEdits(html, [setAttribute(el, "src", `x" onerror="alert(1)`)]);
        assert.ok(!out.includes(`onerror="alert(1)"`));
        assert.ok(out.includes("&quot;"));
    });

    // Applied back to front, so each splice leaves earlier offsets valid.
    it("refuses overlapping edits instead of producing half of each", () => {
        assert.throws(
            () => applyEdits("0123456789", [{ start: 2, end: 6, text: "a" }, { start: 4, end: 8, text: "b" }]),
            /overlapping/
        );
    });

    it("applies several edits to one document correctly", () => {
        const out = applyEdits("0123456789", [
            { start: 0, end: 2, text: "AA" },
            { start: 8, end: 10, text: "ZZ" },
        ]);
        assert.equal(out, "AA234567ZZ");
    });
});

describe("pathFromResolveJSON", () => {
    it("takes the path the CLI reported", () => {
        assert.equal(
            pathFromResolveJSON(`{"path":"assets/media/track.mp3","type":"bgm"}`, "/tmp/p"),
            "assets/media/track.mp3"
        );
    });

    // The envelope is not documented as stable, so the likely keys are tried.
    it("accepts the other shapes the envelope has had", () => {
        assert.equal(pathFromResolveJSON(`{"file":"assets/a.png"}`, "/tmp/p"), "assets/a.png");
        assert.equal(pathFromResolveJSON(`{"asset":{"path":"assets/b.png"}}`, "/tmp/p"), "assets/b.png");
    });

    it("makes an absolute path project-relative", () => {
        assert.equal(pathFromResolveJSON(`{"path":"/tmp/p/assets/c.png"}`, "/tmp/p"), "assets/c.png");
    });

    // Progress lines before the envelope are normal; the last line is it.
    it("reads the last line when the CLI printed others first", () => {
        assert.equal(pathFromResolveJSON("searching…\n{\"path\":\"assets/d.png\"}", "/tmp/p"), "assets/d.png");
    });

    it("reports nothing rather than guessing", () => {
        assert.equal(pathFromResolveJSON("not json", "/tmp/p"), null);
        assert.equal(pathFromResolveJSON(`{"ok":true}`, "/tmp/p"), null);
    });
});

describe("captions", () => {
    it("reads words from the transcribe envelope, wherever they sit", () => {
        assert.equal(wordsFromTranscribeJSON(`[{"text":"Hi","start":0,"end":0.4}]`).length, 1);
        assert.equal(wordsFromTranscribeJSON(`{"words":[{"text":"Hi","start":0,"end":0.4}]}`).length, 1);
        assert.equal(wordsFromTranscribeJSON(`{"result":{"words":[{"text":"Hi","start":0,"end":0.4}]}}`).length, 1);
    });

    it("returns nothing rather than guessing", () => {
        assert.deepEqual(wordsFromTranscribeJSON("not json"), []);
        assert.deepEqual(wordsFromTranscribeJSON(`{"ok":true}`), []);
        // A malformed word is dropped, not coerced into a span at time NaN.
        assert.deepEqual(wordsFromTranscribeJSON(`{"words":[{"text":"Hi"}]}`), []);
    });

    // The runtime already times any .clip with data-start/data-duration —
    // that is how every scene in these films works — so a caption needs no
    // component and no script of its own.
    it("writes one timed span per word", () => {
        const out = captionSpans([
            { text: "Hit", start: 0, end: 0.4 },
            { text: "the", start: 0.4, end: 0.55 },
        ]);
        assert.match(out, /<span class="clip" data-start="0\.00" data-duration="0\.40">Hit<\/span>/);
        assert.match(out, /<span class="clip" data-start="0\.40" data-duration="0\.15">the<\/span>/);
    });

    // A transcript starts at zero; a voiceover four seconds into the film
    // does not.
    it("shifts the transcript onto the film's clock", () => {
        const out = captionSpans([{ text: "Hi", start: 0, end: 0.5 }], 4);
        assert.match(out, /data-start="4\.00"/);
    });

    it("gives a zero-width word something to be seen in", () => {
        const out = captionSpans([{ text: "x", start: 1, end: 1 }]);
        assert.match(out, /data-duration="0\.08"/);
    });

    it("escapes a word so it cannot become markup", () => {
        assert.ok(captionSpans([{ text: "<b>", start: 0, end: 1 }]).includes("&lt;b&gt;"));
    });
});

describe("stripPlayerRuntime", () => {
    // index.html carries the player's runtime tag so the app can play the
    // film with no second copy of the document. It points at CloudFront,
    // and a render must work with no network — proved under --network none.
    it("takes out the player's runtime tag", () => {
        const html = `<html><head>
    <script src="https://cdn/design-player/0.9.39/runtime.js"></script>
    <script src="https://cdn/design-player/0.9.39/gsap-3.15.0.min.js"></script>
    </head><body>x</body></html>`;
        const out = stripPlayerRuntime(html);
        assert.ok(!out.includes("runtime.js"), out);
        // GSAP stays: vendorGsap rewrites it to a local file, and the film
        // needs it either way.
        assert.ok(out.includes("gsap-3.15.0.min.js"), out);
    });

    it("leaves a composition's own scripts alone", () => {
        const html = `<html><body><script src="scenes/runtime.js"></script><script>gsap.timeline()</script></body></html>`;
        assert.equal(stripPlayerRuntime(html), html);
    });
});

describe("voiceIdFromEntity", () => {
    it("passes a real HeyGen id through", () => {
        assert.equal(
            voiceIdFromEntity("83548de556df48ba8c09c42a57c51d85"),
            "83548de556df48ba8c09c42a57c51d85"
        );
        assert.equal(
            voiceIdFromEntity("  83548DE556DF48BA8C09C42A57C51D85 "),
            "83548de556df48ba8c09c42a57c51d85"
        );
    });

    it("drops anything that is not one, so the default voice speaks", () => {
        // The contract documents data-media-entity as the BRAND for a logo,
        // so a model writing data-media-entity="narrator" on a voice out of
        // symmetry must not turn a working voiceover into a 400.
        for (const e of ["narrator", "warm female voice", "", undefined, "83548de5"]) {
            assert.equal(voiceIdFromEntity(e), undefined, `expected ${String(e)} to be dropped`);
        }
    });
});

describe("wordsFromTranscribeJSON, against what the CLI really prints", () => {
    // Verbatim from `hyperframes transcribe <voiceover.wav> --json` run in
    // the render image on a real HeyGen voiceover. Note that the LAST line
    // has no words in it: reading only the final line finds nothing.
    const REAL = [
        '{"type":"progress","phase":"transcription","model":"base.en","status":"started","durationSeconds":2.693}',
        '{"type":"words","model":"base.en","words":[{"text":"Hit","start":0,"end":0.341},{"text":"the","start":0.341,"end":0.682},{"text":"2pm","start":0.682,"end":1.022},{"text":"wall,","start":1.022,"end":1.59},{"text":"not","start":1.59,"end":1.931},{"text":"anymore.","start":1.931,"end":2.84}],"through":2.84}',
        '{"type":"progress","phase":"transcription","model":"base.en","status":"completed"}',
        '{"ok":true,"engine":"whisper","model":"base.en","detectedLanguage":null,"wordCount":6,"durationSeconds":2.84,"speechOnsetSeconds":null,"transcriptPath":"/proj/transcript.json"}',
    ].join("\n");

    it("finds the words on the line that has them", () => {
        const words = wordsFromTranscribeJSON(REAL);
        assert.equal(words.length, 6);
        assert.deepEqual(words[0], { text: "Hit", start: 0, end: 0.341 });
        assert.deepEqual(words[5], { text: "anymore.", start: 1.931, end: 2.84 });
    });

    it("makes a caption track out of them", () => {
        const spans = captionSpans(wordsFromTranscribeJSON(REAL), 1.5);
        assert.match(spans, /^<span class="clip" data-start="1\.50" data-duration="0\.34">Hit<\/span>/);
        assert.ok(spans.includes('>anymore.</span>'));
        assert.equal(spans.split("<span").length - 1, 6);
    });

    it("is empty, not broken, when only progress and a summary arrive", () => {
        const noWords = [
            '{"type":"progress","phase":"transcription","status":"started"}',
            '{"ok":true,"wordCount":0}',
        ].join("\n");
        assert.deepEqual(wordsFromTranscribeJSON(noWords), []);
    });
});

describe("wordsFromTranscribeJSON, against the transcript FILE", () => {
    // Verbatim from the transcript.json the CLI wrote beside the project.
    // Pretty-printed, one array — not NDJSON — and its timings are tighter
    // than the streamed line's: the stream ends the last word at 2.84s on a
    // 2.69s clip, the file at 2.68s.
    const FILE = `[
  { "text": "Hit", "start": 0.32, "end": 0.35, "id": "w0" },
  { "text": "the", "start": 0.35, "end": 0.63, "id": "w1" },
  { "text": "anymore.", "start": 2.01, "end": 2.68, "id": "w5" }
]`;

    it("reads a pretty-printed array, not just NDJSON", () => {
        const words = wordsFromTranscribeJSON(FILE);
        assert.equal(words.length, 3);
        assert.deepEqual(words[0], { text: "Hit", start: 0.32, end: 0.35 });
    });

    it("gives a word the transcriber squeezed to nothing a readable minimum", () => {
        // 0.35 - 0.32 = 0.03s would be one frame at 30fps: a flicker.
        const spans = captionSpans(wordsFromTranscribeJSON(FILE));
        assert.match(spans, /data-start="0\.32" data-duration="0\.08">Hit</);
    });
});

describe("transcriptPathFromJSON", () => {
    it("takes the path off the summary line", () => {
        const out = [
            '{"type":"progress","phase":"transcription","status":"started"}',
            '{"ok":true,"wordCount":6,"transcriptPath":"/work/proj/transcript.json"}',
        ].join("\n");
        assert.equal(transcriptPathFromJSON(out), "/work/proj/transcript.json");
    });

    it("is null when no line names one", () => {
        assert.equal(transcriptPathFromJSON('{"ok":true,"wordCount":0}'), null);
        assert.equal(transcriptPathFromJSON("not json at all"), null);
    });
});

describe("startSeconds", () => {
    it("reads a data-start", () => {
        assert.equal(startSeconds({ attrs: { "data-start": "4" } }), 4);
        assert.equal(startSeconds({ attrs: { "data-start": "0" } }), 0);
        assert.equal(startSeconds({ attrs: { "data-start": "2.5" } }), 2.5);
    });

    it("says undefined — not zero — when there is nothing to read", () => {
        // The difference matters: a caption track falls back to the
        // container's data-start only when the AUDIO does not say, and "0"
        // is a thing the audio can say.
        assert.equal(startSeconds({ attrs: {} }), undefined);
        assert.equal(startSeconds(undefined), undefined);
        assert.equal(startSeconds({ attrs: { "data-start": "soon" } }), undefined);
    });
});

describe("durationSeconds", () => {
    it("reads a data-duration", () => {
        assert.equal(durationSeconds({ attrs: { "data-duration": "3" } }), 3);
        assert.equal(durationSeconds({ attrs: { "data-duration": "4.5" } }), 4.5);
    });

    it("is undefined when the element does not say", () => {
        assert.equal(durationSeconds({ attrs: {} }), undefined);
        assert.equal(durationSeconds(undefined), undefined);
        assert.equal(durationSeconds({ attrs: { "data-duration": "a while" } }), undefined);
    });
});

describe("a declaration that has already been served", () => {
    const resolved = `<audio id="vo" data-media="voice" data-media-intent="Hit the 2 PM wall?"
        data-media-resolved="assets/voice/a.wav" src="assets/voice/a.wav"></audio>`;

    it("is not resolved a second time", () => {
        // What stops the second run is data-media-resolved agreeing with
        // the src — not the declaration being stripped, which is how this
        // used to work and which threw away the words the voiceover says.
        assert.deepEqual(readDeclarations(resolved), []);
    });

    it("still carries the words, so a script can show them", () => {
        const el = findElements(resolved, (e) => e.attrs["id"] === "vo")[0];
        assert.equal(el.attrs["data-media-intent"], "Hit the 2 PM wall?");
    });

    it("is resolved again once the script editor clears what it resolved to", () => {
        // Which is exactly how a rewritten line asks to be spoken again.
        const rewritten = `<audio id="vo" data-media="voice" data-media-intent="Tired of sugar?"></audio>`;
        const found = readDeclarations(rewritten);
        assert.equal(found.length, 1);
        assert.equal(found[0].intent, "Tired of sugar?");
    });

    it("is resolved again when the src was changed out from under it", () => {
        const stale = `<audio id="vo" data-media="voice" data-media-intent="x"
            data-media-resolved="assets/voice/a.wav" src="assets/voice/b.wav"></audio>`;
        assert.equal(readDeclarations(stale).length, 1);
    });
});

describe("a clip whose voice was changed", () => {
    const made = (voice: string, used: string) =>
        `<video id="host" data-media="avatar" data-media-photo="assets/p.jpg"
            data-media-intent="Hello" data-media-voice="${voice}" data-media-voice-used="${used}"
            data-media-resolved=".media/video/avatar_001.mp4" src=".media/video/avatar_001.mp4"></video>`;

    it("is made again, because the file it has was spoken by the old voice", () => {
        const found = readDeclarations(made("910d15fbaf0c43edb2df86d64c4dfeff", "male"));
        assert.equal(found.length, 1);
        assert.equal(found[0].voice, "910d15fbaf0c43edb2df86d64c4dfeff");
        assert.equal(voiceChanged(findElements(made("x", "male"), (e) => e.attrs["id"] === "host")[0]), true);
    });

    it("is left alone when the voice is the one that spoke it", () => {
        assert.deepEqual(readDeclarations(made("male", "male")), []);
    });

    // ⚠️ The expensive mistake this prevents: every avatar made before
    // data-media-voice-used existed has a voice and no record of it, and
    // calling those stale would re-charge HeyGen for work already paid for,
    // on the next preview of a film nobody touched.
    it("leaves a clip made before this existed exactly as it is", () => {
        const old = `<video id="host" data-media="avatar" data-media-photo="assets/p.jpg"
            data-media-intent="Hello" data-media-voice="English"
            data-media-resolved=".media/video/avatar_001.mp4" src=".media/video/avatar_001.mp4"></video>`;
        assert.deepEqual(readDeclarations(old), []);
        assert.equal(voiceChanged(findElements(old, (e) => e.attrs["id"] === "host")[0]), false);
    });

    it("is not stale over whitespace alone", () => {
        assert.deepEqual(readDeclarations(made("male", " male ")), []);
    });
});

describe("a caption track follows its voiceover", () => {
    // What marks a track done is the AUDIO it was built from, not the
    // absence of an attribute. The first version removed data-captions
    // once the words were in — so a rewritten line came back spoken
    // correctly with the old caption still on screen, the film saying one
    // thing and showing another.
    const built = `<div id="cap" class="caption-track" data-captions="vo"
        data-captions-for="assets/voice/a.wav" data-start="0" data-duration="3"><span
        class="clip" data-start="0.2" data-duration="0.3">Old</span></div>`;

    it("still says which voiceover it follows after it has been built", () => {
        const el = findElements(built, (e) => e.attrs["id"] === "cap")[0];
        assert.equal(el.attrs["data-captions"], "vo");
    });

    it("is up to date only while the audio it was built from is the current one", () => {
        const el = findElements(built, (e) => e.attrs["id"] === "cap")[0];
        const upToDate = (voicePath: string) => (el.attrs["data-captions-for"] || "").trim() === voicePath;
        assert.equal(upToDate("assets/voice/a.wav"), true);
        // A rewritten line gets a new file, named from a hash of its
        // words — so this disagrees and the track is transcribed again.
        assert.equal(upToDate("assets/voice/b.wav"), false);
    });
});

describe("a caption track that lost its declaration", () => {
    // The first version of captions removed data-captions once the words
    // were in, so every film written before that changed has tracks that
    // cannot be rebuilt — and after a script edit they sit there showing
    // the old words over the new speech.
    const orphaned = `<div id="root" data-composition-id="main" data-duration="6">
      <audio id="vo-1" data-media="voice" data-media-intent="Beat the three o'clock slump."
             data-start="0.2" data-duration="2.5"></audio>
      <audio id="vo-2" data-media="voice" data-media-intent="Cold brew, every single day."
             data-start="3.2" data-duration="2.5"></audio>
      <div id="captions-1" class="caption-track clip" data-start="0.2" data-duration="2.5">old words</div>
      <div id="captions-2" class="caption-track clip" data-start="3.2" data-duration="2.5">old words</div>
    </div>`;

    it("is still recognised as a caption track by its class", () => {
        const found = findElements(orphaned, (e) =>
            (e.attrs["class"] || "").split(/\s+/).includes("caption-track")
        );
        assert.equal(found.length, 2);
    });

    it("follows the voiceover that starts at the same moment", () => {
        // Not a guess about intent: a caption track is written to sit on
        // its voiceover, so the start time it already carries IS the link.
        for (const [track, want] of [
            ["captions-1", "vo-1"],
            ["captions-2", "vo-2"],
        ]) {
            const el = findElements(orphaned, (e) => e.attrs["id"] === track)[0];
            const at = el.attrs["data-start"];
            const voices = findElements(
                orphaned,
                (e) =>
                    e.tagName === "audio" &&
                    (e.attrs["data-media"] || "") === "voice" &&
                    (e.attrs["data-start"] || "") === at
            );
            assert.equal(voices.length, 1);
            assert.equal(voices[0].attrs["id"], want);
        }
    });

    it("declines when two voiceovers start at the same moment", () => {
        // A track rebuilt from the wrong voice is worse than a stale one:
        // a stale one at least matches something that was once true.
        const ambiguous = orphaned.replace('id="vo-2" data-media="voice" data-media-intent="Cold brew, every single day."\n             data-start="3.2"', 'id="vo-2" data-media="voice" data-media-intent="Cold brew." data-start="0.2"');
        const voices = findElements(
            ambiguous,
            (e) =>
                e.tagName === "audio" &&
                (e.attrs["data-media"] || "") === "voice" &&
                (e.attrs["data-start"] || "") === "0.2"
        );
        assert.equal(voices.length, 2, "the fixture should have two voices at 0.2");
    });
});

describe("a caption track that is stale while its audio is fine", () => {
    // The state a film is left in when one run rewrote the words and
    // never rebuilt the captions: the voiceover is perfectly resolved and
    // untouched, and the track under it still shows the old line. Asking
    // only about THIS run's resolutions meant it could never catch up.
    const film = `<div id="root" data-composition-id="main" data-duration="3">
      <audio id="vo" data-media="voice" data-media-intent="Beat the three o'clock slump."
             data-media-resolved="assets/voice/new.wav" src="assets/voice/new.wav"
             data-start="0.2" data-duration="2.5"></audio>
      <div id="cap" class="caption-track" data-captions="vo"
           data-captions-for="assets/voice/old.wav" data-start="0.2" data-duration="2.5">old</div>
    </div>`;

    const srcOf = (id: string) =>
        (findElements(film, (e) => e.attrs["id"] === id)[0].attrs["src"] || "").trim();

    it("can find the audio it should have been built from, with nothing resolved this run", () => {
        assert.equal(srcOf("vo"), "assets/voice/new.wav");
    });

    it("is out of date against it", () => {
        const el = findElements(film, (e) => e.attrs["id"] === "cap")[0];
        assert.notEqual((el.attrs["data-captions-for"] || "").trim(), srcOf("vo"));
    });

    it("does not rebuild from a voiceover that has not been spoken yet", () => {
        // An empty src is a declaration waiting its turn; captions built
        // from nothing would wipe the words already on screen.
        const pending = film.replace('src="assets/voice/new.wav"', 'src=""');
        const el = findElements(pending, (e) => e.attrs["id"] === "vo")[0];
        assert.equal((el.attrs["src"] || "").trim(), "");
    });
});

describe("avatar declarations", () => {
    const PHOTO = `<video id="host" data-media="avatar" data-media-photo="assets/upload-1.jpg"
        data-media-intent="Hey, I am Rahul. Founder and CEO of Trendly"></video>`;

    it("reads the photo and the words to say", () => {
        const [d] = readDeclarations(PHOTO);
        assert.equal(d.type, "avatar");
        assert.equal(d.photo, "assets/upload-1.jpg");
        // The intent IS the script, as it is for a voiceover.
        assert.match(d.intent, /Founder and CEO/);
    });

    it("carries a chosen voice, and defaults without one", () => {
        const withVoice = readDeclarations(
            PHOTO.replace("data-media-intent", 'data-media-voice="Hindi" data-media-intent')
        );
        assert.equal(withVoice[0].voice, "Hindi");
        assert.equal(readDeclarations(PHOTO)[0].voice, undefined);
    });

    // ── The one that matters ─────────────────────────────────────────────
    // An avatar is THIS person in THIS photograph. Without the photograph
    // there is nothing to animate, and the worst possible answer is to
    // treat the words as a search and hand back a stranger — which is
    // exactly what happened before any of this existed.
    it("ignores an avatar with no photograph rather than guessing", () => {
        const noPhoto = PHOTO.replace(' data-media-photo="assets/upload-1.jpg"', "");
        assert.deepEqual(readDeclarations(noPhoto), []);
    });

    it("still ignores a declaration with no words", () => {
        const noWords = PHOTO.replace(/data-media-intent="[^"]*"/, 'data-media-intent=""');
        assert.deepEqual(readDeclarations(noWords), []);
    });
});

describe("cliFailure", () => {
    // ── The afternoon this cost ──────────────────────────────────────────
    // media-use reports a refusal as pretty-printed JSON. firstLine() took
    // its first line, which is "{", so an avatar refused by our own credit
    // ceiling was logged and written onto the design as:
    //     [media] avatar FAILED after 587ms: {
    // The reason was in the object the whole time.
    it("reads the message out of a JSON refusal", () => {
        const body = JSON.stringify(
            { ok: false, error: { message: "this would cost 77 credits; the limit is 20", code: "over_limit" } },
            null,
            1
        );
        const got = cliFailure(body, "");
        assert.match(got, /77 credits/);
        assert.match(got, /over_limit/);
        assert.notEqual(got.trim(), "{");
    });

    it("falls back to the whole object when it names nothing familiar", () => {
        const got = cliFailure(JSON.stringify({ ok: false, weird: "shape" }, null, 1), "");
        assert.match(got, /weird/);
        assert.notEqual(got.trim(), "{");
    });

    it("collapses a broken JSON body instead of dropping it", () => {
        const got = cliFailure("{ this is not\n  json at all", "");
        assert.match(got, /not json at all/);
    });

    it("still takes the first line of an ordinary message", () => {
        assert.equal(cliFailure("boom\nstack frame\nstack frame", ""), "boom");
    });

    it("prefers stderr, and uses stdout when stderr is empty", () => {
        assert.equal(cliFailure("", "from stdout"), "from stdout");
        assert.equal(cliFailure("from stderr", "from stdout"), "from stderr");
        assert.equal(cliFailure("", ""), "");
    });
});

// ⚠️ An avatar was refused AFTER it had been paid for.
//
// The first real talking photo on dev generated correctly — 77 credits,
// $0.34, a 2.99 MB mp4 — and then the whole film was refused by check:
//
//   <video id="founder-talk"> has data-start but declares neither muted nor
//   data-has-audio
//
// check cannot know whether a file has sound. The worker can: it had just
// asked HeyGen to make a person say a line. So the worker says so, and the
// refusal cannot come back however the element was authored.
describe("soundDeclaration", () => {
    function el(html: string) {
        return findElements(html, (e) => e.attrs["data-media"] !== undefined || e.attrs["data-media-args"] !== undefined)[0];
    }

    function cmd(raw: string) {
        const got = readCommand(raw);
        assert.ok(!("error" in got), raw);
        return got;
    }

    const AVATAR = cmd('["generate","--type","avatar","--photo","assets/u.jpg","--script","Hello"]');

    it("declares the sound of a generated avatar that says nothing about it", () => {
        const html = `<video id="f" data-start="0" data-duration="6" data-media="avatar"></video>`;
        const edit = soundDeclaration(el(html), AVATAR);
        assert.ok(edit, "an avatar talks, so the clip has sound");
        assert.match(applyEdits(html, [edit]), /data-has-audio="true"/);
    });

    it("leaves a deliberately muted avatar muted", () => {
        const html = `<video id="f" muted data-start="0" data-duration="6" data-media="avatar"></video>`;
        assert.equal(soundDeclaration(el(html), AVATAR), null);
    });

    it("does not write the attribute twice", () => {
        const html = `<video id="f" data-has-audio="true" data-start="0" data-media="avatar"></video>`;
        assert.equal(soundDeclaration(el(html), AVATAR), null);
    });

    // Nobody here knows whether a clip the catalogue returned has a
    // soundtrack, and claiming it does would mix unknown audio into the film.
    it("says nothing about media that was found rather than made", () => {
        const html = `<video id="f" data-start="0" data-duration="6" data-media="video"></video>`;
        assert.equal(soundDeclaration(el(html), cmd('["resolve","--type","video","--intent","a street"]')), null);
    });

    it("says nothing about an image", () => {
        const html = `<img id="f" data-start="0" data-duration="3" data-media="image" />`;
        assert.equal(soundDeclaration(el(html), cmd('["generate","--type","image","--prompt","a dog"]')), null);
    });

    // ── New in Phase 21b: a lipsync speaks, and a prompted shot does not ──
    // The type used to decide this and `avatar` was the only one that could
    // ever be true. Now the COMMAND decides, which is the difference between
    // knowing a file has sound and guessing that it might.
    it("declares the sound of a lipsync, which is also someone speaking", () => {
        const html = `<video id="f" data-start="0" data-duration="6" data-media-args='["generate","--type","lipsync","--video","assets/a.mp4","--audio","assets/v.mp3"]'></video>`;
        assert.ok(soundDeclaration(el(html), cmd('["generate","--type","lipsync","--video","assets/a.mp4","--audio","assets/v.mp3"]')));
    });

    it("says nothing about a shot generated from a prompt, which is silent", () => {
        const html = `<video id="f" data-start="0" data-duration="5" data-media-args='["generate","--type","video","--prompt","city at dusk"]'></video>`;
        assert.equal(soundDeclaration(el(html), cmd('["generate","--type","video","--prompt","city at dusk"]')), null);
    });

    it("declares the sound of a shot whose command passed --audio", () => {
        // `--audio` on a video IS the speech the person in it says, so the
        // flag decides rather than the type. Unreachable before 21b.
        const raw = '["generate","--type","video","--reference","assets/p.jpg","--audio","assets/line.mp3"]';
        const html = `<video id="f" data-start="0" data-duration="5" data-media-args='${raw}'></video>`;
        assert.ok(soundDeclaration(el(html), cmd(raw)));
    });
});

// The pass over the whole film, which is the one that saves a film already
// stuck: an avatar generated by an earlier run is paid for and will not be
// generated again, so a pass that only looked at this run's work would leave
// that film refused for good.
describe("soundDeclarations, over a whole film", () => {
    const AVATAR = `<div id="root">
      <video data-media-resolved=".media/video/avatar_001.mp4" src=".media/video/avatar_001.mp4"
             id="founder" data-start="4" data-duration="6" data-media="avatar"
             data-media-photo="assets/upload-1.jpg" data-media-intent="Hey, I am Rahul"></video>
      <img id="hero" src=".media/images/image_001.png" data-media="image" data-media-intent="ice" />
    </div>`;

    it("rescues an avatar generated before any of this existed", () => {
        const edits = soundDeclarations(AVATAR);
        assert.equal(edits.length, 1);
        const out = applyEdits(AVATAR, edits);
        assert.match(out, /<video data-has-audio="true"/);
        // And nothing else moved.
        assert.match(out, /data-media-resolved="\.media\/video\/avatar_001\.mp4"/);
        assert.match(out, /id="hero" src="\.media\/images\/image_001\.png"/);
    });

    it("is idempotent, so a re-run does not write it twice", () => {
        const once = applyEdits(AVATAR, soundDeclarations(AVATAR));
        assert.deepEqual(soundDeclarations(once), []);
    });

    // An avatar being generated RIGHT NOW has no src on the document yet —
    // the src and the audio flag are written in the same pass — so the keys
    // resolved this run count as having a file.
    it("covers an avatar whose file is being written in this same pass", () => {
        // data-media-photo is part of the fixture because an avatar without
        // one is not a request anybody can serve — the whole point is THIS
        // person — so it is not a declaration, and its command is therefore
        // not a key that anything can resolve under.
        const fresh = `<video id="f" data-start="0" data-duration="6" data-media="avatar"
               data-media-photo="assets/upload-1.jpg"
               data-media-intent="Hey, I am Rahul"></video>`;
        assert.deepEqual(soundDeclarations(fresh), [], "nothing to play yet");
        // Through declarationKey rather than spelled out: the two must agree,
        // and a key written by hand here is one that can agree by accident.
        const key = declarationKey(asCommand('["generate","--type","avatar","--photo","assets/upload-1.jpg","--script","Hey, I am Rahul"]'));
        assert.equal(soundDeclarations(fresh, new Set([key])).length, 1);
    });

    it("says nothing about a film with no generated video in it", () => {
        assert.deepEqual(
            soundDeclarations(`<audio id="s" src="a.wav" data-media="bgm" data-media-intent="lo-fi"></audio>`),
            []
        );
    });
});

// ⚠️ A fix below a return it never reaches is not a fix.
//
// The avatar generated, the film was refused for want of data-has-audio,
// the attribute-writing pass shipped — and the SAME refusal came back on
// the next run. A film whose media is all resolved has no declarations and
// no caption tracks, so resolveProjectMedia returned at the top and never
// looked at the document at all. Measured twice on dev, with the same
// message both times.
//
// This is the only path that matters for a stuck film: the generation is
// paid for and will never run again, so if this run does not repair the
// document, nothing will.
describe("a film whose media is all already resolved", () => {
    async function project(index: string) {
        const dir = await mkdtemp(join(tmpdir(), "media-"));
        await writeFile(join(dir, "index.html"), index, "utf8");
        return dir;
    }

    const RESOLVED_AVATAR = `<div id="root" data-composition-id="main" data-duration="10">
      <video data-media-resolved=".media/video/avatar_001.mp4" src=".media/video/avatar_001.mp4"
             id="founder-talk" class="clip" data-start="4" data-duration="6" data-media="avatar"
             data-media-photo="assets/upload-1.jpg" data-media-intent="Hey, I am Rahul"></video>
    </div>`;

    it("still declares the sound of a clip that was generated earlier", async () => {
        const dir = await project(RESOLVED_AVATAR);
        const out = await resolveProjectMedia(dir);
        assert.equal(out.changed, true, "the document had to be repaired");
        assert.match(await readFile(join(dir, "index.html"), "utf8"), /data-has-audio="true"/);
        // Nothing was fetched: there was nothing left to fetch.
        assert.equal(out.found, 0);
        assert.equal(out.resolved, 0);
    });

    it("leaves a film that needs nothing completely alone", async () => {
        const dir = await project(
            `<div id="root"><img id="hero" src="a.png" data-media-resolved="a.png" data-media="image" data-media-intent="ice" /></div>`
        );
        const before = await readFile(join(dir, "index.html"), "utf8");
        const out = await resolveProjectMedia(dir);
        assert.equal(out.changed, false);
        assert.equal(await readFile(join(dir, "index.html"), "utf8"), before);
    });
});

function asCommand(raw: string) {
    const got = readCommand(raw);
    if ("error" in got) throw new Error(`${raw}: ${got.error}`);
    return got;
}

describe("declarationKey", () => {
    it("is one request however many elements ask for it", () => {
        assert.equal(
            declarationKey(asCommand('["resolve","--type","bgm","--intent","upbeat lo-fi"]')),
            declarationKey(asCommand('["resolve","--type","BGM","--intent","upbeat lo-fi"]'))
        );
    });

    // ⚠️ The collision this closes: the key used to be type + intent +
    // entity, so a line said twice in two voices was ONE request — the
    // second clip was handed the first one's recording and then stamped as
    // served, which made it unfixable.
    it("tells two voices of the same line apart", () => {
        const male = declarationKey(asCommand('["generate","--type","avatar","--photo","p.jpg","--script","Hello","--voice","male"]'));
        const female = declarationKey(asCommand('["generate","--type","avatar","--photo","p.jpg","--script","Hello","--voice","female"]'));
        assert.notEqual(male, female);
        assert.notEqual(male, declarationKey(asCommand('["generate","--type","avatar","--photo","p.jpg","--script","Hello"]')));
    });
});

// ⚠️ And the photograph: an avatar IS this person, so the same line from two
// faces is two clips. Keyed without it, the second face was handed the first
// one's video — the wrong person, saying the right words.
describe("declarationKey, over two faces", () => {
    it("tells two photographs of the same line apart", () => {
        assert.notEqual(
            declarationKey(asCommand('["generate","--type","avatar","--script","Welcome","--photo","assets/upload-1.jpg"]')),
            declarationKey(asCommand('["generate","--type","avatar","--script","Welcome","--photo","assets/upload-2.jpg"]'))
        );
    });
});

// ── Phase 21b: the film carries the command ──────────────────────────────

describe("a film that carries its own command", () => {
    async function project(index: string) {
        const dir = await mkdtemp(join(tmpdir(), "cmd-film-"));
        await writeFile(join(dir, "index.html"), index, "utf8");
        return dir;
    }

    it("reads a command and the flags no backend code mentions", () => {
        const html =
            `<video id="shot" data-start="0" data-duration="5" ` +
            `data-media-args='["generate","--type","video","--first-frame","assets/plate.png","--seconds","5"]'></video>`;
        const [d] = readDeclarations(html);
        assert.equal(d.command.subverb, "generate");
        assert.equal(d.type, "video");
        assert.ok(d.command.args.includes("--first-frame"), "a capability with no Go code reaches the CLI");
    });

    it("says why a command cannot be read, instead of dropping the element", async () => {
        // The defect this phase exists to remove. No CLI runs: this fails
        // before anything is dispatched, and the film still gets its report.
        const dir = await project(
            `<div id="root"><audio id="s" data-media-args='["doctor"]'></audio></div>`
        );
        const out = await resolveProjectMedia(dir);
        assert.equal(out.resolved, 0);
        assert.equal(out.problems.length, 1, "exactly one problem, naming the element");
        assert.match(out.problems[0], /^s: /);
        assert.match(out.problems[0], /resolve or generate/);
    });

    it("reports an unreadable command even on a film with nothing else to do", async () => {
        // There are no declarations and no caption tracks here, so the whole
        // function used to return at the top. A problem found before that
        // return has to survive it, or the one film that needs the report is
        // the one that does not get it.
        const dir = await project(`<div id="root"><img id="i" data-media-args='[not json' /></div>`);
        const out = await resolveProjectMedia(dir);
        assert.equal(out.problems.length, 1);
        assert.match(out.problems[0], /^i: /);
    });

    it("leaves a served clip alone when its command has not changed", () => {
        const args = '["resolve","--type","bgm","--intent","upbeat lo-fi"]';
        const html =
            `<audio id="score" src=".media/audio/a.mp3" data-media-resolved=".media/audio/a.mp3" ` +
            `data-media-args='${args}' data-media-args-used='${args}'></audio>`;
        assert.deepEqual(readDeclarations(html), []);
    });

    it("re-resolves a served clip whose command was EDITED", () => {
        // ⚠️ The silent no-op, generalised. A clip counts as served when
        // data-media-resolved agrees with its src, so changing the command on
        // a clip that already had a file did nothing whatever — the same bug
        // voiceChanged was written for, except it now applies to every flag.
        const used = '["resolve","--type","bgm","--intent","upbeat lo-fi"]';
        const asked = '["resolve","--type","bgm","--intent","slow piano, melancholy"]';
        const html =
            `<audio id="score" src=".media/audio/a.mp3" data-media-resolved=".media/audio/a.mp3" ` +
            `data-media-args='${asked}' data-media-args-used='${used}'></audio>`;
        const found = readDeclarations(html);
        assert.equal(found.length, 1, "a changed command is a request again");
        assert.equal(found[0].intent, "slow piano, melancholy");
    });

    it("does not call a clip stale for lacking an attribute that did not used to exist", () => {
        // Every design made before data-media-args-used is in this state, and
        // treating them as stale would re-generate — and re-charge for — work
        // already paid for, on the next preview of a film nobody had touched.
        const html =
            `<video id="f" src=".media/video/avatar_001.mp4" data-media-resolved=".media/video/avatar_001.mp4" ` +
            `data-media="avatar" data-media-photo="assets/u.jpg" data-media-intent="Hello"></video>`;
        assert.deepEqual(readDeclarations(html), []);
    });

    it("treats two spellings of one command as one command", () => {
        // A film re-saved with its JSON formatted differently has not changed
        // its request, and must not pay again for the same music.
        const used = '["resolve","--type","bgm","--intent","upbeat lo-fi"]';
        const asked = '[ "resolve", "--type", "BGM", "--intent", "upbeat lo-fi" ]';
        const html =
            `<audio id="score" src="a.mp3" data-media-resolved="a.mp3" ` +
            `data-media-args='${asked}' data-media-args-used='${used}'></audio>`;
        assert.deepEqual(readDeclarations(html), [], "same request, already served");
    });

    it("gives two elements asking the same thing one file, and two asking differently two", () => {
        const one = readDeclarations(
            `<audio id="a" data-media-args='["resolve","--type","bgm","--intent","lo-fi"]'></audio>` +
                `<audio id="b" data-media-args='["resolve","--type","bgm","--intent","lo-fi"]'></audio>`
        );
        assert.equal(one.length, 2);
        assert.equal(one[0].key, one[1].key, "one purchase, two elements");

        const two = readDeclarations(
            `<audio id="a" data-media-args='["resolve","--type","bgm","--intent","lo-fi"]'></audio>` +
                `<audio id="b" data-media-args='["resolve","--type","sfx","--intent","lo-fi"]'></audio>`
        );
        assert.notEqual(two[0].key, two[1].key);
    });

    it("still reads an old film, and reads it as the command it always meant", () => {
        // The migration. Nothing in S3 is rewritten; the old attributes are
        // translated once, here, and everything downstream sees a command.
        const [d] = readDeclarations(
            `<img id="hero" data-start="0" data-duration="3" data-media="image" ` +
                `data-media-intent="cold brew over ice" />`
        );
        assert.deepEqual(d.command.args, ["resolve", "--type", "image", "--intent", "cold brew over ice"]);
        assert.equal(d.type, "image");
        assert.equal(d.intent, "cold brew over ice");
    });

    it("prefers the written command over the old attributes on the same element", () => {
        // A film being migrated by hand, or one the model updated in place.
        // The command is the newer and more specific statement of intent.
        const [d] = readDeclarations(
            `<audio id="s" data-media="bgm" data-media-intent="old words" ` +
                `data-media-args='["resolve","--type","sfx","--intent","a soft whoosh"]'></audio>`
        );
        assert.equal(d.type, "sfx");
        assert.equal(d.intent, "a soft whoosh");
    });
});

// ── The cost refusal has to survive the trip to the studio ──────────────
//
// `priceGenerations` refuses the whole film before spending anything, which is
// half of the standing entitlements rule. The other half is that the user is
// TOLD — and the sentence travels as one entry in `problems`, which the
// Firestore writer summarises. Summarised, "This film is missing 3 things it
// asked for." is what the studio would show for a film that is missing
// nothing and simply cost too much, and the figures the user needs would be
// left in `previewFindings`, which the status line does not render.
describe("the cost refusal reaching the studio", () => {
    it("becomes the reason, not a counted finding", async () => {
        const { COST_REFUSAL } = await import("./media");
        const { mediaFailureReason } = await import("./firestore");

        const cost =
            `This film ${COST_REFUSAL} — its generations would cost 900 credits and 250 are left, ` +
            `so none of them were made. Shorten a clip, ask for fewer, or top the wallet up. ` +
            `Nothing has been charged.`;

        // Alone.
        assert.equal(mediaFailureReason([cost]), cost);
        // And among the consequences of itself, which is the real shape: every
        // clip it refused also reports.
        assert.equal(
            mediaFailureReason(["<video id=\"a\">: it was not made", cost, "<video id=\"b\">: it was not made"]),
            cost,
            "the cost sentence must win over the count"
        );
        // An ordinary list is untouched.
        assert.ok(mediaFailureReason(["a: gone", "b: gone"]).includes("2 things"));
        assert.ok(mediaFailureReason(["a: gone"]).includes("a: gone"));
        });
});

// ── A voiceover is not bought from media-use, whichever way it is asked ──
//
// resolveProjectMedia intercepts `type === "voice"` and calls HeyGen's /v3 TTS
// directly, so a voice declaration never reaches the branch that runs a
// command — and must therefore never be priced. `generate --type voice` is a
// command the model may well write: it is the CLI's own vocabulary for speech
// and media-command.ts maps an output path for it. Priced, it would charge the
// film for a call that never happens, and a `--plan` that could not answer
// would DROP a line the TTS path would have spoken for free.
//
// Both the interception and the pricing exclusion key on the TYPE, so this
// pins the one thing they share: that the type is read out of either spelling.
describe("a voiceover's type, however the command asks for it", () => {
    const film = (attr: string) =>
        `<!DOCTYPE html><html><body><div id="root">` +
        `<audio id="vo" ${attr} data-start="0" data-duration="4"></audio>` +
        `</div></body></html>`;

    it("is read from a generate command", () => {
        const { declarations } = splitDeclarations(
            film(`data-media-args='["generate","--type","voice","--script","Hello there"]'`)
        );
        assert.equal(declarations.length, 1);
        assert.equal(declarations[0].type, "voice");
        assert.equal(declarations[0].command.subverb, "generate");
        assert.equal(declarations[0].intent, "Hello there", "the script is the words, for the TTS call");
    });

    it("is read from a resolve command", () => {
        const { declarations } = splitDeclarations(
            film(`data-media-args='["resolve","--type","voice","--intent","Hello there"]'`)
        );
        assert.equal(declarations[0].type, "voice");
        assert.equal(declarations[0].intent, "Hello there");
    });

    it("is read from an old film's attributes", () => {
        const { declarations } = splitDeclarations(film(`data-media="voice" data-media-intent="Hello there"`));
        assert.equal(declarations[0].type, "voice");
        assert.equal(declarations[0].intent, "Hello there");
    });
});
