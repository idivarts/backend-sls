import assert from "node:assert/strict";
import test from "node:test";

import {
    MAX_CAROUSEL_SLIDES,
    SNAPSHOT_SETTLE_MS,
    atArg,
    billableMs,
    cappedPlan,
    gateInstantsMs,
    matchFramesToTimes,
    normalizeDesignKind,
    normalizeSlideKind,
    planExports,
    type PlanScene,
} from "./exports-plan";

/**
 * ⚠️ These cases mirror `exports_still_test.go` DELIBERATELY, with the same
 * numbers. The Go plan is the authority — it is what charges the wallet — and
 * a cross-language mirror has no compiler to hold it together, so the table is
 * the check. A drift is silent: the API charges for four slides and the worker
 * renders five.
 */

const scene = (id: string, startMs: number, durationMs: number, slide?: string): PlanScene => ({
    id,
    startMs,
    durationMs,
    ...(slide !== undefined ? { slide } : {}),
});

test("a film is one video over the whole timeline", () => {
    for (const kind of ["film", undefined, "something-new", null, 7]) {
        const plan = planExports(kind, [scene("hook", 0, 3000), scene("payoff", 3000, 3000)], 6000);
        assert.equal(plan.length, 1, `kind ${String(kind)}`);
        assert.deepEqual(plan[0], { index: 0, type: "video", startMs: 0, endMs: 6000 });
    }
});

test("a still snapshots near the END of its scene, not its middle", () => {
    const plan = planExports("still", [], 4000);
    assert.equal(plan.length, 1);
    assert.equal(plan[0].type, "image");
    // One instant, not a range.
    assert.equal(plan[0].startMs, plan[0].endMs);
    assert.equal(plan[0].startMs, 4000 - SNAPSHOT_SETTLE_MS);
    assert.equal(billableMs(plan), 0, "a screenshot encodes no film");
});

test("a still with no measured duration snapshots the first frame", () => {
    // `0 - 50` is a negative seek, which the CLI reads as an error or as frame
    // zero depending on the version — neither is a photograph of the design.
    assert.equal(planExports("still", [], 0)[0].startMs, 0);
});

test("slides walk the scenes in TIMELINE order, whatever order the document holds", () => {
    const plan = planExports(
        "slides",
        [
            scene("s3", 8000, 4000, "motion"),
            scene("s1", 0, 4000),
            scene("s5", 16000, 4000, "still"),
            scene("s2", 4000, 4000, "still"),
            scene("s4", 12000, 4000, "motion"),
        ],
        20000,
    );

    assert.equal(plan.length, 5);
    assert.deepEqual(
        plan.map((p) => p.sceneId),
        ["s1", "s2", "s3", "s4", "s5"],
    );
    assert.deepEqual(
        plan.map((p) => p.type),
        ["image", "image", "video", "video", "image"],
    );
    assert.deepEqual(
        plan.map((p) => p.index),
        [0, 1, 2, 3, 4],
        "index IS publish order",
    );
    // A motion slide renders its own range.
    assert.deepEqual([plan[2].startMs, plan[2].endMs], [8000, 12000]);
    // A still slide snapshots the end of ITS scene, not the film's.
    assert.equal(plan[1].startMs, 8000 - SNAPSHOT_SETTLE_MS);
});

test("a slide with no data-slide is a still", () => {
    const plan = planExports("slides", [scene("a", 0, 3000), scene("b", 3000, 3000)], 6000);
    assert.deepEqual(
        plan.map((p) => p.type),
        ["image", "image"],
    );
    assert.equal(billableMs(plan), 0);
});

test("the price of a carousel is the sum of its MOTION slides and nothing else", () => {
    const plan = planExports(
        "slides",
        [
            scene("s1", 0, 4000, "still"),
            scene("s2", 4000, 4000, "motion"),
            scene("s3", 8000, 4000, "still"),
            scene("s4", 12000, 2500, "motion"),
        ],
        14500,
    );
    assert.equal(billableMs(plan), 6500, "4000 + 2500");
    assert.equal(billableMs(planExports("film", [], 14500)), 14500, "a film still bills its whole length");
});

test("a slides design with no scenes falls back to one still, never an empty plan", () => {
    const plan = planExports("slides", [], 5000);
    assert.equal(plan.length, 1);
    assert.equal(plan[0].type, "image");
});

test("an unmeasured scene still gets a renderable range", () => {
    const plan = planExports("slides", [scene("s1", 0, 0, "motion"), scene("s2", 3000, 3000, "motion")], 6000);
    assert.equal(plan[0].endMs, 3000, "reaches the next scene's start");
    assert.equal(plan[1].endMs, 6000, "the last one reaches the end of the film");
});

test("a slide shorter than the settle window is clamped into its own scene", () => {
    const plan = planExports("slides", [scene("s1", 0, 4000, "still"), scene("s2", 4000, 20, "still")], 4020);
    assert.ok(plan[1].startMs >= 4000, `snapshot at ${plan[1].startMs}ms is inside the previous slide`);
});

test("past ten slides are dropped BY NAME, before anything is rendered", () => {
    const scenes = Array.from({ length: 12 }, (_, i) => scene(`s${i + 1}`, i * 1000, 1000, "still"));
    const { kept, dropped } = cappedPlan(planExports("slides", scenes, 12000));
    assert.equal(kept.length, MAX_CAROUSEL_SLIDES);
    assert.deepEqual(dropped, ["s11", "s12"]);

    const ten = cappedPlan(planExports("slides", scenes.slice(0, 10), 10000));
    assert.equal(ten.kept.length, 10);
    assert.deepEqual(ten.dropped, []);
});

test("the kind and slide normalisers fall back the way the document reads", () => {
    assert.equal(normalizeDesignKind(undefined), "film");
    assert.equal(normalizeDesignKind(""), "film");
    assert.equal(normalizeDesignKind("slides"), "slides");
    assert.equal(normalizeDesignKind("still"), "still");
    assert.equal(normalizeSlideKind(undefined), "still");
    assert.equal(normalizeSlideKind("motion"), "motion");
    assert.equal(normalizeSlideKind("anything-else"), "still");
});

/**
 * ⚠️ The matching, not the batching, is where a carousel gets scrambled.
 * Pairing frame[i] with request[i] is only right while every request produced
 * exactly one frame, and the CLI's own documentation says two times less than
 * a millisecond apart share a name — so one run may return fewer frames than
 * it was given times, and positional pairing then shifts every later slide by
 * one.
 */
test("snapshot frames are matched to the instant they were asked for, not by position", () => {
    const frames = [
        { path: "/out/at-3.95s.png", timeMs: 3950 },
        { path: "/out/at-7.95s.png", timeMs: 7950 },
        { path: "/out/at-15.95s.png", timeMs: 15950 },
    ];
    // Requested out of order on purpose: the plan's order is slide order, and
    // parseSnapshotJson returns frames sorted by time.
    const { matched, missing } = matchFramesToTimes([15950, 3950, 7950], frames);
    assert.deepEqual(matched, ["/out/at-15.95s.png", "/out/at-3.95s.png", "/out/at-7.95s.png"]);
    assert.deepEqual(missing, []);
});

test("a request with no frame within tolerance is reported MISSING, not paired", () => {
    const frames = [{ path: "/out/a.png", timeMs: 1000 }];
    const { matched, missing } = matchFramesToTimes([1000, 9000], frames);
    assert.deepEqual(matched, ["/out/a.png", undefined]);
    assert.deepEqual(missing, [9000], "so the caller can capture it on its own instead of publishing a mismatch");
});

test("one frame is never claimed by two requests", () => {
    // Two slides ending within a millisecond: the CLI returns one file for
    // both. Handing it to both would publish the same photograph twice.
    const frames = [{ path: "/out/a.png", timeMs: 4000 }];
    const { matched, missing } = matchFramesToTimes([4000, 4000], frames);
    assert.deepEqual(matched, ["/out/a.png", undefined]);
    assert.deepEqual(missing, [4000]);
});

test("a frame slightly off the requested instant still matches", () => {
    // The CLI seeks to the nearest renderable moment, so an exact equality
    // test would report every frame missing and re-capture all of them.
    const frames = [{ path: "/out/a.png", timeMs: 3967 }];
    const { matched, missing } = matchFramesToTimes([3950], frames);
    assert.deepEqual(matched, ["/out/a.png"]);
    assert.deepEqual(missing, []);
});

const slides5: PlanScene[] = [
    scene("s1", 0, 3000, "still"),
    scene("s2", 3000, 4000, "motion"),
    scene("s3", 7000, 3000, "still"),
    scene("s4", 10_000, 5000, "motion"),
    scene("s5", 15_000, 3000, "still"),
];

// ── The gate looks at the frames that publish ────────────────────────────────
//
// `--at` REPLACES the default nine-midpoint grid. For a carousel that is the
// point: a still slide publishes one frame, 50 ms before its scene ends, and
// the default grid can miss every published frame on a six-slide carousel —
// so the verdict shown to the user came from instants nobody looks at. The Go
// copy (plannedFrames, author_kinds.go) drives the authoring repair and this
// one drives the user's verdict; a carousel where they disagree is one the app
// calls fine and the author keeps rewriting.

test("a film gets NO --at, so its gate is byte-identical", () => {
    assert.deepEqual(gateInstantsMs("film", [], 18_000), []);
    assert.deepEqual(gateInstantsMs("film", slides5, 18_000), []);
});

test("a still is checked at the instant it publishes", () => {
    // 4000 - 50 settle: the same instant planExports snapshots, by derivation.
    assert.deepEqual(gateInstantsMs("still", [scene("only", 0, 4000, "still")], 4000), [3950]);
});

test("a carousel gets one instant per slide: stills published, motion midpoints", () => {
    assert.deepEqual(gateInstantsMs("slides", slides5, 18_000), [
        2950, // s1 still -> its published frame
        5000, // s2 motion 3000..7000 -> midpoint
        9950, // s3 still
        12_500, // s4 motion 10000..15000 -> midpoint
        17_950, // s5 still
    ]);
});

test("an instant is clamped UNDER the duration, never onto it", () => {
    // The CLI drops an --at past the composition's duration, and if EVERY time
    // is dropped it throws "no layout samples run" rather than checking the
    // project — a disagreement between our parse and the renderer's becoming a
    // draft nothing examined.
    const out = gateInstantsMs("still", [scene("only", 0, 100, "still")], 40);
    assert.equal(out.length, 1);
    assert.ok(out[0] < 40, `expected < 40, got ${out[0]}`);
});

test("slides past the cap cost no browser time", () => {
    const many = Array.from({ length: 14 }, (_, i) => scene(`s${i}`, i * 1000, 1000, "still"));
    assert.equal(gateInstantsMs("slides", many, 14_000).length, 10);
});

test("atArg renders milliseconds as the CLI's SECONDS", () => {
    // Read as milliseconds, 3950 would ask for an instant an hour into a
    // four-second project, which the CLI silently drops as out of range.
    assert.equal(atArg([3950]), "3.950");
    assert.equal(atArg([2950, 5000, 17_950]), "2.950,5.000,17.950");
    assert.equal(atArg([]), "");
});
