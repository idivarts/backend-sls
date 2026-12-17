import assert from "node:assert/strict";
import { test } from "node:test";

import { Hono } from "hono";

import { API_PREFIX, mountStudio, rerootRequest } from "./server.js";

/**
 * These cover one rule: upstream's app must never see the prefix this host
 * mounts it under.
 *
 * It matters because upstream reads `c.req.url` back. The sealed preview
 * frame loads `/projects/:id/preview/~<frame-token>`, and the middleware
 * that spends that token re-enters the app with a path it builds itself —
 * a path that cannot know about a prefix added outside. Mounted with
 * `app.route("/api", studio)`, which leaves `/api` in the URL, that
 * re-entry misses, the `~<token>` falls through to the plain file handler,
 * and a token is looked up as a file on disk. Every preview answered
 * `not found`, while every other route kept working — which is why it
 * survived a server-side check.
 */

/** Records the URL the mounted app is handed. */
function studioSpy() {
    const seen: string[] = [];
    return {
        seen,
        fetch(req: Request) {
            seen.push(new URL(req.url).pathname);
            return new Response("ok");
        },
    };
}

async function get(app: Hono, path: string): Promise<Response> {
    return app.fetch(new Request(`http://localhost${path}`));
}

test("the studio app is handed a path with no prefix on it", async () => {
    const app = new Hono();
    const studio = studioSpy();
    mountStudio(app, studio);

    await get(app, `${API_PREFIX}/projects`);
    await get(app, `${API_PREFIX}/fonts`);

    assert.deepEqual(studio.seen, ["/projects", "/fonts"]);
});

test("the sealed preview path survives the mount", async () => {
    const app = new Hono();
    const studio = studioSpy();
    mountStudio(app, studio);

    const token = "~OycWjexxTUb4hufA_vKlg7KMCknrmk7iNAeqIXtZZvg";
    await get(app, `${API_PREFIX}/projects/brand__design/preview/${token}/comp/index.html`);

    assert.deepEqual(studio.seen, [`/projects/brand__design/preview/${token}/comp/index.html`]);
});

test("the prefix on its own becomes the root", async () => {
    const app = new Hono();
    const studio = studioSpy();
    mountStudio(app, studio);

    await get(app, API_PREFIX);

    assert.deepEqual(studio.seen, ["/"]);
});

test("a path that merely starts with the prefix's letters is not rerooted", async () => {
    const app = new Hono();
    const studio = studioSpy();
    mountStudio(app, studio);

    const res = await get(app, "/apiary/projects");

    assert.equal(res.status, 404);
    assert.deepEqual(studio.seen, []);
});

test("rerooting keeps the query string, which carries the document and capture flags", () => {
    const out = rerootRequest(
        new Request(`http://localhost${API_PREFIX}/projects/x/preview/~t?hf-doc=index.html&t=8.389`),
    );

    const url = new URL(out.url);
    assert.equal(url.pathname, "/projects/x/preview/~t");
    assert.equal(url.searchParams.get("hf-doc"), "index.html");
    assert.equal(url.searchParams.get("t"), "8.389");
});

test("rerooting keeps the method and body, so writes still write", async () => {
    const out = rerootRequest(
        new Request(`http://localhost${API_PREFIX}/projects/x/files/index.html`, {
            method: "PUT",
            headers: { "content-type": "text/html" },
            body: "<html></html>",
        }),
    );

    assert.equal(new URL(out.url).pathname, "/projects/x/files/index.html");
    assert.equal(out.method, "PUT");
    assert.equal(out.headers.get("content-type"), "text/html");
    assert.equal(await out.text(), "<html></html>");
});
