/**
 * The verb service — run ONE Hyperframes verb against one design's project and
 * hand back what it said.
 *
 * ── Why this exists ────────────────────────────────────────────────────────
 * Everything the AI knows about Hyperframes, it knows because we typed it into
 * a Go string. `pkg/hfproject/contract.go` is a hand-written paraphrase of the
 * CLI's authoring contract, and it has already been wrong in production: it
 * omits `avatar` from the declarable media types, and it never mentioned that
 * `data-track-index` is display-only — a fact the CLI documents in
 * `hyperframes docs data-attributes` and that cost an authoring run plus real
 * HeyGen credit to rediscover.
 *
 * The CLI can describe itself. `--help` on any verb and `docs <topic>` are both
 * free, offline and always in step with the installed version, because they ARE
 * the installed version. This service is how the model reaches them, and how it
 * reaches the read-only verbs that answer questions about a film the backend
 * cannot answer at all (does the timeline look the way I think it does, does
 * this project pass the gate, what is actually on the audio track).
 *
 * ── Why it is a Lambda on the render-worker image ──────────────────────────
 * The CLI needs Chromium, FFmpeg and a materialised project directory. The
 * render worker's image already carries all three, already runs as a Lambda
 * container function (`render_image`, `render_preview`), and already pins one
 * `hyperframes` version. A second install somewhere else would be a second
 * version to keep in step, which is the problem this phase exists to delete.
 *
 * Measured before choosing Lambda over Fargate: on the dev image a cold start
 * is 205–1118 ms (p50 657 ms) despite 0.89 GB compressed, and a full video
 * render — heavier than every verb this service allows — peaks at 466–615 MB of
 * the 4096 allotted. The verbs themselves, on a real dev revision: `info`
 * 0.22 s, `timeline` 0.18 s, `compositions` 0.16 s, `lint` 0.20 s, `audio`
 * 0.22 s, `docs` 0.15 s, and `check --json` — the only one here that boots
 * Chromium — 8.9 s. The five-minute ceiling in `hyperframes.ts` is a kill
 * timeout, not a cost, which is why this function gets 60 s: a chat turn is
 * blocked on it, and a verb that cannot answer inside a minute should say so
 * rather than hold the turn.
 *
 * ── The allowlist is the security boundary ─────────────────────────────────
 * This is an agent with a shell, acting on text a user typed, inside our AWS
 * account. `hf_run` deliberately takes NO per-verb argument schema — that is
 * the whole point, since a new Hyperframes capability should cost one line here
 * rather than a new tool definition — so the verb list and the argument screen
 * below are the only things standing between the model and the CLI's full
 * surface. They are tested, not trusted.
 */
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { isAbsolute, join } from "node:path";

import { runHyperframes, type CliResult } from "./hyperframes";
import { downloadPrefix } from "./s3";

/**
 * Read-only verbs the model may run against a project.
 *
 * Every one of them answers a question and changes nothing that outlives the
 * temp directory. `snapshot` and `inspect` write files, but into the work dir,
 * which is deleted — nothing here uploads to S3 or touches Firestore.
 *
 * Adding a verb is one line. That is the feature.
 */
export const ALLOWED_VERBS: ReadonlySet<string> = new Set([
    "check",
    "lint",
    "validate",
    "timeline",
    "info",
    "compositions",
    "history",
    "inspect",
    "snapshot",
    "measure",
    "audio",
    "beats",
    "docs",
    // Allowed by name only: every one of its subcommands is screened below,
    // because `candidates` reads and `generate` spends.
    "media-use",
]);

/** The `media-use` subverbs that only read. */
export const ALLOWED_MEDIA_USE: ReadonlySet<string> = new Set([
    "candidates",
    "doctor",
    "stats",
    "voices",
    "avatars",
    "analyze",
    "params",
]);

/**
 * ⚠️ A verb in ALLOWED_VERBS is not automatically read-only — four of them take
 * a subcommand, and some of those subcommands WRITE.
 *
 *   timeline  move|trim|split|delete|set|duplicate|apply|undo  edit the project
 *   history   undo|restore|begin|end|pin                       rewrite the project
 *   measure   extract                                          writes new project media
 *   media-use resolve|generate                                 spend money
 *
 * This service runs on a throwaway copy of the project and never uploads, so a
 * write here is not destructive — it is WORSE than destructive, it is a lie: the
 * CLI reports success, the temp directory is deleted, and the model tells the
 * user it moved a clip that never moved. A film is edited by writing its files,
 * which is what `write_hyperframes_project` is for.
 *
 * So the subcommand is screened, not just the verb. A verb absent from this map
 * takes no subcommand at all (`check`, `lint`, `inspect`, `snapshot`, `beats`,
 * `compositions`, `info`, `validate`, `audio`, `docs`), and its first argument
 * is just an argument.
 */
// Null-prototype for the same reason as BATCH_ONLY: indexed by a model-chosen
// verb. Here the consequence would be worse — an inherited function has no
// .has(), so screenVerb would throw a TypeError out of the handler.
const READ_ONLY_SUBVERBS: Record<string, ReadonlySet<string>> = Object.assign(Object.create(null), {
    "media-use": ALLOWED_MEDIA_USE,
    timeline: new Set(["ids"]),
    history: new Set(["show", "peek"]),
    measure: new Set(["probe", "cuts", "events", "frames", "curve", "energy", "ink", "look", "face", "sync"]),
});

/** Verbs that mean nothing without a subcommand, so a bare call is a mistake worth naming. */
const SUBVERB_REQUIRED: ReadonlySet<string> = new Set(["media-use", "measure"]);

/**
 * Refused with a sentence naming where they DO run.
 *
 * These are the paid, long ones. They stay in Batch, where the project carries
 * a credit ceiling written into it before anything spends — a refusal here is
 * not "you may not do this", it is "not from a chat turn", and the message says
 * so, because a model told only "refused" will try again a different way.
 */
// ⚠️ Object.create(null), not {}: the key here is a verb the MODEL chose, and
// VERB_NAME admits `constructor`, `hasOwnProperty`, `toString` and `valueOf`.
// On a plain object literal each of those resolves to an inherited function,
// which `if (batch) return batch` would hand back as the refusal — and a
// function is dropped by JSON.stringify, so the model received {"ok":false}
// with no reason at all. A null-prototype object has nothing to inherit.
const BATCH_ONLY: Record<string, string> = Object.assign(Object.create(null), {
    render: "render is refused here: it is long and it costs money. Renders run on AWS Batch — ask for the design to be rendered and the job is queued with its credit ceiling already set.",
    "media-use resolve":
        "media-use resolve is refused here: fetching media is paid work. It runs in the prepare job on AWS Batch — write the declaration into the project and the preparation follows on its own.",
    "media-use generate":
        "media-use generate is refused here: generation is paid work. It runs on AWS Batch, priced by --plan before it is called.",
});

/** Flags that would redirect the CLI at another account, or another key. */
const BANNED_FLAGS = ["--api-key", "--provider"];

/**
 * Why a subcommand that writes is refused, in words a model can act on.
 *
 * Each one says what to do instead, because a model told only "refused" tries
 * the same thing a different way. The sentence that matters is that a film is
 * changed by writing its files — a CLI edit on this service's throwaway copy
 * would be discarded while reporting success.
 */
function subverbRefusal(verb: string, sub: string): string {
    switch (verb) {
        case "timeline":
            return (
                `timeline ${sub} is refused here: it EDITS the project, and this service runs on a throwaway copy — ` +
                "the edit would be thrown away while the command reported success, so you would tell the user about a " +
                "change that never happened. Change a film by writing its files with write_hyperframes_project. " +
                'From here, "timeline" with no arguments prints the clips as they will play, and "timeline ids" lists them.'
            );
        case "history":
            return (
                `history ${sub} is refused here: it rewrites the project, and this service runs on a throwaway copy, so ` +
                'the rewrite would be discarded. "history show" and "history peek" read it. A film\'s real past is its ' +
                "stored revisions, not this."
            );
        case "measure":
            return (
                `measure ${sub} is refused here: it writes a new piece of project media, and this service runs on a ` +
                "throwaway copy that is deleted afterwards. Cutting a frame or a clip out of a video runs as a " +
                "background job on AWS Batch, where the file is kept."
            );
        default:
            return `${verb} ${sub} is not available from here: this service only reads.`;
    }
}

/**
 * The shape of a project prefix this service will materialise.
 *
 * The same guard `pkg/mediastore` applies to a copy or a delete: the bucket is
 * shared by every brand, and a prefix is only ever a design's own project or a
 * revision of it. The caller already resolves the prefix from the design
 * document for its own brand, so this is the second lock rather than the first
 * — but a path that only one layer checks is a path that stops being checked
 * the moment someone adds a second caller.
 */
const PROJECT_PREFIX = /^design-projects\/[A-Za-z0-9_-]+\/[A-Za-z0-9_-]+(\/revisions\/[1-9][0-9]*)?$/;

/** How much CLI output travels back. `check --json` is ~16 KB; `inspect` can be far more. */
const MAX_OUTPUT = 32_768;

export type VerbMode = "run" | "help" | "docs";

export interface VerbRequest {
    kind: "verbs";
    /** "run" needs a project; "help" and "docs" deliberately do not. */
    mode: VerbMode;
    /** The verb. For "help", any verb name — help is how the model discovers them. */
    verb?: string;
    args?: string[];
    /** Only for "run": `design-projects/{brand}/{design}/revisions/{n}`. */
    projectPrefix?: string;
    /** Logging only. */
    designId?: string;
}

export interface VerbResponse {
    ok: boolean;
    /** The CLI's exit code. Non-zero is a FINDING, not a failure — `check` exits 1 when it has something to say. */
    exitCode?: number;
    stdout?: string;
    stderr?: string;
    /** Parsed when the verb was given `--json` and said something parseable. */
    json?: unknown;
    truncated?: boolean;
    /** Objects materialised from S3, so an incomplete project is visible rather than silent. */
    files?: number;
    durationMs?: number;
    /** Set when the allowlist said no. Always a sentence the model can act on. */
    refused?: string;
    error?: string;
}

/** A verb name, and nothing else — not a flag, not a path, not a shell fragment. */
const VERB_NAME = /^[a-z][a-z0-9-]*$/;

/**
 * Screen one argument.
 *
 * Returns a refusal sentence, or null when the argument is fine. Written as a
 * pure function with no I/O so the refusals can be tested without S3, without
 * Chromium and without a project — the only way a security boundary stays one.
 */
export function screenArg(arg: string): string | null {
    if (typeof arg !== "string" || arg === "") {
        return "an empty argument was passed; drop it.";
    }
    if (/[\0\n\r]/.test(arg)) {
        return `an argument contains a line break or a null byte, which no verb takes: ${JSON.stringify(arg)}`;
    }

    const lower = arg.toLowerCase();
    for (const flag of BANNED_FLAGS) {
        if (lower === flag || lower.startsWith(`${flag}=`)) {
            return `${flag} is refused: the credentials and the provider are the deployment's to choose, not the prompt's.`;
        }
    }

    // `--out=../x` hides its path after the equals sign; a bare `../x` does not.
    const candidate = arg.startsWith("-") && arg.includes("=") ? arg.slice(arg.indexOf("=") + 1) : arg;
    if (candidate === "") return null;

    // A traversal segment anywhere, flag or not. Checked before resolution so
    // the message names the cause rather than the resolved path.
    if (candidate.split(/[/\\]/).some((seg) => seg === "..")) {
        return `a path argument may not leave the project directory: ${arg}`;
    }
    if (!arg.startsWith("-") || arg.includes("=")) {
        if (isAbsolute(candidate)) {
            return `a path argument may not be absolute: ${arg}`;
        }
    }
    return null;
}

/**
 * Screen the verb and its arguments together.
 *
 * In this order, deliberately: the arguments first, so that a path trying to
 * leave the project is named as that rather than as whatever its first word
 * happened to look like — `measure ../../etc/passwd` would otherwise be
 * refused as an unknown subcommand, which tells a reader nothing. Then the
 * subcommand, for the four verbs whose first word decides whether they read,
 * write or spend.
 */
export function screenVerb(verb: string, args: readonly string[]): string | null {
    const v = (verb ?? "").trim();
    if (!VERB_NAME.test(v)) {
        return `"${verb}" is not a verb name. Pass one word, as hyperframes --help lists it.`;
    }

    const batch = BATCH_ONLY[v];
    if (batch) return batch;
    if (!ALLOWED_VERBS.has(v)) {
        return (
            `${v} is not available from here. This service runs the read-only verbs: ` +
            [...ALLOWED_VERBS].sort().join(", ") +
            ", and media-use with " +
            [...ALLOWED_MEDIA_USE].sort().join("|") +
            ". For anything that renders or spends, the job runs on AWS Batch instead. " +
            `Run hf_help("${v}") if you want to know what it does.`
        );
    }

    for (let i = 0; i < args.length; i++) {
        const bad = screenArg(args[i]);
        if (bad) return bad;
        // ⚠️ `audio --quality best` uploads to the provider's audio services
        // and CAN BILL THE ACCOUNT — on a verb that is otherwise entirely
        // local. This service carries no HeyGen key, so it would fail rather
        // than spend; it is refused anyway, because a failure reads to the
        // model as "this film has no audio", which is a worse answer than
        // being told to ask for local analysis. Checked pairwise, because the
        // value arrives either glued on or as the next argument.
        const lower = args[i].toLowerCase();
        const value = lower === "--quality" ? (args[i + 1] ?? "").toLowerCase() : lower.startsWith("--quality=") ? lower.slice("--quality=".length) : "";
        if (value === "best") {
            return (
                "--quality best is refused: it uploads to the provider's audio services and can bill the account. " +
                "This service is local only — leave the quality at its default, or pass --quality fast."
            );
        }
    }
    // ── The subcommand, for the four verbs that have one ──────────────────
    // A verb being allowed says nothing about its subcommands: `timeline` reads
    // and `timeline delete` edits. See READ_ONLY_SUBVERBS.
    const subverbs = READ_ONLY_SUBVERBS[v];
    if (subverbs) {
        // A flag in first position means no subcommand was given at all.
        const first = (args[0] ?? "").trim();
        const sub = first.startsWith("-") ? "" : first;
        if (sub === "") {
            if (SUBVERB_REQUIRED.has(v)) {
                return `${v} needs a subcommand. From here you can run: ` + [...subverbs].sort().join(", ") + ".";
            }
        } else {
            const paid = BATCH_ONLY[`${v} ${sub}`];
            if (paid) return paid;
            if (!subverbs.has(sub)) {
                return subverbRefusal(v, sub);
            }
        }
    }

    return null;
}

/** Trim CLI output to something that can live in a model's context. */
function clip(text: string): { text: string; truncated: boolean } {
    if (text.length <= MAX_OUTPUT) return { text, truncated: false };
    return {
        text: `${text.slice(0, MAX_OUTPUT)}\n… truncated at ${MAX_OUTPUT} characters.`,
        truncated: true,
    };
}

/**
 * Pull the JSON out of a `--json` run.
 *
 * The CLI prints human lines around its JSON — `check --json` opens with a
 * sentence saying where the report was saved — so this finds the outermost
 * object rather than parsing the whole of stdout. Unparseable is not an error:
 * stdout travels either way and the model can read it as text.
 */
function parseJson(stdout: string): unknown {
    const start = stdout.indexOf("{");
    const end = stdout.lastIndexOf("}");
    if (start < 0 || end <= start) return undefined;
    try {
        return JSON.parse(stdout.slice(start, end + 1));
    } catch {
        return undefined;
    }
}

/**
 * Take the work directory out of whatever the CLI said.
 *
 * ⚠️ The CLI reports many findings against an ABSOLUTE path, and the project
 * lives in an mkdtemp directory that is deleted the moment this call returns.
 * Left in, a `check` answer reads
 *
 *     /tmp/hfv-Qn1PCQbb/index.html:86:7  <audio id="bgm"> has src but no data-start
 *
 * — a path to a directory that no longer exists, on a machine the model has
 * never seen. At best it is noise in the window; at worst the model goes
 * looking for it, or repeats it to the user as though it meant something. The
 * Batch gate already strips this (hyperframes.ts, `relativeToProject`), and a
 * verb answer is read in exactly the same places.
 *
 * Measured leaks before this: `check --json` 2 in stdout and 1 in stderr,
 * `lint` 3, `snapshot` 1.
 */
export function deScratch(text: string, workDir: string): string {
    if (!text || !workDir) return text;
    // Longest first: the trailing slash turns the absolute path into the
    // project-relative one the model can actually act on.
    return text.split(`${workDir}/`).join("").split(workDir).join("the project directory");
}

function answer(res: CliResult, files: number | undefined, startedAt: number, workDir: string): VerbResponse {
    const out = clip(deScratch(res.stdout, workDir));
    const err = clip(deScratch(res.stderr, workDir));
    // Parsed from the FULL stdout, but only sent when it fits the same cap —
    // otherwise the cap that protects the model's context window would apply to
    // `stdout` and be bypassed by the larger field beside it. Over the cap the
    // truncated text travels alone, which is still readable.
    const parsed = out.truncated ? undefined : parseJson(deScratch(res.stdout, workDir));
    return {
        // ok means "the verb ran", not "the verb was happy". `check` exits 1
        // when it has findings, and a model told that call failed would retry
        // it instead of reading the findings it just got.
        ok: true,
        exitCode: res.code ?? -1,
        stdout: out.text,
        stderr: err.text || undefined,
        json: parsed,
        truncated: out.truncated || err.truncated || undefined,
        files,
        durationMs: Date.now() - startedAt,
    };
}

/**
 * Run a verb, or ask the CLI to describe itself.
 *
 * Failures come back as data, never as a thrown error: the caller is a chat
 * turn, and a throw would reach the model as a dead tool call with nothing to
 * read. The same reason `preview` answers this way.
 */
export async function runVerbs(event: VerbRequest): Promise<VerbResponse> {
    const startedAt = Date.now();
    // One line per invocation, naming the film. Without it a verb that starts
    // failing on dev — Chromium refusing to launch, a project materialising
    // incomplete — leaves nothing in CloudWatch but Lambda's own REPORT, and
    // the only way to find the affected design is the chat transcript.
    const label = `${event.mode ?? "run"} ${event.verb ?? ""} ${(event.args ?? []).join(" ")}`.trim();
    const say = (outcome: string) =>
        console.log(`[verbs] ${label} design=${event.designId || "-"} ${outcome} ${Date.now() - startedAt}ms`);

    // ── help and docs: no project, no S3, no allowlist ────────────────────
    // Both only ever print. Keeping them off the allowlist is deliberate: the
    // model must be able to ask about a verb it may not run, which is how it
    // finds out that the thing it wants happens on Batch instead.
    if (event.mode === "help" || event.mode === "docs") {
        const topic = (event.verb ?? "").trim();
        if (topic !== "" && !VERB_NAME.test(topic)) {
            say("refused:not-a-name");
            return {
                ok: false,
                refused: `"${topic}" is not a verb or topic name. Pass one word, or nothing at all to list them.`,
            };
        }
        const args = event.mode === "help" ? (topic ? [topic, "--help"] : ["--help"]) : topic ? ["docs", topic] : ["docs"];
        // An empty directory, not a project: these verbs read the installed
        // CLI, so materialising 25 MB of film to print a help page would be
        // the one slow thing about the cheapest call in the service.
        const workDir = await mkdtemp(join(tmpdir(), "hfv-help-"));
        try {
            const res = await runHyperframes(workDir, args, { timeoutMs: 30_000 });
            say(`exit=${res.code}`);
            return answer(res, undefined, startedAt, workDir);
        } catch (err) {
            const message = err instanceof Error ? err.message : String(err);
            say(`failed:${message}`);
            return { ok: false, error: message };
        } finally {
            await rm(workDir, { recursive: true, force: true });
        }
    }

    const verb = (event.verb ?? "").trim();
    const args = (event.args ?? []).map((a) => String(a));
    const refused = screenVerb(verb, args);
    if (refused) {
        say("refused");
        return { ok: false, refused };
    }

    const prefix = (event.projectPrefix ?? "").trim().replace(/\/+$/, "");
    if (!PROJECT_PREFIX.test(prefix)) {
        say("no-project");
        return { ok: false, error: "this design has no project to run a verb against." };
    }

    const workDir = await mkdtemp(join(tmpdir(), "hfv-"));
    try {
        // Pulled per call rather than cached per design. A revision is 5–12
        // objects and 5–25 MB, which is a second or so in-region, and a cache
        // would answer a question about a film the user has since changed —
        // the one failure mode a read-only service must not have.
        const files = await downloadPrefix(prefix, workDir);
        if (files === 0) {
            say("empty-prefix");
            return { ok: false, error: "this design's project is empty in storage; nothing to run a verb against." };
        }
        // Timeout well inside the function's 60 s so the answer is a sentence
        // the model can read rather than a Lambda timeout the caller has to
        // guess at. `check` is the slow one at ~9 s measured.
        const res = await runHyperframes(workDir, [verb, ...args], { timeoutMs: 45_000 });
        say(`exit=${res.code} files=${files}`);
        return answer(res, files, startedAt, workDir);
    } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        say(`failed:${message}`);
        return { ok: false, error: message };
    } finally {
        await rm(workDir, { recursive: true, force: true });
    }
}
