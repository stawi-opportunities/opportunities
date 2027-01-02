// UI string catalog. English is the canonical and only shipped language.
// Keep this flat so missing-key fallbacks are a single lookup.

export type LangCode = 'en';

export const SUPPORTED_LANGS: LangCode[] = ['en'];

export const LANG_LABEL: Record<LangCode, string> = { en: 'English' };

export const RTL_LANGS = new Set<LangCode>();

export interface Strings {
  // ---- Navigation ----
  'nav.jobs': string;
  'nav.findJobs': string;
  'nav.allJobs': string;
  'nav.search': string;
  'nav.about': string;
  'nav.faq': string;
  'nav.pricing': string;
  'nav.signIn': string;
  'nav.language': string;
  'nav.categoriesHint': string;
  'nav.dashboard': string;
  'nav.overview': string;
  'nav.feed': string;
  'nav.matches': string;
  'nav.cv': string;
  'nav.tools': string;
  'nav.saved': string;
  'nav.applications': string;
  'nav.preferences': string;
  'nav.billing': string;
  'nav.settings': string;

  // ---- Call-to-action buttons ----
  'cta.applyNow': string;
  'cta.signInToApply': string;
  'cta.saveJob': string;
  'cta.loadMore': string;
  'cta.subscribe': string;
  'cta.redeemNow': string;
  'cta.submitBid': string;
  'cta.share': string;
  'cta.copyLink': string;
  'cta.browseAll': string;
  'cta.tryAgain': string;
  'cta.apply': string;
  'cta.save': string;
  'cta.saved': string;
  'cta.cancel': string;
  'cta.close': string;
  'cta.dismiss': string;
  'cta.retry': string;
  'card.howToApply': string;
  'card.apply': string;

  // ---- Fit explanation ----
  'fit.whyNow': string;
  'fit.requirementsMet': string;
  'fit.hardBlockers': string;
  'fit.softGaps': string;

  // ---- Job detail ----
  'job.postedOn': string;
  'job.remote': string;
  'job.employmentType': string;
  'job.seniority': string;
  'job.salary': string;
  'job.skillsRequired': string;
  'job.skillsNiceToHave': string;
  'job.translatedNotice': string;
  'job.howToApply': string;
  'job.howToApplyLocked': string;
  'job.howToApplyEmpty': string;
  'howToApply.retry': string;
  'howToApply.ended': string;
  'howToApply.fetchError': string;

  // ---- Deadline labels ----
  'deadline.closes': string;
  'deadline.expires': string;
  'deadline.applyBy': string;
  'deadline.posted': string;
  'deadline.closed': string;
  'deadline.expired': string;
  'deadline.closingSoon': string;

  // ---- Expired messages ----
  'expired.scholarship': string;
  'expired.tender': string;
  'expired.deal': string;
  'expired.funding': string;
  'expired.job': string;

  // ---- Errors & not-found ----
  'error.notFound': string;
  'error.listingRemoved': string;
  'error.somethingWrong': string;
  'error.couldNotLoad': string;
  'error.categoryLoad': string;
  'error.submitFlag': string;
  'error.feedLoad': string;

  // ---- Opportunity kind labels ----
  'kind.job': string;
  'kind.scholarship': string;
  'kind.tender': string;
  'kind.deal': string;
  'kind.funding': string;

  // ---- Common / reusable ----
  'common.home': string;
  'common.categories': string;
  'common.jobs': string;
  'common.loading': string;
  'common.featured': string;

  // ---- Scholarship ----
  'scholarship.minGpa': string;
  'scholarship.eligibleNationalities': string;

  // ---- Tender ----
  'tender.budget': string;
  'tender.bidderEligibility': string;
  'tender.submissionMethod': string;

  // ---- Deal ----
  'deal.percentOff': string;
  'deal.couponCode': string;
  'deal.redeemableIn': string;

  // ---- Funding ----
  'funding.grant': string;
  'funding.orgEligibility': string;
  'funding.targetRegions': string;

  // ---- Search & filters ----
  'search.placeholder': string;
  'search.noResults': string;
  'free.lockedTitle': string;
  'free.lockedTitleOne': string;
  'free.lockedBody': string;
  'free.upgrade': string;
  'deadline.none': string;
  'nav.searchShort': string;
  'search.noResultsFor': string;
  'search.noResultsFiltered': string;
  'search.noResultsHint': string;
  'search.searchAllCountries': string;
  'search.clearFilters': string;
  'search.browseAllJobs': string;
  'search.emptyPrompt': string;
  'search.noJobsYet': string;
  'search.resultsFor': string;
  'search.resultsIn': string;
  'search.resultsForIn': string;
  'search.latestJobs': string;
  'nav.menu': string;
  'nav.closeMenu': string;
  'nav.mainNavigation': string;
  'search.filters': string;
  'search.clearAll': string;
  'search.clear': string;
  'search.showResults': string;
  'search.category': string;
  'search.remote': string;
  'search.hybrid': string;
  'search.onSite': string;
  'search.employmentType': string;
  'search.seniority': string;
  'search.country': string;
  'search.searchPlaceholder': string;
  'search.whatPlaceholder': string;
  'search.wherePlaceholder': string;
  'search.findJobs': string;
  'search.searchButton': string;
  'search.searchJobs': string;
  'search.sort': string;
  'search.sortRelevance': string;
  'search.sortRecent': string;
  'search.sortClosingSoon': string;
  'search.sortQuality': string;
  'search.sortSalary': string;
  'search.uncategorised': string;

  // ---- Flag modal ----
  'flag.trigger': string;
  'flag.title': string;
  'flag.scam': string;
  'flag.expired': string;
  'flag.duplicate': string;
  'flag.spam': string;
  'flag.other': string;
  'flag.thankYou': string;
  'flag.reason': string;
  'flag.details': string;
  'flag.detailsPlaceholder': string;
  'flag.alreadyFlagged': string;
  'flag.signInRequired': string;
  'flag.submitting': string;
  'flag.submitButton': string;

  // ---- Stats ----
  'stats.views': string;
  'stats.applies': string;

  // ---- Locale shard ----
  'locale.showingJobs': string;

  // ---- Category ----
  'category.browseByCategory': string;
  'category.noCategories': string;
  'category.uncategorised': string;
  'category.notFound': string;
  'category.notFoundMessage': string;
  'category.backToAll': string;
  'category.latestRoles': string;
  'category.noRolesOpen': string;
  'category.browseAllJobs': string;
  'category.browseByIndustry': string;
  'category.refineBySector': string;
  'category.discover': string;
  'category.advancedSearch': string;
  'category.findJobs': string;
  'category.opportunityTypes': string;
  'category.chooseKind': string;
  'category.opportunity': string;
  'category.opportunities': string;
  'category.job': string;
  'category.jobs': string;
  'category.emptyTitle': string;
  'category.emptyBody': string;

  // ---- Opportunity card / status ----
  'status.applied': string;
  'status.responded': string;
  'status.interview': string;
  'status.offer': string;
  'status.rejected': string;
  'status.hired': string;
  'card.match': string;
  'card.new': string;
  'card.ended': string;

  // ---- Cascade / feed ----
  'cascade.yourPreferences': string;
  'cascade.outside': string;
  'cascade.worldwide': string;
  'cascade.loadingMore': string;

  // ---- Feed ----
  'feed.all': string;
  'feed.matches': string;
  'feed.starred': string;
  'feed.applied': string;
  'feed.empty': string;
  'feed.tryAllFilter': string;
  'feed.loadError': string;
  'feed.opportunities': string;

  // ---- Dashboard ----
  'dash.title': string;
  'dash.setupIncomplete': string;
  'dash.finishPayment': string;
  'dash.browseJobs': string;
  'dash.viewPlans': string;
  'dash.actionNeeded': string;
  'dash.choosePlan': string;
  'dash.editPreferences': string;
  'dash.paymentReceived': string;
  'dash.paymentFailed': string;
  'dash.paymentWaiting': string;
  'dash.matchPreferences': string;
  'dash.matchPreferencesHint': string;
  'dash.saving': string;
  'dash.preferencesSaved': string;
  'dash.preferencesFailed': string;
  'dash.billing': string;
  'dash.active': string;
  'dash.renewsOn': string;
  'dash.accessUntil': string;
  'dash.onePass': string;
  'dash.monthlySubscription': string;
  'dash.renewalCancelledUntil': string;
  'dash.planPaused': string;
  'dash.planPausedHint': string;
  'dash.pausedSince': string;
  'dash.renewNow': string;
  'dash.renewOpening': string;
  'dash.renewInProgress': string;
  'dash.renewNotReady': string;
  'dash.renewEnded': string;
  'dash.renewFailed': string;
  'dash.renewConfirming': string;
  'dash.renewDone': string;
  'pausedCancel.button': string;
  'pausedCancel.title': string;
  'pausedCancel.body': string;
  'pausedCancel.keep': string;
  'pausedCancel.confirm': string;
  'pausedCancel.success': string;
  'pausedCancel.successBody': string;
  'pausedCancel.error': string;
  'dash.perMonthRenewing': string;
  'dash.buyNextMonth': string;
  'dash.signInTitle': string;
  'dash.signInHint': string;
  'dash.yourAgent': string;
  'dash.agentHint': string;
  'dash.emailAgent': string;
  'dash.scheduleCall': string;
  'dash.paymentPastDue': string;
  'dash.updatePayment': string;
  'dash.subCancelled': string;
  'dash.reactivateHint': string;
  'dash.finishSetup': string;
  'dash.matchingHint': string;
  'dash.openingPayment': string;
  'dash.payPerMonth': string;
  'dash.perMonth': string;
  'dash.statusActive': string;
  'dash.statusPaid': string;
  'dash.statusPastDue': string;
  'dash.statusCancelled': string;
  'dash.emptyFeedTitle': string;
  'dash.emptyFeedHint': string;
  'dash.emptyFeedCompleteProfile': string;
  'dash.emptyFeedSetPreferences': string;
  'dash.emptyFeedBrowseAll': string;
  'dash.celebrationTitle': string;
  'dash.celebrationBody': string;
  'dash.celebrationStep1': string;
  'dash.celebrationStep2': string;
  'dash.celebrationStep3': string;
  'dash.managedStep1': string;
  'dash.managedStep2': string;
  'dash.managedStep3': string;
  'dash.finishPaymentTitle': string;
  'dash.finishPaymentBody': string;
  'dash.finishPaymentCta': string;
  'dash.finishPaymentDismiss': string;
  'dash.celebrationDismiss': string;
  'onboard.profileSaved': string;
  'dash.breadcrumbDashboard': string;

  // ---- Profile completeness ----
  'dash.compTitle': string;
  'dash.compCountries': string;
  'dash.compLanguages': string;
  'dash.compLink': string;

  // ---- Quick actions ----
  'dash.qaBrowseDesc': string;
  'dash.qaSavedDesc': string;
  'dash.qaPrefsDesc': string;
  'dash.qaSettingsDesc': string;
  'dash.statTotal': string;
  'dash.statsError': string;
  'dash.profileCompleteness': string;
  'dash.gettingStarted': string;
  'dash.gsStep1a': string;
  'dash.gsProfile': string;
  'dash.gsStep1b': string;
  'dash.gsStep2a': string;
  'dash.gsPreferences': string;
  'dash.gsStep2b': string;
  'dash.gsBrowse': string;
  'dash.gsStep3b': string;

  // ---- Plan change modal ----

  // ---- Cancel subscription modal ----
  'plan.changeError': string;
  'cancel.title': string;
  'cancel.reason': string;
  'cancel.foundJob': string;
  'cancel.tooExpensive': string;
  'cancel.notEnoughMatches': string;
  'cancel.justPausing': string;
  'cancel.other': string;
  'cancel.foundJobMessage': string;
  'cancel.tooExpensiveHint': string;
  'cancel.pauseHint': string;
  'cancel.confirmTitle': string;
  'cancel.confirmBody': string;
  'cancel.confirmCheckbox': string;
  'cancel.confirmButton': string;
  'cancel.success': string;
  'cancel.renewalTitle': string;
  'cancel.renewalConfirmTitle': string;
  'cancel.renewalConfirmBody': string;
  'cancel.renewalSuccess': string;
  'cancel.renewalSuccessBody': string;

  // ---- Usage chart ----
  'usage.title': string;
  'usage.week': string;
  'usage.delivered': string;
  'usage.queued': string;
  'usage.noData': string;

  // ---- Invoice history ----
  'invoice.title': string;
  'invoice.receiptsTitle': string;
  'invoice.date': string;
  'invoice.amount': string;
  'invoice.status': string;
  'invoice.download': string;
  'invoice.empty': string;

  // ---- Onboarding ----
  'onboard.step': string;
  'onboard.of': string;
  'onboard.aboutYou': string;
  'onboard.yourPreferences': string;
  'onboard.choosePlan': string;
  'onboard.aboutYouHint': string;
  'onboard.preferencesHint': string;
  'onboard.targetJobTitle': string;
  'onboard.targetJobTitlePlaceholder': string;
  'onboard.experienceLevel': string;
  'onboard.entry': string;
  'onboard.junior': string;
  'onboard.mid': string;
  'onboard.senior': string;
  'onboard.lead': string;
  'onboard.executive': string;
  'onboard.jobSearchStatus': string;
  'onboard.activelyLooking': string;
  'onboard.openToOffers': string;
  'onboard.casuallyBrowsing': string;
  'onboard.extraInfo': string;
  'onboard.extraInfoPlaceholder': string;
  'onboard.targetSalary': string;
  'onboard.salaryPlaceholder': string;

  'onboard.uploadCV': string;
  'onboard.chooseFile': string;
  'onboard.cvFormats': string;
  'onboard.readyToUpload': string;
  'onboard.remove': string;
  'onboard.cvPrivacy': string;

  'onboard.regions': string;
  'onboard.anywhere': string;
  'onboard.europe': string;
  'onboard.northAmerica': string;
  'onboard.southAmerica': string;
  'onboard.asia': string;
  'onboard.oceania': string;
  'onboard.timezones': string;
  'onboard.languages': string;
  'onboard.jobType': string;
  'onboard.fullTime': string;
  'onboard.partTime': string;
  'onboard.contract': string;
  'onboard.freelance': string;
  'onboard.internship': string;
  'onboard.country': string;
  'onboard.matchesPerWeek': string;
  'onboard.agreeTermsLabel': string;
  'onboard.agreeTermsAnd': string;
  'onboard.paymentRedirectHint': string;
  'onboard.continueToPayment': string;
  'onboard.continue': string;
  'onboard.back': string;
  'onboard.submitting': string;
  'onboard.openingSignIn': string;
  'onboard.draftSaveWarning': string;
  'onboard.validationJobTitle': string;
  'onboard.validationCVOrInfo': string;
  'onboard.validationCV': string;
  'onboard.validationCVSize': string;
  'onboard.validationCVFormat': string;
  'onboard.validationRegion': string;
  'onboard.validationCountry': string;
  'onboard.validationLanguage': string;
  'onboard.validationJobType': string;
  'onboard.validationTerms': string;
  'onboard.cvDropHere': string;
  'onboard.cvDragPrompt': string;
  'onboard.skipPreferences': string;
  'onboard.skipPreferencesHint': string;
  'onboard.features': string;
  'onboard.showLess': string;

  // ---- CTA ----
  'cta.twoMinutes': string;
  'cta.twoMinutesHint': string;
  'cta.getStarted': string;

  // ---- Home live sample ----
  'home.sampleTitle': string;
  'home.sampleSubtitle': string;
  'home.filterAll': string;
  'home.filterRemote': string;
  'home.filterOnsite': string;
  'home.browseAll': string;
  'home.loading': string;
  'home.statsLabel': string;
  'home.statsJobs': string;
  'home.statsCompanies': string;
  'home.statsCountries': string;

  // ---- Common ----
  'common.comingSoon': string;

  // ---- Settings ----
  'settings.title': string;
  'settings.sectionProfile': string;
  'settings.sectionNotifications': string;
  'settings.sectionEmail': string;
  'settings.sectionPrivacy': string;
  'settings.sectionSecurity': string;
  'settings.sectionAccount': string;
  'settings.sectionLanguage': string;
  'settings.sectionTheme': string;
  'settings.sectionSubscription': string;
  'settings.sectionPayments': string;
  'settings.sectionJobSearch': string;
  'settings.jobSearch': string;
  'settings.jobSearchDescription': string;
  'settings.jobSearchLoadError': string;
  'settings.activeJobLimit': string;
  'settings.activeJobLimitHint': string;
  'settings.activeJobLimitHintOne': string;
  'settings.activeJobLimitRange': string;
  'settings.activeJobLimitSavingNote': string;
  'settings.activeJobsUsage': string;
  'settings.activeJobsAtLimit': string;
  'settings.activeJobsOverLimit': string;
  'settings.saveJobSearch': string;
  'settings.jobSearchSaved': string;
  'settings.jobSearchFailed': string;
  'settings.profile': string;
  'settings.name': string;
  'settings.email': string;
  'settings.phone': string;
  'settings.currentTitle': string;
  'settings.cv': string;
  'settings.cvUploaded': string;
  'settings.cvUploadNew': string;
  'settings.saveProfile': string;
  'settings.profileSaved': string;
  'settings.profileFailed': string;
  'settings.managedByIdp': string;
  'settings.notifications': string;
  'settings.emailDigest': string;
  'settings.emailDigestHint': string;
  'settings.twiceDaily': string;
  'settings.daily': string;
  'settings.weekly': string;
  'settings.off': string;
  'settings.matchAlerts': string;
  'settings.matchAlertsHint': string;
  'settings.weeklySummary': string;
  'settings.weeklySummaryHint': string;
  'settings.marketingEmails': string;
  'settings.marketingEmailsHint': string;
  'settings.saveNotifications': string;
  'settings.notificationsSaved': string;
  'settings.notificationsFailed': string;
  'settings.phoneMessages': string;
  'settings.phoneMessagesHint': string;
  'settings.whatsapp': string;
  'settings.whatsappHint': string;
  'settings.sms': string;
  'settings.smsHint': string;
  'settings.phoneNotChosen': string;
  'settings.phoneEmailOnly': string;
  'settings.comingSoon': string;
  'settings.phoneComingSoon': string;
  'settings.channelComingSoonHint': string;
  'settings.security': string;
  'settings.changePassword': string;
  'settings.currentPassword': string;
  'settings.newPassword': string;
  'settings.confirmPassword': string;
  'settings.passwordChanged': string;
  'settings.passwordMismatch': string;
  'settings.passwordWeak': string;
  'settings.passwordSame': string;
  'settings.twoFactor': string;
  'settings.twoFactorDisabled': string;
  'settings.enable2FA': string;
  'settings.activeSessions': string;
  'settings.revokeSession': string;
  'settings.noSessions': string;
  'settings.account': string;
  'settings.deleteAccount': string;
  'settings.dataExport': string;
  'settings.dataControls': string;
  'settings.language': string;
  'settings.uiLanguage': string;
  'settings.workingLanguages': string;
  'settings.country': string;
  'settings.theme': string;
  'settings.themeLight': string;
  'settings.themeDark': string;
  'settings.themeSystem': string;
  'settings.themeComingSoon': string;

  // ---- Footer ----
  'footer.jobSeekers': string;
  'footer.browseJobs': string;
  'footer.findJobs': string;
  'footer.categories': string;
  'footer.advancedSearch': string;
  'footer.company': string;
  'footer.about': string;
  'footer.faq': string;
  'footer.pricing': string;
  'footer.contact': string;
  'footer.legal': string;
  'footer.termsOfService': string;
  'footer.privacyPolicy': string;
  'footer.privacy': string;
  'footer.terms': string;
  'footer.rights': string;
  'footer.madeBy': string;
  'footer.explore': string;
  'footer.jobs': string;
  'footer.scholarships': string;
  'footer.tenders': string;
  'footer.deals': string;
  'footer.funding': string;
  'settings.sessionManagementUnavailable': string;

  // ---- My work (portfolio) ----
  'portfolio.tab': string;
  'portfolio.tabHint': string;
  'portfolio.title': string;
  'portfolio.intro': string;
  'portfolio.privacy': string;
  'portfolio.loading': string;
  'portfolio.loadErrorTitle': string;
  'portfolio.loadErrorBody': string;
  'portfolio.photos.title': string;
  'portfolio.photos.count': string;
  'portfolio.photos.add': string;
  'portfolio.photos.addHint': string;
  'portfolio.photos.uploading': string;
  'portfolio.photos.uploadingMany': string;
  'portfolio.photos.added': string;
  'portfolio.photos.empty': string;
  'portfolio.photos.full': string;
  'portfolio.photos.alt': string;
  'portfolio.photos.caption': string;
  'portfolio.photos.captionPlaceholder': string;
  'portfolio.photos.open': string;
  'portfolio.photos.moveEarlier': string;
  'portfolio.photos.moveLater': string;
  'portfolio.photos.remove': string;
  'portfolio.photos.removeLabel': string;
  'portfolio.photos.removeTitle': string;
  'portfolio.photos.removeBody': string;
  'portfolio.photos.removeConfirm': string;
  'portfolio.photos.removed': string;
  'portfolio.photos.removeFailed': string;
  'portfolio.photos.viewTitle': string;
  'portfolio.photos.broken': string;
  'portfolio.work.title': string;
  'portfolio.work.intro': string;
  'portfolio.work.empty': string;
  'portfolio.work.add': string;
  'portfolio.work.entry': string;
  'portfolio.work.what': string;
  'portfolio.work.whatPlaceholder': string;
  'portfolio.work.where': string;
  'portfolio.work.wherePlaceholder': string;
  'portfolio.work.when': string;
  'portfolio.work.whenPlaceholder': string;
  'portfolio.work.description': string;
  'portfolio.work.descriptionPlaceholder': string;
  'portfolio.work.remove': string;
  'portfolio.work.errTitle': string;
  'portfolio.work.full': string;
  'portfolio.links.title': string;
  'portfolio.links.intro': string;
  'portfolio.links.empty': string;
  'portfolio.links.add': string;
  'portfolio.links.entry': string;
  'portfolio.links.url': string;
  'portfolio.links.urlPlaceholder': string;
  'portfolio.links.label': string;
  'portfolio.links.labelPlaceholder': string;
  'portfolio.links.remove': string;
  'portfolio.links.full': string;
  'portfolio.link.errEmpty': string;
  'portfolio.link.errTooLong': string;
  'portfolio.link.errScheme': string;
  'portfolio.link.errInvalid': string;
  'portfolio.link.errCredentials': string;
  'portfolio.save': string;
  'portfolio.saving': string;
  'portfolio.saved': string;
  'portfolio.unsaved': string;
  'portfolio.fixErrors': string;
  'portfolio.charsLeft': string;
  'portfolio.err.type': string;
  'portfolio.err.tooLarge': string;
  'portfolio.err.empty': string;
  'portfolio.err.invalidImage': string;
  'portfolio.err.photoLimit': string;
  'portfolio.err.rateLimited': string;
  'portfolio.err.storage': string;
  'portfolio.err.invalidLink': string;
  'portfolio.err.tooManyLinks': string;
  'portfolio.err.tooManyWork': string;
  'portfolio.err.invalidWork': string;
  'portfolio.err.unknownPhoto': string;
  'portfolio.err.signIn': string;
  'portfolio.err.network': string;
  'portfolio.err.generic': string;
}

const en: Strings = {
  'nav.jobs': 'Jobs',
  'nav.findJobs': 'Find Jobs',
  'nav.allJobs': 'All Jobs',
  'nav.search': 'Advanced search',
  'nav.about': 'About',
  'nav.faq': 'FAQ',
  'nav.pricing': 'Pricing',
  'nav.signIn': 'Sign in',
  'nav.language': 'Language',
  'nav.categoriesHint': 'Categories load once jobs are indexed.',
  'nav.dashboard': 'Dashboard',
  'nav.overview': 'Overview',
  'nav.feed': 'Feed',
  'nav.matches': 'Matches',
  'nav.cv': 'CV',
  'nav.tools': 'Tools',
  'nav.saved': 'Saved',
  'nav.applications': 'Applications',
  'nav.preferences': 'Preferences',
  'nav.billing': 'Billing',
  'nav.settings': 'Settings',

  'cta.applyNow': 'Apply now',
  // Kept for legacy copy; product CTAs use Apply / Chat and redirect to sign-in.
  'cta.signInToApply': 'Apply',
  'cta.saveJob': 'Save job',
  'cta.loadMore': 'Load more',
  'cta.subscribe': 'Subscribe',
  'cta.redeemNow': 'Redeem now',
  'cta.submitBid': 'Submit bid',
  'cta.share': 'Share',
  'cta.copyLink': 'Copy link',
  'cta.browseAll': 'Browse all',
  'cta.tryAgain': 'Try again',
  'cta.apply': 'Apply',
  'cta.save': 'Save',
  'cta.saved': 'Saved',
  'cta.cancel': 'Cancel',
  'cta.close': 'Close',
  'cta.dismiss': 'Dismiss',
  'cta.retry': 'Retry',
  'card.howToApply': 'How to apply',
  'card.apply': 'Apply externally',

  'fit.whyNow': 'Why you are seeing this',
  'fit.requirementsMet': 'Requirements matched',
  'fit.hardBlockers': 'Must-have blockers',
  'fit.softGaps': 'Soft gaps to check',
  'cta.twoMinutes': 'Two minutes to set up.',
  'cta.twoMinutesHint': 'Upload your CV, tell us what you want, we take it from there.',
  'cta.getStarted': 'Get started',

  'home.sampleTitle': 'Fresh opportunities',
  'home.sampleSubtitle': 'A live sample of real roles — browse before you sign in.',
  'home.filterAll': 'All',
  'home.filterRemote': 'Remote',
  'home.filterOnsite': 'On-site',
  'home.browseAll': 'Browse all jobs',
  'home.loading': 'Loading fresh roles…',
  'home.statsLabel': 'Live today',
  'home.statsJobs': 'open opportunities',
  'home.statsCompanies': 'companies hiring',
  'home.statsCountries': 'countries covered',

  'common.comingSoon': 'Coming soon',

  'job.postedOn': 'Posted',
  'job.remote': 'Remote',
  'job.employmentType': 'Employment type',
  'job.seniority': 'Seniority',
  'job.salary': 'Salary',
  'job.skillsRequired': 'Required skills',
  'job.skillsNiceToHave': 'Nice to have',
  'job.translatedNotice': 'Automatically translated from the original posting.',
  'job.howToApply': 'How to apply',
  'job.howToApplyLocked':
    'This advert has its own steps to apply. Members see them here: the email steps, contacts and portal notes, so the application is not rejected for missing them.',
  'job.howToApplyEmpty': 'No extra application steps on file — use the Apply button above.',
  'howToApply.retry': 'Retry',
  'howToApply.ended': 'This has ended and no longer takes applications.',
  'howToApply.fetchError': 'Failed to load application instructions.',

  'deadline.closes': 'Closes',
  'deadline.expires': 'Expires',
  'deadline.applyBy': 'Apply by',
  'deadline.posted': 'Posted',
  'deadline.closed': 'Expired',
  'deadline.expired': 'Expired',
  'deadline.closingSoon': 'Closing soon',

  'expired.scholarship': 'This scholarship is no longer accepting applications.',
  'expired.tender': "This tender's submission window has closed.",
  'expired.deal': 'This deal has expired.',
  'expired.funding': 'This funding opportunity is closed.',
  'expired.job': 'This job is no longer accepting applications.',

  'error.notFound': 'not found',
  'error.listingRemoved': 'This listing has been removed or has expired.',
  'error.somethingWrong': 'Something went wrong',
  'error.couldNotLoad': "We couldn't load this listing right now.",
  'error.categoryLoad': "We couldn't load this category.",
  'error.submitFlag': 'Could not submit flag:',
  'error.feedLoad': 'Failed to load feed.',

  'kind.job': 'Jobs',
  'kind.scholarship': 'Scholarships',
  'kind.tender': 'Tenders',
  'kind.deal': 'Deals',
  'kind.funding': 'Funding',

  'common.home': 'Home',
  'common.categories': 'Categories',
  'common.jobs': 'jobs',
  'common.loading': 'Loading…',
  'common.featured': 'Featured',

  'scholarship.minGpa': 'Minimum GPA',
  'scholarship.eligibleNationalities': 'Eligible nationalities',

  'tender.budget': 'Budget',
  'tender.bidderEligibility': 'Bidder eligibility',
  'tender.submissionMethod': 'Submission method',

  'deal.percentOff': '% off',
  'deal.couponCode': 'Coupon code',
  'deal.redeemableIn': 'Redeemable in',

  'funding.grant': 'Grant',
  'funding.orgEligibility': 'Organisation eligibility',
  'funding.targetRegions': 'Target regions',

  'search.placeholder': 'Search roles, companies, skills…',
  'search.noResults': 'No jobs matched your search.',
  'free.lockedTitle': '{n} more matches are waiting',
  'free.lockedTitleOne': '1 more match is waiting',
  'free.lockedBody':
    'Free shows your top matches. Starter unlocks every one, with a fit score and the steps to apply, and alerts you the day new matches appear instead of 2 days later.',
  'free.upgrade': 'See plans and upgrade',
  'deadline.none': 'No deadline listed',
  'nav.searchShort': 'Search',
  'search.noResultsFor': 'No jobs match “{q}”.',
  'search.noResultsFiltered': 'No jobs match these filters.',
  'search.noResultsHint': 'Try a different keyword or spelling, or widen your filters.',
  'search.searchAllCountries': 'Search all countries',
  'search.clearFilters': 'Clear filters',
  'search.browseAllJobs': 'Browse all jobs',
  'search.emptyPrompt': 'Search by job title, skill or company, or browse the latest jobs below.',
  'search.noJobsYet': 'No jobs are listed right now. Check back soon.',
  'search.resultsFor': 'Results for “{q}”',
  'search.resultsIn': 'Jobs in {country}',
  'search.resultsForIn': 'Results for “{q}” in {country}',
  'search.latestJobs': 'Latest jobs',
  'nav.menu': 'Menu',
  'nav.closeMenu': 'Close menu',
  'nav.mainNavigation': 'Main',
  'search.filters': 'Filters',
  'search.clearAll': 'Clear all',
  'search.clear': 'Clear',
  'search.showResults': 'Show results',
  'search.category': 'Category',
  'search.remote': 'Remote',
  'search.hybrid': 'Hybrid',
  'search.onSite': 'On-site',
  'search.employmentType': 'Employment type',
  'search.seniority': 'Seniority',
  'search.country': 'Country',
  'search.searchPlaceholder': 'Job title, company, skill, location…',
  'search.whatPlaceholder': 'Job title, company, skill, location…',
  'search.wherePlaceholder': 'City, country, or remote',
  'search.findJobs': 'Find jobs',
  'search.searchButton': 'Search',
  'search.searchJobs': 'Search jobs',
  'search.sort': 'Sort',
  'search.sortRelevance': 'Relevance',
  'search.sortRecent': 'Most recent',
  'search.sortClosingSoon': 'Closing soon',
  'search.sortQuality': 'Highest quality',
  'search.sortSalary': 'Salary: high to low',
  'search.uncategorised': '(uncategorised)',

  'flag.trigger': 'Flag this listing',
  'flag.title': 'Flag this listing',
  'flag.scam': 'Scam or phishing',
  'flag.expired': 'Expired or filled',
  'flag.duplicate': 'Duplicate listing',
  'flag.spam': 'Spam or low-quality',
  'flag.other': 'Other',
  'flag.thankYou': 'Thanks — your report has been recorded and will be reviewed by our moderators.',
  'flag.reason': 'Reason',
  'flag.details': 'Details',
  'flag.detailsPlaceholder': 'What looks wrong about this listing?',
  'flag.alreadyFlagged': "You've already flagged this listing — thanks for keeping the site clean.",
  'flag.signInRequired': 'You need to be signed in to flag a listing.',
  'flag.submitting': 'Submitting…',
  'flag.submitButton': 'Submit flag',

  'stats.views': 'views',
  'stats.applies': 'applies',

  'locale.showingJobs': 'Showing {country} jobs{langs}.',

  'category.browseByCategory': 'Browse by category',
  'category.noCategories': 'No categories yet.',
  'category.uncategorised': 'Uncategorised',
  'category.notFound': 'Category not found',
  'category.notFoundMessage': "That category doesn't exist (yet).",
  'category.backToAll': 'Back to all categories',
  'category.latestRoles':
    'Latest roles in {category} — filtered by category and sorted by recency.',
  'category.noRolesOpen': 'No {category} roles are open right now.',
  'category.browseAllJobs': 'Browse all jobs →',
  'category.browseByIndustry': 'Browse by industry',
  'category.refineBySector': 'Refine your search by sector or field.',
  'category.discover': 'Browse job categories and industries. Search free — no account required.',
  'category.advancedSearch': 'Advanced search',
  'category.findJobs': 'Find jobs',
  'category.opportunityTypes': 'Opportunity types',
  'category.chooseKind': 'Choose the kind of opportunity you are looking for.',
  'category.opportunity': 'opportunity',
  'category.opportunities': 'opportunities',
  'category.job': 'job',
  'category.jobs': 'jobs',
  'category.emptyTitle': 'Categories loading soon',
  'category.emptyBody': 'In the meantime, search jobs by title and location.',

  'status.applied': 'Applied',
  'status.responded': 'They replied',
  'status.interview': 'Interview scheduled',
  'status.offer': 'Offer received',
  'status.rejected': 'Not chosen',
  'status.hired': 'Got the job',
  'card.match': '% match',
  'card.new': 'New',
  'card.ended': 'Ended',

  'cascade.yourPreferences': 'Your preferences',
  'cascade.outside': 'Outside {country}',
  'cascade.worldwide': 'Worldwide',
  'cascade.loadingMore': 'Loading more…',

  'feed.all': 'All',
  'feed.matches': 'Matches',
  'feed.starred': 'Starred',
  'feed.applied': 'Applied',
  'feed.empty': 'Nothing to show here yet.',
  'feed.tryAllFilter': "Try the 'All' filter.",
  'feed.loadError': "Couldn't load your opportunities.",
  'feed.opportunities': 'opportunities',

  'onboard.step': 'Step',
  'onboard.of': 'of',
  'onboard.aboutYou': 'About you',
  'onboard.yourPreferences': 'Your preferences',
  'onboard.choosePlan': 'Choose your plan',
  'onboard.aboutYouHint':
    "Tell us what you're looking for so we can surface the most relevant roles.",
  'onboard.preferencesHint': "We'll filter out roles that don't match your location and timezone.",
  'onboard.targetJobTitle': 'Target job title',
  'onboard.targetJobTitlePlaceholder': 'e.g. Senior Software Engineer',
  'onboard.experienceLevel': 'Experience level',
  'onboard.entry': 'Entry (0–2 years)',
  'onboard.junior': 'Junior (2–4 years)',
  'onboard.mid': 'Mid-level (4–6 years)',
  'onboard.senior': 'Senior (6–10 years)',
  'onboard.lead': 'Lead (10+ years)',
  'onboard.executive': 'Executive',
  'onboard.jobSearchStatus': 'Job search status',
  'onboard.activelyLooking': 'Actively looking',
  'onboard.openToOffers': 'Open to offers',
  'onboard.casuallyBrowsing': 'Casually browsing',
  'onboard.extraInfo': 'Additional information',
  'onboard.extraInfoPlaceholder':
    'Anything else you want us to know — certifications, visa status, notice period, etc.',
  'onboard.salaryPlaceholder': 'Annual amount',
  'onboard.targetSalary': 'Target salary',
  'onboard.uploadCV': 'Upload your CV',
  'onboard.chooseFile': 'Choose file',
  'onboard.cvFormats': 'PDF, DOCX, RTF, or TXT · up to 10 MB',
  'onboard.readyToUpload': 'ready to upload',
  'onboard.remove': 'Remove',
  'onboard.cvPrivacy':
    "Your CV is used to match you with relevant jobs. It's never shared with employers without your action.",
  'onboard.regions': "Regions you're able to work in",
  'onboard.anywhere': 'Anywhere',
  'onboard.europe': 'Europe',
  'onboard.northAmerica': 'North America',
  'onboard.southAmerica': 'South America',
  'onboard.asia': 'Asia',
  'onboard.oceania': 'Oceania',
  'onboard.timezones': 'Preferred time zones',
  'onboard.languages': 'Languages you work in',
  'onboard.jobType': 'Job type',
  'onboard.fullTime': 'Full-time',
  'onboard.partTime': 'Part-time',
  'onboard.contract': 'Contract',
  'onboard.freelance': 'Freelance',
  'onboard.internship': 'Internship',
  'onboard.country': 'Country',
  'onboard.matchesPerWeek': 'Up to {count} matches per week',
  'onboard.agreeTermsLabel': 'I agree to the',
  'onboard.agreeTermsAnd': 'and',
  'onboard.paymentRedirectHint':
    "You'll be redirected to our payment partner to complete the subscription. Cancel any time from your dashboard.",
  'onboard.continueToPayment': 'Continue to payment',
  'onboard.continue': 'Continue',
  'onboard.back': 'Back',
  'onboard.submitting': 'Submitting…',
  'onboard.openingSignIn': 'Opening sign-in…',
  'onboard.draftSaveWarning':
    "We couldn't save your progress. Your answers are still here; we'll try again on the next step.",
  'onboard.validationJobTitle': 'Enter a target job title',
  'onboard.validationCVOrInfo': 'Provide a CV or tell us about yourself',
  'onboard.validationCV': 'Upload your CV to continue',
  'onboard.validationCVSize': 'CV must be 10 MB or smaller',
  'onboard.validationCVFormat': 'Upload a PDF, DOCX, RTF, or TXT file',
  'onboard.validationRegion': 'Pick at least one region',
  'onboard.validationCountry': 'Enter your country',
  'onboard.validationLanguage': 'Pick at least one language',
  'onboard.validationJobType': 'Pick at least one job type',
  'onboard.validationTerms': 'Please agree to the Terms before finishing',
  'onboard.cvDropHere': 'Drop your CV here',
  'onboard.cvDragPrompt': 'Drag & drop your CV here, or click to browse',
  'onboard.skipPreferences': "Skip for now — I'll set this up later",
  'onboard.skipPreferencesHint': 'You can always configure these later from your dashboard',
  'onboard.features': 'features',
  'onboard.showLess': 'Show less',

  'dash.title': 'Your dashboard',
  'dash.setupIncomplete': 'Setup incomplete',
  'dash.finishPayment': 'Finish payment to unlock matching.',
  'dash.browseJobs': 'Browse jobs',
  'dash.viewPlans': 'View plans',
  'dash.actionNeeded': 'Action needed',
  'dash.choosePlan': 'Choose a plan',
  'dash.editPreferences': 'Edit preferences',
  'dash.paymentReceived': 'Payment received — your subscription is now active.',
  'dash.paymentFailed': "Payment didn't complete.",
  'dash.paymentWaiting':
    'Waiting for your payment provider to confirm — this usually takes under a minute.',
  'dash.matchPreferences': 'Match preferences',
  'dash.matchPreferencesHint':
    "Opt into the kinds of opportunities you want matched. We'll only run matchers for kinds you've configured.",
  'dash.saving': 'Saving…',
  'dash.preferencesSaved': 'Preferences saved.',
  'dash.preferencesFailed': "Couldn't save preferences.",
  'dash.billing': 'Billing',
  'dash.active': 'Active',
  'dash.renewsOn': 'Renews on',
  'dash.accessUntil': 'Access until',
  'dash.onePass': 'one-month pass',
  'dash.monthlySubscription': 'Monthly subscription',
  'dash.renewalCancelledUntil': 'Renewal cancelled. Access until',
  'dash.planPaused': 'Your plan is paused — renew to continue',
  'dash.planPausedHint':
    'Your month ended without a renewal, so you are on the free plan for now. Renew and your plan is back at once, for a full month from the day you pay. To choose another plan, cancel this one first in Settings → Subscription.',
  'dash.pausedSince': 'Paused since',
  'dash.renewNow': 'Renew',
  'dash.renewOpening': 'Opening payment…',
  'dash.renewInProgress':
    'A payment request for your renewal is waiting. Approve it on your phone, or try again in a few minutes.',
  'dash.renewNotReady': 'Your renewal is not ready to pay yet. Try again in a few minutes.',
  'dash.renewEnded': 'This plan has ended. Choose a plan to subscribe again.',
  'dash.renewFailed':
    "We couldn't open the payment. Check your phone or your dashboard before trying again.",
  'dash.renewConfirming': 'Your payment is being confirmed. Your plan is back in a moment.',
  'dash.renewDone': 'Your plan is active again.',
  'pausedCancel.button': 'Cancel plan',
  'pausedCancel.title': 'Cancel your paused plan?',
  'pausedCancel.body': "It ends now and you won't be charged. You can subscribe again any time.",
  'pausedCancel.keep': 'Keep my plan',
  'pausedCancel.confirm': 'Cancel plan',
  'pausedCancel.success': 'Your plan is cancelled',
  'pausedCancel.successBody':
    "You won't be charged. You are on the free plan, and you can subscribe again any time.",
  'pausedCancel.error': "We couldn't confirm the cancellation. Please try again in a moment.",
  'dash.perMonthRenewing': 'a month',
  'dash.buyNextMonth': 'Buy next month',
  'dash.signInTitle': 'Sign in to continue',
  'dash.signInHint': 'Your dashboard shows your plan, matches, and saved jobs.',
  'dash.yourAgent': 'Your agent',
  'dash.agentHint':
    'Your personal recruiter for the duration of your search. Reach out any time and expect a same-day response.',
  'dash.emailAgent': 'Email',
  'dash.scheduleCall': 'Schedule a 1:1',
  'dash.paymentPastDue': "Your last payment didn't go through",
  'dash.updatePayment': 'Update your payment details to resume matching.',
  'dash.subCancelled': 'Your subscription is cancelled',
  'dash.reactivateHint': 'Re-activate any time to start receiving matches again.',
  'dash.finishSetup': 'Finish setting up your {plan} plan',
  'dash.matchingHint':
    "We'll only run our matching engine on your CV once a plan is active. It takes two minutes.",
  'dash.openingPayment': 'Opening payment…',
  'dash.payPerMonth': 'Pay',
  'dash.perMonth': 'for one month',
  'dash.statusActive': 'Active',
  'dash.statusPaid': 'Paid',
  'dash.statusPastDue': 'Past due',
  'dash.statusCancelled': 'Cancelled',
  'dash.emptyFeedTitle': 'No opportunities yet',
  'dash.emptyFeedHint': 'Complete these steps to start receiving matches:',
  'dash.emptyFeedCompleteProfile': 'Complete your profile',
  'dash.emptyFeedSetPreferences': 'Set your preferences',
  'dash.emptyFeedBrowseAll': 'Browse all opportunities',
  'dash.celebrationTitle': "You're all set!",
  'dash.celebrationBody': "Here's what happens next:",
  'dash.celebrationStep1': "We're now matching you with opportunities",
  'dash.celebrationStep2': "You'll receive email notifications for new matches",
  'dash.celebrationStep3': 'Your first matches will appear within 24 hours',
  'dash.managedStep1':
    'Send us your CV, or check that the one you added is complete. No CV? Fill in your work and skills instead.',
  'dash.managedStep2': 'Our team uses it to apply for you when jobs that suit you show up.',
  'dash.managedStep3': 'Questions, or something changed? Write to {email}.',
  'dash.finishPaymentTitle': 'Finish your payment',
  'dash.finishPaymentBody': 'Your plan starts as soon as your payment goes through.',
  'dash.finishPaymentCta': 'Continue to payment',
  'dash.finishPaymentDismiss': 'Not now',
  'dash.celebrationDismiss': 'Got it, show me my dashboard',
  'onboard.profileSaved': 'Profile saved!',
  'dash.breadcrumbDashboard': 'Dashboard',
  'dash.compTitle': 'Add target job title',
  'dash.compCountries': 'Set preferred countries',
  'dash.compLanguages': 'Add languages',
  'dash.compLink': 'Complete profile →',
  'dash.qaBrowseDesc': 'Search all opportunities',
  'dash.qaSavedDesc': 'View bookmarked items',
  'dash.qaPrefsDesc': 'Update match settings',
  'dash.qaSettingsDesc': 'Profile & account',
  'dash.statTotal': 'Total',
  'dash.statsError': "Couldn't load dashboard stats.",
  'dash.profileCompleteness': 'Profile completeness',
  'dash.gettingStarted': 'Getting started',
  'dash.gsStep1a': 'Complete your',
  'dash.gsProfile': 'profile',
  'dash.gsStep1b': 'to improve your matches.',
  'dash.gsStep2a': 'Set your',
  'dash.gsPreferences': 'preferences',
  'dash.gsStep2b': 'so we match you with the right opportunities.',
  'dash.gsBrowse': 'Browse',
  'dash.gsStep3b': 'your feed and save or apply to opportunities.',

  'plan.changeError': "Couldn't change plan. Try again.",
  'cancel.title': 'Stop reminders',
  'cancel.reason': "What's the main reason? (optional)",
  'cancel.foundJob': 'I found a job already',
  'cancel.tooExpensive': 'Too expensive',
  'cancel.notEnoughMatches': 'Not enough matches',
  'cancel.justPausing': 'Just taking a break',
  'cancel.other': 'Other',
  'cancel.foundJobMessage': "Congratulations! We'll keep your profile in case things change.",
  'cancel.tooExpensiveHint':
    'You can stay on the free plan and pay for a month only when you need it.',
  'cancel.pauseHint': 'Your matches stay here. Pay for a month again whenever you are ready.',
  'cancel.confirmTitle': 'Stop the reminders?',
  'cancel.confirmBody':
    "Your pass does not renew and you will not be charged again. We'll stop reminding you to buy another month. Your access continues until {date}.",
  'cancel.confirmCheckbox': 'I understand my access continues until the pass ends',
  'cancel.confirmButton': 'Stop reminders',
  'cancel.success': 'Reminders stopped',
  'cancel.renewalTitle': 'Cancel renewal',
  'cancel.renewalConfirmTitle': 'Cancel renewal?',
  'cancel.renewalConfirmBody':
    "Your subscription will not renew. You keep access until {date} and won't be charged again.",
  'cancel.renewalSuccess': 'Renewal cancelled',
  'cancel.renewalSuccessBody':
    'Your access continues until {date}. You will not be charged again. You can subscribe again any time from Settings.',

  'usage.title': 'Usage history',
  'usage.week': 'Week',
  'usage.delivered': 'Delivered',
  'usage.queued': 'Queued',
  'usage.noData': 'Usage data will appear after your first full week.',

  'invoice.title': 'Invoices',
  'invoice.receiptsTitle': 'Invoices & receipts',
  'invoice.date': 'Date',
  'invoice.amount': 'Amount',
  'invoice.status': 'Status',
  'invoice.download': 'Download',
  'invoice.empty': 'No invoices yet.',

  'settings.title': 'Settings',
  'settings.sectionProfile': 'Profile',
  'settings.sectionNotifications': 'Notifications',
  'settings.sectionEmail': 'Email',
  'settings.sectionPrivacy': 'Privacy & data',
  'settings.sectionSecurity': 'Security',
  'settings.sectionAccount': 'Account',
  'settings.sectionLanguage': 'Language',
  'settings.sectionTheme': 'Theme',
  'settings.sectionSubscription': 'Subscription',
  'settings.sectionPayments': 'Payments & language',
  'settings.sectionJobSearch': 'Job search',
  'settings.jobSearch': 'Job search',
  'settings.jobSearchDescription':
    'How many jobs you actively pursue, and when we suggest a new one.',
  'settings.jobSearchLoadError': 'We could not load your job search settings.',
  'settings.activeJobLimit': 'Active jobs at a time',
  'settings.activeJobLimitHint':
    'You can actively pursue up to {limit} jobs at a time. We send one job recommendation at a time and pause new ones while it waits for your decision or your active jobs fill the limit.',
  'settings.activeJobLimitHintOne':
    'You can actively pursue 1 job at a time. Raise this when you want to apply to more roles in parallel. We send one job recommendation at a time and pause new ones while it waits for your decision or your active jobs fill the limit.',
  'settings.activeJobLimitRange': 'Choose a whole number from 1 to {max}.',
  'settings.activeJobLimitSavingNote': 'Changing this never deletes jobs you saved or applied to.',
  'settings.activeJobsUsage': 'Active job slots in use: {used} of {limit}.',
  'settings.activeJobsAtLimit':
    'Your active jobs are at the limit. New job recommendations are paused until a job finishes or is removed, or you raise the limit.',
  'settings.activeJobsOverLimit':
    'You have more active jobs than your new limit. We keep every existing job; new recommendations pause until you finish or remove enough of them, or raise the limit.',
  'settings.saveJobSearch': 'Save job search settings',
  'settings.jobSearchSaved': 'Job search preferences saved.',
  'settings.jobSearchFailed': 'Could not save your job search preferences. Please try again.',
  'settings.profile': 'Profile',
  'settings.name': 'Full name',
  'settings.email': 'Email address',
  'settings.phone': 'Phone number',
  'settings.currentTitle': 'Current job title',
  'settings.cv': 'CV / Resume',
  'settings.cvUploaded': 'CV uploaded',
  'settings.cvUploadNew': 'Upload new CV',
  'settings.saveProfile': 'Save profile',
  'settings.profileSaved': 'Profile updated successfully.',
  'settings.profileFailed': 'Failed to update profile.',
  'settings.managedByIdp': 'Managed by your identity provider',
  'settings.notifications': 'Notifications',
  'settings.emailDigest': 'Email digest frequency',
  'settings.emailDigestHint':
    'How often we email your top new fits (up to 3 per digest). Twice daily and daily run on schedule; weekly users get the summary on the configured day (default Monday).',
  'settings.twiceDaily': 'Twice daily',
  'settings.daily': 'Daily',
  'settings.weekly': 'Weekly',
  'settings.off': 'Off',
  'settings.matchAlerts': 'Instant match alerts',
  'settings.matchAlertsHint':
    'On for subscribers: your best 2 new matches the moment they appear, only very strong fits. Turn off to get just your digest. Free accounts get one strong match later instead.',
  'settings.weeklySummary': 'Job / match summaries',
  'settings.weeklySummaryHint':
    'Receive scheduled email summaries of matches (subscribers) or new jobs (free accounts). Turn off to stop all digests.',
  'settings.marketingEmails': 'Marketing emails',
  'settings.marketingEmailsHint': 'Tips, product updates, and job market insights.',
  'settings.saveNotifications': 'Save preferences',
  'settings.notificationsSaved': 'Notification preferences saved.',
  'settings.notificationsFailed': 'Failed to save notification preferences.',
  'settings.phoneMessages': 'Messages on your phone',
  'settings.phoneMessagesHint':
    'We tell you about new jobs that fit you on the phone number on your account.',
  'settings.whatsapp': 'WhatsApp',
  'settings.whatsappHint': 'Get job messages on WhatsApp. Needs internet (a little data).',
  'settings.sms': 'SMS (text message)',
  'settings.smsHint':
    'Get short text messages. Works on any phone, no internet needed. We use SMS when WhatsApp is off or does not work.',
  'settings.phoneNotChosen':
    'You have not chosen yet. For now we send to your phone on WhatsApp first, or by SMS if WhatsApp does not work.',
  'settings.phoneEmailOnly':
    'Both are off, so we will reach you only by email. If you have no email on your account, we will not send you job messages.',
  'settings.comingSoon': 'Coming soon',
  'settings.phoneComingSoon':
    'Messages on your phone are coming soon. Until then we send your job alerts and updates to your email.',
  'settings.channelComingSoonHint': 'Coming soon. We send these to your email for now.',
  'settings.security': 'Security',
  'settings.changePassword': 'Change password',
  'settings.currentPassword': 'Current password',
  'settings.newPassword': 'New password',
  'settings.confirmPassword': 'Confirm new password',
  'settings.passwordChanged': 'Password changed successfully.',
  'settings.passwordMismatch': 'Passwords do not match.',
  'settings.passwordWeak': 'Password does not meet security requirements.',
  'settings.passwordSame': 'New password must be different from current password.',
  'settings.twoFactor': 'Two-factor authentication',
  'settings.twoFactorDisabled': 'Two-factor authentication is disabled.',
  'settings.enable2FA': 'Enable 2FA',
  'settings.activeSessions': 'Active sessions',
  'settings.revokeSession': 'Revoke',
  'settings.noSessions': 'No other active sessions.',
  'settings.account': 'Account',
  'settings.deleteAccount': 'Delete account',
  'settings.dataExport': 'Your data',
  'settings.dataControls': 'Connected mailboxes and access',
  'settings.language': 'Language',
  'settings.uiLanguage': 'UI language',
  'settings.workingLanguages': 'Working languages',
  'settings.country': 'Country',
  'settings.theme': 'Theme',
  'settings.themeLight': 'Light',
  'settings.themeDark': 'Dark',
  'settings.themeSystem': 'System',
  'settings.themeComingSoon': 'Theme switching is coming soon.',

  'footer.jobSeekers': 'Job seekers',
  'footer.browseJobs': 'Browse jobs',
  'footer.findJobs': 'Find jobs',
  'footer.categories': 'Categories',
  'footer.advancedSearch': 'Advanced search',
  'footer.company': 'Company',
  'footer.about': 'About',
  'footer.faq': 'FAQ',
  'footer.pricing': 'Pricing',
  'footer.contact': 'Contact',
  'footer.legal': 'Legal',
  'footer.termsOfService': 'Terms of service',
  'footer.privacyPolicy': 'Privacy policy',
  'footer.privacy': 'Privacy',
  'footer.terms': 'Terms',
  'footer.rights': 'All rights reserved.',
  'footer.madeBy': 'A product of',
  'footer.explore': 'Explore',
  'footer.jobs': 'Jobs',
  'footer.scholarships': 'Scholarships',
  'footer.tenders': 'Tenders',
  'footer.deals': 'Deals',
  'footer.funding': 'Funding',
  'settings.sessionManagementUnavailable': 'Session management is not exposed in this release.',

  'portfolio.tab': 'My work',
  'portfolio.tabHint': 'Photos of your work, past jobs and links',
  'portfolio.title': 'Show your work',
  'portfolio.intro':
    'Add photos of things you have made or done: a hairstyle, a wall you built, a meal you cooked, a farm you looked after. Employers you apply to can see them.',
  'portfolio.privacy':
    'Your photos are private. Only you and employers you apply to can see them. We remove the location and other hidden details from every photo.',
  'portfolio.loading': 'Loading your work…',
  'portfolio.loadErrorTitle': 'We could not load your work',
  'portfolio.loadErrorBody': 'Check your connection and try again.',
  'portfolio.photos.title': 'Photos',
  'portfolio.photos.count': '{n} of {max} photos',
  'portfolio.photos.add': 'Add a photo',
  'portfolio.photos.addHint':
    'Take a photo or pick one from your phone. JPG, PNG or WebP, up to {mb} MB.',
  'portfolio.photos.uploading': 'Adding your photo…',
  'portfolio.photos.uploadingMany': 'Adding photo {n} of {total}…',
  'portfolio.photos.added': 'Photo added.',
  'portfolio.photos.empty':
    'No photos yet. A few clear photos of your work help employers trust you.',
  'portfolio.photos.full':
    'You have the most photos you can add ({max}). Remove one to add another.',
  'portfolio.photos.alt': 'Your work photo {n}',
  'portfolio.photos.caption': 'What is in this photo?',
  'portfolio.photos.captionPlaceholder': 'e.g. Braids I did for a wedding',
  'portfolio.photos.open': 'Open photo {n}',
  'portfolio.photos.moveEarlier': 'Move photo {n} earlier',
  'portfolio.photos.moveLater': 'Move photo {n} later',
  'portfolio.photos.remove': 'Remove',
  'portfolio.photos.removeLabel': 'Remove photo {n}',
  'portfolio.photos.removeTitle': 'Remove this photo?',
  'portfolio.photos.removeBody': 'Employers will not see it any more. You cannot undo this.',
  'portfolio.photos.removeConfirm': 'Yes, remove it',
  'portfolio.photos.removed': 'Photo removed.',
  'portfolio.photos.removeFailed': 'We could not remove the photo. Please try again.',
  'portfolio.photos.viewTitle': 'Your photo',
  'portfolio.photos.broken': 'This photo did not load.',
  'portfolio.work.title': 'Past work',
  'portfolio.work.intro': 'Jobs or work you have done before, paid or unpaid.',
  'portfolio.work.empty': 'No past work added yet.',
  'portfolio.work.add': 'Add past work',
  'portfolio.work.entry': 'Past work {n}',
  'portfolio.work.what': 'What did you do?',
  'portfolio.work.whatPlaceholder': 'e.g. Cook at a hotel',
  'portfolio.work.where': 'Where',
  'portfolio.work.wherePlaceholder': 'e.g. Naivasha',
  'portfolio.work.when': 'When',
  'portfolio.work.whenPlaceholder': 'e.g. 2019 to 2022',
  'portfolio.work.description': 'More about it (optional)',
  'portfolio.work.descriptionPlaceholder':
    'e.g. Cooked breakfast and lunch for 40 guests every day.',
  'portfolio.work.remove': 'Remove this work',
  'portfolio.work.errTitle': 'Say what you did.',
  'portfolio.work.full': 'You can add up to {max} past jobs.',
  'portfolio.links.title': 'Links',
  'portfolio.links.intro':
    'Your page on Facebook, Instagram, TikTok, YouTube or a website that shows your work.',
  'portfolio.links.empty': 'No links added yet.',
  'portfolio.links.add': 'Add a link',
  'portfolio.links.entry': 'Link {n}',
  'portfolio.links.url': 'Link',
  'portfolio.links.urlPlaceholder': 'e.g. instagram.com/your_page',
  'portfolio.links.label': 'Name for the link (optional)',
  'portfolio.links.labelPlaceholder': 'e.g. My salon page',
  'portfolio.links.remove': 'Remove this link',
  'portfolio.links.full': 'You can add up to {max} links.',
  'portfolio.link.errEmpty': 'Paste or type the link.',
  'portfolio.link.errTooLong': 'This link is too long.',
  'portfolio.link.errScheme': 'Use a web link that starts with http:// or https://.',
  'portfolio.link.errInvalid': 'This does not look like a web link. Check it and try again.',
  'portfolio.link.errCredentials': 'Do not put a password in the link.',
  'portfolio.save': 'Save',
  'portfolio.saving': 'Saving…',
  'portfolio.saved': 'Your work is saved.',
  'portfolio.unsaved': 'You have changes that are not saved yet.',
  'portfolio.fixErrors': 'Fix the marked boxes, then save again.',
  'portfolio.charsLeft': '{n} letters left',
  'portfolio.err.type': 'That file is not a photo we can use. Pick a JPG, PNG or WebP photo.',
  'portfolio.err.tooLarge': 'That photo is too big. Pick a photo under {mb} MB.',
  'portfolio.err.empty': 'That file is empty. Pick another photo.',
  'portfolio.err.invalidImage':
    'We could not open that photo. Try another one, or take a new photo.',
  'portfolio.err.photoLimit': 'You have the most photos you can add. Remove one to add another.',
  'portfolio.err.rateLimited':
    'You have added many photos in a short time. Wait a while, then try again.',
  'portfolio.err.storage':
    'We could not keep your photo just now. Please try again in a few minutes.',
  'portfolio.err.invalidLink': 'One of your links is not a web link we can use. Check your links.',
  'portfolio.err.tooManyLinks': 'You have too many links. Remove some, then save.',
  'portfolio.err.tooManyWork': 'You have too many past jobs. Remove some, then save.',
  'portfolio.err.invalidWork': 'Check your past work: each one needs to say what you did.',
  'portfolio.err.unknownPhoto':
    'One of your photos was removed. We reloaded your work; please save again.',
  'portfolio.err.signIn': 'Your session has ended. Sign in again, then try again.',
  'portfolio.err.network': 'No connection. Check your internet and try again.',
  'portfolio.err.generic': 'Something went wrong. Please try again.',
};

export const CATALOG: Record<LangCode, Strings> = { en };

export type StringKey = keyof Strings;
