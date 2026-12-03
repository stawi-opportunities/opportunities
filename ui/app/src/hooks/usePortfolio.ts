import { useQuery } from '@tanstack/react-query';
import { fetchPortfolio } from '@/api/portfolio';
import { QUERY_KEYS } from '@/constants/queryKeys';

/**
 * The seeker's "My work" portfolio. data is null when the endpoint is not
 * deployed (404), which hides the tab. Photo URLs are signed for 15 minutes,
 * so the data goes stale after 10 and is read again on the next mount or focus.
 */
export function usePortfolio() {
  return useQuery({
    queryKey: QUERY_KEYS.PORTFOLIO,
    queryFn: fetchPortfolio,
    staleTime: 10 * 60 * 1000,
    refetchInterval: 12 * 60 * 1000,
    retry: 1,
  });
}
