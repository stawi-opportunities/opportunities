package domain

import "strings"

// Hidden reasons (opportunities.hidden_reason) of a listing that ended: its
// employer closed or withdrew it, or its source stopped showing it. Any
// other reason is a moderator's, a hold or a duplicate.
const (
	HiddenNotOnSource      = "not observed in latest full crawl"
	HiddenSourceExpired    = "not seen on its source for too long"
	HiddenSourceStopped    = "source stopped" // prefix: "source stopped: ..."
	HiddenEmployerUnlisted = "employer unlisted"
	HiddenEmployerClosed   = "employer closed the job"
	HiddenEmployerExpired  = "employer listing expired"
)

// EndedHiddenSQL is "this listing is hidden because it ended", for the
// opportunities table or alias o.
func EndedHiddenSQL(o string) string {
	reason := "COALESCE(" + o + ".hidden_reason, '')"
	return "(" + o + ".hidden AND (" + reason + " IN ('" + strings.Join([]string{
		HiddenNotOnSource, HiddenSourceExpired, HiddenEmployerUnlisted, HiddenEmployerClosed, HiddenEmployerExpired,
	}, "', '") + "') OR " + reason + " LIKE '" + HiddenSourceStopped + "%'))"
}
