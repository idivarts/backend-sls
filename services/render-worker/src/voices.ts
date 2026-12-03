/**
 * Which voice a talking photograph speaks in.
 *
 * ── The bug this exists for ─────────────────────────────────────────────
 * The talking-photo feature worked end to end on 3 December 2026 and the
 * man in the photograph came out speaking as a woman. Nothing failed: the
 * film said `data-media-voice="English"`, and `media-use` reads a language
 * as "HeyGen's FIRST public voice in it", which is
 * `31001ed1e3e54c79a88458cb03ca123a` — "Leanne – Expressive & Earthy",
 * female. Every avatar in every film, whoever was in the picture, was
 * Leanne.
 *
 * A language is not a voice.
 *
 * ── Searched, never listed here ─────────────────────────────────────────
 * HeyGen's catalogue is thousands of voices and they come and go, so this
 * file holds NO voices. It asks the one documented endpoint —
 * `GET /v3/models/audio/voices` — which takes a free-text `query` over
 * names and descriptions and returns them by relevance, plus filters for
 * `gender`, `age`, `tags`, `language` and `locale`. Measured live on the
 * dev key:
 *
 *	?type=public&gender=male&query=warm deep indian
 *	  → 910d15fbaf0c43edb2df86d64c4dfeff
 *	    "Raghavan – Scholarly & Calm" (male, en-IN, Old/Crisp/Deep/Warm)
 *
 * So a film can ask for a voice in words and get one that fits. The same
 * search is exposed to the chat as the `search_voices` tool (Go side), so a
 * person can say "something deeper, older" and have the model pick the id.
 *
 * Two things this endpoint will not forgive, both measured:
 *   · `language` takes a CODE. `language=English` is a 400,
 *     "Unsupported language code" — which is why a language word is passed
 *     through to `media-use` untouched rather than sent here.
 *   · a query that matches nothing is a 200 with an empty list, not an
 *     error, so an empty answer is the signal to widen the search.
 *
 * `/v2/voices` passed its sunset on 31 October 2026. Nothing here touches it.
 */

/** The documented catalogue. See the note above about /v2. */
const VOICES_ENDPOINT = "https://api.heygen.com/v3/models/audio/voices";

/** How long a lookup may take. It sits in front of a paid call, not a render. */
const LOOKUP_TIMEOUT_MS = 15_000;

/** A voice id as `media-use` recognises one: 32 hex characters. */
const VOICE_ID = /^[0-9a-f]{32}$/i;

/** What `media-use` is given when a film names no voice at all. */
export const DEFAULT_LANGUAGE = "English";

export type Gender = "male" | "female";

/** The words a person (or a model) writes to mean a register. */
const GENDERS: Array<[Gender, string[]]> = [
    ["male", ["male", "man", "masculine", "boy", "guy", "he", "him", "his", "gentleman"]],
    ["female", ["female", "woman", "feminine", "girl", "lady", "she", "her", "gentlewoman"]],
];

/**
 * Words that carry no meaning in a voice spec, so "a male voice" and "male"
 * ask for the same thing. Kept short on purpose: anything not in here is
 * handed to HeyGen's own relevance search, which is better at this than a
 * list of synonyms would be.
 */
const FILLER = new Set([
    "a", "an", "the", "voice", "voiced", "sounding", "sounds", "speaker",
    "in", "with", "and", "person", "please",
]);

/** What a `data-media-voice` value is asking for. */
export interface VoiceSpec {
    /** An explicit HeyGen voice id — nothing to look up. */
    id?: string;
    /** The register asked for, when one was named. */
    gender?: Gender;
    /** The describing words, for the catalogue's free-text search. */
    query?: string;
    /** A bare language word, to be passed through as it always was. */
    language?: string;
    /** The value as written, for logs. */
    raw: string;
}

/** One voice out of the catalogue. */
export interface Voice {
    voiceId: string;
    name: string;
    gender?: string;
    language?: string;
    locale?: string;
    tags?: string[];
    previewURL?: string;
}

/**
 * Read a `data-media-voice` value.
 *
 * Pure, and the part worth testing: everything else here is one HTTP call.
 * Four outcomes, in order of how specific they are —
 *
 *   "80b17a1b…"            → an id, used as it stands
 *   "male" / "warm male"   → a register, and words to search with
 *   "deep and gravelly"    → words to search with
 *   "English" / ""         → ONE word and no register: a language, left
 *                            exactly as `media-use` had it
 *
 * The last is deliberate. Every design written before today says
 * data-media-voice="English", and reading that as a search term would
 * re-cast films that are already finished.
 */
export function parseVoiceSpec(value?: string): VoiceSpec {
    const raw = (value || "").trim();
    if (raw === "") return { raw };
    if (VOICE_ID.test(raw)) return { id: raw, raw };

    const words = raw.toLowerCase().split(/[^a-z]+/i).filter(Boolean);
    let gender: Gender | undefined;
    const rest: string[] = [];
    for (const w of words) {
        const hit = GENDERS.find(([, forms]) => forms.includes(w));
        if (hit && !gender) {
            gender = hit[0];
            continue;
        }
        if (!FILLER.has(w)) rest.push(w);
    }

    // One bare word that is not a register is a language — "English",
    // "Chinese" — and goes through untouched.
    if (!gender && words.length === 1) return { language: raw, raw };

    return { gender, query: rest.join(" ") || undefined, raw };
}

/** The filters `GET /v3/models/audio/voices` accepts, as we use them. */
export interface VoiceSearch {
    /** Free text over names and descriptions, ordered by relevance. */
    query?: string;
    gender?: Gender;
    /** `young`, `middle_aged`, `old` — comma-separated. */
    age?: string;
    /** e.g. "Calm,Deep" — comma-separated, matched case-insensitively. */
    tags?: string;
    /** A language CODE, e.g. "en". A name is a 400. */
    language?: string;
    /** A BCP-47 locale, e.g. "en-IN". Needs language. */
    locale?: string;
    limit?: number;
}

/**
 * Search the public catalogue.
 *
 * An empty array covers every failure — a rejected key, a blip, a query
 * that matches nothing — because a voice lookup must not be able to cost a
 * film its avatar. The reason is logged; the caller degrades.
 */
export async function searchVoices(
    search: VoiceSearch,
    apiKey: string,
    fetchImpl?: typeof fetch
): Promise<Voice[]> {
    const query: Record<string, string> = { type: "public", limit: String(search.limit ?? 5) };
    for (const [k, v] of Object.entries({
        query: search.query,
        gender: search.gender,
        age: search.age,
        tags: search.tags,
        language: search.language,
        locale: search.locale,
    })) {
        if (typeof v === "string" && v.trim() !== "") query[k] = v.trim();
    }

    const url = `${VOICES_ENDPOINT}?${new URLSearchParams(query).toString()}`;
    try {
        const res = await (fetchImpl ?? fetch)(url, {
            headers: { "x-api-key": apiKey, accept: "application/json" },
            signal: AbortSignal.timeout(LOOKUP_TIMEOUT_MS),
        });
        if (!res.ok) {
            console.log(`[voices] HeyGen answered ${res.status} searching ${JSON.stringify(query)}`);
            return [];
        }
        return voicesFromList(await res.json());
    } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        console.log(`[voices] could not search ${JSON.stringify(query)}: ${msg}`);
        return [];
    }
}

/**
 * The voices out of a listing.
 *
 * Tolerant of the envelope for the same reason `audioURLFromTTS` is: HeyGen
 * has moved this shape once already, and a changed wrapper should cost a
 * register, not a render.
 */
export function voicesFromList(body: unknown): Voice[] {
    const obj = body as Record<string, unknown>;
    const list = Array.isArray(obj) ? obj : Array.isArray(obj?.data) ? (obj.data as unknown[]) : null;
    if (!list) return [];
    const out: Voice[] = [];
    for (const entry of list) {
        const v = entry as Record<string, unknown>;
        const id = typeof v?.voice_id === "string" ? v.voice_id.trim() : "";
        if (!id) continue;
        out.push({
            voiceId: id,
            name: typeof v?.name === "string" ? v.name : id,
            gender: typeof v?.gender === "string" ? v.gender : undefined,
            language: typeof v?.language === "string" ? v.language : undefined,
            locale: typeof v?.locale === "string" ? v.locale : undefined,
            tags: Array.isArray(v?.tags) ? (v.tags as unknown[]).filter((t): t is string => typeof t === "string") : undefined,
            previewURL: typeof v?.preview_audio_url === "string" ? v.preview_audio_url : undefined,
        });
    }
    return out;
}

/** Cache of what a spec resolved to, for one process. */
const picked = new Map<string, Voice | null>();

/** Clears the cache. Tests only — a render process asks each spec once. */
export function forgetVoices(): void {
    picked.clear();
}

/**
 * The best voice for a parsed spec, or null.
 *
 * Asks for the describing words first and the register alone second, because
 * a query that matches nothing comes back empty rather than as an error —
 * "warm deep Klingon male" should still be a man.
 */
export async function voiceForSpec(
    spec: VoiceSpec,
    apiKey: string,
    fetchImpl?: typeof fetch
): Promise<Voice | null> {
    const key = `${spec.gender ?? ""}\u0000${(spec.query ?? "").toLowerCase()}`;
    const cached = picked.get(key);
    if (cached !== undefined) return cached;

    const tries: VoiceSearch[] = [{ gender: spec.gender, query: spec.query, limit: 1 }];
    if (spec.query && spec.gender) tries.push({ gender: spec.gender, limit: 1 });

    for (const search of tries) {
        const [voice] = await searchVoices(search, apiKey, fetchImpl);
        if (voice) {
            picked.set(key, voice);
            return voice;
        }
    }
    picked.set(key, null);
    return null;
}

/** What to pass on, and the one line that says why. */
export interface VoiceChoice {
    /** The value for `--voice`, or for TTS when it is an id. */
    value: string;
    /** True when `value` is a HeyGen voice id rather than a language. */
    isId: boolean;
    /** For the log: what was asked for and what answered. */
    note: string;
}

/**
 * Turn a `data-media-voice` value into something to speak with.
 *
 * Never throws and never refuses: the worst case returns a language, which
 * is what the CLI was given before this existed.
 */
export async function chooseVoice(
    value: string | undefined,
    opts: { apiKey?: string; fetchImpl?: typeof fetch }
): Promise<VoiceChoice> {
    const spec = parseVoiceSpec(value);
    if (spec.id) return { value: spec.id, isId: true, note: `voice id ${spec.id} as written` };

    if (spec.language) {
        return {
            value: spec.language,
            isId: false,
            note: `"${spec.language}" is a language, so HeyGen picks its first voice in it (any gender)`,
        };
    }
    if (!spec.gender && !spec.query) {
        return {
            value: DEFAULT_LANGUAGE,
            isId: false,
            note: `no voice asked for; HeyGen's first ${DEFAULT_LANGUAGE} voice reads it (any gender)`,
        };
    }
    const asked = [spec.gender, spec.query].filter(Boolean).join(" ");
    if (!opts.apiKey) {
        return {
            value: DEFAULT_LANGUAGE,
            isId: false,
            note: `asked for "${asked}" but there is no HeyGen key here; falling back to ${DEFAULT_LANGUAGE}`,
        };
    }

    const voice = await voiceForSpec(spec, opts.apiKey, opts.fetchImpl);
    if (!voice) {
        return {
            value: DEFAULT_LANGUAGE,
            isId: false,
            note: `HeyGen's catalogue had nothing for "${asked}"; falling back to ${DEFAULT_LANGUAGE}`,
        };
    }
    return {
        value: voice.voiceId,
        isId: true,
        note: `"${asked}" → ${voice.name} (${voice.gender ?? "?"}, ${voice.locale ?? voice.language ?? "?"}${
            voice.tags?.length ? ", " + voice.tags.join("/") : ""
        }) ${voice.voiceId}`,
    };
}
