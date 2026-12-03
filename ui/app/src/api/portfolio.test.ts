import { beforeEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
const uploadMock = vi.fn();
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({ fetch: fetchMock, upload: uploadMock }),
}));

import {
  checkLink,
  DEFAULT_LIMITS,
  deletePortfolioPhoto,
  fetchPortfolio,
  normalizePortfolio,
  photoFileProblem,
  portfolioErrorCode,
  portfolioErrorKey,
  savePortfolio,
  uploadPortfolioPhoto,
} from './portfolio';

function apiError(status: number, body = '', code?: string) {
  return Object.assign(new Error(`API ${status}: ${body}`), code ? { code } : {});
}

beforeEach(() => {
  fetchMock.mockReset();
  uploadMock.mockReset();
});

describe('checkLink', () => {
  it.each([
    ['https://instagram.com/mama_salon', 'https://instagram.com/mama_salon'],
    ['http://example.co.ke/work', 'http://example.co.ke/work'],
    ['  https://www.youtube.com/watch?v=abc  ', 'https://www.youtube.com/watch?v=abc'],
    // Copied from a phone without the scheme: read as https.
    ['instagram.com/mama_salon', 'https://instagram.com/mama_salon'],
    ['facebook.com:443/page', 'https://facebook.com:443/page'],
    ['HTTPS://Example.com', 'HTTPS://Example.com'],
  ])('accepts %s', (raw, url) => {
    expect(checkLink(raw)).toEqual({ ok: true, url });
  });

  it.each([
    ['', 'portfolio.link.errEmpty'],
    ['   ', 'portfolio.link.errEmpty'],
    ['javascript:alert(1)', 'portfolio.link.errScheme'],
    ['JavaScript:alert(document.cookie)', 'portfolio.link.errScheme'],
    ['data:text/html,<script>alert(1)</script>', 'portfolio.link.errScheme'],
    ['mailto:me@example.com', 'portfolio.link.errScheme'],
    ['ftp://files.example.com', 'portfolio.link.errScheme'],
    ['localhost:3000', 'portfolio.link.errScheme'],
    ['https://user:secret@example.com', 'portfolio.link.errCredentials'],
    ['https://user@example.com', 'portfolio.link.errCredentials'],
    ['http://', 'portfolio.link.errInvalid'],
    ['https://nodot', 'portfolio.link.errInvalid'],
    ['my salon page', 'portfolio.link.errInvalid'],
    ['https://example.com/a b', 'portfolio.link.errInvalid'],
  ])('refuses %j', (raw, error) => {
    expect(checkLink(raw)).toEqual({ ok: false, error });
  });

  it('refuses a link over the length limit, counting the https:// it adds', () => {
    const path = 'a'.repeat(DEFAULT_LIMITS.url_max - 'example.com/'.length);
    expect(checkLink(`example.com/${path}`)).toEqual({
      ok: false,
      error: 'portfolio.link.errTooLong',
    });
    expect(checkLink(`https://x.co/${'a'.repeat(10)}`, 20)).toEqual({
      ok: false,
      error: 'portfolio.link.errTooLong',
    });
  });
});

describe('photoFileProblem', () => {
  const f = (type: string, size: number) => ({ type, size });
  it('takes JPEG, PNG and WebP up to the size limit', () => {
    expect(photoFileProblem(f('image/jpeg', 1000))).toBeNull();
    expect(photoFileProblem(f('image/png', DEFAULT_LIMITS.max_photo_bytes))).toBeNull();
    expect(photoFileProblem(f('image/webp', 10))).toBeNull();
  });
  it('refuses other types, empty files and files over the limit', () => {
    expect(photoFileProblem(f('image/heic', 1000))).toBe('portfolio.err.type');
    expect(photoFileProblem(f('application/pdf', 1000))).toBe('portfolio.err.type');
    expect(photoFileProblem(f('', 1000))).toBe('portfolio.err.type');
    expect(photoFileProblem(f('image/jpeg', 0))).toBe('portfolio.err.empty');
    expect(photoFileProblem(f('image/jpeg', DEFAULT_LIMITS.max_photo_bytes + 1))).toBe(
      'portfolio.err.tooLarge'
    );
  });
  it('follows the server limit when it is smaller', () => {
    expect(
      photoFileProblem(f('image/jpeg', 2000), { ...DEFAULT_LIMITS, max_photo_bytes: 1000 })
    ).toBe('portfolio.err.tooLarge');
  });
});

describe('error mapping', () => {
  it.each([
    [apiError(413, '{"title":"Payload Too Large","code":"too_large"}'), 'portfolio.err.tooLarge'],
    [apiError(415, '{"code":"unsupported_type"}'), 'portfolio.err.type'],
    [apiError(422, '{"code":"invalid_image","detail":"x"}'), 'portfolio.err.invalidImage'],
    [apiError(422, '{"code":"photo_limit"}'), 'portfolio.err.photoLimit'],
    [apiError(429, '{"code":"rate_limited"}'), 'portfolio.err.rateLimited'],
    [apiError(503, '{"code":"storage_unavailable"}'), 'portfolio.err.storage'],
    [apiError(400, '{"code":"invalid_link"}'), 'portfolio.err.invalidLink'],
    [apiError(400, '{"code":"too_many_links"}'), 'portfolio.err.tooManyLinks'],
    [apiError(400, '{"code":"too_many_work"}'), 'portfolio.err.tooManyWork'],
    [apiError(400, '{"code":"invalid_work"}'), 'portfolio.err.invalidWork'],
    [apiError(400, '{"code":"unknown_photo"}'), 'portfolio.err.unknownPhoto'],
    // No code in the body (a proxy page): the status decides.
    [apiError(413, '<html>too big</html>'), 'portfolio.err.tooLarge'],
    [apiError(415, ''), 'portfolio.err.type'],
    [apiError(429, ''), 'portfolio.err.rateLimited'],
    [apiError(503, 'upstream'), 'portfolio.err.storage'],
    [apiError(401, '', 'API_UNAUTHORIZED'), 'portfolio.err.signIn'],
    [Object.assign(new Error('offline'), { code: 'NETWORK_ERROR' }), 'portfolio.err.network'],
    [apiError(500, '{"code":"boom"}'), 'portfolio.err.generic'],
    [new Error('weird'), 'portfolio.err.generic'],
  ])('%s → %s', (err, key) => {
    expect(portfolioErrorKey(err)).toBe(key);
  });

  it('reads the code even when the body is cut short', () => {
    expect(
      portfolioErrorCode(apiError(422, '{"type":"about:blank","code":"invalid_image","det'))
    ).toBe('invalid_image');
  });
});

describe('fetchPortfolio', () => {
  it('is null when the endpoint is not deployed (404)', async () => {
    fetchMock.mockRejectedValue(apiError(404, '404 page not found', 'API_NOT_FOUND'));
    expect(await fetchPortfolio()).toBeNull();
    expect(fetchMock).toHaveBeenCalledWith('/matching/me/portfolio');
  });

  it('throws other failures (the tab shows a retry)', async () => {
    fetchMock.mockRejectedValue(apiError(502, 'bad gateway', 'API_SERVER_ERROR'));
    await expect(fetchPortfolio()).rejects.toThrow(/502/);
  });

  it('fills defaults for anything missing', async () => {
    fetchMock.mockResolvedValue({ photos: [{ id: 'p1', url: 'https://x/full' }] });
    const p = await fetchPortfolio();
    expect(p).toEqual({
      photos: [
        {
          id: 'p1',
          caption: '',
          width: 0,
          height: 0,
          url: 'https://x/full',
          thumb_url: 'https://x/full',
        },
      ],
      work: [],
      links: [],
      limits: DEFAULT_LIMITS,
    });
  });
});

describe('normalizePortfolio', () => {
  it('keeps server limits, drops photos without an id and junk rows', () => {
    const p = normalizePortfolio({
      photos: [
        { id: '' },
        null,
        { id: 'a', caption: 'Braids', width: 10, height: 20, url: 'u', thumb_url: 't' },
      ],
      work: [{ title: 'Cook', where: 'Naivasha', when: '2019', description: 'd', id: 'w1' }, 'x'],
      links: [{ url: 'https://a.co', label: 'A' }],
      limits: { max_photos: 6, caption_max: -1 },
    });
    expect(p.photos).toEqual([
      { id: 'a', caption: 'Braids', width: 10, height: 20, url: 'u', thumb_url: 't' },
    ]);
    expect(p.work).toEqual([
      { id: 'w1', title: 'Cook', where: 'Naivasha', when: '2019', description: 'd' },
    ]);
    expect(p.links).toEqual([{ id: undefined, url: 'https://a.co', label: 'A' }]);
    expect(p.limits.max_photos).toBe(6);
    expect(p.limits.caption_max).toBe(DEFAULT_LIMITS.caption_max);
  });
});

describe('writes', () => {
  it('saves with PUT and returns the GET shape', async () => {
    fetchMock.mockResolvedValue({ photos: [], work: [], links: [] });
    const body = { photos: [{ id: 'p1', caption: 'x' }], work: [], links: [] };
    const res = await savePortfolio(body);
    expect(fetchMock).toHaveBeenCalledWith('/matching/me/portfolio', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    expect(res.limits).toEqual(DEFAULT_LIMITS);
  });

  it('uploads to /me/portfolio/photos and unwraps {photo}', async () => {
    uploadMock.mockResolvedValue({
      photo: { id: 'p9', url: 'u', thumb_url: 't', width: 1, height: 2 },
    });
    const file = new File(['x'], 'a.jpg', { type: 'image/jpeg' });
    expect(await uploadPortfolioPhoto(file)).toMatchObject({ id: 'p9', thumb_url: 't' });
    expect(uploadMock).toHaveBeenCalledWith('/matching/me/portfolio/photos', file);
  });

  it('deletes by id, encoded', async () => {
    fetchMock.mockResolvedValue(undefined);
    await deletePortfolioPhoto('a/b');
    expect(fetchMock).toHaveBeenCalledWith('/matching/me/portfolio/photos/a%2Fb', {
      method: 'DELETE',
    });
  });
});
