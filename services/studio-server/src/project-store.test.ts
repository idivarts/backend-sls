import assert from "node:assert/strict";
import { test } from "node:test";

import { isInside } from "./project-store.js";

test("isInside accepts a path under the root", () => {
    assert.equal(isInside("/tmp/work", "/tmp/work/index.html"), true);
    assert.equal(isInside("/tmp/work", "/tmp/work/assets/logo.png"), true);
});

test("isInside refuses a path that climbs out", () => {
    // The last guard before this process writes bytes to a real filesystem.
    assert.equal(isInside("/tmp/work", "/tmp/work/../escaped.html"), false);
    assert.equal(isInside("/tmp/work", "/etc/passwd"), false);
    assert.equal(isInside("/tmp/work", "/tmp/work"), false);
});
