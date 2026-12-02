/**
 * Copy for posting a job and for contacting the person who posted one.
 * English ships; a Kiswahili catalog drops in as `sw` with the same keys
 * (missing keys fall back to English). `{n}`-style placeholders are filled
 * by postCopy's `vars`.
 */
const EN = {
  // Page
  'page.title': 'Post a job for free',
  'page.lead':
    'Need a house help, a cook, a watchman or a shop attendant? Post the job in two minutes. People looking for work near you call or WhatsApp you.',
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
  'gate.lead': 'Sign in to continue. Use your phone number if you have one.',
  'gate.signin': 'Sign in',
  'gate.signinError': 'Could not start sign-in. Try again in a moment.',
  'phone.title': 'Sign in with your phone number to post',
  'phone.lead':
    'You signed in with an email address. To post a job, sign out and sign in again with your phone number. We send a code to the phone to check it is yours.',
  'phone.signout': 'Sign out',
  'phone.after': 'After you sign out, come back to this page and sign in with your phone.',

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
    'The work, the hours, and anything people should know. Do not write your number here.',
  'desc.count': '{n} of {max}',
  'desc.short': 'Write at least {min} letters so people know what the job is.',
  'desc.long': 'Keep it under {max} letters.',
  'desc.leak':
    'Remove phone numbers, emails and links from the description. People reach you on the contact number below, after they sign in.',
  'contact.title': 'How should people reach you?',
  'contact.call': 'Call',
  'contact.whatsapp': 'WhatsApp',
  'contact.both': 'Both',
  'contact.phone': 'Your phone number',
  'contact.phoneHint': 'Only people who sign in can see it. It is never shown on the public page.',
  'contact.phoneError': 'Choose the phone number people should use.',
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
  'err.phone': 'Use the phone number you signed in with.',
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
    'We check new jobs to keep people safe. When it is live, people looking for this work can see it and call you.',
  'done.liveTitle': 'Your job is live',
  'done.liveLead': 'People looking for this work can see it now and reach you on {phone}.',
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
  'mine.reveals': '{n} people viewed your number',
  'mine.reveal': '1 person viewed your number',
  'mine.noReveals': 'Nobody has viewed your number yet',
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

  // Contact card on a job page
  'contact.cardTitle': 'Contact the employer',
  'contact.household': 'Posted by a household',
  'contact.business': 'Posted by {name}',
  'contact.signinLead': 'Sign in to see the phone number. It is free.',
  'contact.signin': 'Sign in to see the phone number',
  'contact.show': 'Show phone number',
  'contact.showing': 'Loading the number…',
  'contact.callBtn': 'Call {phone}',
  'contact.waBtn': 'WhatsApp',
  'contact.limit':
    'You have seen the most phone numbers allowed today. Try again tomorrow. This keeps posters safe from spam.',
  'contact.gone': 'This job is no longer taking calls.',
  'contact.error': 'We could not load the number. Try again.',
  'contact.safety': 'Never pay to get a job. If someone asks you for money, ',
  'contact.report': 'report this ad',
  'contact.mention': 'Say you saw the job on Stawi.',
  'fact.start': 'Start',
  'fact.startAsap': 'As soon as possible',
  'fact.pay': 'Pay',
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
