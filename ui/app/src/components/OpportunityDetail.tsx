import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useQuery } from '@tanstack/react-query';
import { fetchSnapshot } from '@/api/snapshot';
import { pingApply, pingJobView } from '@/api/views';
import { categoryLabel, fmtMoney } from '@/utils/format';
import {
  applyHost,
  countryName,
  displayTitle,
  monogram,
  placeLabel,
  rowDate,
  shortDate,
  safeExternalUrl,
  sourceCredit,
} from '@/utils/listing';
import { employmentTypeLabel, seniorityLabel } from '@/utils/labels';
import { SavedJobsLimitError, starOpportunity, unstarOpportunity } from '@/api/candidates';
import { useToast } from '@/hooks/useToast';
import { Sheet } from '@/components/ui/Sheet';
import { ErrorState } from '@/components/ui/States';
import { kindMeta, type KindMeta } from '@design/kinds';
import { BRAND, FREE_TIER } from '@design/brand';
import { daysUntil, isClosed, resolveDeadlineIso, timeLeftText } from '@/utils/deadline';
import { countryJobsHref } from '@/utils/countryPage';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';
import {
  setAnalyticsContext,
  trackApplyClick,
  trackJobView,
  trackJobViewEngaged,
} from '@/analytics/posthog';
import {
  isDeal,
  isFunding,
  isJob,
  isScholarship,
  isTender,
  jobEmploymentType,
  jobSeniority,
  type OpportunityKind,
  type OpportunitySnapshot,
} from '@/types/snapshot';
import HowToApplySection from '@/components/HowToApplySection';
// Jobs are most of the traffic: their body ships with the page, not as a second request.
import JobBody from '@/components/bodies/JobBody';
import { OpportunitySideChat } from '@/components/OpportunitySideChat';
import { RelatedOpportunities } from '@/components/RelatedOpportunities';
import { JobFitPanel } from '@/components/JobFitPanel';
import { useAuth } from '@/providers/AuthProvider';
import { ApplyPanel } from '@/apply/ApplyPanel';
import { applyCopy } from '@/apply/copy';
import { appliesInSite, isPostListing, startLine } from '@/utils/postListing';

// Bodies are static imports: a lazy body would render a fallback first and
// then shift the page under the server-rendered article (CLS).
import ScholarshipBody from '@/components/bodies/ScholarshipBody';
import TenderBody from '@/components/bodies/TenderBody';
import DealBody from '@/components/bodies/DealBody';
import FundingBody from '@/components/bodies/FundingBody';
import { decodeEntities } from '@/utils/entities';
import { useServerArticle } from '@/ssr/island';
import { promoteSectionHeadings } from '@/utils/html';
import StatsLine from '@/components/StatsLine';
import FlagModal from '@/components/FlagModal';

/**
 * The listing the Pages Function rendered into this page (functions/_lib/
 * detail.ts embeds it as #opportunity-snapshot). Seeding the query with it
 * makes React's first render the same article, with no skeleton swap.
 */
function readEmbeddedSnapshot(slug: string | undefined): OpportunitySnapshot | undefined {
  if (typeof document === 'undefined' || !slug) return undefined;
  const el = document.getElementById('opportunity-snapshot');
  if (!el?.textContent) return undefined;
  try {
    const snap = JSON.parse(el.textContent) as OpportunitySnapshot;
    return snap && (snap.slug === slug || snap.id === slug) ? snap : undefined;
  } catch {
    return undefined;
  }
}

export default function OpportunityDetail() {
  const { lang, t } = useI18n();
  const { hasSession } = useAuth();
  const autoApplyDone = useRef(false);
  const serverArticle = useServerArticle();

  const route = (() => {
    if (typeof window === 'undefined') return null;
    const m = window.location.pathname.match(/^\/([^/]+)\/([^/]+)\/?$/);
    if (!m) return null;
    return { prefix: m[1]!, slug: decodeURIComponent(m[2]!) };
  })();

  const embedded = readEmbeddedSnapshot(route?.slug);
  const q = useQuery({
    queryKey: ['snapshot', route?.prefix, route?.slug, lang],
    queryFn: () => fetchSnapshot(route!.slug),
    enabled: !!route,
    staleTime: 5 * 60_000,
    initialData: embedded,
    initialDataUpdatedAt: embedded ? Date.now() : undefined,
  });

  const mountedAtRef = useRef<number>(
    typeof performance !== 'undefined' ? performance.now() : Date.now()
  );

  // Older sign-in-to-apply links (?apply=1, from before the apply link went
  // straight out): open the employer URL once for signed-in users.
  useEffect(() => {
    const snap = q.data;
    const applyUrl = safeExternalUrl(snap?.apply_url);
    if (!hasSession || !snap || !applyUrl || autoApplyDone.current || appliesInSite(snap)) return;
    if (applyState(snap).expired) return; // a closed listing opens nothing
    if (typeof window === 'undefined') return;
    const params = new URLSearchParams(window.location.search);
    if (params.get('apply') !== '1') return;
    autoApplyDone.current = true;
    trackApplyClick({
      canonical_job_id: snap.id,
      slug: snap.slug,
      company: snap.issuing_entity,
      apply_url: snap.apply_url ?? '',
      dwell_ms: 0,
    });
    pingApply(snap.slug);
    window.open(applyUrl, '_blank', 'noopener,noreferrer');
    params.delete('apply');
    const clean =
      window.location.pathname +
      (params.toString() ? `?${params.toString()}` : '') +
      window.location.hash;
    window.history.replaceState({}, '', clean);
  }, [hasSession, q.data]);

  useEffect(() => {
    if (!q.data) return;
    const snap = q.data;
    setAnalyticsContext('canonical_job_id', snap.id);
    setAnalyticsContext('slug', snap.slug);
    setAnalyticsContext('kind', snap.kind);
    setAnalyticsContext('ui_language', lang);

    trackJobView({
      canonical_job_id: snap.id,
      slug: snap.slug,
      category: snap.categories?.[0],
      company: snap.issuing_entity,
      country: snap.anchor_location?.country,
      ui_language: lang,
      referrer: typeof document !== 'undefined' ? document.referrer : '',
    });

    void pingJobView(snap.slug);

    const engagedAt = setTimeout(() => {
      const dwell = Math.round(
        (typeof performance !== 'undefined' ? performance.now() : Date.now()) - mountedAtRef.current
      );
      const doc = typeof document !== 'undefined' ? document.documentElement : null;
      const scrollPct = doc
        ? Math.min(
            100,
            Math.round(((window.scrollY + window.innerHeight) / (doc.scrollHeight || 1)) * 100)
          )
        : 0;
      trackJobViewEngaged({
        canonical_job_id: snap.id,
        slug: snap.slug,
        dwell_ms: dwell,
        scroll_depth_pct: scrollPct,
      });
    }, 10_000);

    return () => clearTimeout(engagedAt);
  }, [q.data, lang]);

  if (serverArticle) {
    // The server's article is on screen (and is the LCP): keep it while the
    // listing loads, enhance it for a job, replace it only when there is
    // something else to show.
    if (q.isLoading) return null;
    if (q.data && q.data.kind === 'job') {
      return (
        <EnhancedJob article={serverArticle} snap={q.data} mountedAtRef={mountedAtRef} t={t} />
      );
    }
  }
  const full = (() => {
    if (!route) return <NotFound kind={undefined} t={t} />;
    if (q.isLoading) return <Skeleton />;
    if (q.isError) return <LoadError onRetry={() => q.refetch()} t={t} />;
    if (!q.data) return <NotFound kind={inferKindFromPrefix(route.prefix)} t={t} />;
    return <FullDetail snap={q.data} mountedAtRef={mountedAtRef} t={t} />;
  })();
  return serverArticle ? <ReplaceArticle article={serverArticle}>{full}</ReplaceArticle> : full;
}

/** A string attribute from the snapshot, trimmed ("" when absent). */
function attrString(snap: OpportunitySnapshot, key: string): string {
  const v = snap.attributes?.[key];
  return typeof v === 'string' ? v.trim() : '';
}

/** The employer passed the ATS verification checks (public listing flag). */
function isVerifiedEmployer(snap: OpportunitySnapshot): boolean {
  return snap.attributes?.employer_verified === true;
}

/** The verified-employer badge; mirrors functions/_lib/job-page.ts. */
function VerifiedEmployerBadge() {
  return (
    <span
      className="tag-brand"
      data-testid="verified-employer-badge"
      title="Stawi CV verified this employer's contact, company website and listing history."
    >
      <span aria-hidden="true">✓</span>Verified employer
    </span>
  );
}

/** The employer's brand block (logo/description/website) under the header. */
function CompanyAbout({ snap }: { snap: OpportunitySnapshot }) {
  const company = decodeEntities(snap.issuing_entity ?? '').trim();
  const description = attrString(snap, 'company_profile');
  const website = safeExternalUrl(attrString(snap, 'company_website'));
  const industry = attrString(snap, 'company_industry');
  const countryCode = attrString(snap, 'company_country');
  const city = attrString(snap, 'company_city');
  const place = [city, countryCode ? countryName(countryCode) : ''].filter(Boolean).join(', ');
  const meta = [industry, place].filter(Boolean).join(' · ');
  if (!company || (!description && !website && !meta)) return null;
  let host = '';
  if (website) {
    try {
      host = new URL(website).hostname.replace(/^www\./, '');
    } catch {
      host = '';
    }
  }
  return (
    <section
      className="mt-6 rounded-leaf border border-muted bg-surface-muted p-4 sm:p-5"
      aria-label="About the company"
      data-testid="about-company"
    >
      <h2 className="text-base font-semibold text-main">About {company}</h2>
      {meta && <p className="mt-1 text-sm text-secondary">{meta}</p>}
      {description && <p className="mt-3 whitespace-pre-line text-main">{description}</p>}
      {website && host && (
        <a
          href={website}
          target="_blank"
          rel="nofollow noopener noreferrer"
          className="link mt-3 inline-block text-sm font-semibold"
        >
          Visit {host}
        </a>
      )}
    </section>
  );
}

function FullDetail({
  snap,
  mountedAtRef,
  t,
}: {
  snap: OpportunitySnapshot;
  mountedAtRef: { current: number };
  t: (k: StringKey, fallback?: string) => string;
}) {
  const meta = kindMeta(snap.kind);
  const actionDeadline = resolveDeadlineIso({
    deadline: snap.deadline,
    expires_at: snap.expires_at,
    attributes: snap.attributes,
  });
  const expired = isClosed(actionDeadline);
  const applyUrl = safeExternalUrl(snap.apply_url);
  // Hire jobs and free posts take applications here (#apply), never outside.
  const inSite = appliesInSite(snap);
  const canApply = !inSite && !!applyUrl && !expired;
  const primaryCategory = snap.categories?.[0];
  const place = placeLabel(
    [snap.anchor_location?.city, snap.anchor_location?.region].filter(Boolean).join(', '),
    snap.anchor_location?.country
  );

  return (
    <div className="container-page min-h-screen pb-32 pt-6 sm:pt-10 lg:pb-10">
      {/* JobPosting JSON-LD is server-rendered (functions/_lib/job-page.ts). */}
      <div className="grid gap-10 lg:grid-cols-[minmax(0,1fr)_22rem] lg:gap-16">
        <article className="min-w-0">
          <Breadcrumbs
            meta={meta}
            country={snap.anchor_location?.country}
            category={primaryCategory}
          />

          {expired && (
            <p className="callout-warn mt-5" role="status">
              {expiredMessage(snap.kind, t)}
            </p>
          )}

          <header className="mt-6">
            {/* An informal ad may name no employer: no "?" tile, no empty name. */}
            {decodeEntities(snap.issuing_entity ?? '').trim() && (
              <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-lg font-semibold text-main">
                <div className="flex items-center gap-3">
                  <IssuingEntityAvatar snap={snap} />
                  <span className="min-w-0 break-words">
                    {decodeEntities(snap.issuing_entity ?? '')}
                  </span>
                </div>
                {isVerifiedEmployer(snap) && <VerifiedEmployerBadge />}
              </div>
            )}
            <h1 className="mt-4 break-words text-4xl [overflow-wrap:anywhere] sm:text-5xl">
              {displayTitle(snap.title)}
            </h1>
            <Facts snap={snap} place={place} />
            <Timeline postedAt={snap.posted_at} deadline={actionDeadline} />
          </header>

          <CompanyAbout snap={snap} />

          {isJob(snap) && <JobBody snap={snap} />}
          {inSite && <ApplyPanel snap={snap} expired={expired} />}
          {isScholarship(snap) && <ScholarshipBody snap={snap} />}
          {isTender(snap) && <TenderBody snap={snap} />}
          {isDeal(snap) && <DealBody snap={snap} />}
          {isFunding(snap) && <FundingBody snap={snap} />}
          <SourceCredit snap={snap} />
          {/* Inside the boundary: nothing renders under a body that is still
                loading, so nothing gets pushed down. */}
          <HowToApplySection
            opportunityId={snap.id}
            slug={snap.slug}
            hasHowToApply={snap.has_how_to_apply}
          />

          <div className="lg:hidden">
            <JobFitPanel
              opportunityId={snap.id}
              title={snap.title}
              description={snap.description}
            />
          </div>

          <RelatedOpportunities snap={snap} />
        </article>

        <aside className="hidden lg:block" aria-label="Apply">
          <div className="sticky top-24 flex flex-col gap-6">
            <ApplyCard
              snap={snap}
              canApply={canApply}
              inSite={inSite && !expired}
              mountedAtRef={mountedAtRef}
              t={t}
            />
            <JobFitPanel
              opportunityId={snap.id}
              title={snap.title}
              description={snap.description}
            />
          </div>
        </aside>
      </div>

      {/* Phone: the apply action is always in reach. */}
      <div className="fixed inset-x-0 bottom-0 z-30 border-t border-muted bg-surface/95 px-4 pb-[calc(0.75rem+env(safe-area-inset-bottom))] pt-3 shadow-sticky backdrop-blur lg:hidden">
        <div className="mx-auto flex max-w-container flex-wrap items-center gap-2">
          <ApplyBarActions
            snap={snap}
            canApply={canApply}
            inSite={inSite && !expired}
            mountedAtRef={mountedAtRef}
            t={t}
          />
        </div>
      </div>
    </div>
  );
}

/**
 * Whether the listing has a safe apply link and has not closed. Hire jobs
 * and free posts are applied to on the page itself (#apply).
 */
function applyState(snap: OpportunitySnapshot): {
  canApply: boolean;
  inSite: boolean;
  expired: boolean;
  /** The deadline it was decided by, if there is one. */
  deadline: string | null;
} {
  const deadline = resolveDeadlineIso({
    deadline: snap.deadline,
    expires_at: snap.expires_at,
    attributes: snap.attributes,
  });
  const expired = isClosed(deadline);
  const inSite = appliesInSite(snap);
  return {
    canApply: !inSite && !!safeExternalUrl(snap.apply_url) && !expired,
    inSite: inSite && !expired,
    expired,
    deadline,
  };
}

/**
 * A slot in the server article (functions/_lib/job-page.ts, data-slot=…):
 * its server content (a plain apply link, or nothing) gives way to a host
 * element the island portals into. Swapped in a layout effect, before the
 * browser paints, so nothing flashes; the rest of the article is untouched.
 */
function useSlot(article: HTMLElement, name: string): HTMLElement {
  const [host] = useState(() => {
    const el = document.createElement('div');
    el.style.display = 'contents';
    return el;
  });
  useLayoutEffect(() => {
    const slot = article.querySelector<HTMLElement>(`[data-slot="${name}"]`);
    if (!slot) return;
    const before = Array.from(slot.childNodes);
    slot.replaceChildren(host);
    return () => slot.replaceChildren(...before);
  }, [article, name, host]);
  return host;
}

/**
 * Job page with the server's article on screen: keep the article (company,
 * heading, facts, description: the LCP) and add only what needs the
 * browser: apply and save actions, the ask sheet, stats, the flag form, how
 * to apply, job fit and related listings. createRoot over the article would
 * replace the heading with an identical new node after the bundle runs,
 * which the browser reports as a new, later LCP.
 */
function EnhancedJob({
  article,
  snap,
  mountedAtRef,
  t,
}: {
  article: HTMLElement;
  snap: OpportunitySnapshot;
  mountedAtRef: { current: number };
  t: (k: StringKey, fallback?: string) => string;
}) {
  const afterDescription = useSlot(article, 'after-description');
  const afterArticle = useSlot(article, 'after-article');
  const applyCard = useSlot(article, 'apply-card');
  const asideExtra = useSlot(article, 'aside-extra');
  const applyBar = useSlot(article, 'apply-bar');
  // The apply panel of a Hire job or free post (the server drew its
  // signed-out state).
  const applySlot = useSlot(article, 'apply');
  // The server counted the days on the UTC calendar: count the reader's.
  const timeline = useSlot(article, 'timeline');
  const { deadline, canApply, inSite, expired } = applyState(snap);

  // DescriptionBody's outline pass, on the server's description in place.
  useLayoutEffect(() => {
    const body = article.querySelector('.prose-job');
    if (body) promoteSectionHeadings(body);
  }, [article]);

  return (
    <>
      {createPortal(<Timeline postedAt={snap.posted_at} deadline={deadline} />, timeline)}
      {createPortal(
        <>
          <StatsLine slug={snap.slug} />
          <FlagModal slug={snap.slug} />
        </>,
        afterDescription
      )}
      {createPortal(
        <>
          <HowToApplySection
            opportunityId={snap.id}
            slug={snap.slug}
            hasHowToApply={snap.has_how_to_apply}
          />
          <div className="lg:hidden">
            <JobFitPanel
              opportunityId={snap.id}
              title={snap.title}
              description={snap.description}
            />
          </div>
          <RelatedOpportunities snap={snap} />
        </>,
        afterArticle
      )}
      {appliesInSite(snap) && createPortal(<ApplyPanel snap={snap} expired={expired} />, applySlot)}
      {createPortal(
        <ApplyCard
          snap={snap}
          canApply={canApply}
          inSite={inSite}
          mountedAtRef={mountedAtRef}
          t={t}
        />,
        applyCard
      )}
      {createPortal(
        <JobFitPanel opportunityId={snap.id} title={snap.title} description={snap.description} />,
        asideExtra
      )}
      {createPortal(
        <ApplyBarActions
          snap={snap}
          canApply={canApply}
          inSite={inSite}
          mountedAtRef={mountedAtRef}
          t={t}
        />,
        applyBar
      )}
    </>
  );
}

/**
 * The server article cannot be kept (another listing type, not found, an
 * error): render the island's own view in the mount in its place.
 */
function ReplaceArticle({ article, children }: { article: HTMLElement; children: ReactNode }) {
  const mount = article.parentElement;
  useLayoutEffect(() => {
    article.hidden = true;
    return () => {
      article.hidden = false;
    };
  }, [article]);
  return mount ? createPortal(children, mount) : null;
}

function ApplyBarActions({
  snap,
  canApply,
  inSite,
  mountedAtRef,
  t,
}: {
  snap: OpportunitySnapshot;
  canApply: boolean;
  /** A Hire job or free post: the action is the apply panel (#apply). */
  inSite: boolean;
  mountedAtRef: { current: number };
  t: (k: StringKey, fallback?: string) => string;
}) {
  const meta = kindMeta(snap.kind);
  return (
    <>
      {canApply ? (
        <ApplyLink
          snap={snap}
          mountedAtRef={mountedAtRef}
          t={t}
          className="btn-primary min-w-0 flex-1 whitespace-normal text-center leading-tight"
        />
      ) : inSite ? (
        <a
          href="#apply"
          className="btn-primary min-w-0 flex-1 whitespace-normal text-center leading-tight"
          data-testid="apply-in-site"
        >
          {applyCopy('cta.apply')}
        </a>
      ) : (
        <a href={`/${meta.path}/`} className="btn-primary flex-1">
          Browse open {meta.label.toLowerCase()}
        </a>
      )}
      <SaveButton snap={snap} compact />
      <AskButton snap={snap} compact />
      {canApply && (
        <ApplySavePrompt snap={snap} className="basis-full text-center text-sm text-secondary" />
      )}
    </>
  );
}

// ---------------------------------------------------------------------------
// Sub-components
// ---------------------------------------------------------------------------

/**
 * The link-out to the employer's or board's listing. Everyone, signed in or
 * not, goes straight there: a real link (new tab), never a sign-in wall. The
 * click is recorded on the way out without holding up the navigation.
 */
function ApplyLink({
  snap,
  mountedAtRef,
  t,
  className = 'btn-primary btn-block btn-lg h-auto whitespace-normal py-3 text-center leading-snug',
}: {
  snap: OpportunitySnapshot;
  mountedAtRef: { current: number };
  t: (k: StringKey, fallback?: string) => string;
  className?: string;
}) {
  const label = applyCtaLabel(snap, t);
  const applyUrl = safeExternalUrl(snap.apply_url);
  if (!applyUrl) return null;

  const record = () => {
    trackApplyClick({
      canonical_job_id: snap.id,
      slug: snap.slug,
      company: snap.issuing_entity,
      apply_url: snap.apply_url ?? '',
      dwell_ms: Math.round(
        (typeof performance !== 'undefined' ? performance.now() : Date.now()) - mountedAtRef.current
      ),
    });
    pingApply(snap.slug);
  };

  return (
    <a
      href={applyUrl}
      target="_blank"
      rel="nofollow noopener noreferrer"
      onClick={record}
      // A middle click opens the listing too.
      onAuxClick={(e) => {
        if (e.button === 1) record();
      }}
      className={className}
      data-testid="apply-button"
    >
      <span className="min-w-0 break-words">{label}</span>
      <span className="sr-only"> (opens in a new tab)</span>
    </a>
  );
}

/**
 * Under a link-out, for a signed-out visitor: applying needs no account, but
 * one keeps track of the applications. The server article draws the same
 * line (functions/_lib/job-page.ts applySavePromptHtml).
 */
function ApplySavePrompt({ snap, className }: { snap: OpportunitySnapshot; className: string }) {
  const { hasSession } = useAuth();
  if (hasSession) return null;
  const back = `/${kindMeta(snap.kind).path}/${snap.slug}/`;
  return (
    <p className={className} data-testid="apply-save-prompt" data-auth="out">
      Save your applications:{' '}
      <a href={`/login/?next=${encodeURIComponent(back)}`} className="link" rel="nofollow">
        create a free account
      </a>
    </p>
  );
}

/** "Apply on brightermonday.co.ke", "Bid on …"; the destination is always named. */
function applyCtaLabel(
  snap: OpportunitySnapshot,
  t: (k: StringKey, fallback?: string) => string
): string {
  const verb = kindMeta(snap.kind).applyVerb;
  const host = applyHost(snap.apply_url);
  return host ? `${verb} on ${host}` : t('cta.applyNow');
}

function expiredMessage(
  kind: OpportunityKind,
  t: (k: StringKey, fallback?: string) => string
): string {
  switch (kind) {
    case 'scholarship':
      return t('expired.scholarship');
    case 'tender':
      return t('expired.tender');
    case 'deal':
      return t('expired.deal');
    case 'funding':
      return t('expired.funding');
    case 'job':
    default:
      return t('expired.job');
  }
}

function inferKindFromPrefix(prefix: string): OpportunityKind | undefined {
  switch (prefix) {
    case 'jobs':
      return 'job';
    case 'scholarships':
      return 'scholarship';
    case 'tenders':
      return 'tender';
    case 'deals':
      return 'deal';
    case 'funding':
      return 'funding';
    default:
      return undefined;
  }
}

function Breadcrumbs({
  meta,
  country,
  category,
}: {
  meta: KindMeta;
  country?: string;
  category?: string;
}) {
  const crumbs: { href?: string; label: string }[] = [
    { href: `/${meta.path}/`, label: meta.label },
  ];
  if (meta.kind === 'job' && country && /^[A-Za-z]{2}$/.test(country)) {
    crumbs.push({ href: countryJobsHref(country), label: countryName(country) });
  }
  if (meta.kind === 'job' && category) {
    crumbs.push({
      href: `/categories/${encodeURIComponent(category)}/`,
      label: categoryLabel(category),
    });
  }
  return (
    <nav aria-label="Breadcrumb" className="text-sm text-secondary">
      <ol className="flex flex-wrap items-center gap-1.5">
        {crumbs.map((c, i) => (
          <li key={c.label} className="flex items-center gap-1.5">
            {i > 0 && <span aria-hidden="true">/</span>}
            <a
              href={c.href}
              className="rounded underline-offset-[3px] hover:text-main hover:underline"
            >
              {c.label}
            </a>
          </li>
        ))}
      </ol>
    </nav>
  );
}

function IssuingEntityAvatar({ snap }: { snap: OpportunitySnapshot }) {
  const logo =
    typeof snap.attributes?.logo_url === 'string' &&
    /^https:\/\//.test(snap.attributes.logo_url.trim())
      ? snap.attributes.logo_url.trim()
      : undefined;
  if (logo) {
    return (
      <img
        src={logo}
        alt=""
        width={48}
        height={48}
        className="h-12 w-12 shrink-0 rounded-leaf-sm border border-muted bg-surface object-contain"
      />
    );
  }
  return (
    <span
      className="grid h-12 w-12 shrink-0 place-items-center rounded-leaf-sm bg-surface-muted text-lg font-bold text-brand-ink"
      aria-hidden="true"
    >
      {monogram(snap.issuing_entity)}
    </span>
  );
}

/** Facts as a definition list: place, job type, level, pay (only what is known). */
function Facts({ snap, place }: { snap: OpportunitySnapshot; place: string }) {
  const period =
    typeof snap.attributes?.salary_period === 'string'
      ? (snap.attributes.salary_period as string)
      : '';
  const money = fmtMoney(snap.amount_min, snap.amount_max, snap.currency, period);
  const facts: [string, string][] = [];
  const where = [place, snap.remote ? 'Remote' : ''].filter(Boolean).join(' · ');
  if (where) facts.push(['Location', where]);
  if (isJob(snap)) {
    const type = employmentTypeLabel(jobEmploymentType(snap));
    if (type) facts.push(['Job type', type]);
    const level = seniorityLabel(jobSeniority(snap));
    if (level) facts.push(['Level', level]);
    facts.push(['Pay', money || 'Not stated']);
    if (isPostListing(snap)) facts.push(['Start', startLine(snap)]);
  } else if (money) {
    facts.push(['Value', money]);
  }
  if (!facts.length) return null;
  return (
    <dl
      className="mt-6 grid grid-cols-2 gap-x-6 gap-y-4 sm:flex sm:flex-wrap sm:gap-x-10"
      data-testid="job-facts"
    >
      {facts.map(([k, v]) => (
        <div key={k} className="min-w-0">
          <dt className="text-sm font-semibold text-secondary">{k}</dt>
          <dd className="mt-0.5 break-words font-semibold text-main">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

/**
 * Posted → closes (Shamba): how much of the window is gone, in words first.
 * Only drawn when both dates are real; otherwise a single line.
 */
function Timeline({ postedAt, deadline }: { postedAt?: string | null; deadline?: string | null }) {
  const now = Date.now();
  const posted = rowDate(null, postedAt, now)?.label;
  if (!deadline) {
    return posted ? <p className="meta mt-6">{posted}</p> : null;
  }
  const left = daysUntil(deadline, now);
  if (left === null) return null;
  const start = postedAt ? Date.parse(postedAt) : NaN;
  const end = Date.parse(deadline);
  const pct =
    Number.isFinite(start) && end > start
      ? Math.min(100, Math.max(2, ((now - start) / (end - start)) * 100))
      : null;
  const leftText = timeLeftText(deadline, now);
  const summary = [posted, leftText, `closes ${shortDate(deadline, now)}`]
    .filter(Boolean)
    .join(', ');
  return (
    <div className="mt-7 max-w-xl" role="group" aria-label={summary}>
      {pct !== null && (
        <div
          className="relative h-2.5 rounded-full bg-surface-muted ring-1 ring-inset ring-muted"
          aria-hidden="true"
        >
          <div
            className="absolute inset-y-0 left-0 rounded-full bg-brand"
            style={{ width: `${pct}%` }}
          />
          <div
            className="absolute -top-[7px] h-6 w-6 -translate-x-1/2 rounded-leaf-sm bg-millet ring-[3px] ring-page"
            style={{ left: `${pct}%` }}
          />
        </div>
      )}
      <div className="mt-3 flex justify-between gap-3 text-sm text-secondary" aria-hidden="true">
        <span>{posted ?? ''}</span>
        <span className={left <= 3 ? 'font-semibold text-warning-ink' : 'font-semibold text-main'}>
          {leftText}
        </span>
        <span>
          Closes <b className="text-main">{shortDate(deadline, now)}</b>
        </span>
      </div>
    </div>
  );
}

function ApplyCard({
  snap,
  canApply,
  inSite,
  mountedAtRef,
  t,
}: {
  snap: OpportunitySnapshot;
  canApply: boolean;
  /** A Hire job or free post: the action is the apply panel (#apply). */
  inSite: boolean;
  mountedAtRef: { current: number };
  t: (k: StringKey, fallback?: string) => string;
}) {
  const meta = kindMeta(snap.kind);
  return (
    <div className="flex flex-col gap-3 rounded-leaf bg-surface-muted p-6">
      {canApply ? (
        <>
          <ApplyLink snap={snap} mountedAtRef={mountedAtRef} t={t} />
          <ApplySavePrompt snap={snap} className="text-sm text-secondary" />
        </>
      ) : inSite ? (
        <a href="#apply" className="btn-primary btn-block btn-lg" data-testid="apply-in-site">
          {applyCopy('cta.apply')}
        </a>
      ) : (
        <a href={`/${meta.path}/`} className="btn-primary btn-block btn-lg">
          Browse open {meta.label.toLowerCase()}
        </a>
      )}
      <div className="flex gap-2">
        <SaveButton snap={snap} />
        <ShareButton title={snap.title} subtitle={snap.issuing_entity} t={t} />
      </div>
      <AskButton snap={snap} />
      <p className="text-sm text-secondary">
        {inSite
          ? applyCopy('card.note', { brand: BRAND.name })
          : `You apply on the ${meta.kind === 'job' ? "employer's" : 'original'} listing. ${BRAND.name} never charges you to apply.`}
      </p>
    </div>
  );
}

function SaveButton({ snap, compact = false }: { snap: OpportunitySnapshot; compact?: boolean }) {
  const { hasSession, login } = useAuth();
  const { push: toast } = useToast();
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const onClick = async () => {
    if (!hasSession) {
      void login();
      return;
    }
    setBusy(true);
    try {
      if (saved) await unstarOpportunity(snap.id);
      else await starOpportunity(snap.id);
      setSaved(!saved);
      toast(saved ? 'Removed from saved' : 'Saved. Find it under Saved.', 'success');
    } catch (err) {
      // 402 saved_jobs_limit: the free plan's cap (ui/data/free_tier.json).
      // starOpportunity turns the 402 into SavedJobsLimitError.
      if (
        err instanceof SavedJobsLimitError ||
        (err instanceof Error && /^API 402\b/.test(err.message))
      ) {
        toast(
          `You've saved ${FREE_TIER.savedJobsLimit} jobs, the free plan's limit. Remove one in Saved, or see plans to save more.`,
          'info'
        );
      } else {
        toast('Could not save just now. Try again.', 'error');
      }
    } finally {
      setBusy(false);
    }
  };
  return (
    <button
      type="button"
      onClick={() => void onClick()}
      aria-pressed={saved}
      disabled={busy}
      aria-label={compact ? (saved ? 'Saved' : 'Save') : undefined}
      className={compact ? 'nav-icon shrink-0 border-[1.5px] border-muted' : 'btn-secondary flex-1'}
    >
      <svg
        className="h-5 w-5"
        viewBox="0 0 24 24"
        fill={saved ? 'currentColor' : 'none'}
        stroke="currentColor"
        strokeWidth="2"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M6 3h12v18l-6-4-6 4z" />
      </svg>
      {!compact && (saved ? 'Saved' : 'Save')}
    </button>
  );
}

function AskButton({ snap, compact = false }: { snap: OpportunitySnapshot; compact?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        aria-haspopup="dialog"
        aria-label={compact ? 'Ask about this job' : undefined}
        className={
          compact ? 'nav-icon shrink-0 border-[1.5px] border-muted' : 'btn-ghost btn-block'
        }
      >
        <svg
          className="h-5 w-5"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12Z" />
        </svg>
        {!compact && 'Ask about this job'}
      </button>
      <Sheet
        open={open}
        onClose={() => setOpen(false)}
        title="Ask about this job"
        className="md:w-[30rem]"
      >
        <div className="-mx-5 -my-4 h-[70vh] md:h-full">
          <OpportunitySideChat snap={snap} />
        </div>
      </Sheet>
    </>
  );
}

function ShareButton({
  title,
  subtitle,
  t,
}: {
  title: string;
  subtitle: string;
  t: (k: StringKey, fallback?: string) => string;
}) {
  const { push: toast } = useToast();
  const canShare = typeof navigator !== 'undefined' && 'share' in navigator;
  async function onClick() {
    const url = window.location.href;
    if (canShare) {
      try {
        await navigator.share({ title, text: `${title}, ${subtitle}`, url });
        return;
      } catch {
        // fall through to clipboard fallback
      }
    }
    try {
      await navigator.clipboard.writeText(url);
      toast('Link copied', 'success');
    } catch {
      // clipboard blocked: noop
    }
  }
  return (
    <button type="button" onClick={() => void onClick()} className="btn-secondary flex-1">
      <svg
        className="h-5 w-5"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M4 12v7a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-7M16 6l-4-4-4 4M12 2v13" />
      </svg>
      {canShare ? t('cta.share') : t('cta.copyLink')}
    </button>
  );
}

/** Same boxes as the loaded page, so nothing jumps when data lands. */
function Skeleton() {
  return (
    <div
      className="container-page min-h-screen pb-32 pt-6 sm:pt-10 lg:pb-10"
      aria-busy="true"
      aria-label="Loading listing"
    >
      <div className="grid gap-10 lg:grid-cols-[minmax(0,1fr)_22rem] lg:gap-16" aria-hidden="true">
        <div>
          <div className="skeleton h-4 w-40" />
          <div className="mt-6 flex items-center gap-3">
            <span className="skeleton h-12 w-12 rounded-leaf-sm" />
            <span className="skeleton h-5 w-40" />
          </div>
          <div className="skeleton mt-4 h-11 w-4/5" />
          <div className="skeleton mt-3 h-11 w-1/2" />
          <div className="mt-6 flex gap-10">
            {[0, 1, 2].map((i) => (
              <div key={i}>
                <div className="skeleton h-3.5 w-16" />
                <div className="skeleton mt-2 h-4 w-24" />
              </div>
            ))}
          </div>
          <div className="mt-10 space-y-3">
            {[100, 92, 96, 70, 88].map((w) => (
              <div key={w} className="skeleton h-4" style={{ width: `${w}%` }} />
            ))}
          </div>
        </div>
        <div className="hidden lg:block">
          <div className="skeleton h-56 rounded-leaf" />
        </div>
      </div>
    </div>
  );
}

function NotFound({
  kind,
  t,
}: {
  kind: OpportunityKind | undefined;
  t: (k: StringKey, fallback?: string) => string;
}) {
  const meta = kindMeta(kind);
  return (
    <div className="container-narrow py-16 sm:py-24">
      <span className="eyebrow">Not found</span>
      <h1 className="mt-4 text-4xl">This {meta.singular} has closed or moved.</h1>
      <p className="lead mt-3">{t('error.listingRemoved')}</p>
      <div className="mt-8 flex flex-wrap gap-3">
        <a href={`/${meta.path}/`} className="btn-primary">
          Browse open {meta.label.toLowerCase()}
        </a>
        <a href="/search/" className="btn-secondary">
          Search
        </a>
      </div>
    </div>
  );
}

function LoadError({
  onRetry,
  t,
}: {
  onRetry: () => void;
  t: (k: StringKey, fallback?: string) => string;
}) {
  return (
    <div className="container-narrow py-16 sm:py-24">
      <ErrorState
        title={t('error.somethingWrong')}
        action={
          <button type="button" onClick={onRetry} className="btn-primary">
            {t('cta.tryAgain')}
          </button>
        }
      >
        {t('error.couldNotLoad')}
      </ErrorState>
    </div>
  );
}

/**
 * The credit a source's terms require (API source_credit): "Source: RemoteOK"
 * with a plain, followed link to the listing on the source's site, shown to
 * every visitor. Mirrors sourceCreditHtml in functions/_lib/job-page.ts.
 */
function SourceCredit({ snap }: { snap: OpportunitySnapshot }) {
  const credit = sourceCredit(snap);
  if (!credit) return null;
  return (
    <p className="mt-8 text-sm text-secondary" data-testid="source-credit">
      Source:{' '}
      <a
        href={credit.url}
        className="font-semibold text-main underline underline-offset-[3px] hover:text-brand-ink"
      >
        {credit.name}
      </a>
    </p>
  );
}
