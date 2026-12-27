package repository

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// Idempotency rows are keyed by an explicit scope (rec.TenantID: the
// caller's tenant, or "profile:<id>" for a candidate who has no employer
// tenant), so the table is read and written under the system scope: the
// scope column, not RLS, separates callers.
type idempotencyRepository struct {
	datastore.BaseRepository[*models.IdempotencyRecord]
}

// NewIdempotencyRepository constructs an IdempotencyRepository.
func NewIdempotencyRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) IdempotencyRepository {
	return &idempotencyRepository{
		BaseRepository: datastore.NewBaseRepository[*models.IdempotencyRecord](
			ctx, dbPool, workMan, func() *models.IdempotencyRecord { return &models.IdempotencyRecord{} },
		),
	}
}

func (r *idempotencyRepository) db(ctx context.Context, readOnly bool) *gorm.DB {
	return r.Pool().DB(SystemScope(ctx, "idempotency keys"), readOnly)
}

func (r *idempotencyRepository) Get(ctx context.Context, scope, key, route string) (*models.IdempotencyRecord, error) {
	var rec models.IdempotencyRecord
	err := r.db(ctx, false).Where("tenant_id = ? AND key = ? AND route = ?", scope, key, route).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ats: get idempotency: %w", err)
	}
	return &rec, nil
}

// staleClaim is how long an in-progress claim blocks its key: a claim
// older than this belongs to a request that died, and is taken over. It is
// far above any handler's run time (their peers have client timeouts well
// under a minute), so a slow request is never run twice; a request whose
// response could not be stored blocks its key this long, not forever.
const staleClaim = 30 * time.Minute

// claimLease is how long an unfinished claim holds off a retry that may
// take it over. Short: a caller who disconnected is usually back within
// seconds, and nothing can release the claim on their cancelled request.
// It is not what prevents a second effect (settleKeyClaim is), so a
// request slower than this is safe: it fails when it settles.
const claimLease = 5 * time.Second

// KeyClaim is the idempotency key claim a request runs under.
type KeyClaim struct {
	ID, Token string
	// Response renders the reply to store with the request's effect. Nil:
	// the transactions under this context are not the request's effect.
	Response func() (string, error)
}

type keyClaimKey struct{}

// WithKeyClaim returns ctx carrying c.
func WithKeyClaim(ctx context.Context, c KeyClaim) context.Context {
	return context.WithValue(ctx, keyClaimKey{}, c)
}

// KeyClaimFrom is the claim ctx carries, if any.
func KeyClaimFrom(ctx context.Context) (KeyClaim, bool) {
	c, ok := ctx.Value(keyClaimKey{}).(KeyClaim)
	return c, ok
}

// settles reports whether a write under ctx completes an idempotency key.
func settles(ctx context.Context) bool {
	c, ok := KeyClaimFrom(ctx)
	return ok && c.Response != nil
}

// settleKeyClaim completes the key ctx's request runs under, in tx: the
// transaction that makes the request's effect. The response is therefore
// stored exactly when the effect is, also when the caller has gone, and of
// several executions of one key only the one that holds the claim commits.
// tx must be system-scoped.
func settleKeyClaim(ctx context.Context, tx *gorm.DB) error {
	if !settles(ctx) {
		return nil
	}
	c, _ := KeyClaimFrom(ctx)
	response, err := c.Response()
	if err != nil {
		return fmt.Errorf("ats: render idempotent response: %w", err)
	}
	n, err := storeResponse(tx, c.ID, c.Token, response, http.StatusOK)
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: a retry of this request took over; retry shortly", models.ErrAborted)
	}
	return nil
}

// storeResponse completes claim id while token holds it and no response is
// stored, and returns the rows updated (0 or 1).
func storeResponse(db *gorm.DB, id, token, response string, status int) (int64, error) {
	res := db.Table(models.IdempotencyRecord{}.TableName()).
		Where("id = ? AND claim_token = ? AND status_code = 0", id, token).
		Updates(map[string]any{"response": response, "status_code": status})
	if res.Error != nil {
		return 0, fmt.Errorf("ats: complete idempotency key: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (r *idempotencyRepository) Claim(ctx context.Context, rec *models.IdempotencyRecord, takeOver bool) (*models.IdempotencyRecord, error) {
	if rec == nil || rec.TenantID == "" {
		return nil, errors.New("ats: idempotency record needs its scope")
	}
	now := time.Now().UTC()
	rec.ClaimToken, rec.ClaimedAt = util.IDString(), &now
	// Drop an abandoned claim of this key first (never a completed one).
	if err := r.db(ctx, false).Unscoped().
		Where("tenant_id = ? AND key = ? AND route = ? AND status_code = 0 AND created_at < ?",
			rec.TenantID, rec.Key, rec.Route, now.Add(-staleClaim)).
		Delete(&models.IdempotencyRecord{}).Error; err != nil {
		return nil, fmt.Errorf("ats: expire idempotency claim: %w", err)
	}
	err := r.db(ctx, false).Create(rec).Error
	if err == nil {
		return nil, nil
	}
	if !data.ErrorIsDuplicateKey(err) {
		return nil, fmt.Errorf("ats: claim idempotency key: %w", err)
	}
	existing, gErr := r.Get(ctx, rec.TenantID, rec.Key, rec.Route)
	if gErr != nil {
		return nil, gErr
	}
	if existing == nil {
		// Released between the insert and the read: report in progress.
		return &models.IdempotencyRecord{Key: rec.Key, Route: rec.Route, RequestHash: rec.RequestHash}, nil
	}
	if !takeOver || existing.StatusCode != 0 || existing.RequestHash != rec.RequestHash ||
		existing.ClaimToken == "" || existing.ClaimedAt == nil || now.Sub(*existing.ClaimedAt) < claimLease {
		return existing, nil
	}
	res := r.db(ctx, false).Table(models.IdempotencyRecord{}.TableName()).
		Where("id = ? AND claim_token = ? AND status_code = 0", existing.ID, existing.ClaimToken).
		Updates(map[string]any{"claim_token": rec.ClaimToken, "claimed_at": now})
	if res.Error != nil {
		return nil, fmt.Errorf("ats: take over idempotency claim: %w", res.Error)
	}
	if res.RowsAffected == 1 {
		rec.ID = existing.ID
		return nil, nil
	}
	// It finished, or another retry took it: answer from the row as it is.
	if existing, err = r.Get(ctx, rec.TenantID, rec.Key, rec.Route); err != nil {
		return nil, err
	}
	if existing == nil {
		return &models.IdempotencyRecord{Key: rec.Key, Route: rec.Route, RequestHash: rec.RequestHash}, nil
	}
	return existing, nil
}

func (r *idempotencyRepository) Complete(ctx context.Context, rec *models.IdempotencyRecord) error {
	n, err := storeResponse(r.db(ctx, false), rec.ID, rec.ClaimToken, rec.Response, rec.StatusCode)
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("ats: complete idempotency key %s: %d rows updated", rec.ID, n)
	}
	return nil
}

func (r *idempotencyRepository) Release(ctx context.Context, rec *models.IdempotencyRecord) error {
	if err := r.db(ctx, false).Unscoped().
		Where("id = ? AND claim_token = ? AND status_code = 0", rec.ID, rec.ClaimToken).
		Delete(&models.IdempotencyRecord{}).Error; err != nil {
		return fmt.Errorf("ats: release idempotency key: %w", err)
	}
	return nil
}
