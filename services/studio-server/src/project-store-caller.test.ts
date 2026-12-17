import assert from "node:assert/strict";
import { createServer, type Server } from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";

import { ProjectStore } from "./project-store.js";
import { TrendlyApi } from "./trendly-api.js";
import { withCaller } from "./request-context.js";

/**
 * One rule: two different callers never share a materialisation.
 *
 * The store de-duplicates concurrent `ensure` calls so that an editor
 * opening a project — which fires many requests at once — downloads it once.
 * Keyed by design id alone, that dedupe becomes an authorization hole the
 * moment the token is per-request: the second caller receives the first
 * caller's directory, having never been through the Go guard itself. There
 * is no symptom. The studio works, and one brand can read another's film.
 */

const BRAND = "brand-caller";
const DESIGN = "design-caller";
const PREFIX = `attachments/${BRAND}/designs/${DESIGN}/rev-1`;
const INDEX = `<!doctype html><html><body><div data-composition-id="main" data-duration="1000"></div></body></html>`;

/** Every Authorization header the fake API was asked with, in order. */
let authSeen: string[] = [];
let server: Server;
let base: string;
let workRoot: string;

before(async () => {
    server = createServer((req, res) => {
        const url = new URL(req.url ?? "/", "http://localhost");
        authSeen.push(req.headers.authorization ?? "(none)");

        if (url.pathname === `/api/design/brands/${BRAND}/designs/${DESIGN}/project`) {
            res.writeHead(200, { "content-type": "application/json" });
            res.end(JSON.stringify({ prefix: PREFIX, files: ["index.html"] }));
            return;
        }
        if (url.pathname === `/api/design/brands/${BRAND}/designs/${DESIGN}/project/file`) {
            // Slow, so both callers are genuinely in flight together.
            setTimeout(() => {
                res.writeHead(200, { "content-type": "text/html" });
                res.end(INDEX);
            }, 40);
            return;
        }
        res.writeHead(404).end();
    });
    await new Promise<void>((r) => server.listen(0, r));
    const addr = server.address();
    base = `http://127.0.0.1:${typeof addr === "object" && addr ? addr.port : 0}`;
    workRoot = await mkdtemp(path.join(tmpdir(), "studio-caller-"));
});

after(async () => {
    await new Promise<void>((r) => server.close(() => r()));
    await rm(workRoot, { recursive: true, force: true });
});

test("two callers each get their own authorized fetch", async () => {
    authSeen = [];
    // No fallback credential: the request is the only source of auth, which
    // is the hosted shape.
    const api = new TrendlyApi(base, BRAND);
    const store = new ProjectStore(api, workRoot);

    const [a, b] = await Promise.all([
        withCaller({ token: "token-A", brandId: BRAND }, () => store.ensure(DESIGN)),
        withCaller({ token: "token-B", brandId: BRAND }, () => store.ensure(DESIGN)),
    ]);

    assert.ok(a, "caller A got a project");
    assert.ok(b, "caller B got a project");

    // The point of the test. Keyed by design id alone, B joins A's promise
    // and only ONE token ever reaches the API.
    assert.ok(
        authSeen.includes("Bearer token-A"),
        `A's token never reached the API: ${JSON.stringify(authSeen)}`,
    );
    assert.ok(
        authSeen.includes("Bearer token-B"),
        `B's token never reached the API — B rode on A's authorization: ${JSON.stringify(authSeen)}`,
    );
});

test("one caller's concurrent requests still de-duplicate", async () => {
    authSeen = [];
    const api = new TrendlyApi(base, BRAND);
    const store = new ProjectStore(api, workRoot);

    await Promise.all(
        Array.from({ length: 4 }, () =>
            withCaller({ token: "token-A", brandId: BRAND }, () => store.ensure(DESIGN)),
        ),
    );

    // The dedupe is why this exists at all: four simultaneous opens by one
    // user must not be four downloads. One manifest plus one file is the
    // whole cost of opening this project once.
    assert.equal(
        authSeen.length,
        2,
        `one caller's burst of 4 cost ${authSeen.length} API calls: ${JSON.stringify(authSeen)}`,
    );
});
