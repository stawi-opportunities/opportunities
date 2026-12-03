import { describe, expect, it } from 'vitest';
import {
  appliesInSite,
  atsJobId,
  isPostListing,
  posterLine,
  startLine,
  withoutContact,
} from './postListing';

describe('postListing', () => {
  const post = (attrs: Record<string, unknown>, issuing_entity = '') => ({
    issuing_entity,
    attributes: { apply_channel: 'stawi_post', ...attrs },
  });

  it('recognises a post by its apply channel only', () => {
    expect(isPostListing(post({}))).toBe(true);
    expect(isPostListing({ attributes: { apply_channel: 'stawi_hire' } })).toBe(false);
    expect(isPostListing({})).toBe(false);
    expect(isPostListing(null)).toBe(false);
  });

  it('applies in the site for Hire jobs and posts only', () => {
    expect(appliesInSite(post({}))).toBe(true);
    expect(appliesInSite({ attributes: { apply_channel: 'stawi_hire' } })).toBe(true);
    expect(appliesInSite({ attributes: { apply_channel: 'email' } })).toBe(false);
    expect(appliesInSite({ attributes: null })).toBe(false);
    expect(appliesInSite(undefined)).toBe(false);
  });

  it('applies with the ATS job id, else the listing id', () => {
    expect(atsJobId({ id: 'opp1', attributes: { ats_job_id: 'job9' } })).toBe('job9');
    expect(atsJobId({ id: 'opp1', attributes: { ats_job_id: '' } })).toBe('opp1');
    expect(atsJobId({ id: 'opp1' })).toBe('opp1');
  });

  it('names who posted', () => {
    expect(posterLine(post({ poster: 'household' }))).toBe('Posted by a household');
    expect(posterLine(post({ poster: 'business' }, 'Mama Njeri Salon'))).toBe(
      'Posted by Mama Njeri Salon'
    );
    expect(posterLine(post({}, '  '))).toBe('Posted by a household');
  });

  it('says when to start', () => {
    expect(startLine(post({}))).toBe('As soon as possible');
    expect(startLine(post({ start_date: '2026-12-05' }))).toBe('5 Dec 2026');
    expect(startLine(post({ start_date: 'soon' }))).toBe('As soon as possible');
  });

  it('drops anything contact-like from the attributes', () => {
    const s = post({
      contact_phone: '+254712345678',
      contact_method: 'both',
      poster_email: 'a@b.c',
    });
    expect(withoutContact(s).attributes).toEqual({
      apply_channel: 'stawi_post',
      contact_method: 'both',
    });
    const clean = post({ contact_method: 'call' });
    expect(withoutContact(clean)).toBe(clean);
  });
});
