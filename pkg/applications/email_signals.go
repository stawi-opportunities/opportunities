package applications

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// FollowupEmailSignals returns the minimal derived email-signal rows linked
// to one application for grounding follow-up drafts. Only structured fields
// and the stored short excerpt are read; no mailbox body or sender address is
// fetched or stored.
func (s *Store) FollowupEmailSignals(ctx context.Context, candidateID, applicationID string, limit int) ([]FollowupEmailSignal, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("applications: database not configured")
	}
	if limit <= 0 || limit > 20 {
		limit = 8
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT signal_kind, status, confidence, COALESCE(stage_suggestion, ''),
       COALESCE(employer, ''), COALESCE(role, ''), COALESCE(excerpt, ''),
       deadline, event_time, received_at
FROM email_application_signals
WHERE candidate_id = $1 AND application_id = $2
  AND status IN ('confirmed', 'suggested')
ORDER BY received_at DESC, created_at DESC
LIMIT $3`, candidateID, applicationID, limit)
	if err != nil {
		if isUndefinedTable(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("applications: list followup email signals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]FollowupEmailSignal, 0, limit)
	for rows.Next() {
		var (
			sig              FollowupEmailSignal
			deadline, eventT sql.NullTime
		)
		if scanErr := rows.Scan(&sig.Kind, &sig.Status, &sig.Confidence, &sig.StageSuggestion,
			&sig.Employer, &sig.Role, &sig.Excerpt, &deadline, &eventT, &sig.ReceivedAt); scanErr != nil {
			return nil, fmt.Errorf("applications: scan followup email signal: %w", scanErr)
		}
		if deadline.Valid {
			t := deadline.Time
			sig.Deadline = &t
		}
		if eventT.Valid {
			t := eventT.Time
			sig.EventTime = &t
		}
		out = append(out, sig)
	}
	return out, rows.Err()
}

func isUndefinedTable(err error) bool {
	// PostgreSQL undefined_table (42P01); keep this package free of a pgconn
	// dependency just for the optional email-insight table.
	return err != nil && (containsString(err.Error(), "42P01") || containsString(err.Error(), "does not exist"))
}

func containsString(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexString(s, sub) >= 0
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
