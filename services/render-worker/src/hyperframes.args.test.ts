import { strict as assert } from "node:assert";
import { test } from "node:test";

import { rangeArgs, snapshotArgs } from "./hyperframes";

/**
 * The argv of a CLI call, pinned.
 *
 * ── Why this is worth its own file of tests ────────────────────────────────
 * Both flags take SECONDS and every time on a design document is in
 * MILLISECONDS, and getting that wrong produces no error anywhere: `--start
 * 4000 --end 8000` on a twelve-second film renders a real MP4 that happens to
 * be empty, and `--at 4000` snapshots a moment an hour past the end of the
 * timeline. The build brief states the opposite ("data-start=4000 ... are
 * milliseconds"), which is exactly the kind of thing a test has to settle.
 */

test("a range is passed in SECONDS, not milliseconds", () => {
    assert.deepEqual(rangeArgs(8000, 12000), ["--start", "8", "--end", "12"]);
});

test("a sub-second boundary keeps its milliseconds and loses its trailing zeros", () => {
    assert.deepEqual(rangeArgs(4500, 6250), ["--start", "4.5", "--end", "6.25"]);
    assert.deepEqual(rangeArgs(1, 2), ["--start", "0.001", "--end", "0.002"]);
});

test("a film with no range passes no range flags at all", () => {
    // The single-film render's argv must stay byte-identical to what it has
    // always been: a `--start 0` would be a new flag on every existing render.
    // That path passes NOTHING — `rangeArgs(opts.startMs, opts.endMs)` with
    // both undefined — which is what these two pin.
    assert.deepEqual(rangeArgs(), []);
    assert.deepEqual(rangeArgs(0, undefined), []);
});

test("an end of ZERO is passed through, not read as no end", () => {
    // ⚠️ This assertion used to read `rangeArgs(0, 0) === []`, which
    // contradicted the guard it was meant to protect and failed from the
    // moment that guard was fixed. `endMs > 0` let an end of zero fall through
    // to no --end at all, and the CLI then rendered the WHOLE FILM — a
    // six-slide carousel coming back as six identical copies of the complete
    // film, each a valid MP4 that uploads and publishes.
    //
    // No film ever calls this: the film path passes both as undefined (above),
    // and a film's PLAN carries endMs = durationMs. `(0, 0)` only arises from
    // a plan with no measured duration, and there an empty output that fails
    // the size check loudly is the outcome worth having.
    assert.deepEqual(rangeArgs(0, 0), ["--end", "0"]);
    assert.deepEqual(rangeArgs(undefined, 0), ["--end", "0"]);
});

test("a range starting at zero still names its end", () => {
    // Slide 1 of a carousel starts at 0 and must not render the whole film.
    assert.deepEqual(rangeArgs(0, 4000), ["--end", "4"]);
});

test("the filmstrip preview still asks for evenly-spaced frames", () => {
    assert.deepEqual(snapshotArgs("/out", { frames: 6 }), [
        "snapshot",
        "--frames",
        "6",
        "--output",
        "/out",
        "--json",
    ]);
    // And still clamps, as it always has: 24 frames is the ceiling and 1 the
    // floor, so a job asking for 500 cannot wedge a Lambda.
    assert.deepEqual(snapshotArgs("/out", { frames: 500 })[2], "24");
    assert.deepEqual(snapshotArgs("/out", { frames: 0 })[2], "1");
    assert.deepEqual(snapshotArgs("/out")[2], "6", "the default is unchanged");
});

/**
 * ⚠️ `--frames` must NOT appear alongside `--at`, and `--no-end` must. Each
 * surplus frame is a photograph that could be matched to the wrong slide, and
 * `--end` defaults to true — so without `--no-end` a ten-slide carousel
 * captures eleven stills.
 */
test("exact instants are asked for exactly: --at, --no-end, and no --frames", () => {
    const args = snapshotArgs("/out", { atMs: [3950, 7950, 15950] });
    assert.deepEqual(args, ["snapshot", "--at", "3.95,7.95,15.95", "--no-end", "--output", "/out", "--json"]);
    assert.ok(!args.includes("--frames"));
});

test("--at wins over a frame count the caller also passed", () => {
    const args = snapshotArgs("/out", { atMs: [1000], frames: 6 });
    assert.ok(!args.includes("--frames"), "asking for both produces both sets of frames");
    assert.ok(args.includes("--no-end"));
});

test("a negative instant is floored at zero rather than sent as a negative seek", () => {
    assert.equal(snapshotArgs("/out", { atMs: [-500] })[2], "0");
});

test("an empty instant list is the filmstrip, not an --at with nothing after it", () => {
    // `--at ""` is a parse error the CLI reports as an exit code, which would
    // surface to the user as "we could not capture any frames".
    assert.ok(snapshotArgs("/out", { atMs: [] }).includes("--frames"));
});

test("an end of zero asks for a zero-length render, not the whole film", () => {
    // The distinction that matters: `undefined` is "no range", 0 is a range
    // that happens to be empty. Treating them alike rendered the complete
    // film for every slide of a carousel — six valid MP4s, all identical,
    // all published.
    assert.deepEqual(rangeArgs(undefined, undefined), []);
    assert.ok(
        rangeArgs(0, 0).includes("--end"),
        "an explicit zero end must still be sent, so the failure is an empty file rather than a full film",
    );
});
