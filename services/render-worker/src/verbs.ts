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
 * timeout, not a cost.
 *
 * ⚠️ Those local numbers are the floor, not the budget. Measured again on the
 * deployed function, a COLD container costs a verb far more than its local
 * time — `check` exceeded 45 s there against 11.5 s warm — so the function
 * gets 120 s and the verb 100 s. See COLD_PENALTY_NOTE below for the figures
 * and why the first timings were the wrong ones to size a timeout from.
 *
 * ── The allowlist is the security boundary ─────────────────────────────────
 * This is an agent with a shell, acting on text a user typed, inside our AWS
 * account. `hf_run` deliberately takes NO per-verb argument schema — that is
 * the whole point, since a new Hyperframes capability should cost one line here
 * rather than a new tool definition — so the verb list and the argument screen
 * below are the only things standing between the model and the CLI's full
 * surface. They are tested, not trusted.
 */
import { mkdtemp, readdir, readFile, rm, statfs } from "node:fs/promises";
import { tmpdir } from "node:os";
import { isAbsolute, join, resolve, sep } from "node:path";

import { BANNED_FLAGS, screenArg } from "./cli-args";
import { hyperframesEnv, hyperframesRoot, runHyperframes, type CliResult } from "./hyperframes";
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

/**
 * The prefix for this call's scratch directory — a SIBLING of the materialised
 * project, never a child of it.
 *
 * ⚠️ It was a child first, and that was wrong. `check` and `lint` walk the
 * project for documents, and a Chromium profile under it contains cached
 * `.html` — so the CLI could have reported findings against files the user
 * never wrote, and the model would have passed them on as problems with their
 * film. The project directory now holds exactly what S3 had in it, which is
 * the only version of that directory anyone can reason about.
 *
 * It costs a second `rm` in `finally` and a second rule in `deScratch`. Both
 * are cheap; a bogus finding on someone's film is not.
 *
 * The `hfv-` prefix is deliberate: it puts the scratch in the same family the
 * sweep recognises, so one that outlives its call is collected like any other.
 */
const SCRATCH_PREFIX = "hfv-scratch-";

/**
 * What the sweep is allowed to delete out of the temp root.
 *
 * `hfv-` and `hfv-help-` are ours, left by a call that died before its
 * `finally`. `hf-` is the CLI's own — its Chromium profiles and GPU probes.
 *
 * ⚠️ `core.` is a CRASH DUMP, and it is what actually filled the disk. The
 * CLI launches a throwaway Chrome to probe for a GPU; in Lambda that probe
 * crashes, and the kernel writes a core file for every process of the dead
 * browser — about seventeen of them, `core.chrome.<pid>`, 313 MB in all, PER
 * `check` call. Measured on dev: a 2048 MB volume gone in roughly seven calls,
 * `freeMb` falling 2049 → 1736 → 1423 → 1110 → 798 one call at a time.
 *
 * `gpuMode: "software"` (hyperframes.ts) stops that probe from being launched
 * at all, which is the real fix. This line is here because it is not the only
 * thing that can crash: any future Chrome fault dumps the same way, and a
 * container that can crash itself into an unusable state is one we would be
 * debugging a second time. A core file is never anything but debris.
 */
const SWEEP_PREFIXES = ["hfv-", "hf-", "core."];

/**
 * The browser GPU mode every verb runs with.
 *
 * Fixed rather than probed, because the probe is what crashes here — see
 * SWEEP_PREFIXES above for the 313 MB of core dumps it produced per call, and
 * HyperframesEnvOptions.gpuMode for why this is set for VERBS only and not for
 * renders. "software" is where the probe landed in this environment anyway, so
 * nothing about how a film is measured changes; it is reached without starting
 * a browser that dies.
 */
const BROWSER_GPU_MODE = "software" as const;

/**
 * Delete this call's working directories, and never fail the call for it.
 *
 * ⚠️ This used to be a bare `await Promise.all([rm, rm])` in a `finally`,
 * and a throw in a `finally` REPLACES the value the function was about to
 * return. So a `docs` read that had already produced its text came back to
 * the caller as `ENOTEMPTY: directory not empty, rmdir '/tmp/hfv-scratch-…'`
 * — the answer thrown away by the tidying up after it. Seen on dev: the same
 * call failed, then succeeded unchanged on a cold container.
 *
 * `rm` with `force: true` still throws ENOTEMPTY when something writes into
 * the tree while it is being walked, which on a warm container is exactly
 * what a Chromium profile left behind by the previous invocation does. The
 * directory is not leaked: `sweepStrays` removes it at the head of the next
 * call, which is what that function is for.
 */
async function discard(dirs: string[], say: (line: string) => void): Promise<void> {
    await Promise.all(
        dirs.map(async (dir) => {
            try {
                await rm(dir, { recursive: true, force: true });
            } catch (err) {
                say(`cleanup-failed:${err instanceof Error ? err.message : String(err)}`);
            }
        })
    );
}

/**
 * Remove what earlier calls left loose in the temp root.
 *
 * ⚠️ This is the cure; `scratchDir` is the prevention. Measured on dev: after
 * ~40 verb calls on one warm container, every further call failed with
 * `ENOSPC: no space left on device` — permanently, while fresh containers
 * served the same request in 1.3 s. A Lambda container serves calls for hours
 * on a 2048 MB volume, so a user asking for `check` through an afternoon would
 * reach it without any unusual load at all.
 *
 * Redirecting the CLI's temp root stops new calls from leaking, but a container
 * ALREADY poisoned stays poisoned for its whole life, and that includes every
 * container warm at the moment this ships. So each run also clears the strays
 * it can recognise.
 *
 * ⚠️ It spares NOTHING, which is safe only because of where it is called: at
 * the very top of `runVerbs`, before any `mkdtemp`, so no directory of ours is
 * live when it runs. Do not move it later. `mkdtemp` is itself what fails with
 * ENOSPC on a full volume, so a sweep placed after it would never run on the
 * containers that need it — and it would then be deleting the project it is
 * about to read. Lambda runs one invocation per container at a time, so there
 * is no other call whose directories these could be.
 *
 * Failures are swallowed on purpose: a sweep that cannot run is not a reason
 * to refuse a verb.
 */
export async function sweepStrays(root: string = tmpdir()): Promise<SweepResult> {
    const result: SweepResult = { removed: 0 };
    try {
        const entries = await readdir(root);
        const strays = entries
            .filter((name) => SWEEP_PREFIXES.some((prefix) => name.startsWith(prefix)))
            .map((name) => join(root, name));
        await Promise.all(
            strays.map(async (path) => {
                try {
                    await rm(path, { recursive: true, force: true });
                    result.removed += 1;
                } catch {
                    // One stubborn directory does not stop the rest.
                }
            })
        );
        result.freeMb = await freeMegabytes(root);
        // ⚠️ Only when the volume is genuinely tight, because this is the one
        // question the logs could not answer. The sweep was removing a stray
        // per call and the volume STILL filled, which means something here is
        // named neither `hfv-` nor `hf-` — and no amount of reading this file
        // will say what. Naming the residents settles it in one deploy.
        if (result.freeMb !== undefined && result.freeMb < LOW_DISK_MB) {
            const left = await readdir(root);
            result.residents = left.slice(0, 40).join(",");
            result.residentCount = left.length;
        }
    } catch {
        // No readdir, no sweep. The verb still runs.
    }
    return result;
}

/**
 * Free space on the volume holding `dir`, in whole megabytes.
 *
 * Undefined rather than throwing where `statfs` is unavailable: this is
 * diagnostics, and diagnostics must never be the reason a verb fails.
 */
async function freeMegabytes(dir: string): Promise<number | undefined> {
    try {
        const s = await statfs(dir);
        return Math.round((Number(s.bsize) * Number(s.bavail)) / (1024 * 1024));
    } catch {
        return undefined;
    }
}

/**
 * Below this many free megabytes, the sweep also names what is living in the
 * temp root. 2048 MB is the whole volume, so this is "about a quarter gone".
 */
const LOW_DISK_MB = 1500;

interface SweepResult {
    removed: number;
    freeMb?: number;
    residents?: string;
    residentCount?: number;
}

/** How much CLI output travels back. `check --json` is ~16 KB; `inspect` can be far more. */
const MAX_OUTPUT = 32_768;

export type VerbMode = "run" | "help" | "docs" | "skill";

export interface VerbRequest {
    kind: "verbs";
    /** "run" needs a project; "help", "docs" and "skill" deliberately do not. */
    mode: VerbMode;
    /**
     * The verb. For "help", any verb name — help is how the model discovers
     * them. For "skill", one of ALLOWED_SKILLS.
     */
    verb?: string;
    args?: string[];
    /** Only for "run": `design-projects/{brand}/{design}/revisions/{n}`. */
    projectPrefix?: string;
    /** Logging only. */
    designId?: string;
    /**
     * How long the CALLER can still wait, in ms. Optional; clamps the verb
     * timeout towards the caller's window, down to a 5 s floor — see
     * `verbTimeoutMs`, which will not go below that even when the caller says
     * it has less, because an instant kill answers nothing.
     *
     * ⚠️ This exists because the callers' windows differ by an order of
     * magnitude and the shorter one is invisible from here. The AI package
     * runs in `t_websocket` (timeout 900) and in `trendly_ai_apis` (timeout
     * 30, behind API Gateway's hard 29 s integration limit). A 100 s verb is
     * fine on the socket and impossible over HTTP — where, without this, the
     * gateway would cut the connection at 29 s while this function kept
     * running and billing, and the model would get a transport error instead
     * of a sentence. With it, the service answers inside the window it was
     * actually given, and a `check` reports the findings it reached.
     */
    budgetMs?: number;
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
 * COLD_PENALTY_NOTE — measured on the deployed dev function, and the reason
 * this is 100 s rather than the 45 s the local timings implied.
 *
 * The local measurements in this file's header do not survive the move to
 * Lambda, and the gap is not the documented 205–1118 ms cold start. It is a
 * first-touch cost paid INSIDE the first invocation of a fresh container:
 *
 *                 cold              warm
 *   check         >45 s (killed)    11.3–11.6 s
 *   audio         19.9 s            —
 *   media-use     16.1 s            1.2 s
 *   timeline      1.6 s             1.0 s
 *
 * Chromium's first launch, the font scan and the AWS SDK's first S3 round trip
 * account for it; the browser-free verbs barely notice. With
 * `reservedConcurrency: 10` and no provisioned concurrency a cold miss is
 * ordinary rather than rare — so the call that failed was a user's first
 * `check` of the day, which is the worst possible distribution for the one
 * verb the model is told to run after every rewrite. Repairing HOME (see
 * `writableHome` in hyperframes.ts) removes the font-cache share of it; this
 * ceiling covers the rest. Warm calls are unaffected: they finish in a tenth
 * of it, and the ceiling is only ever reached by a call that would otherwise
 * have been killed.
 */
const VERB_TIMEOUT_MS = 100_000;

/**
 * `check` is given a budget, so a film that would run past the ceiling reports
 * what it found instead of nothing.
 *
 * Without one, a `check` that exceeds VERB_TIMEOUT_MS is SIGKILLed and the
 * model receives an infrastructure sentence in place of findings — which, for
 * the verb that decides whether a film is publishable, is the failure most
 * likely to end with the user being told their film is fine. `--budget` stops
 * the pass and reports its findings so far, and the CLI says in its own output
 * that it truncated. Supplied only when the caller did not: an agent that asks
 * for a different budget gets the one it asked for.
 *
 * Well below the ceiling, because the budget bounds the CHECK while the
 * ceiling bounds the PROCESS — S3 materialisation and Chromium's first launch
 * sit outside the budget and inside the ceiling.
 */
const CHECK_BUDGET_SECONDS = 60;

/**
 * The window this call actually has: the ceiling, or the caller's remaining
 * time when that is shorter. A floor of 5 s, so a caller that reports almost
 * nothing left still gets a refusal-shaped answer rather than an instant kill.
 */
export function verbTimeoutMs(budgetMs?: number): number {
    if (typeof budgetMs !== "number" || !Number.isFinite(budgetMs) || budgetMs <= 0) {
        return VERB_TIMEOUT_MS;
    }
    return Math.max(5_000, Math.min(VERB_TIMEOUT_MS, Math.floor(budgetMs)));
}

/**
 * Add `--budget` to a `check` that has none, sized to the window this call has.
 *
 * Pure, so it is tested. The CLI's own floor is 30 s and it rejects less, so
 * below that the flag is left off entirely and the process ceiling is the only
 * bound — a short window then yields a kill rather than a partial report,
 * which is the honest outcome when there was never time to report.
 */
export function withBudget(verb: string, args: string[], timeoutMs = VERB_TIMEOUT_MS): string[] {
    if (verb !== "check") return args;
    if (args.some((a) => a === "--budget" || a.startsWith("--budget="))) return args;
    // Leave the process room for S3 materialisation and Chromium's launch,
    // which sit outside the check's own budget.
    const budgetSeconds = Math.floor((timeoutMs - 40_000) / 1000);
    if (budgetSeconds < 30) return args;
    return [...args, "--budget", `${Math.min(budgetSeconds, CHECK_BUDGET_SECONDS)}s`];
}

/**
 * Screen one argument.
 *
 * ⚠️ The implementation moved to `cli-args.ts` in Phase 21b, because the media
 * preparation now takes model-written arguments too and a boundary implemented
 * twice is a boundary that drifts. Re-exported here so every caller and test
 * of the verb service keeps reaching it by the name it has always had.
 */
export { screenArg };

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
export function deScratch(text: string, workDir: string, scratchDir?: string): string {
    if (!text) return text;
    let out = text;
    // The scratch directory FIRST, and named rather than blanked: a Chromium
    // profile path turned into a bare relative path would read as a file in
    // the user's film. It is a sibling of the project, so it cannot be
    // expressed relative to it.
    if (scratchDir) {
        out = out.split(scratchDir).join("a temporary directory");
    }
    if (workDir) {
        // Longest first: the trailing slash turns the absolute path into the
        // project-relative one the model can actually act on.
        out = out.split(`${workDir}/`).join("").split(workDir).join("the project directory");
    }
    return out;
}

function answer(
    res: CliResult,
    files: number | undefined,
    startedAt: number,
    workDir: string,
    scratchDir?: string
): VerbResponse {
    const out = clip(deScratch(res.stdout, workDir, scratchDir));
    const err = clip(deScratch(res.stderr, workDir, scratchDir));
    // Parsed from the FULL stdout, but only sent when it fits the same cap —
    // otherwise the cap that protects the model's context window would apply to
    // `stdout` and be bypassed by the larger field beside it. Over the cap the
    // truncated text travels alone, which is still readable.
    const parsed = out.truncated ? undefined : parseJson(deScratch(res.stdout, workDir, scratchDir));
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
/**
 * helpArgs turns a help or docs topic into the CLI arguments that describe it.
 *
 * ── A SUBCOMMAND IS A NAME TOO ───────────────────────────────────────────
 * This took ONE word, so `hf_help("media-use generate")` answered
 * `"media-use generate" is not a verb or topic name` — and that is the single
 * most useful help page in the CLI for a model about to write a media command,
 * because `generate` is where --first-frame, --motion, --model, --reference
 * and --seconds are documented. The parent's help lists the subcommands and
 * none of their flags, so without this the model could see that `generate`
 * exists and never find out what it takes. Measured on the deployed service
 * before the fix, and that is the whole premise of Phase 21b.
 *
 * Several words, each a name on its own. `media-use params --help` and
 * `media-use candidates --help` both print the flag list and exit 0, and
 * `--help` is answered by the argument parser BEFORE anything is dispatched —
 * so this cannot run a subcommand, only ask one to describe itself. That is
 * also why the run allowlist does not apply here and should not: the model
 * must be able to read about `generate` precisely because it may not run it.
 *
 * Pure, and exported, because the refusal and the ONE-topic rule for `docs`
 * are the parts worth pinning and the rest of this branch spawns a process.
 */
export function helpArgs(
    mode: "help" | "docs",
    verb?: string,
): { args: string[] } | { refused: string } {
    const topic = (verb ?? "").trim();
    const words = topic === "" ? [] : topic.split(/\s+/);
    const bad = words.find((word) => !VERB_NAME.test(word));
    if (bad !== undefined) {
        return {
            refused:
                `"${bad}" is not a verb or topic name. Pass a verb, or a verb and its subcommand ` +
                `("media-use generate"), or nothing at all to list them.`,
        };
    }
    if (mode === "help") return { args: [...words, "--help"] };
    // `docs` takes ONE topic and would read a second word as a second
    // argument, so only the first is passed on.
    return { args: words.length > 0 ? ["docs", words[0]] : ["docs"] };
}

/**
 * The skills the package ships, by name.
 *
 * An allowlist rather than a sanitiser: `verb` is chosen by a caller and
 * joined onto a path, so the set of legal values is written out here and
 * anything else is refused. `..` never has to be thought about.
 */
export const ALLOWED_SKILLS: ReadonlySet<string> = new Set(["hyperframes", "hyperframes-cli", "media-use"]);

/**
 * The document of a skill to read, relative to the skill's own directory.
 *
 * `undefined` means SKILL.md, which is what every caller wanted until the
 * timeline needed `media-use/references/mixing.md` — the automation-lane
 * spec is documented there and nowhere else, so a parser written without it
 * is a guess at someone else's format.
 *
 * Returns null for anything that is not a plain markdown file beneath the
 * skill: no absolute paths, no "..", no backslashes, nothing without a .md
 * suffix. This is the allow-list half; `readSkill` also checks the resolved
 * path, because a string test alone cannot see a symlink.
 */
export function skillDocPath(doc?: string): string | null {
    const want = (doc ?? "").trim();
    if (want === "") return "SKILL.md";
    if (!want.toLowerCase().endsWith(".md")) return null;
    if (want.includes("\\") || want.startsWith("/") || want.startsWith("~")) return null;
    // Every segment must be an ordinary name. "." and ".." are both out: one
    // is pointless and the other is the whole attack.
    const parts = want.split("/");
    for (const part of parts) {
        if (part === "" || part === "." || part === "..") return null;
    }
    return parts.join("/");
}

/**
 * Read one of the installed package's skill documents: a SKILL.md, or
 * a markdown reference file beneath it such as references/mixing.md.
 *
 * ── Why this is a mode of this service and not a file in our repo ─────────
 * The authoring prompt used to carry a HAND-WRITTEN paraphrase of the
 * renderer's contract. A paraphrase of a pinned dependency is a second copy
 * of its rules with no mechanism that makes it true, and it had already
 * shipped wrong twice. These files ARE the contract, written by the people
 * who wrote the renderer, at exactly the version in our package.json — so
 * the prompt quotes them instead.
 *
 * No CLI, no browser, no temp directory: unlike every other mode here this
 * one is a file read, which is why it sits ahead of the sweep and costs
 * nothing. `hyperframes skills update` is deliberately NOT how we get these.
 * That command installs skills into an AI coding tool's own config
 * directories (~/.claude/skills and friends) for a person at a keyboard; in
 * this image it would write to a $HOME nothing reads. The files below ship
 * inside the npm package already.
 */
export async function readSkill(name: string, doc?: string): Promise<VerbResponse> {
    const skill = (name ?? "").trim();
    if (!ALLOWED_SKILLS.has(skill)) {
        return {
            ok: false,
            refused:
                `"${skill}" is not a skill this service reads. ` +
                `Ask for one of: ${[...ALLOWED_SKILLS].join(", ")}.`,
        };
    }
    const root = join(hyperframesRoot(), "dist", "skills", skill);
    const rel = skillDocPath(doc);
    if (rel === null) {
        return {
            ok: false,
            refused:
                `"${doc}" is not a document of the ${skill} skill. ` +
                `Ask for SKILL.md, or a markdown file beneath it such as references/mixing.md.`,
        };
    }
    // ⚠️ Checked on the RESOLVED path, not on the string. `skillDocPath`
    // already refuses the obvious spellings, but the only claim worth making
    // is about the path that will actually be opened — a symlink inside the
    // package, or a separator this code did not think of, is caught here and
    // nowhere else.
    const path = resolve(root, rel);
    if (path !== root && !path.startsWith(root + sep)) {
        return { ok: false, refused: `"${doc}" resolves outside the ${skill} skill.` };
    }
    try {
        const text = await readFile(path, "utf8");
        const { text: out, truncated } = clip(text);
        return { ok: true, exitCode: 0, stdout: out, truncated };
    } catch (err) {
        // The installed layout changed under us — a version bump moved or
        // dropped dist/skills — or the caller asked for a reference file this
        // version does not carry. Said plainly, because the caller's fallback
        // depends on telling this apart from "the service is unreachable".
        return {
            ok: false,
            error:
                `the installed hyperframes package has no ${rel} for the ${skill} skill ` +
                `(${err instanceof Error ? err.message : String(err)})`,
        };
    }
}

export async function runVerbs(event: VerbRequest): Promise<VerbResponse> {
    const startedAt = Date.now();
    // One line per invocation, naming the film. Without it a verb that starts
    // failing on dev — Chromium refusing to launch, a project materialising
    // incomplete — leaves nothing in CloudWatch but Lambda's own REPORT, and
    // the only way to find the affected design is the chat transcript.
    const label = `${event.mode ?? "run"} ${event.verb ?? ""} ${(event.args ?? []).join(" ")}`.trim();
    const say = (outcome: string) =>
        console.log(`[verbs] ${label} design=${event.designId || "-"} ${outcome} ${Date.now() - startedAt}ms`);

    // ── skill: a file read, so it runs ahead of even the sweep ────────────
    // Deliberately before sweepStrays: this mode writes nothing to the temp
    // volume, so a container poisoned by a full disk can still answer it, and
    // the authoring prompt is exactly the thing that must not fail on a
    // disk-space problem somewhere else in the service.
    if (event.mode === "skill") {
        const res = await readSkill(event.verb ?? "", event.args?.[0]);
        say(res.ok ? `skill=${event.verb} chars=${res.stdout?.length ?? 0}` : `skill=${event.verb} ${res.refused ?? res.error}`);
        return { ...res, durationMs: Date.now() - startedAt };
    }

    // ── Clear the temp root BEFORE anything tries to write to it ──────────
    // Deliberately the first thing, ahead of every `mkdtemp` below.
    //
    // ⚠️ The ordering is the whole fix. `mkdtemp` ITSELF fails with ENOSPC on a
    // full volume, so a sweep placed after it would never run on exactly the
    // containers that need it — the poisoned ones would throw on the way in and
    // stay poisoned for the rest of their lives. Reported only when it frees
    // something, so a healed container leaves a trace in CloudWatch instead of
    // silently recovering and leaving the next person to wonder.
    const swept = await sweepStrays();
    // Always, not only when it removed something: the free-space figure is the
    // point, and a call that swept nothing on a full volume is the interesting
    // case rather than the boring one.
    say(
        `swept=${swept.removed} freeMb=${swept.freeMb ?? "?"}` +
            (swept.residents ? ` residents=${swept.residentCount}:${swept.residents}` : "")
    );

    // ── help and docs: no project, no S3, no allowlist ────────────────────
    // Both only ever print. Keeping them off the allowlist is deliberate: the
    // model must be able to ask about a verb it may not run, which is how it
    // finds out that the thing it wants happens on Batch instead.
    if (event.mode === "help" || event.mode === "docs") {
        const plan = helpArgs(event.mode, event.verb);
        if ("refused" in plan) {
            say("refused:not-a-name");
            return { ok: false, refused: plan.refused };
        }
        const args = plan.args;
        // An empty directory, not a project: these verbs read the installed
        // CLI, so materialising 25 MB of film to print a help page would be
        // the one slow thing about the cheapest call in the service.
        const workDir = await mkdtemp(join(tmpdir(), "hfv-help-"));
        const scratchDir = await mkdtemp(join(tmpdir(), SCRATCH_PREFIX));
        try {
            const res = await runHyperframes(workDir, args, {
                // 30 s is plenty — measured help and docs calls are 0.37–4.4 s
                // — but the caller's window still wins where it is shorter,
                // since one caller sits behind a 29 s gateway. Same clamp as
                // the run branch; this branch is not an exception to it.
                timeoutMs: Math.min(30_000, verbTimeoutMs(event.budgetMs)),
                env: hyperframesEnv({ scratchDir, gpuMode: BROWSER_GPU_MODE }),
            });
            say(`exit=${res.code}`);
            return answer(res, undefined, startedAt, workDir, scratchDir);
        } catch (err) {
            // deScratch here too: a filesystem failure's message carries the
            // path it failed on, and that path is the directory this call is
            // about to delete. Stripped in `answer` and nowhere else, the
            // error branch would leak exactly what the normal branch hides.
            const message = deScratch(err instanceof Error ? err.message : String(err), workDir, scratchDir);
            say(`failed:${message}`);
            return { ok: false, error: message };
        } finally {
            await discard([workDir, scratchDir], say);
        }
    }

    // ── An unknown mode is refused, not run ──────────────────────────────
    // ⚠️ Found by deploying the backend before this image. A backend that
    // knows a mode this build does not used to fall through to the `run`
    // branch, where the mode's NAME was screened as a verb name — so asking
    // for the "skill" mode on an old worker came back as "hyperframes is not
    // available from here", a sentence about the allowlist that says nothing
    // about the real problem. Named explicitly, the skew is readable in
    // CloudWatch the first time it happens, and a mode added later cannot be
    // mistaken for a verb.
    if (event.mode !== undefined && event.mode !== "run") {
        say(`unknown-mode:${event.mode}`);
        return {
            ok: false,
            refused:
                `this service does not know the "${event.mode}" mode. ` +
                `It serves: run, help, docs, skill. ` +
                `A mode missing here means this image is older than its caller.`,
        };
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
    const scratchDir = await mkdtemp(join(tmpdir(), SCRATCH_PREFIX));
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
        // Timeout well inside the function's 120 s so the answer is a sentence
        // the model can read rather than a Lambda timeout the caller has to
        // guess at. See COLD_PENALTY_NOTE for why it is not 45 s.
        const timeoutMs = verbTimeoutMs(event.budgetMs);
        const res = await runHyperframes(workDir, [verb, ...withBudget(verb, args, timeoutMs)], {
            timeoutMs,
            // The CLI's HOME and temp root go in this call's own scratch
            // directory, removed in `finally` alongside the project. A warm
            // container serves many calls, and anything left in the shared
            // temp root fills a 2 GB ephemeral volume quietly — which is
            // exactly how this service came to answer ENOSPC to everything.
            env: hyperframesEnv({ scratchDir, gpuMode: BROWSER_GPU_MODE }),
        });
        say(`exit=${res.code} files=${files}`);
        return answer(res, files, startedAt, workDir, scratchDir);
    } catch (err) {
        // Same reason as the help branch above: `ENOSPC … open
        // '/tmp/hfv-XXXX/.media/video/a.mp4'` is a real message from this path
        // and it must not reach the model with the scratch path still in it.
        const message = deScratch(err instanceof Error ? err.message : String(err), workDir, scratchDir);
        say(`failed:${message}`);
        return { ok: false, error: message };
    } finally {
        await discard([workDir, scratchDir], say);
    }
}
