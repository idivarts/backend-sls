/**
 * Resolving the media a film asked for.
 *
 * ── The shape of this ─────────────────────────────────────────────────────
 * The authoring model cannot fetch anything: it writes one HTML document in
 * a Lambda with no CLI. So it DECLARES what a scene needs —
 *
 *     <img data-media="image" data-media-intent="cold brew poured over ice">
 *     <audio data-media="bgm" data-media-intent="upbeat lo-fi, no vocals">
 *
 * — and this resolves each declaration with Hyperframes' own `media-use`,
 * which searches the HeyGen catalogue, generates where it must, and drops a
 * real file into the project's assets/ with a ledger entry. The declaration
 * is then rewritten into an ordinary src.
 *
 * ── Why here and not at authoring time ────────────────────────────────────
 * `media-use` is a CLI verb. The authoring job is Go, in a Lambda, with no
 * node and no Hyperframes. The worker already materialises the project,
 * already has the CLI, and already runs before both the preview and the
 * render — so a declaration is resolved once, on whichever of those comes
 * first, and the result is uploaded back so the other reuses it.
 *
 * ── Why the key is passed here and nowhere else ───────────────────────────
 * hyperframesEnv() builds the render subprocess's environment from an
 * allowlist precisely so a render cannot reach a paid API: "a render that
 * can reach a paid API is a render that can spend outside the wallet, with
 * no 402 in front of it". That argument still holds for `render`. Resolution
 * is the metered step, so the credential is added for THESE invocations
 * only, and a credit ceiling is written into the project first so the CLI
 * itself refuses to spend past what the wallet allows.
 *
 * ── The one exception: voice ──────────────────────────────────────────────
 * `media-use` cannot resolve a voiceover on this account, and the reason is
 * a deprecated endpoint rather than a missing entitlement: its provider asks
 * for a "starfish" engine voice, which neither /v2 nor /v3 lists any more.
 * Voice therefore goes straight to HeyGen's /v3 TTS — see tts.ts, which
 * explains it in full — and hands back an ordinary project-relative path, so
 * nothing downstream knows the difference. Every other kind still goes
 * through the CLI, and should.
 */
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { isAbsolute, join } from "node:path";

import { hyperframesEnv, runHyperframes } from "./hyperframes";
import {
    applyEdits,
    findElements,
    setAttribute,
    type Edit,
    type FoundElement,
} from "./html-edit";
import { flagValue, hasFlag } from "./cli-args";
import {
    ARGS_ATTR,
    cliError,
    finalArgs,
    lastJSON,
    legacyCommand,
    outFor,
    pathFromEnvelope,
    planArgs,
    priceFromPlan,
    readCommand,
    saysNothing,
    withFlag,
    type MediaCommand,
} from "./media-command";
import { TTS_MODEL_IS_FREE, synthesizeVoice } from "./tts";
import { chooseVoice } from "./voices";

/**
 * ── Where the media vocabulary went (Phase 21b) ──────────────────────────
 * `MEDIA_TYPES` and `GENERATED_TYPES` used to live here: seven type names we
 * maintained, and the line that made them a trap —
 *
 *     if (!MEDIA_TYPES.has(type) || intent === "") continue;
 *
 * A declaration this worker could not build a command for was SKIPPED: the
 * film rendered without it and nothing anywhere said why — not the log, not
 * the design, not the model's next turn.
 *
 * The film now carries the command itself and the worker screens it — see
 * media-command.ts for the boundary and for the adapter that keeps every
 * design already in S3 working. `generate --type` alone accepts image, video,
 * lipsync, avatar, cutout, voice and music; four of those had no path through
 * this file at all, and none of its flags beyond --photo, --script and
 * --voice could be reached however the film was written.
 *
 * Nothing replaces them as a GATE. A type the CLI does not accept is refused
 * by the CLI, whose message says what it does accept, and that message reaches
 * the model and the user as a problem on the design.
 */

/**
 * The generated kinds that are SOMEONE SPEAKING, so the worker knows their
 * file has sound without opening it. See soundDeclaration.
 */
const SPEAKING_TYPES = new Set(["avatar", "lipsync"]);

/**
 * How long one resolution may take.
 *
 * A generated image or track is a real round trip to a model, so this is
 * generous — but bounded, because the preview that triggered it is a user
 * watching a spinner.
 */
const RESOLVE_TIMEOUT_MS = 180_000;

/**
 * How long pricing one call may take.
 *
 * Far shorter than a resolution, because `--plan` makes nothing: it is a
 * catalogue lookup and some arithmetic. Measured on v0.9.39, a music plan
 * answers offline in well under a second. Bounded anyway, since a film with
 * six generations prices six times before it starts, and a pre-flight that
 * can hang is a pre-flight that turns into a timeout nobody can explain.
 */
const PLAN_TIMEOUT_MS = 30_000;

/** One declaration found in the document. */
interface Declaration {
    /** The screened command, subverb included. */
    command: MediaCommand;
    /**
     * The attribute exactly as the document carries it, stamped back as
     * `data-media-args-used` once the file exists.
     *
     * ⚠️ This is what makes an EDITED command re-resolve. A clip counts as
     * served when `data-media-resolved` agrees with its `src`, so changing the
     * command on a clip that already has a file used to do nothing at all —
     * the same silent no-op that `voiceChanged` was written for, except now it
     * applies to every flag rather than only the voice. A change that does
     * nothing is worse than a refusal: there is nothing to read and nothing to
     * try.
     */
    raw: string;
    /** `--type`, for the output path and for the voice special case. */
    type: string;
    elementId: string;
    tagName: string;
    /** What this request is, for deduplication. */
    key: string;
    /**
     * ── Legacy fields, for the one kind the CLI cannot serve ─────────────
     * A voiceover goes to HeyGen's /v3 TTS directly rather than through
     * `media-use` — see the module header and tts.ts. These are what that
     * path needs, read back out of the command.
     */
    intent: string;
    voice?: string;
    photo?: string;
    /** `--entity`, where a resolve named one: the brand a logo belongs to. */
    entity?: string;
}

/**
 * What makes a declaration unreadable, for the report.
 *
 * A command we cannot run is a PROBLEM, never a skip. This is the bug fix at
 * the heart of Phase 21b: the old code's `continue` is what let a film go out
 * silently missing its sound.
 */
interface BadDeclaration {
    elementId: string;
    why: string;
}

export interface MediaResolution {
    /** Declarations found, whether or not they resolved. */
    found: number;
    /** Declarations that produced a file. */
    resolved: number;
    /** Project-relative paths written, for uploading back. */
    files: string[];
    /** One line per declaration that did not resolve, for the report. */
    problems: string[];
    /** True when index.html was rewritten. */
    changed: boolean;
}

/**
 * Write the ceiling the CLI enforces on itself.
 *
 * `.hyperframes/credit-limit.json` is Hyperframes' own mechanism: every paid
 * call refuses what would take the project past it. Writing it from the
 * org's wallet means the spend limit is enforced inside the tool rather than
 * only checked after the fact by us.
 */
export async function writeCreditLimit(projectDir: string, credits: number): Promise<void> {
    if (!Number.isFinite(credits) || credits < 0) return;
    const dir = join(projectDir, ".hyperframes");
    await mkdir(dir, { recursive: true });
    await writeFile(join(dir, "credit-limit.json"), JSON.stringify({ credits: Math.floor(credits) }), "utf8");
}

/**
 * The command an element carries, in whichever form it carries it.
 *
 * Returns null when the element is not a declaration at all — it already has
 * its file, or it never asked for one.
 */
export function commandForElement(
    attrs: Record<string, string | undefined>
): { raw: string; command: MediaCommand } | { raw: string; error: string } | null {
    const written = (attrs[ARGS_ATTR] || "").trim();
    // ── A command, or the old attributes translated into one ─────────────
    // Every design already in S3 carries the old pair, and they must keep
    // preparing untouched. The adapter is the migration, and the only place
    // the old vocabulary survives — see legacyCommand.
    const raw = written !== "" ? written : jsonOrEmpty(legacyCommand(attrs));
    if (raw === "") return null;
    const read = readCommand(raw);
    if ("error" in read) return { raw, error: read.error };
    return { raw, command: read };
}

function jsonOrEmpty(args: string[] | null): string {
    return args ? JSON.stringify(args) : "";
}

/**
 * Every media declaration in the document, in order, and every one that could
 * not be read.
 *
 * ⚠️ The second half of that return value IS Phase 21b. The old version
 * `continue`d past anything it did not recognise, which is how a film went out
 * missing a sound nobody could see was missing. A declaration the worker
 * cannot run now fails loudly into `mediaProblems`, where the model and the
 * user can both read it — and the model, having written the command, is the
 * one that can act on the complaint.
 */
export function readDeclarations(html: string): Declaration[] {
    return splitDeclarations(html).declarations;
}

export function splitDeclarations(html: string): { declarations: Declaration[]; bad: BadDeclaration[] } {
    // ── What counts as a declaration now ─────────────────────────────────
    // "Carries a command and has no file yet", rather than "has a type we
    // recognise". The `src` test is what the detection is really about: an
    // element with a file is not asking for one.
    const els = findElements(
        html,
        (el) => typeof el.attrs[ARGS_ATTR] === "string" || typeof el.attrs["data-media"] === "string"
    );
    const declarations: Declaration[] = [];
    const bad: BadDeclaration[] = [];
    for (const el of els) {
        // ── Already served ───────────────────────────────────────────────
        // A resolved declaration keeps its command and its intent, because
        // the script panel edits a voiceover BY its words — those are the
        // only record of that line, and a film that threw them away could
        // show a script of its on-screen text and nothing of what it SAYS.
        // So what marks a declaration done is data-media-resolved agreeing
        // with the src AND the command being the one that made it.
        if (served(el)) continue;
        const found = commandForElement(el.attrs);
        if (found === null) continue;
        if ("error" in found) {
            bad.push({ elementId: el.attrs["id"] || "", why: found.error });
            continue;
        }
        const args = found.command.args;
        const type = (flagValue(args, "--type") || "").trim().toLowerCase();
        declarations.push({
            command: found.command,
            raw: found.raw,
            type,
            elementId: el.attrs["id"] || "",
            tagName: el.tagName,
            key: declarationKey(found.command),
            // The words, wherever this command keeps them. `--intent` for a
            // resolve, `--script` or `--prompt` for a generate.
            intent: (flagValue(args, "--intent") || flagValue(args, "--script") || flagValue(args, "--prompt") || "").trim(),
            voice: flagValue(args, "--voice")?.trim() || undefined,
            photo: flagValue(args, "--photo")?.trim() || undefined,
            entity: flagValue(args, "--entity")?.trim() || undefined,
        });
    }
    return { declarations, bad };
}

/**
 * Whether this element already has what it asked for.
 *
 * Three ways to still be waiting, and the third is new in Phase 21b:
 *   · it has no file, or the file is not the one it was given;
 *   · its voice changed (the legacy attribute — see voiceChanged);
 *   · its COMMAND changed. Editing the command on a clip that already had a
 *     file used to do nothing whatever, because `data-media-resolved` still
 *     agreed with `src`. Now that every flag is the model's to choose, that
 *     silent no-op would apply to all of them rather than only the voice.
 */
function served(el: FoundElement): boolean {
    const resolved = (el.attrs["data-media-resolved"] || "").trim();
    if (resolved === "" || resolved !== (el.attrs["src"] || "").trim()) return false;
    if (voiceChanged(el)) return false;
    return !commandChanged(el);
}

/**
 * Whether the command on this clip is not the one that produced its file.
 *
 * ⚠️ A clip with NO `data-media-args-used` is NOT stale, for the same reason
 * `voiceChanged` says so about `data-media-voice-used`: every design made
 * before this attribute existed is in that state, and treating them as stale
 * would re-generate — and re-charge for — work already paid for, on the next
 * preview of a film nobody had changed.
 */
export function commandChanged(el: FoundElement): boolean {
    const used = el.attrs["data-media-args-used"];
    if (typeof used !== "string") return false;
    const now = commandForElement(el.attrs);
    if (now === null) return false;
    return canonical(used) !== canonical(now.raw);
}

/** Two spellings of the same command compared as the same command. */
function canonical(raw: string): string {
    const read = readCommand(raw);
    if ("error" in read) return (raw || "").trim();
    return declarationKey(read);
}

/**
 * What makes two declarations the same request.
 *
 * The command, and nothing but the command: two elements that ask for exactly
 * the same thing are served once and given the same file — which is right for
 * a music bed named twice, and the reason a film does not pay for the same
 * photograph in two scenes.
 *
 * ⚠️ This used to be a tuple of the five attributes we happened to read, and
 * every field left out of it was a real bug: two clips saying the same words
 * in different VOICES were handed one recording, then stamped as served so it
 * could never be put right. Keying on the whole command cannot have that class
 * of defect, because there is nothing left to leave out.
 *
 * The subverb and `--type` are compared without case, since the CLI treats
 * them that way and a film asking for `BGM` twice should not pay twice. Every
 * other value keeps its case: a script's capitals are the words it says.
 */
export function declarationKey(command: MediaCommand): string {
    const args = command.args.map((a) => a.trim());
    const out = args.map((arg, i) => {
        if (i === 0) return arg.toLowerCase();
        const previous = args[i - 1];
        if (previous === "--type") return arg.toLowerCase();
        if (arg.startsWith("--type=")) return arg.toLowerCase();
        return arg;
    });
    return out.join("\u0000");
}

/**
 * Whether this clip was made in a voice it no longer asks for.
 *
 * ── The silent change this exists for ───────────────────────────────────
 * A clip counts as served when data-media-resolved agrees with its src, and
 * that is all it used to check. So asking for a different voice — the whole
 * point of search_voices, and the first thing anyone does after hearing the
 * wrong one — rewrote data-media-voice, resolved nothing, and left the film
 * sounding exactly as it did. A change that does nothing is worse than a
 * refusal: there is nothing to read and nothing to try.
 *
 * data-media-voice-used is stamped beside data-media-resolved, so the file
 * carries the voice that made it.
 *
 * ⚠️ A clip with NO data-media-voice-used is NOT stale. Every avatar made
 * before this existed is in that state, and treating it as stale would
 * re-generate — and re-charge for — work already paid for, on the next
 * preview of a film nobody had changed.
 */
export function voiceChanged(el: FoundElement): boolean {
    const used = el.attrs["data-media-voice-used"];
    if (typeof used !== "string") return false;
    return used.trim() !== (el.attrs["data-media-voice"] || "").trim();
}

/**
 * The project-relative path `media-use resolve --json` reported.
 *
 * Its envelope has changed shape between versions and is not documented as
 * stable, so several likely keys are tried before giving up — and giving up
 * is a problem reported, never a guess.
 */
export function pathFromResolveJSON(stdout: string, projectDir: string): string | null {
    let parsed: unknown;
    try {
        parsed = JSON.parse(stdout.trim().split("\n").filter(Boolean).pop() ?? "");
    } catch {
        return null;
    }
    const obj = parsed as Record<string, unknown>;
    const candidates = [obj?.path, obj?.file, obj?.relativePath, (obj?.asset as Record<string, unknown>)?.path];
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
 * Resolve every declaration in the project's index.html.
 *
 * Non-fatal throughout. A film whose music could not be found is still a
 * film, and failing the whole job over it would mean a brief that mentioned
 * a song could never be previewed at all.
 */
export async function resolveProjectMedia(
    projectDir: string,
    opts: { heygenApiKey?: string; creditCeiling?: number } = {}
): Promise<MediaResolution> {
    const indexPath = join(projectDir, "index.html");
    const original = await readFile(indexPath, "utf8");
    const { declarations, bad } = splitDeclarations(original);
    const result: MediaResolution = { found: declarations.length, resolved: 0, files: [], problems: [], changed: false };

    // ── A command we cannot read is said out loud ────────────────────────
    // Before Phase 21b this was a `continue` and the film went out missing a
    // sound nobody could see was missing. Reported first, so the problem
    // arrives even on a film where nothing else needed doing.
    for (const b of bad) {
        console.log(`[media] UNREADABLE ${b.elementId || "(no id)"}: ${b.why}`);
        result.problems.push(`${b.elementId || "a media element"}: ${b.why}`);
    }

    // ── Nothing to fetch is not nothing to do ────────────────────────────
    // This used to return here, and that quietly made every later fix to
    // the captions unreachable: a film whose media is all resolved has no
    // declarations, so the caption pass below never ran — and a caption
    // track left stale by an earlier run could never catch up, however
    // many times it was rendered. Only a film with neither declarations
    // NOR caption tracks has nothing to do here.
    // ── …and neither is a film whose media is all already here ──────────
    // A generated clip that nobody said has sound is refused by check
    // forever: its generation is paid for and will not run again, so it
    // declares nothing, and without this it falls straight out of the
    // return above with the document untouched. Measured on dev — the same
    // avatar refused by the same message on two consecutive runs, the
    // second with the fix for it deployed, because the fix sat below a
    // return it never reached. See soundDeclarations.
    const stuckSound = soundDeclarations(original);
    if (declarations.length === 0 && captionTracks(original).length === 0) {
        // `bad` is already on result.problems, which is what carries it back.
        if (stuckSound.length === 0) return result;
        await writeFile(indexPath, applyEdits(original, stuckSound), "utf8");
        result.changed = true;
        console.log(`[media] declared the sound of ${stuckSound.length} generated clip(s) already in the film`);
        return result;
    }

    // ── Say what is happening ────────────────────────────────────────────
    // The first run of this resolved nothing and left no trace: problems go
    // back to the caller as warnings on a document, and the worker log — the
    // only place anyone looks when a preview misbehaves — said nothing at
    // all. A paid step that can fail silently is a step nobody can debug.
    console.log(
        `[media] ${declarations.length} declaration(s)` +
            (declarations.length > 0 ? `: ${declarations.map((d) => d.type).join(", ")}` : "") +
            `, ${captionTracks(original).length} caption track(s)` +
            ` · credential ${opts.heygenApiKey ? "present" : "ABSENT"}` +
            (typeof opts.creditCeiling === "number" ? ` · ceiling ${opts.creditCeiling}` : "")
    );

    if (typeof opts.creditCeiling === "number") {
        await writeCreditLimit(projectDir, opts.creditCeiling);
    }

    const env = hyperframesEnv();
    if (opts.heygenApiKey) env.HEYGEN_API_KEY = opts.heygenApiKey;

    // Resolved first, then spliced in one pass: an edit shifts every later
    // offset, and re-parsing between each would make the offsets of the
    // declarations we already looked at meaningless.
    const edits: Edit[] = [];
    const resolvedFor = new Map<string, string>();
    // Element id → the voiceover file resolved for it, so a caption track
    // can find the audio it is meant to follow.
    const voiceFor = new Map<string, string>();
    // How long each voiceover turned out to be, so a line that does not fit
    // the slot it was written for can be said out loud rather than silently
    // cut in the finished film.
    const spokenSeconds = new Map<string, number>();
    // Declarations that could not be resolved, keyed the same way, so their
    // elements can be taken out rather than left pointing at nothing.
    const failed = new Set<string>();
    // Numbers the files `generate` writes, since it names no path back.
    let generatedCount = 0;
    // The ids of voiceovers that failed, so a caption track following one
    // can say why it has nothing — without saying it about every track
    // whose audio simply has not changed.
    const failedVoiceIDs = new Set<string>();

    // ── The register becomes a real voice, once, before anything runs ───
    // See withFlag for the bug this is. Done here rather than at the call
    // because the PRICE has to be for the command that will actually run, and
    // because a film with the same avatar in three scenes should ask HeyGen's
    // catalogue once.
    const spoken = new Map<string, MediaCommand>();
    for (const d of declarations) {
        if (spoken.has(d.key)) continue;
        spoken.set(d.key, await speakableCommand(d, opts));
    }
    const commandFor = (d: Declaration): MediaCommand => spoken.get(d.key) ?? d.command;

    // ── Price every generation BEFORE spending anything ─────────────────
    // See priceGenerations: the arguments are the model's now, so a
    // declaration can no longer be priced by reading it.
    const pricing = await priceGenerations(declarations, commandFor, projectDir, env, opts, result);

    for (const d of declarations) {
        const key = d.key;
        const refusedPrice = pricing.refusals.get(key);
        if (refusedPrice) {
            failed.add(key);
            if (d.type === "voice" && d.elementId) failedVoiceIDs.add(d.elementId);
            continue;
        }
        let rel = resolvedFor.get(key) ?? null;

        if (rel === null && d.type === "voice") {
            // ── Voice is the one kind media-use cannot serve ──────────────
            // Not an auth problem: its provider asks for a "starfish" engine
            // voice, an engine this account's catalogue does not have on
            // either /v2 or /v3, so it gives up before it ever calls TTS.
            // The same key works directly against /v3. See tts.ts.
            const startedAt = Date.now();
            const why = voiceRefusal(opts);
            if (why) {
                console.log(`[media] voice REFUSED: ${why}`);
                result.problems.push(`voice "${trim(d.intent)}": ${why}`);
                failed.add(key);
                if (d.elementId) failedVoiceIDs.add(d.elementId);
                continue;
            }
            // ── Who is reading it ────────────────────────────────────────
            // data-media-voice, so "a male narrator" is something a film can
            // actually ask for; see voices.ts. An id goes straight through.
            // data-media-entity stays a fallback because that is where a
            // voice id was documented before this existed — but only as an
            // id: the contract documents data-media-entity as the BRAND for
            // a logo, so a model may well write entity="narrator" out of
            // symmetry, and passing that through as a voice_id would turn a
            // working voiceover into a 400.
            const reader = await chooseVoice(d.voice, {
                apiKey: opts.heygenApiKey,
            });
            if (d.voice) console.log(`[media] voice ${d.elementId || ""}: ${reader.note}`);
            try {
                const spoken = await synthesizeVoice({
                    projectDir,
                    apiKey: opts.heygenApiKey as string,
                    text: d.intent,
                    voiceId: reader.isId ? reader.value : voiceIdFromEntity(d.entity),
                });
                rel = spoken.path;
                resolvedFor.set(key, rel);
                result.files.push(rel);
                if (spoken.duration) spokenSeconds.set(key, spoken.duration);
                console.log(`[media] voice resolved to ${rel} in ${Date.now() - startedAt}ms`);
            } catch (err) {
                const msg = err instanceof Error ? err.message : String(err);
                console.log(`[media] voice FAILED after ${Date.now() - startedAt}ms: ${msg}`);
                result.problems.push(`voice "${trim(d.intent)}": ${msg}`);
                failed.add(key);
                if (d.elementId) failedVoiceIDs.add(d.elementId);
                continue;
            }
        }

        if (rel === null) {
            // ── The film's own command, with what only we know added ─────
            // No translation, no vocabulary, no dispatch on type. `--out`
            // where the CLI needs one, `--project` where it takes one, and
            // the model's flags exactly as it wrote them. See finalArgs for
            // the asymmetry between the two subcommands.
            const generated = d.command.subverb === "generate";
            const outRel = generated ? outFor(d.type, ++generatedCount) : undefined;
            const args = finalArgs(commandFor(d), { projectDir, outRel });
            const startedAt = Date.now();
            const run = await runHyperframes(projectDir, args, { env, timeoutMs: RESOLVE_TIMEOUT_MS });
            const envelope = lastJSON(run.stdout);
            if (run.code !== 0 || envelope?.ok === false) {
                // ── The CLI's own words, to the model that wrote the command ──
                // This is the path that matters most in Phase 21b: the
                // argument was the model's, so the CLI's complaint about it
                // is the one thing that can teach it. `cliError` reads both
                // envelope shapes; `cliFailure` catches a failure that never
                // produced an envelope at all.
                const why = bestReason(envelope, run.stderr, run.stdout, run.code);
                console.log(`[media] ${label(d)} FAILED after ${Date.now() - startedAt}ms: ${why}`);
                result.problems.push(`${label(d)}: ${why}`);
                failed.add(key);
                if (d.type === "voice" && d.elementId) failedVoiceIDs.add(d.elementId);
                continue;
            }
            // `generate` names no path back — `--out` already said where it
            // goes — so the path we gave it is the answer. `resolve` reports
            // one, and which key it reports under has changed between
            // versions, so several are tried.
            rel = generated ? (outRel as string) : pathFromEnvelope(envelope, projectDir);
            if (!rel) {
                console.log(`[media] ${label(d)} returned no path. stdout: ${trim(run.stdout.replace(/\s+/g, " "))}`);
                result.problems.push(`${label(d)}: it ran, but the reply named no file`);
                failed.add(key);
                continue;
            }
            // The whole envelope, trimmed. Which provider answered and what
            // it cost are the two things nobody can see from outside, and
            // the budget for this work is small enough that guessing from
            // response times is not good enough.
            console.log(
                `[media] ${label(d)} resolved to ${rel} in ${Date.now() - startedAt}ms · ` +
                    trim(run.stdout.replace(/\s+/g, " "), 400)
            );
            resolvedFor.set(key, rel);
            result.files.push(rel);
        }
        if (d.type === "voice" && d.elementId) {
            voiceFor.set(d.elementId, rel);
            const audioEl = findElements(original, (e) => e.attrs["id"] === d.elementId)[0];
            if (audioEl) {
                // ── Does it fit? ──────────────────────────────────────────
                // The renderer plays an audio element for its data-duration
                // and not a moment longer, so a line written longer than
                // its scene is cut off mid-sentence — and the next scene's
                // voiceover starts talking over the end of it. Seen on the
                // first real reel: nine words in a three-second scene came
                // out as "Ditch the sweet milk, experience pure". Nothing
                // here can fix it (lengthening the clip would push every
                // later scene, shortening the words is the author's call),
                // but it must not be silent. The authoring contract now
                // gives the model a word budget; this catches the times it
                // does not keep to it.
                const slot = durationSeconds(audioEl);
                const spokenFor = spokenSeconds.get(key);
                if (spokenFor !== undefined && slot !== undefined && slot > 0 && spokenFor > slot + 0.25) {
                    const why =
                        `${spokenFor.toFixed(1)}s of speech in a ${slot}s slot — ` +
                        `the film will cut it off, and the next line will talk over it`;
                    console.log(`[media] voice ${d.elementId} does not fit: ${why}`);
                    result.problems.push(`voice "${trim(d.intent)}": ${why}`);
                }
            }
        }
        result.resolved++;
    }

    // ── Say that a generated clip has sound ─────────────────────────────
    // Over the WHOLE document, and not only over what resolved a moment
    // ago, because a film whose avatar was generated by an earlier run is
    // exactly the film that is stuck: the generation is paid for and will
    // not happen again, so a pass that only looked at this run's work would
    // leave it refused forever. See soundDeclaration.
    const soundEdits = soundDeclarations(original, new Set(resolvedFor.keys()));

    // Falls through when nothing resolved: the caption pass below may
    // still have work, and returning here is what kept a stale track
    // stale.
    if (resolvedFor.size === 0 && failed.size === 0) {
        const rebuilt = [
            ...soundEdits,
            ...(await rebuildCaptions(projectDir, original, env, voiceFor, failedVoiceIDs, result)),
        ];
        if (rebuilt.length === 0) return result;
        await writeFile(indexPath, applyEdits(original, rebuilt), "utf8");
        result.changed = true;
        console.log(`[media] rewrote index.html with ${rebuilt.length} edit(s)`);
        return result;
    }
    edits.push(...soundEdits);

    // Re-find the elements against the ORIGINAL source, now that every path
    // is known, so all the offsets come from one parse.
    const els = findElements(
        original,
        (el) => typeof el.attrs[ARGS_ATTR] === "string" || typeof el.attrs["data-media"] === "string"
    );
    for (const el of els) {
        const found = commandForElement(el.attrs);
        // An element whose command could not be read is already on the
        // problems list; there is nothing to splice into it.
        if (found === null || "error" in found) continue;
        const key = declarationKey(found.command);
        const rel = resolvedFor.get(key);
        if (!rel) {
            // ── A declaration nobody could serve takes its element with it ──
            // Left in place, an <audio data-media="voice"> that did not
            // resolve is an audio element with no src, and the gate refuses
            // the whole film over it: one unavailable provider and nothing
            // previews. Found on dev when voice turned out to need the
            // OAuth path rather than an API key, and a reel that was
            // otherwise complete — photograph, music, captions markup —
            // could not be seen at all.
            //
            // So the element goes. A film missing its soundtrack is a film;
            // a film that refuses to render is not. The problem is already
            // on the warnings list, so nothing is hidden by this.
            if (failed.has(key)) edits.push({ start: el.start, end: el.end, text: "" });
            continue;
        }

        edits.push(setAttribute(el, "src", rel));
        // ── What the film remembers about its own media ──────────────────
        // The declaration used to be STRIPPED here, so a second run could
        // not resolve it again and pay again. It is kept now, and
        // data-media-resolved is what stops the second run instead (see
        // readDeclarations) — because the words a voiceover says are the
        // only record of that line, and the script panel edits them. A
        // film that threw them away could show a script of its on-screen
        // text and nothing of what it SAYS.
        edits.push(setAttribute(el, "data-media-resolved", rel));
        // Which voice spoke it, so asking for a different one re-makes the
        // clip instead of silently keeping this file. See voiceChanged.
        const asked = el.attrs["data-media-voice"];
        if (typeof asked === "string") {
            edits.push(setAttribute(el, "data-media-voice-used", asked.trim()));
        }
        // And WHICH COMMAND made it, so editing any flag re-makes the clip
        // rather than silently keeping this file. The general form of the
        // voice fix above, now that every flag is the model's to choose.
        // See commandChanged.
        edits.push(setAttribute(el, "data-media-args-used", found.raw));
    }

    edits.push(...(await rebuildCaptions(projectDir, original, env, voiceFor, failedVoiceIDs, result)));

    if (edits.length === 0) return result;
    await writeFile(indexPath, applyEdits(original, edits), "utf8");
    result.changed = true;
    console.log(`[media] rewrote index.html with ${resolvedFor.size} asset(s)`);
    return result;
}

/**
 * Why a call failed, in the most useful words available.
 *
 * ⚠️ The envelope is NOT always the better source, and assuming it was cost a
 * verification run. `resolve --type hologram` answered
 * `{"error":{"code":"runtime_error","message":"Command failed"}}` on stdout
 * with the actual diagnosis — `unknown media type: hologram (known: bgm, sfx,
 * image, …)` — on stderr as a plain line. Preferring the envelope
 * unconditionally put "hologram: Command failed" on the design, which tells
 * the model precisely as little as the silent skip this phase replaced.
 *
 * So: the envelope first, because for an argument fault it carries the better
 * sentence and a hint with it — unless it says nothing, in which case the
 * plain output is read instead. Both, when both have something: the envelope's
 * code is worth keeping beside the explanation.
 */
function bestReason(
    envelope: Record<string, unknown> | null,
    stderr: string,
    stdout: string,
    code: number | null
): string {
    const said = cliError(envelope);
    const plain = cliFailure(stderr, stdout);
    if (!saysNothing(said)) return said as string;
    if (plain !== "" && !saysNothing(plain)) {
        // The generic envelope message is dropped rather than prefixed: "the
        // command failed — unknown media type: hologram" reads as two faults.
        return plain;
    }
    return said || plain || `exit ${code ?? "?"}`;
}

/**
 * Whether this declaration is served by HeyGen's TTS rather than by the CLI.
 *
 * ⚠️ A voiceover does NOT go through `media-use`: resolveProjectMedia
 * intercepts it and calls /v3 directly (see tts.ts and the module header), so
 * it never reaches the branch that runs a command. That makes it wrong to
 * price, in both directions — `generate --type voice` is a command the model
 * may well write, since it is the CLI's own vocabulary for speech and a type
 * this file maps an output path for:
 *
 *   · counted toward the ceiling, it charges the film for a call that never
 *     happens, so a film can be refused as too expensive on the strength of
 *     a free voiceover;
 *   · and a `--plan` that cannot answer — no envelope, an auth refusal —
 *     records a refusal, which DROPS a line the TTS path would have spoken
 *     for nothing.
 *
 * Keyed on the type rather than the subverb because that is what the
 * interception is keyed on; the two must agree or one of them is dead code.
 */
function servedByTTS(d: Declaration): boolean {
    return d.type === "voice";
}

/**
 * The command as the CLI will receive it: the film's own, with the one thing
 * only we know filled in.
 *
 * ⚠️ A LANGUAGE IS NOT A VOICE, and this is the only thing standing between
 * that fact and every avatar sounding like the same woman.
 *
 * The contract asks the model for a register in words — "male", "a warm older
 * woman" — because a HeyGen voice id is a field nothing could fill. The CLI
 * takes `--voice` too, but it reads a word it does not recognise as a language
 * and a language as "HeyGen's first public voice in it": female. So the first
 * working talking photo on dev was a man who spoke as Leanne, with nothing
 * failing anywhere. voices.ts searches the catalogue with the API key the film
 * never sees; this puts the id it finds into the command.
 *
 * Only `generate`, and only where the film named a voice. Where the catalogue
 * has nothing, chooseVoice falls back to a language and says so in its note —
 * which is the old behaviour, logged rather than silent.
 */
async function speakableCommand(d: Declaration, opts: { heygenApiKey?: string }): Promise<MediaCommand> {
    if (d.command.subverb !== "generate") return d.command;
    const asked = flagValue(d.command.args, "--voice");
    if (asked === undefined || asked.trim() === "") return d.command;
    const reader = await chooseVoice(asked, { apiKey: opts.heygenApiKey });
    console.log(`[media] ${label(d)} voice: ${reader.note}`);
    if (reader.value === asked) return d.command;
    return withFlag(d.command, "--voice", reader.value);
}

/** A declaration in words, for a log line and for a problem on the design. */
function label(d: Declaration): string {
    const what = d.type || d.command.subverb;
    return d.intent ? `${what} "${trim(d.intent)}"` : what;
}

/** What the pre-flight concluded. */
interface Pricing {
    /** key to why this declaration must not run. */
    refusals: Map<string, string>;
    /** key to what it will cost, where it was priced. */
    credits: Map<string, number>;
}

/**
 * Price every `generate` in the film before a single one of them runs.
 *
 * -- Why this is blocking rather than nice to have ------------------------
 * While the arguments were ours, a declaration could be priced by READING it:
 * an avatar was an avatar and cost what an avatar costs. It no longer can be.
 * The same `--type video` is $0.09 for five seconds from a first frame and
 * $0.18 for ten, and `--model`, `--reference` and `--seconds` all move it. A
 * free-form command whose price nobody checked is an open tab.
 *
 * `--plan` prices a call and makes nothing, so the whole film is costed first
 * and then either runs or does not. That is the difference between this and
 * the credit ceiling the CLI already enforces: the ceiling stops the call that
 * would cross it, which on a four-clip film means paying for three and failing
 * on the fourth -- a half-made film and a spent wallet. Priced up front, the
 * film is refused whole, before anything is bought.
 *
 * WARNING: a declaration that could not be PRICED is refused, never run. A
 * plan that failed and was read as free is exactly how an unpriced call gets
 * paid for.
 *
 * The ceiling is still written into the project as well (writeCreditLimit), so
 * the CLI refuses independently of this. Two mechanisms on purpose: this one
 * is the one that can explain itself to the user.
 */
async function priceGenerations(
    declarations: Declaration[],
    commandFor: (d: Declaration) => MediaCommand,
    projectDir: string,
    env: NodeJS.ProcessEnv,
    opts: { heygenApiKey?: string; creditCeiling?: number },
    result: MediaResolution
): Promise<Pricing> {
    const pricing: Pricing = { refusals: new Map(), credits: new Map() };
    // One price per distinct request: a music bed named twice is bought once,
    // so costing it twice would refuse films that are affordable.
    const seen = new Set<string>();
    const toPrice = declarations.filter(
        (d) => d.command.subverb === "generate" && !servedByTTS(d) && !seen.has(d.key) && seen.add(d.key)
    );
    if (toPrice.length === 0) return pricing;

    let planned = 0;
    for (const d of toPrice) {
        // The real command, with a stand-in output path: the price depends on
        // the ARGUMENTS — the type, the model, the length — and not on the
        // filename, and the real index is not known until the loop that runs
        // them reaches this one. Anything the price does come to depend on
        // must be in here.
        const args = planArgs(commandFor(d), { projectDir, outRel: outFor(d.type, 0) });
        const run = await runHyperframes(projectDir, args, { env, timeoutMs: PLAN_TIMEOUT_MS });
        const price = priceFromPlan(run.stdout);
        if ("error" in price) {
            const why = bestReason(lastJSON(run.stdout), run.stderr, run.stdout, run.code) || price.error;
            console.log(`[media] ${label(d)} NOT PRICED: ${why}`);
            // Refused, not run. See the warning in this function's header.
            pricing.refusals.set(d.key, why);
            result.problems.push(`${label(d)}: it could not be priced, so it was not made - ${why}`);
            continue;
        }
        pricing.credits.set(d.key, price.credits);
        planned += price.credits;
        console.log(
            `[media] ${label(d)} would cost ${price.credits} credits` +
                (price.usd !== undefined ? ` ($${price.usd})` : "") +
                (price.basis ? ` - ${price.basis}` : "")
        );
    }

    // -- The ceiling, applied to the film rather than to each call --------
    const ceiling = opts.creditCeiling;
    if (typeof ceiling === "number" && planned > ceiling) {
        const why =
            `This film ${COST_REFUSAL} — its generations would cost ${Math.ceil(planned)} ` +
            `credits and ${Math.floor(ceiling)} are left, so none of them were made. ` +
            `Shorten a clip, ask for fewer, or top the wallet up. Nothing has been charged.`;
        console.log(`[media] REFUSED the whole film: ${why}`);
        for (const d of toPrice) {
            if (pricing.refusals.has(d.key)) continue;
            pricing.refusals.set(d.key, why);
        }
        // Once for the film, not once per clip: the user has one decision to
        // make, and four identical sentences do not help them make it.
        result.problems.push(why);
    }
    return pricing;
}

/**
 * COST_REFUSAL marks the one problem that is about money rather than media.
 *
 * ── Why a shared constant and not a literal ──────────────────────────────
 * Every other entry in `problems` is a thing that went wrong with ONE clip,
 * and markDesignV3PreviewIncomplete summarises a list of those as "This film
 * is missing 3 things it asked for." — which is right for missing files and
 * wrong for this: the user is not missing anything, they have hit a cap, the
 * other entries are consequences of it, and the summary form would delete the
 * only sentence they can act on (previewError is what the studio shows;
 * previewFindings is not rendered). So the Firestore writer has to be able to
 * RECOGNISE this one, and matching on a sentence spelled out in two files is
 * how that quietly stops working.
 *
 * It is a readable clause rather than a sentinel so the sentence it appears in
 * is still a sentence — the model reads these too.
 */
export const COST_REFUSAL = "costs more than this design may spend";

/**
 * The attribute that says a generated clip has sound, when it is missing.
 *
 * ── Why the worker writes this and not only the model ────────────────────
 * check refuses a timed <video> that declares neither muted nor
 * data-has-audio: it cannot know whether the file has sound, and guessing
 * would either drop a voice or mix in silence. We DO know — we just paid
 * HeyGen to make a person say a line, and the file it returned has that line
 * in it.
 *
 * Leaving it to the model is not enough. The authoring contract now shows the
 * attribute, but the first real avatar on dev was refused with
 * `<video id="founder-talk"> has data-start but declares neither muted nor
 * data-has-audio` AFTER the generation had been paid for. The film was
 * refused over a fact the worker was holding, and the $0.34 was spent either
 * way. Written here, that refusal cannot come back however the element was
 * authored.
 *
 * Only for GENERATED video, and only when the element says nothing: a film
 * that deliberately mutes its avatar keeps its `muted`, and a resolved stock
 * clip is left alone because nobody here knows whether it has a soundtrack.
 */
export function soundDeclarations(html: string, resolvedNow: Set<string> = new Set()): Edit[] {
    const out: Edit[] = [];
    const els = findElements(
        html,
        (e) => typeof e.attrs[ARGS_ATTR] === "string" || typeof e.attrs["data-media"] === "string"
    );
    for (const el of els) {
        const found = commandForElement(el.attrs);
        if (found === null || "error" in found) continue;
        // Only a clip that HAS a file, or is about to: an unresolved
        // declaration has no sound yet and may still be removed, and an
        // element with no file is one check will refuse for other reasons.
        const has = el.attrs["data-media-resolved"] || el.attrs["src"] || resolvedNow.has(declarationKey(found.command));
        if (!has) continue;
        const edit = soundDeclaration(el, found.command);
        if (edit) out.push(edit);
    }
    return out;
}

export function soundDeclaration(el: FoundElement, command: MediaCommand): Edit | null {
    if (el.tagName !== "video") return null;
    if (el.attrs["data-has-audio"] !== undefined) return null;
    if (el.attrs["muted"] !== undefined) return null;
    if (!hasSound(command)) return null;
    return setAttribute(el, "data-has-audio", "true");
}

/**
 * Whether we KNOW the file this command produces has sound in it.
 *
 * Only where it is certain, which is narrower than "it is a video":
 *
 *   · `avatar` and `lipsync` are someone speaking. The file has that speech
 *     in it because we just paid for it to be made.
 *   · `--type video` is a shot from a prompt and is normally SILENT, unless
 *     the command passed `--audio`, which is the speech the person in it
 *     says. So the flag decides, not the type.
 *
 * Everything else is left alone, including anything `resolve` found: nobody
 * here knows whether a stock clip has a soundtrack, and declaring that it
 * does would mix silence into the film or drop a voice. `check` then asks the
 * author, which is the honest outcome.
 */
function hasSound(command: MediaCommand): boolean {
    if (command.subverb !== "generate") return false;
    const type = (flagValue(command.args, "--type") || "").trim().toLowerCase();
    if (SPEAKING_TYPES.has(type)) return true;
    return type === "video" && hasFlag(command.args, "--audio");
}

/**
 * A HeyGen voice id, if that is what the entity is.
 *
 * Their ids are 32 lowercase hex characters. Anything else — a name, a tone,
 * an empty string — is not an id and is dropped, so the default voice speaks
 * rather than the request failing.
 */
export function voiceIdFromEntity(entity?: string): string | undefined {
    const e = (entity || "").trim().toLowerCase();
    return /^[0-9a-f]{32}$/.test(e) ? e : undefined;
}

/**
 * Why this run may not speak, or "" when it may.
 *
 * ── The cost rule, written once ───────────────────────────────────────────
 * The project's credit ceiling is enforced inside `media-use` by Hyperframes
 * itself. Bypassing it for voice means bypassing that enforcement too, so
 * the same rule is applied here instead — and applied to the only thing that
 * matters: whether the model we are about to call costs anything.
 *
 * While the model is free, an org with an exhausted wallet still gets its
 * voiceover, because refusing it would be punishing a user over a request
 * that bills nobody. The moment TTS_MODEL_IS_FREE goes false, a zero ceiling
 * refuses — which is what the entitlements rule asks for: pre-empt, don't
 * punish.
 */
function voiceRefusal(opts: { heygenApiKey?: string; creditCeiling?: number }): string {
    if (!opts.heygenApiKey) return "no HeyGen credential is available to this render";
    if (!TTS_MODEL_IS_FREE && (opts.creditCeiling ?? 0) <= 0) {
        return "this org has no media credit left, and the voice model is a charged one";
    }
    return "";
}

/**
 * An element's data-start in seconds, or undefined when it has none.
 *
 * Undefined rather than zero, so a caller can tell "starts at the beginning"
 * from "does not say", and fall back to something that does.
 */
export function startSeconds(el?: { attrs: Record<string, string | undefined> }): number | undefined {
    const raw = el?.attrs["data-start"];
    if (raw === undefined) return undefined;
    const n = Number(raw);
    return Number.isFinite(n) ? n : undefined;
}

/** An element's data-duration in seconds, or undefined when it has none. */
export function durationSeconds(el?: { attrs: Record<string, string | undefined> }): number | undefined {
    const raw = el?.attrs["data-duration"];
    if (raw === undefined) return undefined;
    const n = Number(raw);
    return Number.isFinite(n) ? n : undefined;
}

/**
 * Every caption track in the document.
 *
 * Two ways to be one: it says so, or it carries the class the authoring
 * contract gives them. The second matters because a track written before
 * this code existed LOST its declaration — the first version of captions
 * removed data-captions once the words were in — and a track that cannot
 * be recognised can never be rebuilt.
 */
function captionTracks(html: string) {
    return findElements(
        html,
        (e) =>
            typeof e.attrs["data-captions"] === "string" ||
            (e.attrs["class"] || "").split(/\s+/).includes("caption-track")
    );
}

/**
 * The voiceover a track with no declaration follows: the one that starts
 * at the same moment.
 *
 * ── Why this inference is safe, where most would not be ──────────────────
 * A caption track is written to sit on its voiceover — same data-start,
 * same data-duration — because that is the only way the words can line up
 * with the speech. So an exact match on the start time is not a guess
 * about intent; it is reading the timing the author already wrote.
 *
 * And it only answers when exactly ONE voiceover starts there. Two, and
 * there is a real question about which, so it declines rather than
 * picking — a caption track rebuilt from the wrong voice would be worse
 * than a stale one, because a stale one at least matches something that
 * was once true.
 */
function followsByTime(html: string, track: { attrs: Record<string, string | undefined> }): string {
    const at = (track.attrs["data-start"] || "").trim();
    if (at === "") return "";
    const sameStart = findElements(
        html,
        (e) =>
            e.tagName === "audio" &&
            (e.attrs["data-media"] || "").trim().toLowerCase() === "voice" &&
            (e.attrs["data-start"] || "").trim() === at &&
            (e.attrs["id"] || "") !== ""
    );
    return sameStart.length === 1 ? sameStart[0].attrs["id"] || "" : "";
}

/**
 * The audio a voiceover element currently points at, or "".
 *
 * Only a RESOLVED one answers: a declaration still waiting to be spoken
 * has an empty src, and building captions from nothing would write an
 * empty track over the words already on screen.
 */
function currentVoiceSrc(html: string, elementID: string): string {
    const found = findElements(html, (e) => (e.attrs["id"] || "") === elementID);
    for (const el of found) {
        const src = (el.attrs["src"] || "").trim();
        if (src !== "") return src;
    }
    return "";
}

/**
 * Build or rebuild every caption track in the document.
 *
 * Extracted so it can run on BOTH paths: the one where media was just
 * resolved, and the one where nothing needed resolving at all. That
 * second path is where a stale track lives — a film whose voiceover was
 * rewritten and re-spoken by an earlier run has no declarations left, so
 * for a long time it never reached this code and its captions stayed on
 * the old words for ever.
 */
async function rebuildCaptions(
    projectDir: string,
    original: string,
    env: NodeJS.ProcessEnv,
    voiceFor: Map<string, string>,
    failedVoiceIDs: Set<string>,
    result: MediaResolution
): Promise<Edit[]> {
    const out: Edit[] = [];
    // ── Captions ─────────────────────────────────────────────────────────
    // A container carrying data-captions="<audio id>" asks for a word-synced
    // track against that voiceover. Done here, in the same pass, because the
    // audio only exists now — and written as timed spans the runtime already
    // knows how to show, so there is no new dependency and no custom script.
    for (const el of captionTracks(original)) {
        const forId = (el.attrs["data-captions"] || "").trim() || followsByTime(original, el);
        if (forId === "") continue;
        // ── Which audio this track should be built from ──────────────────
        // The voiceover resolved in THIS run if there was one, and
        // otherwise whatever the element already points at. The second
        // half matters: a track can be stale while its audio is
        // perfectly resolved and untouched — that is exactly the state a
        // film is left in when the words were rewritten by one run and
        // the captions were never rebuilt by it. Asking only about this
        // run's resolutions meant such a track could never catch up.
        const voicePath = voiceFor.get(forId) ?? currentVoiceSrc(original, forId);
        if (!voicePath) {
            // Nothing to do: either that voiceover did not resolve this
            // run, or it was already resolved and has not changed. The
            // attribute STAYS either way — it is the only record of which
            // audio this track follows, and a track that has forgotten
            // cannot be rebuilt when the line is rewritten.
            if (failedVoiceIDs.has(forId)) {
                result.problems.push(`captions for "${forId}": that voiceover did not resolve`);
            }
            continue;
        }
        // ── Already built for THIS audio ─────────────────────────────────
        // A caption track is rebuilt when the words change and not
        // otherwise. What marks it done is the audio it was built from:
        // rewriting a voiceover gives it a new file, so this disagrees
        // and the words are transcribed again.
        //
        // Found on dev: the first version of this removed data-captions
        // once the words were in, so a rewritten line came back spoken
        // correctly with the OLD caption still on screen — the film
        // saying one thing and showing another.
        if ((el.attrs["data-captions-for"] || "").trim() === voicePath) continue;
        const started = Date.now();
        const run = await runHyperframes(
            projectDir,
            [
                "transcribe",
                voicePath,
                "--dir",
                projectDir,
                "--json",
                // Skip rather than fail when whisper is unavailable: a film
                // without captions is still a film.
                "--optional",
                // ── Three flags that are all about not surprising anyone ──
                // whisper, not auto: auto prefers Parakeet when installed,
                // and which engine ran decides how the words are shaped.
                "--engine",
                "whisper",
                // base.en, not the CLI's small.en default — that is the model
                // baked into the image, and asking for another would make a
                // render download 490 MB mid-job.
                "--model",
                "base.en",
                // And never build a runtime in here. Given no whisper-cli the
                // CLI clones and COMPILES whisper.cpp into its cache, which
                // inside a render reads as a hang. With this, a missing
                // runtime is a skipped caption track and a line in the log.
                "--no-runtime-install",
            ],
            { env, timeoutMs: RESOLVE_TIMEOUT_MS }
        );
        // ── Where the words actually are ──────────────────────────────────
        // Three surprises, all found by running the real CLI in the image:
        //
        //  1. stdout carries ONLY the summary — {"ok":true,…,"wordCount":6}.
        //     The {"type":"words",…} line goes to STDERR, with the progress
        //     lines. Reading stdout alone finds a transcript of nothing.
        //  2. The summary names a transcriptPath, and the file it names is
        //     the better source: its timings are tightened per word, where
        //     the streamed line's last word ends at 2.84s on a 2.69s clip —
        //     captions that outlast their own audio.
        //  3. So the file is preferred and the streams are the fallback,
        //     rather than the other way round.
        const words = run.code === 0 ? await transcribedWords(projectDir, run.stdout, run.stderr) : [];
        if (words.length === 0) {
            const why = firstLine(run.stderr || run.stdout) || `no words (exit ${run.code})`;
            console.log(`[media] captions for ${forId} produced nothing after ${Date.now() - started}ms: ${why}`);
            result.problems.push(`captions for "${forId}": ${why}`);
            continue;
        }
        // ── Whose clock the transcript is on ─────────────────────────────
        // The transcript starts at zero because the WAV does. What it has to
        // be shifted onto is the moment the AUDIO starts in the film, which
        // is the audio element's data-start — not the caption container's.
        // Those are usually the same and need not be: a caption layer
        // spanning the whole reel (data-start="0" data-duration="12") around
        // a voiceover that begins at four seconds is a perfectly natural way
        // to author it, and reading the container there would run every word
        // four seconds ahead of the voice.
        // Looked up fresh rather than carried in: this runs on a path
        // where nothing was resolved and there is no map of elements from
        // a loop that did not happen.
        const voiceEl = findElements(original, (e) => (e.attrs["id"] || "") === forId)[0];
        const offset = startSeconds(voiceEl) ?? startSeconds(el) ?? 0;
        // The container's own children are replaced: whatever placeholder
        // the model put there was a stand-in for exactly this.
        out.push({ start: el.tagEnd, end: el.end - closingTagLength(el), text: captionSpans(words, offset) });
        out.push(setAttribute(el, "data-captions-for", voicePath));
        // Re-declared where it had lost the link, so the next run does not
        // have to work it out again.
        if ((el.attrs["data-captions"] || "").trim() === "") {
            out.push(setAttribute(el, "data-captions", forId));
        }
        console.log(`[media] captions for ${forId}: ${words.length} words in ${Date.now() - started}ms`);
    }

    return out;
}

function firstLine(s: string): string {
    return (s || "").split("\n").map((l) => l.trim()).filter(Boolean)[0] ?? "";
}

/**
 * What a failed CLI run actually said.
 *
 * ── Why firstLine alone was not enough ──────────────────────────────────
 * `media-use generate` reports a refusal as pretty-printed JSON, whose
 * first line is `{`. So an avatar refused by our own credit ceiling was
 * logged, and written onto the design, as:
 *
 *     [media] avatar FAILED after 587ms: {
 *
 * — which cost an afternoon. The reason was in the object all along.
 */
export function cliFailure(stderr: string, stdout: string): string {
    const raw = (stderr || "").trim() || (stdout || "").trim();
    if (raw === "") return "";
    if (raw.startsWith("{") || raw.startsWith("[")) {
        try {
            const body = JSON.parse(raw);
            const node = body?.error ?? body;
            const said =
                (typeof node === "string" && node) ||
                node?.message ||
                node?.reason ||
                node?.detail ||
                body?.message;
            if (typeof said === "string" && said.trim() !== "") {
                const code = body?.code ?? node?.code;
                return code ? `${said} (${code})` : said;
            }
            // Parsed, but it names nothing we recognise: one line of the
            // whole object beats one brace.
            return trim(JSON.stringify(body), 300);
        } catch {
            // Not valid JSON after all. Collapse it rather than drop it.
            return trim(raw.replace(/\s+/g, " "), 300);
        }
    }
    return firstLine(raw);
}

function trim(s: string, max = 60): string {
    return s.length > max ? s.slice(0, max - 3) + "…" : s;
}

/**
 * The transcript file the CLI says it wrote, if it said.
 *
 * Only the summary line carries it, and the summary is the one line that
 * reliably arrives on stdout.
 */
export function transcriptPathFromJSON(stdout: string): string | null {
    for (const line of stdout.split("\n")) {
        const trimmed = line.trim();
        if (trimmed === "") continue;
        try {
            const obj = JSON.parse(trimmed) as Record<string, unknown>;
            const p = obj?.transcriptPath;
            if (typeof p === "string" && p.trim() !== "") return p.trim();
        } catch {
            continue;
        }
    }
    return null;
}

/** The transcript, from the file it was written to or from the streams. */
async function transcribedWords(projectDir: string, stdout: string, stderr: string): Promise<TranscriptWord[]> {
    const path = transcriptPathFromJSON(stdout);
    if (path) {
        const abs = isAbsolute(path) ? path : join(projectDir, path);
        try {
            const words = wordsFromTranscribeJSON(await readFile(abs, "utf8"));
            if (words.length > 0) return words;
        } catch {
            // Fall through to the streams: a transcript we cannot read is a
            // reason to look elsewhere, not a reason to drop the captions.
        }
    }
    return wordsFromTranscribeJSON(`${stdout}\n${stderr}`);
}

/** One word of a transcript, as `hyperframes transcribe --json` reports it. */
export interface TranscriptWord {
    text: string;
    start: number;
    end: number;
}

/**
 * The words out of a transcribe envelope.
 *
 * Tolerant of where the array sits, for the same reason pathFromResolveJSON
 * is: the shape is not documented as stable, and a caption track is not
 * worth failing a film over.
 */
export function wordsFromTranscribeJSON(stdout: string): TranscriptWord[] {
    // ── Every line, not the last one ──────────────────────────────────────
    // `transcribe --json` streams NDJSON: progress lines, then one
    // {"type":"words","words":[…]} line, then a summary. The summary is last
    // and carries no words — only `wordCount` and a transcriptPath — so
    // reading the final line (which is right for `resolve --json`) finds
    // nothing. Caught by running the real CLI against a real voiceover in
    // the image; the unit test that followed uses that exact output.
    // The whole text first, then line by line. Both shapes are real: the
    // CLI STREAMS NDJSON, one object per line, while the transcript FILE it
    // writes is a single pretty-printed array — so a line-by-line reader
    // alone silently finds nothing in the file, which is the better source.
    for (const candidateText of [stdout, ...stdout.split("\n")]) {
        const trimmed = candidateText.trim();
        if (trimmed === "") continue;
        let parsed: unknown;
        try {
            parsed = JSON.parse(trimmed);
        } catch {
            continue;
        }
        const obj = parsed as Record<string, unknown>;
        const candidates = [parsed, obj?.words, obj?.transcript, (obj?.result as Record<string, unknown>)?.words];
        for (const c of candidates) {
            if (!Array.isArray(c)) continue;
            const words = c
                .map((w) => w as Record<string, unknown>)
                .filter(
                    (w) => typeof w?.text === "string" && typeof w?.start === "number" && typeof w?.end === "number"
                )
                .map((w) => ({ text: String(w.text), start: Number(w.start), end: Number(w.end) }));
            if (words.length > 0) return words;
        }
    }
    return [];
}

/**
 * The markup for a word-synced caption track.
 *
 * ── Why our own spans and not a registry caption component ────────────────
 * Hyperframes ships fifteen caption components, and they are good. They are
 * also styled their way, installed with `hyperframes add`, and configured
 * through an API we would have to pin a version against. Our films already
 * style text from the brand kit, and the runtime ALREADY times any element
 * carrying `.clip` with data-start and data-duration — that is how every
 * scene in these films works.
 *
 * So a caption is one span per word, timed by the same mechanism as
 * everything else in the document. No new dependency, no custom script, and
 * the words inherit the brand's font and colour like the rest of the film.
 *
 * `offsetS` shifts the transcript onto the film's clock: a voiceover that
 * starts four seconds in has a transcript that starts at zero.
 */
export function captionSpans(words: TranscriptWord[], offsetS = 0): string {
    return words
        .map((w) => {
            const start = Math.max(0, w.start + offsetS);
            // A word the transcriber gave no width to would be timed to
            // vanish on the frame it appears, which reads as a flicker.
            const duration = Math.max(0.08, w.end - w.start);
            return (
                `<span class="clip" data-start="${start.toFixed(2)}" ` +
                `data-duration="${duration.toFixed(2)}">${escapeText(w.text)}</span>`
            );
        })
        .join(" ");
}

function escapeText(s: string): string {
    return s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}


/**
 * How many characters the element's closing tag takes.
 *
 * `end` covers the whole element, so replacing its children means stopping
 * short of `</tag>`. A void element has no closing tag and no children to
 * replace, which is why this returns zero for one.
 */
function closingTagLength(el: { tagName: string; start: number; end: number; tagEnd: number }): number {
    const close = `</${el.tagName}>`.length;
    // A self-closed or void element: the start tag IS the element.
    return el.end - el.tagEnd >= close ? close : 0;
}
