/**
 * What this service needs to know, read once.
 *
 * Everything here is a Trendly address or a Trendly credential. There is
 * deliberately no bucket, no Firestore project and no AWS key: the adapter's
 * single rule is that it reaches Trendly only through the Go API, and the
 * cheapest way to keep a rule like that is to give the process nothing it
 * could break it with.
 */
export interface StudioServerConfig {
    /** Base of the Go API, e.g. https://be.trendly.now/dev */
    apiBase: string;
    /** The brand whose designs this server serves. */
    brandId: string;
    /**
     * A manager session token for `brandId`.
     *
     * ONE token for the whole process, which is the honest shape for now:
     * `createStudioApi` hands the adapter no request context, so there is
     * nowhere for a per-user token to arrive. Making this per-request is
     * Phase 6 work, where the SPA is hosted inside the brand app and a real
     * session exists to borrow.
     */
    token: string;
    /** Where project directories are materialised. */
    workRoot: string;
    port: number;
    /**
     * The hyperframe runtime JS, injected into preview HTML.
     *
     * Trendly self-hosts this on its own CloudFront, which is why it is
     * configuration rather than a constant: `pkg/hfproject/player.go` pins a
     * version independently of the CLI, and this is the seam that lets the
     * two stop drifting (Phase 0 finding).
     */
    runtimeUrl: string;
}

function required(name: string): string {
    const v = process.env[name];
    if (!v) throw new Error(`${name} is required`);
    return v;
}

export function loadConfig(): StudioServerConfig {
    return {
        apiBase: required("TRENDLY_API_BASE").replace(/\/+$/, ""),
        brandId: required("TRENDLY_BRAND_ID"),
        token: required("TRENDLY_TOKEN"),
        workRoot: process.env.STUDIO_WORK_ROOT ?? "/tmp/trendly-studio",
        port: Number(process.env.PORT ?? 7781),
        runtimeUrl: process.env.STUDIO_RUNTIME_URL ?? "/api/__hyperframes/runtime.js",
    };
}
