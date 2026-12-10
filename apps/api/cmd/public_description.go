package main

import (
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

// snippetRunes bounds a search result's description snippet.
const snippetRunes = 280

// peeled reports whether the model peel produced the listing's public
// description (marker ok or none): the instructions already sit in
// how_to_apply. Every other state (no marker, pending, stale, failed) may
// hold the raw text, whatever HOW_TO_APPLY_UNPEELED_MODE published.
func peeled(j job) bool {
	mark, _ := j.Attributes[jobqueue.PeelMarkKey].(string)
	return mark == jobqueue.PeelOK || mark == jobqueue.PeelNone
}

// publicDescription is the description the public may see and whether the
// listing has subscriber-only application instructions. Job posts never
// show contacts, whatever the peel state: a peeled description is masked
// inline (redact.Contacts) in case the model let a contact through; any
// other is peeled deterministically (extraction.DeterministicPeel), and what
// that split off counts as instructions, which subscribers read on
// GET /me/opportunities/{id}/apply.
func publicDescription(j job) (description string, hasHowToApply bool) {
	if peeled(j) {
		return redact.Contacts(j.Description), j.HasHowToApply
	}
	public, how := extraction.DeterministicPeel(j.Description)
	if public == "" && j.Description != "" {
		public = jobqueue.HeldPlaceholder
	}
	return public, j.HasHowToApply || how != ""
}

// publicSnippet is the search-result snippet: the opening of the public
// description as plain text. The contact guard runs before the cut, so a
// number is never cut in half and left partly visible.
func publicSnippet(j job) string {
	if peeled(j) {
		return buildSnippet(redact.Contacts(j.Description))
	}
	return extraction.PublicSnippetText(j.Description, snippetRunes)
}
