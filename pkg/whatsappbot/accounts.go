package whatsappbot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	err := a.DB.QueryRowContext(ctx, `SELECT status, comm_whatsapp FROM candidate_profiles
		WHERE profile_id = $1 AND deleted_at IS NULL ORDER BY created_at LIMIT 1`, s.ProfileID).Scan(&status, &acc.AlertsOn)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return acc, nil
	case err != nil:
		return Account{}, fmt.Errorf("whatsappbot: candidate lookup: %w", err)
	}
	acc.Onboarded = status != "" && status != "unverified"
	return acc, nil
}

// SetAlerts turns WhatsApp job alerts on or off. Turning them on records
// the language to send them in and also turns on match alerts (what the
// alerts are about); turning them off leaves email alerts as they are.
func (a CandidateAccounts) SetAlerts(ctx context.Context, profileID string, on bool, lang string) error {
	q := `UPDATE candidate_profiles SET comm_whatsapp = false, updated_at = now() WHERE profile_id = $1 AND deleted_at IS NULL`
	args := []any{profileID}
	if on {
		q = `UPDATE candidate_profiles SET comm_whatsapp = true, comm_whatsapp_lang = $2, match_alerts = true, updated_at = now()
			WHERE profile_id = $1 AND deleted_at IS NULL`
		args = append(args, orLang(lang))
	}
	res, err := a.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("whatsappbot: set alerts: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 && on {
		return ErrNoCandidate
	}
	return nil
}
