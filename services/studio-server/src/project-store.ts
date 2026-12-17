import { createHash } from "node:crypto";
import { mkdir, readdir, rm, writeFile } from "node:fs/promises";
import path from "node:path";

import type { TrendlyApi } from "./trendly-api.js";
import { callerFingerprint, currentCaller } from "./request-context.js";

/**
 * A design's project, on disk.
 *
 * ── Why a directory at all ────────────────────────────────────────────────
 * `StudioApiAdapter` is directory-based: `resolveProject` returns a `dir`,
 * and `bundle`, `lintProject` and `rendersDir` are all given filesystem
 * paths. Upstream's own adapter serves a folder the user is editing, so this
 * is not an accident of their API — it is what the API is.
 *
 * A Trendly design is not a folder. It is a document plus an S3 prefix, read
 * through the Go API. So this materialises one: fetch the manifest, fetch
 * each file, write them under a working root, and hand upstream the path.
 *
 * ── Why the prefix is in the cache key ────────────────────────────────────
 * `ProjectPrefix` IS the revision pointer: restoring a revision moves it.
 * Keying a materialised directory on the design id alone would serve the
 * film from before the restore, forever, with nothing to show the user why.
 */

/**
 * The document a HyperFrames project is entered through. A project without
 * it is not a project, however many assets came down beside it.
 */
const ENTRY_FILE = "index.html";

export interface MaterialisedProject {
    dir: string;
    prefix: string;
    files: string[];
}

export class ProjectStore {
    private readonly inFlight = new Map<string, Promise<MaterialisedProject | null>>();
    private readonly done = new Map<string, MaterialisedProject>();

    constructor(
        private readonly api: TrendlyApi,
        private readonly workRoot: string,
    ) {}

    private dirFor(designId: string, prefix: string): string {
        // The prefix is an S3 key and is not a safe path segment, so it is
        // hashed rather than embedded. The design id stays readable, because
        // the first thing anyone debugging this wants is to know whose film
        // a directory holds.
        const stamp = createHash("sha256").update(prefix).digest("hex").slice(0, 16);
        return path.join(this.workRoot, `${designId}-${stamp}`);
    }

    /**
     * Take the design's new revision as this directory's own.
     *
     * Called after a write-back: the directory on disk IS the new revision —
     * it is where the document came from — so re-downloading it would at best
     * be pointless and at worst delete work in progress beside it.
     *
     * The directory keeps the name it was born with, which refers to the
     * earlier prefix. Cosmetic, and better than the alternative of moving a
     * directory out from under an editor that is writing into it.
     */
    adoptPrefix(designId: string, prefix: string): void {
        const already = this.done.get(designId);
        if (!already || !prefix) return;
        this.done.set(designId, { ...already, prefix });
    }

    /** The directory already materialised for this design, if any. */
    cached(designId: string): MaterialisedProject | undefined {
        return this.done.get(designId);
    }

    /**
     * Materialise, or return what is already on disk for the current
     * revision. Concurrent callers share one fetch: Studio opens a project
     * and immediately lints, bundles and thumbnails it, and three parallel
     * downloads of the same film would race each other's writes.
     */
    async ensure(designId: string): Promise<MaterialisedProject | null> {
        // Keyed by the CALLER as well as the design.
        //
        // Dedupe exists because the editor fires many requests at one project
        // on load, and materialising it twice would be waste. But two
        // DIFFERENT callers must never share a promise: the one that joins
        // would receive a directory without its own trip through the Go
        // guard, which is where authorization actually happens. Keying on the
        // caller keeps the dedupe where it helps — one user's burst — and
        // makes every distinct caller do its own authorized fetch.
        const key = `${designId}:${callerFingerprint(currentCaller())}`;

        const existing = this.inFlight.get(key);
        if (existing) return existing;

        const work = this.fetchInto(designId).finally(() => {
            this.inFlight.delete(key);
        });
        this.inFlight.set(key, work);
        return work;
    }

    private async fetchInto(designId: string): Promise<MaterialisedProject | null> {
        const manifest = await this.api.projectManifest(designId);
        if (!manifest) return null;

        const prefix = manifest.prefix ?? "";
        // A design with no project yet is a real state, not an error: it
        // exists from creation and the director writes its files later. It
        // gets an empty directory so the editor can open it and say so.
        const dir = this.dirFor(designId, prefix || "empty");

        const already = this.done.get(designId);
        // Compared on the PREFIX, not the directory.
        //
        // A write-back moves the design to a new revision, so the prefix a
        // moment later is not the one this directory was born under. Comparing
        // directories would make every studio write look like someone else's
        // change: the next request would materialise a fresh directory, delete
        // the one the studio is editing in, and lose the write that had just
        // landed in it. `adoptPrefix` is how the write-back says "this new
        // revision is the one I wrote, from this directory".
        if (already && already.prefix === prefix) return already;

        // Written fresh rather than merged into whatever is there. A
        // directory left from an older revision could otherwise contribute a
        // file this revision deleted, and the film would render with a scene
        // nobody can find in the project.
        await rm(dir, { recursive: true, force: true });
        await mkdir(dir, { recursive: true });

        const written: string[] = [];
        for (const rel of manifest.files ?? []) {
            const bytes = await this.api.projectFile(designId, rel);
            if (!bytes) continue;
            const dest = path.join(dir, rel);
            // Belt and braces. The Go side already refuses a path that
            // climbs out of the project, but this process writes to a real
            // filesystem and should not depend on a check made elsewhere.
            if (!isInside(dir, dest)) continue;
            await mkdir(path.dirname(dest), { recursive: true });
            await writeFile(dest, bytes);
            written.push(rel);
        }

        // ── The film has to actually be here ─────────────────────────────
        // A 404 on a single file is routine: a restore can move the revision
        // pointer between reading the manifest and reading the files. What is
        // NOT routine is returning a directory that is missing the document
        // the film is made of, because upstream will accept it, `bundle` will
        // throw, the throw will be swallowed, and the user will be shown an
        // empty editor for a design that is perfectly intact.
        const listed = manifest.files ?? [];
        const entryListed = listed.includes(ENTRY_FILE);
        if (listed.length > 0 && written.length === 0) {
            return null;
        }
        if (entryListed && !written.includes(ENTRY_FILE)) {
            return null;
        }

        const out: MaterialisedProject = { dir, prefix, files: written };
        this.done.set(designId, out);
        // Every earlier revision of THIS design is now dead weight: the
        // directory name carries the prefix, so a re-author or a restore
        // leaves its predecessor behind with a full copy of the project,
        // media included, that nothing will ever read again.
        await this.sweepOldRevisions(designId, dir);
        return out;
    }

    /**
     * Remove directories this design left behind under other prefixes.
     *
     * Awaited, though it is only cleanup. Fire-and-forget made the state on
     * disk depend on timing — the test for this caught exactly that — and a
     * readdir is nothing next to the project download that just finished. It
     * still swallows its own errors: a leftover directory costs disk, and
     * failing to delete one is never a reason to refuse to open a film.
     */
    private async sweepOldRevisions(designId: string, keep: string): Promise<void> {
        try {
            const entries = await readdir(this.workRoot, { withFileTypes: true });
            await Promise.all(
                entries
                    .filter((e) => e.isDirectory() && e.name.startsWith(`${designId}-`))
                    .map((e) => path.join(this.workRoot, e.name))
                    .filter((dir) => dir !== keep)
                    .map((dir) => rm(dir, { recursive: true, force: true })),
            );
        } catch {
            // The work root may not exist yet on the very first open.
        }
    }

    /** Forget a design, so the next open fetches it again. */
    forget(designId: string): void {
        this.done.delete(designId);
    }
}

export function isInside(root: string, candidate: string): boolean {
    const rel = path.relative(path.resolve(root), path.resolve(candidate));
    return rel !== "" && !rel.startsWith("..") && !path.isAbsolute(rel);
}
