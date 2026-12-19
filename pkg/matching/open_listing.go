package matching

import "github.com/stawi-opportunities/opportunities/pkg/domain"

// OpenListingSQL is "this listing still takes applications" for the
// opportunities alias o: active, not hidden, and not past its deadline.
func OpenListingSQL(o string) string {
	return "(COALESCE(" + o + ".status, 'active') = 'active' AND COALESCE(" + o + ".hidden, false) = false AND " +
		domain.DeadlineOpenSQL(o+".deadline") + ")"
}

// ListingClosedSQL is "the listing with the id in column col has closed"; a
// listing that does not exist has not. It is a scalar subquery, not EXISTS:
// Postgres answers an EXISTS inside a larger condition by first reading every
// closed listing in the catalogue, however few matches it has to check.
func ListingClosedSQL(col string) string {
	return `COALESCE((SELECT NOT ` + OpenListingSQL("oc") + ` FROM opportunities oc
  WHERE oc.canonical_id = ` + col + `), false)`
}

// ListingOpenSQL is "the listing with the id in column col takes
// applications"; one that does not exist does not. A scalar subquery for the
// same reason as ListingClosedSQL.
func ListingOpenSQL(col string) string {
	return `COALESCE((SELECT ` + OpenListingSQL("oc") + ` FROM opportunities oc
  WHERE oc.canonical_id = ` + col + `), false)`
}

// KeepableSQL is "a seeker who saved or applied to this listing still sees
// it": every visible listing, open or not, and one hidden only because it
// ended. One a moderator removed or holds, or a merged duplicate, is not.
func KeepableSQL(o string) string {
	return "(COALESCE(" + o + ".hidden, false) = false OR " + domain.EndedHiddenSQL(o) + ")"
}
