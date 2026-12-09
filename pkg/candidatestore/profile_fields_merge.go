package candidatestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// ErrInvalidProfileFields means a PUT body is not a profile-fields object.
var ErrInvalidProfileFields = errors.New("candidatestore: invalid profile-fields body")

// mergeAttempts bounds the read-merge-write retries of UpdateProfileFields
// when another writer changes the row in between.
const mergeAttempts = 3

// MergeProfileFields lays a PUT body over stored: each field whose key the
// body sends takes the body's value, whole (a list replaces the list, so a
// removed row never keeps old keys); a field it does not send keeps the
// stored value. A key sent empty or null clears the field.
//
// work_details merge answer by answer: an allowed value sets the answer, an
// empty value (or null) for a known question clears it, anything else is
// ignored. A years answer raises years_experience to its floor unless the
// body sets years_experience itself.
func MergeProfileFields(stored *ProfileFields, raw []byte) (*ProfileFields, error) {
	if stored == nil {
		return nil, fmt.Errorf("candidatestore: merge: no stored fields")
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sent); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidProfileFields, err)
	}
	var body ProfileFields
	var answers struct {
		WorkDetails map[string]*string `json:"work_details"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidProfileFields, err)
	}
	if err := json.Unmarshal(raw, &answers); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidProfileFields, err)
	}

	out := *stored
	ov, bv := reflect.ValueOf(&out).Elem(), reflect.ValueOf(body)
	t := ov.Type()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" || name == "work_details" {
			continue
		}
		if _, ok := sent[name]; ok {
			ov.Field(i).Set(bv.Field(i))
		}
	}

	details := stored.WorkDetails.Merge(nil)
	for k, v := range answers.WorkDetails {
		val := ""
		if v != nil {
			val = *v
		}
		if strings.TrimSpace(val) == "" {
			if domain.IsWorkQuestion(k) {
				delete(details, strings.TrimSpace(strings.ToLower(k)))
			}
			continue
		}
		details = details.Merge(domain.CleanWorkDetails(map[string]string{k: val}))
	}
	out.WorkDetails = details
	if _, setsYears := sent["years_experience"]; !setsYears {
		if floor := details.YearsFloor(); floor > out.YearsExperience {
			out.YearsExperience = floor
		}
	}
	return &out, nil
}

// UpdateProfileFields reads the stored fields, merges the PUT body over them
// (MergeProfileFields) and writes the result only if the row did not change
// in between; on a concurrent change it reads again, a few times.
func UpdateProfileFields(ctx context.Context, db *sql.DB, candidateID string, raw []byte) (*ProfileFields, error) {
	var lastErr error
	for range mergeAttempts {
		stored, _, err := GetProfileFields(ctx, db, candidateID)
		if err != nil {
			return nil, err
		}
		merged, err := MergeProfileFields(stored, raw)
		if err != nil {
			return nil, err
		}
		merged.ContactDetails = nil
		at := stored.UpdatedAt
		err = putProfileFields(ctx, db, candidateID, merged, &at)
		if err == nil {
			return merged, nil
		}
		if !errors.Is(err, ErrProfileChanged) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}
