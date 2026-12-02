import type { ButtonHTMLAttributes, AnchorHTMLAttributes } from 'react';
import clsx from 'clsx';
import { Spinner } from './Spinner';

type Variant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'light';
type Size = 'sm' | 'md' | 'lg';

// Classes live in design/components.css so Hugo markup and React render
// the same button.
const variantClass: Record<Variant, string> = {
  primary: 'btn-primary',
  secondary: 'btn-secondary',
  ghost: 'btn-ghost',
  danger: 'btn-danger',
  light: 'btn-light',
};
const sizeClass: Record<Size, string> = { sm: 'btn-sm', md: '', lg: 'btn-lg' };

interface ButtonBaseProps {
  variant?: Variant;
  size?: Size;
  className?: string;
  as?: 'button' | 'a';
  /** Shows a spinner, sets aria-busy and blocks clicks. */
  loading?: boolean;
  block?: boolean;
}

type ButtonProps = ButtonBaseProps &
  ButtonHTMLAttributes<HTMLButtonElement> &
  AnchorHTMLAttributes<HTMLAnchorElement>;

export function Button({
  variant = 'primary',
  size = 'md',
  className,
  as: tag,
  loading = false,
  block = false,
  children,
  disabled,
  ...rest
}: ButtonProps) {
  const classes = clsx(variantClass[variant], sizeClass[size], block && 'btn-block', className);
  const content = (
    <>
      {loading && <Spinner size={16} className="text-current" />}
      {children}
    </>
  );

  if (tag === 'a') {
    return (
      <a className={classes} aria-busy={loading || undefined} {...rest}>
        {content}
      </a>
    );
  }

  return (
    <button
      className={classes}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      {...rest}
    >
      {content}
    </button>
  );
}
