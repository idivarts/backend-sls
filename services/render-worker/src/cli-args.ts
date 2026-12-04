/**
 * Reading and screening a command line that a MODEL wrote.
 *
 * ── Why this is its own module ────────────────────────────────────────────
 * Two places now take arguments from the authoring model and hand them to the
 * Hyperframes CLI: the verb service (`verbs.ts`, Phase 21a) and the media
 * preparation (`media.ts`, Phase 21b). They screen for the same things, and a
 * security boundary implemented twice is a security boundary that drifts —
 * one side gains a refusal, the other does not, and nobody notices until the
 * weaker side is the one being called.
 *
 * It also must not live in `verbs.ts`: that module constructs an S3 client at
 * import time, and the render path has no business loading one to splice a
 * photograph into a film.
 *
 * Everything here is pure, with no I/O, so the refusals can be tested without
 * S3, without Chromium and without a project. That is the only way a boundary
 * like this stays one.
 */
import { isAbsolute } from "node:path";

/**
 * Flags that would point the CLI at another account, or another key.
 *
 * Not a cost control — a redirection control. A prompt that can choose the
 * provider can choose one we do not pay for and do not trust with a brand's
 * material, and a prompt that can choose the key can spend outside the wallet
 * with no 402 in front of it.
 */
export const BANNED_FLAGS = ["--api-key", "--provider"];

/**
 * Why this argument may not be passed, or null when it may.
 *
 * ⚠️ Shared by the verb service and the media preparation. A refusal added
 * here is added to both; a refusal added to only one of them is the drift this
 * module exists to prevent.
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
 * Split a command line into arguments, respecting quotes.
 *
 * ── Why a splitter exists at all ──────────────────────────────────────────
 * The model may write its command as one string rather than a JSON array, and
 * the arguments that matter most are prose:
 *
 *     resolve --type bgm --intent 'warm acoustic, builds at 4s'
 *
 * A naive split on whitespace turns that intent into four arguments and the
 * CLI receives `--intent 'warm` — which does not fail loudly, it fetches the
 * wrong music. Every prompt worth writing has a space in it, so the splitter
 * is not an edge case; it is the common path for the string form.
 *
 * We spawn WITHOUT a shell, so there is no injection surface here and no
 * escaping to honour beyond quotes: the risk being managed is a prompt
 * silently losing half of itself, not a prompt becoming a command.
 *
 * An unterminated quote returns what it has rather than throwing. The CLI will
 * say what is wrong with the result far better than a parser can, and that
 * message reaches both the model and the user.
 */
export function splitCommand(line: string): string[] {
    const out: string[] = [];
    let current = "";
    let quote: '"' | "'" | null = null;
    let started = false;

    for (const ch of line ?? "") {
        if (quote) {
            if (ch === quote) quote = null;
            else current += ch;
            continue;
        }
        if (ch === '"' || ch === "'") {
            quote = ch;
            // An empty quoted string is a real argument — `--intent ''` asks
            // for something different from omitting the flag — so the fact
            // that a token STARTED has to be remembered separately from
            // whether it has any characters in it yet.
            started = true;
            continue;
        }
        if (/\s/.test(ch)) {
            if (started || current !== "") out.push(current);
            current = "";
            started = false;
            continue;
        }
        current += ch;
    }
    if (started || current !== "") out.push(current);
    return out;
}

/**
 * The arguments a model wrote, from either form it may write them in.
 *
 * A JSON array is the recommended form and the unambiguous one — see
 * `splitCommand` for why a string is the risky one — but both are accepted,
 * because a model that writes the string form should get a working film rather
 * than a lecture.
 *
 * Returns a message instead of arguments when the attribute cannot be read as
 * either; that message is written onto the design where the model and the user
 * can both see it, which is the whole point of Phase 21b.
 */
export function parseArgList(raw: string): { args: string[] } | { error: string } {
    const text = (raw ?? "").trim();
    if (text === "") return { error: "the command is empty" };
    if (text.startsWith("[")) {
        let parsed: unknown;
        try {
            parsed = JSON.parse(text);
        } catch (err) {
            return { error: `the command is not readable as JSON: ${err instanceof Error ? err.message : String(err)}` };
        }
        if (!Array.isArray(parsed)) return { error: "the command's JSON is not an array of arguments" };
        const args: string[] = [];
        for (const item of parsed) {
            // Numbers are let through deliberately: `--seconds 5` is a number
            // in anybody's reading, and refusing it over its JSON type would
            // be a refusal about our parser rather than about the film.
            if (typeof item === "string") args.push(item);
            else if (typeof item === "number" && Number.isFinite(item)) args.push(String(item));
            else return { error: `the command contains an argument that is not text: ${JSON.stringify(item)}` };
        }
        if (args.length === 0) return { error: "the command's JSON array is empty" };
        return { args };
    }
    const args = splitCommand(text);
    if (args.length === 0) return { error: "the command is empty" };
    return { args };
}

/**
 * The value of a flag in an argument list, in either spelling.
 *
 * `--type image` and `--type=image` are the same request, and a reader that
 * understood only one of them would make the worker's own decisions — the
 * output path, the price class — depend on how the model happened to type it.
 */
export function flagValue(args: readonly string[], flag: string): string | undefined {
    for (let i = 0; i < args.length; i += 1) {
        const arg = args[i];
        if (arg === flag) {
            const next = args[i + 1];
            // A following flag means this one was passed with no value at all.
            if (next === undefined || next.startsWith("-")) return undefined;
            return next;
        }
        if (arg.startsWith(`${flag}=`)) return arg.slice(flag.length + 1);
    }
    return undefined;
}

/** Whether a flag is present at all, with or without a value. */
export function hasFlag(args: readonly string[], flag: string): boolean {
    return args.some((arg) => arg === flag || arg.startsWith(`${flag}=`));
}
