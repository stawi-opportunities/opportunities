package seeds

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/attribution"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/oracleorc"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/pdfadverts"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/workday"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
)

const (
	repoSeedsDir   = "../../seeds"
	repoKindsDir   = "../../definitions/opportunity-kinds"
	repoRecipesDir = "../../definitions/stock-recipes"
)

type seedAt struct {
	file  string
	index int
	SeedEntry
}

func loadRepoSeeds(t *testing.T) []seedAt {
	t.Helper()
	var out []seedAt
	err := filepath.WalkDir(repoSeedsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".json") {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // repo fixture
		if err != nil {
			return err
		}
		var entries []SeedEntry
		if err := json.Unmarshal(raw, &entries); err != nil {
			t.Errorf("%s: %v", path, err)
			return nil
		}
		for i, e := range entries {
			out = append(out, seedAt{file: path, index: i, SeedEntry: e})
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, out)
	return out
}

var isoCountry = regexp.MustCompile(`^[A-Z]{2}$`)

// Every seed must load in the setup Job: a known engine and kinds, a valid
// priority, an ISO-2 country (the catalogue stores ISO-2; a country name
// would be stored as text and never match a seeker's country), a stock
// recipe that exists and validates when one is named or required, and a
// (type, base_url) pair no other seed uses, since seeds are inserted once
// by that pair and a duplicate is silently dropped.
func TestRepoSeedsAreLoadable(t *testing.T) {
	reg, err := opportunity.LoadFromDir(repoKindsDir)
	require.NoError(t, err)
	require.NoError(t, stock.LoadDir(repoRecipesDir))

	seen := map[string]string{}
	for _, s := range loadRepoSeeds(t) {
		where := fmt.Sprintf("%s entry %d", s.file, s.index)
		t.Run(s.file+"/"+s.BaseURL, func(t *testing.T) {
			require.Truef(t, domain.IsKnownSourceType(s.SourceType), "%s: engine %q", where, s.SourceType)
			_, err := s.Priority.toDomain()
			require.NoError(t, err)

			u, err := url.Parse(s.BaseURL)
			require.NoError(t, err)
			require.Equal(t, "https", u.Scheme, "base_url must be https")
			require.NotEmpty(t, u.Host)

			if s.Country != "" {
				require.Regexp(t, isoCountry, s.Country, "country must be ISO 3166-1 alpha-2")
			}
			kinds := s.Kinds
			if len(kinds) == 0 {
				kinds = []string{"job"}
			}
			for _, k := range kinds {
				_, ok := reg.Lookup(k)
				require.Truef(t, ok, "unknown kind %q", k)
			}

			if s.Recipe != "" {
				rec := stock.Get(s.Recipe)
				require.NotNilf(t, rec, "stock recipe %q not found in %s", s.Recipe, repoRecipesDir)
				if rec.Kind.Mode == "fixed" {
					require.Containsf(t, kinds, rec.Kind.Fixed, "recipe emits %q but the seed declares %v", rec.Kind.Fixed, kinds)
				}
			} else if s.SourceType == domain.SourceAPI && !strings.EqualFold(s.Status, "paused") {
				_, rec := stock.LookupByBaseURL(s.BaseURL)
				require.NotNil(t, rec, "an active api seed needs a stock recipe")
			}

			key := string(s.SourceType) + " " + s.BaseURL
			if prev, dup := seen[key]; dup {
				t.Fatalf("(type, base_url) %q seeded twice: %s and %s", key, prev, where)
			}
			seen[key] = where
		})
	}
}

// Seeds added for African coverage: each names its stock recipe, has a
// country unless it is a multi-country ATS feed, and its recipe paces its
// own host (delay_ms) on top of the crawler's per-host interval.
func TestAfricanCoverageSeedsArePaced(t *testing.T) {
	require.NoError(t, stock.LoadDir(repoRecipesDir))
	files := []string{
		filepath.Join(repoSeedsDir, "africa", "myjobmag-sitemaps.json"),
		filepath.Join(repoSeedsDir, "ngo", "reliefweb.json"),
		filepath.Join(repoSeedsDir, "ats", "greenhouse-africa.json"),
		filepath.Join(repoSeedsDir, "africa", "ea-boards.json"),
		filepath.Join(repoSeedsDir, "ats", "successfactors-africa.json"),
		filepath.Join(repoSeedsDir, "ats", "employers-africa.json"),
		filepath.Join(repoSeedsDir, "ats", "icims-africa.json"),
		filepath.Join(repoSeedsDir, "africa", "west-southern-boards.json"),
		filepath.Join(repoSeedsDir, "africa", "ea-boards-batch4.json"),
		filepath.Join(repoSeedsDir, "africa", "africa-boards-batch4.json"),
		filepath.Join(repoSeedsDir, "ats", "successfactors-africa-batch4.json"),
		filepath.Join(repoSeedsDir, "africa", "gov-erecruitment.json"),
		filepath.Join(repoSeedsDir, "africa", "ea-boards-batch5.json"),
		filepath.Join(repoSeedsDir, "ats", "recruitee-africa.json"),
	}
	for _, f := range files {
		raw, err := os.ReadFile(f) //nolint:gosec // repo fixture
		require.NoError(t, err)
		var entries []SeedEntry
		require.NoError(t, json.Unmarshal(raw, &entries))
		require.NotEmpty(t, entries, f)
		for _, e := range entries {
			require.NotEmptyf(t, e.Recipe, "%s %s: no recipe", f, e.BaseURL)
			rec := stock.Get(e.Recipe)
			require.NotNil(t, rec)
			require.GreaterOrEqualf(t, rec.List.Pagination.DelayMs, 1000, "%s: recipe %s must pace its host", f, e.Recipe)
			require.GreaterOrEqualf(t, e.CrawlIntervalSec, 12*3600, "%s: crawl interval below the 12h floor", e.BaseURL)
			// A multi-country board (an api feed, or a global employer's
			// board the Africa filter narrows) takes each listing's own
			// country; a single-country board names it.
			if e.SourceType != domain.SourceAPI && rec.List.LocationFilter == "" && rec.List.LinkFilter == "" {
				require.Regexpf(t, isoCountry, e.Country, "%s: country", e.BaseURL)
			}
		}
	}
}

// Every retired source is a seeded row with a different-type replacement
// seed on the same base URL, so the retirement never leaves a board
// uncrawled; a dropped board (given up, not replaced) is no longer seeded,
// nor is any source of a retired engine type.
func TestRetirementsNameSeededRowsWithReplacements(t *testing.T) {
	list, err := Retirements()
	require.NoError(t, err)
	require.NotEmpty(t, list)
	seeded := map[string]bool{}
	byURL := map[string][]domain.SourceType{}
	for _, s := range loadRepoSeeds(t) {
		seeded[string(s.SourceType)+" "+s.BaseURL] = true
		byURL[s.BaseURL] = append(byURL[s.BaseURL], s.SourceType)
	}
	for _, r := range list {
		require.LessOrEqual(t, len(r.ID), 52, r.ID)
		require.NotEmpty(t, r.Reason)
		for _, typ := range r.SourceTypes {
			require.Truef(t, r.Dropped, "%s: an engine-type retirement drops the engine", r.ID)
			for _, s := range loadRepoSeeds(t) {
				require.NotEqualf(t, typ, s.SourceType, "%s: %s is still seeded", r.ID, s.BaseURL)
			}
		}
		for _, s := range r.Sources {
			if r.Dropped {
				require.Falsef(t, seeded[string(s.SourceType)+" "+s.BaseURL], "%s: dropped %s is still seeded", r.ID, s.BaseURL)
				continue
			}
			require.Truef(t, seeded[string(s.SourceType)+" "+s.BaseURL], "%s: %s %s is not a seed", r.ID, s.SourceType, s.BaseURL)
			replaced := false
			for _, typ := range byURL[s.BaseURL] {
				if typ != s.SourceType {
					replaced = true
				}
			}
			require.Truef(t, replaced, "%s: %s has no replacement seed", r.ID, s.BaseURL)
		}
	}
}

// A retirement taken back (unretired.json) no longer lists the source it
// resumes, so the two never fight, and the resumed source is still seeded
// (a fresh environment crawls it too).
func TestUnretirementsResumeSeededSourcesNoLongerRetired(t *testing.T) {
	list, err := Unretirements()
	require.NoError(t, err)
	require.NotEmpty(t, list)
	retired, err := Retirements()
	require.NoError(t, err)
	stillRetired := map[string]bool{}
	for _, r := range retired {
		for _, s := range r.Sources {
			stillRetired[r.ID+" "+string(s.SourceType)+" "+s.BaseURL] = true
		}
	}
	seeded := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		seeded[string(s.SourceType)+" "+s.BaseURL] = true
	}
	for _, u := range list {
		require.NotEmpty(t, u.RetirementID)
		require.NotEmpty(t, u.Reason)
		require.NotEmpty(t, u.Sources, u.RetirementID)
		for _, s := range u.Sources {
			key := string(s.SourceType) + " " + s.BaseURL
			require.Falsef(t, stillRetired[u.RetirementID+" "+key], "%s still retires %s", u.RetirementID, key)
			require.Truef(t, seeded[key], "%s: un-retired %s is not seeded", u.RetirementID, key)
		}
	}
}

// Africa first, not only (owner, 2026-11-30): the global boards already
// live (RemoteOK, Jobicy) are seeded and not retired; their listings keep
// being sighted, and the attribution their terms ask is recorded. Arbeitnow
// stays retired (owner, 2026-12-01: its API terms ask a commercial fee).
func TestGlobalBoardsAlreadyLiveAreKept(t *testing.T) {
	retired, err := Retirements()
	require.NoError(t, err)
	retiredURL := map[string]string{}
	for _, r := range retired {
		for _, s := range r.Sources {
			retiredURL[s.BaseURL] = r.ID
		}
	}
	seeded := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		seeded[string(s.SourceType)+" "+s.BaseURL] = true
	}
	for _, base := range []string{"https://remoteok.com", "https://jobicy.com"} {
		require.Truef(t, seeded[string(domain.SourceAPI)+" "+base], "%s is seeded", base)
		require.Emptyf(t, retiredURL[base], "%s retires %s", retiredURL[base], base)
	}
	require.Equal(t, "themuse-arbeitnow-2026-11", retiredURL["https://arbeitnow.com"], "Arbeitnow stays retired")
	require.False(t, seeded[string(domain.SourceAPI)+" https://arbeitnow.com"], "Arbeitnow is not seeded")

	unretired, err := Unretirements()
	require.NoError(t, err)
	for _, u := range unretired {
		require.NotEmptyf(t, u.Attribution, "%s: record the attribution the boards' terms ask", u.RetirementID)
		for _, s := range u.Sources {
			require.NotEqual(t, "https://arbeitnow.com", s.BaseURL, "Arbeitnow is not taken back")
		}
	}
}

// Africa first, not only: the Workday boards crawled before the Africa
// filter keep every posting; every board seeded since (global employers
// added for their African postings) is Africa-filtered, so its postings
// elsewhere, never crawled, stay out. The one exception is a board on
// workday.worldwideSectorBoards (sectors the owner asked for worldwide,
// 2026-12-04), which keeps every posting.
func TestWorkdayAfricaFilterOnlyOnBoardsAddedForAfrica(t *testing.T) {
	before := map[string]bool{
		"https://absa.wd3.myworkdayjobs.com/ABSAcareersite":                  true,
		"https://oldmutual.wd3.myworkdayjobs.com/Old_Mutual_Careers":         true,
		"https://oldmutual.wd3.myworkdayjobs.com/Old_Mutual_Early_Careers":   true,
		"https://firstrand.wd3.myworkdayjobs.com/FRB":                        true,
		"https://wd1.myworkdaysite.com/recruiting/abinbev/SAB":               true,
		"https://wd1.myworkdaysite.com/recruiting/abinbev/NGA":               true,
		"https://wd1.myworkdaysite.com/recruiting/abinbev/UGA":               true,
		"https://wd3.myworkdaysite.com/recruiting/wfp/job_openings":          true,
		"https://path.wd1.myworkdayjobs.com/External":                        true,
		"https://worldvision.wd1.myworkdayjobs.com/WorldVisionInternational": true,
		"https://unhcr.wd3.myworkdayjobs.com/External":                       true,
		"https://microsoft.wd5.myworkdayjobs.com/en-US/microsoft_careers":    true,
	}
	for _, s := range loadRepoSeeds(t) {
		if s.SourceType != domain.SourceWorkday {
			continue
		}
		b, err := workday.ParseBoard(s.BaseURL)
		require.NoError(t, err)
		if b.WorldwideSector() {
			// Added worldwide for a sector the owner asked for (aviation,
			// shipping, logistics; 2026-12-04): never Africa-filtered.
			require.Falsef(t, b.AfricaFiltered(), "%s: a worldwide sector board is not Africa-filtered", s.BaseURL)
			require.Falsef(t, before[s.BaseURL], "%s: a worldwide sector board is a new board", s.BaseURL)
			continue
		}
		require.Equalf(t, !before[s.BaseURL], b.AfricaFiltered(), "%s: Africa filter", s.BaseURL)
	}
}

// Every source credit (pkg/attribution) names a seeded source, and every
// un-retired source whose terms set attribution duties has a credit, so its
// listings' pages show it.
func TestSourceCreditsNameSeededSources(t *testing.T) {
	credits := attribution.Credits()
	seeded := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		seeded[string(s.SourceType)+" "+s.BaseURL] = true
	}
	credited := map[string]bool{}
	for _, c := range credits {
		key := c.SourceType + " " + c.BaseURL
		require.Truef(t, seeded[key], "credit %s: %s is not seeded", c.Name, key)
		credited[key] = true
	}
	unretired, err := Unretirements()
	require.NoError(t, err)
	for _, u := range unretired {
		if len(u.Attribution) == 0 {
			continue
		}
		for _, s := range u.Sources {
			key := string(s.SourceType) + " " + s.BaseURL
			require.Truef(t, credited[key], "%s: %s owes attribution but has no credit in pkg/attribution", u.RetirementID, key)
		}
	}
}

// Workday seeds name one career site each, in a form the connector reads.
func TestWorkdaySeedsNameACareerSite(t *testing.T) {
	for _, s := range loadRepoSeeds(t) {
		if s.SourceType != domain.SourceWorkday {
			continue
		}
		_, err := workday.ParseBoard(s.BaseURL)
		require.NoErrorf(t, err, "%s entry %d", s.file, s.index)
	}
}

// Oracle Recruiting Cloud seeds name one career site each, in a form the
// engine reads.
func TestOracleORCSeedsNameACareerSite(t *testing.T) {
	n := 0
	for _, s := range loadRepoSeeds(t) {
		if s.SourceType != domain.SourceOracleORC {
			continue
		}
		n++
		_, err := oracleorc.ParseBoard(s.BaseURL)
		require.NoErrorf(t, err, "%s entry %d", s.file, s.index)
		require.GreaterOrEqualf(t, s.CrawlIntervalSec, 12*3600, "%s: crawl interval below the 12h floor", s.BaseURL)
	}
	require.Positive(t, n)
}

// Every pdf_adverts seed has a publisher profile (the engine refuses a
// source without one) whose country matches, and every profile is seeded.
func TestPDFAdvertSeedsHaveProfiles(t *testing.T) {
	profiles, err := pdfadverts.LoadProfiles()
	require.NoError(t, err)
	seeded := map[string]bool{}
	for _, s := range loadRepoSeeds(t) {
		if s.SourceType != domain.SourcePDFAdverts {
			continue
		}
		p, ok := profiles[s.BaseURL]
		require.Truef(t, ok, "%s entry %d: no pdf_adverts profile for %s", s.file, s.index, s.BaseURL)
		require.Equalf(t, p.Country, s.Country, "%s: seed and profile countries differ", s.BaseURL)
		require.GreaterOrEqualf(t, s.CrawlIntervalSec, 12*3600, "%s: crawl interval below the 12h floor", s.BaseURL)
		seeded[s.BaseURL] = true
	}
	for base := range profiles {
		require.Truef(t, seeded[base], "profile for %s has no seed", base)
	}
}

// No seed names an Oracle career site on the crawl policy's deny list (the
// same list the shared HTTP client refuses at fetch time).
func TestNoSeedForAnORCSiteWhoseTermsForbidIt(t *testing.T) {
	sites := crawlpolicy.ForbiddenOracleSites()
	require.NotEmpty(t, sites)
	for _, s := range loadRepoSeeds(t) {
		for _, site := range sites {
			if site.Matches(s.BaseURL) {
				t.Errorf("%s entry %d seeds %s: %s (%s)", s.file, s.index, s.BaseURL, site.Employer, site.Terms)
			}
		}
	}
}
