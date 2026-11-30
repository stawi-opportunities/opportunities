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

// EffectiveValue is one consumer's resolved value of a setting, over its
// instances (pods).
type EffectiveValue struct {
	// Value is the value the fresh instances agree on (or the latest
	// report's when none is fresh).
	Value      string    `json:"value"`
	ReportedAt time.Time `json:"reported_at"`
	// Stale: no instance reported within the last few minutes.
	Stale bool `json:"stale"`
	// Instances is how many instances reported recently.
	Instances int `json:"instances"`
	// Disagree: recent instances run different values (a rollout in
	// progress, or a pod on an old setting); Values lists them.
	Disagree bool     `json:"disagree"`
	Values   []string `json:"values,omitempty"`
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
		v := View{Def: d, Effective: effectiveOf(d.Key, reports, now)}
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
		return nil, confirmError(d, false)
	}
	if err := s.checkPairs(ctx, d, norm); err != nil {
		return nil, err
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
	// The value a reset falls back to is the consumer's env var, which the
	// api cannot see, or the default. A safety knob's reset therefore always
	// needs a confirmation: it may loosen the rule.
	if (d.Confirm || d.ConfirmWhen != "") && !req.Confirmed {
		return confirmError(d, true)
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

// ComponentValues returns keys as every running instance of component runs
// them (see Repository.ComponentValues).
func (s *Service) ComponentValues(ctx context.Context, component string, keys []string) (map[string]string, error) {
	return s.repo.ComponentValues(ctx, component, keys)
}

// effectiveOf aggregates the reports of key per component.
func effectiveOf(key string, reports []EffectiveReport, now time.Time) map[string]EffectiveValue {
	out := map[string]EffectiveValue{}
	for _, rep := range reports {
		val, ok := rep.Values[key]
		if !ok {
			continue
		}
		e, seen := out[rep.Component]
		if !seen || rep.ReportedAt.After(e.ReportedAt) {
			e.ReportedAt = rep.ReportedAt
			if e.Instances == 0 {
				e.Value = val
			}
		}
		if rep.Fresh(now) {
			if e.Instances == 0 {
				e.Value = val
			}
			e.Instances++
			found := false
			for _, v := range e.Values {
				if sameValue(key, v, val) {
					found = true
				}
			}
			if !found {
				e.Values = append(e.Values, val)
			}
		}
		out[rep.Component] = e
	}
	for c, e := range out {
		e.Stale = e.Instances == 0
		e.Disagree = len(e.Values) > 1
		if !e.Disagree {
			e.Values = nil
		}
		out[c] = e
	}
	return out
}

// ConfirmError is ErrConfirmRequired with the operator-facing reason.
type ConfirmError struct {
	Key     string
	Message string
}

func (e *ConfirmError) Error() string { return "crawlsettings: " + e.Key + ": " + e.Message }

// Is makes errors.Is(err, ErrConfirmRequired) hold.
func (e *ConfirmError) Is(target error) bool { return target == ErrConfirmRequired }

func confirmError(d Def, reset bool) error {
	var msg string
	switch {
	case reset:
		msg = fmt.Sprintf("resetting %s applies the deploy env value of %s, or the default %s; the api cannot see the env value", d.Label, d.Env, d.Default)
	case d.Confirm:
		msg = fmt.Sprintf("%s can hide or expose listings in bulk", d.Label)
	default:
		msg = fmt.Sprintf("this value loosens %s beyond its default (%s)", d.Label, d.Default)
	}
	return &ConfirmError{Key: d.Key, Message: msg}
}

// pairs are breaker floors and caps that must stay ordered: a min_rows
// above max_rows would make the max_fraction cap unreachable.
var pairs = map[string]struct {
	other string
	isMin bool
}{
	KeyExpiryMinRows:    {KeyExpiryMaxRows, true},
	KeyExpiryMaxRows:    {KeyExpiryMinRows, false},
	KeyReconcileMinRows: {KeyReconcileMaxRows, true},
	KeyReconcileMaxRows: {KeyReconcileMinRows, false},
}

// checkPairs refuses a value that breaks min_rows <= max_rows against the
// counterpart's stored override, else its default. It reads the counterpart
// outside the write's lock, so two operators changing min_rows and max_rows
// at the same moment can still cross them; that is accepted: the workers
// clamp at run time (jobqueue policies keep MinRows <= MaxRows), so the
// share cap holds either way and the next edit is refused until fixed.
func (s *Service) checkPairs(ctx context.Context, d Def, norm string) error {
	pair, ok := pairs[d.Key]
	if !ok {
		return nil
	}
	other, _ := Lookup(pair.other)
	otherVal := other.Default
	rows, err := s.repo.All(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Key == pair.other && r.active() {
			otherVal = r.Value
		}
	}
	v, _ := d.number(norm)
	o, _ := other.number(otherVal)
	if (pair.isMin && v > o) || (!pair.isMin && v < o) {
		bound := "at least"
		if pair.isMin {
			bound = "at most"
		}
		return fmt.Errorf("%w: %s must stay %s %s (%s)", ErrInvalidValue, d.Key, bound, other.Key, otherVal)
	}
	return nil
}
