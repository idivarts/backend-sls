import assert from "node:assert/strict";
import { test } from "node:test";

import { parseProjectId, toProjectId } from "./project-id.js";

test("a project id round-trips", () => {
    const ref = { brandId: "i1ka6wFxRBNCowqo1r4N", designId: "YhRhWvbF74nfEUB8zB5z" };
    const parsed = parseProjectId(toProjectId(ref));
    assert.deepEqual(parsed, ref);
});

test("a malformed project id is null, not a throw", () => {
    // These arrive from a URL. Every one of them must be a 404 upstream
    // rather than a crash in the adapter.
    for (const id of ["", "nobrand", "__onlydesign", "a__b__c", "a/b__c", "..__c", "a__.."]) {
        assert.equal(parseProjectId(id), null, `expected ${JSON.stringify(id)} to be refused`);
    }
});
