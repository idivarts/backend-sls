import assert from "node:assert/strict";
import { beforeEach, describe, it } from "node:test";

import {
    DEFAULT_LANGUAGE,
    chooseVoice,
    forgetVoices,
    parseVoiceSpec,
    searchVoices,
    voiceForSpec,
    voicesFromList,
} from "./voices";

/** A voice shaped exactly as the live endpoint returned one. */
const RAGHAVAN = {
    created_at: 1792626944,
    gender: "male",
    language: "en",
    locale: "en-IN",
    mode: "instant",
    name: "Raghavan - Scholarly & Calm",
    preview_audio_url: "https://resource2.heygen.ai/voice_preview/SP4ChDQKyzpX4SD1oYwl.mp3",
    status: "ACTIVE",
    tags: ["Old", "Crisp", "Deep", "Warm"],
    voice_id: "910d15fbaf0c43edb2df86d64c4dfeff",
};

const LEWIS = {
    voice_id: "80b17a1be1594e578b92c0ddf4a37fc8",
    name: "Lewis - Imaginative & Expressive",
    gender: "male",
    language: "en",
    locale: "en-GB",
    tags: ["Natural"],
};

function listing(...voices: Array<Record<string, unknown>>): Response {
    return new Response(JSON.stringify({ data: voices, has_more: false }), {
        status: 200,
        headers: { "content-type": "application/json" },
    });
}

beforeEach(() => forgetVoices());

describe("parseVoiceSpec", () => {
    it("passes a HeyGen voice id through untouched", () => {
        const spec = parseVoiceSpec(RAGHAVAN.voice_id);
        assert.equal(spec.id, RAGHAVAN.voice_id);
        assert.equal(spec.gender, undefined);
        assert.equal(spec.query, undefined);
    });

    it("reads a register", () => {
        for (const word of ["male", "Male", "a male voice", "man", "masculine"]) {
            assert.equal(parseVoiceSpec(word).gender, "male", word);
            assert.equal(parseVoiceSpec(word).query, undefined, word);
        }
        for (const word of ["female", "woman", "a female voice"]) {
            assert.equal(parseVoiceSpec(word).gender, "female", word);
        }
    });

    it("keeps the describing words as a search query", () => {
        const spec = parseVoiceSpec("warm deep indian male");
        assert.equal(spec.gender, "male");
        assert.equal(spec.query, "warm deep indian");
    });

    it("searches on description alone when no register is named", () => {
        const spec = parseVoiceSpec("deep and gravelly");
        assert.equal(spec.gender, undefined);
        assert.equal(spec.query, "deep gravelly");
        assert.equal(spec.language, undefined);
    });

    // ── The behaviour this file must not change ──────────────────────────
    // Every design written before today says data-media-voice="English".
    // Treating that as a search term would re-cast finished films.
    it("leaves a bare language alone, so existing films sound the same", () => {
        for (const value of ["English", "Chinese", "hindi"]) {
            const spec = parseVoiceSpec(value);
            assert.equal(spec.language, value, value);
            assert.equal(spec.gender, undefined, value);
            assert.equal(spec.query, undefined, value);
        }
    });

    it("asks for nothing when the film says nothing", () => {
        for (const value of ["", "   ", undefined]) {
            const spec = parseVoiceSpec(value);
            assert.deepEqual(
                [spec.id, spec.gender, spec.query, spec.language],
                [undefined, undefined, undefined, undefined]
            );
        }
    });
});

describe("voicesFromList", () => {
    it("reads the envelope the live endpoint sends", () => {
        const [v] = voicesFromList({ data: [RAGHAVAN], has_more: false });
        assert.equal(v.voiceId, RAGHAVAN.voice_id);
        assert.equal(v.name, RAGHAVAN.name);
        assert.equal(v.locale, "en-IN");
        assert.deepEqual(v.tags, ["Old", "Crisp", "Deep", "Warm"]);
        assert.equal(v.previewURL, RAGHAVAN.preview_audio_url);
    });

    it("tolerates a bare array, and a voice with only an id", () => {
        assert.equal(voicesFromList([{ voice_id: "abc" }])[0].name, "abc");
    });

    it("is empty rather than throwing on anything else", () => {
        assert.deepEqual(voicesFromList(null), []);
        assert.deepEqual(voicesFromList({ data: [] }), []);
        assert.deepEqual(voicesFromList({ data: [{ name: "no id here" }] }), []);
    });
});

describe("searchVoices", () => {
    it("sends only the filters it was given, always on the public catalogue", async () => {
        const urls: string[] = [];
        const fetchImpl = (async (url: string | URL | Request) => {
            urls.push(String(url));
            return listing(RAGHAVAN);
        }) as unknown as typeof fetch;

        await searchVoices({ query: "warm deep indian", gender: "male", limit: 3 }, "k", fetchImpl);
        assert.match(urls[0], /type=public/);
        assert.match(urls[0], /gender=male/);
        assert.match(urls[0], /query=warm\+deep\+indian/);
        assert.match(urls[0], /limit=3/);
        // Not sent: a language NAME is a 400 on this endpoint, so an absent
        // filter must stay absent rather than going out empty.
        assert.ok(!urls[0].includes("language="), urls[0]);
        assert.ok(!urls[0].includes("tags="), urls[0]);
    });

    it("is empty on a rejected key, without throwing", async () => {
        const fetchImpl = (async () =>
            new Response(JSON.stringify({ error: { code: "unauthorized" } }), { status: 401 })) as unknown as typeof fetch;
        assert.deepEqual(await searchVoices({ gender: "male" }, "bad", fetchImpl), []);
    });

    it("is empty when the request never arrives", async () => {
        const fetchImpl = (async () => {
            throw new TypeError("fetch failed");
        }) as unknown as typeof fetch;
        assert.deepEqual(await searchVoices({ gender: "female" }, "k", fetchImpl), []);
    });
});

describe("voiceForSpec", () => {
    // Measured: a query matching nothing is a 200 with an empty list, so the
    // register has to be asked for on its own afterwards.
    it("drops the describing words rather than the register", async () => {
        const urls: string[] = [];
        const fetchImpl = (async (url: string | URL | Request) => {
            urls.push(String(url));
            return urls.length === 1 ? listing() : listing(LEWIS);
        }) as unknown as typeof fetch;

        const voice = await voiceForSpec(parseVoiceSpec("klingon nonsense male"), "k", fetchImpl);
        assert.equal(voice?.voiceId, LEWIS.voice_id);
        assert.equal(urls.length, 2);
        assert.match(urls[0], /query=klingon/);
        assert.ok(!urls[1].includes("query="), urls[1]);
        assert.match(urls[1], /gender=male/);
    });

    it("asks once for the same spec", async () => {
        let calls = 0;
        const fetchImpl = (async () => {
            calls++;
            return listing(LEWIS);
        }) as unknown as typeof fetch;
        await voiceForSpec(parseVoiceSpec("male"), "k", fetchImpl);
        await voiceForSpec(parseVoiceSpec("a male voice"), "k", fetchImpl);
        assert.equal(calls, 1);
    });

    it("gives up without a second search when nothing was described", async () => {
        let calls = 0;
        const fetchImpl = (async () => {
            calls++;
            return listing();
        }) as unknown as typeof fetch;
        assert.equal(await voiceForSpec(parseVoiceSpec("female"), "k", fetchImpl), null);
        assert.equal(calls, 1);
    });
});

describe("chooseVoice", () => {
    it("turns words into a real voice id, and says which voice", async () => {
        const fetchImpl = (async () => listing(RAGHAVAN)) as unknown as typeof fetch;
        const choice = await chooseVoice("warm deep indian male", { apiKey: "k", fetchImpl });
        assert.equal(choice.value, RAGHAVAN.voice_id);
        assert.equal(choice.isId, true);
        assert.match(choice.note, /Raghavan/);
        assert.match(choice.note, /en-IN/);
    });

    it("hands an id straight through, with no lookup", async () => {
        let called = false;
        const fetchImpl = (async () => {
            called = true;
            return listing(LEWIS);
        }) as unknown as typeof fetch;
        const choice = await chooseVoice(LEWIS.voice_id, { apiKey: "k", fetchImpl });
        assert.equal(choice.value, LEWIS.voice_id);
        assert.equal(choice.isId, true);
        assert.equal(called, false);
    });

    // The point of the whole file: this is what the man in the photograph
    // was getting, and it must keep working for a film that asked for it.
    it("leaves a language as a language", async () => {
        let called = false;
        const fetchImpl = (async () => {
            called = true;
            return listing(LEWIS);
        }) as unknown as typeof fetch;
        const choice = await chooseVoice("English", { apiKey: "k", fetchImpl });
        assert.equal(choice.value, "English");
        assert.equal(choice.isId, false);
        assert.equal(called, false);
    });

    it("defaults to English when the film says nothing", async () => {
        const choice = await chooseVoice(undefined, { apiKey: "k" });
        assert.equal(choice.value, DEFAULT_LANGUAGE);
        assert.equal(choice.isId, false);
    });

    it("degrades to a language when the catalogue has nothing, rather than refusing", async () => {
        const fetchImpl = (async () => listing()) as unknown as typeof fetch;
        const choice = await chooseVoice("male", { apiKey: "k", fetchImpl });
        assert.equal(choice.value, DEFAULT_LANGUAGE);
        assert.equal(choice.isId, false);
        assert.match(choice.note, /nothing for "male"/);
    });

    it("degrades when there is no key at all", async () => {
        const choice = await chooseVoice("female", {});
        assert.equal(choice.value, DEFAULT_LANGUAGE);
        assert.match(choice.note, /no HeyGen key/);
    });
});
