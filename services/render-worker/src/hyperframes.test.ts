import { strict as assert } from "node:assert";
import { mkdtemp, mkdir, readFile, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import {
    describeFinding,
    relativeToProject,
    hyperframesEnv,
    listProjectFiles,
    parseSnapshotJson,
    patchGsapTag,
    restorePlayerShape,
    stripPlayerRuntime,
    vendorGsap,
    decideGate,
    isAdvisoryFinding,
    surfacedWarnings,
    MAX_SURFACED_WARNINGS,
} from "./hyperframes";

async function project(indexHtml: string): Promise<string> {
    const dir = await mkdtemp(join(tmpdir(), "hf-test-"));
    await writeFile(join(dir, "index.html"), indexHtml, "utf8");
    return dir;
}

test("telemetry is off on every invocation", () => {
    const env = hyperframesEnv();
    assert.equal(env.HYPERFRAMES_NO_TELEMETRY, "1");
    assert.equal(env.DO_NOT_TRACK, "1");
});

test("no provider key is handed to the CLI, even when the task has one", () => {
    // The first version of this test only checked that the keys were absent,
    // which passed vacuously because the local environment has none. It would
    // have gone on passing after Phase 4 adds HEYGEN_API_KEY to
    // provider.environment, while every render subprocess quietly inherited a
    // billable credential. So the keys are INJECTED here and the allowlist has
    // to drop them.
    const injected = {
        HEYGEN_API_KEY: "hg-should-not-leak",
        HEYGEN_ACCESS_TOKEN: "hg-token-should-not-leak",
        HYPERFRAMES_API_KEY: "hf-should-not-leak",
        ELEVENLABS_API_KEY: "el-should-not-leak",
        OPENROUTER_API_KEY: "or-should-not-leak",
        AWS_SECRET_ACCESS_KEY: "aws-should-not-leak",
    };
    const saved: Record<string, string | undefined> = {};
    for (const [k, v] of Object.entries(injected)) {
        saved[k] = process.env[k];
        process.env[k] = v;
    }
    try {
        const env = hyperframesEnv();
        for (const key of Object.keys(injected)) {
            assert.equal(env[key], undefined, `${key} must not reach the render subprocess`);
        }
        // and the allowlist still gives the subprocess what it needs to run
        assert.ok(env.PATH, "PATH must survive the allowlist");
        assert.equal(env.HYPERFRAMES_NO_TELEMETRY, "1");
    } finally {
        for (const [k, v] of Object.entries(saved)) {
            if (v === undefined) delete process.env[k];
            else process.env[k] = v;
        }
    }
});

test("a CDN gsap tag is rewritten to the vendored copy", async () => {
    const dir = await project(
        `<!doctype html><html><head>\n<script src="https://cdn.jsdelivr.net/npm/gsap@3.15.0/dist/gsap.min.js"></script>\n</head><body></body></html>`
    );
    await vendorGsap(dir);
    const html = await readFile(join(dir, "index.html"), "utf8");

    assert.ok(!html.includes("cdn.jsdelivr.net"), "the CDN tag must be gone");
    assert.ok(html.includes("assets/vendor/gsap-3.15.0.min.js"), "the local tag must be present");

    const files = await listProjectFiles(dir);
    assert.ok(files.includes("assets/vendor/gsap-3.15.0.min.js"), "gsap must be copied into the project");
});

// These two used an index.html with an empty body that never mentioned gsap,
// and asserted a tag was added anyway. That was the old unconditional
// behaviour; injection is now keyed on actual use, which is what the CLI's own
// check asks about ("Composition USES GSAP but no GSAP script is loaded"). A
// document that animates nothing does not need 72 KB. So the fixture is now a
// document that really does use GSAP — the realistic case, and the one where
// a missing tag costs a charged render.
test("a project with no gsap tag gets one, rather than rendering motionless", async () => {
    const dir = await project(
        `<!doctype html><html><head><meta charset="utf-8"></head><body>` +
            `<script>window.__timelines["main"] = gsap.timeline({ paused: true });</script>` +
            `</body></html>`
    );
    await vendorGsap(dir);
    const html = await readFile(join(dir, "index.html"), "utf8");
    assert.ok(html.includes("assets/vendor/gsap-3.15.0.min.js"));
    assert.equal(html.match(/gsap-3\.15\.0\.min\.js/g)?.length, 1, "exactly one tag");
});

test("vendoring twice does not duplicate the tag", async () => {
    const dir = await project(
        `<!doctype html><html><head></head><body><script>gsap.timeline()</script></body></html>`
    );
    await vendorGsap(dir);
    await vendorGsap(dir);
    const html = await readFile(join(dir, "index.html"), "utf8");
    assert.equal(html.match(/gsap-3\.15\.0\.min\.js/g)?.length, 1, "exactly one tag after two runs");
});

test("a project that animates nothing is not given GSAP it cannot use", async () => {
    const dir = await project(`<!doctype html><html><head></head><body><div>still</div></body></html>`);
    await vendorGsap(dir);
    const html = await readFile(join(dir, "index.html"), "utf8");
    assert.ok(!html.includes("gsap-3.15.0.min.js"), html);
});

test("listProjectFiles ignores the CLI's own artifact directory", async () => {
    const dir = await project(`<!doctype html><html><head></head><body></body></html>`);
    await mkdir(join(dir, "compositions"), { recursive: true });
    await writeFile(join(dir, "compositions", "hook.html"), "<template></template>", "utf8");
    await mkdir(join(dir, ".hyperframes", "artifacts"), { recursive: true });
    await writeFile(join(dir, ".hyperframes", "artifacts", "noise.json"), "{}", "utf8");

    const files = await listProjectFiles(dir);
    assert.deepEqual(files, ["compositions/hook.html", "index.html"]);
});

test("a non-existent ffmpeg path is dropped rather than passed on", () => {
    // Setting the variable to a path that does not exist is worse than not
    // setting it: the CLI trusts it and then tells the user to install an
    // ffmpeg that is already on PATH. Our image puts it in /usr/bin, theirs
    // in /usr/local/bin, so an absolute default is wrong somewhere by
    // construction.
    const env = hyperframesEnv({ ffmpegPath: "/nope/ffmpeg", ffprobePath: "/nope/ffprobe" });
    assert.equal(env.HYPERFRAMES_FFMPEG_PATH, undefined);
    assert.equal(env.HYPERFRAMES_FFPROBE_PATH, undefined);
});

test("an ffmpeg path that exists is passed through", () => {
    const real = process.execPath; // any file that definitely exists
    const env = hyperframesEnv({ ffmpegPath: real });
    assert.equal(env.HYPERFRAMES_FFMPEG_PATH, real);
});

test("the CLI is told where a browser is", () => {
    // Hyperframes downloads chrome-headless-shell from chrome-for-testing,
    // which publishes no linux-arm64 build. On our Graviton worker it gives
    // up with "Chrome Headless Shell is not available for Linux ARM64" and
    // suggests apt-get. The image already has Playwright's Chromium, so the
    // only thing missing was telling the CLI about it — and nothing in a
    // unit test would have caught that, so this at least locks in that the
    // variable is populated wherever a browser can be resolved.
    const env = hyperframesEnv();
    const resolvable = (() => {
        try {
            // eslint-disable-next-line @typescript-eslint/no-var-requires
            const { chromium } = require("playwright");
            const p = chromium.executablePath();
            return !!p && require("node:fs").existsSync(p);
        } catch {
            return false;
        }
    })();
    if (resolvable) {
        assert.ok(env.HYPERFRAMES_BROWSER_PATH, "a resolvable Chromium must be passed to the CLI");
    } else {
        assert.equal(env.HYPERFRAMES_BROWSER_PATH, undefined,
            "an unresolvable browser must be left unset, not pointed at a missing path");
    }
});

test("an explicit browser path wins over discovery", () => {
    const prev = process.env.HYPERFRAMES_BROWSER_PATH;
    process.env.HYPERFRAMES_BROWSER_PATH = "/explicit/chrome";
    try {
        assert.equal(hyperframesEnv().HYPERFRAMES_BROWSER_PATH, "/explicit/chrome");
    } finally {
        if (prev === undefined) delete process.env.HYPERFRAMES_BROWSER_PATH;
        else process.env.HYPERFRAMES_BROWSER_PATH = prev;
    }
});

const LOCAL_GSAP = "assets/vendor/gsap-3.15.0.min.js";

/**
 * The bug this function exists for. A project whose three compositions each
 * called gsap.timeline() with no script tag anywhere failed a real dev render
 * with "Composition uses GSAP but no GSAP script is loaded" — and the user was
 * charged ~2000 tokens for the nothing it produced. The run before it had
 * passed, because THAT model output happened to include a CDN tag.
 *
 * Patching index.html alone was the first version. A composition is a separate
 * document the runtime mounts in its own context, so the tag never reached it.
 */
test("GSAP is injected into a composition that uses it without loading it", () => {
    const html = [
        "<!doctype html><html><head><title>Hook</title></head><body>",
        '  <div class="scene"></div>',
        "  <script>const tl = gsap.timeline({ paused: true });</script>",
        "</body></html>",
    ].join("\n");
    const out = patchGsapTag(html, "compositions/hook.html");
    assert.ok(out.includes(`<script src="../${LOCAL_GSAP}"></script>`), out);
    // Ahead of the code that uses it, or it is no better than absent.
    assert.ok(out.indexOf("../" + LOCAL_GSAP) < out.indexOf("gsap.timeline"));
});

/**
 * A composition one directory down cannot reach "assets/..." — that resolves
 * to "compositions/assets/...", a 404, and the check then fails with the same
 * message as having no tag at all.
 */
test("the vendored path walks up out of a subdirectory", () => {
    const out = patchGsapTag("<head></head><script>gsap.to(x)</script>", "compositions/a/b/deep.html");
    assert.ok(out.includes(`src="../../../${LOCAL_GSAP}"`), out);
});

test("the vendored path is bare at the project root", () => {
    const out = patchGsapTag("<head></head><script>gsap.timeline()</script>", "index.html");
    assert.ok(out.includes(`src="${LOCAL_GSAP}"`), out);
    assert.ok(!out.includes("../"));
});

test("a CDN tag is rewritten, not left as a network dependency", () => {
    const html = '<head><script src="https://cdn.jsdelivr.net/npm/gsap@3.12/dist/gsap.min.js"></script></head>';
    const out = patchGsapTag(html, "index.html");
    assert.ok(!out.includes("jsdelivr"));
    assert.ok(out.includes(`src="${LOCAL_GSAP}"`));
});

test("a document already loading GSAP locally is left alone", () => {
    const html = `<head><script src="../${LOCAL_GSAP}"></script></head><script>gsap.to(x)</script>`;
    assert.equal(patchGsapTag(html, "compositions/hook.html"), html);
});

// 72 KB per document is not free, and the check does not ask for GSAP in a
// composition that does not animate.
test("a document that never uses GSAP is not given it", () => {
    const html = "<head></head><body><div>static card</div></body>";
    assert.equal(patchGsapTag(html, "compositions/static.html"), html);
});

test("a word merely containing gsap is not mistaken for a call", () => {
    const html = "<head></head><body><p>gsapless design</p></body>";
    assert.equal(patchGsapTag(html, "index.html"), html);
});

// A missing </head> was the old code's silent no-op: the replace just missed,
// and the render failed as if nothing had been done.
test("injection falls back to body when there is no head", () => {
    const out = patchGsapTag("<body><script>gsap.timeline()</script></body>", "index.html");
    assert.ok(out.includes(`src="${LOCAL_GSAP}"`), out);
    assert.ok(out.indexOf(LOCAL_GSAP) < out.indexOf("gsap.timeline"));
});

// A scene file is a bare <template>, and the contract says scripts outside it
// are DROPPED. Prepending one therefore never runs — but it DOES make `check`
// stop complaining, because check scans the file's text. That turned a loud,
// correct refusal into a silent broken render the user paid for, so the file
// is now left alone and the gate is allowed to refuse it.
test("a bare template fragment is left alone, so the gate can still refuse it", () => {
    const html = "<template>\n  <div></div>\n  <script>gsap.to(x)</script>\n</template>";
    assert.equal(patchGsapTag(html, "compositions/frag.html"), html);
});

test("a fragment with no template is also left alone rather than half-patched", () => {
    const html = "<div></div><script>gsap.to(x)</script>";
    assert.equal(patchGsapTag(html, "compositions/frag.html"), html);
});

// The end-to-end shape: vendorGsap must reach every document, which is what
// the index.html-only version did not do.
test("vendorGsap patches every composition, not just index.html", async () => {
    const dir = await mkdtemp(join(tmpdir(), "hf-gsap-"));
    await writeFile(join(dir, "index.html"), "<head></head><script>gsap.timeline()</script>", "utf8");
    await mkdir(join(dir, "compositions"), { recursive: true });
    await writeFile(join(dir, "compositions", "hook.html"), "<head></head><script>gsap.timeline()</script>", "utf8");
    await writeFile(join(dir, "compositions", "outro.html"), "<head></head><script>gsap.to(x, {})</script>", "utf8");

    await vendorGsap(dir);

    assert.ok((await readFile(join(dir, "index.html"), "utf8")).includes(`src="${LOCAL_GSAP}"`));
    for (const f of ["hook.html", "outro.html"]) {
        const html = await readFile(join(dir, "compositions", f), "utf8");
        assert.ok(html.includes(`src="../${LOCAL_GSAP}"`), `${f} was not patched: ${html}`);
    }
    // And the file it points at is actually there.
    const files = await listProjectFiles(dir);
    assert.ok(files.includes(LOCAL_GSAP), files.join(","));
});

test("snapshot frames are parsed, ordered by time, and converted to ms", () => {
    // Deliberately out of time order: the CLI's document order is not
    // guaranteed to be time order, and a filmstrip is only legible in time
    // order.
    const stdout = [
        "Capturing 3 frames...",
        JSON.stringify({
            ok: true,
            outputDir: "/tmp/x/.preview",
            frames: [
                { path: ".preview/frame-02.png", time: 5, role: "mid" },
                { path: ".preview/frame-00.png", time: 0, role: "start" },
                { path: ".preview/frame-03.png", time: 9.95, role: "end" },
            ],
        }),
        "Wrote 3 PNGs.",
    ].join("\n");

    const frames = parseSnapshotJson(stdout);
    assert.equal(frames.length, 3);
    assert.deepEqual(frames.map((f) => f.timeMs), [0, 5000, 9950]);
    assert.equal(frames[0].role, "start");
});

test("a snapshot reply with no frames is empty rather than a bad filmstrip", () => {
    assert.deepEqual(parseSnapshotJson('{"ok":true,"frames":[]}'), []);
    assert.deepEqual(parseSnapshotJson("no json here at all"), []);
    assert.deepEqual(parseSnapshotJson('{"ok":true}'), []);
});

test("snapshot frames without a usable path are dropped, not uploaded as blanks", () => {
    const frames = parseSnapshotJson(
        '{"frames":[{"path":"","time":1},{"time":2},{"path":"ok.png","time":3}]}'
    );
    assert.equal(frames.length, 1);
    assert.equal(frames[0].path, "ok.png");
});

// A missing or non-numeric time must not become NaN: NaN sorts unpredictably
// and would scatter the filmstrip.
test("a frame with no time is placed at zero rather than NaN", () => {
    const frames = parseSnapshotJson('{"frames":[{"path":"b.png","time":"x"},{"path":"a.png","time":1}]}');
    assert.deepEqual(frames.map((f) => f.timeMs), [0, 1000]);
    assert.ok(frames.every((f) => Number.isFinite(f.timeMs)));
});

// ── restorePlayerShape ──────────────────────────────────────────────────
// The document these tests start from is the exact shape the bad ordering
// left in the bucket: no runtime tag, and a GSAP src pointing at a vendored
// file that was never uploaded.

const playerDoc = `<hyperframes-player src="index.html"></hyperframes-player>
<script src="https://cdn.example.net/design-player/0.9.39/player.js"></script>`;

const brokenDoc = `<!doctype html><html><head>
    <script src="assets/vendor/gsap-3.15.0.min.js"></script>
  </head><body><div id="a"></div></body></html>`;

test("restorePlayerShape puts the runtime back and returns GSAP to the CDN", () => {
    const out = restorePlayerShape(brokenDoc, playerDoc);
    assert.match(out, /<script src="https:\/\/cdn\.example\.net\/design-player\/0\.9\.39\/runtime\.js"><\/script>/);
    assert.match(out, /src="https:\/\/cdn\.example\.net\/design-player\/0\.9\.39\/gsap-3\.15\.0\.min\.js"/);
    assert.equal(out.includes("assets/vendor/gsap"), false);
});

test("restorePlayerShape loads the runtime before GSAP, as the Go writer does", () => {
    const out = restorePlayerShape(brokenDoc, playerDoc);
    assert.ok(out.indexOf("runtime.js") < out.indexOf("gsap-3.15.0"));
});

test("restorePlayerShape takes the asset version from the project's own player.html", () => {
    const out = restorePlayerShape(brokenDoc, playerDoc.replace("0.9.39", "0.8.1"));
    assert.ok(out.includes("/design-player/0.8.1/runtime.js"));
});

test("restorePlayerShape leaves an already player-shaped document alone", () => {
    const good = `<!doctype html><html><head>
    <script src="https://cdn.example.net/design-player/0.9.39/runtime.js"></script>
    <script src="https://cdn.example.net/design-player/0.9.39/gsap-3.15.0.min.js"></script>
  </head><body></body></html>`;
    assert.equal(restorePlayerShape(good, playerDoc), good);
});

test("restorePlayerShape does nothing when player.html is missing or silent", () => {
    assert.equal(restorePlayerShape(brokenDoc, undefined), brokenDoc);
    assert.equal(restorePlayerShape(brokenDoc, "<html>no script here</html>"), brokenDoc);
});

test("restorePlayerShape round-trips with the render-only mutations", () => {
    // What the bucket gets, run back through what the CLI gets.
    const healed = restorePlayerShape(brokenDoc, playerDoc);
    const forRender = patchGsapTag(stripPlayerRuntime(healed), "index.html");
    assert.equal(forRender.includes("runtime.js"), false);
    assert.ok(forRender.includes('src="assets/vendor/gsap-3.15.0.min.js"'));
});

test("restorePlayerShape reaches a nested document's ../ GSAP src", () => {
    const nested = `<head><script src="../../assets/vendor/gsap-3.15.0.min.js"></script></head>`;
    assert.ok(
        restorePlayerShape(nested, playerDoc).includes(
            'src="https://cdn.example.net/design-player/0.9.39/gsap-3.15.0.min.js"'
        )
    );
});

// ── Findings as lines a rewrite can act on ────────────────────────────────
//
// The authoring job writes a refused film again with these in the prompt, so
// each line has to stand on its own: a project is several documents, and a
// rewrite told "contrast is 2.83:1" without being told where has to guess
// which scene.

test("describeFinding keeps the file the gate named", () => {
    assert.equal(
        describeFinding({ severity: "error", message: "Contrast is 2.83:1; WCAG AA requires 3:1.", sourceFile: "index.html" }),
        "index.html: Contrast is 2.83:1; WCAG AA requires 3:1."
    );
});

test("describeFinding is the message alone when the gate named no file", () => {
    assert.equal(
        describeFinding({ severity: "error", message: "Two text blocks overlap." }),
        "Two text blocks overlap."
    );
});

test("describeFinding does not leave a dangling separator", () => {
    // A blank sourceFile is not a file. "  : message" in a numbered prompt
    // list reads as a path the model then looks for.
    assert.equal(
        describeFinding({ severity: "error", message: "  Contrast is 2.83:1.  ", sourceFile: "   " }),
        "Contrast is 2.83:1."
    );
});

// A finding is read by a person in the app AND put in the prompt that rewrites
// the film. The project lives in an mkdtemp directory, so an absolute path
// names a directory that no longer exists on a machine the model has never
// seen.

test("relativeToProject strips the worker's scratch directory", () => {
    assert.equal(
        relativeToProject("/tmp/hfp-abc-zMPJsX/index.html", "/tmp/hfp-abc-zMPJsX"),
        "index.html"
    );
    // With or without the trailing slash on the project dir.
    assert.equal(
        relativeToProject("/tmp/hfp-abc/scenes/hook.html", "/tmp/hfp-abc/"),
        "scenes/hook.html"
    );
});

test("relativeToProject leaves a path it does not recognise alone", () => {
    // Truncating this to a basename would collide with the project's own
    // index.html and point a rewrite at the wrong document.
    assert.equal(
        relativeToProject("/var/task/index.html", "/tmp/hfp-abc"),
        "/var/task/index.html"
    );
    // A path that merely shares a prefix is not inside the project.
    assert.equal(
        relativeToProject("/tmp/hfp-abc-other/index.html", "/tmp/hfp-abc"),
        "/tmp/hfp-abc-other/index.html"
    );
    assert.equal(relativeToProject(undefined, "/tmp/hfp-abc"), undefined);
    assert.equal(relativeToProject("index.html", "/tmp/hfp-abc"), "index.html");
});

// ── A writable HOME, and only where it is cleaned up ──────────────────────
// Lambda sets HOME=/home/sbx_user1051, which does not exist; everything the
// CLI caches under $HOME then fails, and the font-cache rescan is most of why
// a cold `check` measured >45 s against ~11.5 s warm. The repair is deliberately
// narrow: only a caller that supplies homeDir — and therefore cleans it up —
// gets it, because hyperframesEnv() is also render_image's default and a shared
// /tmp directory would persist for a warm container's whole life on a 2 GB
// volume. These two tests are the fence around that.

test("a caller that supplies no scratchDir keeps the HOME and TMPDIR it had", () => {
    const env = hyperframesEnv();
    assert.equal(env.HOME, process.env.HOME, "the render path's HOME must not be rewritten");
    assert.equal(env.TMPDIR, process.env.TMPDIR, "nor its temp root");
});

test("a supplied scratchDir redirects HOME and ALL THREE temp variables", async () => {
    const parent = await mkdtemp(join(tmpdir(), "hf-scratch-test-"));
    // Deliberately absent: the CLI does not mkdir -p either of these, so paths
    // only passed through would fail to write exactly as Lambda's HOME does.
    const scratch = join(parent, ".hf-scratch");
    const env = hyperframesEnv({ scratchDir: scratch });

    assert.equal(env.HOME, join(scratch, "home"));
    // All three, because os.tmpdir() reads TMPDIR, TMP and TEMP in that order
    // and stops at the first set — a stale TMP would send half the CLI's temp
    // files back to the shared /tmp, which is the ENOSPC this prevents.
    assert.equal(env.TMPDIR, join(scratch, "tmp"));
    assert.equal(env.TMP, join(scratch, "tmp"));
    assert.equal(env.TEMP, join(scratch, "tmp"));

    for (const dir of [env.HOME, env.TMPDIR]) {
        const info = await stat(dir as string);
        assert.ok(info.isDirectory(), `${dir} must exist by the time the CLI runs`);
    }
    // And both live under the one directory the caller deletes, which is the
    // property that makes the whole arrangement correct.
    assert.ok((env.HOME as string).startsWith(parent));
    assert.ok((env.TMPDIR as string).startsWith(parent));
});

test("an unusable scratchDir leaves HOME and TMPDIR alone rather than guessing", () => {
    // Under a regular file, so mkdir cannot succeed.
    const env = hyperframesEnv({ scratchDir: "/etc/passwd/nope" });
    assert.equal(env.HOME, process.env.HOME);
    assert.equal(env.TMPDIR, process.env.TMPDIR);
    assert.equal(env.TMP, process.env.TMP);
});

// ── The GPU probe, and why the render path must not inherit this ──────────
// The probe is a throwaway Chrome launched before every browser pass. In
// Lambda it crashes, and the kernel dumps every process of the dead browser
// to the temp root — 313 MB of `core.chrome.*` per `check` call, measured on
// dev. Forcing the mode skips the probe; doing it to EVERY caller would change
// a paid render's GPU in Fargate to fix a Lambda problem.

test("a gpuMode is passed to the CLI as its own override variable", () => {
    const env = hyperframesEnv({ gpuMode: "software" });
    assert.equal(env.PRODUCER_BROWSER_GPU_MODE, "software");
});

test("a caller that names no gpuMode leaves the CLI to probe, as renders do", () => {
    const env = hyperframesEnv();
    assert.equal(
        env.PRODUCER_BROWSER_GPU_MODE,
        undefined,
        "render_image and media.ts must keep the GPU they would have chosen"
    );
});

// --- the gate's verdict -----------------------------------------------------
//
// A contrast ratio is measured at a handful of instants chosen by dividing the
// duration. Text that fades in over video is semi-transparent for part of its
// life, so a sample landing inside the fade measures it against whatever is
// behind it. The film that prompted these tests reported 1.53:1 for a lower
// third whose settled colours are 3.71:1, and re-running the SAME project with
// --at-transitions — which only moves the sample times — reported nothing at
// all. So contrast advises; it does not refuse.

const contrastError = {
    severity: "error",
    message: "Contrast is 1.53:1; WCAG AA requires 3:1.",
    code: "contrast_aa_failure",
    sourceFile: "index.html",
};
const realError = {
    severity: "error",
    message: "<audio id=\"bgm\"> has src but no data-start",
    code: "audio_missing_start",
    sourceFile: "index.html",
};

test("a contrast failure no longer refuses the render", () => {
    const out = decideGate([contrastError], false);
    assert.equal(out.ok, true);
    assert.equal(out.errors.length, 0);
    assert.equal(out.problem, undefined);
});

test("a demoted contrast failure is carried as a warning, not discarded", () => {
    const out = decideGate([contrastError], false);
    assert.equal(out.warnings.length, 1);
    assert.match(out.warnings[0].message, /Contrast is 1\.53:1/);
});

test("an error that stops the film being drawn still refuses it", () => {
    const out = decideGate([realError], false);
    assert.equal(out.ok, false);
    assert.equal(out.errors.length, 1);
    assert.match(out.problem ?? "", /has src but no data-start/);
});

test("one real error alongside a contrast one still refuses, and names the real one", () => {
    const out = decideGate([contrastError, realError], false);
    assert.equal(out.ok, false);
    assert.equal(out.errors.length, 1);
    assert.match(out.problem ?? "", /has src but no data-start/);
    assert.equal(out.warnings.length, 1);
});

test("a report that is not ok with NO finding we can see still refuses", () => {
    // The guard against a gate that passes because a key moved: nothing was
    // demoted, so there is nothing to account for the CLI's own verdict.
    const out = decideGate([], false);
    assert.equal(out.ok, false);
});

test("a clean report passes", () => {
    const out = decideGate([{ severity: "warning", message: "a style note" }], true);
    assert.equal(out.ok, true);
    assert.equal(out.warnings.length, 1);
});

test("an error with no code is never treated as advisory", () => {
    // Codes are what distinguish advice from a blocker. A finding that
    // arrives without one is a blocker, so a renamed key fails closed.
    const out = decideGate([{ severity: "error", message: "Contrast is 1.53:1; WCAG AA requires 3:1." }], false);
    assert.equal(out.ok, false);
    assert.equal(out.errors.length, 1);
});

test("isAdvisoryFinding keys off the code, not the wording", () => {
    assert.equal(isAdvisoryFinding(contrastError), true);
    assert.equal(isAdvisoryFinding(realError), false);
    assert.equal(isAdvisoryFinding({ severity: "error", message: "contrast is bad" }), false);
});

// ── surfacedWarnings ──────────────────────────────────────────────────────

test("surfacedWarnings keeps the checker's order", () => {
    assert.deepEqual(surfacedWarnings(["first", "second", "third"]), [
        "first",
        "second",
        "third",
    ]);
});

test("surfacedWarnings collapses the same sentence reported twice", () => {
    // Two scenes each wanting a subcomposition produce one sentence twice,
    // with nothing in it to tell them apart.
    assert.deepEqual(
        surfacedWarnings([
            "This structure needs a subcomposition.",
            "This structure needs a subcomposition.",
        ]),
        ["This structure needs a subcomposition."]
    );
});

test("surfacedWarnings keeps two readings that differ, however slightly", () => {
    assert.equal(
        surfacedWarnings([
            "Contrast is 2.94:1; WCAG AA requires 3:1.",
            "Contrast is 1.33:1; WCAG AA requires 3:1.",
        ]).length,
        2
    );
});

test("surfacedWarnings drops blank lines rather than rendering an empty row", () => {
    assert.deepEqual(surfacedWarnings(["", "   ", "real"]), ["real"]);
});

test("surfacedWarnings trims, so one sentence spaced two ways is one line", () => {
    assert.deepEqual(surfacedWarnings(["  same  ", "same"]), ["same"]);
});

test("surfacedWarnings caps the list, so one bad film cannot bloat every poll", () => {
    const many = Array.from({ length: 40 }, (_, i) => `warning ${i}`);
    const out = surfacedWarnings(many);
    assert.equal(out.length, MAX_SURFACED_WARNINGS);
    assert.equal(out[0], "warning 0");
});

test("surfacedWarnings says nothing about a film with nothing wrong with it", () => {
    assert.deepEqual(surfacedWarnings([]), []);
});
