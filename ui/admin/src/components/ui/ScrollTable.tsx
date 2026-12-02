import type { ReactNode } from "react";

/**
 * A table that scrolls sideways inside itself on narrow screens. The
 * wrapper is focusable and labelled so keyboard users can scroll it too.
 */
export function ScrollTable({ children, label = "Table", style }: { children: ReactNode; label?: string; style?: React.CSSProperties }) {
  return (
    <div role="region" aria-label={label} tabIndex={0} className="max-w-full overflow-x-auto rounded-lg">
      <table style={style}>{children}</table>
    </div>
  );
}
