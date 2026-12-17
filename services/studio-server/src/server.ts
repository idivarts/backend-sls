import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

import { serve } from "@hono/node-server";
import { Hono } from "hono";
import { createStudioApi } from "@hyperframes/studio-server";

import { loadConfig } from "./config.js";
import { createTrendlyAdapter } from "./adapter.js";
import { withCaller, type RequestCaller } from "./request-context.js";
import { ProjectStore } from "./project-store.js";
import { TrendlyApi, TrendlyApiError } from "./trendly-api.js";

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

/** The header the SPA puts the signed-in user's Firebase ID token in. */
export const AUTH_HEADER = "authorization";
/** The header the SPA names the active brand in. */
export const BRAND_HEADER = "x-trendly-brand";

/**
 * The caller of this request, from its headers.
 *
 * Returns undefined when the request carries no bearer token, which is not
 * an error: a laptop run has none and falls back to the env credential. What
 * it must never do is INVENT one — a request with no token must not inherit
 * another request's.
 */
export function callerFromHeaders(headers: {
    get(name: string): string | null;
}): RequestCaller | undefined {
    const auth = headers.get(AUTH_HEADER) ?? "";
    const m = /^Bearer\s+(.+)$/i.exec(auth.trim());
    if (!m) return undefined;
    const token = m[1].trim();
    if (!token) return undefined;
    const brand = headers.get(BRAND_HEADER)?.trim();
    return brand ? { token, brandId: brand } : { token };
}

/**
 * What the client is told when a Trendly call fails.
 *
 * Two jobs. First, carry the real status: without this every expired token
 * is a 500, which tells the SPA nothing — it cannot tell "sign in again"
 * from "the studio is broken", and an ordinary expiry pages whoever watches
 * 5xx. Second, say nothing more than the status.
 *
 * The Go body is NOT passed through. A 403 from the brand guard reads
 * `projects/trendly-9ab99/databases/(default)/documents/brands/<brand>/members/<uid>`
 * — the project, the database and the user's id, none of which the browser
 * needs and all of which it would then hold.
 *
 * KNOWN LIMIT, measured rather than assumed: this does not reach most
 * upstream routes. `createStudioApi` catches whatever the adapter throws
 * inside its own handlers and answers 500 itself, so `app.onError` never
 * sees it — verified on a live server, where a request bearing a token the
 * Go guard refuses still returns 500 rather than 403. What this does cover
 * is this host's own routes, and any upstream error that does propagate.
 * The request is refused correctly either way; it is the status the client
 * is shown that is wrong. The common case, a request with no usable token
 * at all, is refused in the middleware below before upstream can flatten
 * it.
 */
export function studioErrorResponse(err: unknown): { status: number; body: { error: string } } {
    const status = err instanceof TrendlyApiError ? err.status : 500;
    switch (status) {
        case 400:
            return { status: 400, body: { error: "bad_request" } };
        case 401:
            return { status: 401, body: { error: "unauthenticated" } };
        case 403:
            return { status: 403, body: { error: "forbidden" } };
        case 404:
            return { status: 404, body: { error: "not_found" } };
        default:
            // Anything else is ours to own, and is logged server-side.
            return { status: 502, body: { error: "upstream_failed" } };
    }
}

/**
 * Requests whose authorization is in the URL, not in a header.
 *
 * The sealed preview frame is loaded as an iframe `src` and pulls its
 * runtime with a `<script src>`. Neither is a fetch, so NEITHER CARRIES AN
 * `Authorization` HEADER — browsers only send one where code sets it. That
 * is exactly why upstream mints a frame-token and puts it in the path: for
 * those requests the token in the URL is the credential, and upstream spends
 * it itself.
 *
 * Gating them behind a bearer header answers 401 to the whole preview
 * mechanism while every other route keeps working — measured, not guessed:
 * before this exemption, `runtime.js` and `preview/~<token>` both returned
 * 401 on a server with no env fallback. It is the same shape as the Phase 4
 * mount bug, and it would present the same way, as a preview that never
 * loads and a server whose own checks all pass.
 */
export function isUrlAuthorizedRoute(pathname: string, runtimeUrl: string): boolean {
    // The player runtime is a public, version-pinned static asset — the same
    // bytes for every caller, and nothing of anyone's in it.
    if (pathname === runtimeRoute(runtimeUrl)) return true;
    // Everything the sealed frame loads: the document and its assets.
    return /^\/api\/projects\/[^/]+\/preview(\/|$)/.test(pathname);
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

    // ── Who is asking ────────────────────────────────────────────────────
    // Outermost, so every route below — upstream's included — runs inside
    // this request's caller. `createStudioApi` gives the adapter no request
    // context (`resolveProject(id)` and nothing else), so this is how the
    // caller reaches the API client: an AsyncLocalStorage, not a field on
    // the client, because a field is wrong the moment two requests overlap.
    const hasFallbackCredential = Boolean(config.token);

    app.use("*", async (c, next) => {
        const caller = callerFromHeaders(c.req.raw.headers);

        // A request with no usable token does not reach upstream at all.
        //
        // Not only to save the trip: upstream catches whatever our adapter
        // throws inside its OWN handlers and answers 500, so an expired
        // session would otherwise read as "the studio is broken" — the SPA
        // could not tell it from a real fault, and every ordinary expiry
        // would land in the 5xx that someone gets paged for. Refusing here,
        // before upstream, is the only place the real status survives.
        //
        // `hasFallbackCredential` is what keeps a laptop run working, where
        // there is no signed-in user and the env credential stands in.
        if (
            !caller &&
            !hasFallbackCredential &&
            !isUrlAuthorizedRoute(new URL(c.req.raw.url).pathname, config.runtimeUrl)
        ) {
            return c.json({ error: "unauthenticated" }, 401);
        }

        if (!caller) return next();
        return withCaller(caller, next);
    });

    // Covers this host's own routes. Upstream's it mostly does NOT: see the
    // measured limit on `studioErrorResponse`.
    app.onError((err, c) => {
        const { status, body } = studioErrorResponse(err);
        if (status >= 500) console.error("[studio-server]", err);
        return c.json(body, status as 400 | 401 | 403 | 404 | 502);
    });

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
