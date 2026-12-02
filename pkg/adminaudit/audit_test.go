package adminaudit

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNewEntry(t *testing.T) {
	if _, err := NewEntry(Change{Action: "a", ResourceType: "r"}); !errors.Is(err, ErrNoActor) {
		t.Fatalf("an entry without an operator must be refused, got %v", err)
	}
	if _, err := NewEntry(Change{ActorID: "p1"}); err == nil {
		t.Fatal("action and resource type are required")
	}
	e, err := NewEntry(Change{ActorID: "p1", Action: "setting.update", ResourceType: "setting", ResourceID: "k",
		Before: nil, After: map[string]string{"value": "x"}, Reason: strings.Repeat("r", 2000)})
	if err != nil {
		t.Fatal(err)
	}
	if e.Before != nil || !json.Valid(e.After) || len(e.Reason) != maxReasonLen {
		t.Fatalf("entry %+v", e)
	}
	e, _ = NewEntry(Change{ActorID: "p1", Action: "a", ResourceType: "r", Before: json.RawMessage(`{"a":1}`), After: (*int)(nil)})
	if string(e.Before) != `{"a":1}` || e.After != nil {
		t.Fatalf("raw and typed-nil values: %s %s", e.Before, e.After)
	}
}

// A reason is truncated on a rune boundary, never mid-character.
func TestReasonTruncatesOnRuneBoundary(t *testing.T) {
	e, err := NewEntry(Change{ActorID: "p", Action: "a", ResourceType: "r", Reason: strings.Repeat("é", 600)})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(e.Reason) || len(e.Reason) > maxReasonLen || len(e.Reason) < maxReasonLen-1 {
		t.Fatalf("len %d valid %v", len(e.Reason), utf8.ValidString(e.Reason))
	}
}
