import assert from "node:assert/strict";
import { test } from "node:test";

import { DEFAULT_FPS, compositionFps, resolveFps } from "./producer-render";

const ROOT = (attrs: string) => `<!doctype html><html><body><div id="root" ${attrs}></div></body></html>`;

test("a composition that declares no rate reads as null", () => {
    assert.equal(compositionFps(ROOT('data-composition-id="main" data-duration="15"')), null);
});

test("the declared rate is read off the composition", () => {
    assert.equal(compositionFps(ROOT('data-composition-id="main" data-fps="24"')), "24");
});

test("whitespace around a declared rate is not part of it", () => {
    assert.equal(compositionFps(ROOT('data-composition-id="main" data-fps="  60 "')), "60");
});

test("an empty rate is absent, not an empty string", () => {
    assert.equal(compositionFps(ROOT('data-composition-id="main" data-fps=""')), null);
});

test("the root composition wins over the first one in the document", () => {
    // Matches the CLI's readCompositionFps: data-root="true" is preferred
    // even when another composition appears earlier.
    const html =
        '<!doctype html><html><body>' +
        '<div data-composition-id="intro" data-fps="12"></div>' +
        '<div data-composition-id="main" data-root="true" data-fps="48"></div>' +
        "</body></html>";
    assert.equal(compositionFps(html), "48");
});

test("with no root flag the first composition is used", () => {
    const html =
        '<!doctype html><html><body>' +
        '<div data-composition-id="intro" data-fps="12"></div>' +
        '<div data-composition-id="main" data-fps="48"></div>' +
        "</body></html>";
    assert.equal(compositionFps(html), "12");
});

test("an element without a composition id is not a composition", () => {
    assert.equal(compositionFps(ROOT('data-fps="24"')), null);
});

test("a document with no composition at all reads as null", () => {
    assert.equal(compositionFps("<!doctype html><html><body><p>hi</p></body></html>"), null);
});

test("resolveFps falls back to the CLI's default when nothing is declared", () => {
    assert.equal(resolveFps(ROOT('data-composition-id="main"')), String(DEFAULT_FPS));
    assert.equal(resolveFps(undefined), String(DEFAULT_FPS));
});

test("resolveFps honours a declared rate", () => {
    assert.equal(resolveFps(ROOT('data-composition-id="main" data-fps="24"')), "24");
});

test("a declared rate that cannot be parsed falls back rather than throwing", () => {
    // The CLI does the same: parseFps(declared).ok gates the override.
    assert.equal(resolveFps(ROOT('data-composition-id="main" data-fps="banana"')), String(DEFAULT_FPS));
    assert.equal(resolveFps(ROOT('data-composition-id="main" data-fps="0"')), String(DEFAULT_FPS));
    assert.equal(resolveFps(ROOT('data-composition-id="main" data-fps="-30"')), String(DEFAULT_FPS));
});

test("a rational rate is carried through, not rounded", () => {
    assert.equal(resolveFps(ROOT('data-composition-id="main" data-fps="30000/1001"')), "30000/1001");
});

// ── The browser the engine renders with ──────────────────────────────────
//
// The first producer render on dev failed with "[BrowserManager] No verified
// browser to render with": the engine's own discovery wants a
// chrome-headless-shell from chrome-for-testing, which has no linux-arm64
// build, and the worker is Graviton. resolveHeadlessShellPath consults
// config.chromePath before anything else, so the config must carry it.

test("a named chrome path survives resolveConfig and reaches the engine", async () => {
    const { resolveConfig } = await import("@hyperframes/producer");
    const cfg = resolveConfig({ chromePath: "/ms-playwright/chromium-1234/chrome-linux/chrome" });
    assert.equal(cfg.chromePath, "/ms-playwright/chromium-1234/chrome-linux/chrome");
});

test("resolveConfig still fills the rest of the config from the environment", async () => {
    const { resolveConfig } = await import("@hyperframes/producer");
    const cfg = resolveConfig({ chromePath: "/somewhere/chrome" });
    // The override must not be a hand-built config that drops everything else.
    assert.equal(typeof cfg.quality, "string");
    assert.ok(cfg.fps, "fps is still populated");
    assert.equal(typeof cfg.browserTimeout, "number");
});

test("the worker resolves one browser for both engines", async () => {
    // Same function the CLI path uses, so the two cannot diverge. On a machine
    // with no Playwright Chromium it returns undefined, which is a valid
    // answer: the engine is then left to its own discovery.
    const { resolvePlaywrightChromium } = await import("./hyperframes");
    const p = resolvePlaywrightChromium();
    assert.ok(p === undefined || (typeof p === "string" && p.length > 0));
});
