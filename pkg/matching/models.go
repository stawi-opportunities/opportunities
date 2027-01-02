package matching

import (
	"encoding/json"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"
)

// CandidateMatchIndexRecord is mutable candidate matching configuration.
type CandidateMatchIndexRecord struct {
	CandidateID    string         `gorm:"primaryKey;type:text"`
	MinScore       float64        `gorm:"not null;default:0.5"`
	DailyCap       int            `gorm:"not null;default:25"`
	WeeklyCap      int            `gorm:"not null;default:100"`
	Kinds          pq.StringArray `gorm:"type:text[];not null;default:'{job}'"`
	Countries      pq.StringArray `gorm:"type:text[];not null;default:'{}'"`
	SalaryFloorUSD *int
	RemoteOnly     bool `gorm:"not null;default:false"`
	// RerankText is a short conversation-grounded persona for Path A stage-2.
	RerankText string    `gorm:"type:text;not null;default:''"`
	Enabled    bool      `gorm:"not null;default:true"`
	UpdatedAt  time.Time `gorm:"not null;default:now()"`
	// EmbeddedAt is when the embedding last changed (new CV or new
	// preferences). Matches not found since then belong to the old profile;
	// the free shortlist ignores them.
	EmbeddedAt *time.Time
	// Embedding is the candidate's pgvector, written and read with raw SQL;
	// gorm only creates it (no read or write permission).
	Embedding *string `gorm:"type:vector(1024);not null;->:false;<-:false;index:candidate_match_indexes_embedding_hnsw,type:hnsw,expression:embedding vector_cosine_ops,where:enabled=true"`
	// EmbeddingVersion is the CandidateEmbedVersion the vector was built with
	// (0: before versioning, the E5 "query:" era; -1: no seeker profile to
	// rebuild it from). The candidate re-embed loop brings 0/1 rows up.
	EmbeddingVersion int `gorm:"not null;default:0"`
	// ReembedLeasedUntil reserves a stale vector for one replica's re-embed
	// batch (IndexStore.ClaimStaleCandidateVectors); NULL or past: free.
	ReembedLeasedUntil *time.Time
}

func (CandidateMatchIndexRecord) TableName() string { return "candidate_match_indexes" }

type CandidatePreferenceRecord struct {
	CandidateID string          `gorm:"primaryKey;type:text"`
	OptIns      json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	UpdatedAt   time.Time       `gorm:"not null;default:now()"`
}

func (CandidatePreferenceRecord) TableName() string { return "candidate_preferences" }

type MatchRuleRecord struct {
	CandidateID string          `gorm:"primaryKey;type:text"`
	Document    json.RawMessage `gorm:"type:jsonb;not null"`
	Version     int             `gorm:"not null;default:1"`
	Enabled     bool            `gorm:"not null;default:true"`
	Autoapply   bool            `gorm:"not null;default:false"`
	UpdatedAt   time.Time       `gorm:"not null;default:now()"`
}

func (MatchRuleRecord) TableName() string { return "match_rules" }

type CandidateMatchRecord struct {
	MatchID       string  `gorm:"primaryKey;type:text"`
	CandidateID   string  `gorm:"type:text;not null;uniqueIndex:candidate_matches_pair_uniq,priority:1;index:candidate_matches_candidate_status_score_idx,priority:1;index:candidate_matches_candidate_created_idx,priority:1;index:candidate_matches_active_score_idx,priority:1,where:status NOT IN ('overflow'\\, 'dismissed')"`
	OpportunityID string  `gorm:"type:text;not null;uniqueIndex:candidate_matches_pair_uniq,priority:2;index:candidate_matches_opportunity_idx;index:candidate_matches_active_score_idx,priority:4"`
	Status        string  `gorm:"type:text;not null;default:new;index:candidate_matches_candidate_status_score_idx,priority:2"`
	Score         float64 `gorm:"not null;index:candidate_matches_candidate_status_score_idx,priority:3,sort:desc"`
	// RerankScore falls back to Score in the feed order (the active-score index).
	RerankScore  *float64 `gorm:"index:candidate_matches_active_score_idx,priority:2,expression:(COALESCE(rerank_score\\, score)) DESC"`
	RerankerUsed bool     `gorm:"not null;default:false"`
	ViewedAt     *time.Time
	AppliedAt    *time.Time
	DismissedAt  *time.Time
	LastEventID  *string         `gorm:"type:text"`
	Metadata     json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	CreatedAt    time.Time       `gorm:"not null;default:now();index:candidate_matches_candidate_status_score_idx,priority:4,sort:desc;index:candidate_matches_candidate_created_idx,priority:2,sort:desc;index:candidate_matches_active_score_idx,priority:3,sort:desc"`
	UpdatedAt    time.Time       `gorm:"not null;default:now()"`
	// LastMatchedAt is when a match run last found this pair, whether or
	// not it raised the score (see upsertOneSQL).
	LastMatchedAt time.Time `gorm:"not null;default:now()"`
}

func (CandidateMatchRecord) TableName() string { return "candidate_matches" }

type CandidateMatchEventRecord struct {
	EventID       string    `gorm:"primaryKey;type:text"`
	OccurredAt    time.Time `gorm:"primaryKey;not null;default:now();index:candidate_match_events_candidate_time_idx,priority:2,sort:desc"`
	CandidateID   string    `gorm:"type:text;not null;index:candidate_match_events_candidate_time_idx,priority:1"`
	OpportunityID string    `gorm:"type:text;not null"`
	CanonicalID   string    `gorm:"type:text;not null"`
	Kind          string    `gorm:"type:text;not null"`
	Path          string    `gorm:"type:text;not null"`
	Score         *float64
	RerankScore   *float64
	RerankerUsed  bool            `gorm:"not null;default:false"`
	Data          json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (CandidateMatchEventRecord) TableName() string { return "candidate_match_events" }

type MatchRunEventRecord struct {
	RunID             string    `gorm:"primaryKey;type:text"`
	StartedAt         time.Time `gorm:"primaryKey;not null;default:now()"`
	FinishedAt        *time.Time
	Path              string  `gorm:"type:text;not null"`
	TriggeredBy       string  `gorm:"type:text;not null"`
	CandidateID       *string `gorm:"type:text"`
	CanonicalID       *string `gorm:"type:text"`
	CandidatesScanned int     `gorm:"not null;default:0"`
	MatchesWritten    int     `gorm:"not null;default:0"`
	Status            string  `gorm:"type:text;not null"`
	RerankerStatus    *string `gorm:"type:text"`
	LatencyMS         *int
	Data              json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (MatchRunEventRecord) TableName() string { return "match_run_events" }

type EngagementEventRecord struct {
	EventID       string          `gorm:"primaryKey;type:text"`
	OccurredAt    time.Time       `gorm:"primaryKey;not null;default:now();index:engagement_events_opp_time_idx,priority:2,sort:desc;index:engagement_events_candidate_time_idx,priority:2,sort:desc,where:candidate_id IS NOT NULL"`
	CandidateID   *string         `gorm:"type:text;index:engagement_events_candidate_time_idx,priority:1,where:candidate_id IS NOT NULL"`
	OpportunityID string          `gorm:"type:text;not null;index:engagement_events_opp_time_idx,priority:1"`
	Kind          string          `gorm:"type:text;not null"`
	Source        string          `gorm:"type:text;not null"`
	Data          json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (EngagementEventRecord) TableName() string { return "engagement_events" }

// CandidatePlacementProfileRecord stores the combined qualifications +
// preferences summary used for agent guidance and vector matching.
// CV binary lives in the files service; candidate_profiles holds the file-id
// reference. Extracted CV text is folded into qualifications_text/summary_text.
type CandidatePlacementProfileRecord struct {
	CandidateID        string `gorm:"primaryKey;type:text"`
	Version            int    `gorm:"not null;default:1"`
	SummaryText        string `gorm:"type:text;not null;default:''"`
	QualificationsText string `gorm:"type:text;not null;default:''"`
	PreferencesText    string `gorm:"type:text;not null;default:''"`
	// ConversationDigest is rolling intent from AI chat (not full transcript).
	ConversationDigest string         `gorm:"type:text;not null;default:''"`
	Missing            pq.StringArray `gorm:"type:text[];not null;default:'{}'"`
	Ready              bool           `gorm:"not null;default:false"`
	UpdatedAt          time.Time      `gorm:"not null;default:now()"`
}

func (CandidatePlacementProfileRecord) TableName() string { return "candidate_placement_profiles" }

// MatchNotificationReceiptRecord records that a match was included in a
// notification for a channel (email digest). Used to exclude already-sent
// matches from subsequent digests (at most one unseen).
type MatchNotificationReceiptRecord struct {
	CandidateID   string    `gorm:"primaryKey;type:text;index:match_notification_receipts_cand_sent_idx,priority:1"`
	MatchID       string    `gorm:"primaryKey;type:text"`
	Channel       string    `gorm:"primaryKey;type:text;not null;default:email"`
	OpportunityID string    `gorm:"type:text;not null"`
	SentAt        time.Time `gorm:"not null;default:now();index:match_notification_receipts_cand_sent_idx,priority:2,sort:desc"`
}

func (MatchNotificationReceiptRecord) TableName() string { return "match_notification_receipts" }

// MatchAlertOutboxRecord is a match alert waiting for its delivery time: an
// unpaid candidate's alerts arrive the free tier's alert delay after the
// match (ui/data/free_tier.json alertDelayHours). NextAttemptAt is the due
// time; the delivery lease columns are pkg/leasedoutbox's.
type MatchAlertOutboxRecord struct {
	ID          string `gorm:"primaryKey;type:varchar(20)"`
	CandidateID string `gorm:"type:text;not null;index"`
	// DedupeKey (candidate|match batch) enqueues one alert per candidate and
	// match run; a rerun with a new batch id is a new alert.
	DedupeKey     string          `gorm:"type:text;not null;uniqueIndex"`
	Payload       json.RawMessage `gorm:"type:jsonb;not null"`
	Status        string          `gorm:"type:varchar(20);not null;default:pending;index:match_alert_outbox_due_idx,priority:1"`
	Attempts      int             `gorm:"not null;default:0"`
	ClaimToken    string          `gorm:"type:varchar(40);not null;default:''"`
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time     `gorm:"index:match_alert_outbox_due_idx,priority:2"`
	CreatedAt     time.Time      `gorm:"not null;default:now()"`
	ModifiedAt    time.Time      `gorm:"not null;default:now()"`
	Version       int            `gorm:"not null;default:0"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

func (MatchAlertOutboxRecord) TableName() string { return "match_alert_outbox" }

// CandidateRecommendationRecord is the discovery offer for one candidate and
// job. At most one row per candidate is pending (a partial unique index
// enforces it): while it exists no other automated job recommendation may be
// queued or sent. Progress (save/prepare/apply), release (not for me /
// dismiss / skip), terminal outcomes and job closure move it out of pending.
type CandidateRecommendationRecord struct {
	ID            string    `gorm:"type:varchar(20);primaryKey"`
	CandidateID   string    `gorm:"type:text;not null;index:candidate_recommendations_candidate_idx;uniqueIndex:candidate_recommendations_one_pending,where:status = 'pending'"`
	OpportunityID string    `gorm:"type:text;not null;default:'';index:candidate_recommendations_opportunity_idx"`
	MatchID       string    `gorm:"type:text;not null;default:''"`
	BatchID       string    `gorm:"type:text;not null;default:''"`
	Status        string    `gorm:"type:text;not null;default:'pending';index:candidate_recommendations_status_idx"`
	OfferedAt     time.Time `gorm:"type:timestamptz;not null;default:now()"`
	RespondedAt   *time.Time
	ReleaseReason string    `gorm:"type:text;not null;default:''"`
	CreatedAt     time.Time `gorm:"not null;default:now()"`
	UpdatedAt     time.Time `gorm:"not null;default:now()"`
}

func (CandidateRecommendationRecord) TableName() string { return "candidate_recommendations" }

// PlacementReembedOutboxRecord queues a rebuild of a candidate's placement
// persona and match vector (for example after a data fixture rewrote the
// persona text). Delivery uses pkg/leasedoutbox.
type PlacementReembedOutboxRecord struct {
	ID          string `gorm:"primaryKey;type:varchar(20)"`
	CandidateID string `gorm:"type:text;not null;index"`
	// DedupeKey (candidate|reason) queues one rebuild per candidate and cause.
	DedupeKey     string `gorm:"type:text;not null;uniqueIndex"`
	Reason        string `gorm:"type:text;not null;default:''"`
	Status        string `gorm:"type:varchar(20);not null;default:pending;index:placement_reembed_outbox_due_idx,priority:1"`
	Attempts      int    `gorm:"not null;default:0"`
	ClaimToken    string `gorm:"type:varchar(40);not null;default:''"`
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time     `gorm:"index:placement_reembed_outbox_due_idx,priority:2"`
	CreatedAt     time.Time      `gorm:"not null;default:now()"`
	ModifiedAt    time.Time      `gorm:"not null;default:now()"`
	Version       int            `gorm:"not null;default:0"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

func (PlacementReembedOutboxRecord) TableName() string { return "placement_reembed_outbox" }

// MatchFeedbackRecord is one seeker's verdict on one listing: "good" or
// "not_for_me" with an optional reason. One row per (candidate,
// opportunity); a new vote replaces the old one (last vote wins). Row-level
// security limits every read and write to the candidate bound to the
// transaction (see feedback.go and the matching capability SQL).
type MatchFeedbackRecord struct {
	CandidateID   string `gorm:"primaryKey;type:text"`
	OpportunityID string `gorm:"primaryKey;type:text"`
	// MatchID and MatchScore are the match the vote was cast on, when the
	// listing was a match ("" / NULL when voted from a listing page with no
	// match row).
	MatchID    string   `gorm:"type:text;not null;default:''"`
	MatchScore *float64 `gorm:"type:double precision"`
	Vote       string   `gorm:"type:text;not null;check:candidate_match_feedback_vote_valid,vote IN ('good','not_for_me')"`
	Reason     string   `gorm:"type:text;not null;default:'';check:candidate_match_feedback_reason_valid,reason IN ('','wrong_level','wrong_field','wrong_location','pay','already_applied','other')"`
	// ReasonText is the seeker's own words for reason "other" (short).
	ReasonText string `gorm:"type:text;not null;default:'';check:candidate_match_feedback_reason_text_len,char_length(reason_text) <= 140"`
	// Source is where the vote was cast: shortlist or listing.
	Source string `gorm:"type:text;not null;default:''"`
	// ListingCountry is the ISO-2 country of an on-site listing when the
	// vote was cast ("" for remote or unresolved), so a location reason can
	// nudge the seeker's preferences without re-reading the listing.
	ListingCountry string    `gorm:"type:text;not null;default:''"`
	CreatedAt      time.Time `gorm:"not null;default:now()"`
	UpdatedAt      time.Time `gorm:"not null;default:now();index:candidate_match_feedback_updated_idx"`
}

func (MatchFeedbackRecord) TableName() string { return "candidate_match_feedback" }

// Schema returns the ordinary matching tables owned by GORM.
func Schema() []any {
	return []any{
		&CandidateMatchIndexRecord{},
		&CandidatePreferenceRecord{},
		&MatchRuleRecord{},
		&CandidateMatchRecord{},
		&CandidateMatchEventRecord{},
		&MatchRunEventRecord{},
		&EngagementEventRecord{},
		&CandidatePlacementProfileRecord{},
		&MatchNotificationReceiptRecord{},
		&MatchAlertOutboxRecord{},
		&CandidateRecommendationRecord{},
		&PlacementReembedOutboxRecord{},
		&MatchFeedbackRecord{},
	}
}
