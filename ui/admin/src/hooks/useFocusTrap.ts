import { useEffect, useRef, type RefObject } from "react";

const FOCUSABLE =
  'a[href], button:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

/**
 * Keep Tab inside `ref` while `active`; Escape calls onClose. `include` adds
 * controls outside the container to the cycle, ahead of it (a drawer's own
 * open/close toggle, so the drawer can be closed from the keyboard).
 */
export function useFocusTrap(
  ref: RefObject<HTMLElement | null>,
  active: boolean,
  onClose?: () => void,
  include: RefObject<HTMLElement | null>[] = [],
) {
  const includeRef = useRef(include);
  includeRef.current = include;
  const prevRef = useRef<Element | null>(null);
  // Latest onClose without re-running the trap (an inline callback would
  // re-focus the first control on every parent render).
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!active || !ref.current) return;

    prevRef.current = document.activeElement;

    const el = ref.current;
    const focusables = (): HTMLElement[] | null => {
      const extra = includeRef.current
        .map((r) => r.current)
        .filter((n): n is HTMLElement => !!n && !n.hasAttribute("disabled"));
      // Rendered controls only: focus() on a display:none node is a no-op
      // and would stall the cycle.
      const nodes = [...extra, ...el.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
        (n) => n.getClientRects().length > 0,
      );
      return nodes.length > 0 ? nodes : null;
    };

    // Start inside the container, not on an included control.
    el.querySelector<HTMLElement>(FOCUSABLE)?.focus();

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onCloseRef.current?.();
        return;
      }
      if (e.key !== "Tab") return;
      const f = focusables();
      if (!f || f.length === 0) {
        e.preventDefault();
        return;
      }
      // Move explicitly: included controls sit outside the container, so the
      // DOM's own Tab order would not follow the cycle.
      e.preventDefault();
      const at = f.indexOf(document.activeElement as HTMLElement);
      const step = e.shiftKey ? -1 : 1;
      const next = at < 0 ? (e.shiftKey ? f.length - 1 : 0) : (at + step + f.length) % f.length;
      f[next]!.focus();
    };

    document.addEventListener("keydown", onKeyDown);

    return () => {
      document.removeEventListener("keydown", onKeyDown);
      (prevRef.current as HTMLElement)?.focus?.();
    };
  }, [active, ref]);
}
