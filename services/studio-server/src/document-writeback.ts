/**
 * Carrying the studio's edits back to Trendly.
 *
 * ── Why this exists, and why it is not a PersistAdapter ──────────────────
 *
 * The SDK has a `PersistAdapter` (read/write/flush/listVersions/loadFrom) and
 * it looks like the obvious seam for this. It is not the one on our path.
 * The studio writes through `studio-server`'s own routes — `PUT
 * /projects/:id/files/*`, the file-mutation and gsap-mutation routes, upload
 * — and those write to `project.dir` with fs. `StudioApiAdapter` has no write
 * hook of any kind, and the SDK's own persist-queue doc says an embedded host
 * "owns persistence — do not use this module".
 *
 * So without something here, every edit the studio makes lands in a temporary
 * directory and is lost.
 *
 * What upstream does offer is a change signal, by design and by name: a
 * middleware called `forgetSignatureAfterWrite` calls
 * `invalidateProjectSignature(dir)` after every non-GET request on a project.
 * That is the hook this hangs on.
 *
 * ── What it still borrows from the persist contract ──────────────────────
 *
 * The failure rule, which is the valuable part: a failed write arrives as an
 * event, NOT as a thrown exception. A studio write must not 500 because the
 * push back to Trendly failed — the user's document is still on screen and
 * still theirs. So `push` never rejects, and every failure is reported.
 *
 * One push in flight at a time, newest content winning. Two overlapping ones
 * would each allocate a revision, so the newest document could land as the
 * older one and the design would show the wrong film.
 */

import { readFile } from "node:fs/promises";
import path from "node:path";

import { TrendlyApiError, type TrendlyApi } from "./trendly-api.js";

/** The composition. Trendly keeps one per design. */
export const DOCUMENT_PATH = "index.html";

export interface WritebackErrorEvent {
    designId: string;
    error: Error;
    /**
     * Whether pushing the same document again could succeed. A composition
     * the engine refuses will be refused again; a bucket that would not
     * answer might.
     */
    retryable: boolean;
}

export interface DocumentWriteback {
    /**
     * The project's files changed on disk. Reads the composition and, if it
     * actually differs from the last one we know Trendly has, queues a push.
     *
     * Never rejects: a studio write must not fail because the push did.
     */
    onProjectChanged(projectDir: string): Promise<void>;
    /** Resolves once the push in flight AND the one queued behind it are done. */
    flush(): Promise<void>;
    /**
     * Seed what Trendly already has, at materialisation. Without this the
     * first studio write pushes back the document we just downloaded —
     * spending a revision to store what is already stored.
     */
    markKnown(content: string): void;
    on(event: "writeback:error", handler: (event: WritebackErrorEvent) => void): () => void;
    /** The revision each successful push produced, newest last. For tests and logging. */
    committed(): number[];
}

export function createDocumentWriteback(
    api: TrendlyApi,
    designId: string,
    /**
     * Told which prefix the commit produced, so the caller can take the new
     * revision as this directory's own. Without it the next request treats
     * the studio's own write as someone else's change, re-materialises, and
     * deletes the directory the studio is editing in.
     */
    onCommitted?: (prefix: string) => void,
): DocumentWriteback {
    const handlers = new Set<(event: WritebackErrorEvent) => void>();
    const revisions: number[] = [];

    let known: string | null = null;
    let inFlight: Promise<void> | null = null;
    /** The project directory with an uncarried change, if any. */
    let dirty: string | null = null;
    /** Callers waiting on the cycle that will consume `dirty`. */
    let waiting: Array<() => void> = [];

    const emit = (error: unknown, retryable: boolean) => {
        const e: WritebackErrorEvent = {
            designId,
            error: error instanceof Error ? error : new Error(String(error)),
            retryable,
        };
        for (const h of handlers) {
            try {
                h(e);
            } catch {
                // A listener that throws is its own problem. Letting it
                // escape would turn a reported failure back into the thrown
                // exception this module exists to avoid.
            }
        }
    };

    /**
     * Reads the composition and commits it, if it differs from what Trendly
     * already has.
     *
     * ── Why the read happens HERE and not when the signal fires ───────────
     * It used to read in `onProjectChanged`. Two signals arriving together
     * then each had their own pending `readFile`, and those can resolve out
     * of order — the earlier read, carrying the OLDER document, could land
     * second and overwrite the newer one. The result was a design whose
     * newest revision was an older film than the one before it.
     *
     * Reading inside this step makes that impossible: there is one read per
     * commit, they are serialized, and the last one always sees the newest
     * bytes on disk.
     */
    const commitFromDisk = async (projectDir: string): Promise<void> => {
        let content: string;
        try {
            content = await readFile(path.join(projectDir, DOCUMENT_PATH), "utf8");
        } catch {
            // The signal fires after every non-GET, including ones that
            // touch no file and ones that failed. A project with no
            // composition on disk is not an error — there is nothing to
            // carry back.
            return;
        }
        // It also fires on writes that leave the composition alone —
        // `PUT /projects/:id/selection` is UI state. Pushing those would
        // spend a revision per click.
        if (content === known) return;

        try {
            const out = await api.putProjectDocument(designId, content);
            revisions.push(out.revision);
            if (out.projectPrefix) onCommitted?.(out.projectPrefix);
            // Only now: a document Trendly refused is not one it has, and
            // remembering it as known would silently drop the retry.
            known = content;
        } catch (err) {
            // 4xx is the document — the engine refused it and the previous
            // revision is untouched. Anything else is ours and might work
            // next time.
            const theirs = err instanceof TrendlyApiError && err.status >= 400 && err.status < 500;
            emit(err, !theirs);
        }
    };

    const pump = (): void => {
        if (inFlight || dirty === null) return;
        const dir = dirty;
        dirty = null;
        const release = waiting;
        waiting = [];
        inFlight = commitFromDisk(dir).finally(() => {
            inFlight = null;
            for (const r of release) r();
            pump();
        });
    };

    return {
        markKnown(content) {
            known = content;
        },

        onProjectChanged(projectDir) {
            // Only the fact that something changed, and where. The document
            // itself is read at commit time; see commitFromDisk.
            dirty = projectDir;
            return new Promise<void>((resolve) => {
                waiting.push(resolve);
                pump();
            });
        },

        async flush() {
            // Both halves. A flush that waited only for the commit in flight
            // would return with the newest document uncarried, which is the
            // opposite of what the caller asked.
            while (inFlight || dirty !== null) {
                pump();
                await inFlight;
            }
        },

        on(_event, handler) {
            handlers.add(handler);
            return () => {
                handlers.delete(handler);
            };
        },

        committed() {
            return [...revisions];
        },
    };
}
