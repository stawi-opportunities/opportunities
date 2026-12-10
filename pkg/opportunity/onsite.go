package opportunity

import (
	"regexp"
	"strings"
)

// onSiteCategories are the job categories whose work is done at a place:
// a home, a farm, a gate, a kitchen, a site, a vehicle.
var onSiteCategories = map[string]bool{
	"domestic-work": true, "agriculture": true, "cleaning": true, "driving": true,
	"construction": true, "casual-labour": true, "trades": true, "beauty": true,
	"security": true, "hospitality": true,
}

// careWork is hands-on care, which the health category holds beside work
// that can be remote (telehealth, medical writing).
var careWork = regexp.MustCompile(`(?i)\b(care ?givers?|care workers?|care assistants?|carers?|home care|elderly care)\b`)

// frenchOnSite is on-site work as francophone boards title it (the job
// taxonomy is English and Swahili): a guard, a cleaner, a site or kitchen
// chef.
var frenchOnSite = regexp.MustCompile(`(?i)\bagents?\s+(de\s+|d['’]\s*)(s[ée]curit[ée]|entretien|nettoyage|gardiennage|surveillance)|\bchef\s+de\s+(cuisine|partie|rang|chantier)\b`)

// remoteCapableRole marks a title in an on-site category whose role can be
// done remotely: a software or device driver engineer, a travel consultant
// or reservations agent, an intelligence analyst, a dispatcher, an
// agronomist, a French "chef de projet". A security agent, a detective, a
// CCTV operator or a "chef de cuisine" is on-site work and is not listed.
var remoteCapableRole = regexp.MustCompile(`(?i)\b(software|developer|engineer|engineering|programmer|firmware|kernel|device|analyst|consultant|(travel|reservations?|booking|ticketing) agents?|intelligence|dispatchers?|agronomist|extension officer|agricultural officer|chef de projets?)\b`)

// remotePlace is a remote place, not remote work ("Driver - Remote Areas").
var remotePlace = regexp.MustCompile(`(?i)\bremote[\s-]+(areas?|locations?|sites?|camps?|regions?|villages?|places?|parts?|counties|county|districts?)\b`)

// remoteWork is a title saying the job itself is remote.
var remoteWork = regexp.MustCompile(`(?i)\b(remote|remotely|work(ing)?[\s-]*from[\s-]*home|wfh|home[\s-]*based|telecommut\w*)\b`)

// homeBased is "home-based", which in an on-site occupation is work at the
// client's home ("home-based caregiver"), not remote work.
var homeBased = regexp.MustCompile(`(?i)\bhome[\s-]*based\b`)

// ExplicitRemote reports whether text says outright that the work is remote
// or from home. A remote place ("remote areas") does not count.
func ExplicitRemote(text string) bool {
	return remoteWork.MatchString(remotePlace.ReplaceAllString(text, " "))
}

// OnSiteOccupation reports whether a job's title, or the occupation the
// source files it under (attrs["occupation"]), is work done at a place:
// house help, nanny, cook, driver, watchman, security guard, farm worker,
// cleaner, caregiver, labourer, a trade (the on-site categories of the job
// taxonomy).
func OnSiteOccupation(title string, attrs map[string]any) bool {
	// A remote-capable title decides: "Software Engineer" filed under a
	// source's "Driver" occupation is still a software engineer.
	if remoteCapableRole.MatchString(title) {
		return false
	}
	texts := []string{title}
	if occ, ok := attrs["occupation"].(string); ok {
		texts = append(texts, occ)
	}
	for _, text := range texts {
		if strings.TrimSpace(text) == "" || remoteCapableRole.MatchString(text) {
			continue
		}
		if careWork.MatchString(text) || frenchOnSite.MatchString(text) || onSiteCategories[ClassifyCategory("job", text)] {
			return true
		}
	}
	return false
}

// RemoteImplausible reports whether a remote flag on a listing is not to
// be believed: a job in an on-site occupation whose title does not say it
// is remote. Sources mark such jobs remote by mistake (NEAIMS sends
// workStyle "Remote" for live-in housemaids in Riyadh), and location text
// such as "Anywhere in the Gulf" is not remote work either.
func RemoteImplausible(kind, title string, attrs map[string]any) bool {
	if kind != "job" || ExplicitRemote(homeBased.ReplaceAllString(title, " ")) {
		return false
	}
	return OnSiteOccupation(title, attrs)
}
