/**
 * The write-back, which is the only thing standing between a studio edit and
 * a temporary directory nobody reads again.
 *
 * The rule under test everywhere here: a failure is an event, never a thrown
 * exception. A studio write must not 500 because the push to Trendly failed.
 */

import assert from "node:assert/strict";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer, type Server } from "node:http";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, test } from "node:test";

import { createDocumentWriteback, type WritebackErrorEvent } from "./document-writeback.js";
import { TrendlyApi } from "./trendly-api.js";

const BRAND = "brand-1";
const DESIGN = "design-1";

interface StandIn {
    api: TrendlyApi;
    /** Every document the API was asked to commit, in order. */
    writes: string[];
    failWith: number | null;
    /** When set, the next commit parks until the returned release is called. */
    parkNext: boolean;
    release: (() => void) | null;
}

const servers: Server[] = [];
const dirs: string[] = [];

function standIn(): Promise<StandIn> {
    const state: StandIn = { api: null as never, writes: [], failWith: null, parkNext: false, release: null };

    const server = createServer((req, res) => {
        const url = new URL(req.url ?? "/", "http://127.0.0.1");
        if (
            req.method === "PUT" &&
            url.pathname === `/api/design/brands/${BRAND}/designs/${DESIGN}/project/document`
        ) {
            const chunks: Buffer[] = [];
            req.on("data", (c: Buffer) => chunks.push(c));
            req.on("end", () => {
                const finish = () => {
                    if (state.failWith !== null) {
                        res.writeHead(state.failWith, { "content-type": "application/json" });
                        res.end(JSON.stringify({ error: "refused" }));
                        return;
                    }
                    state.writes.push(Buffer.concat(chunks).toString("utf8"));
                    res.writeHead(200, { "content-type": "application/json" });
                    res.end(JSON.stringify({ revision: state.writes.length + 1 }));
                };
                if (state.parkNext) {
                    state.parkNext = false;
                    state.release = finish;
                } else {
                    finish();
                }
            });
            return;
        }
        res.writeHead(404);
        res.end("{}");
    });

    servers.push(server);
    return new Promise((resolve) => {
        server.listen(0, "127.0.0.1", () => {
            const port = (server.address() as { port: number }).port;
            state.api = new TrendlyApi(`http://127.0.0.1:${port}`, BRAND, "a-token");
            resolve(state);
        });
    });
}

async function projectDir(doc?: string): Promise<string> {
    const dir = await mkdtemp(path.join(tmpdir(), "writeback-"));
    dirs.push(dir);
    if (doc !== undefined) await writeFile(path.join(dir, "index.html"), doc, "utf8");
    return dir;
}

afterEach(async () => {
    while (servers.length) {
        const s = servers.pop();
        await new Promise<void>((done) => s?.close(() => done()));
    }
    while (dirs.length) {
        const d = dirs.pop();
        if (d) await rm(d, { recursive: true, force: true });
    }
});

test("an edited composition is carried back and becomes a revision", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>edited by the studio</html>");
    const w = createDocumentWriteback(s.api, DESIGN);

    await w.onProjectChanged(dir);
    await w.flush();

    assert.deepEqual(s.writes, ["<html>edited by the studio</html>"]);
    assert.deepEqual(w.committed(), [2], "the API's revision number came back");
});

test("the document we just downloaded is not pushed back", async () => {
    const s = await standIn();
    const doc = "<html>as materialised</html>";
    const dir = await projectDir(doc);
    const w = createDocumentWriteback(s.api, DESIGN);

    // What `resolveProject` does after materialising.
    w.markKnown(doc);

    await w.onProjectChanged(dir);
    await w.flush();

    assert.deepEqual(s.writes, [], "no revision spent storing what Trendly already has");
});

test("a write that leaves the composition alone pushes nothing", async () => {
    const s = await standIn();
    const doc = "<html>unchanged</html>";
    const dir = await projectDir(doc);
    const w = createDocumentWriteback(s.api, DESIGN);
    w.markKnown(doc);

    // The signal fires after EVERY non-GET, and `PUT /projects/:id/selection`
    // is UI state. Pushing those would spend a revision per click.
    for (let i = 0; i < 5; i++) await w.onProjectChanged(dir);
    await w.flush();

    assert.deepEqual(s.writes, []);
});

test("a refused composition is reported, not thrown, and the next edit still works", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>broken");
    const w = createDocumentWriteback(s.api, DESIGN);
    const seen: WritebackErrorEvent[] = [];
    w.on("writeback:error", (e) => seen.push(e));

    s.failWith = 400;
    await w.onProjectChanged(dir); // must not reject
    await w.flush();

    assert.equal(seen.length, 1);
    assert.equal(seen[0]?.retryable, false, "a document the engine refuses will be refused again");
    assert.deepEqual(w.committed(), []);

    // The session survives it.
    s.failWith = null;
    await writeFile(path.join(dir, "index.html"), "<html>fixed</html>", "utf8");
    await w.onProjectChanged(dir);
    await w.flush();
    assert.deepEqual(s.writes, ["<html>fixed</html>"]);
});

test("a refused document is not remembered as pushed", async () => {
    const s = await standIn();
    const doc = "<html>refused once</html>";
    const dir = await projectDir(doc);
    const w = createDocumentWriteback(s.api, DESIGN);
    w.on("writeback:error", () => {});

    s.failWith = 400;
    await w.onProjectChanged(dir);
    await w.flush();

    // The same content must still be pushable: Trendly does not have it.
    // Remembering a refused document as known would silently drop the retry.
    s.failWith = null;
    await w.onProjectChanged(dir);
    await w.flush();
    assert.deepEqual(s.writes, [doc]);
});

test("a bucket that would not answer is reported as retryable", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>fine</html>");
    const w = createDocumentWriteback(s.api, DESIGN);
    const seen: WritebackErrorEvent[] = [];
    w.on("writeback:error", (e) => seen.push(e));

    s.failWith = 502;
    await w.onProjectChanged(dir);
    await w.flush();

    assert.equal(seen[0]?.retryable, true);
});

test("a listener that throws does not become the exception this avoids", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>fine</html>");
    const w = createDocumentWriteback(s.api, DESIGN);
    w.on("writeback:error", () => {
        throw new Error("a listener misbehaving");
    });

    s.failWith = 400;
    await w.onProjectChanged(dir); // must not reject
    await w.flush();
});

test("an unsubscribed listener stops hearing", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>fine</html>");
    const w = createDocumentWriteback(s.api, DESIGN);
    const seen: WritebackErrorEvent[] = [];
    const off = w.on("writeback:error", (e) => seen.push(e));
    off();

    s.failWith = 400;
    await w.onProjectChanged(dir);
    await w.flush();
    assert.equal(seen.length, 0);
});

test("overlapping pushes commit one at a time, newest content winning", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>one</html>");
    const w = createDocumentWriteback(s.api, DESIGN);

    s.parkNext = true;
    const first = w.onProjectChanged(dir);
    await new Promise((r) => setTimeout(r, 20));
    assert.ok(s.release, "the stand-in parked the first push");

    await writeFile(path.join(dir, "index.html"), "<html>two</html>", "utf8");
    const second = w.onProjectChanged(dir);
    await new Promise((r) => setTimeout(r, 5));
    await writeFile(path.join(dir, "index.html"), "<html>three</html>", "utf8");
    const third = w.onProjectChanged(dir);

    s.release?.();
    await Promise.all([first, second, third]);
    await w.flush();

    // Two commits, not three. The middle document was already stale when the
    // third arrived, and spending a revision on it would put an older film in
    // the history.
    assert.deepEqual(s.writes, ["<html>one</html>", "<html>three</html>"]);
});

test("flush waits for the queued push too, not just the one in flight", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>one</html>");
    const w = createDocumentWriteback(s.api, DESIGN);

    s.parkNext = true;
    void w.onProjectChanged(dir);
    await new Promise((r) => setTimeout(r, 20));
    await writeFile(path.join(dir, "index.html"), "<html>two</html>", "utf8");
    void w.onProjectChanged(dir);

    s.release?.();
    await w.flush();

    assert.equal(s.writes.at(-1), "<html>two</html>", "the newest document was committed before flush returned");
});

test("a project with no composition on disk carries nothing back", async () => {
    const s = await standIn();
    const dir = await projectDir(); // no index.html
    const w = createDocumentWriteback(s.api, DESIGN);
    const seen: WritebackErrorEvent[] = [];
    w.on("writeback:error", (e) => seen.push(e));

    await w.onProjectChanged(dir);
    await w.flush();

    assert.deepEqual(s.writes, []);
    // Not an error either: the signal fires after writes that touch no file
    // and after ones that failed.
    assert.deepEqual(seen, []);
});

test("after a burst of edits, what Trendly has is what is on disk", async () => {
    const s = await standIn();
    const dir = await projectDir("<html>0</html>");
    const w = createDocumentWriteback(s.api, DESIGN);

    // The invariant the earlier design broke: with a read per signal, two
    // reads could resolve out of order and the OLDER document could land
    // last, leaving the design's newest revision older than the one before.
    const pending: Array<Promise<void>> = [];
    for (let i = 1; i <= 12; i++) {
        await writeFile(path.join(dir, "index.html"), `<html>${i}</html>`, "utf8");
        pending.push(w.onProjectChanged(dir));
    }
    await Promise.all(pending);
    await w.flush();

    assert.equal(s.writes.at(-1), "<html>12</html>", "the last thing committed is the last thing written");
    assert.ok(s.writes.length <= 12, "coalesced rather than one revision per signal");
});
