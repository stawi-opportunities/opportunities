package whatsappbot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CandidateAccounts reads who a sender is from the job-seeker rows.
//
// A sender is known when service-notification forwarded a profile id: the
// contact (this WhatsApp number) is linked to that profile. Only the
// profile's owner links a number (the site's phone sign-in, which proves
// it with a code, or adding it in their account); the assistant never
// links or creates anything. A message from the number proves possession
// of it (Meta verifies the number), but the platform does not count an
// inbound message as verification, and neither does the assistant.
type CandidateAccounts struct {
	DB *sql.DB
}

// ErrNoCandidate means the profile has no job-seeker row yet.
var ErrNoCandidate = errors.New("whatsappbot: no job-seeker profile")

// Lookup is the sender's account; an unlinked contact is unknown.
func (a CandidateAccounts) Lookup(ctx context.Context, s Sender) (Account, error) {
	if s.ProfileID == "" {
		return Account{}, nil
	}
	acc := Account{Known: true, ProfileID: s.ProfileID}
	var status string
	err := a.DB.QueryRowContext(ctx, `SELECT status, `+domain.MatchAlertsOnSQL+` FROM candidate_profiles
		WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, s.ProfileID).Scan(&status, &acc.AlertsOn)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return acc, nil
	case err != nil:
		return Account{}, fmt.Errorf("whatsappbot: candidate lookup: %w", err)
	}
	acc.Onboarded = status != "" && status != "unverified"
	return acc, nil
}

// SetAlerts turns the seeker's match alerts on or off: the same setting as
// on the site, recorded as their choice (domain.MatchAlertsOn). It names no
// channel; service-notification delivers each alert on the channel of the
// seeker's contact.
func (a CandidateAccounts) SetAlerts(ctx context.Context, profileID string, on bool) error {
	// The same row the site's settings change: the profile's key (profile_id,
	// or a legacy row whose id is the profile id).
	res, err := a.DB.ExecContext(ctx, `UPDATE candidate_profiles SET match_alerts = $2, match_alerts_chosen_at = now(), updated_at = now()
		WHERE id = (SELECT id FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick+`)`, profileID, on)
	if err != nil {
		return fmt.Errorf("whatsappbot: set alerts: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 && on {
		return ErrNoCandidate
	}
	return nil
}
