package crawlaccept

import (
	"regexp"
	"strings"
)

// Discriminatory hold reasons: an ad that restricts who may apply by
// gender, age, tribe or religion is held for a moderator like a scam ad,
// and released or rejected through the same hidden-for-review path.
const (
	HoldGender   = "gender"
	HoldAge      = "age"
	HoldTribe    = "tribe"
	HoldReligion = "religion"
)

// IsDiscriminatoryHoldReason reports whether reason is one of the
// discriminatory hold reasons (HoldGender, HoldAge, HoldTribe, HoldReligion).
func IsDiscriminatoryHoldReason(reason string) bool {
	switch reason {
	case HoldGender, HoldAge, HoldTribe, HoldReligion:
		return true
	}
	return false
}

const (
	religionTerms = `christians?|catholics?|protestants?|anglicans?|orthodox|adventists?|sda|pentecostals?|evangelicals?|born[- ]?again(?:\s+christians?)?|muslims?|islam(?:ic)?|sunni|shia|hindus?|sikhs?|buddhists?|jews?|jehovahs?\s+witness(?:es)?|jw`
	tribeNames    = `kikuyu|luo|luhya|kalenjin|kamba|kisii|meru|mijikenda|maasai|turkana|somali|embu|tharaka|pokot|samburu|taita|teso|kuria|orma|rendille|borana|gabbra|chagga|chaga|sukuma|nyamwezi|hehe|makonde|fipa|nyakyusa|ganda|ankole|acholi|langi|iteso|lugbara|hutu|tutsi|twa`
)

var (
	// fieldBreakRe joins a labelled field split across a line break
	// ("Gender:\nFemale") so the value stays with its label.
	fieldBreakRe = regexp.MustCompile(`:\s*\n+\s*`)

	// discriminationDisclaimerRe marks a statement of equal-opportunity
	// policy rather than a restriction ("regardless of gender", "all ages").
	discriminationDisclaimerRe = regexp.MustCompile(`(?i)\b(?:equal\s+opportunity|without\s+regard\s+to|regardless\s+of|irrespective\s+of|all\s+(?:genders?|tribes?|religions?|ages?|ethnic\s+groups?|faiths?)|any\s+(?:gender|tribe|religion|age|faith)|no\s+discrimination|do(?:es)?\s+not\s+discriminat\w*|not\s+discriminat\w*|open\s+to\s+(?:all|everyone))\b`)

	// genderInclusiveRe is an explicit both-sexes or all-genders expression
	// ("male or female", "(m/w/d)", "all genders"); it is removed before
	// checking a sentence so an inclusive ad is not held.
	genderInclusiveRe = regexp.MustCompile(`(?i)\b(?:males?\s*(?:or|and|/)\s*females?|females?\s*(?:or|and|/)\s*males?|men\s*(?:or|and|/)\s*women|women\s*(?:or|and|/)\s*men|both\s+genders?|all\s+genders?|any\s+gender|either\s+gender|regardless\s+of\s+gender)\b|(?i)\(?\b(?:[mwfdxh]\s*/\s*){1,3}[mwfdxh]\b\)?|\((?:all\s+genders|alle\s+geschlechter|gn\*?)\)`)

	genderRestrictionRe = regexp.MustCompile(`(?i)\b(?:(?:only|strictly)\s+(?:for\s+)?(?:males?|females?|men|women|ladies|gentlemen)|(?:males?|females?|men|women|ladies|gentlemen)\s+(?:only|preferred|required|needed|wanted|need\s+apply|need\s+not\s+apply)|(?:must|should)\s+be\s+(?:a\s+)?(?:males?|females?|men|women|ladies|gentlemen)|prefer(?:ably)?\s+(?:a\s+)?(?:males?|females?|men|women)|no\s+(?:males?|females?|men|women)|(?:gender|sex)\s*[:\-]\s*(?:male|female|m|f)|(?:male|female)\s+(?:candidates?|applicants?)\s+(?:only|preferred|required|needed|wanted|must))\b`)

	genderRoleRe = regexp.MustCompile(`(?i)\b(?:male|female)\s+(?:house\s*help|housegirl|houseboy|house\s*maid|maid|cleaner|driver|cook|chef|guard|watchman|nurse|caregiver|nanny|waiter|waitress|steward|stewardess|secretary|receptionist|assistant|admin(?:istrator)?|accountant|cashier|clerk|teacher|tutor|sales\s*(?:girl|boy|agent|rep(?:resentative)?)?|marketer|promoter|hostess|barista|hairdresser|beautician|tailor|seamstress|mechanic|technician|electrician|plumber|painter|gardener|messenger|porter|attendant|operator|manager|supervisor|officer|doctor)\b`)

	genderSwahiliRe = regexp.MustCompile(`(?i)\b(?:mwanamke|mwanamume|wanawake|wanaume|kike|kiume)\s+(?:tu|pekee|anahitajika|wanahitajika|only)\b|\b(?:tu|pekee)\s+(?:mwanamke|mwanamume|wanawake|wanaume)\b|\b(?:mwanamke|mwanamume)\s+wa\s+kazi\b`)

	ageFieldRe = regexp.MustCompile(`(?i)\b(?:age|aged|umri)\s*(?:limit\s*)?[:\-]\s*\d{1,2}(?:\s*(?:-|–|to|and|hadi)\s*\d{1,2})?\b|\b(?:maximum|minimum|max|min)\s+age\s*(?:of|:|-)?\s*\d{1,2}\b|\bage\s+limit\b`)

	ageRangeRe = regexp.MustCompile(`(?i)\b(?:age[sd]?|umri)\s+(?:of\s+|wa\s+|ni\s+)?\d{1,2}\s*(?:-|–|to|and|hadi)\s*\d{1,2}\b|\bbetween\s+\d{1,2}\s+(?:and|na|to|-|–)\s*\d{1,2}\s+(?:years?|yrs?)\s+(?:old|of\s+age)\b|\b\d{1,2}\s*(?:-|–|to)\s*\d{1,2}\s*(?:years?|yrs?)\s*(?:old|of\s+age)\b`)

	ageMustBeRe = regexp.MustCompile(`(?i)\b(?:must|should)\s+be\s+(?:under|below|over|above|at\s+least|at\s+most)\s+\d{1,2}\b|\b(?:must|should)\s+be\s+(?:aged?\s+)?\d{1,2}\s*(?:years?|yrs?)\s*(?:old|of\s+age|and\s+(?:above|over|below|under))\b|\b(?:under|below|over|above|at\s+least|at\s+most)\s+(?:the\s+)?age\s+of\s+\d{1,2}\b`)

	ageYoungRe = regexp.MustCompile(`(?i)\byoung(?:\s*,\s*|\s+(?:and\s+)?)(?:energetic|dynamic|ambitious)\b|\b(?:energetic|dynamic)\s+(?:and\s+)?young\b|\b(?:must|should)\s+be\s+(?:young|youthful)\b`)

	tribeFieldRe = regexp.MustCompile(`(?i)\b(?:tribe|ethnicity|clan|kabila|ukoo)\s*[:\-]`)

	tribeWordRe = regexp.MustCompile(`(?i)\b(?:tribe|tribal|ethnic(?:ity|\s+group)?|clan|kabila|ukoo)\b`)

	tribeRestrictionRe = regexp.MustCompile(`(?i)\b(?:only|strictly|prefer(?:red|ably)?|required?|requires?|same|particular|specific)\s+(?:from\s+|of\s+|the\s+|a\s+|same\s+|particular\s+|specific\s+){0,3}(?:tribe|tribal|ethnic(?:ity|\s+group)?|clan)\b|\b(?:tribe|tribal|ethnic(?:ity|\s+group)?|clan)\s+(?:only|preferred|required|must\s+be)\b|\b(?:from|of)\s+(?:the\s+|a\s+|same\s+|particular\s+|specific\s+|my\s+|our\s+){0,2}(?:tribe|tribal\s+group|ethnic\s+group|clan)\b|\bsame\s+(?:tribe|clan|ethnic\s+group)\b|\b(?:kabila|ukoo)\s+(?:tu|pekee|lazima|la|ya|inahitajika)\b|\b(?:kutoka|wa)\s+kabila\b`)

	tribeNamedRe = regexp.MustCompile(`(?i)\bmust\s+be\s+(?:a\s+|an\s+)?(?:from\s+)?(?:` + tribeNames + `)\b|\b(?:from|of\s+the|belong(?:s|ing)?\s+to)\s+(?:the\s+|a\s+)?(?:` + tribeNames + `)\b|\b(?:only|strictly|prefer(?:red|ably)?)\s+(?:candidates?\s+)?(?:from\s+)?(?:the\s+)?(?:` + tribeNames + `)(?:\s+(?:tribe|clan))?\b|\b(?:` + tribeNames + `)(?:\s+(?:tribe|clan))?\s+(?:only|preferred|required)\b`)

	religionRestrictionRe = regexp.MustCompile(`(?i)\b(?:must\s+be|should\s+be|only|strictly|prefer(?:red|ably)?|required?\s+to\s+be)\s+(?:a\s+|an\s+)?(?:` + religionTerms + `)|\b(?:` + religionTerms + `)(?:\s+(?:members?|believers?|followers?))?\s+(?:only|preferred|required)\b|\b(?:` + religionTerms + `)\s+(?:applicants?|candidates?|workers?|staff)\s+(?:only|preferred|required)\b|\b(?:religion|dini)\s*[:\-]\s*\w+|\bno\s+(?:` + religionTerms + `)\b|\b(?:mkristo|muislamu)\s+(?:tu|pekee|lazima)\b|\blazima\s+(?:kuwa\s+)?(?:mkristo|muislamu)\b`)
)

// discriminatoryReason returns why an ad restricts applicants by gender,
// age, tribe or religion, or "" when it does not. It is checked on every
// job ad, unlike the scam rules which only screen informal or employerless
// ads.
func discriminatoryReason(title, description string) string {
	for _, p := range paragraphs(title + "\n\n" + description) {
		p = fieldBreakRe.ReplaceAllString(p, ": ")
		for _, s := range sentenceSplitRe.Split(p, -1) {
			if s = strings.TrimSpace(s); s == "" || discriminationDisclaimerRe.MatchString(s) {
				continue
			}
			switch {
			case genderRestricted(s):
				return HoldGender
			case ageRestricted(s):
				return HoldAge
			case tribeRestricted(s):
				return HoldTribe
			case religionRestricted(s):
				return HoldReligion
			}
		}
	}
	return ""
}

func genderRestricted(sentence string) bool {
	cleaned := genderInclusiveRe.ReplaceAllString(sentence, " ")
	return genderRestrictionRe.MatchString(cleaned) ||
		genderRoleRe.MatchString(cleaned) ||
		genderSwahiliRe.MatchString(cleaned)
}

func ageRestricted(sentence string) bool {
	return ageFieldRe.MatchString(sentence) ||
		ageRangeRe.MatchString(sentence) ||
		ageMustBeRe.MatchString(sentence) ||
		ageYoungRe.MatchString(sentence)
}

func tribeRestricted(sentence string) bool {
	if tribeFieldRe.MatchString(sentence) || tribeNamedRe.MatchString(sentence) {
		return true
	}
	return tribeWordRe.MatchString(sentence) && tribeRestrictionRe.MatchString(sentence)
}

func religionRestricted(sentence string) bool {
	return religionRestrictionRe.MatchString(sentence)
}
