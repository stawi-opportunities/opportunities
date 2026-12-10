package jobqueue

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"time"
)

// releasedReconcilesJSON lists parked reconcile_source commands an operator
// reviewed and released: the listings they would hide were checked at the
// origin and are gone. The crawler setup Job releases each one once
// (ForceReconcile), with an audit row, as the admin Release action would.
//
//go:embed released_reconciles.json
var releasedReconcilesJSON []byte

// ReleasedReconcile is one reviewed release of a parked reconcile.
type ReleasedReconcile struct {
	CommandID  string `json:"command_id"`
	SourceID   string `json:"source_id"`
	ReviewedAt string `json:"reviewed_at"`
	// Reason is the evidence that the listings are gone (the audit reason).
	Reason string `json:"reason"`
}

// ReleasedReconciles returns the reviewed releases.
func ReleasedReconciles() ([]ReleasedReconcile, error) {
	return parseReleasedReconciles(releasedReconcilesJSON)
}

func parseReleasedReconciles(data []byte) ([]ReleasedReconcile, error) {
	var out []ReleasedReconcile
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse released_reconciles.json: %w", err)
	}
	for i, r := range out {
		if r.CommandID == "" || r.SourceID == "" || r.Reason == "" {
			return nil, fmt.Errorf("released_reconciles.json entry %d: command_id, source_id and reason are required", i)
		}
		if _, err := time.Parse(time.DateOnly, r.ReviewedAt); err != nil {
			return nil, fmt.Errorf("released_reconciles.json entry %d: reviewed_at %q is not a date: %w", i, r.ReviewedAt, err)
		}
	}
	return out, nil
}
