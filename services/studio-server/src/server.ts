import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

import { serve } from "@hono/node-server";
import { Hono } from "hono";
import { createStudioApi } from "@hyperframes/studio-server";

import { loadConfig } from "./config.js";
import { createTrendlyAdapter } from "./adapter.js";
import { ProjectStore } from "./project-store.js";
import { TrendlyApi } from "./trendly-api.js";

/**
 * Trendly's studio-server.
 *
 * The whole HTTP surface is `createStudioApi`'s — every route Studio talks
 * to is upstream's, unchanged. What Trendly supplies is the adapter beneath
 * it, and nothing else. If this file ever grows routes of its own, that is
 * the signal that something has been reimplemented which should have been
 * configured.
 */
/** Where the studio client expects this server's API to live. */
export const API_PREFIX = "/api";

/**
 * The runtime the studio injects into a preview, from the player package
 * pinned to the engine's own version.
 *
 * Read once and held: it is 860 KB and a preview reload should not pay for
 * reading it off disk again.
 */
let runtimeCache: Buffer | undefined;
function readRuntime(): Buffer {
    if (!runtimeCache) {
        // Resolved through the package's "." export and then walked to the
        // file, because `hyperframe.runtime.iife.js` is not itself in the
        // package's `exports` map and cannot be resolved by name.
        const entry = fileURLToPath(import.meta.resolve("@hyperframes/player"));
        runtimeCache = readFileSync(path.join(path.dirname(entry), "hyperframe.runtime.iife.js"));
    }
    return runtimeCache;
}

/**
 * The same request with the `API_PREFIX` mount prefix taken off the path, so
 * the studio app sees the URL it was written for. Everything else — method,
 * headers, body, signal — is carried across untouched.
 */
export function rerootRequest(req: Request): Request {
    const url = new URL(req.url);
    url.pathname = url.pathname.slice(API_PREFIX.length) || "/";
    return new Request(url, req);
}

/**
 * Hand everything under `API_PREFIX` to the studio app, rerooted.
 *
 * Exported so the contract can be tested without standing up an adapter:
 * what upstream must never see is its own prefix.
 */
export function mountStudio(app: Hono, studio: { fetch: (req: Request) => Response | Promise<Response> }): void {
    app.all(API_PREFIX, (c) => studio.fetch(rerootRequest(c.req.raw)));
    app.all(`${API_PREFIX}/*`, (c) => studio.fetch(rerootRequest(c.req.raw)));
}

/** The path part of a runtime URL, which is what a route can match. */
function runtimeRoute(runtimeUrl: string): string {
    try {
        return new URL(runtimeUrl, "http://localhost").pathname;
    } catch {
        return "/api/__hyperframes/runtime.js";
    }
}

export function buildServer() {
    const config = loadConfig();
    const api = new TrendlyApi(config.apiBase, config.brandId, config.token);
    const store = new ProjectStore(api, config.workRoot);
    const adapter = createTrendlyAdapter({ api, store, config });
    // No cast. `StudioApiAdapter` is not exported for a third-party adapter
    // to name, but it is still CHECKED here structurally — which is the
    // point. An earlier draft cast this to `never` and so switched off every
    // check at the one call site that joins our code to upstream's.
    const studio = createStudioApi(adapter);

    const app = new Hono();

    // ── The preview runtime ──────────────────────────────────────────────
    // Upstream injects `<script data-hyperframes-preview-runtime src=...>`
    // into every preview document, from `adapter.runtimeUrl`. That URL is the
    // HOST's to serve, and until now it pointed at a path nothing answered —
    // so the studio's own preview runtime 404'd on every load and the frame
    // ran on whatever the stored document happened to carry.
    //
    // Served here rather than proxied to a CDN because it has to match the
    // engine exactly: `@hyperframes/player` is pinned to the same version as
    // the renderer's CLI, so the film the studio scrubs is the film the
    // renderer makes.
    app.get(runtimeRoute(config.runtimeUrl), (c) =>
        c.body(readRuntime(), 200, {
            "content-type": "text/javascript; charset=utf-8",
            // Immutable: the path is version-scoped by the package pin, and a
            // preview that re-downloads 860 KB per reload is a slow preview.
            "cache-control": "public, max-age=31536000, immutable",
        }),
    );

    // The studio client calls `/api/projects/...`, `/api/fonts`, and so on,
    // while `createStudioApi` returns those routes at the root. The obvious
    // join, `app.route("/api", studio)`, matches them — Hono strips the
    // prefix when it dispatches — but it leaves `/api` in `c.req.url`, and
    // upstream reads that URL back.
    //
    // That breaks the sealed preview specifically. The frame loads
    // `/api/projects/:id/preview/~<frame-token>` — the token from
    // `/projects/:id/frame-token`, not the `preview-ticket` pair, which is a
    // different mechanism — and the middleware that spends it re-enters the
    // studio app with a path it builds itself, which cannot know about a
    // prefix the host added. The re-entry misses, the `~<token>` segment
    // falls through to the plain file handler, and a token is looked up as a
    // file on disk: `not found`, on every preview.
    //
    // `StudioApiOptions` has no base-path setting, so upstream's app expects
    // to own the root of its origin. Strip the prefix from the request
    // itself and hand the studio app a URL it would have served unmounted.
    mountStudio(app, studio);

    return { app, config, adapter };
}

const isMain = process.argv[1] !== undefined && import.meta.url === pathToFileURL(process.argv[1]).href;
if (isMain) {
    const { app, config, adapter } = buildServer();
    const server = serve({ fetch: app.fetch, port: config.port }, (info) => {
        console.log(`[studio-server] listening on ${info.port}, brand ${config.brandId}`);
        console.log(`[studio-server] reading Trendly at ${config.apiBase}`);
    });

    // A push waiting when this process goes away is an edit the user made and
    // will not find again — the directory it lives in is temporary. So the
    // last thing this does is finish carrying them back.
    let closing = false;
    for (const signal of ["SIGINT", "SIGTERM"] as const) {
        process.on(signal, () => {
            if (closing) return;
            closing = true;
            server.close();
            adapter
                .flushWritebacks()
                .catch((err: unknown) => {
                    console.error(`[studio-server] a pending edit could not be carried back: ${String(err)}`);
                })
                .finally(() => process.exit(0));
        });
    }
}
