import { useEffect, useState } from 'react';
import { isPickableCountry } from '@/constants/countries';

let asked: Promise<string> | null = null;

/**
 * The country the visitor is in (ISO-2), as the site's edge sees it
 * (/visitor.json); '' when it is unknown. Asked once per page. It only puts
 * a likely answer first: nothing is decided from it.
 */
export function visitorCountry(): Promise<string> {
  asked ??= fetch('/visitor.json', { headers: { Accept: 'application/json' } })
    .then((res) => (res.ok ? (res.json() as Promise<{ country?: unknown }>) : {}))
    .then((body: { country?: unknown }) => {
      const cc = typeof body.country === 'string' ? body.country.toUpperCase() : '';
      return isPickableCountry(cc) ? cc : '';
    })
    .catch(() => '');
  return asked;
}

/** Test seam: forget the answer between runs. */
export function __resetVisitorCountryForTests(): void {
  asked = null;
}

/** visitorCountry for a component: '' until (and unless) it is known. */
export function useVisitorCountry(enabled = true): string {
  const [country, setCountry] = useState('');
  useEffect(() => {
    if (!enabled) return;
    let live = true;
    void visitorCountry().then((cc) => live && setCountry(cc));
    return () => {
      live = false;
    };
  }, [enabled]);
  return country;
}
