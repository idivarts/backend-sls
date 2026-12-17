import { AsyncLocalStorage } from "node:async_hooks";
import { createHash } from "node:crypto";

/**
 * Who is making the request the adapter is currently serving.
 *
 * `createStudioApi`'s adapter interface is REQUEST-LESS by design —
 * `resolveProject(id)`, `bundle(dir)`, `lintProject(dir)` take an id or a
 * path and nothing else. Upstream can do that because its adapter talks to a
 * local filesystem owned by the person running it; ours talks to a
 * multi-tenant API, so it needs to know whose request it is.
 *
 * Rather than widen upstream's interface (a fork, which Concern 9 forbids) or
 * hold a mutable "current caller" (wrong the moment two requests overlap),
 * the caller rides in an `AsyncLocalStorage`. Every async hop inside one
 * request sees its own store, so concurrent requests cannot read each
 * other's.
 */
export interface RequestCaller {
    /** The end user's Firebase ID token, forwarded verbatim to the Go API. */
    token: string;
    /** The brand whose designs this request may see, when the client named one. */
    brandId?: string;
}

const storage = new AsyncLocalStorage<RequestCaller>();

/** Run `fn` with `caller` visible to everything it awaits. */
export function withCaller<T>(caller: RequestCaller, fn: () => T): T {
    return storage.run(caller, fn);
}

/** The caller of the request being served, or undefined outside one. */
export function currentCaller(): RequestCaller | undefined {
    return storage.getStore();
}

/**
 * A stable, non-reversible handle for a caller, for keying per-caller state.
 *
 * Deliberately NOT the token: this value is used as a cache key and ends up
 * in a Map that outlives the request, and a bearer token should not sit in
 * one. A hash is enough to tell two callers apart, which is all the key
 * needs to do.
 */
export function callerFingerprint(caller: RequestCaller | undefined): string {
    if (!caller) return "env";
    return createHash("sha256").update(caller.token).digest("hex").slice(0, 16);
}
