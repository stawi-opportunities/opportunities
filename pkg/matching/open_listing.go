package matching

import "github.com/stawi-opportunities/opportunities/pkg/domain"

// OpenListingSQL is "this listing still takes applications" for the
// opportunities alias o: active, not hidden, and not past its deadline.
func OpenListingSQL(o string) string {
	return "(COALESCE(" + o + ".status, 'active') = 'active' AND COALESCE(" + o + ".hidden, false) = false AND " +
		domain.DeadlineOpenSQL(o+".deadline") + ")"
}

// listingClosedSQL is "the listing with the id in column col has closed".
func listingClosedSQL(col string) string {
	return `EXISTS (SELECT 1 FROM opportunities oc
  WHERE oc.canonical_id = ` + col + ` AND NOT ` + OpenListingSQL("oc") + `)`
}

// keepableSQL is "a seeker who saved or applied to this listing still sees
// it": every visible listing, open or not, and one hidden only because it
// ended. One a moderator removed or holds, or a merged duplicate, is not.
func keepableSQL(o string) string {
	return "(COALESCE(" + o + ".hidden, false) = false OR " + domain.EndedHiddenSQL(o) + ")"
}
