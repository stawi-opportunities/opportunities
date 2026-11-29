//go:build eval

package matchingeval

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Job is one live listing of the catalogue snapshot.
type Job struct {
	ID            string
	Slug          string
	Kind          string
	Title         string
	Description   string
	IssuingEntity string
	Country       string
	Region        string
	City          string
	Remote        bool
	Employment    string
	Seniority     string
	FirstSeenAt   time.Time
	PostedAt      *time.Time
	Attributes    map[string]any
	AttributesRaw string
	Embedding     string // pgvector text literal, as dumped
	// EmbeddingVersion is the document format of Embedding (snapshots taken
	// before the column existed: 1, the E5 "passage: " prefix).
	EmbeddingVersion int
}

// Attr returns a string attribute ("" when absent or not a string).
func (j Job) Attr(key string) string {
	if v, ok := j.Attributes[key].(string); ok {
		return v
	}
	return ""
}

// snapshotColumns is the column order scripts/eval-matching-snapshot.sh dumps.
var snapshotColumns = []string{
	"canonical_id", "slug", "kind", "title", "description", "issuing_entity", "country", "region", "city",
	"remote", "employment_type", "seniority", "status", "hidden", "first_seen_at", "posted_at", "attributes", "embedding",
}

// LoadCatalogue reads a gzipped CSV snapshot of the live catalogue.
func LoadCatalogue(path string) ([]Job, error) {
	f, err := os.Open(path) //nolint:gosec // operator-supplied snapshot path
	if err != nil {
		return nil, fmt.Errorf("open catalogue: %w", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("gunzip catalogue: %w", err)
	}
	r := csv.NewReader(gz)
	r.ReuseRecord = false
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("read catalogue header: %w", err)
	}
	versioned := len(header) == len(snapshotColumns)+1 && header[len(header)-1] == "embedding_version"
	if strings.Join(header[:min(len(header), len(snapshotColumns))], ",") != strings.Join(snapshotColumns, ",") ||
		(len(header) != len(snapshotColumns) && !versioned) {
		return nil, fmt.Errorf("catalogue header %v, want %v [+ embedding_version]", header, snapshotColumns)
	}
	var out []Job
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read catalogue row %d: %w", len(out)+1, err)
		}
		j := Job{
			ID: rec[0], Slug: rec[1], Kind: rec[2], Title: rec[3], Description: rec[4], IssuingEntity: rec[5],
			Country: rec[6], Region: rec[7], City: rec[8], Remote: rec[9] == "t" || rec[9] == "true",
			Employment: rec[10], Seniority: rec[11], AttributesRaw: rec[16], Embedding: rec[17],
			EmbeddingVersion: 1,
		}
		if versioned {
			if j.EmbeddingVersion, err = strconv.Atoi(rec[18]); err != nil {
				return nil, fmt.Errorf("row %s embedding_version: %w", j.ID, err)
			}
		}
		if j.FirstSeenAt, err = parsePGTime(rec[14]); err != nil {
			return nil, fmt.Errorf("row %s first_seen_at: %w", j.ID, err)
		}
		if rec[15] != "" {
			t, err := parsePGTime(rec[15])
			if err != nil {
				return nil, fmt.Errorf("row %s posted_at: %w", j.ID, err)
			}
			j.PostedAt = &t
		}
		if err := json.Unmarshal([]byte(j.AttributesRaw), &j.Attributes); err != nil {
			return nil, fmt.Errorf("row %s attributes: %w", j.ID, err)
		}
		out = append(out, j)
	}
	return out, nil
}

func parsePGTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05-07"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsable time %q", s)
}

// SnapshotTakenAt is the newest first_seen_at: the snapshot's "now".
func SnapshotTakenAt(jobs []Job) time.Time {
	var newest time.Time
	for _, j := range jobs {
		if j.FirstSeenAt.After(newest) {
			newest = j.FirstSeenAt
		}
	}
	return newest
}

// InsertCatalogue loads the snapshot into the opportunities table, shifting
// first_seen_at by shift so listing ages match the snapshot's day.
func InsertCatalogue(ctx context.Context, db *sql.DB, jobs []Job, shift time.Duration) error {
	const cols = 17
	const batch = 100
	for start := 0; start < len(jobs); start += batch {
		end := min(start+batch, len(jobs))
		var b strings.Builder
		b.WriteString(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, issuing_entity, country, region, city,
 remote, apply_url, employment_type, seniority, first_seen_at, posted_at, attributes, embedding) VALUES `)
		args := make([]any, 0, (end-start)*cols)
		for i, j := range jobs[start:end] {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('(')
			for c := 1; c <= cols; c++ {
				if c > 1 {
					b.WriteByte(',')
				}
				n := i*cols + c
				switch c {
				case 16:
					b.WriteString("$" + strconv.Itoa(n) + "::jsonb")
				case 17:
					b.WriteString("$" + strconv.Itoa(n) + "::vector")
				default:
					b.WriteString("$" + strconv.Itoa(n))
				}
			}
			b.WriteByte(')')
			var posted any
			if j.PostedAt != nil {
				posted = j.PostedAt.Add(shift)
			}
			args = append(args, j.ID, j.Slug, j.Kind, j.Title, j.Description, j.IssuingEntity, j.Country, j.Region, j.City,
				j.Remote, "https://example.invalid/apply/"+j.ID, j.Employment, j.Seniority, j.FirstSeenAt.Add(shift), posted,
				j.AttributesRaw, j.Embedding)
		}
		if _, err := db.ExecContext(ctx, b.String(), args...); err != nil {
			return fmt.Errorf("insert catalogue rows %d-%d: %w", start, end, err)
		}
	}
	return nil
}
