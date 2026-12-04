/**
 * The verb service's screen is the security boundary, so it is tested rather
 * than trusted.
 *
 * `hf_run` takes no per-verb argument schema — a new Hyperframes capability is
 * meant to cost one line in the allowlist, not a tool definition — which means
 * these two pure functions are the only thing between a model acting on user
 * text and the CLI's whole surface. Every refusal below is a case somebody
 * could otherwise reach: a paid verb, a redirected provider, a path out of the
 * project.
 */
import assert from "node:assert/strict";
import { test } from "node:test";

import { ALLOWED_MEDIA_USE, ALLOWED_VERBS, deScratch, screenArg, screenVerb } from "./verbs";

test("the read-only verbs pass", () => {
    for (const verb of ALLOWED_VERBS) {
        // media-use and measure mean nothing without a subcommand, so a bare
        // call is refused with a list rather than allowed.
        if (verb === "media-use" || verb === "measure") continue;
        assert.equal(screenVerb(verb, []), null, `${verb} should be allowed`);
    }
    assert.equal(screenVerb("check", ["--json"]), null);
    assert.equal(screenVerb("docs", ["data-attributes"]), null);
    assert.equal(screenVerb("timeline", ["ids", "--json"]), null);
    assert.equal(screenVerb("history", ["show", "--json"]), null);
    assert.equal(screenVerb("measure", ["probe"]), null);
    // A flag in first position is not a subcommand.
    assert.equal(screenVerb("timeline", ["--json"]), null);
    assert.equal(screenVerb("audio", ["--element", "#bgm"]), null);
});

// ⚠️ The bug this test exists for: a verb being allowed says nothing about its
// subcommands. `timeline` prints the clips; `timeline delete` edits the
// project. This service runs on a throwaway copy, so an edit here is not
// destructive — it is worse, it succeeds, is discarded, and the model then
// tells the user about a change that never happened.
test("a subcommand that writes is refused, even on an allowed verb", () => {
    for (const sub of ["move", "trim", "split", "delete", "set", "duplicate", "apply", "undo"]) {
        const refused = screenVerb("timeline", [sub, "#clip"]);
        assert.ok(refused, `timeline ${sub} must be refused`);
        assert.ok(
            refused.includes("write_hyperframes_project"),
            `the refusal must say how a film IS edited, got: ${refused}`,
        );
    }
    for (const sub of ["undo", "restore", "begin", "end", "pin"]) {
        assert.ok(screenVerb("history", [sub]), `history ${sub} must be refused`);
    }
    // `measure extract` writes a new piece of project media.
    const extract = screenVerb("measure", ["extract", "--at", "2"]);
    assert.ok(extract, "measure extract must be refused");
    assert.ok(extract.includes("Batch"), `the refusal should name where it runs, got: ${extract}`);
});

// `audio --quality best` uploads to the provider's audio services and can bill
// the account — on a verb that is otherwise entirely local. The service holds
// no key, so it would fail rather than spend; it is refused anyway, because a
// failure reads to the model as "this film has no audio".
test("a flag value that would bill the account is refused", () => {
    for (const args of [
        ["--quality", "best"],
        ["--quality=best"],
        ["--element", "#bgm", "--quality", "BEST"],
    ]) {
        const refused = screenVerb("audio", args);
        assert.ok(refused, `audio ${args.join(" ")} must be refused`);
        assert.ok(refused.includes("bill"), `the refusal should say why, got: ${refused}`);
    }
    assert.equal(screenVerb("audio", ["--quality", "fast"]), null);
});

test("the read-only media-use subverbs pass, by subverb", () => {
    for (const sub of ALLOWED_MEDIA_USE) {
        assert.equal(screenVerb("media-use", [sub]), null, `media-use ${sub} should be allowed`);
    }
    // The verb name alone decides nothing here: the same verb is allowed or
    // refused depending on its first argument.
    const bare = screenVerb("media-use", []);
    assert.ok(bare && bare.includes("needs a subcommand"), bare ?? "expected a refusal");
});

test("render is refused, and the refusal says where it runs", () => {
    const refused = screenVerb("render", ["--quality", "draft"]);
    assert.ok(refused, "render must be refused");
    assert.ok(refused.includes("Batch"), `the refusal must name Batch, got: ${refused}`);
});

test("media-use resolve and generate are refused, and say where they run", () => {
    for (const sub of ["resolve", "generate"]) {
        const refused = screenVerb("media-use", [sub, "--type", "voice"]);
        assert.ok(refused, `media-use ${sub} must be refused`);
        assert.ok(refused.includes("Batch"), `the refusal must name Batch, got: ${refused}`);
    }
});

test("a verb nobody allowlisted is refused, and the model is pointed at hf_help", () => {
    const refused = screenVerb("transcribe", []);
    assert.ok(refused, "an unlisted verb must be refused");
    assert.ok(refused.includes("hf_help"), `the refusal should offer hf_help, got: ${refused}`);
});

test("--api-key and --provider are refused in any position", () => {
    for (const args of [
        ["--api-key", "sk-live-whatever"],
        ["--api-key=sk-live-whatever"],
        ["--json", "--api-key", "x"],
        ["--provider", "someone-else"],
        ["--provider=someone-else"],
        ["--json", "--PROVIDER=x"],
    ]) {
        const refused = screenVerb("check", args);
        assert.ok(refused, `${args.join(" ")} must be refused`);
    }
});

test("a path argument may not leave the project directory", () => {
    // The case from the phase's own Done-when line.
    const refused = screenVerb("measure", ["../../etc/passwd"]);
    assert.ok(refused, "a traversal path must be refused");
    assert.ok(refused.includes("project directory"), `got: ${refused}`);

    for (const arg of ["../x", "a/../../b", "--out=../escape.mp4", "..\\windows", "--out=..\\x"]) {
        assert.ok(screenArg(arg), `${arg} must be refused`);
    }
});

test("an absolute path argument is refused", () => {
    assert.ok(screenArg("/etc/passwd"));
    assert.ok(screenArg("--out=/tmp/anywhere"));
    // A flag VALUE that is not a path is still fine.
    assert.equal(screenArg("--engine=whisper"), null);
    assert.equal(screenArg("--model"), null);
    assert.equal(screenArg("base.en"), null);
});

test("line breaks and null bytes are refused", () => {
    assert.ok(screenArg("a\nb"));
    assert.ok(screenArg("a\u0000b"));
    assert.ok(screenArg(""));
});

test("a verb must be one word, so no flag or path can arrive as the verb", () => {
    for (const verb of ["--help", "check --json", "../check", "/bin/sh", "Check", "", "media use"]) {
        assert.ok(screenVerb(verb, []), `${JSON.stringify(verb)} must not pass as a verb name`);
    }
});

test("ordinary project-relative paths pass", () => {
    assert.equal(screenArg("compositions/scene-2.html"), null);
    assert.equal(screenArg(".media/audio/voice/voice_001.wav"), null);
    assert.equal(screenArg("--out=frames/still.png"), null);
});

// ⚠️ Regression: the refusal maps are indexed by a verb the MODEL chose, and
// VERB_NAME admits lowercase words that exist on Object.prototype. On a plain
// object literal `BATCH_ONLY["constructor"]` is a truthy FUNCTION, which was
// returned where a sentence belongs — and JSON.stringify drops a function, so
// the model received {"ok":false} with no reason at all.
test("a verb that names something on Object.prototype still gets a sentence", () => {
    for (const verb of ["constructor", "hasownproperty", "tostring", "valueof", "proto"]) {
        const refused = screenVerb(verb, []);
        assert.equal(typeof refused, "string", `${verb} must be refused with a sentence, got ${typeof refused}`);
        assert.ok(refused, `${verb} must be refused`);
    }
    // And the same for the subcommand map, which is reached with an allowed verb.
    for (const sub of ["constructor", "hasOwnProperty", "toString"]) {
        const refused = screenVerb("timeline", [sub]);
        assert.equal(typeof refused, "string", `timeline ${sub} must be refused with a sentence`);
    }
});

// ⚠️ The CLI reports findings against ABSOLUTE paths inside the throwaway work
// directory, which is deleted before the answer reaches the model. Measured
// leaks before this was fixed: `check --json` 2 in stdout and 1 in stderr,
// `lint` 3, `snapshot` 1. The Batch gate already strips this (hyperframes.ts
// `relativeToProject`) and a verb answer is read in the same places — a path to
// a directory that no longer exists is noise at best, and something for the
// model to go looking for at worst.
test("the work directory never reaches the answer", () => {
    const dir = "/tmp/hfv-Qn1PCQbb3B4F";
    const said =
        `${dir}/index.html:86:7  <audio id="bgm"> has src but no data-start\n` +
        `report saved to ${dir}/.hyperframes/artifacts/checks/abc.json\n` +
        `project root: ${dir}`;
    const cleaned = deScratch(said, dir);
    assert.ok(!cleaned.includes(dir), `the work dir survived: ${cleaned}`);
    // And what is left is the path the model can act on.
    assert.ok(cleaned.includes("index.html:86:7"), cleaned);
    assert.ok(cleaned.includes(".hyperframes/artifacts/checks/abc.json"), cleaned);
    // A bare mention of the directory itself becomes words, not an empty string.
    assert.ok(cleaned.includes("the project directory"), cleaned);
});

test("stripping is a no-op when there is nothing to strip", () => {
    assert.equal(deScratch("timeline 10s", "/tmp/hfv-x"), "timeline 10s");
    assert.equal(deScratch("", "/tmp/hfv-x"), "");
    assert.equal(deScratch("anything", ""), "anything");
});
