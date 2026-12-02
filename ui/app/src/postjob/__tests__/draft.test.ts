import { beforeEach, describe, expect, it, vi } from 'vitest';
import { RpcError, toPost, type PostingConfig } from '@/api/posts';
import { DRAFT_KEY, clearDraftToken, takeDraftToken } from '../draft';
import { draftErrorMessage, formFromDraft } from '../form';

const TOKEN = 'dr_AbC-123_xyz';

function env(href: string) {
  const hist = { state: { s: 1 }, replaceState: vi.fn() };
  return { loc: { href }, hist };
}

beforeEach(() => sessionStorage.clear());

describe('takeDraftToken', () => {
  it('moves the token out of the URL into session storage, keeping the rest', () => {
    const { loc, hist } = env(`https://stawicv.com/post-job/?draft=${TOKEN}&utm=wa#mine`);
    expect(takeDraftToken(loc, hist, sessionStorage)).toBe(TOKEN);
    expect(hist.replaceState).toHaveBeenCalledWith({ s: 1 }, '', '/post-job/?utm=wa#mine');
    expect(sessionStorage.getItem(DRAFT_KEY)).toBe(TOKEN);
  });

  it('finds the token again after the sign-in round trip (URL no longer has it)', () => {
    sessionStorage.setItem(DRAFT_KEY, TOKEN);
    const { loc, hist } = env('https://stawicv.com/post-job/');
    expect(takeDraftToken(loc, hist, sessionStorage)).toBe(TOKEN);
    expect(hist.replaceState).not.toHaveBeenCalled();
  });

  it('strips a malformed token from the URL without keeping it', () => {
    const { loc, hist } = env('https://stawicv.com/post-job/?draft=%3Cscript%3E');
    expect(takeDraftToken(loc, hist, sessionStorage)).toBeNull();
    expect(hist.replaceState).toHaveBeenCalledWith({ s: 1 }, '', '/post-job/');
    expect(sessionStorage.getItem(DRAFT_KEY)).toBeNull();
  });

  it('is null with no token anywhere, and after clearing', () => {
    const { loc, hist } = env('https://stawicv.com/post-job/');
    expect(takeDraftToken(loc, hist, sessionStorage)).toBeNull();
    sessionStorage.setItem(DRAFT_KEY, TOKEN);
    clearDraftToken(sessionStorage);
    expect(takeDraftToken(loc, hist, sessionStorage)).toBeNull();
  });

  it('never throws when storage is blocked', () => {
    const blocked = {
      getItem: () => {
        throw new Error('denied');
      },
      setItem: () => {
        throw new Error('denied');
      },
    } as unknown as Storage;
    const { loc, hist } = env(`https://stawicv.com/post-job/?draft=${TOKEN}`);
    expect(takeDraftToken(loc, hist, blocked)).toBeNull();
  });
});

const CONFIG = {
  verifiedPhones: ['+254712345678'],
  defaultDurationDays: 21,
} as PostingConfig;

describe('formFromDraft', () => {
  it('puts an occupation outside the grid under "Another job" and uses the sender phone', () => {
    const f = formFromDraft(
      toPost({
        occupation: 'Mjenzi wa ukuta',
        description: 'Kujenga ukuta wa mawe, siku tano.',
        town: 'Machakos',
        country: 'KE',
        pay: { min: '1000', period: 'day' },
        contactPhone: '+254712345678',
        contactMethod: 'whatsapp',
      }),
      CONFIG
    );
    expect(f).toMatchObject({
      occupation: '',
      otherJob: 'Mjenzi wa ukuta',
      town: 'Machakos',
      payMin: '1000',
      payPeriod: 'day',
      contactPhone: '+254712345678',
      contactMethod: 'whatsapp',
      durationDays: 21,
    });
  });

  it('matches a grid occupation case-insensitively; an unknown sender phone falls back', () => {
    const f = formFromDraft(
      toPost({ occupation: 'house help', contactPhone: '+254700000000' }),
      CONFIG
    );
    expect(f.occupation).toBe('House help');
    expect(f.contactPhone).toBe('+254712345678');
    expect(f.country).toBe('KE');
  });
});

describe('draftErrorMessage', () => {
  it.each([
    [
      new RpcError(
        'permission_denied',
        'sign in with the phone number you sent the message from',
        403
      ),
      /phone number you sent/,
    ],
    [new RpcError('not_found', 'draft not found', 404), /expired or was already used/],
    [new RpcError('unavailable', ''), /connection/],
    [new RpcError('internal', 'x', 500), /could not open/],
  ])('%s', (err, msg) => {
    expect(draftErrorMessage(err)).toMatch(msg);
  });

  it.each([
    new RpcError('failed_precondition', 'posting is off', 412),
    new RpcError('unimplemented', '', 501),
    // A plain 404 (no Connect body): a backend without the RPC.
    new RpcError('not_found', '', 404),
  ])('feature off is "no draft", not an error: %s', (err) => {
    expect(draftErrorMessage(err)).toBeNull();
  });
});
