import { daysFromToday, formatDay, isDateOnly } from './day';

// Keys come straight from the backend facets. Anything not explicitly
// mapped falls back to title-case slug (e.g. "media_production" → "Media
// Production").
const CATEGORY_LABELS: Record<string, string> = {
  programming: 'Programming',
  design: 'Design',
  'customer-support': 'Customer Support',
  marketing: 'Marketing',
  sales: 'Sales',
  devops: 'DevOps & Infrastructure',
  product: 'Product',
  data: 'Data Science & Analytics',
  'data-science': 'Data Science & Analytics',
  management: 'Management & Executive',
  engineering: 'Engineering & Architecture',
  hr: 'HR',
  beauty: 'Beauty & Personal Care',
  security: 'Security & Guarding',
  aviation: 'Aviation & Airlines',
  maritime: 'Maritime & Shipping',
  energy: 'Oil, Gas, Energy & Mining',
  logistics: 'Logistics & Supply Chain',
  driving: 'Driving & Transport',
  hospitality: 'Hospitality & Tourism',
  'domestic-work': 'Domestic Work & House Help',
  agriculture: 'Agriculture & Farming',
  construction: 'Construction',
  cleaning: 'Cleaning',
  'casual-labour': 'Casual Labour',
  trades: 'Skilled Trades',
  other: 'Other',
};

export function categoryLabel(key?: string | null): string {
  if (!key) return 'Uncategorised';
  const norm = key
    .trim()
    .toLowerCase()
    .replace(/[\s_]+/g, '-');
  return (
    CATEGORY_LABELS[norm] ?? key.replace(/[-_]+/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase())
  );
}

export function fmtMoney(
  min: number | undefined,
  max: number | undefined,
  currency: string | undefined,
  period: string | undefined = 'year'
): string {
  if (!min && !max) return '';
  const c = currency || 'USD';
  const per = period ? `/${period}` : '';
  if (min && max && min !== max) {
    return `${c} ${min.toLocaleString()}–${max.toLocaleString()}${per}`;
  }
  return `${c} ${(max || min)!.toLocaleString()}${per}`;
}

/** Relative posted-at label: "3 days ago", "just now". */
export function timeAgo(iso?: string | null): string {
  if (!iso) return '';
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return '';
  const diff = Math.max(0, Date.now() - then);
  // A date without a time has no hours to count.
  const day = isDateOnly(iso) ? daysFromToday(iso) : null;
  if (day !== null && day > -30) return day < 0 ? `${-day}d ago` : 'today';
  const mins = Math.floor(diff / 60_000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins} min ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  const days = Math.floor(hrs / 24);
  if (days < 30) return `${days}d ago`;
  return formatDay(iso);
}
