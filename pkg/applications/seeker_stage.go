package applications

import (
	"context"
	"errors"
	"fmt"
)

// SeekerStage is where the seeker says an application stands. It is their
// own record of what happened after they applied (online, by phone or in
// person) and is kept apart from Status, the state machine the platform
// drives: a seeker may correct a stage in any direction.
type SeekerStage string

const (
	SeekerApplied     SeekerStage = "applied"
	SeekerInReview    SeekerStage = "in_review"
	SeekerInterview   SeekerStage = "interview"
	SeekerOffer       SeekerStage = "offer"
	SeekerHired       SeekerStage = "hired"
	SeekerNotSelected SeekerStage = "not_selected"
	SeekerWithdrawn   SeekerStage = "withdrawn"
	// Legacy seeker-stage values kept accepted for older clients, local
	// stage migrations and stored rows. New writes use the canonical names.
	SeekerResponded SeekerStage = "responded"
	SeekerRejected  SeekerStage = "rejected"
)

// Valid reports whether s is one of the seeker stages.
func (s SeekerStage) Valid() bool {
	switch s {
	case SeekerApplied, SeekerInReview, SeekerInterview, SeekerOffer, SeekerHired, SeekerNotSelected, SeekerWithdrawn,
		SeekerResponded, SeekerRejected:
		return true
	}
	return false
}

// Channel is how the seeker applied.
type Channel string

const (
	ChannelOnline   Channel = "online"
	ChannelPhone    Channel = "phone"
	ChannelInPerson Channel = "in_person"
)

// Valid reports whether c is one of the channels.
func (c Channel) Valid() bool {
	switch c {
	case ChannelOnline, ChannelPhone, ChannelInPerson:
		return true
	}
	return false
}

// ErrInvalidStageUpdate is returned for an unknown stage or channel, or an
// update that changes nothing.
var ErrInvalidStageUpdate = errors.New("applications: invalid stage update")

// StageUpdate is a seeker's change to their own application. Nil fields
// are left as they are. IfUnset writes only fields the server does not
// have yet, so an old copy from one device never overwrites a newer one.
type StageUpdate struct {
	Stage   *SeekerStage
	Channel *Channel
	IfUnset bool
}

// Validate checks the update before it reaches the database.
func (u StageUpdate) Validate() error {
	if u.Stage == nil && u.Channel == nil {
		return fmt.Errorf("%w: give a stage or a channel", ErrInvalidStageUpdate)
	}
	if u.Stage != nil && !u.Stage.Valid() {
		return fmt.Errorf("%w: unknown stage %q", ErrInvalidStageUpdate, *u.Stage)
	}
	if u.Channel != nil && !u.Channel.Valid() {
		return fmt.Errorf("%w: unknown channel %q", ErrInvalidStageUpdate, *u.Channel)
	}
	return nil
}

// StageResult is the application's stage and channel after an update.
// Updated is false when the write changed nothing (a repeat, or IfUnset
// on fields the server already had).
type StageResult struct {
	ApplicationID string
	OpportunityID string
	Stage         SeekerStage
	Channel       Channel
	Updated       bool
}

// DisplayStage is the stage to show: the seeker's own when they set one,
// else what the platform status says (an employer or a tracked reply may
// have moved it on), else applied.
func DisplayStage(seekerStage string, status Status) SeekerStage {
	if st := SeekerStage(seekerStage); st.Valid() {
		return st
	}
	switch status {
	case StatusScreening:
		return SeekerResponded
	case StatusInterview:
		return SeekerInterview
	case StatusOffer:
		return SeekerOffer
	case StatusAccepted:
		return SeekerHired
	case StatusRejected:
		return SeekerRejected
	}
	return SeekerApplied
}

// SetSeekerStage changes the stage and/or channel of the seeker's own
// application for an opportunity. The row is matched on both candidate and
// opportunity, so a seeker can only ever change their own: anyone else's
// (or none) is ErrNotFound. Idempotent: a repeat changes nothing, not even
// updated_at.
func (s *Store) SetSeekerStage(ctx context.Context, candidateID, opportunityID string, u StageUpdate) (StageResult, error) {
	if err := u.Validate(); err != nil {
		return StageResult{}, err
	}
	var stage, channel any
	if u.Stage != nil {
		stage = string(*u.Stage)
	}
	if u.Channel != nil {
		channel = string(*u.Channel)
	}
	// $1/$2 NULL keep the column; with IfUnset a column already set keeps
	// its value. The WHERE skips writes that would change nothing.
	// An empty string counts as unset too.
	q := `
UPDATE applications
   SET seeker_stage = CASE WHEN $1::text IS NULL OR ($3 AND NULLIF(seeker_stage, '') IS NOT NULL) THEN seeker_stage ELSE $1::text END,
       channel       = CASE WHEN $2::text IS NULL OR ($3 AND NULLIF(channel, '') IS NOT NULL) THEN channel ELSE $2::text END,
       updated_at    = now()
 WHERE candidate_id = $4 AND opportunity_id = $5
   AND (
        ($1::text IS NOT NULL AND (NULLIF(seeker_stage, '') IS NULL OR (NOT $3 AND seeker_stage <> $1::text)))
     OR ($2::text IS NOT NULL AND (NULLIF(channel, '') IS NULL OR (NOT $3 AND channel <> $2::text)))
   )
`
	res, err := s.db.ExecContext(ctx, q, stage, channel, u.IfUnset, candidateID, opportunityID)
	if err != nil {
		return StageResult{}, fmt.Errorf("applications: set seeker stage: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return StageResult{}, fmt.Errorf("applications: set seeker stage rows: %w", err)
	}
	app, err := s.GetByPair(ctx, candidateID, opportunityID)
	if err != nil {
		return StageResult{}, err
	}
	return StageResult{
		ApplicationID: app.ApplicationID,
		OpportunityID: app.OpportunityID,
		Stage:         DisplayStage(app.SeekerStage, app.Status),
		Channel:       Channel(app.Channel),
		Updated:       n > 0,
	}, nil
}
