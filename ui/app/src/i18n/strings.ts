// UI string catalog. English is the canonical language; Swahili is a
// partial translation slice, with any missing key falling back to English.
// Keep this flat so missing-key fallbacks are a single lookup.

export type LangCode = 'en' | 'sw';

export const DEFAULT_LANG: LangCode = 'en';

export const SUPPORTED_LANGS: LangCode[] = ['en', 'sw'];

export const LANG_LABEL: Record<LangCode, string> = {
  en: 'English',
  sw: 'Kiswahili',
};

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
  'nav.shortlist': string;
  'nav.cvPreferences': string;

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

  // ---- Matches shortlist ----
  'matches.title': string;
  'matches.subtitle': string;
  'matches.findNew': string;
  'matches.searching': string;
  'matches.comparePlans': string;
  'matches.noMatches': string;
  'matches.searchJobs': string;
  'matches.freePlanNote': string;
  'matches.freePlanNoteOne': string;
  'matches.meta': string;
  'matches.welcomeTitle': string;
  'matches.welcomeBody': string;
  'matches.welcomeBodyLimited': string;
  'matches.loadingShortlist': string;
  'matches.needCvTitle': string;
  'matches.needCvBody': string;
  'matches.needCvAction': string;
  'matches.planCheckError': string;
  'matches.emptyError': string;

  // ---- Applications tracker ----
  'applications.title': string;
  'applications.subtitle': string;
  'applications.subtitleOne': string;
  'applications.remindersTitle': string;
  'applications.remindersHint': string;
  'applications.followupOptIn': string;
  'applications.interviewOptIn': string;
  'applications.deadlineOptIn': string;
  'applications.loadError': string;
  'applications.sourceTabs': string;
  'applications.sourceAll': string;
  'applications.sourceStawiHire': string;
  'applications.sourceExternal': string;
  'applications.emptyTitle': string;
  'applications.emptySourceTitle': string;
  'applications.emptyHint': string;
  'applications.emptySourceHint': string;
  'applications.addExternalTitle': string;
  'applications.addExternalHint': string;
  'applications.addExternalButton': string;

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
  'dash.signInShortlistTitle': string;
  'dash.signInShortlistHint': string;
  'dash.loadingDashboard': string;
  'dash.openingDashboard': string;
  'dash.confirmPaymentTitle': string;
  'dash.confirmPaymentBody': string;
  'dash.backToSetup': string;
  'dash.planCheckFailed': string;
  'dash.planCheckFailedBody': string;
  'dash.freePlan': string;
  'dash.planBadge': string;
  'dash.managedSupport': string;
  'dash.finishOnboarding': string;
  'dash.finishOnboardingLink': string;
  'dash.renewOpeningCheckout': string;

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
  'onboard.startTitleLead': string;
  'onboard.startTitleRest': string;
  'onboard.startSubtitle': string;
  'onboard.haveCvQuestion': string;
  'onboard.haveCvYes': string;
  'onboard.haveCvYesSub': string;
  'onboard.haveCvNo': string;
  'onboard.haveCvNoSub': string;
  'onboard.preferChat': string;
  'onboard.loadingAnswers': string;
  'onboard.createProfile': string;
  'onboard.createProfileHint': string;
  'onboard.signInToStart': string;
  'onboard.signingIn': string;
  'onboard.browseInstead': string;
  'onboard.tellUsNext': string;
  'onboard.useQuickForm': string;
  'onboard.profileReadyLead': string;
  'onboard.profileReadyRest': string;
  'onboard.profileReadyFree': string;
  'onboard.profileReadyPaid': string;
  'onboard.yourAnswers': string;
  'onboard.changeAnswers': string;
  'onboard.saveAndExit': string;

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
  'settings.pageDescription': string;
  'settings.sectionsLabel': string;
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
  'settings.paymentsDescription': string;
  'settings.preferencesLoadError': string;
  'settings.currency': string;
  'settings.currencyHint': string;
  'settings.currencyNoPreference': string;
  'settings.currencyElsewhere': string;
  'settings.currencyCharged': string;
  'settings.messageLanguageHint': string;
  'settings.noPreference': string;
  'settings.savePreferences': string;
  'settings.savingPreferences': string;
  'settings.preferencesSaved': string;
  'settings.preferencesSaveError': string;
  'settings.uiLanguageHint': string;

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
  'nav.shortlist': 'Shortlist',
  'nav.cvPreferences': 'CV and preferences',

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

  'matches.title': 'Your shortlist',
  'matches.subtitle': 'Jobs that fit your CV and preferences, best fit first.',
  'matches.findNew': 'Find new matches',
  'matches.searching': 'Searching…',
  'matches.comparePlans': 'Compare plans',
  'matches.noMatches': 'No matches yet',
  'matches.searchJobs': 'Search jobs',
  'matches.freePlanNote': "You're on the free plan: your top {count} matches.",
  'matches.freePlanNoteOne': "You're on the free plan: your top 1 match.",
  'matches.meta': '{queued} ready · {delivered} sent to you · {fit}%+ fit',
  'matches.welcomeTitle': "You're all set. Here are your first matches.",
  'matches.welcomeBody': 'New matches appear here as we find them.',
  'matches.welcomeBodyLimited': 'Look through them, then subscribe below to keep getting matches.',
  'matches.loadingShortlist': 'Loading your shortlist',
  'matches.needCvTitle': 'Tell us the work you do',
  'matches.needCvBody':
    'Add the job you want under Your work and preferences. A CV or photos of your work help too, but they are optional.',
  'matches.needCvAction': 'Your work and preferences',
  'matches.planCheckError': "We couldn't check your plan just now. Your shortlist still works.",
  'matches.emptyError': 'The match search hit a temporary problem. Try again.',

  'applications.title': 'Application pipeline',
  'applications.subtitle':
    '{count} applications in one place. Stawi Hire and external applications are labelled by where they came from.',
  'applications.subtitleOne':
    '1 application in one place. Stawi Hire and external applications are labelled by where they came from.',
  'applications.remindersTitle': 'Reminders & follow-ups',
  'applications.remindersHint':
    'All are off by default. Follow-up reminders suggest one check-in after you apply and a one-time “did you hear back?” prompt only if no response is recorded; deadline reminders use a real saved deadline on external applications; interview reminders are scheduled only for interviews you record. Turn any off at any time to stop pending reminders.',
  'applications.followupOptIn': 'Follow-up reminders for my applications',
  'applications.interviewOptIn': 'Pre-interview reminders',
  'applications.deadlineOptIn': 'Deadline reminders for external applications',
  'applications.loadError':
    'We could not load your applications just now. Check your connection and try again.',
  'applications.sourceTabs': 'Application source',
  'applications.sourceAll': 'All',
  'applications.sourceStawiHire': 'Stawi Hire',
  'applications.sourceExternal': 'External',
  'applications.emptyTitle': 'No applications yet',
  'applications.emptySourceTitle': 'No applications in this source',
  'applications.emptyHint':
    'Apply on Stawi CV or add an external job you applied to above, and track every step here.',
  'applications.emptySourceHint': 'Try another source filter or add an external application above.',
  'applications.addExternalTitle': 'Add an external application',
  'applications.addExternalHint':
    'Track a job you applied to outside Stawi CV. You can mark it as opened first and confirm after you send it.',
  'applications.addExternalButton': 'Add external application',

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
  'onboard.startTitleLead': "Let's find",
  'onboard.startTitleRest': 'your next job.',
  'onboard.startSubtitle': 'A few quick answers and we start looking.',
  'onboard.haveCvQuestion': 'Do you have a CV?',
  'onboard.haveCvYes': 'Yes, I have a CV',
  'onboard.haveCvYesSub': 'Upload it and we fill in your answers.',
  'onboard.haveCvNo': 'No, I don’t have a CV',
  'onboard.haveCvNoSub': 'Answer a few quick questions instead.',
  'onboard.preferChat': 'Prefer to answer in a chat?',
  'onboard.loadingAnswers': 'Loading your answers…',
  'onboard.createProfile': 'Create your free profile',
  'onboard.createProfileHint':
    'Sign in and tell us the job you want, so we can email you very strong matches. It takes about a minute.',
  'onboard.signInToStart': 'Sign in to start',
  'onboard.signingIn': 'Signing in…',
  'onboard.browseInstead': 'Browse jobs instead',
  'onboard.tellUsNext': 'Tell us what you want next',
  'onboard.useQuickForm': 'Use the quick form instead',
  'onboard.profileReadyLead': 'Your profile',
  'onboard.profileReadyRest': 'is ready.',
  'onboard.profileReadyFree':
    'Look for jobs yourself for free, or subscribe and we find the jobs that fit you and tell you the moment they appear.',
  'onboard.profileReadyPaid': 'Subscribe to start matching.',
  'onboard.yourAnswers': 'Your answers',
  'onboard.changeAnswers': 'Change answers',
  'onboard.saveAndExit': 'Save my answers and exit',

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
  'dash.signInShortlistTitle': 'Sign in to see your shortlist',
  'dash.signInShortlistHint': 'Your matches, saved jobs and applications are waiting.',
  'dash.loadingDashboard': 'Loading your dashboard',
  'dash.openingDashboard': 'Opening your dashboard…',
  'dash.confirmPaymentTitle': 'Confirming your payment',
  'dash.confirmPaymentBody':
    'This usually takes under a minute. Your dashboard opens as soon as your plan is active.',
  'dash.backToSetup': 'Back to setup',
  'dash.planCheckFailed': "We couldn't check your plan",
  'dash.planCheckFailedBody':
    'This is usually a connection problem. Your account and saved jobs are safe.',
  'dash.freePlan': 'Free plan',
  'dash.planBadge': '{plan} plan',
  'dash.managedSupport': 'Our team applies for you. Questions? Write to {email}.',
  'dash.finishOnboarding': 'Tell us the job you want and where, so we can start matching you.',
  'dash.finishOnboardingLink': 'Finish setting up',
  'dash.renewOpeningCheckout': 'Opening checkout for another month…',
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
  'settings.pageDescription':
    'Notifications, connected email, privacy and data, job search, payments, language, account and plan.',
  'settings.sectionsLabel': 'Settings sections',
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
    'How often we email your top new fit. Twice daily and daily run on schedule; weekly users get the summary on the configured day (default Monday).',
  'settings.twiceDaily': 'Twice daily',
  'settings.daily': 'Daily',
  'settings.weekly': 'Weekly',
  'settings.off': 'Off',
  'settings.matchAlerts': 'Instant match alerts',
  'settings.matchAlertsHint':
    'On for subscribers: your best new match the moment it appears, only a very strong fit. Turn off to get just your digest. Free accounts get one strong match later instead.',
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
  'settings.paymentsDescription': 'How you pay and the language we write to you in.',
  'settings.preferencesLoadError': "We couldn't load your preferences. Please try again later.",
  'settings.currency': 'Currency',
  'settings.currencyHint':
    'The currency checkout starts in. You can still choose the other one when you pay.',
  'settings.currencyNoPreference': 'No preference (local price)',
  'settings.currencyElsewhere':
    'Your saved currency, {currency}, is not offered where you are now, so prices here use the local currency.',
  'settings.currencyCharged': 'Where you are, plans are charged in {currency}.',
  'settings.messageLanguageHint':
    'Our emails and messages are in English for now. We keep your choice and use it as messages in your language are added.',
  'settings.noPreference': 'No preference',
  'settings.savePreferences': 'Save preferences',
  'settings.savingPreferences': 'Saving…',
  'settings.preferencesSaved': 'Payment and language preferences saved.',
  'settings.preferencesSaveError': 'Could not save your preferences. Please try again.',
  'settings.uiLanguageHint':
    'Language used for the site interface. Untranslated parts still appear in English.',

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

// First Swahili slice: navigation, dashboard/shortlist/applications headings,
// common actions, settings language labels, onboarding/get-started basics,
// search, deadlines and errors. Anything not listed here falls back to English.
const sw: Partial<Strings> = {
  'nav.jobs': 'Kazi',
  'nav.findJobs': 'Tafuta kazi',
  'nav.allJobs': 'Kazi zote',
  'nav.search': 'Utafutaji wa hali ya juu',
  'nav.about': 'Kuhusu',
  'nav.faq': 'Maswali',
  'nav.pricing': 'Bei',
  'nav.signIn': 'Ingia',
  'nav.language': 'Lugha',
  'nav.categoriesHint': 'Makundi yatapakiwa kazi zikishorodheshwa.',
  'nav.dashboard': 'Dashibodi',
  'nav.overview': 'Muhtasari',
  'nav.feed': 'Fursa',
  'nav.matches': 'Zinazokufaa',
  'nav.cv': 'CV',
  'nav.tools': 'Zana',
  'nav.saved': 'Zilizohifadhiwa',
  'nav.applications': 'Maombi',
  'nav.preferences': 'Mapendeleo',
  'nav.billing': 'Malipo',
  'nav.settings': 'Mipangilio',
  'nav.shortlist': 'Orodha fupi',
  'nav.cvPreferences': 'CV na mapendeleo',
  'nav.searchShort': 'Tafuta',
  'nav.menu': 'Menyu',
  'nav.closeMenu': 'Funga menyu',
  'nav.mainNavigation': 'Kuu',

  'cta.applyNow': 'Omba sasa',
  'cta.signInToApply': 'Omba',
  'cta.saveJob': 'Hifadhi kazi',
  'cta.loadMore': 'Pakia zaidi',
  'cta.subscribe': 'Jiandikishe',
  'cta.redeemNow': 'Tumia sasa',
  'cta.submitBid': 'Tuma zabuni',
  'cta.share': 'Shiriki',
  'cta.copyLink': 'Nakili kiungo',
  'cta.browseAll': 'Tafuta zote',
  'cta.tryAgain': 'Jaribu tena',
  'cta.apply': 'Omba',
  'cta.save': 'Hifadhi',
  'cta.saved': 'Imehifadhiwa',
  'cta.cancel': 'Ghairi',
  'cta.close': 'Funga',
  'cta.dismiss': 'Ondoa',
  'cta.retry': 'Jaribu tena',
  'cta.twoMinutes': 'Dakika mbili kuanza.',
  'cta.twoMinutesHint': 'Pakia CV yako, tuambie unachotaka, sisi tutashughulikia.',
  'cta.getStarted': 'Anza',
  'card.howToApply': 'Jinsi ya kuomba',
  'card.apply': 'Omba kwenye tovuti nyingine',
  'card.new': 'Mpya',
  'card.ended': 'Imeisha',

  'fit.whyNow': 'Kwa nini unaona kazi hii',
  'fit.requirementsMet': 'Mahitaji yaliyotimizwa',
  'fit.hardBlockers': 'Vitu vya lazima visivyotimizwa',
  'fit.softGaps': 'Mapungufu ya kuangalia',

  'job.postedOn': 'Ilichapishwa',
  'job.remote': 'Kazi ya mbali',
  'job.employmentType': 'Aina ya ajira',
  'job.seniority': 'Kiwango cha uzoefu',
  'job.salary': 'Mshahara',
  'job.skillsRequired': 'Ujuzi unaohitajika',
  'job.skillsNiceToHave': 'Ujuzi wa ziada',
  'job.translatedNotice': 'Imetafsiriwa kiotomatiki kutoka tangazo la awali.',
  'job.howToApply': 'Jinsi ya kuomba',
  'job.howToApplyLocked':
    'Tangazo hili lina hatua zake za kuomba. Wanachama huziona hapa: hatua za barua pepe, anwani na maelezo ya tovuti, ili ombi lisikataliwe kwa kukosa.',
  'job.howToApplyEmpty': 'Hakuna hatua za ziada za kuomba — tumia kitufe cha Omba juu.',
  'howToApply.retry': 'Jaribu tena',
  'howToApply.ended': 'Hili limeisha na halipokei maombi tena.',
  'howToApply.fetchError': 'Imeshindikana kupakia maelekezo ya kuomba.',

  'deadline.closes': 'Inafungwa',
  'deadline.expires': 'Inaisha',
  'deadline.applyBy': 'Omba kabla ya',
  'deadline.posted': 'Ilichapishwa',
  'deadline.closed': 'Imeisha',
  'deadline.expired': 'Imeisha',
  'deadline.closingSoon': 'Inakaribia kufungwa',
  'deadline.none': 'Hakuna tarehe ya mwisho',

  'expired.scholarship': 'Ufadhili huu wa masomo haukubali maombi tena.',
  'expired.tender': 'Muda wa kuwasilisha zabuni hii umekwisha.',
  'expired.deal': 'Ofa hii imeisha.',
  'expired.funding': 'Fursa hii ya ufadhili imefungwa.',
  'expired.job': 'Kazi hii haikubali maombi tena.',

  'error.notFound': 'haikupatikana',
  'error.listingRemoved': 'Tangazo hili limeondolewa au muda wake umeisha.',
  'error.somethingWrong': 'Kuna hitilafu fulani',
  'error.couldNotLoad': 'Hatukuweza kupakia tangazo hili sasa hivi.',
  'error.categoryLoad': 'Hatukuweza kupakia kundi hili.',
  'error.submitFlag': 'Imeshindikana kutuma taarifa:',
  'error.feedLoad': 'Imeshindikana kupakia fursa.',

  'kind.job': 'Kazi',
  'kind.scholarship': 'Ufadhili wa masomo',
  'kind.tender': 'Zabuni',
  'kind.deal': 'Ofa',
  'kind.funding': 'Ufadhili',

  'common.home': 'Nyumbani',
  'common.categories': 'Makundi',
  'common.jobs': 'kazi',
  'common.loading': 'Inapakia…',
  'common.featured': 'Iliyoangaziwa',
  'common.comingSoon': 'Inakuja hivi karibuni',

  'search.placeholder': 'Tafuta kazi, kampuni, ujuzi…',
  'search.noResults': 'Hakuna kazi zilizolingana na utafutaji wako.',
  'search.noResultsFor': 'Hakuna kazi zinazolingana na “{q}”.',
  'search.noResultsFiltered': 'Hakuna kazi zinazolingana na vichujio hivi.',
  'search.noResultsHint': 'Jaribu neno lingine au tahajia nyingine, au panua vichujio vyako.',
  'search.searchAllCountries': 'Tafuta nchi zote',
  'search.clearFilters': 'Ondoa vichujio',
  'search.browseAllJobs': 'Tafuta kazi zote',
  'search.emptyPrompt':
    'Tafuta kwa jina la kazi, ujuzi au kampuni, au angalia kazi za hivi karibuni hapa chini.',
  'search.noJobsYet': 'Hakuna kazi zilizoorodheshwa sasa hivi. Rudi baadaye.',
  'search.resultsFor': 'Matokeo ya “{q}”',
  'search.resultsIn': 'Kazi nchini {country}',
  'search.resultsForIn': 'Matokeo ya “{q}” nchini {country}',
  'search.latestJobs': 'Kazi za hivi karibuni',
  'search.filters': 'Vichujio',
  'search.clearAll': 'Ondoa vyote',
  'search.clear': 'Ondoa',
  'search.showResults': 'Onyesha matokeo',
  'search.category': 'Kundi',
  'search.remote': 'Kazi ya mbali',
  'search.hybrid': 'Mchanganyiko',
  'search.onSite': 'Kazini',
  'search.employmentType': 'Aina ya ajira',
  'search.seniority': 'Kiwango cha uzoefu',
  'search.country': 'Nchi',
  'search.searchPlaceholder': 'Jina la kazi, kampuni, ujuzi, eneo…',
  'search.whatPlaceholder': 'Jina la kazi, kampuni, ujuzi, eneo…',
  'search.wherePlaceholder': 'Mji, nchi au kazi ya mbali',
  'search.findJobs': 'Tafuta kazi',
  'search.searchButton': 'Tafuta',
  'search.searchJobs': 'Tafuta kazi',
  'search.sort': 'Panga',
  'search.sortRelevance': 'Umuhimu',
  'search.sortRecent': 'Mpya zaidi',
  'search.sortClosingSoon': 'Zinazokaribia kufungwa',
  'search.sortQuality': 'Ubora wa juu',
  'search.sortSalary': 'Mshahara: juu hadi chini',
  'search.uncategorised': '(bila kundi)',

  'free.lockedTitle': 'Kazi {n} zaidi zinakusubiri',
  'free.lockedTitleOne': 'Kazi 1 zaidi inakusubiri',
  'free.lockedBody':
    'Bila malipo unaona kazi zinazokufaa zaidi. Starter hufungua zote, pamoja na alama ya kufaa na hatua za kuomba, na hukutaarifu siku kazi mpya zinapotokea badala ya siku 2 baadaye.',
  'free.upgrade': 'Ona mipango na uboreshe',

  'status.applied': 'Imeombwa',
  'status.responded': 'Wamejibu',
  'status.interview': 'Usaili umepangwa',
  'status.offer': 'Ofa imepokelewa',
  'status.rejected': 'Hujachaguliwa',
  'status.hired': 'Umeajiriwa',

  'cascade.yourPreferences': 'Mapendeleo yako',
  'cascade.outside': 'Nje ya {country}',
  'cascade.worldwide': 'Ulimwenguni kote',
  'cascade.loadingMore': 'Inapakia zaidi…',

  'feed.all': 'Zote',
  'feed.matches': 'Zinazokufaa',
  'feed.starred': 'Zilizohifadhiwa',
  'feed.applied': 'Zilizoombwa',
  'feed.empty': 'Bado hakuna kitu hapa.',
  'feed.tryAllFilter': "Jaribu kichujio cha 'Zote'.",
  'feed.loadError': 'Imeshindikana kupakia fursa zako.',
  'feed.opportunities': 'fursa',

  'matches.title': 'Kazi zinazokufaa',
  'matches.subtitle': 'Kazi zinazolingana na CV na mapendeleo yako, zinazokufaa zaidi kwanza.',
  'matches.findNew': 'Tafuta kazi mpya',
  'matches.searching': 'Inatafuta…',
  'matches.comparePlans': 'Linganisha mipango',
  'matches.noMatches': 'Bado hakuna kazi zinazokufaa',
  'matches.searchJobs': 'Tafuta kazi',
  'matches.freePlanNote': 'Uko kwenye mpango wa bure: kazi {count} unazokufaa zaidi.',
  'matches.freePlanNoteOne': 'Uko kwenye mpango wa bure: kazi 1 unayokufaa zaidi.',
  'matches.meta': '{queued} tayari · {delivered} zilizotumwa kwako · {fit}%+ kufaa',
  'matches.welcomeTitle': 'Uko tayari. Hizi ni kazi zako za kwanza zinazokufaa.',
  'matches.welcomeBody': 'Kazi mpya zitaonekana hapa tunapozipata.',
  'matches.welcomeBodyLimited':
    'Ziangalie, kisha jiandikishe hapa chini ili kuendelea kupata kazi zinazokufaa.',
  'matches.loadingShortlist': 'Inapakia orodha yako fupi',
  'matches.needCvTitle': 'Tuambie kazi unayofanya',
  'matches.needCvBody':
    'Ongeza kazi unayotafuta chini ya Kazi yako na mapendeleo. CV au picha za kazi yako husaidia pia, lakini si lazima.',
  'matches.needCvAction': 'Kazi yako na mapendeleo',
  'matches.planCheckError':
    'Hatukuweza kukagua mpango wako sasa hivi. Orodha yako ya kazi bado inafanya kazi.',
  'matches.emptyError': 'Utafutaji wa kazi umekutana na tatizo la muda. Jaribu tena.',

  'applications.title': 'Mtiririko wa maombi',
  'applications.subtitle':
    'Maombi {count} mahali pamoja. Stawi Hire na maombi ya nje yanaonyeshwa kulingana na chanzo.',
  'applications.subtitleOne':
    'Ombi 1 mahali pamoja. Stawi Hire na maombi ya nje yanaonyeshwa kulingana na chanzo.',
  'applications.remindersTitle': 'Kumbusho na ufuatiliaji',
  'applications.remindersHint':
    'Zote zimezimwa kwa chaguo-msingi. Kumbusho la ufuatiliaji hupendekeza ukague mara moja baada ya kuomba na swali la mara moja “ulipata jibu?” ikiwa hakuna jibu lililorekodiwa; kumbusho za tarehe ya mwisho hutumia tarehe halisi iliyohifadhiwa kwenye maombi ya nje; kumbusho za usaili hupangwa tu kwa usaili unaorekodi. Zima lolote wakati wowote ili kusitisha kumbusho zilizosubiri.',
  'applications.followupOptIn': 'Kumbusho za ufuatiliaji kwa maombi yangu',
  'applications.interviewOptIn': 'Kumbusho kabla ya usaili',
  'applications.deadlineOptIn': 'Kumbusho za tarehe ya mwisho kwa maombi ya nje',
  'applications.loadError':
    'Hatukuweza kupakia maombi yako sasa hivi. Angalia muunganisho wako na ujaribu tena.',
  'applications.sourceTabs': 'Chanzo cha maombi',
  'applications.sourceAll': 'Yote',
  'applications.sourceStawiHire': 'Stawi Hire',
  'applications.sourceExternal': 'Nje',
  'applications.emptyTitle': 'Bado hakuna maombi',
  'applications.emptySourceTitle': 'Hakuna maombi kwenye chanzo hiki',
  'applications.emptyHint':
    'Omba kupitia Stawi CV au ongeza kazi ya nje uliyoomba hapo juu, na ufuatilie kila hatua hapa.',
  'applications.emptySourceHint':
    'Jaribu kichujio kingine cha chanzo au ongeza ombi la nje hapo juu.',
  'applications.addExternalTitle': 'Ongeza ombi la nje',
  'applications.addExternalHint':
    'Fuatilia kazi uliyoomba nje ya Stawi CV. Unaweza kuiweka kama imefunguliwa kwanza na kuthibitisha baada ya kuituma.',
  'applications.addExternalButton': 'Ongeza ombi la nje',

  'dash.title': 'Dashibodi yako',
  'dash.setupIncomplete': 'Usanidi haujakamilika',
  'dash.finishPayment': 'Kamilisha malipo ili kuanza kupata kazi zinazokufaa.',
  'dash.browseJobs': 'Tafuta kazi',
  'dash.viewPlans': 'Angalia mipango',
  'dash.actionNeeded': 'Hatua inahitajika',
  'dash.choosePlan': 'Chagua mpango',
  'dash.editPreferences': 'Hariri mapendeleo',
  'dash.paymentReceived': 'Malipo yamepokelewa — usajili wako sasa unatumika.',
  'dash.paymentFailed': 'Malipo hayakukamilika.',
  'dash.paymentWaiting':
    'Tunasubiri mtoa huduma wa malipo athibitishe — kawaida huchukua chini ya dakika moja.',
  'dash.matchPreferences': 'Mapendeleo ya kazi zinazokufaa',
  'dash.matchPreferencesHint':
    'Chagua aina za fursa unazotaka tukulinganishe nazo. Tutatumia vilinganishi kwa aina ulizoweka tu.',
  'dash.saving': 'Inahifadhi…',
  'dash.preferencesSaved': 'Mapendeleo yamehifadhiwa.',
  'dash.preferencesFailed': 'Imeshindikana kuhifadhi mapendeleo.',
  'dash.billing': 'Malipo',
  'dash.active': 'Inatumika',
  'dash.renewsOn': 'Inahuishwa tarehe',
  'dash.accessUntil': 'Upatikanaji hadi',
  'dash.onePass': 'pasi ya mwezi mmoja',
  'dash.monthlySubscription': 'Usajili wa kila mwezi',
  'dash.renewalCancelledUntil': 'Kuhuisha kumesitishwa. Upatikanaji hadi',
  'dash.planPaused': 'Mpango wako umesimamishwa — huisha ili kuendelea',
  'dash.planPausedHint':
    'Mwezi wako uliisha bila kuhuishwa, kwa hiyo uko kwenye mpango wa bure kwa sasa. Huisha na mpango wako unarudi mara moja, kwa mwezi mzima kuanzia siku unayolipa. Kuchagua mpango mwingine, sitisha huu kwanza kwenye Mipangilio → Usajili.',
  'dash.pausedSince': 'Umesimamishwa tangu',
  'dash.renewNow': 'Huisha',
  'dash.renewOpening': 'Inafungua malipo…',
  'dash.renewInProgress':
    'Ombi la malipo ya kuhuisha linasubiri. Lithubitishe kwenye simu yako, au ujaribu tena baada ya dakika chache.',
  'dash.renewNotReady':
    'Kuhuisha kwako bado hakuko tayari kulipwa. Jaribu tena baada ya dakika chache.',
  'dash.renewEnded': 'Mpango huu umeisha. Chagua mpango ili kujisajili tena.',
  'dash.renewFailed':
    'Hatukuweza kufungua malipo. Angalia simu yako au dashibodi kabla ya kujaribu tena.',
  'dash.renewConfirming': 'Malipo yako yanathibitishwa. Mpango wako unarudi mara moja.',
  'dash.renewDone': 'Mpango wako unatumika tena.',
  'pausedCancel.button': 'Sitisha mpango',
  'pausedCancel.title': 'Sitisha mpango wako uliosimamishwa?',
  'pausedCancel.body': 'Unaisha sasa na huttolipishwa. Unaweza kujisajili tena wakati wowote.',
  'pausedCancel.keep': 'Weka mpango wangu',
  'pausedCancel.confirm': 'Sitisha mpango',
  'pausedCancel.success': 'Mpango wako umesitishwa',
  'pausedCancel.successBody':
    'Hutolipishwa. Uko kwenye mpango wa bure, na unaweza kujisajili tena wakati wowote.',
  'pausedCancel.error':
    'Hatukuweza kuthibitisha kusitisha. Tafadhali jaribu tena baada ya muda mfupi.',
  'dash.perMonthRenewing': 'kwa mwezi',
  'dash.buyNextMonth': 'Lipia mwezi ujao',
  'dash.signInTitle': 'Ingia ili kuendelea',
  'dash.signInHint':
    'Dashibodi yako inaonyesha mpango wako, kazi zinazokufaa na kazi ulizohifadhi.',
  'dash.yourAgent': 'Wakala wako',
  'dash.agentHint':
    'Mtafutaji wako wa kibinafsi kwa muda wote wa utafutaji wako. Wasiliana nasi wakati wowote na utarajie jibu siku hiyo hiyo.',
  'dash.emailAgent': 'Barua pepe',
  'dash.scheduleCall': 'Panga mazungumzo ya ana kwa ana',
  'dash.paymentPastDue': 'Malipo yako ya mwisho hayakupita',
  'dash.updatePayment': 'Sasisha taarifa zako za malipo ili kuendelea kupata kazi zinazokufaa.',
  'dash.subCancelled': 'Usajili wako umesitishwa',
  'dash.reactivateHint': 'Washa tena wakati wowote ili kuanza kupokea kazi zinazokufaa tena.',
  'dash.finishSetup': 'Kamilisha kuanzisha mpango wako wa {plan}',
  'dash.matchingHint':
    'Tutatumia mfumo wetu wa kulinganisha kwenye CV yako mpango unapoanza kutumika. Inachukua dakika mbili.',
  'dash.openingPayment': 'Inafungua malipo…',
  'dash.payPerMonth': 'Lipa',
  'dash.perMonth': 'kwa mwezi mmoja',
  'dash.statusActive': 'Inatumika',
  'dash.statusPaid': 'Imelipwa',
  'dash.statusPastDue': 'Malipo yamechelewa',
  'dash.statusCancelled': 'Imesitishwa',
  'dash.emptyFeedTitle': 'Bado hakuna fursa',
  'dash.emptyFeedHint': 'Kamilisha hatua hizi ili kuanza kupata kazi zinazokufaa:',
  'dash.emptyFeedCompleteProfile': 'Kamilisha wasifu wako',
  'dash.emptyFeedSetPreferences': 'Weka mapendeleo yako',
  'dash.emptyFeedBrowseAll': 'Tafuta fursa zote',
  'dash.celebrationTitle': 'Uko tayari!',
  'dash.celebrationBody': 'Hivi ndivyo vitakavyofuata:',
  'dash.celebrationStep1': 'Sasa tunakutafutia fursa zinazokufaa',
  'dash.celebrationStep2': 'Utapokea taarifa za barua pepe kuhusu kazi mpya zinazokufaa',
  'dash.celebrationStep3': 'Kazi zako za kwanza zitaonekana ndani ya saa 24',
  'dash.managedStep1':
    'Tutumie CV yako, au hakikisha uliyoingiza inakamilika. Huna CV? Jaza kazi na ujuzi wako badala yake.',
  'dash.managedStep2': 'Timu yetu inaitumia kukuombea kazi zinazokufaa zinapotokea.',
  'dash.managedStep3': 'Una maswali, au kitu kimebadilika? Tuandikie {email}.',
  'dash.finishPaymentTitle': 'Kamilisha malipo yako',
  'dash.finishPaymentBody': 'Mpango wako unaanza mara malipo yako yanapokamilika.',
  'dash.finishPaymentCta': 'Endelea hadi malipo',
  'dash.finishPaymentDismiss': 'Si sasa',
  'dash.celebrationDismiss': 'Nimeelewa, nionyeshe dashibodi yangu',
  'onboard.profileSaved': 'Wasifu umehifadhiwa!',
  'dash.breadcrumbDashboard': 'Dashibodi',
  'dash.signInShortlistTitle': 'Ingia ili kuona kazi zako zinazokufaa',
  'dash.signInShortlistHint': 'Kazi zinazokufaa, zilizohifadhiwa na maombi yako vinakusubiri.',
  'dash.loadingDashboard': 'Inapakia dashibodi yako',
  'dash.openingDashboard': 'Inafungua dashibodi yako…',
  'dash.confirmPaymentTitle': 'Tunathibitisha malipo yako',
  'dash.confirmPaymentBody':
    'Kawaida huchukua chini ya dakika moja. Dashibodi yako inafunguka mara mpango wako unapoanza kutumika.',
  'dash.backToSetup': 'Rudi kwenye usanidi',
  'dash.planCheckFailed': 'Hatukuweza kuangalia mpango wako',
  'dash.planCheckFailedBody':
    'Kawaida hii ni tatizo la muunganisho. Akaunti yako na kazi zilizohifadhiwa ziko salama.',
  'dash.freePlan': 'Mpango wa bure',
  'dash.planBadge': 'Mpango wa {plan}',
  'dash.managedSupport': 'Timu yetu inakuombea. Una maswali? Tuandikie {email}.',
  'dash.finishOnboarding': 'Tuambie kazi unayotaka na wapi, ili tuanze kukulinganisha.',
  'dash.finishOnboardingLink': 'Kamilisha usanidi',
  'dash.renewOpeningCheckout': 'Inafungua malipo kwa mwezi mwingine…',
  'dash.compTitle': 'Ongeza kazi unayotafuta',
  'dash.compCountries': 'Weka nchi unazozipendelea',
  'dash.compLanguages': 'Ongeza lugha',
  'dash.compLink': 'Kamilisha wasifu →',
  'dash.qaBrowseDesc': 'Tafuta fursa zote',
  'dash.qaSavedDesc': 'Ona ulizohifadhi',
  'dash.qaPrefsDesc': 'Sasisha mipangilio ya kazi zinazokufaa',
  'dash.qaSettingsDesc': 'Wasifu na akaunti',
  'dash.statTotal': 'Jumla',
  'dash.statsError': 'Imeshindikana kupakia takwimu za dashibodi.',
  'dash.profileCompleteness': 'Ukamilifu wa wasifu',
  'dash.gettingStarted': 'Kuanza',
  'dash.gsStep1a': 'Kamilisha',
  'dash.gsProfile': 'wasifu wako',
  'dash.gsStep1b': 'ili kuboresha kazi zinazokufaa.',
  'dash.gsStep2a': 'Weka',
  'dash.gsPreferences': 'mapendeleo yako',
  'dash.gsStep2b': 'ili tukulinganishe na fursa zinazofaa.',
  'dash.gsBrowse': 'Tafuta',
  'dash.gsStep3b': 'kwenye ukurasa wako, hifadhi au omba fursa.',

  'onboard.step': 'Hatua',
  'onboard.of': 'ya',
  'onboard.aboutYou': 'Kuhusu wewe',
  'onboard.yourPreferences': 'Mapendeleo yako',
  'onboard.choosePlan': 'Chagua mpango wako',
  'onboard.aboutYouHint': 'Tuambie unachotafuta ili tuweze kukuonyesha kazi zinazofaa zaidi.',
  'onboard.preferencesHint': 'Tutachuja kazi zisizolingana na eneo lako na kanda yako ya saa.',
  'onboard.targetJobTitle': 'Kazi unayotafuta',
  'onboard.targetJobTitlePlaceholder': 'k.m. Mhandisi Mwandamizi wa Programu',
  'onboard.experienceLevel': 'Kiwango cha uzoefu',
  'onboard.entry': 'Mwanzo (miaka 0–2)',
  'onboard.junior': 'Kiwango cha chini (miaka 2–4)',
  'onboard.mid': 'Kati (miaka 4–6)',
  'onboard.senior': 'Mwandamizi (miaka 6–10)',
  'onboard.lead': 'Kiongozi (miaka 10+)',
  'onboard.executive': 'Mtendaji mkuu',
  'onboard.jobSearchStatus': 'Hali ya utafutaji wa kazi',
  'onboard.activelyLooking': 'Natafuta kwa bidii',
  'onboard.openToOffers': 'Niko tayari kwa ofa',
  'onboard.casuallyBrowsing': 'Naangalia tu kwa sasa',
  'onboard.extraInfo': 'Taarifa za ziada',
  'onboard.extraInfoPlaceholder':
    'Kitu kingine chochote ungependa tujue — vyeti, hali ya visa, muda wa taarifa, n.k.',
  'onboard.salaryPlaceholder': 'Kiasi kwa mwaka',
  'onboard.targetSalary': 'Mshahara unaotaka',
  'onboard.uploadCV': 'Pakia CV yako',
  'onboard.chooseFile': 'Chagua faili',
  'onboard.cvFormats': 'PDF, DOCX, RTF au TXT · hadi MB 10',
  'onboard.readyToUpload': 'tayari kupakia',
  'onboard.remove': 'Ondoa',
  'onboard.cvPrivacy':
    'CV yako inatumiwa kukulinganisha na kazi zinazofaa. Haishirikiwi na waajiri bila wewe kufanya hivyo.',
  'onboard.regions': 'Maeneo unayoweza kufanyia kazi',
  'onboard.anywhere': 'Popote',
  'onboard.europe': 'Ulaya',
  'onboard.northAmerica': 'Amerika ya Kaskazini',
  'onboard.southAmerica': 'Amerika ya Kusini',
  'onboard.asia': 'Asia',
  'onboard.oceania': 'Oseania',
  'onboard.timezones': 'Kanda za saa unazopendelea',
  'onboard.languages': 'Lugha unazofanyia kazi',
  'onboard.jobType': 'Aina ya kazi',
  'onboard.fullTime': 'Muda kamili',
  'onboard.partTime': 'Muda wa sehemu',
  'onboard.contract': 'Mkataba',
  'onboard.freelance': 'Kazi huru',
  'onboard.internship': 'Mafunzo kazini',
  'onboard.country': 'Nchi',
  'onboard.matchesPerWeek': 'Hadi kazi {count} kwa wiki',
  'onboard.agreeTermsLabel': 'Nakubali',
  'onboard.agreeTermsAnd': 'na',
  'onboard.paymentRedirectHint':
    'Utapelekwa kwa mshirika wetu wa malipo ili kukamilisha usajili. Unaweza kughairi wakati wowote kwenye dashibodi yako.',
  'onboard.continueToPayment': 'Endelea hadi malipo',
  'onboard.continue': 'Endelea',
  'onboard.back': 'Rudi',
  'onboard.submitting': 'Inatuma…',
  'onboard.openingSignIn': 'Inafungua ukurasa wa kuingia…',
  'onboard.draftSaveWarning':
    'Hatukuweza kuhifadhi maendeleo yako. Majibu yako bado yapo hapa; tutajaribu tena kwenye hatua inayofuata.',
  'onboard.validationJobTitle': 'Weka kazi unayotafuta',
  'onboard.validationCVOrInfo': 'Pakia CV au tuambie kujihusu',
  'onboard.validationCV': 'Pakia CV yako ili kuendelea',
  'onboard.validationCVSize': 'CV lazima iwe MB 10 au chini',
  'onboard.validationCVFormat': 'Pakia faili la PDF, DOCX, RTF au TXT',
  'onboard.validationRegion': 'Chagua angalau eneo moja',
  'onboard.validationCountry': 'Weka nchi yako',
  'onboard.validationLanguage': 'Chagua angalau lugha moja',
  'onboard.validationJobType': 'Chagua angalau aina moja ya kazi',
  'onboard.validationTerms': 'Tafadhali kubali Masharti kabla ya kumaliza',
  'onboard.cvDropHere': 'Dondosha CV yako hapa',
  'onboard.cvDragPrompt': 'Vuta na udondoshe CV yako hapa, au bofya kuchagua',
  'onboard.skipPreferences': 'Ruka kwa sasa — nitaiweka baadaye',
  'onboard.skipPreferencesHint': 'Unaweza kuweka haya baadaye kwenye dashibodi yako',
  'onboard.features': 'vipengele',
  'onboard.showLess': 'Onyesha kidogo',
  'onboard.startTitleLead': 'Hebu tutafute',
  'onboard.startTitleRest': 'kazi yako ijayo.',
  'onboard.startSubtitle': 'Maswali machache ya haraka na tunaanza kutafuta.',
  'onboard.haveCvQuestion': 'Una CV?',
  'onboard.haveCvYes': 'Ndiyo, nina CV',
  'onboard.haveCvYesSub': 'Ipakie na tutajaza majibu yako.',
  'onboard.haveCvNo': 'Hapana, sina CV',
  'onboard.haveCvNoSub': 'Jibu maswali machache ya haraka badala yake.',
  'onboard.preferChat': 'Unapendelea kujibu kwenye gumzo?',
  'onboard.loadingAnswers': 'Inapakia majibu yako…',
  'onboard.createProfile': 'Unda wasifu wako bila malipo',
  'onboard.createProfileHint':
    'Ingia na utuambie kazi unayotaka, ili tuweze kukutumia barua pepe kazi zinazokufaa sana. Inachukua takriban dakika moja.',
  'onboard.signInToStart': 'Ingia ili kuanza',
  'onboard.signingIn': 'Inaingia…',
  'onboard.browseInstead': 'Tafuta kazi badala yake',
  'onboard.tellUsNext': 'Tuambie unachotaka sasa',
  'onboard.useQuickForm': 'Tumia fomu ya haraka badala yake',
  'onboard.profileReadyLead': 'Wasifu wako',
  'onboard.profileReadyRest': 'uko tayari.',
  'onboard.profileReadyFree':
    'Tafuta kazi mwenyewe bila malipo, au jiandikishe na tunakutafutia kazi zinazokufaa na kukujulisha mara zinapotokea.',
  'onboard.profileReadyPaid': 'Jiandikishe ili kuanza kupata kazi zinazokufaa.',
  'onboard.yourAnswers': 'Majibu yako',
  'onboard.changeAnswers': 'Badilisha majibu',
  'onboard.saveAndExit': 'Hifadhi majibu yangu na toka',

  'settings.title': 'Mipangilio',
  'settings.pageDescription':
    'Taarifa, barua pepe iliyounganishwa, faragha na data, utafutaji wa kazi, malipo, lugha, akaunti na mpango.',
  'settings.sectionsLabel': 'Sehemu za mipangilio',
  'settings.sectionProfile': 'Wasifu',
  'settings.sectionNotifications': 'Taarifa',
  'settings.sectionEmail': 'Barua pepe',
  'settings.sectionPrivacy': 'Faragha na data',
  'settings.sectionSecurity': 'Usalama',
  'settings.sectionAccount': 'Akaunti',
  'settings.sectionLanguage': 'Lugha',
  'settings.sectionTheme': 'Mandhari',
  'settings.sectionSubscription': 'Usajili',
  'settings.sectionPayments': 'Malipo na lugha',
  'settings.sectionJobSearch': 'Utafutaji wa kazi',
  'settings.jobSearch': 'Utafutaji wa kazi',
  'settings.jobSearchDescription':
    'Ni kazi ngapi unazifuatilia kwa bidii, na lini tunapendekeza mpya.',
  'settings.jobSearchLoadError': 'Hatukuweza kupakia mipangilio yako ya utafutaji wa kazi.',
  'settings.activeJobLimit': 'Kazi unazofuatilia kwa wakati mmoja',
  'settings.activeJobLimitHint':
    'Unaweza kufuatilia hadi kazi {limit} kwa wakati mmoja. Tunatuma pendekezo moja ya kazi kwa mara na kusimamisha mapya wakati linasubiri uamuzi wako au kazi zako zilizopo zimefika kikomo.',
  'settings.activeJobLimitHintOne':
    'Unaweza kufuatilia kazi 1 kwa wakati mmoja. Ongeza kikomo hiki unapotaka kuomba kazi zaidi kwa wakati mmoja. Tunatuma pendekezo moja ya kazi kwa mara na kusimamisha mapya wakati linasubiri uamuzi wako au kazi zako zilizopo zimefika kikomo.',
  'settings.activeJobLimitRange': 'Chagua nambari kamili kuanzia 1 hadi {max}.',
  'settings.activeJobLimitSavingNote': 'Kubadilisha hii hufuti kazi ulizohifadhi au kuomba.',
  'settings.activeJobsUsage': 'Nafasi za kazi zinazotumika: {used} kati ya {limit}.',
  'settings.activeJobsAtLimit':
    'Kazi zako zinazotumika zimefika kikomo. Mapendekezo mapya ya kazi yamesimamishwa hadi kazi moja ikamilike au kuondolewa, au uongeze kikomo.',
  'settings.activeJobsOverLimit':
    'Una kazi zinazotumika zaidi ya kikomo kipya. Tunahifadhi kazi zote zilizopo; mapendekezo mapya yanasimamishwa hadi ukamilishe au kuondoa za kutosha, au uongeze kikomo.',
  'settings.saveJobSearch': 'Hifadhi mipangilio ya utafutaji wa kazi',
  'settings.jobSearchSaved': 'Mapendeleo ya utafutaji wa kazi yamehifadhiwa.',
  'settings.jobSearchFailed':
    'Hatukuweza kuhifadhi mapendeleo yako ya utafutaji wa kazi. Tafadhali jaribu tena.',
  'settings.profile': 'Wasifu',
  'settings.name': 'Jina kamili',
  'settings.email': 'Anwani ya barua pepe',
  'settings.phone': 'Nambari ya simu',
  'settings.currentTitle': 'Cheo cha sasa cha kazi',
  'settings.cv': 'CV',
  'settings.cvUploaded': 'CV imepakiwa',
  'settings.cvUploadNew': 'Pakia CV mpya',
  'settings.saveProfile': 'Hifadhi wasifu',
  'settings.profileSaved': 'Wasifu umehifadhiwa.',
  'settings.profileFailed': 'Imeshindikana kusasisha wasifu.',
  'settings.managedByIdp': 'Inasimamiwa na mtoa utambulisho wako',
  'settings.notifications': 'Taarifa',
  'settings.emailDigest': 'Mzunguko wa muhtasari wa barua pepe',
  'settings.emailDigestHint':
    'Mara ngapi tunakutumia barua pepe ya kazi mpya inayokufaa zaidi. Mara mbili kwa siku na kila siku hufanya kazi kwa ratiba; wanaochagua kila wiki hupokea muhtasari siku iliyowekwa (kwa chaguo-msingi Jumatatu).',
  'settings.twiceDaily': 'Mara mbili kwa siku',
  'settings.daily': 'Kila siku',
  'settings.weekly': 'Kila wiki',
  'settings.off': 'Zima',
  'settings.matchAlerts': 'Taarifa za kazi mara moja',
  'settings.matchAlertsHint':
    'Imewashwa kwa waliojisajili: kazi yako mpya inayokufaa zaidi mara inapotokea, lakini tu ikiwa inakufaa sana. Zima ili kupata muhtasari wako tu. Akaunti za bure hupata kazi moja inayokufaa baadaye.',
  'settings.weeklySummary': 'Muhtasari wa kazi',
  'settings.weeklySummaryHint':
    'Pokea muhtasari wa barua pepe wa kazi zinazokufaa (waliojisajili) au kazi mpya (akaunti za bure). Zima ili kusitisha muhtasari wote.',
  'settings.marketingEmails': 'Barua pepe za masoko',
  'settings.marketingEmailsHint': 'Vidokezo, habari za bidhaa na maarifa ya soko la kazi.',
  'settings.saveNotifications': 'Hifadhi mapendeleo',
  'settings.notificationsSaved': 'Mapendeleo ya taarifa yamehifadhiwa.',
  'settings.notificationsFailed': 'Imeshindikana kuhifadhi mapendeleo ya taarifa.',
  'settings.phoneMessages': 'Ujumbe kwenye simu yako',
  'settings.phoneMessagesHint':
    'Tunakujulisha kazi mpya zinazokufaa kwa nambari ya simu iliyo kwenye akaunti yako.',
  'settings.whatsapp': 'WhatsApp',
  'settings.whatsappHint': 'Pata ujumbe wa kazi kwenye WhatsApp. Inahitaji intaneti (data kidogo).',
  'settings.sms': 'SMS (ujumbe wa maandishi)',
  'settings.smsHint':
    'Pata ujumbe mfupi wa maandishi. Hufanya kazi kwenye simu yoyote, hakihitaji intaneti. Tunatumia SMS WhatsApp isipofanya kazi.',
  'settings.phoneNotChosen':
    'Hujachagua bado. Kwa sasa tunatuma kwenye simu yako kupitia WhatsApp kwanza, au kwa SMS ikiwa WhatsApp haifanyi kazi.',
  'settings.phoneEmailOnly':
    'Zote zimezimwa, kwa hiyo tutawasiliana nawe kwa barua pepe tu. Huna barua pepe kwenye akaunti yako, hatutakutumia ujumbe wa kazi.',
  'settings.comingSoon': 'Inakuja hivi karibuni',
  'settings.phoneComingSoon':
    'Ujumbe kwenye simu unakuja hivi karibuni. Hadi wakati huo tunatuma taarifa za kazi na habari kwenye barua pepe yako.',
  'settings.channelComingSoonHint':
    'Inakuja hivi karibuni. Kwa sasa tunatuma hizi kwenye barua pepe yako.',
  'settings.security': 'Usalama',
  'settings.changePassword': 'Badilisha nenosiri',
  'settings.currentPassword': 'Nenosiri la sasa',
  'settings.newPassword': 'Nenosiri jipya',
  'settings.confirmPassword': 'Thibitisha nenosiri jipya',
  'settings.passwordChanged': 'Nenosiri limebadilishwa.',
  'settings.passwordMismatch': 'Manenosiri hayalingani.',
  'settings.passwordWeak': 'Nenosiri halikidhi mahitaji ya usalama.',
  'settings.passwordSame': 'Nenosiri jipya lazima liwe tofauti na la sasa.',
  'settings.twoFactor': 'Uthibitishaji wa vipengele viwili',
  'settings.twoFactorDisabled': 'Uthibitishaji wa vipengele viwili umezimwa.',
  'settings.enable2FA': 'Washa 2FA',
  'settings.activeSessions': 'Vipindi vinavyotumika',
  'settings.revokeSession': 'Ondoa',
  'settings.noSessions': 'Hakuna vipindi vingine vinavyotumika.',
  'settings.account': 'Akaunti',
  'settings.deleteAccount': 'Futa akaunti',
  'settings.dataExport': 'Data yako',
  'settings.dataControls': 'Barua pepe zilizounganishwa na ufikiaji',
  'settings.language': 'Lugha',
  'settings.uiLanguage': 'Lugha ya tovuti',
  'settings.workingLanguages': 'Lugha za kazi',
  'settings.country': 'Nchi',
  'settings.theme': 'Mandhari',
  'settings.themeLight': 'Mwanga',
  'settings.themeDark': 'Giza',
  'settings.themeSystem': 'Mfumo',
  'settings.themeComingSoon': 'Kubadilisha mandhari kunakuja hivi karibuni.',
  'settings.sessionManagementUnavailable': 'Usimamizi wa vipindi haujafunguliwa katika toleo hili.',
  'settings.paymentsDescription': 'Jinsi unavyolipa na lugha tunayokutumia ujumbe.',
  'settings.preferencesLoadError':
    'Hatukuweza kupakia mapendeleo yako. Tafadhali jaribu tena baadaye.',
  'settings.currency': 'Sarafu',
  'settings.currencyHint':
    'Sarafu ambayo malipo huanza nayo. Bado unaweza kuchagua nyingine unapolipa.',
  'settings.currencyNoPreference': 'Hakuna mapendeleo (bei ya hapa)',
  'settings.currencyElsewhere':
    'Sarafu yako iliyohifadhiwa, {currency}, haipatikani hapa unapokuwapo sasa, kwa hiyo bei hapa zinatumia sarafu ya hapa.',
  'settings.currencyCharged': 'Unapokuwapo, mipango inatozwa kwa {currency}.',
  'settings.messageLanguageHint':
    'Barua pepe na ujumbe wetu ni kwa Kiingereza kwa sasa. Tunahifadhi chaguo lako na kulitegemea ujumbe wa lugha yako ukiongezwa.',
  'settings.noPreference': 'Hakuna mapendeleo',
  'settings.savePreferences': 'Hifadhi mapendeleo',
  'settings.savingPreferences': 'Inahifadhi…',
  'settings.preferencesSaved': 'Mapendeleo ya malipo na lugha yamehifadhiwa.',
  'settings.preferencesSaveError': 'Hatukuweza kuhifadhi mapendeleo yako. Tafadhali jaribu tena.',
  'settings.uiLanguageHint':
    'Lugha inayotumika kwenye tovuti hii. Sehemu ambazo hazijatafsiriwa bado zinaonekana kwa Kiingereza.',

  'home.sampleTitle': 'Fursa mpya',
  'home.sampleSubtitle': 'Sampuli ya moja kwa moja ya nafasi halisi — angalia kabla ya kuingia.',
  'home.filterAll': 'Zote',
  'home.filterRemote': 'Mbali',
  'home.filterOnsite': 'Kazini',
  'home.browseAll': 'Tafuta kazi zote',
  'home.loading': 'Inapakia nafasi mpya…',
  'home.statsLabel': 'Leo',
  'home.statsJobs': 'fursa zilizo wazi',
  'home.statsCompanies': 'kampuni zinazoajiri',
  'home.statsCountries': 'nchi zinazohudumiwa',

  'locale.showingJobs': 'Inaonyesha kazi za {country}{langs}.',

  'category.browseByCategory': 'Tafuta kwa kundi',
  'category.noCategories': 'Bado hakuna makundi.',
  'category.uncategorised': 'Bila kundi',
  'category.notFound': 'Kundi halikupatikana',
  'category.notFoundMessage': 'Kundi hilo halipo (bado).',
  'category.backToAll': 'Rudi kwa makundi yote',
  'category.browseAllJobs': 'Tafuta kazi zote →',
  'category.findJobs': 'Tafuta kazi',
  'category.opportunity': 'fursa',
  'category.opportunities': 'fursa',
  'category.job': 'kazi',
  'category.jobs': 'kazi',
};

export const CATALOG = { en, sw } satisfies Record<LangCode, Partial<Strings>>;

export type StringKey = keyof Strings;

/** Look up a key in `lang`, falling back to English and then the caller's text. */
export function lookup(lang: LangCode, key: StringKey, fallback?: string): string {
  const localized = CATALOG[lang][key];
  if (localized !== undefined && localized !== '') return localized;
  const canonical = CATALOG.en[key];
  if (canonical !== undefined && canonical !== '') return canonical;
  return fallback ?? String(key);
}
