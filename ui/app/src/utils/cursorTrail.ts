// Prev/next paging over the API's opaque keyset cursors. The cursor is never
// parsed or computed (no offsets): the trail remembers the cursors the API
// handed back so "Previous" can step back; a deep link carries the current
// cursor plus the page number for display.

export interface CursorTrail {
  /** Cursors for the pages walked so far; '' is the first page. */
  cursors: string[];
  /** Page number of cursors[0]. */
  base: number;
}

export const FIRST_PAGE: CursorTrail = { cursors: [''], base: 1 };

export function currentCursor(t: CursorTrail): string {
  return t.cursors[t.cursors.length - 1] ?? '';
}

export function pageNumber(t: CursorTrail): number {
  return t.base + t.cursors.length - 1;
}

export function nextPage(t: CursorTrail, cursorNext: string): CursorTrail {
  if (!cursorNext) return t;
  return { cursors: [...t.cursors, cursorNext], base: t.base };
}

/** One page back; from a deep link with no history, back to the first page. */
export function prevPage(t: CursorTrail): CursorTrail {
  if (t.cursors.length > 1) return { cursors: t.cursors.slice(0, -1), base: t.base };
  return FIRST_PAGE;
}

export function trailFromSearch(search: string): CursorTrail {
  const p = new URLSearchParams(search);
  const cursor = p.get('cursor') ?? '';
  if (!cursor) return FIRST_PAGE;
  const n = Number.parseInt(p.get('page') ?? '', 10);
  return { cursors: [cursor], base: Number.isFinite(n) && n >= 2 ? n : 2 };
}

/** Write the current page into a URL (cursor + page), or clear both on page 1. */
export function writeTrail(url: URL, t: CursorTrail): URL {
  const cursor = currentCursor(t);
  if (cursor) {
    url.searchParams.set('cursor', cursor);
    url.searchParams.set('page', String(pageNumber(t)));
  } else {
    url.searchParams.delete('cursor');
    url.searchParams.delete('page');
  }
  return url;
}
