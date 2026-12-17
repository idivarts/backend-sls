import assert from "node:assert/strict";
import { createServer, type Server } from "node:http";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";

import { createTrendlyAdapter, stripPlayerRuntime } from "./adapter.js";
import type { StudioServerConfig } from "./config.js";
import { ProjectStore } from "./project-store.js";
import { TrendlyApi } from "./trendly-api.js";
import { toProjectId } from "./project-id.js";

/**
 * The adapter, against a stand-in for the Go API.
 *
 * A stand-in rather than a mock of the adapter's own calls: what is worth
 * testing here is that the adapter goes over HTTP for everything, carries the
 * session, and turns what comes back into a directory upstream can bundle.
 * Mocking at the method boundary would assert the shape of this file instead
 * of the shape of the contract.
 *
 * The routes it serves are exactly the ones project_files.go registers.
 */

const BRAND = "brand-under-test";
const DESIGN = "design-under-test";
const PREFIX = `attachments/${BRAND}/designs/${DESIGN}/rev-3`;
const TOKEN = "test-session-token";

// A real, minimal HyperFrames project: one composition with a duration and
// something on screen. Small enough to read, complete enough that the
// upstream bundler and linter have something true to say about it.
const INDEX_HTML = `<!doctype html>
<html>
  <head><meta charset="utf-8" /><title>Test film</title></head>
  <body>
    <div data-composition-id="main" data-duration="3000" style="width:1080px;height:1920px;background:#054463">
      <h1 data-scene="one" data-start="0" data-duration="3000" style="color:#fff">Hello</h1>
    </div>
  </body>
</html>
`;
const FILES: Record<string, string> = { "index.html": INDEX_HTML };

/** Every request the stand-in saw, so the test can assert on authorisation. */
const seen: { url: string; auth: string | undefined }[] = [];

/** Every composition the stand-in was asked to commit, in order. */
const committed: string[] = [];

/**
 * The design's current revision prefix, which a commit moves — exactly as
 * the real API does. This is what makes the re-materialisation hazard
 * reachable in a test.
 */
let currentPrefix = PREFIX;

let server: Server;
let base: string;
let workRoot: string;

before(async () => {
    server = createServer((req, res) => {
        const url = new URL(req.url ?? "/", "http://localhost");
        seen.push({ url: url.pathname + url.search, auth: req.headers.authorization });

        // The session is not decoration: every one of these routes sits
        // behind a manager session in Go, so an adapter that forgot to send
        // it would pass a test that let it through.
        if (req.headers.authorization !== `Bearer ${TOKEN}`) {
            res.writeHead(401, { "content-type": "application/json" });
            res.end(JSON.stringify({ error: "no session" }));
            return;
        }

        const designs = `/api/design/brands/${BRAND}/designs`;
        const json = (code: number, body: unknown) => {
            res.writeHead(code, { "content-type": "application/json" });
            res.end(JSON.stringify(body));
        };

        if (url.pathname === designs) {
            return json(200, { designs: [{ id: DESIGN, name: "Test film", projectPrefix: PREFIX }] });
        }
        if (url.pathname === `${designs}/${DESIGN}`) {
            return json(200, { design: { id: DESIGN, name: "Test film", projectPrefix: currentPrefix } });
        }
        if (url.pathname === `${designs}/${DESIGN}/project`) {
            return json(200, { files: Object.keys(FILES), prefix: currentPrefix });
        }
        if (req.method === "PUT" && url.pathname === `${designs}/${DESIGN}/project/document`) {
            const chunks: Buffer[] = [];
            req.on("data", (c: Buffer) => chunks.push(c));
            req.on("end", () => {
                committed.push(Buffer.concat(chunks).toString("utf8"));
                const n = committed.length + 1;
                currentPrefix = `design-projects/${BRAND}/${DESIGN}/revisions/${n}`;
                json(200, { revision: n, projectPrefix: currentPrefix });
            });
            return;
        }
        if (url.pathname === `${designs}/${DESIGN}/project/file`) {
            const rel = url.searchParams.get("path") ?? "";
            const body = FILES[rel];
            if (body === undefined) return json(404, { error: "no such file in this project" });
            res.writeHead(200, { "content-type": "text/html" });
            return res.end(body);
        }
        return json(404, { error: "no such route" });
    });

    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const addr = server.address();
    if (!addr || typeof addr === "string") throw new Error("no address");
    base = `http://127.0.0.1:${addr.port}`;
    workRoot = await mkdtemp(path.join(tmpdir(), "studio-adapter-test-"));
});

after(async () => {
    await new Promise<void>((resolve) => server.close(() => resolve()));
    await rm(workRoot, { recursive: true, force: true });
});

function build() {
    const config: StudioServerConfig = {
        apiBase: base,
        brandId: BRAND,
        token: TOKEN,
        workRoot,
        port: 0,
        runtimeUrl: "/__hyperframes/runtime.js",
    };
    const api = new TrendlyApi(config.apiBase, config.brandId, config.token);
    const store = new ProjectStore(api, config.workRoot);
    return { adapter: createTrendlyAdapter({ api, store, config }), store };
}

test("listProjects reads the brand's designs over the API", async () => {
    const { adapter } = build();
    const projects = await adapter.listProjects();
    assert.equal(projects.length, 1);
    assert.equal(projects[0].id, toProjectId({ brandId: BRAND, designId: DESIGN }));
    assert.equal(projects[0].title, "Test film");

    // Listing must not download films. Studio asks for this on every load,
    // and a brand with fifty designs would otherwise fetch fifty projects.
    assert.equal(
        seen.some((r) => r.url.includes("/project")),
        false,
        "listProjects fetched project files",
    );
});

test("resolveProject materialises the project into a directory", async () => {
    const { adapter } = build();
    const id = toProjectId({ brandId: BRAND, designId: DESIGN });
    const project = await adapter.resolveProject(id);

    assert.ok(project, "expected the project to resolve");
    assert.equal(project.id, id);
    assert.equal(project.title, "Test film");
    assert.ok(existsSync(path.join(project.dir, "index.html")), "index.html was not written");

    const written = await readFile(path.join(project.dir, "index.html"), "utf8");
    assert.equal(written, INDEX_HTML, "the materialised file is not what the API served");
});

test("resolveProject refuses an id for another brand", async () => {
    const { adapter } = build();
    const other = await adapter.resolveProject(toProjectId({ brandId: "someone-else", designId: DESIGN }));
    assert.equal(other, null);
});

test("resolveProject is null for a design that does not exist", async () => {
    const { adapter } = build();
    const missing = await adapter.resolveProject(toProjectId({ brandId: BRAND, designId: "nope" }));
    assert.equal(missing, null);
});

test("bundle produces a single HTML document from the materialised project", async () => {
    const { adapter } = build();
    const project = await adapter.resolveProject(toProjectId({ brandId: BRAND, designId: DESIGN }));
    assert.ok(project);

    const html = await adapter.bundle(project.dir);
    assert.ok(html, "expected a bundle");
    assert.match(html, /data-composition-id="main"/);
    assert.match(html, /Hello/);
});

test("lint answers for a single document", async () => {
    const { adapter } = build();
    const result = await adapter.lint(INDEX_HTML, { filePath: "index.html" });
    // Upstream owns what counts as a finding; what matters here is that the
    // adapter hands the real linter real HTML and gets its verdict back.
    assert.ok(result, "expected a lint result");
    assert.ok(Array.isArray((result as { issues?: unknown[] }).issues ?? []), "no issues array");
});

test("rendersDir is a directory inside the project", async () => {
    const { adapter } = build();
    const project = await adapter.resolveProject(toProjectId({ brandId: BRAND, designId: DESIGN }));
    assert.ok(project);

    const dir = adapter.rendersDir(project);
    assert.ok(existsSync(dir), "rendersDir did not create the directory");
    assert.ok(dir.startsWith(project.dir), "rendersDir escaped the project directory");
});

test("every call carried the manager session", () => {
    assert.ok(seen.length > 0, "the stand-in saw no requests at all");
    for (const r of seen) {
        assert.equal(r.auth, `Bearer ${TOKEN}`, `${r.url} went out without a session`);
    }
});

test("startRender refuses: the wallet gate lives in Go", async () => {
    const { adapter } = build();
    assert.throws(() => adapter.startRender(), /rendering is not served by the studio adapter/);
});

// ── The write-back, through the real adapter ─────────────────────────────
// `StudioApiAdapter` has no write hook, so without this wiring every studio
// edit lands in a temporary directory and is lost. The hook is upstream's
// own `invalidateProjectSignature`, which its `forgetSignatureAfterWrite`
// middleware calls after every non-GET request on a project.

test("resolving a project does not push its own document back", async () => {
    const { adapter } = build();
    const project = await adapter.resolveProject(toProjectId({ brandId: BRAND, designId: DESIGN }));
    assert.ok(project);

    const before = committed.length;
    // The signal upstream fires after any write. Nothing has changed yet.
    adapter.invalidateProjectSignature(project.dir);
    await adapter.flushWritebacks();

    assert.equal(committed.length, before, "no revision spent storing what Trendly already has");
});

test("an edit in the project directory is carried back to Trendly", async () => {
    const { adapter } = build();
    const project = await adapter.resolveProject(toProjectId({ brandId: BRAND, designId: DESIGN }));
    assert.ok(project);

    const edited = INDEX_HTML.replace("Hello", "Edited in the studio");
    await writeFile(path.join(project.dir, "index.html"), edited, "utf8");

    adapter.invalidateProjectSignature(project.dir);
    await adapter.flushWritebacks();

    assert.equal(committed.at(-1), edited, "the edited composition reached the Go API");
});

test("a directory this adapter never resolved is ignored", async () => {
    const { adapter } = build();
    const before = committed.length;
    // A signal for something else must not become a write against this
    // brand's design.
    adapter.invalidateProjectSignature("/tmp/not-a-project-of-ours");
    await adapter.flushWritebacks();
    assert.equal(committed.length, before);
});

test("a write-back does not pull the directory out from under the studio", async () => {
    const { adapter } = build();
    const id = toProjectId({ brandId: BRAND, designId: DESIGN });
    const first = await adapter.resolveProject(id);
    assert.ok(first);

    // Something the studio put in the project beside the composition — an
    // uploaded asset is the real case.
    await writeFile(path.join(first.dir, "beside.txt"), "the studio put this here", "utf8");

    await writeFile(path.join(first.dir, "index.html"), INDEX_HTML.replace("Hello", "First edit"), "utf8");
    adapter.invalidateProjectSignature(first.dir);
    await adapter.flushWritebacks();
    assert.equal(committed.at(-1), INDEX_HTML.replace("Hello", "First edit"));

    // The commit moved the design to a new revision. Upstream resolves the
    // project again on the very next request, and before this was fixed that
    // produced a FRESH directory and deleted this one — losing both the file
    // beside the composition and any write that had just landed in it.
    const second = await adapter.resolveProject(id);
    assert.ok(second);
    assert.equal(second.dir, first.dir, "the studio kept editing in the same directory");
    assert.equal(
        await readFile(path.join(first.dir, "beside.txt"), "utf8"),
        "the studio put this here",
        "the file beside the composition survived",
    );
});

test("an edit made after a write-back is still carried back", async () => {
    const { adapter } = build();
    const id = toProjectId({ brandId: BRAND, designId: DESIGN });
    const project = await adapter.resolveProject(id);
    assert.ok(project);

    for (const word of ["one", "two", "three"]) {
        await writeFile(path.join(project.dir, "index.html"), INDEX_HTML.replace("Hello", word), "utf8");
        // What upstream does after every non-GET: resolve, then invalidate.
        const again = await adapter.resolveProject(id);
        assert.ok(again);
        assert.equal(again.dir, project.dir);
        adapter.invalidateProjectSignature(again.dir);
        await adapter.flushWritebacks();
    }

    assert.equal(committed.at(-1), INDEX_HTML.replace("Hello", "three"));
});

// ── The preview runtime ─────────────────────────────────────────────────

test("the app's player runtime is taken out of a preview bundle", async () => {
    // The exact tag `pkg/hfproject` writes. Pinned here because the same
    // expression lives in the render worker, and a drift between the two is
    // how a preview ends up with two runtimes fighting over one page.
    const tag =
        '    <script src="https://d1u20zdoqkyuuq.cloudfront.net/design-player/0.9.39/runtime.js"></script>\n';
    const doc = `<html><head>\n${tag}</head><body></body></html>`;

    assert.equal(stripPlayerRuntime(doc), "<html><head>\n</head><body></body></html>");
});

test("stripping leaves GSAP and the film alone", async () => {
    const doc =
        '<html><head>\n' +
        '    <script src="https://d1u20zdoqkyuuq.cloudfront.net/design-player/0.9.39/runtime.js"></script>\n' +
        '    <script src="https://d1u20zdoqkyuuq.cloudfront.net/design-player/0.9.39/gsap-3.15.0.min.js"></script>\n' +
        "</head><body><div data-composition-id=\"main\"></div></body></html>";
    const out = stripPlayerRuntime(doc);

    // The composition's own script calls gsap.timeline(), so the global has
    // to survive — only the runtime is upstream's to provide.
    assert.ok(out.includes("gsap-3.15.0.min.js"), "GSAP was removed");
    assert.ok(out.includes('data-composition-id="main"'), "the film was removed");
    assert.ok(!out.includes("design-player/0.9.39/runtime.js"), "the runtime survived");
});

test("a document with no player runtime is unchanged", async () => {
    const doc = '<html><head></head><body><div data-composition-id="main"></div></body></html>';
    assert.equal(stripPlayerRuntime(doc), doc);
});
