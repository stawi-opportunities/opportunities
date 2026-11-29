package service

import (
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

func TestHonestFetch(t *testing.T) {
	api := &recipe.Recipe{Acquisition: "api", List: recipe.ListRule{Mode: "api"}}
	sitemap := &recipe.Recipe{Acquisition: "structured_data", List: recipe.ListRule{Mode: "sitemap"}}
	listing := &recipe.Recipe{Acquisition: "structured_data", List: recipe.ListRule{Mode: "selector"}}
	cases := []struct {
		name       string
		typ        domain.SourceType
		rec        *recipe.Recipe
		usedRecipe bool
		want       bool
	}{
		{"api recipe", domain.SourceAPI, api, true, true},
		{"sitemap recipe on a sitemap source", domain.SourceSitemap, sitemap, true, true},
		{"sitemap recipe on an html source", domain.SourceGenericHTML, sitemap, true, true},
		{"listing recipe on a sitemap source", domain.SourceSitemap, listing, true, false},
		{"listing recipe", domain.SourceGenericHTML, listing, true, false},
		{"sitemap connector", domain.SourceSitemap, nil, false, true},
		{"workday connector", domain.SourceWorkday, nil, false, true},
		{"smartrecruiters connector", domain.SourceSmartRecruitersAPI, nil, false, true},
		{"json-ld html connector", domain.SourceSchemaOrg, nil, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := honestFetch(tc.typ, tc.rec, tc.usedRecipe); got != tc.want {
				t.Fatalf("honestFetch = %v, want %v", got, tc.want)
			}
		})
	}
}
