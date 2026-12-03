package whatsappbot

import "fmt"

// Languages the assistant speaks.
const (
	LangEN = "en"
	LangSW = "sw"
)

// copyText is every message the assistant sends, per language. Kept short
// and plain: many users read on small screens with little data.
type copyText struct {
	menuBody, menuButton                                    string
	itemSearch, itemMatches, itemPost, itemAlerts, itemHelp string
	itemSearchDesc, itemMatchesDesc, itemPostDesc           string
	itemAlertsDesc, itemHelpDesc                            string
	itemLanguage, langHint                                  string
	menuFooter                                              string

	askJob, askTown           string
	noResults                 string
	resultsHeader             string // %d shown of total, query, town
	resultsMore, resultsEnd   string
	more, newSearch, menuWord string
	searchFailed              string

	signUp, signUpButton, notOnboarded string
	matchesHeader, matchesNone         string
	matchesAll                         string // %s dashboard url
	matchesLocked                      string // %d locked, upgrade url
	matchesFailed                      string

	postAsk                                       []string // job, town, pay, start, details
	postSkipHint                                  string
	postSummary                                   string // job, town, pay, start, details
	postSend, postChange, postCancel              string
	postSent, postCancelled, postFailed, postOff  string
	postTooLong                                   string
	alertsStatusOn, alertsStatusOff               string
	alertsOn, alertsOff                           string
	alertsTurnedOn, alertsTurnedOff, alertsFailed string
	help                                          string
	stopped, resumed                              string
	slowDown                                      string
	notUnderstood                                 string
	mediaIgnored                                  string
	languageSet                                   string
	notSet                                        string
	asap                                          string
}

var texts = map[string]copyText{
	LangEN: {
		menuBody:   "Hi! I'm the Stawi CV assistant. What would you like to do?",
		menuButton: "Menu",
		itemSearch: "Search jobs", itemSearchDesc: "Find jobs by type and town",
		itemMatches: "My matches", itemMatchesDesc: "Jobs that fit your profile",
		itemPost: "Post a job", itemPostDesc: "Free, for homes and small businesses",
		itemAlerts: "Job alerts", itemAlertsDesc: "Turn WhatsApp alerts on or off",
		itemHelp: "Help", itemHelpDesc: "How this works",
		itemLanguage: "Kiswahili",
		langHint:     "Kwa Kiswahili, jibu KISWAHILI.",
		menuFooter:   "Reply STOP to stop messages",

		askJob:        "What job are you looking for? For example: house help, driver, cook, shamba, watchman.",
		askTown:       "Which town? Reply ANY for anywhere.",
		noResults:     "No open jobs found for %q%s right now. Try another job or town, or reply MENU.",
		resultsHeader: "Jobs for %q%s:",
		resultsMore:   "Reply MORE for more jobs, NEW for a new search, MENU for the menu.",
		resultsEnd:    "That's all for now. Reply NEW for a new search or MENU for the menu.",
		more:          "More", newSearch: "New search", menuWord: "Menu",
		searchFailed: "Sorry, search is not working right now. Please try again in a few minutes.",

		signUp:        "To see your matches and alerts here, sign up on Stawi CV with this phone number. We'll send a code to this number; your account is made only when you finish signing up: %s",
		signUpButton:  "Sign up",
		notOnboarded:  "Finish your Stawi CV profile so we can match you to jobs: %s",
		matchesHeader: "Your latest matches:",
		matchesAll:    "All your matches: %s",
		matchesNone:   "No matches yet. We'll tell you when a job fits. See all jobs: %s",
		matchesLocked: "%d more matches are waiting. Unlock them: %s",
		matchesFailed: "Sorry, I can't load your matches right now. Please try again soon.",

		postAsk: []string{
			"Let's post your job for free. What is the job? (for example: house help, cook, farm worker)",
			"Which town is the job in?",
			"How much does it pay? (for example: 12,000 a month). Reply SKIP to leave it out.",
			"When does it start? (for example: now, 1 March). Reply SKIP for as soon as possible.",
			"Describe the work in a few words (duties, hours, who you are looking for).",
		},
		postSkipHint: "skip",
		postSummary:  "Your job post:\nJob: %s\nTown: %s\nPay: %s\nStart: %s\nDetails: %s\n\nReply 1 to send, 2 to start again, 3 to cancel.",
		postSend:     "Send", postChange: "Start again", postCancel: "Cancel",
		postSent:      "Thank you! We'll send you a link here in a moment. Open it, sign in with this number, check the job and publish it. Seekers apply on Stawi CV and you see them in your account — your number is never shown.",
		postCancelled: "Job post cancelled. Reply MENU for the menu.",
		postFailed:    "Sorry, I couldn't send your job just now. Reply 1 to try again.",
		postOff:       "Posting jobs is not open yet. Reply MENU for the menu.",
		postTooLong:   "That's a bit long. Please keep it shorter.",

		alertsStatusOn:  "WhatsApp job alerts are ON. At most one message a day, never at night.",
		alertsStatusOff: "WhatsApp job alerts are OFF.",
		alertsOn:        "Turn on", alertsOff: "Turn off",
		alertsTurnedOn:  "Done: you'll get at most one WhatsApp message a day when new jobs match you. Reply STOP any time to stop.",
		alertsTurnedOff: "Done: WhatsApp job alerts are off.",
		alertsFailed:    "Sorry, I couldn't change your alerts right now. Please try again soon.",

		help:     "I can:\n1. Search jobs — send the job and town\n2. Show your matches (sign up first)\n3. Post a job for free\n4. Turn WhatsApp job alerts on or off\n\nReply MENU any time, 0 to go back, STOP to stop messages, START to get them again. If you signed up with email, add this phone number to your Stawi CV account to see your matches here. More: %s",
		stopped:  "You won't get more messages from Stawi CV on WhatsApp. Reply START any time to get them again.",
		resumed:  "Welcome back! Messages from Stawi CV are on again.",
		slowDown: "You're sending messages very fast. Please wait a few minutes and try again.",

		notUnderstood: "Sorry, I didn't get that.",
		mediaIgnored:  "I can only read text messages.",
		languageSet:   "OK, English it is.",
		notSet:        "not given",
		asap:          "as soon as possible",
	},
	LangSW: {
		menuBody:   "Habari! Mimi ni msaidizi wa Stawi CV. Ungependa kufanya nini?",
		menuButton: "Menyu",
		itemSearch: "Tafuta kazi", itemSearchDesc: "Pata kazi kwa aina na mji",
		itemMatches: "Kazi zinazokufaa", itemMatchesDesc: "Kazi zinazolingana nawe",
		itemPost: "Tangaza kazi", itemPostDesc: "Bure, kwa nyumba na biashara ndogo",
		itemAlerts: "Taarifa za kazi", itemAlertsDesc: "Washa au zima taarifa za WhatsApp",
		itemHelp: "Msaada", itemHelpDesc: "Jinsi inavyofanya kazi",
		itemLanguage: "English",
		langHint:     "For English, reply ENGLISH.",
		menuFooter:   "Jibu ACHA kusitisha ujumbe",

		askJob:        "Unatafuta kazi gani? Kwa mfano: mfanyakazi wa nyumbani, dereva, mpishi, shamba, mlinzi.",
		askTown:       "Mji gani? Jibu POPOTE kwa mahali popote.",
		noResults:     "Hakuna kazi zilizopatikana za %q%s sasa hivi. Jaribu kazi au mji mwingine, au jibu MENYU.",
		resultsHeader: "Kazi za %q%s:",
		resultsMore:   "Jibu ZAIDI kwa kazi zaidi, MPYA kutafuta upya, MENYU kwa menyu.",
		resultsEnd:    "Hizo ndizo kwa sasa. Jibu MPYA kutafuta upya au MENYU kwa menyu.",
		more:          "Zaidi", newSearch: "Tafuta upya", menuWord: "Menyu",
		searchFailed: "Samahani, utafutaji haufanyi kazi sasa. Tafadhali jaribu tena baada ya dakika chache.",

		signUp:        "Ili kuona kazi zinazokufaa na taarifa hapa, jisajili Stawi CV kwa namba hii ya simu. Tutatuma nambari ya siri kwa namba hii; akaunti inaundwa tu ukimaliza kujisajili: %s",
		signUpButton:  "Jisajili",
		notOnboarded:  "Kamilisha wasifu wako wa Stawi CV ili tukulinganishe na kazi: %s",
		matchesHeader: "Kazi za hivi karibuni zinazokufaa:",
		matchesAll:    "Kazi zako zote: %s",
		matchesNone:   "Bado hakuna kazi inayokufaa. Tutakujulisha ikipatikana. Ona kazi zote: %s",
		matchesLocked: "Kazi nyingine %d zinakusubiri. Zifungue: %s",
		matchesFailed: "Samahani, siwezi kupakia kazi zako sasa. Tafadhali jaribu tena baadaye.",

		postAsk: []string{
			"Tutangaze kazi yako bure. Ni kazi gani? (kwa mfano: mfanyakazi wa nyumbani, mpishi, kibarua wa shamba)",
			"Kazi iko mji gani?",
			"Mshahara ni kiasi gani? (kwa mfano: 12,000 kwa mwezi). Jibu RUKA kuacha.",
			"Inaanza lini? (kwa mfano: sasa, 1 Machi). Jibu RUKA kwa haraka iwezekanavyo.",
			"Eleza kazi kwa maneno machache (majukumu, saa, unamtafuta nani).",
		},
		postSkipHint: "ruka",
		postSummary:  "Tangazo lako:\nKazi: %s\nMji: %s\nMshahara: %s\nKuanza: %s\nMaelezo: %s\n\nJibu 1 kutuma, 2 kuanza upya, 3 kughairi.",
		postSend:     "Tuma", postChange: "Anza upya", postCancel: "Ghairi",
		postSent:      "Asante! Tutakutumia kiungo hapa sasa hivi. Kifungue, ingia kwa namba hii, kagua kazi na uichapishe. Wanaotafuta kazi wanaomba kupitia Stawi CV na unawaona kwenye akaunti yako — namba yako haionyeshwi.",
		postCancelled: "Tangazo limeghairiwa. Jibu MENYU kwa menyu.",
		postFailed:    "Samahani, sikuweza kutuma kazi yako sasa. Jibu 1 kujaribu tena.",
		postOff:       "Kutangaza kazi bado hakujafunguliwa. Jibu MENYU kwa menyu.",
		postTooLong:   "Ni ndefu kidogo. Tafadhali fupisha.",

		alertsStatusOn:  "Taarifa za kazi kwa WhatsApp ZIMEWASHWA. Ujumbe mmoja kwa siku zaidi, kamwe usiku.",
		alertsStatusOff: "Taarifa za kazi kwa WhatsApp ZIMEZIMWA.",
		alertsOn:        "Washa", alertsOff: "Zima",
		alertsTurnedOn:  "Tayari: utapata ujumbe mmoja kwa siku zaidi kazi mpya zikikufaa. Jibu ACHA wakati wowote kusitisha.",
		alertsTurnedOff: "Tayari: taarifa za kazi kwa WhatsApp zimezimwa.",
		alertsFailed:    "Samahani, sikuweza kubadilisha taarifa zako sasa. Tafadhali jaribu tena baadaye.",

		help:     "Naweza:\n1. Kutafuta kazi — tuma kazi na mji\n2. Kuonyesha kazi zinazokufaa (jisajili kwanza)\n3. Kutangaza kazi bure\n4. Kuwasha au kuzima taarifa za kazi kwa WhatsApp\n\nJibu MENYU wakati wowote, 0 kurudi nyuma, ACHA kusitisha ujumbe, ENDELEA kuupata tena. Ukijisajili kwa barua pepe, ongeza namba hii ya simu kwenye akaunti yako ya Stawi CV ili uone kazi zako hapa. Zaidi: %s",
		stopped:  "Hutapata ujumbe zaidi kutoka Stawi CV kwa WhatsApp. Jibu ENDELEA wakati wowote kuupata tena.",
		resumed:  "Karibu tena! Ujumbe kutoka Stawi CV umewashwa tena.",
		slowDown: "Unatuma ujumbe haraka sana. Tafadhali subiri dakika chache kisha ujaribu tena.",

		notUnderstood: "Samahani, sijaelewa.",
		mediaIgnored:  "Naweza kusoma ujumbe wa maandishi tu.",
		languageSet:   "Sawa, tutaongea Kiswahili.",
		notSet:        "haijatajwa",
		asap:          "haraka iwezekanavyo",
	},
}

func textFor(lang string) copyText {
	if t, ok := texts[lang]; ok {
		return t
	}
	return texts[LangEN]
}

func townSuffix(lang, town string) string {
	if town == "" {
		return ""
	}
	if lang == LangSW {
		return fmt.Sprintf(" mjini %s", town)
	}
	return fmt.Sprintf(" in %s", town)
}
