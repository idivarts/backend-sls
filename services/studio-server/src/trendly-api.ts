/**
 * The Go API, as this service sees it.
 *
 * Every route here is one the brand app already calls, under the same
 * manager session and the same calendar privilege. Nothing in this file
 * knows what S3 or Firestore are, and that is the point: the authority over
 * who may read a brand's film stays in one place, in Go, rather than being
 * re-implemented in a second language where it could disagree.
 */

import { currentCaller } from "./request-context.js";

export interface DesignRevision {
    /** Counts from 1 and is never reused. */
    n: number;
    /** Where this revision's files are. The design's projectPrefix is a copy of exactly one of these. */
    prefix?: string;
    /** Epoch milliseconds. */
    at?: number;
    /** What wrote it: authoring, ai-edit, inspector, restore. */
    by?: string;
    note?: string;
}

export interface DesignSummary {
    id: string;
    name: string;
    projectPrefix?: string;
    durationMs?: number;
    format?: { width: number; height: number; fps: number };
    /**
     * Present on a single design, not in the list. This is what
     * `listVersions` answers with — the SDK's version keys are revision
     * numbers on this design.
     */
    revisions?: DesignRevision[];
}

export interface ProjectManifest {
    files: string[];
    /**
     * The revision pointer. A materialised directory is only valid for the
     * prefix it was built from — a restore moves the pointer, and a cache
     * keyed on the design id alone would then serve the old film forever.
     */
    prefix?: string;
    empty?: boolean;
}

export class TrendlyApiError extends Error {
    constructor(
        readonly status: number,
        readonly route: string,
        body: string,
    ) {
        super(`${route} answered ${status}: ${body.slice(0, 200)}`);
        this.name = "TrendlyApiError";
    }
}

export class TrendlyApi {
    /**
     * `fallbackBrandId` / `fallbackToken` are for running the studio on a
     * laptop against one brand, where there is no signed-in user to forward.
     * In a hosted studio both are absent and every request carries its own
     * caller — see `request-context.ts`. Holding no credential of its own is
     * the point: the Go guard stays the only authority (Concern 6), so a
     * compromise of this process leaks nothing.
     */
    constructor(
        private readonly base: string,
        private readonly fallbackBrandId?: string,
        private readonly fallbackToken?: string,
    ) {}

    /** The bearer token for this request. */
    private authToken(): string {
        const token = currentCaller()?.token ?? this.fallbackToken;
        if (!token) {
            throw new TrendlyApiError(401, "/", "no caller token on this request and no fallback configured");
        }
        return token;
    }

    /** The brand this request may act on. */
    brandId(): string {
        const brand = currentCaller()?.brandId ?? this.fallbackBrandId;
        if (!brand) {
            throw new TrendlyApiError(400, "/", "no brand on this request and no fallback configured");
        }
        return brand;
    }

    private designsBase(): string {
        return `${this.base}/api/design/brands/${encodeURIComponent(this.brandId())}/designs`;
    }

    private async call(url: string, accept: "json" | "bytes"): Promise<Response> {
        const res = await fetch(url, {
            headers: {
                Authorization: `Bearer ${this.authToken()}`,
                Accept: accept === "json" ? "application/json" : "*/*",
            },
        });
        if (!res.ok) {
            const body = await res.text().catch(() => "");
            throw new TrendlyApiError(res.status, new URL(url).pathname, body);
        }
        return res;
    }

    async listDesigns(): Promise<DesignSummary[]> {
        const res = await this.call(this.designsBase(), "json");
        const body = (await res.json()) as { designs?: DesignSummary[] };
        return body.designs ?? [];
    }

    async getDesign(designId: string): Promise<DesignSummary | null> {
        try {
            const res = await this.call(`${this.designsBase()}/${encodeURIComponent(designId)}`, "json");
            const body = (await res.json()) as { design?: DesignSummary };
            return body.design ?? null;
        } catch (err) {
            if (err instanceof TrendlyApiError && err.status === 404) return null;
            throw err;
        }
    }

    async projectManifest(designId: string): Promise<ProjectManifest | null> {
        try {
            const res = await this.call(
                `${this.designsBase()}/${encodeURIComponent(designId)}/project`,
                "json",
            );
            return (await res.json()) as ProjectManifest;
        } catch (err) {
            if (err instanceof TrendlyApiError && err.status === 404) return null;
            throw err;
        }
    }

    async projectFile(designId: string, relPath: string, revision?: number): Promise<Buffer | null> {
        const url =
            `${this.designsBase()}/${encodeURIComponent(designId)}/project/file` +
            `?path=${encodeURIComponent(relPath)}` +
            (revision === undefined ? "" : `&revision=${encodeURIComponent(String(revision))}`);
        try {
            const res = await this.call(url, "bytes");
            return Buffer.from(await res.arrayBuffer());
        } catch (err) {
            // A manifest read a moment ago can already be stale: a restore
            // moves the revision pointer and the file list with it. A missing
            // file is an ordinary answer, not a failure of this service.
            if (err instanceof TrendlyApiError && err.status === 404) return null;
            throw err;
        }
    }

    /**
     * Makes an edited composition the design's next revision.
     *
     * The document goes as the raw body rather than wrapped in JSON: the
     * alternative is escaping a whole composition into a string field and
     * back for no gain.
     *
     * A document that will not validate comes back 400 with the previous
     * revision untouched. That is the caller's to surface, not to retry —
     * retrying a composition the engine refuses just refuses again.
     */
    async putProjectDocument(
        designId: string,
        html: string,
    ): Promise<{ revision: number; previewUrl?: string; durationMs?: number; projectPrefix?: string }> {
        const url = `${this.designsBase()}/${encodeURIComponent(designId)}/project/document`;
        const res = await fetch(url, {
            method: "PUT",
            headers: {
                Authorization: `Bearer ${this.authToken()}`,
                "Content-Type": "text/html; charset=utf-8",
                Accept: "application/json",
            },
            body: html,
        });
        if (!res.ok) {
            const body = await res.text().catch(() => "");
            throw new TrendlyApiError(res.status, new URL(url).pathname, body);
        }
        return (await res.json()) as {
            revision: number;
            previewUrl?: string;
            durationMs?: number;
            projectPrefix?: string;
        };
    }
}
