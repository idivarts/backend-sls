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
    /**
     * A brand to fall back on when a request names none.
     *
     * For running the studio on a laptop against one brand. A hosted studio
     * leaves this unset and every request carries its own brand.
     */
    brandId?: string;
    /**
     * A manager session token to fall back on when a request carries none.
     *
     * Also laptop-only, and deliberately so: a process holding one token is
     * a process that can read every design that token can reach. Hosted, the
     * SPA forwards the signed-in user's own token per request and this
     * service holds no credential at all — see `request-context.ts`.
     */
    token?: string;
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
        // Optional. Absent is the hosted shape, not a misconfiguration.
        brandId: process.env.TRENDLY_BRAND_ID || undefined,
        token: process.env.TRENDLY_TOKEN || undefined,
        workRoot: process.env.STUDIO_WORK_ROOT ?? "/tmp/trendly-studio",
        port: Number(process.env.PORT ?? 7781),
        runtimeUrl: process.env.STUDIO_RUNTIME_URL ?? "/api/__hyperframes/runtime.js",
    };
}
