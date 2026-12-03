/**
 * Copy for posting a job and managing the posts.
 * English ships; a Kiswahili catalog drops in as `sw` with the same keys
 * (missing keys fall back to English). `{n}`-style placeholders are filled
 * by postCopy's `vars`.
 */
const EN = {
  // Page
  'page.title': 'Post a job for free',
  'page.lead':
    'Need a house help, a cook, a watchman or a shop attendant? Post the job in two minutes. People looking for work near you apply on Stawi CV, and you pick who to meet.',
  'page.free': 'Free. No company name needed.',
  'page.unavailable.title': 'Posting jobs is coming soon',
  'page.unavailable.lead':
    'You will soon be able to post a job here for free. Until then you can browse jobs.',
  'page.unavailable.browse': 'Browse jobs',
  'page.loading': 'Loading…',
  'page.error': 'We could not load this page. Check your connection and try again.',
  'page.retry': 'Try again',

  // Sign-in gate
  // Neutral until a signed-in probe says posting is on (nothing promised).
  'gate.title': 'Post a job',
  'gate.lead': 'Sign in to continue. Use your phone number or your email address.',
  'gate.signin': 'Sign in',
  'gate.signinError': 'Could not start sign-in. Try again in a moment.',
  'verify.title': 'Confirm your email or phone to post',
  'verify.lead':
    'To post a job, your account needs a confirmed email address or phone number. Sign out and sign in again with your phone number or email address: we send a code to check it is yours.',
  'verify.signout': 'Sign out',
  'verify.after': 'After you sign out, come back to this page and sign in again.',

  // Form
  'form.label': 'Post a job',
  'form.editTitle': 'Change your job post',
  'job.title': 'What job is it?',
  'job.lead': 'Tap one.',
  'job.other': 'Another job',
  'job.otherHint': 'For example: welder, salonist, gardener',
  'job.error': 'Pick the job or type it under "Another job".',
  'job.tooLong': 'Keep the job name under 80 letters.',
  'place.town': 'Town or area',
  'place.townHint': 'For example: Kisumu, Westlands',
  'place.townError': 'Tell people where the job is.',
  'place.country': 'Country',
  'place.countryChoose': 'Choose a country',
  'place.countryError': 'Choose the country the job is in.',
  'pay.title': 'Pay',
  'pay.min': 'From',
  'pay.max': 'To',
  'pay.period': 'Paid per',
  'pay.hint': 'Jobs that show the pay get more calls. Leave empty if you prefer to agree it.',
  'pay.error': 'Pay must be a whole number.',
  'pay.order': '"From" must not be more than "To".',
  'pay.periodError': 'Choose how often you pay.',
  'period.hour': 'Hour',
  'period.day': 'Day',
  'period.week': 'Week',
  'period.month': 'Month',
  'period.job': 'Whole job',
  'desc.title': 'Describe the job',
  'desc.hint':
    'The work, the hours, and anything people should know. Do not write a phone number here.',
  'desc.count': '{n} of {max}',
  'desc.short': 'Write at least {min} letters so people know what the job is.',
  'desc.long': 'Keep it under {max} letters.',
  'desc.leak':
    'Remove phone numbers, emails and links from the description. People apply on Stawi CV and you contact the ones you choose.',
  'start.title': 'When should the person start?',
  'start.asap': 'As soon as possible',
  'start.date': 'On a date',
  'start.pick': 'Start date',
  'start.error': 'Choose a start date from today to 90 days from now.',
  'run.title': 'Show the job for',
  'run.days': '{n} days',
  'business.toggle': 'Posting for a business?',
  'business.name': 'Business name',
  'business.hint': 'For example: Mama Njeri Salon. Leave empty for a household.',
  'business.tooLong': 'Keep the business name under 100 letters.',
  optional: 'optional',
  'form.submit': 'Post the job',
  'form.submitting': 'Posting…',
  'form.save': 'Save changes',
  'form.saving': 'Saving…',
  'form.cancel': 'Cancel',
  'form.fixErrors': 'Check the fields marked in red.',
  'form.review': 'Every new job is checked by our team before it goes live. This is usually quick.',
  'form.limits': 'You can post up to {day} jobs a day and keep {open} open at a time.',

  // WhatsApp / SMS draft
  'draft.note': 'Filled in from your WhatsApp message — check it and post.',
  'draft.loading': 'Opening your message…',
  'draft.phone':
    'Sign in with the phone number you sent the message from to open it. You can also fill in the form below.',
  'draft.gone':
    'This link has expired or was already used. Send the message again, or fill in the form below.',
  'draft.error': 'We could not open your message. Fill in the form below.',
  'gate.leadDraft': 'Sign in with the phone number you sent the message from to see your job.',

  // Server errors
  'err.invalid': 'Something in the job is not right. Check it and try again.',
  'err.verify': 'Confirm your email address or phone number first, then post.',
  'err.limit':
    'You have posted the most jobs allowed for now. Try again tomorrow, or close an old post.',
  'err.siteLimit': 'Too many jobs were posted today. Try again tomorrow.',
  'err.off': 'Posting jobs is not available right now.',
  'err.notFound': 'We could not find that job post.',
  'err.network': 'We could not reach Stawi. Check your connection and try again.',
  'err.signin': 'Your sign-in has expired. Sign in again.',
  'err.generic': 'Something went wrong. Try again.',

  // Done
  'done.reviewTitle': 'Your job is in review',
  'done.reviewLead':
    'We check new jobs to keep people safe. When it is live, people looking for this work can apply. Applicants will appear in Stawi CV Hire and we will let you know.',
  'done.liveTitle': 'Your job is live',
  'done.liveLead':
    'People looking for this work can see it now and apply. Applicants will appear in Stawi CV Hire and we will let you know.',
  'done.applicants': 'See applicants',
  'done.view': 'See your job',
  'done.share': 'Share the link',
  'done.copied': 'Link copied',
  'done.another': 'Post another job',
  'done.mine': 'See my posts',

  // My posts
  'mine.title': 'My job posts',
  'mine.empty': 'You have not posted a job yet.',
  'mine.error': 'We could not load your posts.',
  'state.pending': 'In review',
  'state.in_review': 'In review',
  'state.live': 'Live',
  'state.removed': 'Removed',
  'state.closed': 'Closed',
  'state.expired': 'Expired',
  'mine.expiresIn': 'Ends in {n} days',
  'mine.expiresTomorrow': 'Ends tomorrow',
  'mine.expiresToday': 'Ends today',
  'mine.ended': 'Ended {date}',
  'mine.applicants': 'See applicants',
  'mine.applicantsHint': 'Shortlist people and set up meetings in Stawi CV Hire.',
  'mine.removedNote': 'Our team took this job down. It may have broken the rules.',
  'mine.view': 'View',
  'mine.edit': 'Edit',
  'mine.close': 'Close',
  'mine.renew': 'Renew',
  'mine.closeConfirm': 'Close this job? People will no longer see it. You cannot open it again.',
  'mine.closeYes': 'Yes, close it',
  'mine.keep': 'Keep it',
  'mine.closed': 'Job closed',
  'mine.renewTitle': 'Show the job for longer',
  'mine.renewYes': 'Renew',
  'mine.renewed': 'Job renewed',
  'mine.saved': 'Changes saved. Changed jobs are checked again before they go live.',
} as const;

export type PostCopyKey = keyof typeof EN;

const CATALOG: Record<string, Partial<Record<PostCopyKey, string>>> = { en: EN };

export function postCopy(
  key: PostCopyKey,
  vars?: Record<string, string | number>,
  lang = 'en'
): string {
  const s: string = CATALOG[lang]?.[key] ?? EN[key];
  if (!vars) return s;
  return s.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k]) : m));
}
