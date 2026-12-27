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
  'page.titlePaid': 'Post a job',
  'page.free': 'Your first post is free. No company name needed.',
  'page.paid': 'Pay once for each post. No monthly fee.',
  'page.paidOff':
    'You have used your free post, and paid posts are not available yet. You can still edit and close your posts below.',
  'page.unavailable.title': 'Posting jobs is coming soon',
  'page.unavailable.lead':
    'You will soon be able to post a job here. Until then you can browse jobs.',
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
  'place.townHint': 'The town or neighbourhood the job is in',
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
  'run.monthly': 'Monthly',
  'run.howManyMonths': 'How many months',
  'run.howManyJobs': 'How many jobs',
  'step.less': 'Fewer: {label}',
  'step.more': 'More: {label}',
  'run.days': '{n} days',
  'run.month': '1 month',
  'run.months': '{n} months',
  'business.toggle': 'Posting for a business?',
  'business.name': 'Business name',
  'business.hint': 'For example: Corner Salon. Leave empty for a household.',
  'business.tooLong': 'Keep the business name under 100 letters.',
  optional: 'optional',
  'form.submit': 'Post the job',
  'form.submitPay': 'Post the job and pay {price}',
  'form.payCardUsd': 'Pay by card in US dollars ({price})',
  'form.submitting': 'Posting…',
  'form.toPayment': 'Taking you to payment…',
  'form.save': 'Save changes',
  'form.saving': 'Saving…',
  'form.cancel': 'Cancel',
  'form.fixErrors': 'Check the fields marked in red.',
  'form.review':
    'A moderator checks your first job, and some later ones, before they go live. If yours is checked, we will message you when it is live, or tell you why it was not approved.',
  'form.limits': 'You can post up to {day} jobs a day and keep {open} open at a time.',

  // What a post costs (prices come from the server)
  'cost.free': 'Free',
  'cost.credit': 'Uses 1 of your paid posts',
  'cost.freeNote': 'Your first job post is free for {n} days.',
  'cost.creditNote': 'You have paid for {n} posts of {length}. This uses one.',
  'cost.priceNote': 'You pay once, on our secure checkout. Nothing renews.',
  'cost.aMonth': '{price} a month',
  'cost.cart': 'Total: {posts} jobs × {length}',
  'cost.cartOne': 'Total: 1 job × {length}',
  'cost.rest': 'Post this job now; the other {n} wait for you.',
  'cost.restOne': 'Post this job now; the other one waits for you.',

  // Posts already paid for
  'packs.have': 'Posts you have paid for:',
  'packs.haveItem': '{n} of {length}',

  // Coming back from paying
  'paid.pending': 'Waiting for your payment…',
  'paid.pendingLead': 'This can take a minute. Keep this page open.',
  'paid.slow':
    'Your payment is taking longer than usual. If you paid, your post goes up as soon as it arrives.',
  'paid.check': 'Check again',
  'paid.post': 'Paid — your post is up',
  'paid.postLead': 'You can see it in My job posts below.',
  'paid.pack': 'Your {n} posts are ready to use',
  'paid.one': 'Your paid post is ready to use',
  'paid.packLead': 'Pick the same length when you post, and one is used.',
  'paid.failed': 'The payment did not go through',
  'paid.failedLead': 'You can try again.',
  'paid.retry': 'Try paying again',
  'price.changed': 'The price is {price}',
  'price.changedLead':
    'This page showed {shown}. You have not been charged, and your job is saved.',
  'price.pay': 'Pay {price}',
  'price.later': 'Not now',
  'paid.refunded': 'This payment was refunded',
  'paid.error': 'We could not check your payment. Check your connection and try again.',
  'paid.ok': 'OK',

  // WhatsApp / SMS draft
  'draft.note': 'Filled in from your WhatsApp message — check it and post.',
  'resend.note':
    'We got no answer when you sent this job. Check it and send it again: it will not be posted twice.',
  'resend.drop': 'Start with an empty form',
  'existing.title': 'You already have this job here',
  'existing.lead': '{job}, {town}. {state}.',
  'existing.continue': 'Continue with that one',
  'existing.edit': 'Edit that one',
  'existing.separate': 'Post a separate job',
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
  'err.paidOff': 'Paid posts are not available yet. Your first post is free.',
  'err.notFound': 'We could not find that job post.',
  'err.network': 'We could not reach Stawi. Check your connection and try again.',
  'err.signin': 'Your sign-in has expired. Sign in again.',
  'err.generic': 'Something went wrong. Try again.',

  // Done
  'done.reviewTitle': 'Your job is in review',
  'done.reviewLead':
    'A moderator checks it before it goes live, to keep people safe. We will message you when it is live, or tell you why it was not approved. Once it is live, people looking for this work can apply, and applicants will appear in Stawi CV Hire.',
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
  'state.awaiting_payment': 'Waiting for payment',
  'state.refunded': 'Refunded — taken down',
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
  'mine.free': 'Free post',
  'mine.awaitingNote': 'People cannot see this job yet. It goes up once you pay.',
  'mine.payNow': 'Pay now',
  'mine.refundedNote': 'You got your money back, so this job was taken down.',
  'mine.removedNote': 'Our team took this job down. It may have broken the rules.',
  'mine.view': 'View',
  'mine.edit': 'Edit',
  'mine.close': 'Close',
  'mine.renew': 'Add days',
  'mine.closeConfirm': 'Close this job? People will no longer see it. You cannot open it again.',
  'mine.closeUnpaidConfirm':
    'Close this job? You have not paid for it. If a payment is still going through, it is kept for your next job.',
  'mine.closeYes': 'Yes, close it',
  'mine.keep': 'Keep it',
  'mine.closed': 'Job closed',
  'mine.renewTitle': 'How many more days?',
  'mine.renewYes': 'Add days',
  'mine.renewPay': 'Pay {price}',
  'mine.postNow': 'Put the job up',
  'mine.renewed': 'Days added',
  'mine.renewedEarlier':
    'Your earlier request went through: {added} days were added, not {asked}. To add more, choose again.',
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
