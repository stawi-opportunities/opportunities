import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';

const fetchPortfolio = vi.fn();
const savePortfolio = vi.fn();
const uploadPortfolioPhoto = vi.fn();
const deletePortfolioPhoto = vi.fn();
vi.mock('@/api/portfolio', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/api/portfolio')>();
  return {
    ...real,
    fetchPortfolio: () => fetchPortfolio(),
    savePortfolio: (b: unknown) => savePortfolio(b),
    uploadPortfolioPhoto: (f: File) => uploadPortfolioPhoto(f),
    deletePortfolioPhoto: (id: string) => deletePortfolioPhoto(id),
  };
});
const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
// The other CV tabs load their own data; they are not under test here.
vi.mock('../CVDetailsTab', () => ({ CVDetailsTab: () => <p>details tab</p> }));
vi.mock('../CVPreferencesTab', () => ({ CVPreferencesTab: () => <p>preferences tab</p> }));
vi.mock('../CVExportTab', () => ({ CVExportTab: () => <p>export tab</p> }));

import { DEFAULT_LIMITS, type Portfolio } from '@/api/portfolio';
import { CVHub } from '../CVHub';
import { CVWorkTab } from '../CVWorkTab';

function wrap(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

function apiError(status: number, body = '', code?: string) {
  return Object.assign(new Error(`API ${status}: ${body}`), code ? { code } : {});
}

const photo = (id: string, caption = '') => ({
  id,
  caption,
  width: 800,
  height: 600,
  url: `https://api.example/${id}/full`,
  thumb_url: `https://api.example/${id}/thumb`,
});

const portfolio = (over: Partial<Portfolio> = {}): Portfolio => ({
  photos: [photo('p1', 'Braids for a wedding'), photo('p2')],
  work: [],
  links: [],
  limits: DEFAULT_LIMITS,
  ...over,
});

beforeEach(() => {
  vi.clearAllMocks();
});

describe('CVHub "My work" tab', () => {
  it('is hidden when GET /me/portfolio is not deployed (404)', async () => {
    fetchPortfolio.mockResolvedValue(null);
    wrap(<CVHub />);
    await waitFor(() => expect(fetchPortfolio).toHaveBeenCalled());
    // Let the query settle, then the tab is still not there.
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole('button', { name: 'My work' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Details' })).toBeTruthy();
  });

  it('shows when the backend answers, and opens the tab', async () => {
    fetchPortfolio.mockResolvedValue(portfolio());
    wrap(<CVHub />);
    fireEvent.click(await screen.findByRole('button', { name: 'My work' }));
    expect(await screen.findByText('Show your work')).toBeTruthy();
  });

  it('shows with a retry when the backend fails another way', async () => {
    fetchPortfolio.mockRejectedValue(apiError(502, 'bad gateway', 'API_SERVER_ERROR'));
    wrap(<CVHub />);
    // The hook retries once before it gives up.
    fireEvent.click(await screen.findByRole('button', { name: 'My work' }, { timeout: 4000 }));
    // Opening the tab reads again (and retries once) before it shows the error.
    expect(
      await screen.findByText('We could not load your work', undefined, { timeout: 5000 })
    ).toBeTruthy();
    fetchPortfolio.mockResolvedValue(portfolio());
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText('Show your work')).toBeTruthy();
  }, 15_000);
});

describe('CVWorkTab', () => {
  it('keeps every photo out of analytics and labels it', async () => {
    fetchPortfolio.mockResolvedValue(portfolio());
    wrap(<CVWorkTab />);
    const imgs = await screen.findAllByRole('img');
    expect(imgs).toHaveLength(2);
    for (const img of imgs) {
      expect(img).toHaveClass('ph-no-capture');
      expect(img.parentElement).toHaveClass('ph-no-capture');
      expect(img).toHaveAttribute('loading', 'lazy');
    }
    expect(imgs[0]).toHaveAttribute('alt', 'Braids for a wedding');
    expect(imgs[0]).toHaveAttribute('src', 'https://api.example/p1/thumb');
    expect(imgs[1]).toHaveAttribute('alt', 'Your work photo 2');
  });

  it('saves captions, order, past work and links in one PUT', async () => {
    fetchPortfolio.mockResolvedValue(portfolio());
    savePortfolio.mockImplementation(async () => portfolio());
    wrap(<CVWorkTab />);
    const captions = await screen.findAllByTestId('portfolio-caption');
    fireEvent.change(captions[1]!, { target: { value: '  A wall I built  ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Move photo 2 earlier' }));

    fireEvent.click(screen.getByRole('button', { name: 'Add past work' }));
    fireEvent.change(screen.getByLabelText('What did you do?'), { target: { value: 'Cook' } });
    fireEvent.change(screen.getByLabelText('Where'), { target: { value: 'Naivasha' } });
    fireEvent.change(screen.getByLabelText('When'), { target: { value: '2019 to 2022' } });

    fireEvent.click(screen.getByRole('button', { name: 'Add a link' }));
    fireEvent.change(screen.getByLabelText('Link'), { target: { value: 'instagram.com/mama' } });
    fireEvent.change(screen.getByLabelText('Name for the link (optional)'), {
      target: { value: 'My page' },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(savePortfolio).toHaveBeenCalledTimes(1));
    expect(savePortfolio).toHaveBeenCalledWith({
      photos: [
        { id: 'p2', caption: 'A wall I built' },
        { id: 'p1', caption: 'Braids for a wedding' },
      ],
      work: [{ title: 'Cook', where: 'Naivasha', when: '2019 to 2022', description: '' }],
      links: [{ url: 'https://instagram.com/mama', label: 'My page' }],
    });
    await waitFor(() => expect(toast).toHaveBeenCalledWith('Your work is saved.', 'success'));
  });

  it('refuses a javascript: link inline and sends nothing', async () => {
    fetchPortfolio.mockResolvedValue(portfolio({ photos: [] }));
    wrap(<CVWorkTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Add a link' }));
    const input = screen.getByLabelText('Link');
    fireEvent.change(input, { target: { value: 'javascript:alert(1)' } });
    fireEvent.blur(input);
    expect(await screen.findByText(/starts with http:\/\/ or https:\/\//)).toBeTruthy();
    expect(input).toHaveAttribute('aria-invalid', 'true');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByText('Fix the marked boxes, then save again.')).toBeTruthy();
    expect(savePortfolio).not.toHaveBeenCalled();
    // No link element is offered for the bad URL.
    expect(screen.queryByRole('link')).toBeNull();
  });

  it('past work needs a title once anything is typed; empty rows are dropped', async () => {
    fetchPortfolio.mockResolvedValue(portfolio({ photos: [] }));
    savePortfolio.mockResolvedValue(portfolio({ photos: [] }));
    wrap(<CVWorkTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Add past work' }));
    fireEvent.change(screen.getByLabelText('Where'), { target: { value: 'Nakuru' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByText('Say what you did.')).toBeTruthy();
    expect(savePortfolio).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText('Where'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() =>
      expect(savePortfolio).toHaveBeenCalledWith({ photos: [], work: [], links: [] })
    );
  });

  it('shows a server error in plain words', async () => {
    fetchPortfolio.mockResolvedValue(portfolio({ photos: [] }));
    savePortfolio.mockRejectedValue(apiError(400, '{"code":"invalid_link"}'));
    wrap(<CVWorkTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Add a link' }));
    fireEvent.change(screen.getByLabelText('Link'), {
      target: { value: 'https://ok.example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    expect(
      await screen.findByText('One of your links is not a web link we can use. Check your links.')
    ).toBeTruthy();
    expect(screen.queryByText(/API 400/)).toBeNull();
  });

  it('checks a picked file before sending it', async () => {
    fetchPortfolio.mockResolvedValue(portfolio({ photos: [] }));
    wrap(<CVWorkTab />);
    const input = await screen.findByTestId('portfolio-photo-input');
    expect(input).toHaveAttribute('accept', 'image/jpeg,image/png,image/webp');
    fireEvent.change(input, {
      target: { files: [new File(['%PDF'], 'cv.pdf', { type: 'application/pdf' })] },
    });
    expect(await screen.findByText(/not a photo we can use/)).toBeTruthy();
    const big = new File([new Uint8Array(DEFAULT_LIMITS.max_photo_bytes + 1)], 'big.jpg', {
      type: 'image/jpeg',
    });
    fireEvent.change(input, { target: { files: [big] } });
    expect(await screen.findByText('That photo is too big. Pick a photo under 5 MB.')).toBeTruthy();
    expect(uploadPortfolioPhoto).not.toHaveBeenCalled();
  });

  it('uploads a photo and adds it to the grid; a server refusal reads plainly', async () => {
    fetchPortfolio.mockResolvedValue(portfolio({ photos: [] }));
    uploadPortfolioPhoto.mockResolvedValueOnce(photo('p7'));
    wrap(<CVWorkTab />);
    const input = await screen.findByTestId('portfolio-photo-input');
    fireEvent.change(input, {
      target: { files: [new File(['x'], 'a.jpg', { type: 'image/jpeg' })] },
    });
    const grid = await screen.findByTestId('portfolio-photos');
    expect(await within(grid).findByAltText('Your work photo 1')).toBeTruthy();
    expect(toast).toHaveBeenCalledWith('Photo added.', 'success');

    uploadPortfolioPhoto.mockRejectedValueOnce(apiError(422, '{"code":"invalid_image"}'));
    fireEvent.change(screen.getByTestId('portfolio-photo-input'), {
      target: { files: [new File(['x'], 'b.png', { type: 'image/png' })] },
    });
    expect(await screen.findByText(/could not open that photo/)).toBeTruthy();
  });

  it('asks before removing a photo', async () => {
    fetchPortfolio.mockResolvedValue(portfolio());
    deletePortfolioPhoto.mockResolvedValue(undefined);
    wrap(<CVWorkTab />);
    fireEvent.click(await screen.findByRole('button', { name: 'Remove photo 2' }));
    const dialog = await screen.findByRole('dialog');
    expect(deletePortfolioPhoto).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Yes, remove it' }));
    await waitFor(() => expect(deletePortfolioPhoto).toHaveBeenCalledWith('p2'));
    await waitFor(() => expect(screen.getAllByTestId('portfolio-photo')).toHaveLength(1));
  });

  it('renders saved links safely', async () => {
    fetchPortfolio.mockResolvedValue(
      portfolio({ photos: [], links: [{ url: 'https://tiktok.com/@mama', label: 'TikTok' }] })
    );
    wrap(<CVWorkTab />);
    const link = await screen.findByRole('link', { name: 'TikTok (tiktok.com)' });
    expect(link).toHaveAttribute('href', 'https://tiktok.com/@mama');
    expect(link).toHaveAttribute('rel', 'nofollow noopener noreferrer');
    expect(link).toHaveAttribute('target', '_blank');
  });
});
