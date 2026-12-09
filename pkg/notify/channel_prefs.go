package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// MessageChannels is a ChannelPrefsFunc over candidate_profiles: it returns the phone channel choice of the seeker with the
// platform profile id (or legacy candidate id) key. Found is false when no
// seeker has that key: the recipient is not a seeker.
func MessageChannels(ctx context.Context, db *sql.DB, key string) (ChannelPrefs, error) {
	if strings.TrimSpace(key) == "" || db == nil {
		return ChannelPrefs{}, nil
	}
	var p ChannelPrefs
	err := db.QueryRowContext(ctx,
		`SELECT comm_whatsapp, comm_sms, message_channels_chosen_at IS NOT NULL FROM candidate_profiles WHERE `+
			domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		key,
	).Scan(&p.WhatsApp, &p.SMS, &p.Chosen)
	if errors.Is(err, sql.ErrNoRows) {
		return ChannelPrefs{}, nil
	}
	if err != nil {
		return ChannelPrefs{}, fmt.Errorf("message channels of %s: %w", key, err)
	}
	p.Found = true
	return p, nil
}
