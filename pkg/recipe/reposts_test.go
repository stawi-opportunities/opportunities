package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestCollapseRepostsKeepsTheOldestCopyOfTheSameAdvert(t *testing.T) {
	it := func(url, employer, title, desc string) domain.ExternalOpportunity {
		return domain.ExternalOpportunity{ApplyURL: url, IssuingEntity: employer, Title: title, Description: desc}
	}
	const ad = "Driver, Nairobi. Apply by 4 December."
	items := []domain.ExternalOpportunity{
		it("new", "KEMRI", "KEMRI Hiring", ad),
		it("other", "KEMRI", "60 Vacancies Open At KEMRI", ad),
		it("noemployer", "", "KEMRI Hiring", ad),
		it("newbatch", "KEMRI", "KEMRI Hiring", "Nurse, Kisumu. Apply by 9 December."),
		it("old", "Kemri ", "KEMRI  Hiring", "driver,  nairobi.\nApply by 4 December."),
		it("nodesc", "KEMRI", "KEMRI Hiring", ""),
		it("noemployer2", "", "KEMRI Hiring", ad),
	}
	var got []string
	for _, x := range collapseReposts(items) {
		got = append(got, x.ApplyURL)
	}
	assert.Equal(t, []string{"other", "noemployer", "newbatch", "old", "nodesc", "noemployer2"}, got,
		"the repost of the same advert goes; a new batch under the same generic title stays")
}
