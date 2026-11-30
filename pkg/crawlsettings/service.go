package crawlsettings

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
)

// Errors the API maps to responses.
var (
	ErrUnknownKey      = errors.New("crawlsettings: unknown setting")
	ErrInvalidValue    = errors.New("crawlsettings: invalid value")
	ErrConfirmRequired = errors.New("crawlsettings: this switch needs an explicit confirmation")
)

// View is one setting as the admin UI shows it.
type View struct {
	Def
	// Override is the admin value, nil when the setting uses its env var
	// or default.
	Override  *string    `json:"override"`
	Version   int        `json:"version"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	// Effective is the value each consumer last reported it resolved
	// (override, its own env, or the default), keyed by component.
	Effective map[string]EffectiveValue `json:"effective"`
}

// EffectiveValue is one consumer's resolved value of a setting.
type EffectiveValue struct {
	Value      string    `json:"value"`
	ReportedAt time.Time `json:"reported_at"`
	Stale      bool      `json:"stale"`
}

// SetRequest changes one setting.
type SetRequest struct {
	Key   string
	Value string
	// ExpectedVersion is the Version the caller read (0: no override yet).
	// A negative value skips the check.
	ExpectedVersion int
	// Confirmed must be true to change a Def.Confirm switch.
	Confirmed bool
	ActorID   string
	Reason    string
}

// ResetRequest removes an override so the setting falls back to its env
// var or default.
type ResetRequest struct {
	Key             string
	ExpectedVersion int
	Confirmed       bool
	ActorID         string
	Reason          string
}

// Service is the business layer the admin API calls.
type Service struct {
	repo *Repository
}

// NewService builds the service.
func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// List returns every setting with its override.
func (s *Service) List(ctx context.Context) ([]View, error) {
	rows, err := s.repo.All(ctx)
	if err != nil {
		return nil, err
	}
	byKeyRow := make(map[string]Setting, len(rows))
	for _, r := range rows {
		byKeyRow[r.Key] = r
	}
	reports, err := s.repo.Reports(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]View, 0, len(defs))
	for _, d := range defs {
		v := View{Def: d, Effective: map[string]EffectiveValue{}}
		for i := range reports {
			if val, ok := reports[i].Values[d.Key]; ok {
				v.Effective[reports[i].Component] = EffectiveValue{
					Value: val, ReportedAt: reports[i].ReportedAt, Stale: !reports[i].Fresh(now),
				}
			}
		}
		if r, ok := byKeyRow[d.Key]; ok {
			at := r.UpdatedAt
			v.Version, v.UpdatedBy, v.UpdatedAt = r.Version, r.UpdatedBy, &at
			if r.active() {
				val := r.Value
				v.Override = &val
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// auditValue is the before/after shape of a setting in the audit log.
type auditValue struct {
	Value   string `json:"value"`
	Version int    `json:"version"`
}

func valueOf(s *Setting) any {
	if s == nil || !s.active() {
		return nil
	}
	return auditValue{Value: s.Value, Version: s.Version}
}

// Set validates and stores an override, auditing it in the same transaction.
func (s *Service) Set(ctx context.Context, req SetRequest) (*Setting, error) {
	d, ok := Lookup(req.Key)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKey, req.Key)
	}
	norm, err := d.Normalize(req.Value)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidValue, err.Error())
	}
	if d.NeedsConfirm(norm) && !req.Confirmed {
		return nil, fmt.Errorf("%w: %s", ErrConfirmRequired, d.Key)
	}
	return s.repo.apply(ctx, write{
		key: d.Key, value: norm, expectedVersion: req.ExpectedVersion, actor: req.ActorID,
	}, func(prev *Setting) (*adminaudit.Entry, error) {
		return adminaudit.NewEntry(adminaudit.Change{
			ActorID: req.ActorID, Action: "setting.update", ResourceType: "setting", ResourceID: d.Key,
			Before: valueOf(prev), After: auditValue{Value: norm, Version: nextVersion(prev)},
			Reason: req.Reason,
		})
	})
}

func nextVersion(prev *Setting) int {
	if prev == nil {
		return 1
	}
	return prev.Version + 1
}

// Reset removes an override, auditing it.
func (s *Service) Reset(ctx context.Context, req ResetRequest) error {
	d, ok := Lookup(req.Key)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownKey, req.Key)
	}
	if d.Confirm && !req.Confirmed {
		return fmt.Errorf("%w: %s", ErrConfirmRequired, d.Key)
	}
	_, err := s.repo.apply(ctx, write{
		key: d.Key, remove: true, expectedVersion: req.ExpectedVersion, actor: req.ActorID,
	}, func(prev *Setting) (*adminaudit.Entry, error) {
		return adminaudit.NewEntry(adminaudit.Change{
			ActorID: req.ActorID, Action: "setting.reset", ResourceType: "setting", ResourceID: d.Key,
			Before: valueOf(prev), After: nil, Reason: req.Reason,
		})
	})
	return err
}

// ErrNoFreshReport: the component has not reported its effective values
// recently, so an action that depends on them is refused.
var ErrNoFreshReport = errors.New("crawlsettings: no recent effective-values report from the component")

// FreshReport returns component's report, or ErrNoFreshReport when it is
// missing or stale.
func (s *Service) FreshReport(ctx context.Context, component string) (*EffectiveReport, error) {
	rep, err := s.repo.Reported(ctx, component)
	if err != nil {
		return nil, err
	}
	if !rep.Fresh(time.Now()) {
		return nil, ErrNoFreshReport
	}
	return rep, nil
}
