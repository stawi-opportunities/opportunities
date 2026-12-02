/**
 * A scraped link we may put in an href: absolute http(s) only, so a listing
 * can never hand an admin a javascript:, data: or relative URL. '' otherwise.
 */
export function safeExternalUrl(url: string | null | undefined): string {
  const raw = url?.trim();
  if (!raw) return "";
  try {
    const u = new URL(raw);
    return u.protocol === "https:" || u.protocol === "http:" ? u.href : "";
  } catch {
    return "";
  }
}
