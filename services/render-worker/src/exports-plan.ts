/**
 * What a design will export — the worker's copy.
 *
 * ── Why there are two copies ───────────────────────────────────────────────
 * The authority is Go: `internal/trendlyapis/design/exports_still.go`
 * (`PlanExports`, `ExportBillableMs`, `CappedPlan`). The API has to know what
 * a design will produce BEFORE queueing, because the wallet charges before the
 * work starts. The worker has to know the same thing to make the CLI calls,
 * and it runs in Node — the same exception `firestore.ts` already is, and
 * contained the same way: nothing else in the worker decides what to export.
 *
 * ⚠️ CHANGE ONE, CHANGE BOTH. The two are held against each other by
 * `exports-plan.test.ts` and `exports_still_test.go` covering the SAME table
 * of cases with the same numbers, which is the only check a cross-language
 * mirror can have. A drift is silent: the API charges for four slides and the
 * worker renders five, or the API caps at ten and the worker renders eleven.
 *
 * Every rule here fails quietly in production. A plan in the wrong order
 * publishes the carousel in the wrong order; a motion slide read as a still
 * publishes a frozen frame; a still read as motion costs a render nobody asked
 * for. None of them raises anything anywhere.
 */

/** What a design IS. Mirrors trendlymodels' DesignKind* constants. */
export type DesignKind = "film" | "still" | "slides";

/** How one scene of a carousel exports. Mirrors DesignSlide* constants. */
export type SlideKind = "still" | "motion";

/** An export's media type. The same two strings ContentAttachment.Type uses. */
export type ExportType = "image" | "video";

/** One top-level scene of a design, as the document carries it. */
export interface PlanScene {
    id: string;
    startMs: number;
    durationMs: number;
    /** data-slide. Absent/empty means still — see normalizeSlideKind. */
    slide?: string;
}

/** One file a design is going to produce. */
export interface PlannedExport {
    /** Publish order within the cut, 0-based. A carousel's slide number. */
    index: number;
    type: ExportType;
    /** The scene this came out of, on a slides design. Empty on film/still. */
    sceneId?: string;
    /**
     * The root-timeline range. For an image the two are EQUAL: the single
     * instant to snapshot.
     */
    startMs: number;
    endMs: number;
}

/**
 * Coerce a kind, falling back to film.
 *
 * `unknown` rather than `string | undefined` because this comes off a
 * Firestore document, whatever the interface over it claims. An absent kind is
 * every design made before the field existed, and all of those are films.
 */
export function normalizeDesignKind(v: unknown): DesignKind {
    return v === "still" || v === "slides" ? v : "film";
}

/**
 * Coerce data-slide, defaulting to still.
 *
 * A carousel of photographs should not have to say "still" ten times, and a
 * photograph is the cheaper of the two wrong answers: it costs no render.
 */
export function normalizeSlideKind(v: unknown): SlideKind {
    return v === "motion" ? "motion" : "still";
}

/**
 * How far BEFORE a scene's end a still is captured.
 *
 * ⚠️ The end of the scene, not its middle — a mid-scene snapshot catches text
 * mid-flight, which is the one thing a photograph must never show. But not the
 * exact end either: the last instant of a scene is the instant its exit
 * animation has finished, and on a scene whose elements animate out that is a
 * blank frame.
 *
 * Must equal `snapshotSettleMs` in exports_still.go.
 */
export const SNAPSHOT_SETTLE_MS = 50;

/**
 * The most slides one carousel may hold — Instagram's limit, and the binding
 * one, since every other carousel surface takes more. Must equal
 * `MaxCarouselSlides` in exports_still.go.
 */
export const MAX_CAROUSEL_SLIDES = 10;

/** How much film one item covers. Zero for an image. */
export function plannedDurationMs(p: PlannedExport): number {
    if (p.type === "image") return 0;
    return p.endMs > p.startMs ? p.endMs - p.startMs : 0;
}

/**
 * The ordered list of files a design will produce.
 *
 * ⚠️ ORDER IS PUBLISH ORDER and `index` is assigned HERE, not by whichever
 * render finishes first: slide 4 of 6 can be retried after slide 5 has landed.
 */
export function planExports(kind: unknown, scenes: PlanScene[], durationMs: number): PlannedExport[] {
    switch (normalizeDesignKind(kind)) {
        case "still":
            return [stillPlan(durationMs)];
        case "slides":
            return slidePlans(scenes, durationMs);
        default:
            // A film: one video over the whole timeline, expressed as a plan
            // so the single-film path and the carousel path are one loop.
            return [{ index: 0, type: "video", startMs: 0, endMs: durationMs }];
    }
}

/**
 * A still is one composition frozen, so "the end of the scene" and "the end of
 * the film" are the same moment. Reading the scene list instead would make a
 * still of an unparsed project snapshot at 0 — the frame before anything has
 * appeared.
 */
function stillPlan(durationMs: number): PlannedExport {
    const at = settledInstant(0, durationMs);
    return { index: 0, type: "image", startMs: at, endMs: at };
}

/**
 * One item per top-level scene, in timeline order.
 *
 * ⚠️ SORTED BY START TIME, not taken as given — the carousel's order is what a
 * user sees and it must not depend on the parser's order staying what it is.
 *
 * No scenes falls back to one still rather than an empty list: an empty plan
 * means "this design exports nothing", which would let a render report success
 * having produced no files. A one-slide carousel fails visibly at the publish
 * gate instead.
 */
function slidePlans(scenes: PlanScene[], durationMs: number): PlannedExport[] {
    const ordered = [...scenes].sort((a, b) => a.startMs - b.startMs);
    if (ordered.length === 0) return [stillPlan(durationMs)];

    return ordered.map((s, i) => {
        let end = s.startMs + s.durationMs;
        if (s.durationMs <= 0) {
            // A scene the parser could not measure. Taken as reaching the next
            // scene's start — or the end of the film, for the last one — so a
            // motion slide renders SOMETHING rather than a zero-length file
            // the encoder refuses.
            end = nextSceneStart(ordered, i, durationMs);
        }
        if (normalizeSlideKind(s.slide) === "motion") {
            return { index: i, type: "video", sceneId: s.id, startMs: s.startMs, endMs: end };
        }
        const at = settledInstant(s.startMs, end);
        return { index: i, type: "image", sceneId: s.id, startMs: at, endMs: at };
    });
}

/**
 * The moment inside [startMs, endMs] a photograph is taken.
 *
 * Clamped from both ends: a slide shorter than the settle window would
 * otherwise be snapshotted BEFORE it starts, i.e. a photograph of the previous
 * slide, with nothing anywhere to say so.
 */
function settledInstant(startMs: number, endMs: number): number {
    // A design whose length nobody measured. Zero is the first frame, the one
    // instant certain to be inside the timeline.
    if (endMs <= 0) return 0;
    return Math.max(0, Math.max(startMs, endMs - SNAPSHOT_SETTLE_MS));
}

function nextSceneStart(ordered: PlanScene[], i: number, durationMs: number): number {
    const next = ordered[i + 1];
    if (next && next.startMs > ordered[i].startMs) return next.startMs;
    return durationMs > ordered[i].startMs ? durationMs : ordered[i].startMs;
}

/**
 * How much film a plan contains: the sum of its video items.
 *
 * A still contributes nothing — it is a browser screenshot with no encode, the
 * same capture the free preview already makes six of.
 */
export function billableMs(plan: PlannedExport[]): number {
    return plan.reduce((total, p) => total + plannedDurationMs(p), 0);
}

/**
 * The plan with anything past MAX_CAROUSEL_SLIDES removed, and the names of
 * what was dropped.
 *
 * Names rather than a count: "slides 11 and 12 will not be exported" is
 * actionable where "2 slides dropped" sends somebody counting.
 */
export function cappedPlan(plan: PlannedExport[]): { kept: PlannedExport[]; dropped: string[] } {
    if (plan.length <= MAX_CAROUSEL_SLIDES) return { kept: plan, dropped: [] };
    return {
        kept: plan.slice(0, MAX_CAROUSEL_SLIDES),
        dropped: plan.slice(MAX_CAROUSEL_SLIDES).map((p) => p.sceneId || `slide ${p.index + 1}`),
    };
}

/**
 * Match snapshot frames back to the instants they were asked for.
 *
 * ── Why this is not an index lookup ────────────────────────────────────────
 * Every still slide of a carousel can be captured in ONE `snapshot --at
 * t1,t2,t3` call, which is worth a great deal: the alternative is a browser
 * launch and a project load per slide, so a ten-photograph carousel goes from
 * one capture to ten. But the CLI's JSON reports the times it ACTUALLY
 * captured, and `parseSnapshotJson` sorts them — so pairing frame[i] with
 * request[i] is only right while every request produced exactly one frame.
 *
 * It does not always. Two slides that end within a millisecond of each other
 * "share a name" by the CLI's own documentation, so one run may return fewer
 * frames than it was given times. Pairing positionally there shifts every
 * subsequent slide by one and publishes a carousel whose photographs are off
 * by a slide — invisible until somebody looks at the post.
 *
 * So: nearest-time matching with a tolerance, and an explicit report of which
 * requests went unanswered, so the caller can capture those one at a time
 * rather than publishing a mismatch.
 */
export function matchFramesToTimes(
    requestedMs: number[],
    frames: { path: string; timeMs: number }[],
    toleranceMs = 250,
): { matched: (string | undefined)[]; missing: number[] } {
    const taken = new Set<number>();
    const matched: (string | undefined)[] = [];
    const missing: number[] = [];

    for (const want of requestedMs) {
        let bestIdx = -1;
        let bestDelta = Number.POSITIVE_INFINITY;
        frames.forEach((f, i) => {
            if (taken.has(i)) return;
            const delta = Math.abs(f.timeMs - want);
            if (delta < bestDelta) {
                bestDelta = delta;
                bestIdx = i;
            }
        });
        if (bestIdx < 0 || bestDelta > toleranceMs) {
            matched.push(undefined);
            missing.push(want);
            continue;
        }
        taken.add(bestIdx);
        matched.push(frames[bestIdx].path);
    }
    return { matched, missing };
}

/**
 * The instant per exported file that `check` should look at, in MILLISECONDS
 * and in timeline order.
 *
 * ⚠️ Derived from `planExports` rather than recomputed, so the frame the gate
 * measures is by construction the frame the exporter takes. Two copies of
 * "50 ms before the end of the scene" would be two chances to disagree, and the
 * disagreement would be invisible — a gate that passes a frame nobody
 * publishes.
 *
 *   - a still item is a single instant: the one that becomes the PNG;
 *   - a motion item is a RANGE, and the gate gets its midpoint. One sample, not
 *     a grid, but without it a motion slide would be the only part of the
 *     carousel NOTHING looked at — `--at` REPLACES the default grid rather than
 *     adding to it.
 *
 * Capped first: a slide past the ten-child cap is never exported and never
 * published, so spending browser time on its frame spends it on nothing.
 *
 * Empty for a film, which is what keeps the single-film gate byte-identical.
 *
 * This is the TypeScript half of Go's `plannedFrames` (author_kinds.go). The
 * two must not drift: the Go copy drives the authoring loop's repair, this one
 * drives the verdict the user is shown, and a carousel where those disagree is
 * one the app calls fine and the author keeps rewriting.
 */
export function gateInstantsMs(
    kind: string,
    scenes: PlanScene[],
    durationMs: number
): number[] {
    const { kept } = cappedPlan(planExports(kind, scenes, durationMs));
    if (normalizeDesignKind(kind) === "film") return [];
    const out: number[] = [];
    for (const p of kept) {
        let at = p.startMs;
        if (p.endMs > p.startMs) at = p.startMs + Math.floor((p.endMs - p.startMs) / 2);
        // ⚠️ Clamped UNDER the duration, not merely inside it. The CLI drops an
        // --at past the composition's own duration, and if every time is
        // dropped it throws "no layout samples run" instead of checking the
        // project — turning a disagreement between our parse and the
        // renderer's into a draft nothing examined.
        if (durationMs > 0 && at >= durationMs) at = durationMs - 1;
        if (at < 0) at = 0;
        out.push(at);
    }
    return out;
}

/**
 * Milliseconds as the CLI's seconds.
 *
 * ⚠️ SECONDS. `data-start`, `data-duration`, `--start`, `--end`, `--at`: every
 * time the Hyperframes CLI takes is in seconds, while every time on our side of
 * the line is in milliseconds. Read as milliseconds, 3950 asks for an instant
 * an hour into a four-second project — which the CLI silently drops as out of
 * range, leaving the check with nothing to sample.
 */
export function atArg(timesMs: number[]): string {
    return timesMs.map((ms) => (ms / 1000).toFixed(3)).join(",");
}
