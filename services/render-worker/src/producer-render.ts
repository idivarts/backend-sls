/**
 * Rendering through `@hyperframes/producer`, in process, instead of shelling
 * the `hyperframes` CLI.
 *
 * ── Why swap a path that works ────────────────────────────────────────────
 * Phase 0 of the studio rebuild established that the CLI renders correctly:
 * 0.9.39 and 0.10.46 produced the same multi-scene film at SSIM 0.999927, and
 * no failure was ever reproduced. So this is not a bug fix. It is a move onto
 * upstream's programmable seam, so that the invocation layer between Trendly
 * and the engine is theirs and not ours.
 *
 * ── What is deliberately NOT changed ──────────────────────────────────────
 * The quality aliases and the default frame rate are copied from the CLI
 * exactly, because an engine swap that also changes the output is a swap
 * nobody can verify. See QUALITY_ALIASES and compositionFps below: both cite
 * the CLI source they match.
 */
import { stat } from "node:fs/promises";

import { createRenderJob, executeRenderJob, resolveConfig, type RenderJob } from "@hyperframes/producer";
import { parseFps } from "@hyperframes/core";

import { findElements } from "./html-edit";
import { resolvePlaywrightChromium } from "./hyperframes";

/** Trendly's quality words, which are the CLI's. */
export type RenderQuality = "draft" | "looks" | "delivery";

/**
 * The CLI's own table, copied verbatim from its `QUALITY_ALIASES`
 * (`src/commands/render/plan.ts`):
 *
 *     draft:    { quality: "draft" }
 *     looks:    { quality: "standard", crf: 16 }
 *     delivery: { quality: "high" }
 *
 * `looks` is NOT `standard`. It is `standard` with an explicit CRF of 16, and
 * dropping that would silently change the bitrate of every `looks` render.
 */
const QUALITY_ALIASES: Record<RenderQuality, { quality: "draft" | "standard" | "high"; crf?: number }> = {
    draft: { quality: "draft" },
    looks: { quality: "standard", crf: 16 },
    delivery: { quality: "high" },
};

/** What the CLI falls back to when a composition declares no rate. */
export const DEFAULT_FPS = 30;

/**
 * The wall-time budget for one render.
 *
 * The same 20 minutes `renderProject` gave the CLI. Without it the engine's
 * ETA guard is disabled (`maxRenderMs` absent or 0 means no guard), so a
 * render that wedges runs until the task itself is killed — on a worker whose
 * job is already charged, that is a user waiting on a film that will never
 * arrive rather than a failure they can retry.
 */
export const DEFAULT_RENDER_TIMEOUT_MS = 20 * 60_000;

/**
 * The composition's declared frame rate, or null.
 *
 * Matches the CLI's `readCompositionFps`: the root composition is the element
 * carrying `data-root="true"` among those with a `data-composition-id`, or
 * else the first of them, and the rate is its `data-fps`.
 *
 * No Trendly document declares one today, so in practice this returns null and
 * the render runs at DEFAULT_FPS — which is exactly what the CLI does now.
 * It is read anyway so that a document which DOES declare a rate renders at
 * that rate under both engines rather than only under the old one.
 */
export function compositionFps(html: string): string | null {
    const compositions = findElements(html, (el) => el.attrs["data-composition-id"] !== undefined);
    if (compositions.length === 0) return null;
    const root = compositions.find((el) => el.attrs["data-root"] === "true") ?? compositions[0];
    const raw = root.attrs["data-fps"]?.trim();
    return raw ? raw : null;
}

/** Resolve the rate to render at, preferring the document's own. */
export function resolveFps(html: string | undefined): string {
    if (html === undefined) return String(DEFAULT_FPS);
    const declared = compositionFps(html);
    if (declared !== null && parseFps(declared).ok) return declared;
    return String(DEFAULT_FPS);
}


/**
 * The engine config for a render, with the browser pinned.
 *
 * ── Why this is not optional ──────────────────────────────────────────────
 * The CLI found a browser because `hyperframesEnv` handed one to the child
 * process in HYPERFRAMES_BROWSER_PATH. Nothing does that for code running IN
 * this process, and the engine's own discovery fails on our image: it wants a
 * chrome-headless-shell from chrome-for-testing, which publishes no
 * linux-arm64 build, and our worker is Graviton. The first producer render on
 * dev died exactly there — "[BrowserManager] No verified browser to render
 * with" — after compiling and processing audio successfully.
 *
 * `resolveHeadlessShellPath` checks `config.chromePath` before anything else,
 * so naming it here settles it. The path comes from the same
 * `resolvePlaywrightChromium` the CLI path uses, so both engines render with
 * one browser.
 *
 * Everything else still comes from the environment: `resolveConfig` reads it
 * and these overrides are laid on top, rather than a hand-built config that
 * would silently drop every other PRODUCER_* setting the image sets.
 */
function engineConfig(): ReturnType<typeof resolveConfig> | undefined {
    const chromePath = resolvePlaywrightChromium();
    // No override when it cannot be resolved: the engine's own discovery is a
    // better answer than a path we know is wrong, and it reports clearly.
    return chromePath ? resolveConfig({ chromePath }) : undefined;
}

export interface ProducerRenderOptions {
    quality?: RenderQuality;
    /** The entry document's source, read for its declared frame rate. */
    entryHtml?: string;
    /** Wall-time budget for the whole render. */
    timeoutMs?: number;
    /** Called with a fraction in [0,1] as the engine reports progress. */
    onProgress?: (fraction: number) => void | Promise<void>;
    abortSignal?: AbortSignal;
}

export interface ProducerRenderResult {
    outputPath: string;
    fps: string;
    quality: "draft" | "standard" | "high";
}

/**
 * Render `projectDir` to `outputPath`.
 *
 * Throws on anything that would leave an unusable file, including the case the
 * CLI path already guarded: an engine that reports success and writes nothing.
 * An empty MP4 reaching a content document looks to the user exactly like a
 * successful render, which is the failure worth being loud about.
 */
export async function renderProjectWithProducer(
    projectDir: string,
    outputPath: string,
    opts: ProducerRenderOptions = {},
): Promise<ProducerRenderResult> {
    const alias = QUALITY_ALIASES[opts.quality ?? "delivery"];
    const fps = resolveFps(opts.entryHtml);
    const parsed = parseFps(fps);
    if (!parsed.ok) {
        // resolveFps only returns a rate it has already parsed, so this is
        // unreachable — but an unchecked `.value` here would be a silent NaN
        // frame rate rather than a thrown error.
        throw new Error(`producer render: could not parse a frame rate from "${fps}"`);
    }

    const job = createRenderJob({
        // The exact rational, not the string: `FpsInput` is `number | Fps`,
        // and the engine passes the rational straight to FFmpeg's `-r` so a
        // decimal round-trip never happens.
        fps: parsed.value,
        quality: alias.quality,
        ...(alias.crf !== undefined ? { crf: alias.crf } : {}),
        ...((): { producerConfig?: ReturnType<typeof resolveConfig> } => {
            const cfg = engineConfig();
            return cfg ? { producerConfig: cfg } : {};
        })(),
        maxRenderMs: opts.timeoutMs ?? DEFAULT_RENDER_TIMEOUT_MS,
    });

    await executeRenderJob(
        job,
        projectDir,
        outputPath,
        opts.onProgress
            ? // The engine's sink reports a message per stage against the job,
              // not a fraction. The job carries its own progress, so the
              // fraction is read off that rather than parsed out of the text.
              //
              // `job.progress` is a PERCENT: the orchestrator stores
              // `Math.max(0, Math.min(100, Math.round(progress)))`. Treating
              // it as a fraction would report 1% as finished.
              async (j: RenderJob) => {
                  if (!Number.isFinite(j.progress)) return;
                  await opts.onProgress?.(Math.max(0, Math.min(1, j.progress / 100)));
              }
            : undefined,
        opts.abortSignal,
    );

    const info = await stat(outputPath).catch(() => null);
    if (!info || info.size === 0) {
        throw new Error("producer render produced no output file");
    }

    return { outputPath, fps, quality: alias.quality };
}
