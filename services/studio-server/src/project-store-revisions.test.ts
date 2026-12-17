import assert from "node:assert/strict";
import { createServer, type Server } from "node:http";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";

import { ProjectStore } from "./project-store.js";
import { TrendlyApi } from "./trendly-api.js";

/**
 * What happens when the film on the server is not the film we started
 * downloading. Both cases here were real defects in the first draft of this
 * service, found in review rather than by anything going wrong.
 */

const BRAND = "brand-rev";
const DESIGN = "design-rev";
const TOKEN = "t";

const INDEX = `<!doctype html><html><body><div data-composition-id="main" data-duration="1000"></div></body></html>`;

/** Mutable, so a test can move the revision under the store's feet. */
let prefix = "attachments/brand-rev/designs/design-rev/rev-1";
let files: Record<string, string> = { "index.html": INDEX, "assets/a.txt": "a" };
/** When set, every file fetch 404s — a restore that landed mid-download. */
let filesGone = false;

let server: Server;
let base: string;
let workRoot: string;

before(async () => {
    server = createServer((req, res) => {
        const url = new URL(req.url ?? "/", "http://localhost");
        const designs = `/api/design/brands/${BRAND}/designs`;
        const json = (code: number, body: unknown) => {
            res.writeHead(code, { "content-type": "application/json" });
            res.end(JSON.stringify(body));
        };
        if (url.pathname === `${designs}/${DESIGN}/project`) {
            return json(200, { files: Object.keys(files), prefix });
        }
        if (url.pathname === `${designs}/${DESIGN}/project/file`) {
            if (filesGone) return json(404, { error: "gone" });
            const body = files[url.searchParams.get("path") ?? ""];
            if (body === undefined) return json(404, { error: "gone" });
            res.writeHead(200, { "content-type": "text/html" });
            return res.end(body);
        }
        return json(404, { error: "no such route" });
    });
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    const addr = server.address();
    if (!addr || typeof addr === "string") throw new Error("no address");
    base = `http://127.0.0.1:${addr.port}`;
    workRoot = await mkdtemp(path.join(tmpdir(), "studio-rev-test-"));
});

after(async () => {
    await new Promise<void>((r) => server.close(() => r()));
    await rm(workRoot, { recursive: true, force: true });
});

function store() {
    return new ProjectStore(new TrendlyApi(base, BRAND, TOKEN), workRoot);
}

test("a new revision does not leave the old directory behind", async () => {
    const s = store();

    prefix = "attachments/brand-rev/designs/design-rev/rev-1";
    const first = await s.ensure(DESIGN);
    assert.ok(first, "the first revision did not materialise");

    // Re-author or restore: the pointer moves, so the directory name does.
    prefix = "attachments/brand-rev/designs/design-rev/rev-2";
    files = { "index.html": INDEX.replace("1000", "2000") };
    const second = await s.ensure(DESIGN);
    assert.ok(second, "the second revision did not materialise");
    assert.notEqual(second.dir, first.dir, "a new prefix must get its own directory");

    const left = (await readdir(workRoot, { withFileTypes: true }))
        .filter((e) => e.isDirectory() && e.name.startsWith(`${DESIGN}-`))
        .map((e) => e.name);
    assert.deepEqual(
        left,
        [path.basename(second.dir)],
        `expected only the current revision on disk, found ${left.join(", ")}`,
    );
});

test("a project whose entry document never arrived is not resolvable", async () => {
    const s = store();
    prefix = "attachments/brand-rev/designs/design-rev/rev-3";
    files = { "index.html": INDEX };
    filesGone = true;
    try {
        const out = await s.ensure(DESIGN);
        // The alternative — returning a directory with no film in it — is
        // what showed the user an empty editor for an intact design.
        assert.equal(out, null, "expected no project rather than an empty one");
    } finally {
        filesGone = false;
    }
});
