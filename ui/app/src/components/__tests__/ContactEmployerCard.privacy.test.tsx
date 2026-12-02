import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({
    hasSession: true,
    ready: true,
    state: 'authenticated',
    login: vi.fn(),
  }),
}));
vi.mock('@/api/views', () => ({ pingApply: vi.fn() }));
vi.mock('@/api/posts', async (orig) => ({
  ...(await orig<typeof import('@/api/posts')>()),
  revealContact: vi.fn().mockResolvedValue({
    kind: 'ok',
    contact: {
      phone: '+254712345678',
      method: 'both',
      telUrl: 'tel:+254712345678',
      whatsappUrl: 'https://wa.me/254712345678',
    },
  }),
}));

import { ContactEmployerCard } from '../ContactEmployerCard';
import { posthogOptions } from '@/analytics/posthog';
import type { OpportunitySnapshot } from '@/types/snapshot';

const snap = {
  kind: 'job',
  id: 'post-1',
  slug: 'house-help-kisumu',
  title: 'House help',
  issuing_entity: '',
  attributes: { apply_channel: 'stawi_post', poster: 'household', contact_method: 'both' },
} as unknown as OpportunitySnapshot;

/** Every node showing the number sits inside a ph-no-capture element. */
function exposed(root: HTMLElement): string[] {
  const out: string[] = [];
  root.querySelectorAll('*').forEach((el) => {
    const own = Array.from(el.childNodes)
      .filter((n) => n.nodeType === Node.TEXT_NODE)
      .map((n) => n.textContent ?? '')
      .join('');
    const href = el.getAttribute('href') ?? '';
    if (/712\s?345\s?678/.test(own + href) && !el.closest('.ph-no-capture')) {
      out.push(el.outerHTML.slice(0, 80));
    }
  });
  return out;
}

describe('phone numbers stay out of analytics', () => {
  it('the revealed number and its tel:/wa.me links are inside ph-no-capture', async () => {
    const { container } = render(<ContactEmployerCard snap={snap} expired={false} />);
    fireEvent.click(screen.getByTestId('contact-show'));
    const revealed = await screen.findByTestId('contact-revealed');
    expect(revealed).toHaveClass('ph-no-capture');
    expect(screen.getByTestId('contact-call').closest('.ph-no-capture')).toBe(revealed);
    expect(screen.getByTestId('contact-whatsapp').closest('.ph-no-capture')).toBe(revealed);
    expect(exposed(container)).toEqual([]);
  });

  it('PostHog masks every input and blocks ph-no-capture in session replay', () => {
    const o = posthogOptions('');
    expect(o.session_recording.maskAllInputs).toBe(true);
    expect(o.session_recording.blockClass).toBe('ph-no-capture');
  });
});
