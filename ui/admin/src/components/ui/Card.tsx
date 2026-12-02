import type { ReactNode } from "react";

interface CardProps {
  title?: string;
  children: ReactNode;
  footer?: ReactNode;
  padding?: boolean;
  style?: React.CSSProperties;
}

export function Card({ title, children, footer, padding = true, style }: CardProps) {
  return (
    <section className="rounded-xl border border-muted bg-surface" style={style}>
      {title && <h2 className={`${padding ? "px-4 pt-3" : "px-4"} text-base font-semibold`}>{title}</h2>}
      <div className={padding ? "p-4" : undefined}>{children}</div>
      {footer && (
        <div className="rounded-b-xl border-t border-muted bg-surface-muted px-4 py-2.5">{footer}</div>
      )}
    </section>
  );
}
