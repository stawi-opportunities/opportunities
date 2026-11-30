import type { OpportunitySnapshot } from '@/types/snapshot';
import { useI18n } from '@/i18n/I18nProvider';
import FlagModal from '@/components/FlagModal';
import StatsLine from '@/components/StatsLine';
import DescriptionBody from '@/components/common/DescriptionBody';

/**
 * JobBody renders the kind=job-specific portion of an OpportunityDetail
 * page: employment-type / seniority badges, salary, skills, and the
 * sanitized HTML description. Descriptions are stored as HTML
 * (pkg/publish.DescriptionHTML); legacy markdown rows still render via
 * the same path after client-side detection.
 */
export default function JobBody({ snap }: { snap: OpportunitySnapshot }) {
  const { t } = useI18n();

  const skillsRequired = stringArrayAttr(snap, 'skills');
  const skillsNice = stringArrayAttr(snap, 'skills_nice_to_have');

  // Prefer description (HTML stored at normalize); description_html is legacy.
  // || not ??: an empty description_html falls back to the description.
  const descriptionHTML = snap.description_html || snap.description;

  return (
    <>
      {(skillsRequired.length > 0 || skillsNice.length > 0) && (
        <section className="mt-8" aria-labelledby="skills-heading">
          <h2 id="skills-heading" className="sr-only">
            Skills
          </h2>
          {skillsRequired.length > 0 && (
            <>
              <h3 className="text-sm font-semibold text-main">{t('job.skillsRequired')}</h3>
              <ul className="mt-2 flex flex-wrap gap-2">
                {skillsRequired.map((s) => (
                  <li
                    key={s}
                    className="rounded border border-muted bg-surface-muted px-3 py-1 text-sm text-main"
                  >
                    {s}
                  </li>
                ))}
              </ul>
            </>
          )}
          {skillsNice.length > 0 && (
            <>
              <h3 className="mt-4 text-sm font-semibold text-main">{t('job.skillsNiceToHave')}</h3>
              <ul className="mt-2 flex flex-wrap gap-2">
                {skillsNice.map((s) => (
                  <li
                    key={s}
                    className="rounded-full bg-surface-muted px-3 py-1 text-sm text-secondary"
                  >
                    {s}
                  </li>
                ))}
              </ul>
            </>
          )}
        </section>
      )}

      <DescriptionBody html={descriptionHTML} ariaLabel="Job description" />

      <StatsLine slug={snap.slug} />
      <FlagModal slug={snap.slug} />
    </>
  );
}

function stringArrayAttr(snap: OpportunitySnapshot, key: string): string[] {
  const v = snap.attributes?.[key];
  if (!Array.isArray(v)) return [];
  return v.filter((x): x is string => typeof x === 'string');
}
