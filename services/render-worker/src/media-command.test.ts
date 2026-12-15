import assert from "node:assert/strict";
import test, { describe, it } from "node:test";

import { flagValue, hasFlag, parseArgList, splitCommand } from "./cli-args";
import {
    cliError,
    finalArgs,
    lastJSON,
    saysNothing,
    legacyCommand,
    outFor,
    pathFromEnvelope,
    planArgs,
    priceFromPlan,
    readCommand,
    withFlag,
} from "./media-command";

// ── Reading what the model wrote ──────────────────────────────────────────
// The recommended form is a JSON array, because an HTML attribute holding a
// prompt has to survive both HTML parsing and argv splitting. The string form
// is accepted, and the splitter is the whole reason it can be.

test("a JSON array is read as the argument list it is", () => {
    const got = readCommand('["generate","--type","avatar","--photo","assets/upload-1.jpg","--script","Hi, I am Rahul"]');
    assert.ok(!("error" in got));
    assert.equal(got.subverb, "generate");
    assert.deepEqual(got.args.slice(0, 3), ["generate", "--type", "avatar"]);
    assert.equal(got.args[got.args.length - 1], "Hi, I am Rahul", "a comma in a prompt survives");
});

test("the string form keeps a quoted prompt in one piece", () => {
    // The failure this prevents: a naive split sends `--intent 'warm` and the
    // film gets the wrong music WITHOUT any error at all.
    const got = readCommand("resolve --type bgm --intent 'warm acoustic, builds at 4s'");
    assert.ok(!("error" in got));
    assert.deepEqual(got.args, ["resolve", "--type", "bgm", "--intent", "warm acoustic, builds at 4s"]);
});

test("the splitter keeps an empty quoted argument, which is not the same as no argument", () => {
    assert.deepEqual(splitCommand("resolve --intent ''"), ["resolve", "--intent", ""]);
    assert.deepEqual(splitCommand("  resolve   --type   bgm  "), ["resolve", "--type", "bgm"]);
    assert.deepEqual(splitCommand('a "b c" d'), ["a", "b c", "d"]);
    // Quotes inside a word, as a model writing an apostrophe would produce.
    assert.deepEqual(splitCommand(`--intent it's fine`), ["--intent", "its fine"]);
});

test("an unterminated quote returns what it has rather than throwing", () => {
    // The CLI says what is wrong with the result better than a parser can, and
    // its message reaches both the model and the user.
    assert.deepEqual(splitCommand("resolve --intent 'warm"), ["resolve", "--intent", "warm"]);
});

test("a number in the JSON array is an argument, not a type error", () => {
    const got = parseArgList('["generate","--seconds",5]');
    assert.ok(!("error" in got));
    assert.deepEqual(got.args, ["generate", "--seconds", "5"]);
});

test("an unreadable command is a sentence, never a silent skip", () => {
    // The defect this phase removes: the old translator dropped anything it
    // did not recognise and said nothing anywhere.
    for (const raw of ["", "[", '["generate",{"a":1}]', "[]"]) {
        const got = readCommand(raw);
        assert.ok("error" in got, `${JSON.stringify(raw)} must be refused`);
        assert.ok(got.error.length > 10, "and refused in words");
    }
});

// ── The boundary: whose money and whose filesystem ────────────────────────

test("only resolve and generate are allowed, and the refusal says where the rest live", () => {
    const got = readCommand('["doctor"]');
    assert.ok("error" in got);
    assert.match(got.error, /resolve or generate/);
    assert.match(got.error, /hf_run/, "a read belongs to the verb service, and the model is told so");
});

test("the flags the worker owns are refused with a reason, not overridden in silence", () => {
    for (const raw of [
        '["generate","--type","image","--out","assets/mine.png"]',
        '["generate","--type","image","--out=assets/mine.png"]',
        '["resolve","--type","bgm","--intent","x","--project","/tmp/elsewhere"]',
        '["resolve","--type","bgm","--intent","x","-p","/tmp/elsewhere"]',
    ]) {
        const got = readCommand(raw);
        assert.ok("error" in got, raw);
        assert.match(got.error, /worker's to choose/);
    }
    // And the sentence says what happens instead, so the model stops trying.
    const out = readCommand('["generate","--type","image","--out","a.png"]');
    assert.ok("error" in out);
    assert.match(out.error, /written and wired up for you/);
});

test("the credential and the provider stay the deployment's", () => {
    for (const raw of [
        '["resolve","--type","bgm","--intent","x","--api-key","sk-1"]',
        '["resolve","--type","bgm","--intent","x","--provider=someone-else"]',
    ]) {
        const got = readCommand(raw);
        assert.ok("error" in got, raw);
        assert.match(got.error, /deployment's to choose/);
    }
});

test("no path may leave the project, however it is spelled", () => {
    for (const raw of [
        '["generate","--type","image","--reference","../../etc/passwd"]',
        '["generate","--type","image","--reference=../secrets/key.pem"]',
        '["generate","--type","video","--first-frame","/etc/passwd"]',
    ]) {
        const got = readCommand(raw);
        assert.ok("error" in got, raw);
        assert.match(got.error, /may not (leave the project directory|be absolute)/);
    }
});

test("a generate with no --type is refused, because the worker names the file after it", () => {
    const got = readCommand('["generate","--prompt","a dog"]');
    assert.ok("error" in got);
    assert.match(got.error, /needs --type/);
    assert.match(got.error, /hf_help/, "and points at where the flags are documented");
});

test("a capability nobody wrote backend code for passes the screen untouched", () => {
    // Phase 21b proving its own point: --first-frame, --motion, --model and
    // --vocals have no Go code, no translator entry and no mention anywhere in
    // this repo, and they reach the CLI exactly as written.
    const got = readCommand(
        '["generate","--type","video","--first-frame","assets/plate.png","--motion","assets/ref.mp4","--seconds","10","--model","nano-banana-2.1","--vocals"]'
    );
    assert.ok(!("error" in got));
    assert.deepEqual(got.args.slice(-2), ["nano-banana-2.1", "--vocals"]);
});

// ── What the worker adds, and the asymmetry that only fails at runtime ────

test("resolve is given --project and generate is NOT, because the CLI differs", () => {
    // Measured against v0.9.39: `media-use generate --project <dir>` fails with
    // `{"ok":false,"error":{"code":"unknown_flag","message":"Unknown flag:
    // --project"}}`, because generate takes no such flag and runs in the cwd.
    // The obvious "supply it for both" is wrong and only shows up on a live
    // call, which is why it is pinned here.
    const resolve = readCommand('["resolve","--type","bgm","--intent","warm"]');
    assert.ok(!("error" in resolve));
    const resolveArgs = finalArgs(resolve, { projectDir: "/tmp/proj" });
    assert.deepEqual(resolveArgs.slice(0, 2), ["media-use", "resolve"]);
    assert.ok(resolveArgs.includes("--project"));
    assert.equal(resolveArgs[resolveArgs.indexOf("--project") + 1], "/tmp/proj");

    const generate = readCommand('["generate","--type","music","--prompt","warm"]');
    assert.ok(!("error" in generate));
    const generateArgs = finalArgs(generate, { projectDir: "/tmp/proj", outRel: ".media/audio/music_001.mp3" });
    assert.ok(!generateArgs.includes("--project"), "generate must not be given --project");
    assert.ok(!generateArgs.includes("/tmp/proj"));
    assert.equal(generateArgs[generateArgs.indexOf("--out") + 1], ".media/audio/music_001.mp3");
});

test("--json is added once, never twice", () => {
    const cmd = readCommand('["resolve","--type","bgm","--intent","x","--json"]');
    assert.ok(!("error" in cmd));
    const args = finalArgs(cmd, { projectDir: "/tmp/p" });
    assert.equal(args.filter((a) => a === "--json").length, 1);
});

test("planArgs is the same call, priced instead of performed", () => {
    const cmd = readCommand('["generate","--type","image","--prompt","a dog"]');
    assert.ok(!("error" in cmd));
    const plan = planArgs(cmd, { projectDir: "/tmp/p", outRel: ".media/image/image_001.png" });
    assert.ok(plan.includes("--plan"));
    // Identical but for --plan: a price for a different call is not a price.
    const real = finalArgs(cmd, { projectDir: "/tmp/p", outRel: ".media/image/image_001.png" });
    assert.deepEqual(
        plan.filter((a) => a !== "--plan"),
        real
    );
});

test("the output path follows the type, and an unknown type still gets one", () => {
    assert.equal(outFor("image", 1), ".media/image/image_001.png");
    assert.equal(outFor("video", 12), ".media/video/video_012.mp4");
    assert.equal(outFor("lipsync", 2), ".media/video/lipsync_002.mp4");
    assert.equal(outFor("music", 3), ".media/audio/music_003.mp3");
    assert.equal(outFor("MUSIC", 3), ".media/audio/music_003.mp3", "case is the film's business, not ours");
    // A type this table has never heard of is the CLI's to refuse, not ours:
    // a stale copy of someone else's list is the failure this phase removes.
    assert.equal(outFor("hologram", 4), ".media/other/hologram_004");
    // And a type that is all punctuation cannot escape the folder.
    assert.equal(outFor("../../etc", 5), ".media/other/etc_005");
});

// ── Pricing: a plan that cannot be read is a refusal, never a zero ────────

test("a plan is read for its credit cost", () => {
    const real =
        '{"ok":true,"plan":true,"type":"music","out":".media/audio/m.mp3",' +
        '"price":{"usd":0.09,"list":0.08,"credits":80,"basis":"lyria-3-pro, $0.08 a track"},"credits":80}';
    const got = priceFromPlan(real);
    assert.ok(!("error" in got));
    assert.equal(got.credits, 80);
    assert.equal(got.usd, 0.09);
    assert.match(got.basis ?? "", /lyria-3-pro/);
});

test("a plan printed across many lines is still read", () => {
    // --plan pretty-prints its JSON. A reader that looked only at the LAST
    // line returned null for every plan there has ever been.
    const pretty = '{\n "ok": true,\n "price": { "credits": 56 },\n "credits": 56\n}\n';
    const got = priceFromPlan(pretty);
    assert.ok(!("error" in got));
    assert.equal(got.credits, 56);
});

test("an unreadable or refused plan is an error, so nothing is spent unpriced", () => {
    // The one thing in this phase that must not be half-done: the arguments
    // are no longer ours, so a price we failed to read cannot be assumed free.
    for (const stdout of [
        "",
        "not json at all",
        '{"ok":true,"plan":true}',
        '{"ok":false,"error":"no HeyGen sign-in on this machine","fix":"npx hyperframes auth login"}',
    ]) {
        const got = priceFromPlan(stdout);
        assert.ok("error" in got, JSON.stringify(stdout));
    }
    const refused = priceFromPlan('{"ok":false,"error":"no HeyGen sign-in on this machine","fix":"npx hyperframes auth login"}');
    assert.ok("error" in refused);
    assert.match(refused.error, /no HeyGen sign-in/, "the CLI's own words reach the user");
    assert.match(refused.error, /auth login/, "and its fix with them");
});

test("both of the CLI's error shapes are read, because both are real", () => {
    // A string error with a `fix` — an account problem…
    assert.match(
        cliError({ ok: false, error: "no HeyGen sign-in on this machine", fix: "npx hyperframes auth login" }) ?? "",
        /no HeyGen sign-in on this machine — npx hyperframes auth login/
    );
    // …and an object error with a `hint` — an argument problem, which is the
    // class this phase makes legible, since the model wrote the argument.
    assert.match(
        cliError({
            ok: false,
            error: { code: "unknown_flag", message: "Unknown flag: --project", hint: "Run 'hyperframes media-use generate --help'" },
        }) ?? "",
        /Unknown flag: --project — Run 'hyperframes media-use generate --help'/
    );
    assert.equal(cliError({ ok: true }), null);
    assert.equal(cliError(null), null);
});

test("the file a call wrote is found under any of the keys the envelope uses", () => {
    assert.equal(pathFromEnvelope({ path: "/tmp/p/.media/a.mp3" }, "/tmp/p"), ".media/a.mp3");
    assert.equal(pathFromEnvelope({ out: ".media/b.png" }, "/tmp/p"), ".media/b.png");
    assert.equal(pathFromEnvelope({ asset: { path: ".media/c.mp4" } }, "/tmp/p"), ".media/c.mp4");
    assert.equal(pathFromEnvelope({ ok: true }, "/tmp/p"), null);
});

test("lastJSON finds the envelope after progress lines", () => {
    const out = 'searching…\nfound 3 candidates\n{"ok":true,"path":".media/a.mp3"}';
    assert.deepEqual(lastJSON(out), { ok: true, path: ".media/a.mp3" });
    assert.equal(lastJSON("nothing here"), null);
});

// ── The migration ─────────────────────────────────────────────────────────

test("an old film's declaration becomes the command it always stood for", () => {
    assert.deepEqual(legacyCommand({ "data-media": "bgm", "data-media-intent": "upbeat lo-fi, no vocals" }), [
        "resolve",
        "--type",
        "bgm",
        "--intent",
        "upbeat lo-fi, no vocals",
    ]);
    assert.deepEqual(
        legacyCommand({ "data-media": "logo", "data-media-intent": "the brand mark", "data-media-entity": "Trendly" }),
        ["resolve", "--type", "logo", "--intent", "the brand mark", "--entity", "Trendly"]
    );
    assert.deepEqual(
        legacyCommand({
            "data-media": "avatar",
            "data-media-intent": "Hey, I am Rahul",
            "data-media-photo": "assets/upload-1.jpg",
            "data-media-voice": "male",
        }),
        ["generate", "--type", "avatar", "--photo", "assets/upload-1.jpg", "--script", "Hey, I am Rahul", "--voice", "male"]
    );
});

test("the legacy adapter declines what the old code also declined", () => {
    // An avatar with no photograph: the whole point is THIS person, and there
    // is nothing to guess. Ignored before this phase and ignored after it.
    assert.equal(legacyCommand({ "data-media": "avatar", "data-media-intent": "Hello" }), null);
    assert.equal(legacyCommand({ "data-media": "bgm", "data-media-intent": "" }), null);
    assert.equal(legacyCommand({ "data-media-intent": "something" }), null);
    assert.equal(legacyCommand({}), null);
});

test("an old film's translated command passes the new screen", () => {
    // The migration is only a migration if its output is legal downstream.
    for (const attrs of [
        { "data-media": "sfx", "data-media-intent": "a soft whoosh" },
        { "data-media": "avatar", "data-media-intent": "Hello", "data-media-photo": "assets/u1.jpg" },
    ]) {
        const args = legacyCommand(attrs);
        assert.ok(args);
        const got = readCommand(JSON.stringify(args));
        assert.ok(!("error" in got), `${JSON.stringify(attrs)} → ${JSON.stringify(args)}`);
    }
});

test("flagValue reads both spellings, and no value is not an empty value", () => {
    assert.equal(flagValue(["--type", "image"], "--type"), "image");
    assert.equal(flagValue(["--type=image"], "--type"), "image");
    assert.equal(flagValue(["--type", "--json"], "--type"), undefined, "a following flag is not this flag's value");
    assert.equal(flagValue(["--json"], "--type"), undefined);
    assert.equal(hasFlag(["--plan"], "--plan"), true);
    assert.equal(hasFlag(["--planned"], "--plan"), false);
});

// ── Substituting the voice, which is the one argument we rewrite ─────────
//
// The contract asks the model for a REGISTER in words, because a HeyGen voice
// id is a field nothing could fill. The CLI reads an unrecognised word as a
// language and a language as "HeyGen's first public voice in it" — female —
// so the first working talking photo on dev was a man speaking as Leanne,
// with nothing failing anywhere. voices.ts finds the real id; withFlag is how
// it gets into the command.
describe("withFlag", () => {
    const cmd = (args: string[]) => {
        const read = readCommand(JSON.stringify(args));
        if ("error" in read) throw new Error(read.error);
        return read;
    };

    it("replaces a value written as two arguments", () => {
        const out = withFlag(cmd(["generate", "--type", "avatar", "--voice", "male", "--photo", "a.png"]), "--voice", "v_123");
        assert.deepEqual(out.args, ["generate", "--type", "avatar", "--voice", "v_123", "--photo", "a.png"]);
    });

    it("replaces a value written with an equals sign", () => {
        const out = withFlag(cmd(["generate", "--type=avatar", "--voice=male"]), "--voice", "v_123");
        assert.deepEqual(out.args, ["generate", "--type=avatar", "--voice=v_123"]);
    });

    // ⚠️ It substitutes; it does not decide. A film that named no voice keeps
    // naming none, and the CLI's own default applies — adding one here would
    // make the worker pick a reader for a command that never asked for one.
    it("adds nothing to a command that does not carry the flag", () => {
        const before = cmd(["generate", "--type", "image", "--prompt", "a flat white"]);
        const after = withFlag(before, "--voice", "v_123");
        assert.equal(after, before, "the same object, so nothing downstream re-reads a copy");
    });

    // A trailing flag with no value is the film's mistake, not ours to fill:
    // the CLI's complaint about it is what teaches the model.
    it("leaves a flag with no value alone", () => {
        const out = withFlag(cmd(["generate", "--type", "avatar", "--voice"]), "--voice", "v_123");
        assert.deepEqual(out.args, ["generate", "--type", "avatar", "--voice"]);
    });

    it("keeps the subverb", () => {
        assert.equal(withFlag(cmd(["generate", "--type", "avatar", "--voice", "male"]), "--voice", "v_1").subverb, "generate");
    });
});

// ── The envelope reader, against the shapes the CLI actually prints ──────
//
// ⚠️ This reader used to try the whole text, then a slice from the LAST brace,
// then each line. An envelope that is BOTH preceded by a progress line AND
// printed across several lines defeats all three, because the last brace is an
// inner object and slicing from it leaves a trailing `}`. It came back null —
// which on a resolve means "it ran, but the reply named no file" and the
// element is stripped from the film, and on a `--plan` means the generation is
// refused as unpriceable. Neither failure says anything about its real cause,
// and the CLI is free to print this shape at any version.
describe("lastJSON", () => {
    const envelope = {
        ok: true,
        asset: { path: ".media/audio/bgm_001.mp3", license: "CC0" },
        credits: 0,
    };

    it("reads a one-line envelope on its own", () => {
        assert.deepEqual(lastJSON(JSON.stringify(envelope)), envelope);
    });

    it("reads a pretty-printed envelope on its own", () => {
        assert.deepEqual(lastJSON(JSON.stringify(envelope, null, 2)), envelope);
    });

    it("reads a one-line envelope after progress lines", () => {
        const out = `searching openverse…\nfound 12 candidates\n${JSON.stringify(envelope)}`;
        assert.deepEqual(lastJSON(out), envelope);
    });

    // The regression. A nested object and an indented print, together.
    it("reads a pretty-printed envelope after progress lines", () => {
        const out = `searching openverse…\nfound 12 candidates\n${JSON.stringify(envelope, null, 2)}`;
        assert.deepEqual(lastJSON(out), envelope, "the nested object's brace must not be mistaken for the envelope's");
    });

    it("takes the LAST envelope when more than one is printed", () => {
        const out = `${JSON.stringify({ ok: true, step: 1 })}\n${JSON.stringify(envelope, null, 2)}`;
        assert.deepEqual(lastJSON(out), envelope);
    });

    it("is null for output with no JSON in it at all", () => {
        assert.equal(lastJSON("killed: out of memory"), null);
        assert.equal(lastJSON(""), null);
        assert.equal(lastJSON("{ not json"), null);
    });
});

// ── An envelope that names no cause ──────────────────────────────────────
//
// ⚠️ MEASURED ON DEV during this phase's own verification. A film asked for
// `resolve --type hologram` and the CLI printed the diagnosis on stderr as a
// plain line — `unknown media type: hologram (known: bgm, sfx, image, icon,
// logo, voice, video, brand, grade, lut)` — while its JSON said only
// `{"ok":false,"error":{"code":"runtime_error","message":"Command failed"}}`.
// Preferring the envelope put "hologram: Command failed" on the design, which
// tells the model precisely as little as the silent skip this phase replaced.
describe("saysNothing", () => {
    it("is true for the messages that name no cause", () => {
        for (const m of ["Command failed", "command failed.", "runtime_error", "failed", "  ", "error", null]) {
            assert.equal(saysNothing(m as string | null), true, `${JSON.stringify(m)} names no cause`);
        }
    });

    // The code cliError appends is generic too, and generic twice is still
    // generic — but a real message with a code beside it is not.
    it("is true when both halves are generic and false when either is not", () => {
        assert.equal(saysNothing("Command failed — runtime_error"), true);
        assert.equal(saysNothing("unknown media type: hologram — runtime_error"), false);
    });

    it("is false for a message a model could act on", () => {
        for (const m of [
            "unknown media type: hologram (known: bgm, sfx, image, icon, logo, voice, video, brand, grade, lut)",
            "no HeyGen sign-in on this machine — npx hyperframes auth login",
            "Unknown flag: --project",
        ]) {
            assert.equal(saysNothing(m), false, `${JSON.stringify(m)} is worth reporting`);
        }
    });

    // The envelope is still the better source when it HAS something: for an
    // argument fault it carries both the sentence and a hint.
    it("leaves a real envelope error preferred", () => {
        const real = cliError({ ok: false, error: { code: "unknown_flag", message: "Unknown flag: --project", hint: "see --help" } });
        assert.equal(saysNothing(real), false);
        assert.ok(real?.includes("see --help"));
    });
});
