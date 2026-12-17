import { mkdirSync } from "node:fs";
import { readFile } from "node:fs/promises";
import path from "node:path";

import { lintHyperframeHtml, lintProject } from "@hyperframes/core/lint";
import { bundleToSingleHtml } from "@hyperframes/core/compiler";
import { PREVIEW_BUNDLE_OPTIONS, createProjectSignatureAsync } from "@hyperframes/studio-server";

import type { StudioServerConfig } from "./config.js";
import { createDocumentWriteback, DOCUMENT_PATH, type DocumentWriteback } from "./document-writeback.js";
import { parseProjectId, toProjectId } from "./project-id.js";
import type { ProjectStore } from "./project-store.js";
import type { TrendlyApi } from "./trendly-api.js";

/**
 * The Trendly `StudioApiAdapter`.
 *
 * It is deliberately thin. Bundling, linting and signing a project are
 * upstream's own functions, called here unchanged — the adapter's whole job
 * is to answer "which projects exist" and "where is this one's directory",
 * and to get those answers through the Go API rather than from a disk or a
 * database it has no business touching.
 *
 * Anything this file reimplements is a place where Trendly's editor could
 * come to disagree with HyperFrames' own, so there should be as little of it
 * as possible.
 */
/**
 * The app's own player runtime tag, as `pkg/hfproject` writes it into every
 * stored index.html.
 *
 * It has to stay in storage: the native app plays the film by loading that
 * document directly, and the v3 studio stays on native. But it must not
 * reach a studio preview, because upstream injects ITS OWN runtime there —
 * two runtimes on one page is a second global clobbering the first, which is
 * the blank-player bug `player.go` is mostly about.
 *
 * The same expression lives in `services/render-worker/src/hyperframes.ts`,
 * which strips it before a render for the same reason. Duplicated rather
 * than shared because that service is CommonJS and this one is ESM with its
 * own dependency tree; the duplication is held honest by a test that pins
 * the exact tag form, not by this comment.
 */
const PLAYER_RUNTIME_TAG =
    /[ \t]*<script[^>]+src=["'][^"']*\/design-player\/[^"']*runtime\.js["'][^>]*>\s*<\/script>\s*\n?/gi;

/** Take the app's player runtime out of a document bound for a preview. */
export function stripPlayerRuntime(html: string): string {
    return html.replace(PLAYER_RUNTIME_TAG, "");
}

export function createTrendlyAdapter(opts: {
    api: TrendlyApi;
    store: ProjectStore;
    config: StudioServerConfig;
}) {
    const { api, store, config } = opts;

    // ── Carrying edits back ──────────────────────────────────────────────
    // The studio writes to `project.dir` through upstream's own routes, and
    // `StudioApiAdapter` has no write hook. Without this, every edit lands in
    // a temporary directory and is lost. See document-writeback.ts.
    const writebacks = new Map<string, DocumentWriteback>();
    const designForDir = new Map<string, string>();
    /** The revision whose document we have already seeded, per design. */
    const seeded = new Map<string, string>();

    const writebackFor = (designId: string): DocumentWriteback => {
        let w = writebacks.get(designId);
        if (!w) {
            w = createDocumentWriteback(api, designId, (prefix) => {
                // The directory the studio is editing in IS this new
                // revision. Saying so keeps the store from re-materialising
                // and deleting it on the very next request.
                store.adoptPrefix(designId, prefix);
            });
            w.on("writeback:error", (e) => {
                // Logged, not thrown. A studio write must not fail because
                // the push back to Trendly did — the document is still on
                // screen and still the user's.
                console.error(
                    `[writeback] design ${e.designId}: ${e.error.message}` +
                        (e.retryable ? " (ours — may work next time)" : " (the document was refused)"),
                );
            });
            writebacks.set(designId, w);
        }
        return w;
    };

    return {
        /** Waits for every pending push. Tests and shutdown. */
        async flushWritebacks() {
            await Promise.all([...writebacks.values()].map((w) => w.flush()));
        },

        runtimeUrl: config.runtimeUrl,

        async listProjects() {
            const designs = await api.listDesigns();
            // Listing does NOT materialise. A brand with fifty designs would
            // otherwise download fifty films to draw a list, and Studio asks
            // for this list on every load.
            return designs.map((d) => ({
                id: toProjectId({ brandId: api.brandId(), designId: d.id }),
                // The real directory when this process has already opened the
                // design, and a placeholder when it has not. `dir` is only
                // meaningful after `resolveProject`, but a listing that named
                // a path which does not exist for a project sitting
                // materialised on this very disk would be wrong for no reason.
                dir: store.cached(d.id)?.dir ?? path.join(config.workRoot, `${d.id}-unopened`),
                title: d.name || "Untitled design",
            }));
        },

        async resolveProject(id: string) {
            const ref = parseProjectId(id);
            if (!ref) return null;
            // A project id naming a brand other than this request's is a 404
            // rather than a silent read of someone else's film.
            //
            // This is defence in depth, not the access check. The authority
            // is the Go guard, which `getDesign` below goes through under the
            // caller's own token: a caller who forged a project id for a
            // brand they may not see gets a 403 from Go even if this passes.
            if (ref.brandId !== api.brandId()) return null;

            const design = await api.getDesign(ref.designId);
            if (!design) return null;

            const project = await store.ensure(ref.designId);
            if (!project) return null;

            designForDir.set(project.dir, ref.designId);

            // ── Seed ONCE per revision, not on every resolve ──────────────
            // Upstream resolves the project on every non-GET request, in the
            // same middleware that then invalidates the signature. Re-seeding
            // here each time read the studio's brand-new edit off disk and
            // recorded it as "what Trendly already has" — so the push that
            // followed saw no change and nothing was ever carried back. The
            // feature was completely dead, and only the test that resolved
            // before invalidating the way upstream does caught it.
            //
            // Keyed on the prefix so a revision that genuinely changed
            // underneath us — someone else's restore, which re-downloads —
            // re-seeds, while an ordinary resolve does not.
            if (seeded.get(ref.designId) !== project.prefix) {
                try {
                    const onDisk = await readFile(path.join(project.dir, DOCUMENT_PATH), "utf8");
                    writebackFor(ref.designId).markKnown(onDisk);
                } catch {
                    // A design whose film has never been written has no
                    // document to seed, and the first real write is a genuine
                    // change.
                }
                seeded.set(ref.designId, project.prefix);
            }

            return {
                id,
                dir: project.dir,
                title: design.name || "Untitled design",
            };
        },

        async bundle(projectDir: string, options?: Parameters<typeof bundleToSingleHtml>[1]) {
            try {
                const html = await bundleToSingleHtml(projectDir, {
                    ...PREVIEW_BUNDLE_OPTIONS,
                    ...(options ?? {}),
                });
                // Upstream injects its own runtime into the preview, so the
                // app's has to come out or they fight. GSAP is left alone:
                // the composition's script needs the global, the tag
                // resolves, and upstream carries a fallback loader anyway.
                return html === null ? null : stripPlayerRuntime(html);
            } catch {
                // The route treats null as "no bundle", which is the right
                // answer for a project that has nothing in it yet — a real
                // state here, since a design exists before its film is
                // written.
                return null;
            }
        },

        async lint(html: string, opts?: { filePath?: string; isSubComposition?: boolean }) {
            return lintHyperframeHtml(html, opts);
        },

        async lintProject(projectDir: string, signal?: AbortSignal) {
            void signal;
            return lintProject(projectDir);
        },

        async getProjectSignature(projectDir: string) {
            return createProjectSignatureAsync(projectDir);
        },

        /**
         * Upstream calls this after EVERY non-GET request on a project, from
         * a middleware named `forgetSignatureAfterWrite`. That makes it the
         * one place this service can learn that the studio changed the film,
         * so it is also where the change is carried back to Trendly.
         *
         * Deliberately fire-and-forget, because upstream's signature is
         * `(dir) => void`: the push runs on its own and reports failures as
         * events. `flushWritebacks()` is how a caller waits for it.
         */
        invalidateProjectSignature(projectDir: string) {
            const designId = designForDir.get(projectDir);
            if (!designId) return;
            void writebackFor(designId).onProjectChanged(projectDir);
        },

        rendersDir(project: { dir: string }) {
            const dir = path.join(project.dir, ".renders");
            mkdirSync(dir, { recursive: true });
            return dir;
        },

        startRender(): never {
            // Phase 5 owns this, and it does not belong here even then: a
            // render charges the org's wallet, and that gate lives in the Go
            // API where the wallet is. This service will ask Trendly to
            // render rather than rendering by itself.
            throw new Error(
                "rendering is not served by the studio adapter; POST the design's render route instead",
            );
        },
    };
}
