import assert from "node:assert/strict";
import { test } from "node:test";

import { AUTH_HEADER, BRAND_HEADER, callerFromHeaders, isUrlAuthorizedRoute, studioErrorResponse } from "./server.js";
import { callerFingerprint, currentCaller, withCaller } from "./request-context.js";
import { TrendlyApi, TrendlyApiError } from "./trendly-api.js";

/**
 * These cover the rule that replaced the one-token-per-process shape: the
 * caller of a request is read off that request, and nothing shared outlives
 * it.
 *
 * The failure they exist to stop is the quiet one — a request with no token
 * of its own picking up the previous request's, or two concurrent callers
 * seeing each other's brand. Both look like a working studio right up to the
 * point where one brand reads another's films.
 */

function headers(init: Record<string, string>): { get(name: string): string | null } {
    return new Headers(init);
}

// ── Reading the caller off a request ──────────────────────────────────────

test("a bearer token is read from the Authorization header", () => {
    const caller = callerFromHeaders(headers({ [AUTH_HEADER]: "Bearer abc.def.ghi" }));
    assert.deepEqual(caller, { token: "abc.def.ghi" });
});

test("the scheme is matched case-insensitively, as HTTP allows", () => {
    assert.deepEqual(callerFromHeaders(headers({ [AUTH_HEADER]: "bearer tok" })), { token: "tok" });
    assert.deepEqual(callerFromHeaders(headers({ [AUTH_HEADER]: "BEARER tok" })), { token: "tok" });
});

test("the brand rides alongside the token when the client names one", () => {
    const caller = callerFromHeaders(
        headers({ [AUTH_HEADER]: "Bearer tok", [BRAND_HEADER]: "brand_1" }),
    );
    assert.deepEqual(caller, { token: "tok", brandId: "brand_1" });
});

test("a request with no usable token yields no caller, rather than a blank one", () => {
    // Each of these must be undefined and NOT `{token: ""}`: an empty token
    // would be forwarded as `Bearer ` and read as an authenticated request.
    assert.equal(callerFromHeaders(headers({})), undefined);
    assert.equal(callerFromHeaders(headers({ [AUTH_HEADER]: "" })), undefined);
    assert.equal(callerFromHeaders(headers({ [AUTH_HEADER]: "Bearer" })), undefined);
    assert.equal(callerFromHeaders(headers({ [AUTH_HEADER]: "Bearer   " })), undefined);
    assert.equal(callerFromHeaders(headers({ [AUTH_HEADER]: "Basic dXNlcjpwdw==" })), undefined);
});

test("a brand header without a token does not make a caller", () => {
    // Otherwise an unauthenticated request could choose its own brand.
    assert.equal(callerFromHeaders(headers({ [BRAND_HEADER]: "brand_1" })), undefined);
});

// ── Keeping concurrent requests apart ─────────────────────────────────────

test("concurrent callers do not see each other", async () => {
    const seen: string[] = [];
    const slow = (name: string, ms: number) =>
        withCaller({ token: name }, async () => {
            await new Promise((r) => setTimeout(r, ms));
            seen.push(`${name}:${currentCaller()?.token}`);
        });

    // B starts second and finishes first — the case a mutable "current
    // caller" field gets wrong.
    await Promise.all([slow("A", 30), slow("B", 5)]);

    assert.deepEqual(seen.sort(), ["A:A", "B:B"]);
});

test("outside a request there is no caller", () => {
    assert.equal(currentCaller(), undefined);
});

// ── The fingerprint used to key per-caller state ──────────────────────────

test("the fingerprint separates callers and is stable for one", () => {
    const a = callerFingerprint({ token: "token-a" });
    const b = callerFingerprint({ token: "token-b" });
    assert.notEqual(a, b);
    assert.equal(a, callerFingerprint({ token: "token-a" }));
});

test("the fingerprint does not contain the token", () => {
    // It is used as a cache key and lands in a Map that outlives the request.
    const token = "super-secret-id-token";
    const fp = callerFingerprint({ token });
    assert.ok(!fp.includes(token));
    assert.ok(!token.includes(fp));
});

test("no caller fingerprints as the env fallback, distinctly", () => {
    assert.equal(callerFingerprint(undefined), "env");
    assert.notEqual(callerFingerprint({ token: "env" }), "env");
});

// ── Which brand the API client acts on ────────────────────────────────────

test("the request's brand wins over the configured fallback", () => {
    const api = new TrendlyApi("https://api.test", "fallback_brand", "fallback_token");
    withCaller({ token: "t", brandId: "request_brand" }, () => {
        assert.equal(api.brandId(), "request_brand");
    });
});

test("the fallback brand is used when a request names none", () => {
    const api = new TrendlyApi("https://api.test", "fallback_brand", "fallback_token");
    withCaller({ token: "t" }, () => {
        assert.equal(api.brandId(), "fallback_brand");
    });
    assert.equal(api.brandId(), "fallback_brand");
});

test("with neither a request brand nor a fallback, it refuses rather than guesses", () => {
    const api = new TrendlyApi("https://api.test");
    assert.throws(() => api.brandId(), /no brand on this request/);
    withCaller({ token: "t" }, () => {
        assert.throws(() => api.brandId(), /no brand on this request/);
    });
});

// ── What the client is told when a Trendly call fails ─────────────────────

test("a Trendly status is carried through, not flattened to 500", () => {
    const cases: Array<[number, number, string]> = [
        [400, 400, "bad_request"],
        [401, 401, "unauthenticated"],
        [403, 403, "forbidden"],
        [404, 404, "not_found"],
    ];
    for (const [upstream, expected, error] of cases) {
        const r = studioErrorResponse(new TrendlyApiError(upstream, "/x", "detail"));
        assert.equal(r.status, expected, `${upstream} should surface as ${expected}`);
        assert.deepEqual(r.body, { error });
    }
});

test("the upstream body is never passed to the client", () => {
    // A real 403 from the brand guard names the Firestore project, the
    // database and the user's uid. None of it belongs in a browser.
    const leaky =
        '{"error":"projects/trendly-9ab99/databases/(default)/documents/brands/b/members/UID123 not found"}';
    const r = studioErrorResponse(new TrendlyApiError(403, "/designs", leaky));
    const rendered = JSON.stringify(r.body);
    assert.ok(!rendered.includes("UID123"));
    assert.ok(!rendered.includes("trendly-9ab99"));
    assert.deepEqual(r.body, { error: "forbidden" });
});

test("anything unrecognised is ours to own, as a 502", () => {
    assert.equal(studioErrorResponse(new Error("boom")).status, 502);
    assert.equal(studioErrorResponse(new TrendlyApiError(500, "/x", "")).status, 502);
    assert.equal(studioErrorResponse(undefined).status, 502);
});

// ── Routes the browser reaches without a header ───────────────────────────

const RUNTIME = "/api/__hyperframes/runtime.js";

test("the preview runtime and sealed frame are not gated on a header", () => {
    // Neither is a fetch: a <script src> and an iframe src carry no
    // Authorization header, and upstream authorizes them by the frame-token
    // in the path instead.
    assert.equal(isUrlAuthorizedRoute(RUNTIME, RUNTIME), true);
    assert.equal(isUrlAuthorizedRoute("/api/projects/b__d/preview/~tok", RUNTIME), true);
    assert.equal(isUrlAuthorizedRoute("/api/projects/b__d/preview/.media/audio/bgm_001.wav", RUNTIME), true);
    assert.equal(isUrlAuthorizedRoute("/api/projects/b__d/preview", RUNTIME), true);
});

test("every other route still needs a caller", () => {
    // The exemption must not become a hole: anything that reads or writes a
    // project through the API is gated.
    for (const p of [
        "/api/projects",
        "/api/fonts",
        "/api/projects/b__d",
        "/api/projects/b__d/frame-token",
        "/api/projects/b__d/file?path=index.html",
        "/api/projects/b__d/selection",
        "/api/projects/b__d/previewing",
    ]) {
        assert.equal(isUrlAuthorizedRoute(p, RUNTIME), false, `${p} must stay gated`);
    }
});

test("the exemption cannot be reached by dressing a path up as a preview", () => {
    // `preview` has to be the segment after the project id, not anywhere.
    assert.equal(isUrlAuthorizedRoute("/api/preview/b__d", RUNTIME), false);
    assert.equal(isUrlAuthorizedRoute("/api/projects/preview", RUNTIME), false);
    assert.equal(isUrlAuthorizedRoute("/api/projects/b__d/document/preview", RUNTIME), false);
    assert.equal(isUrlAuthorizedRoute("/api/projects/b__d/previewer", RUNTIME), false);
});
