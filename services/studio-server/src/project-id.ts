/**
 * A project id, as Studio sees it.
 *
 * `StudioApiAdapter` deals in a single opaque project id, while a Trendly
 * design is identified by a brand AND a design. The id therefore carries
 * both, so a server configured for one brand today can serve several
 * without the id meaning something different.
 *
 * Kept in its own file, and tested, because an id that round-trips wrongly
 * is the kind of fault that shows up as "the editor opened someone else's
 * film" rather than as an error.
 */

export interface ProjectRef {
    brandId: string;
    designId: string;
}

const SEP = "__";

export function toProjectId(ref: ProjectRef): string {
    return `${ref.brandId}${SEP}${ref.designId}`;
}

/**
 * Returns null rather than throwing: the id arrives from a URL, so a
 * malformed one is a 404, not a crash.
 */
export function parseProjectId(id: string): ProjectRef | null {
    if (!id) return null;
    const at = id.indexOf(SEP);
    if (at <= 0) return null;
    const brandId = id.slice(0, at);
    const designId = id.slice(at + SEP.length);
    // Firestore ids contain no slash and no separator of ours; refusing
    // here keeps a crafted id from naming a path later on.
    if (!designId || designId.includes(SEP)) return null;
    if (brandId.includes("/") || designId.includes("/")) return null;
    if (brandId.includes("..") || designId.includes("..")) return null;
    return { brandId, designId };
}
