/**
 * One render job, start to finish: read the revision, drive the browser, upload
 * the output, write the result back.
 *
 * Both entrypoints (the image Lambda and the video Batch task) call this, so
 * there is one definition of what rendering means — the same mistake the old
 * code avoided by sharing `useDesignRender` between the Studio and the Media
 * Stage, kept here.
 *
 * ── Every video goes through the composition path ────────────────────────────
 * A "video" job renders a design, exactly as it always has, but it reaches the
 * renderer as a ONE-CLIP COMPOSITION derived from that design in memory. The
 * timeline is the only primitive; a design is a clip source.
 *
 * That is deliberately not two paths kept alive side by side. A one-clip
 * composition delegates back to renderVideo unchanged, so the bytes of every
 * video the product has ever made are unaffected, while nothing has to know
 * whether a content has a timeline yet. Nothing is migrated and no document is
 * written for it.
 */
import { closeBrowser, getBrowser } from "./browser";
import { config } from "./config";
import { extractFrame } from "./frame";
import { ingestVideo } from "./ingest";
import { captureSlides } from "./image";
import { loadDesign } from "./page";
import { upload } from "./s3";
import {
    failIngest,
    getDesignV3,
    markDesignV3Failed,
    markDesignV3Started,
    markDesignV3PreviewFailed,
    markDesignV3PreviewIncomplete,
    setDesignV3CheckWarnings,
    setDesignV3PreviewFrames,
    setDesignV3PreviewProgress,
    setDesignV3Progress,
    setDesignV3Result,
    setDesignV3Exports,
    setDesignV3PartialExports,
    getRevision,
    recordFrameAsset,
    setIngest,
} from "./firestore";
import { renderFailed, renderSucceeded } from "./metrics";
import { makeThumbnail } from "./thumbnail";
import { previewDesignV3, renderDesignV3 } from "./design-v3";
import { exportDesignV3, posterExportUrl, primaryExportUrl, shortExportReason } from "./design-exports";
import { normalizeDesignKind } from "./exports-plan";
import { describeFinding, surfacedWarnings } from "./hyperframes";
import type { RenderJob, RenderTarget } from "./types";
import { compositionFromDesign, measureComposition } from "../../../shared-libs/design/composition-runtime";
import {
    composeStackHtml,
    parseSceneHtmlRef,
    studioToComposition,
} from "../../../shared-libs/design/studio-runtime";

/**
 * Turn a thrown error into something worth showing a brand manager. Anything
 * unrecognised stays generic — a stack trace in the UI helps nobody, and the
 * real detail is already in CloudWatch.
 */
function userFacing(err: unknown): string {
    const msg = err instanceof Error ? err.message : String(err);
    if (/could not fetch (music|voiceover)/i.test(msg)) {
        return "We couldn't load the soundtrack for this video. Check the audio, then try again.";
    }
    if (/could not fetch (image|clip)_/i.test(msg)) {
        return "We couldn't load one of the clips in this timeline. Check its media, then try again.";
    }
    // The composition validator's messages are written FOR the user — "This
    // generated clip hasn't finished yet", "A footage clip needs a url" — so
    // they are passed through rather than flattened into the generic line.
    if (/^(A |An |This |The |Overlay |Placed |Frame rate|Speed|Duplicate|Unknown|Transparent)/.test(msg)) {
        return msg;
    }
    if (/ffmpeg/i.test(msg)) {
        return "Something went wrong while encoding the video. Please try again.";
    }
    if (/timeout|Timeout/.test(msg)) {
        return "This design took too long to render. Try simplifying it, or try again.";
    }
    return "Something went wrong while rendering this design. Please try again.";
}

/**
 * Enforce config.jobTimeoutMs — the "hard ceiling on a single job" that was
 * declared and then never applied to anything, which is how a render sat at 69%
 * indefinitely instead of failing.
 *
 * A rejected promise alone would not be enough: the work behind it keeps
 * running, and on a warm Lambda the next invocation would inherit a wedged
 * Chromium. So the browser is torn down on the way out, which also unblocks
 * whatever CDP call was hanging and lets the real error surface.
 */
async function withJobTimeout<T>(work: Promise<T>, revisionId: string): Promise<T> {
    let timer: NodeJS.Timeout | undefined;
    const ceiling = new Promise<never>((_, reject) => {
        timer = setTimeout(() => {
            console.error(`[render] ${revisionId} hit the ${config.jobTimeoutMs}ms job ceiling — tearing down`);
            void closeBrowser();
            reject(new Error(`render timeout after ${config.jobTimeoutMs}ms`));
        }, config.jobTimeoutMs);
        timer.unref?.();
    });
    try {
        return await Promise.race([work, ceiling]);
    } finally {
        if (timer) clearTimeout(timer);
    }
}

export async function runJob(job: RenderJob): Promise<void> {
    // ── Four job types, and none of them is content-scoped ──────────────
    //
    // There used to be three more — `design`, `composition` and `studio` —
    // and they are why this function had a two-layer shape: they reported
    // into a document under a CONTENT (brands/{b}/contents/{c}/…), so a
    // `jobTarget()` was built up front and a `runJobInner` wrapped them to
    // mark that target failed. v3 had to be intercepted before all of it,
    // because a film has no contentId and falling through wrote failures to
    // brands/{b}/contents//designs/{id} — an invalid path, so the error
    // handler threw and the real reason was lost.
    //
    // All three are retired with v2. What is left reports into its own
    // document and marks its own failures, so the wrapper has nothing to
    // wrap and the interception has nothing to intercept.
    if (job.docType === "hfdesign") {
        await runHyperframesDesignJob(job);
        return;
    }
    if (job.docType === "hfpreview") {
        await runHyperframesPreviewJob(job);
        return;
    }
    if (job.docType === "ingest") {
        await runMediaJob(job, () => runIngestJob(job));
        return;
    }
    if (job.docType === "frame") {
        await runMediaJob(job, () => runFrameJob(job));
        return;
    }
    // Not a default-to-something: an unknown type is a deploy skew (a newer
    // producer, an older worker), and guessing which job was meant would
    // spend real compute on the wrong one.
    throw new Error(`render: unknown job type ${job.docType}`);
}

/**
 * The ceiling and the metric, for the two jobs that have neither of their own.
 *
 * ⚠️ BOTH OF THESE WERE INHERITED, and that is why this function exists. The
 * v2 job types reported into a document under a content, so they shared a
 * `runJobInner` that wrapped everything in `withJobTimeout` and emitted
 * `renderFailed` from one catch. Ingest and frame rode along inside it.
 * Deleting the v2 types took the wrapper with them and would have quietly
 * taken the ceiling and the metric off these two as well.
 *
 * The ceiling matters most for ingest: an ffmpeg read of a large or
 * slow-serving source can hang, and without this it runs until Batch or
 * Lambda kills it from outside — which skips the teardown that unwedges a
 * warm browser. The metric matters because these fail in a way the user only
 * sees one asset at a time; without it a systemic failure never shows as a
 * spike.
 *
 * It deliberately does NOT mark a document. `runIngestJob` reports through
 * `failIngest`, and a frame job has no document of its own — the old shared
 * catch marked one anyway, writing a failure to
 * `brands/{b}/contents/{c}/designs/{mediaId}` with a media id where a design
 * revision belonged.
 */
async function runMediaJob(job: RenderJob, work: () => Promise<void>): Promise<void> {
    const startedAt = Date.now();
    try {
        await withJobTimeout(work(), job.revisionId);
    } catch (err) {
        renderFailed({
            docType: job.docType,
            durationMs: Date.now() - startedAt,
            revisionId: job.revisionId,
            reason: err instanceof Error ? err.message : String(err),
        });
        throw err;
    }
}

/**
 * Cut one frame out of a video and file it as media.
 *
 * No render target and no status document: a frame job is not a render of
 * anything, it produces a new asset. Which is why a failure here only logs and
 * rethrows — there is no half-finished document to mark, and Batch's retry is
 * the right handler for a transient download.
 */
async function runFrameJob(job: RenderJob): Promise<void> {
    const sourceMediaId = job.revisionId;
    const url = job.sourceUrl ?? "";
    if (!sourceMediaId || !url) throw new Error("a frame job needs a media id and a url");

    const frame = await extractFrame(url, job.atMs ?? -1);
    const uploaded = await upload(frame.bytes, "png", "image/png");
    const mediaId = await recordFrameAsset(job.brandId, {
        url: uploaded,
        sizeBytes: frame.bytes.length,
        width: frame.width,
        height: frame.height,
        sourceMediaId,
        atMs: frame.atMs,
        sourceDurationMs: frame.sourceDurationMs,
    });
    console.log(
        `[frame] ${sourceMediaId} @${frame.atMs}ms of ${frame.sourceDurationMs}ms -> ${mediaId}`
    );
}

async function runIngestJob(job: RenderJob): Promise<void> {
    const assetId = job.revisionId;
    const url = job.sourceUrl ?? "";
    if (!assetId || !url) throw new Error("an ingest job needs an asset id and a url");

    try {
        const out = await ingestVideo(url, job.brandId);
        await setIngest(job.brandId, assetId, out);
        console.log(
            `[ingest] ${assetId}: ${out.durationMs}ms ${out.width}x${out.height} ` +
                `@${out.fps}fps audio=${out.hasAudio} frames=${out.sampleFrameUrls.length}`
        );
    } catch (err) {
        const reason = err instanceof Error ? err.message : String(err);
        console.error(`[ingest] ${assetId} failed:`, reason);
        await failIngest(job.brandId, assetId, reason).catch(() => undefined);
        throw err;
    }
}


/**
 * Render a Design Studio v3 design.
 *
 * Its own function rather than a branch inside runJobInner, because it shares
 * none of that path's assumptions: no content, no revision, no composition,
 * and a different document to write status to. The only thing it borrows is
 * the job timeout.
 */
async function runHyperframesDesignJob(job: RenderJob): Promise<void> {
    const designId = job.designId ?? job.revisionId;
    if (!job.brandId || !designId) {
        throw new Error("hfdesign job needs brandId and designId");
    }

    const startedAt = Date.now();
    // ⚠️ The catch must not overwrite a reason onCheckFailed already wrote.
    // That hook records the design's REAL problem and then the operation
    // throws, so the catch used to replace it with "Something went wrong
    // while rendering this design" — handing the user the useless half of a
    // message we already had, for the one failure they can act on.
    let reasonWritten = false;
    try {
        const design = await getDesignV3(job.brandId, designId);
        if (!design) throw new Error(`design ${designId} not found`);

        // A duplicate queue delivery must not render — or charge — twice.
        if (!job.force && design.renderUrl && design.renderStatus === "done") {
            console.log(`[render] hfdesign ${designId} already rendered; skipping`);
            return;
        }

        await markDesignV3Started(job.brandId, designId, job.jobId);

        const hooks = {
            onProgress: (f: number) => setDesignV3Progress(job.brandId, designId, f),
            // Written before the throw so the user sees the design's
            // actual problem rather than a generic render failure.
            onCheckFailed: async (problem: string) => {
                reasonWritten = true;
                await markDesignV3Failed(job.brandId, designId, problem);
            },
        };
        const base = {
            brandId: job.brandId,
            designId,
            projectPrefix: design.projectPrefix,
            quality: job.quality,
            force: job.force,
            creditCeiling: job.creditCeiling,
        };

        // ── A design is no longer always a film ─────────────────────────
        //
        // The kind comes off the DESIGN, never off the job, for the same
        // reason the content id does: a job is a request to export, and what
        // the design IS can change between queuing one and running it.
        //
        // ⚠️ Anything that is not "still" or "slides" is a film, including an
        // absent kind — every design made before the field existed — and
        // including a value this build does not recognise. That fallback is
        // what keeps a client ahead of this worker from turning somebody's
        // film into a failed export.
        const kind = normalizeDesignKind(design.kind);
        let bytes = 0;
        let warnings: string[] = [];

        if (kind === "film") {
            const result = await withJobTimeout(renderDesignV3(base, hooks), designId);
            warnings = result.warnings;
            bytes = result.bytes;

            // Before the result, so the film never appears finished with its
            // notes still missing. `renderUrl` is what the app reads as "there
            // is a film to look at", and the moment it lands the user is
            // looking.
            await setDesignV3CheckWarnings(
                job.brandId,
                designId,
                design.projectPrefix,
                surfacedWarnings(warnings)
            );
            await setDesignV3Result(job.brandId, designId, result.url, undefined, design.contentId);
            renderSucceeded({
                docType: "hfdesign",
                durationMs: Date.now() - startedAt,
                revisionId: designId,
                outputs: 1,
                bytes,
            });
        } else {
            const result = await withJobTimeout(
                exportDesignV3(
                    { ...base, kind, scenes: design.scenes, durationMs: design.durationMs },
                    hooks
                ),
                designId
            );
            warnings = result.warnings;
            bytes = result.bytes;
            if (result.dropped.length > 0) {
                // Named rather than counted, and surfaced with the gate's own
                // warnings so the user reads it in the app rather than in
                // CloudWatch. Instagram takes ten children and ignores the
                // rest in silence, so a user whose eleventh slide never
                // publishes would otherwise have nothing to go on.
                warnings = [
                    ...warnings,
                    `Only the first 10 slides are exported; ${result.dropped.join(", ")} were left out.`,
                ];
            }
            await setDesignV3CheckWarnings(
                job.brandId,
                designId,
                design.projectPrefix,
                surfacedWarnings(warnings)
            );
            if (result.failed.length > 0) {
                // A SHORT export. The files before the failure are real and
                // already in the bucket — they are written, the design is
                // marked failed, and the post is deliberately left alone.
                // Returning here rather than throwing is the whole fix: the
                // catch below would mark the design failed and lose every
                // landed file, which is what used to happen.
                // ⚠️ THE REFUND IS LATE ON THIS PATH, AND THAT IS NOT CLOSED.
                //
                // The partial-refund machinery lives in Go, behind a manager
                // session this worker does not have — and the only caller of
                // the partial endpoint is the DESKTOP, whose exports are never
                // charged. So a cloud carousel charged 1,858 that fails on
                // slide 4 keeps the charge: the design is left `failed` with
                // its debt intact, and the next Export press claims the WHOLE
                // debt before charging again (handlers.go RenderDesign), which
                // over-refunds in the user's favour because they keep the
                // slides that did land.
                //
                // Nobody is short-changed who retries. A user who reads "the
                // other 3 are ready", decides three cards are enough and never
                // presses Export again stays charged in full for half a
                // carousel. Closing it properly means a Go-side sweep that
                // reads `renderStatus: failed` WITH exports and apportions —
                // the indices it would need are written below. Its own ticket.
                const reason = shortExportReason(result.exports.length, result.failed);
                await setDesignV3PartialExports(job.brandId, designId, result.exports, reason);
                renderFailed({
                    docType: "hfdesign",
                    durationMs: Date.now() - startedAt,
                    revisionId: designId,
                    reason,
                });
                console.log(
                    `[render] hfdesign ${designId} exported ${result.exports.length} of ` +
                        `${result.exports.length + result.failed.length} file(s); ${reason}`
                );
                for (const warning of warnings) {
                    console.log(`[render] hfdesign ${designId} warning: ${warning}`);
                }
                return;
            }
            await setDesignV3Exports(job.brandId, designId, result.exports, {
                contentId: design.contentId,
                primaryUrl: primaryExportUrl(result.exports),
                posterUrl: posterExportUrl(result.exports),
                durationMs: design.durationMs,
                width: design.format?.width,
                height: design.format?.height,
            });
            renderSucceeded({
                docType: "hfdesign",
                durationMs: Date.now() - startedAt,
                revisionId: designId,
                // The real file count, so a ten-slide carousel is not metered
                // as one render — the cost dashboard reads this.
                outputs: result.exports.length,
                bytes,
            });
            console.log(
                `[render] hfdesign ${designId} exported ${result.exports.length} file(s) as a ${kind}`
            );
        }
        for (const warning of warnings) {
            console.log(`[render] hfdesign ${designId} warning: ${warning}`);
        }
        console.log(`[render] hfdesign ${designId} done in ${Date.now() - startedAt}ms`);
    } catch (err) {
        console.error(`[render] hfdesign ${designId} failed:`, err);
        renderFailed({
            docType: "hfdesign",
            durationMs: Date.now() - startedAt,
            revisionId: designId,
            reason: err instanceof Error ? err.message : String(err),
        });
        if (!reasonWritten) {
            await markDesignV3Failed(job.brandId, designId, userFacing(err)).catch(() => undefined);
        }
        throw err;
    }
}

/**
 * Still frames across a v3 design, so the user can see it before paying to
 * render it.
 *
 * Deliberately a sibling of runHyperframesDesignJob rather than a flag on it.
 * The two write different fields and must be allowed to overlap: someone who
 * looks at a filmstrip and then presses Render should not have the preview
 * they are still reading cancel the render, or the other way round.
 *
 * It does NOT check for an existing filmstrip the way the render checks for an
 * existing file. A preview is asked for precisely because the design changed,
 * and re-capturing six frames is cheap — the render's skip exists to avoid
 * charging twice, and this charges nothing.
 */
async function runHyperframesPreviewJob(job: RenderJob): Promise<void> {
    const designId = job.designId ?? job.revisionId;
    if (!job.brandId || !designId) {
        throw new Error("hfpreview job needs brandId and designId");
    }

    const startedAt = Date.now();
    // Same rule as the render job: a check failure already wrote the reason.
    let reasonWritten = false;
    // Media the film asked for and did not get. Held until the frames are
    // stored, so the status it writes is the last word rather than one the
    // frame write overwrites.
    let mediaProblems: string[] = [];
    try {
        const design = await getDesignV3(job.brandId, designId);
        if (!design) throw new Error(`design ${designId} not found`);

        const result = await withJobTimeout(
            previewDesignV3(
                {
                    brandId: job.brandId,
                    designId,
                    projectPrefix: design.projectPrefix,
                    creditCeiling: job.creditCeiling,
                },
                {
                    onProgress: (f) => setDesignV3PreviewProgress(job.brandId, designId, f),
                    // The design's real problem, not a generic failure — and
                    // it is the same `check` the render runs, so a preview
                    // that fails here tells the user what the render would
                    // have told them AFTER taking their tokens.
                    onCheckFailed: async (problem, findings) => {
                        reasonWritten = true;
                        await markDesignV3PreviewFailed(
                            job.brandId,
                            designId,
                            problem,
                            findings.map(describeFinding)
                        );
                    },
                    // The film is fine; something it asked for could not be
                    // made. Written AFTER the frames below, so what was made
                    // is still there to look at — recorded here only.
                    onMediaMissing: async (problems) => {
                        mediaProblems = problems;
                    },
                }
            ),
            designId
        );

        // The preview runs the SAME gate as the render, on the same revision,
        // so its warnings are the same warnings — and they arrive before the
        // user has paid for anything, which is when they are worth most.
        await setDesignV3CheckWarnings(
            job.brandId,
            designId,
            design.projectPrefix,
            surfacedWarnings(result.warnings)
        );

        await setDesignV3PreviewFrames(job.brandId, designId, result.frames);
        // ⚠️ After the frames, deliberately. setDesignV3PreviewFrames marks
        // the preparation done, so a status written before it is erased —
        // which is how a refused voiceover came to look like a finished
        // film in the first place.
        await markDesignV3PreviewIncomplete(job.brandId, designId, mediaProblems);
        renderSucceeded({
            docType: "hfpreview",
            durationMs: Date.now() - startedAt,
            revisionId: designId,
            outputs: result.frames.length,
            bytes: 0,
        });
        console.log(
            `[render] hfpreview ${designId} captured ${result.frames.length} frames in ${Date.now() - startedAt}ms`
        );
    } catch (err) {
        console.error(`[render] hfpreview ${designId} failed:`, err);
        renderFailed({
            docType: "hfpreview",
            durationMs: Date.now() - startedAt,
            revisionId: designId,
            reason: err instanceof Error ? err.message : String(err),
        });
        if (!reasonWritten) {
            await markDesignV3PreviewFailed(job.brandId, designId, userFacing(err)).catch(() => undefined);
        }
        throw err;
    }
}
