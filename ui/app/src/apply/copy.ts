/**
 * Copy for applying to a job on Stawi CV (Hire jobs and free job posts).
 * English ships; a Kiswahili catalog drops in as `sw` with the same keys
 * (missing keys fall back to English). Used by the job page island and by
 * the Pages Function that server-renders the panel's first state, so both
 * draw the same words.
 */
const EN = {
  'cta.apply': 'Apply',
  'card.note':
    'You apply here and the employer contacts you through {brand}. {brand} never charges you to apply.',
  'panel.title': 'Apply for this job',
  'panel.lead': 'Apply on Stawi CV. The employer sees your profile and contacts you here.',
  'signin.lead': 'Sign in to apply. It is free.',
  'signin.button': 'Sign in to apply',
  'signin.error': 'Could not start sign-in. Try again in a moment.',
  checking: 'Checking your profile…',
  'onboard.lead':
    'Before you apply, tell us the work you want and where. It takes a minute, then you come back here.',
  'onboard.button': 'Finish your profile',
  // Matches the statement the server stores on the application
  // (ConsentStatementV1 in apps/ats).
  'consent.label':
    'I agree to share my Stawi CV profile and CV with this employer so they can consider me for this job and contact me about it.',
  'consent.error': 'Tick the box to agree before you apply.',
  'note.label': 'A note to the employer',
  'note.hint': 'Why you are a good fit, or when you can start.',
  'note.count': '{n} of {max}',
  'note.long': 'Keep the note under {max} letters.',
  optional: 'optional',
  submit: 'Send application',
  submitting: 'Sending…',
  'done.title': 'Applied',
  'done.lead': 'Applied. The employer will contact you through Stawi CV.',
  'done.already': 'You applied on {date}.',
  'done.alreadyLead': 'The employer will contact you through Stawi CV.',
  'done.mine': 'See my applications',
  'err.closed': 'This job is no longer taking applications.',
  'err.limit': 'You have sent a lot of applications in the last hour. Try again later.',
  'err.signin': 'Your sign-in has expired. Sign in again to apply.',
  'err.unavailable': "Applying isn't available right now. Try again later.",
  'err.generic': 'Something went wrong. Try again.',
  retry: 'Try again',
  'mine.title': 'Applied on Stawi CV',
  'mine.lead': 'Employers contact you through Stawi CV about these.',
  'mine.applied': 'Applied {date}',
  'stage.applied': 'Sent',
  'stage.screen': 'Being looked at',
  'stage.interview': 'Interview',
  'stage.offer': 'Offer',
  'stage.hired': 'Hired',
  'stage.rejected': 'Not selected',
  'stage.withdrawn': 'Withdrawn',
  'post.household': 'Posted by a household',
  'post.business': 'Posted by {name}',
  'safety.lead': 'Never pay to get a job. If someone asks you for money, ',
  'safety.report': 'report this ad',
} as const;

export type ApplyCopyKey = keyof typeof EN;

const CATALOG: Record<string, Partial<Record<ApplyCopyKey, string>>> = { en: EN };

export function applyCopy(
  key: ApplyCopyKey,
  vars?: Record<string, string | number>,
  lang = 'en'
): string {
  const s: string = CATALOG[lang]?.[key] ?? EN[key];
  if (!vars) return s;
  return s.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k]) : m));
}
