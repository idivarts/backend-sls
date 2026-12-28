/**
 * Export a design that is NOT a film: a photograph, or a carousel of slides.
 *
 * ── Why this is beside renderDesignV3 and not inside it ────────────────────
 * The two share the front half exactly — download the project, resolve its
 * media, vendor GSAP, pass `check` — and nothing of the back half. A film is
 * one `render` of the whole timeline through @hyperframes/producer, producing
 * one MP4 and one attachment. A carousel is up to ten artifacts, some of them
 * browser screenshots with no encode at all, in an order that IS the thing the
 * user sees, each landing as its own entry in `Design.Exports`.
 *
 * Folding that into renderDesignV3 would have put a three-way branch around
 * every line of a function that currently has none, on the one path every
 * design in the product takes. The film path here is untouched; a design
 * reaching this file is a design that could not have rendered before it.
 *
 * ── The two CLI calls, and why one of them cannot be the producer ──────────
 *   a still slide  →  `snapshot --at <scene end> --no-end --json`
 *   a motion slide →  `render --start <s> --end <e>`
 *
 * ⚠️ The range render goes through the CLI deliberately.
 * `@hyperframes/producer`'s createRenderJob takes a frame rate, a quality, a
 * credit ceiling and a timeout — there is no range in it. Asking the producer
 * for a slide would silently render the WHOLE film, so a six-slide carousel
 * would publish six copies of the complete film, each one a valid MP4. The
 * engine choice is therefore not a preference here and
 * DESIGN_RENDER_ENGINE does not apply.
 *
 * ── Why the stills are captured in ONE call ───────────────────────────────
 * `--at` takes a comma-separated list, so ten photographs cost one browser
 * launch and one project load instead of ten. On a ten-slide carousel that is
 * the difference between seconds and a minute and a half. The risk it buys —
 * that the frames come back not matching the instants asked for — is handled
 * by matchFramesToTimes, which reports what went unanswered so those few can
 * be captured on their own rather than published against the wrong slide.
 */
import { mkdir, mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { materialiseAndGate, type DesignV3Hooks, type DesignV3Job } from "./design-v3";
import {
    cappedPlan,
    gateInstantsMs,
    matchFramesToTimes,
    planExports,
    plannedDurationMs,
    type ExportType,
    type PlanScene,
    type PlannedExport,
} from "./exports-plan";
import { renderProject, snapshotProject } from "./hyperframes";
import { upload } from "./s3";

export interface DesignV3ExportJob extends DesignV3Job {
    /** "still" or "slides". A film does not come here. */
    kind: string;
    /** The design's top-level scenes, in whatever order the document holds. */
    scenes: PlanScene[];
    /** The root composition's length, for a still's snapshot instant. */
    durationMs: number;
}

/** One file this export produced and put in the bucket. */
export interface UploadedExport {
    index: number;
    type: ExportType;
    url: string;
    sceneId?: string;
    /** Set on a video only. Zero on an image is "not a duration". */
    durationMs?: number;
    bytes: number;
}

export interface DesignV3ExportResult {
    /** In publish order. The order IS the carousel. */
    exports: UploadedExport[];
    /** Every byte this export wrote, for the cost meter. */
    bytes: number;
    warnings: string[];
    /** Slides past the ten-child cap, by name, so the user can be told which. */
    dropped: string[];
    /**
     * The slides that did NOT render, in plan order, when the export stopped
     * short.
     *
     * ⚠️ Empty means a complete export. A non-empty list means `exports` holds
     * REAL, UPLOADED files for the slides before the failure — they must be
     * written, not discarded. Before this existed the loop let a slide's throw
     * unwind with the finished array in a local, so a 5-of-6 failure put five
     * files in the bucket, recorded none of them, and charged for all six.
     */
    failed: FailedSlide[];
}

/** One slide that did not render, named the way the user will read it. */
export interface FailedSlide {
    /** Publish order within the cut, 0-based — slide `index + 1` to a person. */
    index: number;
    /** The scene it came from, where the plan knows one. */
    sceneId: string;
    message: string;
}

/**
 * Where the per-item progress fraction sits.
 *
 * materialiseAndGate reports 0.1 when the gate passes (the film path's
 * convention), and the write-back waits at 0.95, so the items have 0.15..0.95
 * between them.
 *
 * ⚠️ PER ITEM, not one bar for the whole export. A ten-slide carousel is up to
 * ten renders; one bar sitting at 0% for four minutes reads as a hang, and the
 * user's next move is to press Export again — which is a second charge for the
 * same carousel.
 */
const PROGRESS_AFTER_GATE = 0.15;
const PROGRESS_BEFORE_WRITE = 0.95;

export async function exportDesignV3(
    job: DesignV3ExportJob,
    hooks: DesignV3Hooks = {}
): Promise<DesignV3ExportResult> {
    if (!job.brandId || !job.designId) throw new Error("exportDesignV3: brandId and designId are required");
    if (!job.projectPrefix) throw new Error("exportDesignV3: the design has no project to export");

    const workDir = await mkdtemp(join(tmpdir(), `hfx-${job.designId}-`));
    try {
        // The plan is computed BEFORE the gate, because the gate now needs it:
        // a design that publishes frames is checked at the frames it publishes,
        // not at nine midpoints that may land on none of them. It reads only
        // the kind, the scenes and the duration, so it needs no files.
        const { kept: plan, dropped } = cappedPlan(planExports(job.kind, job.scenes, job.durationMs));

        const { warnings, mediaProblems } = await materialiseAndGate(job, workDir, hooks, {
            atMs: gateInstantsMs(job.kind, job.scenes, job.durationMs),
        });
        if (mediaProblems.length > 0) await hooks.onMediaMissing?.(mediaProblems);
        await hooks.onProgress?.(PROGRESS_AFTER_GATE);

        if (plan.length === 0) {
            // planExports never returns an empty list — a slides design with no
            // scenes falls back to one still — so this is unreachable. Thrown
            // rather than returned empty because an empty export list would
            // mark the design rendered with no files on it, which reads as a
            // successful export of nothing.
            throw new Error("this design has nothing to export");
        }

        const stills = await captureStills(workDir, plan);

        const exports: UploadedExport[] = [];
        const failed: FailedSlide[] = [];
        let bytes = 0;
        for (let i = 0; i < plan.length; i++) {
            const item = plan[i];
            try {
                const one = item.type === "image"
                    ? await uploadStill(stills, item)
                    : await renderAndUploadSlide(workDir, job, item);
                exports.push(one);
                bytes += one.bytes;
                await hooks.onProgress?.(itemProgress(exports.length, plan.length));
            } catch (err) {
                // STOP at the first failure rather than carrying on, so the
                // slides that did not render are a CONTIGUOUS TAIL. A carousel
                // is read in order: "slides 4 to 6 did not render" is something
                // a person can act on, where "slides 2 and 5 did not" is a
                // carousel nobody can publish or reason about anyway. It also
                // keeps the refund arithmetic honest — the backend apportions
                // the charge over film nobody encoded, and a sparse list would
                // have it refund slides whose neighbours already cost money.
                failed.push({
                    index: item.index,
                    sceneId: item.sceneId ?? "",
                    message: err instanceof Error ? err.message : String(err),
                });
                for (const rest of plan.slice(i + 1)) {
                    failed.push({
                        index: rest.index,
                        sceneId: rest.sceneId ?? "",
                        message: "not attempted — an earlier slide failed",
                    });
                }
                break;
            }
        }

        await hooks.onProgress?.(PROGRESS_BEFORE_WRITE);
        return { exports, bytes, warnings, dropped, failed };
    } finally {
        // Batch tasks exit anyway, but a warm Lambda keeps /tmp between
        // invocations and a project with media in it is not small.
        await rm(workDir, { recursive: true, force: true }).catch(() => undefined);
    }
}

/**
 * What a short export says to the person who pressed Export.
 *
 * Named slides, never a count: "slides 4, 5 and 6 did not render" tells
 * somebody which cards to look at, where "3 slides failed" tells them only
 * that something is wrong. Slide numbers are 1-based here because the plan's
 * `index` is 0-based and nobody counts a carousel from zero.
 *
 * It also says what DID land, because the files are kept and the design is
 * marked failed — without that sentence "failed" reads as "nothing happened"
 * and the user re-exports from scratch rather than retrying.
 */
export function shortExportReason(landed: number, failed: FailedSlide[]): string {
    const slides = failed.map((f) => f.index + 1);
    const which = slides.length === 1
        ? `Slide ${slides[0]} did not render.`
        : `Slides ${slides.slice(0, -1).join(", ")} and ${slides[slides.length - 1]} did not render.`;
    const kept = landed === 0
        ? "Nothing was exported."
        : landed === 1
            ? "The other 1 is ready — try the export again."
            : `The other ${landed} are ready — try the export again.`;
    return `${which} ${kept}`;
}

/** The fraction after `done` of `total` items have landed. */
export function itemProgress(done: number, total: number): number {
    if (total <= 0) return PROGRESS_BEFORE_WRITE;
    const span = PROGRESS_BEFORE_WRITE - PROGRESS_AFTER_GATE;
    return PROGRESS_AFTER_GATE + (span * Math.min(done, total)) / total;
}

/**
 * Every still in the plan, captured and keyed by its index.
 *
 * One batched call, then one call per instant the batch did not answer. The
 * fallback is not belt-and-braces: the CLI's own documentation says two times
 * less than a millisecond apart "share a name, so one run may not pass two of
 * them", and two slides of equal length ending on the same frame boundary is
 * an ordinary carousel rather than a pathological one.
 */
async function captureStills(workDir: string, plan: PlannedExport[]): Promise<Map<number, string>> {
    const wanted = plan.filter((p) => p.type === "image");
    const out = new Map<number, string>();
    if (wanted.length === 0) return out;

    const batchDir = join(workDir, ".exports", "stills");
    await mkdir(batchDir, { recursive: true });
    const frames = await snapshotProject(workDir, batchDir, { atMs: wanted.map((p) => p.startMs) });

    const { matched, missing } = matchFramesToTimes(wanted.map((p) => p.startMs), frames);
    matched.forEach((path, i) => {
        if (path) out.set(wanted[i].index, path);
    });
    if (missing.length === 0) return out;

    console.log(`[export] ${missing.length} still(s) came back unmatched; capturing them individually`);
    for (const item of wanted) {
        if (out.has(item.index)) continue;
        // Its own output directory: `snapshot` CLEARS --output unless --keep is
        // passed, so a second capture into the batch directory would delete the
        // photographs already matched out of it.
        const soloDir = join(workDir, ".exports", `still-${item.index}`);
        await mkdir(soloDir, { recursive: true });
        const solo = await snapshotProject(workDir, soloDir, { atMs: [item.startMs] });
        if (solo.length === 0) {
            throw new Error(`could not capture slide ${item.index + 1} at ${item.startMs}ms`);
        }
        out.set(item.index, solo[0].path);
    }
    return out;
}

async function uploadStill(stills: Map<number, string>, item: PlannedExport): Promise<UploadedExport> {
    const path = stills.get(item.index);
    if (!path) {
        // captureStills either fills every index or throws, so this cannot
        // happen — and an export entry with no URL would become an attachment
        // with no URL, which publishes nothing and says nothing about why.
        throw new Error(`slide ${item.index + 1} has no captured still`);
    }
    const png = await readFile(path);
    return {
        index: item.index,
        type: "image",
        url: await upload(png, "png", "image/png"),
        ...(item.sceneId ? { sceneId: item.sceneId } : {}),
        bytes: png.byteLength,
    };
}

async function renderAndUploadSlide(
    workDir: string,
    job: DesignV3ExportJob,
    item: PlannedExport
): Promise<UploadedExport> {
    const outputPath = join(workDir, `.exports/slide-${item.index}.mp4`);
    await mkdir(join(workDir, ".exports"), { recursive: true });
    await renderProject(workDir, outputPath, {
        quality: job.quality ?? "delivery",
        startMs: item.startMs,
        endMs: item.endMs,
    });
    const mp4 = await readFile(outputPath);
    return {
        index: item.index,
        type: "video",
        url: await upload(mp4, "mp4", "video/mp4"),
        ...(item.sceneId ? { sceneId: item.sceneId } : {}),
        durationMs: plannedDurationMs(item),
        bytes: mp4.byteLength,
    };
}

/**
 * The one file that stands for this design's output on the content screen —
 * what `renderUrl` names.
 *
 * ⚠️ THE FIRST VIDEO IN PUBLISH ORDER, falling back to the first export at
 * all. This is the same rule as `primaryExportURL` in Go's design_content.go
 * and it must stay the same rule: the content screen's "this post has a film"
 * test reads exactly this key, so leaving it empty for a carousel would read
 * as "a design with nothing rendered" next to six finished slides. A mixed
 * carousel names its video because that is the thing a player can open.
 */
export function primaryExportUrl(exports: UploadedExport[]): string {
    const ordered = [...exports].sort((a, b) => a.index - b.index);
    return (ordered.find((e) => e.type === "video") ?? ordered[0])?.url ?? "";
}

/**
 * A still to show beside the primary file, where the export produced one.
 *
 * A carousel's first photograph doubles as its poster, which costs nothing and
 * saves the app drawing a video element at 128px in a calendar cell. Empty
 * when every export is a video — `SetDesignRenderResult` refuses to write an
 * empty poster, and a thumbnail URL that 404s draws a broken image.
 */
export function posterExportUrl(exports: UploadedExport[]): string {
    const ordered = [...exports].sort((a, b) => a.index - b.index);
    const primary = primaryExportUrl(exports);
    const image = ordered.find((e) => e.type === "image");
    if (!image || image.url === primary) return "";
    return image.url;
}
