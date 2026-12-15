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
import { mkdir, mkdtemp, readdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import { ALLOWED_MEDIA_USE, ALLOWED_SKILLS, ALLOWED_VERBS, deScratch, helpArgs, readSkill, runVerbs, skillDocPath, screenArg, screenVerb, sweepStrays, verbTimeoutMs, withBudget } from "./verbs";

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

// ── The window a call actually has ────────────────────────────────────────
// Added after the deployed function proved the local timings wrong: `check`
// exceeded 45 s on a cold container against 11.5 s warm, and the two callers'
// windows differ by an order of magnitude (t_websocket 900 s, trendly_ai_apis
// 30 s behind a 29 s gateway). These keep the clamp honest in both directions.

test("no caller budget leaves the full ceiling", () => {
    assert.equal(verbTimeoutMs(undefined), 100_000);
    assert.equal(verbTimeoutMs(0), 100_000);
    assert.equal(verbTimeoutMs(-1), 100_000);
    assert.equal(verbTimeoutMs(NaN), 100_000);
});

test("a caller's budget clamps DOWN but never up", () => {
    // The HTTP caller's real window.
    assert.equal(verbTimeoutMs(26_000), 26_000);
    // A socket caller offering more than the ceiling still gets the ceiling:
    // the function's own timeout is 120 s and the verb must answer inside it.
    assert.equal(verbTimeoutMs(800_000), 100_000);
});

test("an almost-expired budget still leaves time to answer", () => {
    assert.equal(verbTimeoutMs(10), 5_000);
});

test("check gets a budget it did not ask for, and keeps one it did", () => {
    assert.deepEqual(withBudget("check", ["--json"], 100_000), ["--json", "--budget", "60s"]);
    // Supplied by the caller — left exactly as asked, in both spellings.
    assert.deepEqual(withBudget("check", ["--budget", "90s"], 100_000), ["--budget", "90s"]);
    assert.deepEqual(withBudget("check", ["--budget=90s"], 100_000), ["--budget=90s"]);
});

test("only check gets a budget", () => {
    for (const verb of ["timeline", "audio", "lint", "info", "measure"]) {
        assert.deepEqual(withBudget(verb, ["--json"], 100_000), ["--json"], verb);
    }
});

test("a short window leaves the flag off rather than passing one the CLI rejects", () => {
    // The CLI's own floor is 30s. Under it, the process ceiling is the only
    // bound — a kill is the honest answer when there was never time to report.
    assert.deepEqual(withBudget("check", ["--json"], 26_000), ["--json"]);
    assert.deepEqual(withBudget("check", ["--json"], 69_000), ["--json"]);
    // Just over: 75s - 40s of materialisation headroom = 35s, above the floor.
    assert.deepEqual(withBudget("check", ["--json"], 75_000), ["--json", "--budget", "35s"]);
});

// ── Sweeping the temp root ────────────────────────────────────────────────
// The cure for a container already poisoned before this shipped. A sweep that
// deletes the wrong directory is far worse than the disk it reclaims, so what
// it must and must not touch is pinned here rather than reasoned about.

test("the sweep removes every stray and touches nothing else", async () => {
    const root = await mkdtemp(join(tmpdir(), "sweep-test-"));
    const paths = {
        staleRun: join(root, "hfv-abc123"),
        staleHelp: join(root, "hfv-help-xyz"),
        cliProbe: join(root, "hf-chrome-probe-QQ11"),
        cliHome: join(root, "hf-home"),
        // Not ours and not the CLI's. A sweep that takes these is a sweep that
        // breaks whatever else shares the volume.
        somebodyElse: join(root, "tmp-something-else"),
        playwright: join(root, "playwright-artifacts-1"),
    };
    for (const p of Object.values(paths)) {
        await mkdir(p, { recursive: true });
        await writeFile(join(p, "f"), "x", "utf8");
    }

    const removed = await sweepStrays(root);

    assert.equal(removed.removed, 4, "the four hfv-/hf- directories, and only those");
    const left = (await readdir(root)).sort();
    assert.deepEqual(left, ["playwright-artifacts-1", "tmp-something-else"]);
});

test("the sweep collects crash dumps, which are files rather than directories", async () => {
    // What actually filled the disk on dev: the GPU-probe Chrome crashes, and
    // the kernel writes one core file per process of the dead browser — about
    // seventeen of them a call, 313 MB in all. They are plain files, and they
    // are named `core.<exe>.<pid>`, which is why a sweep looking only for
    // directories named `hf*` reported `swept=1` on every call while the
    // volume kept filling until `check` silently stopped using a browser.
    const root = await mkdtemp(join(tmpdir(), "sweep-core-"));
    await writeFile(join(root, "core.chrome.1234"), "ELF", "utf8");
    await writeFile(join(root, "core.chrome.1235"), "ELF", "utf8");
    // Not a crash dump. A file whose name merely begins with the word is
    // somebody's data, and the sweep is prefix-matched on `core.` for exactly
    // this reason.
    await writeFile(join(root, "corefile-keepme"), "data", "utf8");

    const swept = await sweepStrays(root);

    assert.equal(swept.removed, 2, "both dumps, and not the file beside them");
    assert.deepEqual(await readdir(root), ["corefile-keepme"]);
});

test("the sweep runs before any work directory exists, so it keeps nothing back", async () => {
    // It is called at the top of runVerbs, ahead of every mkdtemp — because
    // mkdtemp itself fails with ENOSPC on a full volume, so a sweep placed
    // after it would never run on the containers that need it. That means no
    // directory of ours is live when it runs, and it may take them all.
    const root = await mkdtemp(join(tmpdir(), "sweep-order-"));
    await mkdir(join(root, "hfv-from-a-dead-call"), { recursive: true });
    assert.equal((await sweepStrays(root)).removed, 1);
    assert.deepEqual(await readdir(root), []);
});

test("the sweep is silent when the root cannot be read", async () => {
    // Must not throw: a sweep that cannot run is not a reason to refuse a verb.
    assert.equal((await sweepStrays("/nowhere/at/all")).removed, 0);
});

test("the scratch directory is named, not blanked, in what the model reads", () => {
    const work = "/tmp/hfv-AbCd";
    const scratch = "/tmp/hfv-scratch-WxYz";
    // A project path becomes relative — the model can act on it.
    assert.equal(deScratch(`${work}/index.html:86:7 bad`, work, scratch), "index.html:86:7 bad");
    // A scratch path must NOT become relative: "Cache/x.html" would read as a
    // file in the user's film. It is named instead.
    assert.equal(
        deScratch(`${scratch}/tmp/profile/Cache/x.html failed`, work, scratch),
        "a temporary directory/tmp/profile/Cache/x.html failed"
    );
    // Both in one line, and neither absolute path survives.
    const both = deScratch(`${work}/a.html and ${scratch}/b`, work, scratch);
    assert.ok(!both.includes(work), both);
    assert.ok(!both.includes(scratch), both);
});

test("deScratch still works with no scratch directory given", () => {
    assert.equal(deScratch("/tmp/hfv-X/index.html", "/tmp/hfv-X"), "index.html");
    assert.equal(deScratch("nothing to strip", "/tmp/hfv-X"), "nothing to strip");
});

test("the sweep reports free space, and names residents only when tight", async () => {
    const root = await mkdtemp(join(tmpdir(), "sweep-free-"));
    const res = await sweepStrays(root);
    assert.equal(res.removed, 0);
    // statfs is available on every platform this runs on; the figure must be a
    // real number, since a "?" in the log would defeat the whole diagnostic.
    assert.equal(typeof res.freeMb, "number");
    assert.ok((res.freeMb as number) > 0);
    // A development machine has plenty free, so no resident list.
    assert.equal(res.residents, undefined);
});

// ── help reaches a SUBCOMMAND ────────────────────────────────────────────
//
// Measured on the deployed service: `hf_help("media-use generate")` answered
// `"media-use generate" is not a verb or topic name`, because the topic had to
// be one word. That page is where --first-frame, --motion, --model,
// --reference and --seconds are documented, and `media-use --help` lists the
// subcommands without any of their flags — so a model could see that
// `generate` existed and never find out what it took. Phase 21b asks the model
// to write the command itself, which is not possible from a page it cannot
// read.
test("help reaches a verb's subcommand, which is where the flags are", () => {
    assert.deepEqual(helpArgs("help", "media-use generate"), { args: ["media-use", "generate", "--help"] });
    // Extra whitespace is a typing accident, not a different request.
    assert.deepEqual(helpArgs("help", "  media-use   generate  "), { args: ["media-use", "generate", "--help"] });
    assert.deepEqual(helpArgs("help", "transcribe"), { args: ["transcribe", "--help"] });
    assert.deepEqual(helpArgs("help", undefined), { args: ["--help"] });
    assert.deepEqual(helpArgs("help", ""), { args: ["--help"] });
});

// ⚠️ `docs` is not `--help`: it takes ONE topic, and a second word would be
// read as a second positional argument rather than ignored.
test("docs is given one topic however many words arrive", () => {
    assert.deepEqual(helpArgs("docs", "data-attributes"), { args: ["docs", "data-attributes"] });
    assert.deepEqual(helpArgs("docs", "media-use generate"), { args: ["docs", "media-use"] });
    assert.deepEqual(helpArgs("docs", ""), { args: ["docs"] });
});

// The screen is per WORD, so a flag or a path cannot ride in on the second
// one — which is the whole reason splitting the topic is safe.
test("every word of a help topic is screened, not just the first", () => {
    for (const topic of ["media-use --json", "media-use ../../etc/passwd", "media-use /bin/sh", "check; rm -rf /", "media-use Generate"]) {
        const got = helpArgs("help", topic);
        assert.ok("refused" in got, `${JSON.stringify(topic)} must be refused, got ${JSON.stringify(got)}`);
        // And the refusal names the offending WORD, not the whole topic: a
        // model told its whole string was wrong retries the whole string.
        assert.ok(!got.refused.startsWith(`"${topic}"`), `the refusal should name the bad word, got: ${got.refused}`);
    }
});

// ── The skill mode ───────────────────────────────────────────────────────
// These files are what the authoring prompt quotes in place of a paraphrase
// of the renderer's contract, so a version bump that moves them has to fail
// loudly here rather than quietly produce a prompt with no contract in it.

test("the hyperframes skill is readable from the installed package", async () => {
    const res = await readSkill("hyperframes");
    assert.equal(res.ok, true, res.refused ?? res.error);
    // The ## Contract section is the part the prompt slices out. If this
    // heading ever changes, the slice in Go returns nothing and the model is
    // authoring with no contract at all — which is why it is asserted here,
    // against the real installed file, and not in a fixture.
    assert.match(res.stdout ?? "", /^## Contract$/m);
    assert.match(res.stdout ?? "", /data-duration/);
});

test("every allowlisted skill is actually installed", async () => {
    for (const name of ALLOWED_SKILLS) {
        const res = await readSkill(name);
        assert.equal(res.ok, true, `${name}: ${res.refused ?? res.error}`);
        assert.ok((res.stdout ?? "").length > 500, `${name} is suspiciously short`);
    }
});

test("a skill's reference files are readable, which is why the argument exists", async () => {
    // Phase 21e: the data-automation envelope — what makes a bed duck under
    // a voiceover — is specified in this file and nowhere else. A parser
    // written without it is a guess at someone else's format, so a version
    // bump that moves or drops it has to fail here.
    const res = await readSkill("media-use", "references/mixing.md");
    assert.equal(res.ok, true, res.refused ?? res.error);
    assert.match(res.stdout ?? "", /data-automation/);
    assert.match(res.stdout ?? "", /"target"|target` is/);
});

test("no argument still means SKILL.md", async () => {
    const bare = await readSkill("media-use");
    const explicit = await readSkill("media-use", "SKILL.md");
    assert.equal(bare.ok, true, bare.refused ?? bare.error);
    assert.equal(explicit.stdout, bare.stdout);
});

test("a document path that leaves the skill, or is not markdown, is refused", async () => {
    for (const doc of [
        "../../../etc/passwd",
        "../hyperframes/SKILL.md",
        "references/../../package.json",
        "/etc/passwd.md",
        "~/secrets.md",
        "references\\mixing.md",
        "references/mixing.txt",
        "package.json",
    ]) {
        const res = await readSkill("media-use", doc);
        assert.equal(res.ok, false, `${doc} should not be readable`);
        // Refused, not errored: the caller treats the two differently, and a
        // traversal attempt answered with ENOENT would read as a bad install.
        assert.ok(res.refused, `${doc} was answered with an error, not a refusal`);
    }
});

test("skillDocPath keeps the plain cases and drops every escape", () => {
    assert.equal(skillDocPath(undefined), "SKILL.md");
    assert.equal(skillDocPath("  "), "SKILL.md");
    assert.equal(skillDocPath("references/mixing.md"), "references/mixing.md");
    assert.equal(skillDocPath("SKILL.MD"), "SKILL.MD");
    for (const bad of ["..", "a/../b.md", "./a.md", "/a.md", "a//b.md", "a.txt", "~/a.md", "a\\b.md"]) {
        assert.equal(skillDocPath(bad), null, `${bad} should be refused`);
    }
});

test("a skill name outside the allowlist is refused, traversal included", async () => {
    for (const name of ["../../../etc/passwd", "hyperframes/../..", "", "nope"]) {
        const res = await readSkill(name);
        assert.equal(res.ok, false, `${name} should not be readable`);
        // Refused by the allowlist, NOT by a failed file read: the difference
        // matters because the caller falls back on `error` and gives up on
        // `refused`.
        assert.ok(res.refused, `${name} was answered with an error, not a refusal`);
    }
});

test("a mode this build does not know is refused by name, not run as a verb", async () => {
    // The real skew: a backend deployed ahead of this image asks for a mode
    // that did not exist when the image was built. Before this guard it fell
    // into the run branch and came back talking about the verb allowlist.
    const res = await runVerbs({ kind: "verbs", mode: "telepathy" as never, verb: "check" });
    assert.equal(res.ok, false);
    assert.match(res.refused ?? "", /does not know the "telepathy" mode/);
    assert.match(res.refused ?? "", /older than its caller/);
});
