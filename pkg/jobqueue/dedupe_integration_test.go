//go:build integration

package jobqueue_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type listing struct {
	company, title, city, location, country string
	remote                                  bool
}

var nairobiEngineer = listing{company: "Acme Ltd", title: "Backend Engineer", city: "Nairobi", location: "Nairobi, Kenya", country: "KE"}

var observations int

// observeListing ingests one board posting (source, hard key) of l and returns the
// canonical it was stored under.
func (d *dualDB) observeListing(t *testing.T, source, hardKey string, l listing) string {
	t.Helper()
	observations++
	item := d.enqueueAndClaim(t, source, hardKey, fmt.Sprintf("o%d", observations))
	// The board's posting id is stable across re-crawls.
	id, err := d.store.Complete(d.ctx, item, d.canonical(source, hardKey, "x"+hardKey, l))
	require.NoError(t, err)
	return id
}

func (d *dualDB) canonical(source, hardKey, external string, l listing) jobqueue.Canonical {
	return jobqueue.Canonical{
		CandidateID: "c" + source + hardKey, HardKey: hardKey, Kind: "job", SourceID: source, ExternalID: external,
		Title: l.title, IssuingEntity: l.company, Country: l.country, City: l.city, Remote: l.remote,
		Description: "A description of the role.", ApplyURL: "https://" + source + ".example/" + external,
		SeenAt:     time.Now().UTC(),
		Attributes: map[string]any{"location_text": l.location, "country": l.country},
	}
}

func (d *dualDB) count(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, d.product.Raw(query, args...).Scan(&n).Error)
	return n
}

func TestDedupe_SameListingOnTwoBoardsIsOneCanonical(t *testing.T) {
	d := newDualDB(t)
	first := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	other := nairobiEngineer
	other.company, other.title, other.city, other.location = "ACME", "BACKEND ENGINEER", "", "Nairobi"
	second := d.observeListing(t, "boardb", "hk-b", other)

	require.Equal(t, first, second, "a second board's listing joins the first board's canonical")
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))
	require.EqualValues(t, 2, d.count(t, `SELECT count(*) FROM opportunity_sources WHERE canonical_id = ?`, first))
	require.EqualValues(t, 2, d.count(t, `SELECT count(*) FROM opportunity_identities WHERE canonical_id = ?`, first))

	// Each board keeps its own identity: a re-crawl of either lands on the
	// same canonical without consulting the dedupe key.
	require.Equal(t, first, d.observeListing(t, "boardb", "hk-b", other))
	require.Equal(t, first, d.observeListing(t, "boarda", "hk-a", nairobiEngineer))
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))
}

func TestDedupe_DistinctListingsStayApart(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		listing listing
	}{
		{"other city", "boardb", listing{company: "Acme", title: "Backend Engineer", city: "Mombasa", location: "Mombasa", country: "KE"}},
		{"other country", "boardb", listing{company: "Acme", title: "Backend Engineer", city: "Nairobi", location: "Nairobi", country: "UG"}},
		{"other title", "boardb", listing{company: "Acme", title: "Frontend Engineer", city: "Nairobi", location: "Nairobi", country: "KE"}},
		{"no employer", "boardb", listing{title: "Backend Engineer", city: "Nairobi", location: "Nairobi", country: "KE"}},
		{"other town on the same board", "boarda", listing{company: "Acme", title: "Backend Engineer", city: "Kisumu", location: "Kisumu", country: "KE"}},
		{"one-word employer prefix", "boardb", listing{company: "Acme Holdings", title: "Backend Engineer", location: "Kenya", country: "KE"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDualDB(t)
			base := nairobiEngineer
			if c.name == "no employer" {
				base.company = ""
			}
			first := d.observeListing(t, "boarda", "hk-1", base)
			second := d.observeListing(t, c.source, "hk-2", c.listing)
			require.NotEqual(t, first, second)
			require.EqualValues(t, 2, d.count(t, `SELECT count(*) FROM opportunities`))
		})
	}
}

// A closed or hidden canonical is not revived by a re-posting elsewhere; the
// new canonical takes over the dedupe key, so a third board joins it.
func TestDedupe_HiddenCanonicalIsNotRevived(t *testing.T) {
	d := newDualDB(t)
	old := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'closed' WHERE canonical_id = ?`, old).Error)

	fresh := d.observeListing(t, "boardb", "hk-b", nairobiEngineer)
	require.NotEqual(t, old, fresh)
	h, _ := d.hidden(t, old)
	require.True(t, h, "the closed canonical stays hidden")

	third := d.observeListing(t, "boardc", "hk-c", nairobiEngineer)
	require.Equal(t, fresh, third)
}

func TestDedupe_SmokeSourceNeverMerges(t *testing.T) {
	d := newDualDB(t)
	real := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	smoke := d.observeListing(t, jobqueue.SmokeTestSourceID, "hks", nairobiEngineer)
	require.NotEqual(t, real, smoke)
	h, _ := d.hidden(t, smoke)
	require.True(t, h)
	h, _ = d.hidden(t, real)
	require.False(t, h)
}

// Canonicals stored before dedupe keys existed register theirs when next
// observed, so a later board joins them.
func TestDedupe_ExistingCanonicalRegistersOnReobservation(t *testing.T) {
	d := newDualDB(t)
	old := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	require.NoError(t, d.product.Exec(`DELETE FROM opportunity_dedupe_keys`).Error)

	require.Equal(t, old, d.observeListing(t, "boarda", "hk-a", nairobiEngineer))
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE canonical_id = ?`, old))
	require.Equal(t, old, d.observeListing(t, "boardb", "hk-b", nairobiEngineer))
}

// Two boards' first sightings of one listing, completed at the same time,
// still make one canonical (advisory lock on the dedupe key).
func TestDedupe_ConcurrentFirstSightingsMakeOneCanonical(t *testing.T) {
	d := newDualDB(t)
	const boards = 6
	items := make([]jobqueue.Item, boards)
	cans := make([]jobqueue.Canonical, boards)
	for i := range boards {
		src := "board" + string(rune('a'+i))
		ext := src + "-hk"
		items[i] = d.enqueueAndClaim(t, src, "hk-"+src, ext)
		cans[i] = d.canonical(src, "hk-"+src, ext, nairobiEngineer)
	}
	var wg sync.WaitGroup
	errs := make([]error, boards)
	for i := range boards {
		wg.Go(func() { _, errs[i] = d.store.Complete(d.ctx, items[i], cans[i]) })
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))
	require.EqualValues(t, boards, d.count(t, `SELECT count(*) FROM opportunity_sources`))
}

func TestComplete_StoresCountryAsAlpha2(t *testing.T) {
	d := newDualDB(t)
	l := listing{company: "Bank", title: "Teller", location: "Johannesburg", country: "SOUTH AFRICA"}
	id := d.observeListing(t, "boarda", "hk-za", l)
	var row struct {
		Country     string
		AttrCountry string
	}
	require.NoError(t, d.product.Raw(`SELECT country, attributes->>'country' AS attr_country FROM opportunities WHERE canonical_id = ?`, id).Scan(&row).Error)
	require.Equal(t, "ZA", row.Country)
	require.Equal(t, "ZA", row.AttrCountry)

	// A value naming no country is not stored as one.
	l2 := listing{company: "Bank", title: "Clerk", location: "Somewhere", country: "Remote"}
	id2 := d.observeListing(t, "boarda", "hk-x", l2)
	var country *string
	require.NoError(t, d.product.Raw(`SELECT country FROM opportunities WHERE canonical_id = ?`, id2).Scan(&country).Error)
	require.Nil(t, country)
}

func (d *dualDB) rowOf(t *testing.T, id string) (title, applyURL string) {
	t.Helper()
	var r struct{ Title, ApplyURL string }
	require.NoError(t, d.product.Raw(`SELECT title, apply_url FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
	return r.Title, r.ApplyURL
}

// A posting already known by its hard key still claims the dedupe-key
// guard: it re-registers the key, which must not interleave with another
// board's first sighting of the listing.
func TestDedupe_KnownPostingTakesTheKeyLock(t *testing.T) {
	d := newDualDB(t)
	id := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	var key string
	require.NoError(t, d.product.Raw(`SELECT dedupe_key FROM opportunity_dedupe_keys WHERE canonical_id = ?`, id).Scan(&key).Error)
	require.NotEmpty(t, key)

	holder := d.product.Begin()
	require.NoError(t, dataguard.Claim(holder, "dedupe:"+key))

	item := d.enqueueAndClaim(t, "boarda", "hk-a", "again")
	done := make(chan error, 1)
	go func() {
		_, err := d.store.Complete(d.ctx, item, d.canonical("boarda", "hk-a", "xhk-a", nairobiEngineer))
		done <- err
	}()
	select {
	case err := <-done:
		_ = holder.Rollback()
		t.Fatalf("a known posting completed while its dedupe key was locked (err=%v)", err)
	case <-time.After(500 * time.Millisecond):
	}
	require.NoError(t, holder.Commit().Error)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("Complete did not finish once the lock was released")
	}
}

// A posting whose title or place changed retires the key it registered
// before, so the old listing text no longer attracts other boards' postings.
func TestDedupe_ChangedListingRetiresItsOldKey(t *testing.T) {
	d := newDualDB(t)
	id := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	renamed := nairobiEngineer
	renamed.title = "Principal Engineer"
	require.Equal(t, id, d.observeListing(t, "boarda", "hk-a", renamed))
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE canonical_id = ?`, id),
		"only the current listing's key remains")

	require.NotEqual(t, id, d.observeListing(t, "boardb", "hk-b", nairobiEngineer), "the old title no longer joins")
	require.Equal(t, id, d.observeListing(t, "boardc", "hk-c", renamed), "the new title does")

	// A listing that stops qualifying for a key (vague place) drops it.
	vague := renamed
	vague.city, vague.location = "", "Multiple Locations"
	require.Equal(t, id, d.observeListing(t, "boarda", "hk-a", vague))
	require.EqualValues(t, 0, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE canonical_id = ? AND hard_key = 'hk-a'`, id))
}

// The board that joined a canonical through the dedupe key does not rewrite
// its title or apply link on every sighting; the creating board still can.
func TestDedupe_JoiningBoardDoesNotFlipFlopTheRow(t *testing.T) {
	d := newDualDB(t)
	id := d.observeListing(t, "boarda", "hk-a", nairobiEngineer)
	title, applyURL := d.rowOf(t, id)
	require.Equal(t, "Backend Engineer", title)

	other := nairobiEngineer
	other.company, other.title = "ACME", "BACKEND ENGINEER"
	require.Equal(t, id, d.observeListing(t, "boardb", "hk-b", other))
	require.Equal(t, id, d.observeListing(t, "boardb", "hk-b", other))
	gotTitle, gotURL := d.rowOf(t, id)
	require.Equal(t, title, gotTitle, "the joiner keeps the creator's title")
	require.Equal(t, applyURL, gotURL, "the joiner keeps the creator's apply link")

	edited := nairobiEngineer
	edited.title = "Backend  Engineer"
	require.Equal(t, id, d.observeListing(t, "boarda", "hk-a", edited))
	gotTitle, _ = d.rowOf(t, id)
	require.Equal(t, "Backend  Engineer", gotTitle, "the creating board's edits still apply")
}

// A canonical registered under the pre-merge dedupe key (the old normaliser
// kept apostrophes) is still joined by another board after the change, and
// its next sighting swaps the old key for the new one.
func TestDedupe_CanonicalUnderLegacyKeyStillMerges(t *testing.T) {
	d := newDualDB(t)
	l := nairobiEngineer
	l.company = "St. Mary's Hospital"
	first := d.observeListing(t, "boarda", "hk-a", l)

	legacy := domain.LegacyDedupeKey("job", l.company, l.title, "nairobi", "KE")
	require.NotEmpty(t, legacy, "fixture must differ between normalisers")
	require.NoError(t, d.product.Exec(`UPDATE opportunity_dedupe_keys SET dedupe_key = ? WHERE canonical_id = ?`, legacy, first).Error)

	require.Equal(t, first, d.observeListing(t, "boardb", "hk-b", l), "board B joins through the legacy key")
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))

	require.Equal(t, first, d.observeListing(t, "boarda", "hk-a", l))
	require.EqualValues(t, 0, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE dedupe_key = ?`, legacy),
		"the posting's re-sighting retires the legacy key")
	require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE canonical_id = ?`, first))
}

// One canonical owning both the current and the legacy key counts once: a
// third board joins it instead of forking a new canonical. The legacy row has
// no hard key (a row written before hard keys were recorded), so only the
// re-registration of the current key may retire it.
func TestDedupe_CanonicalOwningBothKeysIsOneOwner(t *testing.T) {
	for _, nullHardKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("null_hard_key=%v", nullHardKey), func(t *testing.T) {
			d := newDualDB(t)
			l := nairobiEngineer
			l.company = "St. Mary's Hospital"
			first := d.observeListing(t, "boarda", "hk-a", l)
			legacy := domain.LegacyDedupeKey("job", l.company, l.title, "nairobi", "KE")
			require.NotEmpty(t, legacy)
			hk := "hk-a"
			if nullHardKey {
				hk = ""
			}
			require.NoError(t, d.product.Exec(`INSERT INTO opportunity_dedupe_keys (dedupe_key, canonical_id, hard_key) VALUES (?, ?, NULLIF(?, ''))`,
				legacy, first, hk).Error)

			require.Equal(t, first, d.observeListing(t, "boardb", "hk-b", l), "a canonical on both keys is one owner")
			require.Equal(t, first, d.observeListing(t, "boardc", "hk-c", l))
			require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))

			require.Equal(t, first, d.observeListing(t, "boarda", "hk-a", l))
			require.EqualValues(t, 0, d.count(t, `SELECT count(*) FROM opportunity_dedupe_keys WHERE dedupe_key = ?`, legacy),
				"the legacy row is retired when the canonical re-registers under the current key")
		})
	}
}

// When two canonicals hold the two keys, the current key's owner wins.
func TestDedupe_CurrentKeyOwnerPreferredOverLegacy(t *testing.T) {
	d := newDualDB(t)
	l := nairobiEngineer
	l.company = "St. Mary's Hospital"
	current := d.observeListing(t, "boarda", "hk-a", l)
	other := nairobiEngineer
	other.company, other.title = "Other Co Holdings", "Unrelated Role"
	stale := d.observeListing(t, "boardd", "hk-d", other)
	legacy := domain.LegacyDedupeKey("job", l.company, l.title, "nairobi", "KE")
	require.NoError(t, d.product.Exec(`INSERT INTO opportunity_dedupe_keys (dedupe_key, canonical_id, hard_key) VALUES (?, ?, 'hk-d')`, legacy, stale).Error)

	require.Equal(t, current, d.observeListing(t, "boardb", "hk-b", l))
}

// One opening formatted differently, on other boards or posted twice on one
// board, is one canonical: the employer named in the title ("at X", "Job
// X"), a reference number, a truncated or annotated employer name, and a
// town on one copy but only the country on another.
func TestDedupe_FormattingVariantsAreOneCanonical(t *testing.T) {
	cases := []struct {
		name   string
		first  listing
		others []struct {
			source string
			l      listing
		}
	}{
		{"title names the employer", listing{company: "Victory Farms", title: "Fleet Team Lead", city: "Nairobi", location: "Nairobi", country: "KE"},
			[]struct {
				source string
				l      listing
			}{
				{"boardb", listing{company: "Victory Farms", title: "Fleet Team Lead at Victory Farms", city: "Nairobi", location: "Nairobi", country: "KE"}},
				{"boardc", listing{company: "Victory Farms", title: "Fleet Team Lead Job Victory Farms", location: "Kenya", country: "KE"}},
			}},
		{"truncated employer on one board", listing{company: "Mikano International", title: "Mechanical Operator", location: "Nigeria", country: "NG"},
			[]struct {
				source string
				l      listing
			}{
				{"boarda", listing{company: "Mikano Internation", title: "Mechanical Operator", location: "Nigeria", country: "NG"}},
			}},
		{"acronym after the employer", listing{company: "Danish Refugee Council", title: "Head of Programme", location: "Uganda", country: "UG"},
			[]struct {
				source string
				l      listing
			}{
				{"boardb", listing{company: "Danish Refugee Council (DRC)", title: "Head of Programme", location: "Uganda", country: "UG"}},
			}},
		{"triplicate with reference number", listing{company: "NDC Personnel & Contractors CC", title: "Senior Electrician", city: "Cape Town", location: "Cape Town", country: "ZA"},
			[]struct {
				source string
				l      listing
			}{
				{"boarda", listing{company: "NDC Personnel & Contractors CC", title: "Senior Electrician", location: "South Africa", country: "ZA"}},
				{"boarda", listing{company: "NDC Personnel & Contractors CC", title: "Senior Electrician", location: "South Africa", country: "ZA"}},
				{"boardb", listing{company: "NDC Personnel", title: "Senior Electrician Ref: 4418", location: "South Africa", country: "ZA"}},
			}},
		{"country-only copy first", listing{company: "VAB Farm", title: "Livestock Attendant & Relief Security Guard", location: "Malawi", country: "MW"},
			[]struct {
				source string
				l      listing
			}{
				{"boardb", listing{company: "VAB Farm", title: "Livestock Attendant & Relief Security Guard", city: "Lilongwe", location: "Lilongwe", country: "MW"}},
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDualDB(t)
			first := d.observeListing(t, "boarda", "hk-0", c.first)
			for i, o := range c.others {
				require.Equal(t, first, d.observeListing(t, o.source, fmt.Sprintf("hk-%d", i+1), o.l), "copy %d joins", i+1)
			}
			require.EqualValues(t, 1, d.count(t, `SELECT count(*) FROM opportunities`))
			require.EqualValues(t, len(c.others)+1, d.count(t, `SELECT count(*) FROM opportunity_identities WHERE canonical_id = ?`, first))
		})
	}
}

// A copy naming only the country cannot tell which of two towns' openings
// it is, so it joins neither.
func TestDedupe_CountryOnlyCopyOfTwoTownsStaysApart(t *testing.T) {
	d := newDualDB(t)
	nairobi := d.observeListing(t, "boarda", "hk-1", nairobiEngineer)
	kisumu := d.observeListing(t, "boarda", "hk-2", listing{company: "Acme", title: "Backend Engineer", city: "Kisumu", location: "Kisumu", country: "KE"})
	require.NotEqual(t, nairobi, kisumu)
	vague := d.observeListing(t, "boardb", "hk-3", listing{company: "Acme", title: "Backend Engineer", location: "Kenya", country: "KE"})
	require.NotEqual(t, nairobi, vague)
	require.NotEqual(t, kisumu, vague)
}
