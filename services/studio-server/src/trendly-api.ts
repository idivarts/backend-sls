/**
 * The Go API, as this service sees it.
 *
 * Every route here is one the brand app already calls, under the same
 * manager session and the same calendar privilege. Nothing in this file
 * knows what S3 or Firestore are, and that is the point: the authority over
 * who may read a brand's film stays in one place, in Go, rather than being
 * re-implemented in a second language where it could disagree.
 */

export interface DesignSummary {
    id: string;
    name: string;
    projectPrefix?: string;
    durationMs?: number;
    format?: { width: number; height: number; fps: number };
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
    constructor(
        private readonly base: string,
        private readonly brandId: string,
        private readonly token: string,
    ) {}

    private designsBase(): string {
        return `${this.base}/api/design/brands/${encodeURIComponent(this.brandId)}/designs`;
    }

    private async call(url: string, accept: "json" | "bytes"): Promise<Response> {
        const res = await fetch(url, {
            headers: {
                Authorization: `Bearer ${this.token}`,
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

    async projectFile(designId: string, relPath: string): Promise<Buffer | null> {
        const url =
            `${this.designsBase()}/${encodeURIComponent(designId)}/project/file` +
            `?path=${encodeURIComponent(relPath)}`;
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
}
