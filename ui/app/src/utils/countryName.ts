let names: Intl.DisplayNames | null | undefined;

/** English name of an ISO-2 country code ("DE" → "Germany"); the code when unknown. */
export function countryName(code: string): string {
  const cc = code.trim().toUpperCase();
  if (names === undefined) {
    try {
      names = new Intl.DisplayNames(['en'], { type: 'region' });
    } catch {
      names = null;
    }
  }
  try {
    return names?.of(cc) ?? cc;
  } catch {
    return cc;
  }
}
