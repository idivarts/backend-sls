/**
 * The command a film carries, and what the worker is allowed to do with it.
 *
 * ── What changed, and why it is a bug fix rather than a feature ───────────
 * Until Phase 21b the film declared media in OUR vocabulary —
 * `data-media="bgm" data-media-intent="warm acoustic"` — and this worker
 * translated that back into a `media-use` command by hand. Seven types, two
 * fixed argument lists, and `if (!MEDIA_TYPES.has(type)) continue;` for
 * everything else.
 *
 * Two defects, and it is worth being exact about which is which.
 *
 *   1. Every flag the CLI has and our translator did not was UNREACHABLE.
 *      `generate` alone takes --first-frame, --motion, --mask, --reference,
 *      --model, --seconds, --aspect, --bpm and --vocals; the translator passed
 *      five fixed flags and no others, so a model asking for any of them got
 *      a film without it.
 *   2. A declaration we could not build a command for was dropped in SILENCE.
 *      The film rendered without it and nothing anywhere said why — not the
 *      log, not the design, not the model's next turn.
 *
 * (`sfx` going unused for sixty days is a third thing and a separate one: it
 * was in the old type list and did work. The model simply never wrote it,
 * which is a question about the contract we hand it rather than about reach.
 * Measured: `resolve --type sfx` answers from Openverse, free, with no key.)
 *
 * Phase 21a gave the model the CLI's own `--help`. This is what lets it act on
 * what it read: the element carries the actual command, and the worker screens
 * it, supplies the two or three arguments only it can know, runs it, and files
 * the result. A capability nobody wrote backend code for — `--first-frame`,
 * `--motion`, `--model` — works the day the model reads about it.
 *
 * ── The restriction, which is now about ownership rather than vocabulary ──
 * The gate used to ask "which flags did we think of". It now asks only "whose
 * money and whose filesystem":
 *
 *   · the subcommand must be `resolve` or `generate` — the two that fetch or
 *     make media. Everything else `media-use` does is a read, and reads belong
 *     to the verb service where the model can call them itself;
 *   · `--out` and `--project` are the worker's, because it owns the project
 *     layout, the content type and the `src` rewrite;
 *   · `--api-key` and `--provider` are the deployment's (see cli-args.ts);
 *   · no path may leave the project directory.
 *
 * Everything after that is the model's to choose. Refusals are SENTENCES that
 * name what to do instead, and they are written onto the design: a model told
 * only "no" tries the same thing a different way.
 */
import { flagValue, hasFlag, parseArgList, screenArg } from "./cli-args";

/** The attribute that carries the command. */
export const ARGS_ATTR = "data-media-args";

/**
 * The two `media-use` subcommands that fetch or make a file.
 *
 * `resolve` searches the catalogue; `generate` makes something new. The rest of
 * `media-use` — doctor, stats, candidates, params, voices, avatars, analyze —
 * only reports, and the model can call those itself through the verb service,
 * inside its own turn, instead of waiting for a Batch job to tell it what is
 * available.
 */
export const MEDIA_SUBVERBS = ["resolve", "generate"] as const;

/**
 * What `generate --type` accepts, as the installed CLI lists it.
 *
 * Read from `media-use generate --help` on v0.9.39 rather than from our own
 * old vocabulary, which is the point of the phase — `lipsync`, `cutout`,
 * `music` and `video` were all unreachable before this.
 *
 * ⚠️ This is used for ONE thing: choosing the output path's folder and
 * extension, which is the worker's job because the worker owns the layout. It
 * is NOT a gate. An unknown type is passed to the CLI, which will say what it
 * accepts far better than a stale copy of its list can — see `outFor`.
 */
const GENERATE_OUT: Record<string, { dir: string; ext: string }> = {
    image: { dir: ".media/image", ext: "png" },
    video: { dir: ".media/video", ext: "mp4" },
    lipsync: { dir: ".media/video", ext: "mp4" },
    avatar: { dir: ".media/video", ext: "mp4" },
    cutout: { dir: ".media/video", ext: "mp4" },
    voice: { dir: ".media/audio", ext: "mp3" },
    music: { dir: ".media/audio", ext: "mp3" },
};

/** Flags the worker supplies and a film may therefore not carry. */
const WORKER_OWNED: { flags: string[]; why: string }[] = [
    {
        flags: ["--out", "-o"],
        why:
            "--out is the worker's to choose: it owns where media lives in the project (.media/…), the file's type, and rewriting the element's src to match. " +
            "Leave it off and the file is written and wired up for you.",
    },
    {
        flags: ["--project", "-p", "--dir", "-d"],
        why:
            "--project is the worker's to choose: the project is materialised into a temporary directory whose path cannot be known when the film is written. " +
            "Leave it off; the command already runs inside the project.",
    },
];

/** One command a film asked for, ready to screen. */
export interface MediaCommand {
    /** `resolve` or `generate`. */
    subverb: string;
    /** Everything the film wrote, subverb included. */
    args: string[];
}

/**
 * Read and screen the command on an element.
 *
 * Returns a refusal SENTENCE rather than throwing, because every refusal here
 * ends up on the design as a stated problem the model and the user can both
 * read. That is the difference between this and what it replaces: the old
 * translator's failure mode was silence.
 */
export function readCommand(raw: string): MediaCommand | { error: string } {
    const parsed = parseArgList(raw);
    if ("error" in parsed) return parsed;
    const args = parsed.args;

    const subverb = (args[0] || "").trim().toLowerCase();
    if (!(MEDIA_SUBVERBS as readonly string[]).includes(subverb)) {
        return {
            error:
                `a media command must start with ${MEDIA_SUBVERBS.join(" or ")} — "${args[0]}" is not one of them. ` +
                `resolve finds something that already exists; generate makes something new. ` +
                `Everything else media-use does only reports, and you can call those yourself with hf_run.`,
        };
    }

    // ── Ownership first, then paths ──────────────────────────────────────
    // Deliberately this order. A flag the worker owns is refused for WHOSE IT
    // IS, which is true whatever its value — so `--project /tmp/x` and
    // `--project sub/dir` are one mistake and get one sentence. Screened the
    // other way round, the first was refused as "may not be absolute" and the
    // second as "the worker's to choose", and a model reading the first would
    // try a relative path rather than drop the flag. Both orders refuse both;
    // only this one explains them the same way.
    for (const owned of WORKER_OWNED) {
        for (const flag of owned.flags) {
            if (hasFlag(args, flag)) return { error: owned.why };
        }
    }
    for (const arg of args) {
        const refusal = screenArg(arg);
        if (refusal) return { error: refusal };
    }

    // ── A generate with no --type cannot be given an output path ──────────
    // `--out` is required by the CLI and ours to supply, and its extension
    // follows the type. Refused here rather than letting the CLI refuse it,
    // only because the CLI's refusal would be about a flag the film did not
    // write and could not have written.
    if (subverb === "generate" && !flagValue(args, "--type")) {
        return {
            error:
                "a generate command needs --type (image, video, lipsync, avatar, cutout, voice or music), " +
                "because the file it writes is named after it. Call hf_help(\"media-use generate\") for the flags each type takes.",
        };
    }

    return { subverb, args: [...args] };
}

/**
 * Where a generated file goes, and what it is called.
 *
 * The worker's decision, not the film's. An unknown type still gets a path —
 * under `.media/other/` with no extension assumption — so that the CLI, not
 * this table, is what tells the model which types exist. A refusal from a
 * stale copy of someone else's list is the failure this phase removes.
 */
export function outFor(type: string | undefined, index: number): string {
    const known = GENERATE_OUT[(type || "").trim().toLowerCase()];
    const n = String(index).padStart(3, "0");
    if (!known) return `.media/other/${slug(type) || "media"}_${n}`;
    return `${known.dir}/${slug(type)}_${n}.${known.ext}`;
}

/** A type as a filename fragment: letters, digits and dashes only. */
function slug(type: string | undefined): string {
    return (type || "").trim().toLowerCase().replace(/[^a-z0-9-]+/g, "");
}

/**
 * withFlag returns the command with one flag's value replaced.
 *
 * ── Why the worker ever rewrites the film's own argument ─────────────────
 * Almost never, and only where the film cannot know the answer. The one case
 * is `--voice`: the contract asks the model for a REGISTER in words ("male"),
 * because a HeyGen voice id is a field nothing could fill — no catalogue is
 * ever in front of the model — and because the one thing a model will reach
 * for instead is the language, which `media-use` reads as "HeyGen's first
 * public voice in it". That is female, so every talking photo in every film
 * spoke as Leanne whoever was in the picture. Measured on dev, 3 December
 * 2026. voices.ts searches the catalogue with the key the film never sees and
 * turns "male" into a real id; this is how that id gets into the command.
 *
 * Both spellings are handled, and a flag the command does not carry is NOT
 * added: this substitutes, it does not decide. Written out as a new array so
 * the declaration's own command stays the thing the film asked for — that is
 * what `data-media-args-used` records and what two clips are deduplicated on.
 */
export function withFlag(cmd: MediaCommand, flag: string, value: string): MediaCommand {
    const args: string[] = [];
    let replaced = false;
    for (let i = 0; i < cmd.args.length; i++) {
        const arg = cmd.args[i];
        if (arg === flag && i + 1 < cmd.args.length) {
            args.push(flag, value);
            i++;
            replaced = true;
            continue;
        }
        if (arg.startsWith(`${flag}=`)) {
            args.push(`${flag}=${value}`);
            replaced = true;
            continue;
        }
        args.push(arg);
    }
    if (!replaced) return cmd;
    return { subverb: cmd.subverb, args };
}

/**
 * The full argument list to run, with what only the worker knows added.
 *
 * ⚠️ `resolve` takes `--project` and `generate` does NOT — `generate --help`
 * lists no such flag, and passing it fails the call with `unknown_flag`.
 * Both run with cwd set to the project, so `generate` needs nothing; this
 * asymmetry is the CLI's and is pinned by test, because the obvious
 * "supply --project for both" is wrong and fails only at runtime.
 */
export function finalArgs(cmd: MediaCommand, opts: { projectDir: string; outRel?: string }): string[] {
    const args = ["media-use", ...cmd.args];
    if (cmd.subverb === "generate") {
        if (opts.outRel) args.push("--out", opts.outRel);
    } else {
        args.push("--project", opts.projectDir);
    }
    // Both report JSON; `generate` says it is "accepted for symmetry" and
    // always answers in JSON anyway. Added only when the film did not, so a
    // duplicate flag never reaches the parser.
    if (!hasFlag(args, "--json")) args.push("--json");
    return args;
}

/** The same call, priced instead of performed. */
export function planArgs(cmd: MediaCommand, opts: { projectDir: string; outRel?: string }): string[] {
    const args = finalArgs(cmd, opts);
    if (!hasFlag(args, "--plan")) args.push("--plan");
    return args;
}

/** What a priced call would cost, or why it could not be priced. */
export interface Price {
    credits: number;
    usd?: number;
    basis?: string;
}

/**
 * Read `--plan`'s answer.
 *
 * ⚠️ A plan that cannot be read is a REFUSAL, never a zero. The whole reason
 * the pre-flight exists is that the arguments are no longer ours, so the price
 * can no longer be worked out by reading the declaration — a plan we failed to
 * parse, treated as free, would spend the user's money on a call nobody had
 * priced. The one thing in this phase that must not be half-done.
 */
export function priceFromPlan(stdout: string): Price | { error: string } {
    const envelope = lastJSON(stdout);
    if (!envelope) return { error: "the price could not be read: --plan printed nothing a reader could parse" };
    if (envelope.ok === false) {
        return { error: cliError(envelope) ?? "the price could not be read: --plan refused the call" };
    }
    const price = (envelope.price ?? {}) as Record<string, unknown>;
    const credits = firstNumber([price.credits, envelope.credits]);
    if (credits === undefined) {
        return { error: "the price could not be read: --plan named no credit cost" };
    }
    const usd = firstNumber([price.usd, price.list]);
    const basis = typeof price.basis === "string" ? price.basis : undefined;
    return { credits, usd, basis };
}

/**
 * Why the CLI refused, in its own words.
 *
 * ⚠️ Two shapes, both real and both seen on v0.9.39: `error` is a STRING for
 * an account problem (`"no HeyGen sign-in on this machine"`, with a sibling
 * `fix`) and an OBJECT for an argument problem (`{code, message, hint}`). A
 * reader that knew only one of them would hand the model `[object Object]`
 * for exactly the class of failure this phase is meant to make legible —
 * a command the model wrote and got slightly wrong.
 */
/**
 * Envelope messages that say a command failed and nothing about why.
 *
 * ⚠️ MEASURED ON DEV, and it is the failure this phase exists to make legible.
 * A film asked for `resolve --type hologram`, and the CLI printed
 *
 *     error: unknown media type: hologram (known: bgm, sfx, image, icon, logo,
 *            voice, video, brand, grade, lut)
 *     {"ok":false,"error":{"code":"runtime_error","message":"Command failed"}}
 *
 * — the diagnosis on **stderr as a plain line**, and nothing but
 * `"Command failed"` in the JSON. So the design read "hologram: Command
 * failed", which tells the model exactly as little as the silent skip it
 * replaced. The envelope is still preferred, because for an argument fault it
 * carries the better sentence; it is only when the envelope says one of these
 * that the plain output is the one worth having.
 */
const USELESS_ERRORS = new Set(["command failed", "failed", "error", "runtime_error", "unknown error"]);

/** Whether this is a message that names no cause, so stderr should be read. */
export function saysNothing(message: string | null): boolean {
    if (message === null) return true;
    const text = message.trim().toLowerCase().replace(/[.!]+$/, "");
    if (text === "") return true;
    // The code may be appended by cliError as " — <code>"; either half being
    // empty of meaning is enough, since both are generic together.
    return text.split(/\s+—\s+/).every((part) => USELESS_ERRORS.has(part));
}

export function cliError(envelope: Record<string, unknown> | null): string | null {
    if (!envelope) return null;
    const err = envelope.error;
    const extra = [envelope.fix, envelope.hint].find((v) => typeof v === "string" && v.trim() !== "");
    if (typeof err === "string" && err.trim() !== "") {
        return [err.trim(), typeof extra === "string" ? extra.trim() : ""].filter(Boolean).join(" — ");
    }
    if (err && typeof err === "object") {
        const o = err as Record<string, unknown>;
        const message = [o.message, o.code].find((v) => typeof v === "string" && (v as string).trim() !== "");
        const hint = [o.hint, extra].find((v) => typeof v === "string" && (v as string).trim() !== "");
        if (typeof message === "string") {
            return [message.trim(), typeof hint === "string" ? hint.trim() : ""].filter(Boolean).join(" — ");
        }
    }
    return null;
}

/** The project-relative file a call reported writing, if it named one. */
export function pathFromEnvelope(envelope: Record<string, unknown> | null, projectDir: string): string | null {
    if (!envelope) return null;
    const asset = envelope.asset as Record<string, unknown> | undefined;
    const candidates = [envelope.path, envelope.file, envelope.out, envelope.relativePath, asset?.path];
    for (const c of candidates) {
        if (typeof c === "string" && c.trim() !== "") {
            let p = c.trim();
            if (p.startsWith(projectDir)) p = p.slice(projectDir.length);
            return p.replace(/^[/\\]+/, "");
        }
    }
    return null;
}

/**
 * The last JSON object printed on stdout.
 *
 * The CLI prints progress lines before its envelope, and the envelope is
 * always last. Pretty-printed across many lines on some verbs and one line on
 * others, so the whole of stdout is tried before falling back to its last
 * line — a line-only reader returned null for every `--plan`, which prints
 * its JSON indented.
 */
export function lastJSON(stdout: string): Record<string, unknown> | null {
    const text = (stdout ?? "").trim();
    if (text === "") return null;
    const whole = tryJSON(text);
    if (whole) return whole;
    // ⚠️ EVERY opening brace from the end, not just the last one.
    //
    // The last `{` in a pretty-printed envelope is an INNER object — `"asset":
    // {` — and slicing from there leaves a trailing `}` that will not parse.
    // With only that one attempt and a line-by-line fallback, an envelope that
    // is both preceded by a progress line and printed across several lines
    // defeated all three readers and came back null: every resolve then
    // reported "it ran, but the reply named no file" and had its element
    // stripped from the film, and every `--plan` came back unpriceable, which
    // refuses the generation outright. Both from a shape the CLI is free to
    // print at any version.
    for (let i = text.lastIndexOf("{"); i >= 0; i = text.lastIndexOf("{", i - 1)) {
        const parsed = tryJSON(text.slice(i));
        if (parsed) return parsed;
        if (i === 0) break;
    }
    return null;
}

function tryJSON(text: string): Record<string, unknown> | null {
    if (!text.startsWith("{")) return null;
    try {
        const parsed = JSON.parse(text);
        return parsed && typeof parsed === "object" && !Array.isArray(parsed) ? (parsed as Record<string, unknown>) : null;
    } catch {
        return null;
    }
}

function firstNumber(values: unknown[]): number | undefined {
    for (const v of values) {
        if (typeof v === "number" && Number.isFinite(v)) return v;
    }
    return undefined;
}

/**
 * The command an OLD film means.
 *
 * ── The migration, and the only place the old vocabulary survives ─────────
 * Every design already in S3 carries `data-media` and `data-media-intent`, and
 * they must keep preparing without being rewritten. So the old attributes are
 * translated into the command they always stood for, once, here — rather than
 * kept alive as a second code path beside the new one. Everything downstream
 * sees a command and does not know which kind of film it came from.
 *
 * `avatar` becomes its `generate` form; everything else becomes `resolve`.
 * `voice` is translated too, even though media.ts serves it through HeyGen's
 * TTS directly rather than through the CLI — the translation is what tells the
 * rest of the code this element is a declaration at all.
 */
export function legacyCommand(attrs: Record<string, string | undefined>): string[] | null {
    const type = (attrs["data-media"] || "").trim().toLowerCase();
    const intent = (attrs["data-media-intent"] || "").trim();
    if (type === "" || intent === "") return null;

    if (type === "avatar") {
        const photo = (attrs["data-media-photo"] || "").trim();
        // An avatar with no photograph was ignored before this and is ignored
        // now: the whole point is THIS person, and there is nothing to guess.
        if (photo === "") return null;
        const args = ["generate", "--type", "avatar", "--photo", photo, "--script", intent];
        const voice = (attrs["data-media-voice"] || "").trim();
        if (voice !== "") args.push("--voice", voice);
        return args;
    }

    const args = ["resolve", "--type", type, "--intent", intent];
    const entity = (attrs["data-media-entity"] || "").trim();
    if (entity !== "") args.push("--entity", entity);
    return args;
}
