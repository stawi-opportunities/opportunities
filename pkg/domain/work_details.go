package domain

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
)

// Work detail keys: the occupation answers of the simple (no-CV) onboarding.
const (
	// WorkYears is how long the seeker has done this work (a WorkYears* value).
	WorkYears = "years"
	// WorkLiveIn is whether a house help or nanny can live in: yes, no or either.
	WorkLiveIn = "live_in"
	// WorkDrivingLicence is whether a driver or rider holds a driving licence: yes or no.
	WorkDrivingLicence = "driving_licence"
	// WorkOwnMotorbike is whether a rider owns a motorbike: yes or no.
	WorkOwnMotorbike = "own_motorbike"
)

// WorkYears values, and the whole years each stands for in years_experience.
const (
	WorkYearsUnderOne    = "lt1"
	WorkYearsOneToTwo    = "1to2"
	WorkYearsThreeToFive = "3to5"
	WorkYearsOverFive    = "gt5"
)

var workDetailValues = map[string][]string{
	WorkYears:          {WorkYearsUnderOne, WorkYearsOneToTwo, WorkYearsThreeToFive, WorkYearsOverFive},
	WorkLiveIn:         {"yes", "no", "either"},
	WorkDrivingLicence: {"yes", "no"},
	WorkOwnMotorbike:   {"yes", "no"},
}

var workYearsFloor = map[string]int{
	WorkYearsUnderOne:    0,
	WorkYearsOneToTwo:    1,
	WorkYearsThreeToFive: 3,
	WorkYearsOverFive:    6,
}

// WorkDetails holds the known occupation answers (key → value), stored as a
// jsonb object.
type WorkDetails map[string]string

// CleanWorkDetails keeps only the known keys with an allowed value
// (trimmed, lower-cased); everything else is dropped.
func CleanWorkDetails(in map[string]string) WorkDetails {
	out := WorkDetails{}
	for k, v := range in {
		k = strings.TrimSpace(strings.ToLower(k))
		v = strings.TrimSpace(strings.ToLower(v))
		for _, ok := range workDetailValues[k] {
			if v == ok {
				out[k] = v
				break
			}
		}
	}
	return out
}

// YearsFloor is the whole years years_experience takes from the years
// answer: 0 when there is none or it is under one year.
func (w WorkDetails) YearsFloor() int {
	return workYearsFloor[w[WorkYears]]
}

// Merge returns w with every answer in update set over it.
func (w WorkDetails) Merge(update WorkDetails) WorkDetails {
	out := make(WorkDetails, len(w)+len(update))
	for k, v := range w {
		out[k] = v
	}
	for k, v := range update {
		out[k] = v
	}
	return out
}

// Value stores the answers as a JSON object ({} when empty).
func (w WorkDetails) Value() (driver.Value, error) {
	if w == nil {
		return "{}", nil
	}
	b, err := json.Marshal(map[string]string(w))
	if err != nil {
		return nil, fmt.Errorf("work details: encode: %w", err)
	}
	return string(b), nil
}

// Scan reads a jsonb object; NULL reads as empty.
func (w *WorkDetails) Scan(src any) error {
	var b []byte
	switch v := src.(type) {
	case nil:
		*w = WorkDetails{}
		return nil
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("work details: cannot scan %T", src)
	}
	m := map[string]string{}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("work details: decode: %w", err)
		}
	}
	*w = m
	return nil
}

// IsWorkQuestion reports whether key is one of the occupation questions.
func IsWorkQuestion(key string) bool {
	_, ok := workDetailValues[strings.TrimSpace(strings.ToLower(key))]
	return ok
}
