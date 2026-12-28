import { strict as assert } from "node:assert";
import { test } from "node:test";

import {
    itemProgress,
    posterExportUrl,
    primaryExportUrl,
    shortExportReason,
    type UploadedExport,
} from "./design-exports";
import { attachmentDoc, attachmentDocs, type DesignExportDoc } from "./firestore";

const img = (index: number, url: string): UploadedExport => ({ index, type: "image", url, bytes: 1 });
const vid = (index: number, url: string): UploadedExport => ({
    index,
    type: "video",
    url,
    durationMs: 4000,
    bytes: 2,
});

/**
 * ⚠️ `renderUrl` is what the content screen's "this post has a film" test
 * reads. Leaving it empty for a carousel reads as "a design with nothing
 * rendered" next to six finished slides, and picking the wrong entry hands a
 * player a PNG. The same rule lives in Go's primaryExportURL; these two must
 * not drift.
 */
test("the primary export is the first VIDEO in publish order", () => {
    const exports = [img(0, "a.png"), vid(1, "b.mp4"), vid(2, "c.mp4")];
    assert.equal(primaryExportUrl(exports), "b.mp4");
});

test("an all-stills carousel names its first photograph, not nothing", () => {
    assert.equal(primaryExportUrl([img(0, "a.png"), img(1, "b.png")]), "a.png");
});

test("the primary export is chosen by INDEX, not by arrival order", () => {
    // Slide 4 of 6 can be retried after slide 5 has landed, so the list the
    // renderer finished in is not the list the carousel publishes in.
    const exports = [vid(3, "late.mp4"), img(0, "first.png"), vid(1, "early.mp4")];
    assert.equal(primaryExportUrl(exports), "early.mp4");
});

test("a single still names itself", () => {
    assert.equal(primaryExportUrl([img(0, "only.png")]), "only.png");
});

test("an empty list names nothing rather than throwing", () => {
    // setDesignV3Exports refuses an empty list, and this must not be the thing
    // that fails first — the refusal carries the explanation.
    assert.equal(primaryExportUrl([]), "");
});

/**
 * ⚠️ An empty poster must never be WRITTEN — SetDesignRenderResult refuses one
 * and a thumbnail URL that 404s draws a broken image — so the poster is empty
 * exactly when there is nothing to show beside the primary file.
 */
test("the poster is the first photograph, unless it IS the primary file", () => {
    assert.equal(posterExportUrl([img(0, "a.png"), vid(1, "b.mp4")]), "a.png");
    // An all-stills carousel: the first photograph is already renderUrl, so a
    // poster would be the same URL twice.
    assert.equal(posterExportUrl([img(0, "a.png"), img(1, "b.png")]), "");
    // All video: nothing to show.
    assert.equal(posterExportUrl([vid(0, "a.mp4")]), "");
    assert.equal(posterExportUrl([]), "");
});

/**
 * ⚠️ Per item, not one bar for the whole export. A ten-slide carousel is up to
 * ten renders; a bar sitting at 0% for four minutes reads as a hang, and the
 * user's next move is to press Export again — which is a second charge for the
 * same carousel.
 */
test("progress advances once per item and never goes backwards", () => {
    const steps = [1, 2, 3, 4, 5].map((n) => itemProgress(n, 5));
    for (let i = 1; i < steps.length; i++) {
        assert.ok(steps[i] > steps[i - 1], `step ${i} went backwards: ${steps[i - 1]} -> ${steps[i]}`);
    }
    // Starts after the gate's 0.1 and stops short of the write-back, so the
    // bar never claims finished while a document is still being written.
    assert.ok(steps[0] > 0.1, `first step ${steps[0]} is at or below the gate's 0.1`);
    assert.ok(steps[steps.length - 1] <= 0.95);
    assert.equal(itemProgress(5, 5), 0.95);
});

test("progress is defined for a one-item export and for a zero-item one", () => {
    assert.equal(itemProgress(1, 1), 0.95);
    assert.ok(Number.isFinite(itemProgress(0, 0)));
});

/**
 * ⚠️ THE FIELD DEPENDS ON THE TYPE, and the publish pipeline reads exactly one
 * of them per type. A video's URL written into `imageUrl` produces a post that
 * publishes nothing and reports no error.
 */
test("an image carries imageUrl and a video carries playUrl, never both", () => {
    assert.deepEqual(attachmentDoc({ index: 0, type: "image", url: "a.png" }), {
        type: "image",
        imageUrl: "a.png",
    });
    assert.deepEqual(attachmentDoc({ index: 0, type: "video", url: "b.mp4" }), {
        type: "video",
        playUrl: "b.mp4",
    });
});

/**
 * ⚠️ Only keys that HAVE a value. ContentAttachment's url fields carry no
 * `omitempty` on the Go side, so writing the struct stamps `imageUrl: ""` onto
 * every video — and an empty-string URL is not an absent URL to the app, which
 * draws a broken thumbnail from one. M1 verified this for the Go path; this is
 * the same guarantee for the worker's.
 */
test("no empty-string URL is ever stamped onto an attachment", () => {
    for (const doc of attachmentDocs([
        { index: 0, type: "image", url: "a.png" },
        { index: 1, type: "video", url: "b.mp4" },
    ])) {
        for (const [key, value] of Object.entries(doc)) {
            assert.notEqual(value, "", `${key} was written as an empty string`);
        }
    }
    assert.ok(!("playUrl" in attachmentDocs([{ index: 0, type: "image", url: "a.png" }])[0]));
    assert.ok(!("imageUrl" in attachmentDocs([{ index: 0, type: "video", url: "b.mp4" }])[0]));
});

test("a video's poster becomes its thumbUrl, and an absent one writes no key", () => {
    assert.deepEqual(attachmentDoc({ index: 0, type: "video", url: "b.mp4", posterUrl: "p.png" }), {
        type: "video",
        playUrl: "b.mp4",
        thumbUrl: "p.png",
    });
    assert.ok(!("thumbUrl" in attachmentDoc({ index: 0, type: "video", url: "b.mp4" })));
});

/**
 * ⚠️ The order of the attachments array IS the order the carousel publishes
 * in, and it is sorted on index rather than trusted from the renderer: a
 * retried slide lands after its successors.
 */
test("attachments come out in index order, whatever order they arrived in", () => {
    const exports: DesignExportDoc[] = [
        { index: 2, type: "image", url: "c.png" },
        { index: 0, type: "image", url: "a.png" },
        { index: 1, type: "video", url: "b.mp4" },
    ];
    assert.deepEqual(attachmentDocs(exports), [
        { type: "image", imageUrl: "a.png" },
        { type: "video", playUrl: "b.mp4" },
        { type: "image", imageUrl: "c.png" },
    ]);
});

test("sorting the attachments does not reorder the caller's own list", () => {
    const exports: DesignExportDoc[] = [
        { index: 1, type: "image", url: "b.png" },
        { index: 0, type: "image", url: "a.png" },
    ];
    attachmentDocs(exports);
    assert.equal(exports[0].url, "b.png", "the caller's slice was sorted in place");
});

// ── A short export keeps what it landed ──────────────────────────────────────
//
// The loop used to let a slide's throw unwind with the finished `exports`
// array in a local: a 5-of-6 failure uploaded five files to the bucket,
// recorded NONE of them, and left the user charged for six. These pin the
// sentence the user reads and the contiguous-tail rule the refund depends on.

test("a short export names the slides that did not render, not a count", () => {
    const failed = [
        { index: 3, sceneId: "s4", message: "render exited 1" },
        { index: 4, sceneId: "s5", message: "not attempted — an earlier slide failed" },
        { index: 5, sceneId: "s6", message: "not attempted — an earlier slide failed" },
    ];
    assert.equal(
        shortExportReason(3, failed),
        "Slides 4, 5 and 6 did not render. The other 3 are ready — try the export again."
    );
});

test("one failed slide reads as one slide, and one survivor as one", () => {
    assert.equal(
        shortExportReason(1, [{ index: 1, sceneId: "s2", message: "boom" }]),
        "Slide 2 did not render. The other 1 is ready — try the export again."
    );
});

test("a failure on the first slide says nothing was exported", () => {
    // Nothing landed, so there is nothing to retry INTO — the sentence must not
    // promise "the other 0 are ready".
    assert.equal(
        shortExportReason(0, [{ index: 0, sceneId: "s1", message: "boom" }]),
        "Slide 1 did not render. Nothing was exported."
    );
});

test("slide numbers are 1-based — nobody counts a carousel from zero", () => {
    const reason = shortExportReason(2, [
        { index: 2, sceneId: "", message: "x" },
        { index: 3, sceneId: "", message: "y" },
    ]);
    assert.match(reason, /Slides 3 and 4 did not render/);
    assert.doesNotMatch(reason, /Slides 2 and 3/);
});
