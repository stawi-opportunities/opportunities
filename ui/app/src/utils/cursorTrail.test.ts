import { describe, expect, it } from 'vitest';
import {
  FIRST_PAGE,
  currentCursor,
  nextPage,
  pageNumber,
  prevPage,
  trailFromSearch,
  writeTrail,
} from './cursorTrail';

describe('cursor trail', () => {
  it('walks forward and back with the cursors the API returned, opaque', () => {
    let t = FIRST_PAGE;
    t = nextPage(t, 'eyJwIjoiMjAyNiJ9');
    t = nextPage(t, 'opaque/2==');
    expect(pageNumber(t)).toBe(3);
    expect(currentCursor(t)).toBe('opaque/2==');
    t = prevPage(t);
    expect(currentCursor(t)).toBe('eyJwIjoiMjAyNiJ9');
    t = prevPage(t);
    expect(t).toEqual(FIRST_PAGE);
    expect(prevPage(t)).toEqual(FIRST_PAGE);
  });

  it('ignores an empty next cursor (no more pages)', () => {
    expect(nextPage(FIRST_PAGE, '')).toBe(FIRST_PAGE);
  });

  it('round-trips a deep link and steps back to the first page from it', () => {
    const url = writeTrail(
      new URL('https://x/jobs/'),
      nextPage(nextPage(FIRST_PAGE, 'a'), 'b+c/=')
    );
    expect(url.searchParams.get('cursor')).toBe('b+c/=');
    expect(url.searchParams.get('page')).toBe('3');
    const t = trailFromSearch(url.search);
    expect(currentCursor(t)).toBe('b+c/=');
    expect(pageNumber(t)).toBe(3);
    expect(prevPage(t)).toEqual(FIRST_PAGE);
    expect(writeTrail(new URL(url), FIRST_PAGE).search).toBe('');
  });

  it('a cursor without a page number counts as page 2', () => {
    expect(pageNumber(trailFromSearch('?cursor=zz'))).toBe(2);
    expect(trailFromSearch('?page=4')).toEqual(FIRST_PAGE);
  });
});
