import { useQuery } from '@tanstack/react-query';
import { fetchProfileFields, type ProfileFieldsPayload } from '@/api/profile';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { ExternalBoardLinks } from './ExternalBoardLinks';

/** The keyword, town and countries a seeker's saved preferences point at. */
export function linkOutFromProfile(pf: ProfileFieldsPayload | null | undefined): {
  q: string;
  town: string;
  countries: string[];
} {
  const first = (xs?: string[]) => (xs ?? []).map((s) => s.trim()).find(Boolean) ?? '';
  return {
    q:
      pf?.target_job_title?.trim() || first(pf?.preferred_roles) || pf?.current_title?.trim() || '',
    town: first(pf?.preferred_locations),
    countries: (pf?.preferred_countries ?? [])
      .map((c) => c.trim().toUpperCase())
      .filter((c) => /^[A-Z]{2}$/.test(c)),
  };
}

/**
 * Link-out on the matches page, from the seeker's saved preferences. Stays
 * hidden until the profile has loaded, and when it fails to load.
 */
export function MatchesBoardLinks({ className }: { className?: string }) {
  const { data, isSuccess } = useQuery({
    queryKey: QUERY_KEYS.PROFILE_FIELDS,
    queryFn: fetchProfileFields,
    staleTime: 5 * 60_000,
  });
  if (!isSuccess || !data) return null;
  const { q, town, countries } = linkOutFromProfile(data);
  if (countries.length === 0 && !town) return null;
  return (
    <ExternalBoardLinks
      q={q}
      town={town}
      countries={countries}
      placement="matches"
      className={className}
    />
  );
}
