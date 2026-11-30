/** One changed path between two JSON values. */
export type DiffRow = {
  path: string;
  kind: "added" | "removed" | "changed";
  before?: unknown;
  after?: unknown;
};

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * jsonDiff lists the leaf paths that differ between before and after.
 * Objects are compared key by key; arrays and scalars as whole values, so a
 * reordered list reads as one change rather than many. A null/absent side
 * (a created or deleted resource) reports every key of the other side.
 */
export function jsonDiff(before: unknown, after: unknown, path = ""): DiffRow[] {
  if (same(before, after)) return [];
  const b = before ?? undefined;
  const a = after ?? undefined;
  if (isPlainObject(b) || isPlainObject(a)) {
    if ((b === undefined || isPlainObject(b)) && (a === undefined || isPlainObject(a))) {
      const bo = (b ?? {}) as Record<string, unknown>;
      const ao = (a ?? {}) as Record<string, unknown>;
      const keys = [...new Set([...Object.keys(bo), ...Object.keys(ao)])].sort();
      const rows: DiffRow[] = [];
      for (const k of keys) {
        const p = path ? `${path}.${k}` : k;
        if (!(k in bo)) rows.push(...leaf(p, undefined, ao[k]));
        else if (!(k in ao)) rows.push(...leaf(p, bo[k], undefined));
        else rows.push(...jsonDiff(bo[k], ao[k], p));
      }
      return rows;
    }
  }
  return leaf(path || "(value)", b, a);
}

function leaf(path: string, before: unknown, after: unknown): DiffRow[] {
  if (before === undefined && after === undefined) return [];
  if (before === undefined) return [{ path, kind: "added", after }];
  if (after === undefined) return [{ path, kind: "removed", before }];
  return [{ path, kind: "changed", before, after }];
}

/** Short display of a JSON value in a diff cell. */
export function showValue(v: unknown): string {
  if (v === undefined) return "";
  if (typeof v === "string") return v;
  return JSON.stringify(v);
}
