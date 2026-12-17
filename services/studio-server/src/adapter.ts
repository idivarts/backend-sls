import { mkdirSync } from "node:fs";
import path from "node:path";

import { lintHyperframeHtml, lintProject } from "@hyperframes/core/lint";
import { bundleToSingleHtml } from "@hyperframes/core/compiler";
import { PREVIEW_BUNDLE_OPTIONS, createProjectSignatureAsync } from "@hyperframes/studio-server";

import type { StudioServerConfig } from "./config.js";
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
export function createTrendlyAdapter(opts: {
    api: TrendlyApi;
    store: ProjectStore;
    config: StudioServerConfig;
}) {
    const { api, store, config } = opts;

    return {
        runtimeUrl: config.runtimeUrl,

        async listProjects() {
            const designs = await api.listDesigns();
            // Listing does NOT materialise. A brand with fifty designs would
            // otherwise download fifty films to draw a list, and Studio asks
            // for this list on every load.
            return designs.map((d) => ({
                id: toProjectId({ brandId: config.brandId, designId: d.id }),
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
            // One brand per server for now; a project id naming another is a
            // 404 rather than a silent read of someone else's film.
            if (ref.brandId !== config.brandId) return null;

            const design = await api.getDesign(ref.designId);
            if (!design) return null;

            const project = await store.ensure(ref.designId);
            if (!project) return null;

            return {
                id,
                dir: project.dir,
                title: design.name || "Untitled design",
            };
        },

        async bundle(projectDir: string, options?: Parameters<typeof bundleToSingleHtml>[1]) {
            try {
                return await bundleToSingleHtml(projectDir, {
                    ...PREVIEW_BUNDLE_OPTIONS,
                    ...(options ?? {}),
                });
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
