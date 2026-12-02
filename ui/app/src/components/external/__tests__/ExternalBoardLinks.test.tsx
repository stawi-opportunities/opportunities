import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { renderToString } from 'react-dom/server';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const track = vi.fn();
vi.mock('@/analytics/posthog', () => ({
  trackExternalBoardClick: (a: unknown) => track(a),
}));
let visitorCountry = '';
vi.mock('@/utils/locale', () => ({
  getVisitorLocale: () => ({ country: visitorCountry, languages: [] }),
}));
const fetchProfileFields = vi.fn();
vi.mock('@/api/profile', () => ({ fetchProfileFields: () => fetchProfileFields() }));

import { ExternalBoardLinks } from '../ExternalBoardLinks';
import { MatchesBoardLinks, linkOutFromProfile } from '../MatchesBoardLinks';

beforeEach(() => {
  track.mockReset();
  fetchProfileFields.mockReset();
  visitorCountry = '';
});

function withQuery(node: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={client}>{node}</QueryClientProvider>;
}

describe('ExternalBoardLinks', () => {
  it('names the search and links to boards serving the country, marked external', () => {
    render(
      <ExternalBoardLinks q="driver" town="Nairobi" countries={['KE']} placement="search_empty" />
    );
    const box = screen.getByTestId('external-boards');
    expect(
      within(box).getByRole('heading', { name: 'More “driver” jobs in Nairobi on other sites' })
    ).toBeInTheDocument();
    const links = within(box).getAllByRole('link');
    expect(links.map((a) => a.textContent?.replace(/\s*\(other site.*$/, ''))).toEqual([
      'BrighterMonday',
      'Fuzu',
      'One Acre Fund',
      'LinkedIn',
    ]);
    for (const a of links) {
      expect(a).toHaveAttribute('target', '_blank');
      expect(a.getAttribute('rel')).toContain('nofollow');
      expect(a.getAttribute('rel')).toContain('noopener');
      expect(a).toHaveAccessibleName(expect.stringContaining('opens in a new tab'));
    }
    expect(links[0]).toHaveAttribute(
      'href',
      'https://www.brightermonday.co.ke/jobs?q=driver&where=Nairobi'
    );
    expect(box).toHaveTextContent('not part of Stawi CV');
  });

  it('tracks the click with the board and placement, not the URL', () => {
    render(<ExternalBoardLinks q="driver" countries={['UG']} placement="search_results" />);
    fireEvent.click(screen.getByRole('link', { name: /^BrighterMonday/ }));
    expect(track).toHaveBeenCalledWith({
      board: 'brightermonday-ug',
      placement: 'search_results',
      country: 'UG',
      has_query: true,
    });
  });

  it('caps a long keyword in the heading as in the URL', () => {
    render(<ExternalBoardLinks q={'y'.repeat(200)} countries={['KE']} placement="search_empty" />);
    expect(screen.getByRole('heading')).toHaveTextContent(`More “${'y'.repeat(80)}” jobs in Kenya`);
  });

  it('without a keyword, names the country and links to landing pages', () => {
    render(<ExternalBoardLinks countries={['TZ']} placement="matches" />);
    expect(
      screen.getByRole('heading', { name: 'More jobs in Tanzania on other sites' })
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /^ZoomTanzania/ })).toHaveAttribute(
      'href',
      'https://www.zoomtanzania.net/jobs/'
    );
  });

  it('falls back to the visitor country after mount, not on the server', async () => {
    visitorCountry = 'RW';
    const html = renderToString(<ExternalBoardLinks q="driver" placement="search_empty" />);
    expect(html).not.toContain('jobinrwanda');
    expect(html).toContain('linkedin.com');
    render(<ExternalBoardLinks q="driver" placement="search_empty" />);
    await waitFor(() =>
      expect(screen.getByRole('link', { name: /^Job in Rwanda/ })).toBeInTheDocument()
    );
  });

  it('a known town wins over the visitor country', async () => {
    visitorCountry = 'NG';
    render(<ExternalBoardLinks q="driver" town="Kigali" placement="search_empty" />);
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole('link', { name: /^Jobberman/ })).toBeNull();
    expect(screen.getByRole('link', { name: /^Job in Rwanda/ })).toBeInTheDocument();
  });
});

describe('MatchesBoardLinks', () => {
  it('stays hidden until the profile loads, then uses the saved preferences', async () => {
    let resolve!: (v: unknown) => void;
    fetchProfileFields.mockReturnValue(new Promise((r) => (resolve = r)));
    render(withQuery(<MatchesBoardLinks />));
    expect(screen.queryByTestId('external-boards')).toBeNull();
    resolve({
      target_job_title: 'Accountant',
      preferred_locations: ['Kampala'],
      preferred_countries: ['UG'],
    });
    const link = await screen.findByRole('link', { name: /^BrighterMonday/ });
    expect(link).toHaveAttribute(
      'href',
      'https://www.brightermonday.co.ug/jobs?q=Accountant&where=Kampala'
    );
  });

  it('stays hidden when the profile fails or has no place', async () => {
    fetchProfileFields.mockResolvedValue(null);
    const { unmount } = render(withQuery(<MatchesBoardLinks />));
    await waitFor(() => expect(fetchProfileFields).toHaveBeenCalled());
    expect(screen.queryByTestId('external-boards')).toBeNull();
    unmount();
    fetchProfileFields.mockResolvedValue({ target_job_title: 'Driver' });
    render(withQuery(<MatchesBoardLinks />));
    await waitFor(() => expect(fetchProfileFields).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId('external-boards')).toBeNull();
  });
});

describe('linkOutFromProfile', () => {
  it('prefers the target title, then roles, then current title; keeps ISO-2 countries', () => {
    expect(
      linkOutFromProfile({
        preferred_roles: [' ', 'Chef'],
        current_title: 'Cook',
        preferred_countries: ['ke', 'REMOTE'],
      })
    ).toEqual({ q: 'Chef', town: '', countries: ['KE'] });
    expect(linkOutFromProfile(null)).toEqual({ q: '', town: '', countries: [] });
  });
});
