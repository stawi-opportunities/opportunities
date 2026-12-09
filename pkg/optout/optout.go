// Package optout is the owner-managed crawl opt-out list: sites (domains,
// brands or URL prefixes) that asked us to stop crawling them. An entry
// refuses every fetch of the site in every crawl-plane process
// (crawlpolicy.ErrOptedOut) within the provider's refresh interval, and the
// admin API stops the site's sources when it is added. The list is the only
// thing besides a site's own technical refusal that keeps a reachable site
// out of the crawl (docs/ops/crawl-framework.md, "Opt-out").
package optout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Entry is one opt-out (crawl database).
type Entry struct {
	domain.BaseModel
	// Kind and Value name the site (crawlpolicy.OptOutKind; Value is
	// canonical, crawlpolicy.NormalizeOptOut).
	Kind  string `gorm:"type:varchar(16);not null;uniqueIndex:idx_crawl_opt_outs_kind_value,priority:1;check:crawl_opt_outs_kind_valid,kind IN ('domain','brand','url_prefix')" json:"kind"`
	Value string `gorm:"type:varchar(512);not null;uniqueIndex:idx_crawl_opt_outs_kind_value,priority:2" json:"value"`
	// Reason records who asked and how (an email from the site's owner, a
	// takedown notice), for the audit trail.
	Reason string `gorm:"type:text;not null" json:"reason"`
	// RequestedAt is when the site asked us to stop.
	RequestedAt time.Time `gorm:"type:timestamptz;not null;default:now()" json:"requested_at"`
	AddedBy     string    `gorm:"type:varchar(64);not null;default:''" json:"added_by"`
}

// TableName is the opt-out table.
func (Entry) TableName() string { return "crawl_opt_outs" }

// Rule is the entry as a crawlpolicy rule.
func (e Entry) Rule() crawlpolicy.OptOutRule {
	return crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutKind(e.Kind), Value: e.Value}
}

var (
	// ErrExists: the same site is already on the list.
	ErrExists = errors.New("optout: the site is already on the opt-out list")
	// ErrNotFound: no entry with that id.
	ErrNotFound = errors.New("optout: entry not found")
)

// Repository reads and writes the list. db is transaction-aware
// (repository.TxAware), so an admin change and its audit row commit
// together.
type Repository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewRepository builds the repository over the crawl database.
func NewRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *Repository {
	return &Repository{db: db}
}

// List returns every entry, newest first.
func (r *Repository) List(ctx context.Context) ([]Entry, error) {
	var rows []Entry
	if err := r.db(ctx, true).Order("requested_at DESC, created_at DESC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("optout: list: %w", err)
	}
	return rows, nil
}

// NewEntry validates and normalises an entry to add.
func NewEntry(kind, value, reason string, requestedAt time.Time, addedBy string) (*Entry, error) {
	v, err := crawlpolicy.NormalizeOptOut(crawlpolicy.OptOutKind(kind), value)
	if err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("optout: a reason is required (who asked, and how)")
	}
	if requestedAt.IsZero() {
		requestedAt = time.Now().UTC()
	}
	return &Entry{Kind: kind, Value: v, Reason: reason, RequestedAt: requestedAt.UTC(), AddedBy: addedBy}, nil
}

// Create inserts e (from NewEntry). ErrExists when the site is listed.
func (r *Repository) Create(ctx context.Context, e *Entry) error {
	if err := r.db(ctx, false).Create(e).Error; err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrExists
		}
		return fmt.Errorf("optout: insert: %w", err)
	}
	return nil
}

// Delete removes an entry (hard delete: the audit log keeps the record) and
// returns it. ErrNotFound when there is none.
func (r *Repository) Delete(ctx context.Context, id string) (*Entry, error) {
	var e Entry
	res := r.db(ctx, false).Where("id = ?", id).Limit(1).Find(&e)
	if res.Error != nil {
		return nil, fmt.Errorf("optout: load %s: %w", id, res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	if err := r.db(ctx, false).Unscoped().Where("id = ?", id).Delete(&Entry{}).Error; err != nil {
		return nil, fmt.Errorf("optout: delete %s: %w", id, err)
	}
	return &e, nil
}

// lister is the Repository surface the Provider reads.
type lister interface {
	List(ctx context.Context) ([]Entry, error)
}

// DefaultRefreshInterval is how stale a Provider's snapshot may get before
// a caller re-reads the list.
const DefaultRefreshInterval = 30 * time.Second

// Provider serves the list to a crawl-plane process (crawlpolicy.OptOuts).
// It keeps a snapshot and re-reads it lazily, on the request path, once it
// is older than the refresh interval: one caller refreshes while the others
// keep the previous snapshot, so the hot path queries the database at most
// once per interval. A failed refresh keeps the previous snapshot; until the
// first successful read every caller gets the error (nothing is fetched
// unchecked).
type Provider struct {
	repo     lister
	interval time.Duration
	now      func() time.Time

	mu   sync.Mutex // held by the one refreshing caller
	snap atomic.Pointer[snapshot]
	// failedAt and failErr: the last failed first load, served to callers
	// for failBackoff so a database outage at start-up is not queried by
	// every caller in turn.
	failedAt atomic.Pointer[failure]
}

type failure struct {
	at  time.Time
	err error
}

// failBackoff is how long a failed first load is answered from memory.
const failBackoff = 2 * time.Second

type snapshot struct {
	list crawlpolicy.OptOutList
	at   time.Time
}

// NewProvider builds a provider over repo; interval <= 0 keeps the default.
func NewProvider(repo lister, interval time.Duration) *Provider {
	if interval <= 0 {
		interval = DefaultRefreshInterval
	}
	return &Provider{repo: repo, interval: interval, now: time.Now}
}

// OptOutList implements crawlpolicy.OptOuts.
func (p *Provider) OptOutList(ctx context.Context) (crawlpolicy.OptOutList, error) {
	s := p.snap.Load()
	if s != nil && p.now().Sub(s.at) < p.interval {
		return s.list, nil
	}
	if s != nil {
		// Stale: one caller refreshes, the rest use the previous list.
		if !p.mu.TryLock() {
			return s.list, nil
		}
	} else {
		if f := p.failedAt.Load(); f != nil && p.now().Sub(f.at) < failBackoff {
			return crawlpolicy.OptOutList{}, f.err
		}
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	if cur := p.snap.Load(); cur != nil && p.now().Sub(cur.at) < p.interval {
		return cur.list, nil
	}
	if err := p.Refresh(ctx); err != nil {
		if s != nil {
			util.Log(ctx).WithError(err).Warn("crawl opt-out list: refresh failed; keeping the previous list")
			return s.list, nil
		}
		p.failedAt.Store(&failure{at: p.now(), err: err})
		return crawlpolicy.OptOutList{}, err
	}
	return p.snap.Load().list, nil
}

// Refresh re-reads the list now.
func (p *Provider) Refresh(ctx context.Context) error {
	rows, err := p.repo.List(ctx)
	if err != nil {
		return err
	}
	rules := make([]crawlpolicy.OptOutRule, 0, len(rows))
	for _, r := range rows {
		rules = append(rules, r.Rule())
	}
	list := crawlpolicy.NewOptOutList(rules)
	for _, d := range list.Dropped() {
		util.Log(ctx).WithField("opt_out", d.String()).
			Error("crawl opt-out list: an entry cannot be read and is not applied; fix or re-add it")
	}
	p.snap.Store(&snapshot{list: list, at: p.now()})
	return nil
}
