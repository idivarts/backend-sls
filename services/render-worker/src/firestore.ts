/**
 * Firestore access for the worker.
 *
 * This is the Node mirror of `internal/models/trendlymodels/content_design.go`.
 * The repo's standing rule is that every collection's reads and writes live
 * behind one model — the worker runs in Node, so it cannot call the Go
 * wrappers, and this file is the agreed second implementation. It exists to
 * keep that exception CONTAINED: nothing else in the worker may touch
 * `getFirestore()` directly, and every field name here must match the Go
 * struct tags. Change one, change both.
 */
import { cert, getApps, initializeApp } from "firebase-admin/app";
import { FieldValue, getFirestore, Firestore } from "firebase-admin/firestore";
import { config } from "./config";
import type { Composition } from "../../../shared-libs/design/composition-runtime";
import { studioAudioMediaIds } from "../../../shared-libs/design/studio-runtime";
import { COST_REFUSAL } from "./media";
import type { ContentAudio, DesignRevision, RenderTarget } from "./types";

export const RenderStatus = {
    Queued: "queued",
    Rendering: "rendering",
    Done: "done",
    Failed: "failed",
} as const;

let db: Firestore | null = null;

/**
 * Lazily initialise the Admin SDK against the DATABASE the stage points at.
 * dev and prod are two named databases inside one Firebase project, selected by
 * FIRESTORE_DATABASE_ID — the same variable the Go backend and the apps read.
 */
function firestore(): Firestore {
    if (db) return db;
    if (!getApps().length) {
        const inline = process.env.FIREBASE_SERVICE_ACCOUNT_JSON;
        initializeApp(inline ? { credential: cert(JSON.parse(inline)) } : undefined);
    }
    db = getFirestore(config.firestoreDatabaseId);
    return db;
}

const revisionRef = (brandId: string, contentId: string, revisionId: string) =>
    firestore().doc(`brands/${brandId}/contents/${contentId}/designs/${revisionId}`);

const compositionRef = (brandId: string, contentId: string, revisionId: string) =>
    firestore().doc(`brands/${brandId}/contents/${contentId}/compositions/${revisionId}`);

/**
 * The document a job reports into. A design revision and a composition
 * revision carry the same render fields — deliberately, so the app's existing
 * watcher follows either without knowing the difference — so every status
 * writer takes a target rather than a path.
 */
const targetRef = (t: RenderTarget) =>
    t.kind === "composition"
        ? compositionRef(t.brandId, t.contentId, t.revisionId)
        : revisionRef(t.brandId, t.contentId, t.revisionId);

const contentRef = (brandId: string, contentId: string) =>
    firestore().doc(`brands/${brandId}/contents/${contentId}`);

export async function getRevision(
    brandId: string,
    contentId: string,
    revisionId: string
): Promise<DesignRevision | null> {
    const snap = await revisionRef(brandId, contentId, revisionId).get();
    if (!snap.exists) return null;
    const d = snap.data() as Record<string, unknown>;
    return {
        html: String(d.html ?? ""),
        width: Number(d.width ?? 1080),
        height: Number(d.height ?? 1350),
        slideCount: Math.max(Number(d.slideCount ?? 1), 1),
        docType: d.docType === "video" ? "video" : "image",
        durationMs: Number(d.durationMs ?? 0),
        renderUrl: d.renderUrl ? String(d.renderUrl) : undefined,
        renderStatus: d.renderStatus ? String(d.renderStatus) : undefined,
    };
}


const assetRef = (brandId: string, assetId: string) =>
    firestore().doc(`brands/${brandId}/assets/${assetId}`);

/**
 * Record what ingest learned about a piece of footage.
 *
 * Status is `pending`, not `done`: this worker produces the measurements and
 * the frames, but the transcript and the shot list are provider calls that
 * belong with the other provider calls in the backend. The asset is only
 * `done` once those have run too, so nothing downstream treats a half-ingested
 * video as fully described.
 *
 * Field names mirror internal/models/trendlymodels/asset.go — change one,
 * change both.
 */
export async function setIngest(
    brandId: string,
    assetId: string,
    out: {
        durationMs: number;
        width: number;
        height: number;
        fps: number;
        hasAudio: boolean;
        posterUrl: string;
        sampleFrameUrls: string[];
    }
): Promise<void> {
    await assetRef(brandId, assetId).set(
        {
            posterUrl: out.posterUrl,
            width: out.width,
            height: out.height,
            durationMs: out.durationMs,
            ingest: {
                status: "pending",
                durationMs: out.durationMs,
                width: out.width,
                height: out.height,
                fps: out.fps,
                hasAudio: out.hasAudio,
                sampleFrameUrls: out.sampleFrameUrls,
            },
            updatedAt: Date.now(),
        },
        { merge: true }
    );
}

/**
 * Record that ingest could not read this video.
 *
 * `reason` is shown to a person, so it has to read as a sentence. The footage
 * itself is untouched and still usable by hand — this marks what we could not
 * learn about it, not a lost upload.
 */
export async function failIngest(brandId: string, assetId: string, reason: string): Promise<void> {
    await assetRef(brandId, assetId).set(
        {
            ingest: { status: "failed", error: reason },
            updatedAt: Date.now(),
        },
        { merge: true }
    );
}

/**
 * File an extracted frame as its own piece of media.
 *
 * ⚠️ Written HERE, in the same step as the upload, for the same reason the Go
 * side funnels every put through pkg/mediastore: bytes with no row are bytes
 * nothing can find, count a reference to, or measure. The worker owns these
 * bytes, so it owns the row.
 *
 * Field names mirror internal/models/trendlymodels/asset.go — change one,
 * change both. `origin.sourceMediaId` + `origin.atMs` are what make a chain
 * legible weeks later: the start frame of beat 3 reads as "media X at 7,920ms"
 * rather than as an anonymous PNG nobody can place.
 */
export async function recordFrameAsset(
    brandId: string,
    out: {
        url: string;
        s3Key?: string;
        sizeBytes: number;
        width: number;
        height: number;
        sourceMediaId: string;
        atMs: number;
        sourceDurationMs: number;
    }
): Promise<string> {
    const now = Date.now();
    const atSecs = (out.atMs / 1000).toFixed(2);
    const ref = await firestore().collection(`brands/${brandId}/assets`).add({
        kind: "image",
        source: "generated",
        status: "ready",
        url: out.url,
        s3Key: out.s3Key ?? "",
        sizeBytes: out.sizeBytes,
        width: out.width,
        height: out.height,
        mimeType: "image/png",
        refCount: 0,
        // Readable without opening the row, because this is what the picker
        // shows under the thumbnail.
        title: `Frame at ${atSecs}s`,
        sourceMediaId: out.sourceMediaId,
        origin: {
            kind: "frame",
            sourceMediaId: out.sourceMediaId,
            atMs: out.atMs,
            at: now,
        },
        createdAt: now,
        updatedAt: now,
    });

    // The brand's storage rollup, kept current here too. A counter maintained
    // on one of two writers drifts in exactly one direction and is then
    // useless as a billing figure.
    await firestore()
        .doc(`brands/${brandId}/aggregates/mediaUsage`)
        .set(
            {
                bytesTotal: FieldValue.increment(out.sizeBytes),
                countVisible: FieldValue.increment(1),
                bytesByKind: { image: FieldValue.increment(out.sizeBytes) },
                updatedAt: now,
            },
            { merge: true }
        )
        .catch(() => undefined);

    return ref.id;
}

// ── The Design Studio ───────────────────────────────────────────────────────
//
// A studio renders by being converted into a Composition and handed to the
// renderer that already exists, so what the worker needs from Firestore is the
// studio, its scenes, and the media rows those scenes point at.
//
// Field names mirror internal/models/trendlymodels/studio.go and
// shared-libs/firestore/trendly-pro/models/studio.ts. Change one, change all
// three — the conversion depends on reading the same shape the app writes.


// ── Design Studio ───────────────────────────────────────────────────────────
// The Node mirror of internal/models/trendlymodels/design.go. Same rule as the
// rest of this file: field names must match the Go struct tags exactly, and
// nothing outside here touches getFirestore().
//
// brands/{brandId}/designs/{designId} is TOP-LEVEL under the brand. It used to
// share the collection id `designs` with v2's content-scoped revisions at
// brands/{b}/contents/{c}/designs/{r} — different path, same id — which is why
// nothing here reached them with a collection-group query. v2 is retired and
// the id is ours, which is what let the Go side finally give these documents a
// stuck-render sweep of their own.

const designRef = (brandId: string, designId: string) =>
    firestore().collection("brands").doc(brandId).collection("designs").doc(designId);

export interface DesignV3ForRender {
    projectPrefix: string;
    renderStatus?: string;
    renderUrl?: string;
    format?: { width?: number; height?: number; fps?: number };
    /** The post this design is linked to, when it is linked to one. */
    contentId?: string;
}

export async function getDesignV3(brandId: string, designId: string): Promise<DesignV3ForRender | null> {
    const snap = await designRef(brandId, designId).get();
    if (!snap.exists) return null;
    const d = snap.data() ?? {};
    return {
        projectPrefix: typeof d.projectPrefix === "string" ? d.projectPrefix : "",
        renderStatus: typeof d.renderStatus === "string" ? d.renderStatus : undefined,
        renderUrl: typeof d.renderUrl === "string" ? d.renderUrl : undefined,
        format: typeof d.format === "object" && d.format ? d.format : undefined,
        contentId: typeof d.contentId === "string" ? d.contentId : undefined,
    };
}

export async function markDesignV3Started(brandId: string, designId: string, jobId?: string): Promise<void> {
    await designRef(brandId, designId).set(
        {
            renderStatus: RenderStatus.Rendering,
            renderProgress: 0,
            renderError: FieldValue.delete(),
            ...(jobId ? { renderJobId: jobId } : {}),
        },
        { merge: true }
    );
}

/**
 * Progress only. Deliberately does NOT touch updatedAt, which is the key the
 * Design Studio index sorts on — see the note on SetBrandDesignRenderProgress
 * in design.go. A rendering design must not climb the list on every tick.
 */
export async function setDesignV3Progress(brandId: string, designId: string, progress: number): Promise<void> {
    const clamped = Math.min(Math.max(progress, 0), 1);
    await designRef(brandId, designId).set({ renderProgress: clamped }, { merge: true });
}

/** `reason` is shown to the user verbatim, so it must read as a sentence. */
export async function markDesignV3Failed(brandId: string, designId: string, reason: string): Promise<void> {
    await designRef(brandId, designId).set(
        { renderStatus: RenderStatus.Failed, renderError: reason },
        { merge: true }
    );
}

/**
 * What the gate said about a film it did NOT refuse.
 *
 * ── Why this is written at all ─────────────────────────────────────────────
 * Hyperframes' `check` raises errors and warnings. The errors stop the render
 * and are written as `renderError`, so the user reads them. The warnings were
 * only ever console.logged — so "the avatar clip is 4.08s in a 6s slot", which
 * means the last two seconds of a talking head are a frozen frame, reached
 * CloudWatch and not the person who would have fixed it.
 *
 * A render that passed the gate is still a render somebody has to look at.
 *
 * ── Why the prefix is stored beside them ───────────────────────────────────
 * These sentences describe ONE revision of the project. Every edit allocates a
 * new revision with a new prefix (design_revision.go), and the gate has not
 * run on it yet — so without recording which revision was checked, the app
 * would show advice about a film that has since been rewritten, with no way to
 * tell that from advice about the film on screen.
 *
 * It also distinguishes the two answers that matter: "checked, nothing to say"
 * (prefix matches, no warnings) from "never checked" (no prefix, or another
 * revision's). A timestamp could not tell those apart across an edit.
 *
 * An empty list DELETES the field rather than storing `[]`, so a film that was
 * cleaned up stops carrying the last run's notes.
 */
export async function setDesignV3CheckWarnings(
    brandId: string,
    designId: string,
    projectPrefix: string,
    warnings: string[]
): Promise<void> {
    // A revision we cannot name is one the app cannot check for staleness, so
    // writing the warnings without it would be worse than not writing them.
    if (!projectPrefix) return;
    await designRef(brandId, designId).set(
        {
            checkedPrefix: projectPrefix,
            checkWarnings: warnings.length > 0 ? warnings : FieldValue.delete(),
        },
        { merge: true }
    );
}

export async function setDesignV3Result(
    brandId: string,
    designId: string,
    url: string,
    posterUrl?: string,
    /** Set when the design is linked to a post: the film lands on it. */
    contentId?: string
): Promise<void> {
    // Design first, content second. `renderUrl` on the design is what the app
    // reads as "this film has been exported", and `attachments` on the content
    // is what actually publishes. Writing the design first means a crash
    // between the two leaves a film marked rendered but unattached — visible
    // and retryable — rather than a post carrying a video nothing points at.
    await designRef(brandId, designId).set(
        {
            renderStatus: RenderStatus.Done,
            renderProgress: 1,
            renderUrl: url,
            ...(posterUrl ? { posterUrl } : {}),
            renderedAt: Date.now(),
            renderError: FieldValue.delete(),
            updatedAt: Date.now(),
        },
        { merge: true }
    );

    if (!contentId) return;

    // The same attachment shape v2 writes, because the publish pipeline reads
    // it and knows nothing about which studio produced the file.
    //
    // designRef is deliberately NOT written. It points at a v2 revision, and
    // claiming one exists for a v3 film would leave the content pointing at a
    // document that was never created. designV3Ref says where it really came
    // from, and `attachments` is what publishes either way.
    await contentRef(brandId, contentId).set(
        {
            attachments: [
                { type: "video", playUrl: url, ...(posterUrl ? { thumbUrl: posterUrl } : {}) },
            ],
            designV3Ref: { designId, renderUrl: url, renderedAt: Date.now() },
            updatedAt: Date.now(),
        },
        { merge: true }
    );
}

/**
 * Preview state, written by the hfpreview job.
 *
 * Separate fields from the render's, because the two run independently and a
 * shared `status` would mean one clobbering the other's — a user watching a
 * filmstrip appear while a render runs needs both to be true at once.
 */
export async function setDesignV3PreviewProgress(
    brandId: string,
    designId: string,
    fraction: number
): Promise<void> {
    const clamped = Math.min(Math.max(fraction, 0), 1);
    await designRef(brandId, designId).set(
        { previewStatus: "running", previewProgress: clamped },
        { merge: true }
    );
}

export async function setDesignV3PreviewFrames(
    brandId: string,
    designId: string,
    frames: { url: string; timeMs: number }[]
): Promise<void> {
    if (frames.length === 0) {
        // Marking an empty filmstrip "done" would read to the user as "your
        // design is blank" rather than "we could not capture it".
        await markDesignV3PreviewFailed(brandId, designId, "We could not capture any frames from this design.");
        return;
    }
    await designRef(brandId, designId).set(
        {
            previewStatus: "done",
            previewProgress: 1,
            previewFrames: frames,
            previewedAt: Date.now(),
            previewError: FieldValue.delete(),
            // With the reason, not after it. A design that passes while still
            // carrying the last run's findings is one the authoring job would
            // rewrite for no reason.
            previewFailure: FieldValue.delete(),
            previewFindings: FieldValue.delete(),
        },
        { merge: true }
    );
}

/**
 * Record a failed preparation.
 *
 * ── Why the KIND of failure is written, not just the reason ────────────────
 * `previewError` is a sentence for a person, and a person can tell "the words
 * are unreadable against the picture" from "the render queue is down". The
 * authoring job cannot: it reads this document, and a string match on English
 * is not a contract. So a gate failure is marked as one.
 *
 * That distinction is what the automatic rewrite turns on. A film the gate
 * measured a defect IN is worth writing again with the findings in hand; a
 * preparation that fell over on infrastructure is not, and re-running a
 * frontier model against it would spend the org's tokens on a fault that has
 * nothing to do with the film.
 *
 * Passing no findings CLEARS both fields rather than leaving them. A design
 * that failed the gate, was rewritten, and then failed on infrastructure
 * would otherwise still be carrying "check" from the earlier run — and the
 * authoring job would rewrite it a second time over findings that no longer
 * describe anything.
 */
/**
 * A film the gate was happy with whose media could not be made.
 *
 * ── Why this is written at all ──────────────────────────────────────────
 * It used to be a warning, and warnings were never written anywhere: the
 * preview returned them and the caller dropped them on the floor. A film
 * whose voiceover was refused with 402 insufficient_credit finished
 * "successfully" and played in silence, with nothing on the screen or in
 * the chat saying why — which is exactly how a tool comes to feel broken
 * rather than honest.
 *
 * ⚠️ previewFailure is "media", NOT "check". The authoring job rewrites a
 * film on a check failure, and rewriting one over an empty wallet would
 * spend a frontier-model call on a fault the film did not cause and
 * cannot fix. The Go side filters on exactly this value.
 *
 * The frames stay. What was made is still worth looking at; it is simply
 * not finished, and the status says so.
 */
/**
 * mediaFailureReason is the one sentence the studio shows for a film whose
 * media did not all come through.
 *
 * ⚠️ A COST refusal is not a missing file, and it wins.
 *
 * The summary form ("missing 3 things it asked for") is right for media that
 * failed and wrong for a credit ceiling: nothing is missing, the film was
 * simply not paid for, and every other entry in the list is a consequence of
 * that one. It also has to be the REASON rather than a finding, because
 * `previewError` is what the studio renders (components/designs/design-status.ts
 * in trendly-brands) and `previewFindings` is not — summarised, the only
 * sentence the user can act on would never reach them. The standing
 * entitlements rule is that a gate is enforced AND warned on both sides, and
 * the backend refusing silently is exactly the half it forbids.
 *
 * Pure and exported so the two halves of that contract can be pinned without
 * a Firestore write.
 */
export function mediaFailureReason(problems: string[]): string {
    const cost = problems.find((p) => p.includes(COST_REFUSAL));
    if (cost !== undefined) return cost;
    if (problems.length === 1) return `This film is missing something it asked for — ${problems[0]}`;
    return `This film is missing ${problems.length} things it asked for.`;
}

export async function markDesignV3PreviewIncomplete(
    brandId: string,
    designId: string,
    problems: string[]
): Promise<void> {
    if (problems.length === 0) return;
    const reason = mediaFailureReason(problems);
    await designRef(brandId, designId).set(
        {
            previewStatus: "failed",
            previewError: reason,
            previewFailure: "media",
            previewFindings: problems.slice(0, 12),
        },
        { merge: true }
    );
}

export async function markDesignV3PreviewFailed(
    brandId: string,
    designId: string,
    reason: string,
    findings?: string[]
): Promise<void> {
    const gated = findings !== undefined && findings.length > 0;
    await designRef(brandId, designId).set(
        {
            previewStatus: "failed",
            previewError: reason,
            previewFailure: gated ? "check" : FieldValue.delete(),
            // Capped. The authoring job puts these in a prompt, and a project
            // with a broken root can raise a finding per element.
            previewFindings: gated ? findings.slice(0, 12) : FieldValue.delete(),
        },
        { merge: true }
    );
}
