import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';

let hasSession = true;
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => ({ hasSession }) }));
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({ getClaims: () => Promise.resolve({ sub: 'user-1' }) }),
}));
const track = vi.fn();
vi.mock('@/analytics/posthog', () => ({ trackWhatsAppJoin: (p: string) => track(p) }));

import {
  DISMISS_DAYS,
  WhatsAppCard,
  WhatsAppInvite,
  dismiss,
  isDismissed,
  whatsappGroupUrl,
} from '../WhatsAppJoin';

const DAY = 86_400_000;

beforeEach(() => {
  hasSession = true;
  localStorage.clear();
  track.mockReset();
});

describe('whatsappGroupUrl', () => {
  it('accepts only https WhatsApp links', () => {
    expect(whatsappGroupUrl('https://chat.whatsapp.com/abc')).toBe('https://chat.whatsapp.com/abc');
    expect(whatsappGroupUrl('')).toBe('');
    expect(whatsappGroupUrl('javascript:alert(1)')).toBe('');
    expect(whatsappGroupUrl('https://evil.example/whatsapp.com')).toBe('');
    expect(whatsappGroupUrl('http://chat.whatsapp.com/abc')).toBe('');
  });
  it('uses the brand config link', () => {
    expect(whatsappGroupUrl()).toMatch(/^https:\/\/chat\.whatsapp\.com\//);
  });
});

describe('dismissal', () => {
  it('lasts 30 days, per user', () => {
    const now = Date.parse('2026-12-01T00:00:00Z');
    dismiss('a', now);
    expect(isDismissed('a', now + (DISMISS_DAYS - 1) * DAY)).toBe(true);
    expect(isDismissed('a', now + (DISMISS_DAYS + 1) * DAY)).toBe(false);
    expect(isDismissed('b', now)).toBe(false);
  });
  it('survives blocked storage', () => {
    const get = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked');
    });
    expect(isDismissed('a')).toBe(false);
    get.mockRestore();
  });
});

describe('WhatsAppCard', () => {
  it('signed in: shows a labelled link that opens safely and is tracked', async () => {
    render(<WhatsAppCard />);
    const link = await screen.findByRole('link', { name: 'Join on WhatsApp' });
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    fireEvent.click(link);
    expect(track).toHaveBeenCalledWith('dashboard_card');
  });

  it('dismissed: hidden now and on the next visit', async () => {
    const { unmount } = render(<WhatsAppCard />);
    fireEvent.click(await screen.findByRole('button', { name: 'Not now' }));
    expect(screen.queryByTestId('whatsapp-card')).toBeNull();
    unmount();
    render(<WhatsAppCard />);
    await waitFor(() => expect(isDismissed('user-1')).toBe(true));
    expect(screen.queryByTestId('whatsapp-card')).toBeNull();
  });

  it('signed out: nothing', async () => {
    hasSession = false;
    render(<WhatsAppCard />);
    render(<WhatsAppInvite placement="onboarding" text="x" />);
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole('link', { name: /WhatsApp/ })).toBeNull();
  });
});
