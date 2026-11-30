package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestCollapseRepostsKeepsTheOldestCopy(t *testing.T) {
	it := func(url, employer, title string) domain.ExternalOpportunity {
		return domain.ExternalOpportunity{ApplyURL: url, IssuingEntity: employer, Title: title}
	}
	items := []domain.ExternalOpportunity{
		it("new", "KEMRI", "KEMRI Hiring"),
		it("other", "KEMRI", "60 Vacancies Open At KEMRI"),
		it("noemployer", "", "KEMRI Hiring"),
		it("old", "Kemri ", "KEMRI  Hiring"),
		it("noemployer2", "", "KEMRI Hiring"),
	}
	var got []string
	for _, x := range collapseReposts(items) {
		got = append(got, x.ApplyURL)
	}
	assert.Equal(t, []string{"other", "noemployer", "old", "noemployer2"}, got)
}
