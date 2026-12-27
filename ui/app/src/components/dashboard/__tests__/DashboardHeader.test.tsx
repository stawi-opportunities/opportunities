import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { BRAND } from '@design/brand';
import { DashboardHeader } from '../DashboardHeader';

describe('DashboardHeader', () => {
  it('tells a Managed subscriber who to write to, and nobody else', () => {
    const { rerender } = render(<DashboardHeader plan="managed" status="active" />);
    expect(screen.getByRole('link', { name: BRAND.supportEmail })).toHaveAttribute(
      'href',
      `mailto:${BRAND.supportEmail}`
    );
    rerender(<DashboardHeader plan="starter" status="active" />);
    expect(screen.queryByTestId('managed-support')).toBeNull();
    rerender(<DashboardHeader plan="managed" status="none" />);
    expect(screen.queryByTestId('managed-support')).toBeNull();
  });
});
