import type { HTMLAttributes } from 'react';
import clsx from 'clsx';

type BadgeVariant = 'success' | 'warning' | 'danger' | 'info' | 'neutral' | 'accent' | 'pay';

const variantClass: Record<BadgeVariant, string> = {
  success: 'tag-brand',
  accent: 'tag-brand',
  warning: 'tag-warn',
  danger: 'tag-danger',
  info: 'tag bg-info-soft text-info-ink',
  neutral: 'tag',
  pay: 'tag-pay',
};

interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  variant?: BadgeVariant;
}

/** Small sentence-case label. Never put one inside a heading. */
export function Badge({ variant = 'neutral', className, children, ...rest }: BadgeProps) {
  return (
    <span className={clsx(variantClass[variant], className)} {...rest}>
      {children}
    </span>
  );
}
