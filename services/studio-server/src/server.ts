import { pathToFileURL } from "node:url";

import { serve } from "@hono/node-server";
import { createStudioApi } from "@hyperframes/studio-server";

import { loadConfig } from "./config.js";
import { createTrendlyAdapter } from "./adapter.js";
import { ProjectStore } from "./project-store.js";
import { TrendlyApi } from "./trendly-api.js";

/**
 * Trendly's studio-server.
 *
 * The whole HTTP surface is `createStudioApi`'s — every route Studio talks
 * to is upstream's, unchanged. What Trendly supplies is the adapter beneath
 * it, and nothing else. If this file ever grows routes of its own, that is
 * the signal that something has been reimplemented which should have been
 * configured.
 */
export function buildServer() {
    const config = loadConfig();
    const api = new TrendlyApi(config.apiBase, config.brandId, config.token);
    const store = new ProjectStore(api, config.workRoot);
    const adapter = createTrendlyAdapter({ api, store, config });
    // No cast. `StudioApiAdapter` is not exported for a third-party adapter
    // to name, but it is still CHECKED here structurally — which is the
    // point. An earlier draft cast this to `never` and so switched off every
    // check at the one call site that joins our code to upstream's.
    const app = createStudioApi(adapter);
    return { app, config, adapter };
}

const isMain = process.argv[1] !== undefined && import.meta.url === pathToFileURL(process.argv[1]).href;
if (isMain) {
    const { app, config, adapter } = buildServer();
    const server = serve({ fetch: app.fetch, port: config.port }, (info) => {
        console.log(`[studio-server] listening on ${info.port}, brand ${config.brandId}`);
        console.log(`[studio-server] reading Trendly at ${config.apiBase}`);
    });

    // A push waiting when this process goes away is an edit the user made and
    // will not find again — the directory it lives in is temporary. So the
    // last thing this does is finish carrying them back.
    let closing = false;
    for (const signal of ["SIGINT", "SIGTERM"] as const) {
        process.on(signal, () => {
            if (closing) return;
            closing = true;
            server.close();
            adapter
                .flushWritebacks()
                .catch((err: unknown) => {
                    console.error(`[studio-server] a pending edit could not be carried back: ${String(err)}`);
                })
                .finally(() => process.exit(0));
        });
    }
}
