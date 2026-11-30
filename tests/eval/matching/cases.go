//go:build eval

package matchingeval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Case is one CV of the eval set and the ground truth a person would expect.
// Written by hand (cases.json); never derived from the matching system.
type Case struct {
	ID                  string   `json:"id"`
	File                string   `json:"file"`
	Summary             string   `json:"summary"`
	HomeCountry         string   `json:"home_country"`
	AcceptCountries     []string `json:"accept_countries"`
	RemoteOK            bool     `json:"remote_ok"`
	RemoteOnly          bool     `json:"remote_only"`
	Languages           []string `json:"languages"`
	Seniority           string   `json:"seniority"`
	AcceptableSeniority []string `json:"acceptable_seniority"`
	YearsExperience     int      `json:"years_experience"`
	Fields              []string `json:"fields"`
	RelevantRoles       []string `json:"relevant_roles"`
	AdjacentRoles       []string `json:"adjacent_roles"`
	WrongRoles          []string `json:"wrong_roles"`

	// Text is the CV plain text (loaded from File).
	Text string `json:"-"`
}

// CriteriaHash fingerprints the ground truth so judgments are re-asked when
// the criteria change.
func (c Case) CriteriaHash() string {
	cp := c
	cp.Text = ""
	b, _ := json.Marshal(cp)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// LoadCases reads cases.json and every CV file next to it.
func LoadCases(dir string) ([]Case, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "cases.json")) //nolint:gosec // test fixture
	if err != nil {
		return nil, fmt.Errorf("read cases: %w", err)
	}
	var cases []Case
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("decode cases: %w", err)
	}
	seen := map[string]bool{}
	for i := range cases {
		c := &cases[i]
		if c.ID == "" || seen[c.ID] {
			return nil, fmt.Errorf("case %d: empty or duplicate id %q", i, c.ID)
		}
		seen[c.ID] = true
		text, err := os.ReadFile(filepath.Join(dir, c.File)) //nolint:gosec // test fixture
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", c.ID, err)
		}
		c.Text = string(text)
		if len(c.Languages) == 0 {
			c.Languages = []string{"en"}
		}
	}
	return cases, nil
}
