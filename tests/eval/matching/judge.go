//go:build eval

package matchingeval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// judgePromptVersion is part of every cache key: bump it when the prompt
// changes so cached verdicts are asked again.
const judgePromptVersion = "judge-v1"

// Verdict is the LLM judge's reading of one (case, listing) pair.
type Verdict struct {
	CaseID    string `json:"case_id"`
	JobID     string `json:"job_id"`
	Title     string `json:"title"`
	Field     string `json:"field"`     // match | adjacent | wrong
	Seniority string `json:"seniority"` // fit | too_junior | too_senior | unclear
	Location  string `json:"location"`  // ok | incompatible | unclear
	Relevant  bool   `json:"relevant"`
	Reason    string `json:"reason"`
}

// Chatter is the slice of the extraction client the judge needs.
type Chatter interface {
	Prompt(ctx context.Context, systemPrompt, userContent string) (string, error)
}

// Judge asks the local model about pairs it has not judged before and keeps
// every verdict in a JSON file, so a rerun only pays for new pairs.
type Judge struct {
	llm   Chatter
	path  string
	mu    sync.Mutex
	cache map[string]Verdict
	// Asked counts model calls made in this run.
	Asked int
}

// NewJudge loads the verdict cache at path (missing file = empty cache).
func NewJudge(llm Chatter, path string) (*Judge, error) {
	j := &Judge{llm: llm, path: path, cache: map[string]Verdict{}}
	raw, err := os.ReadFile(path) //nolint:gosec // test fixture
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read judgments: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &j.cache); err != nil {
			return nil, fmt.Errorf("decode judgments: %w", err)
		}
	}
	return j, nil
}

// Save writes the cache back, sorted for stable diffs.
func (j *Judge) Save() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	keys := make([]string, 0, len(j.cache))
	for k := range j.cache {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		v, _ := json.Marshal(j.cache[k])
		fmt.Fprintf(&b, "  %q: %s", k, v)
		if i < len(keys)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return os.WriteFile(j.path, []byte(b.String()), 0o600)
}

func verdictKey(c Case, job Job) string {
	sum := sha256.Sum256([]byte(judgePromptVersion + "|" + c.ID + "|" + c.CriteriaHash() + "|" + job.ID + "|" + job.Title))
	return hex.EncodeToString(sum[:10])
}

// Cached returns a stored verdict.
func (j *Judge) Cached(c Case, job Job) (Verdict, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	v, ok := j.cache[verdictKey(c, job)]
	return v, ok
}

const judgeSystem = `You are an experienced recruiter for African job markets. You judge whether job postings are sensible matches for one job seeker.
Judge ONLY against the seeker's stated criteria and CV below, never against how a search engine might see it.
For each posting decide:
- field: "match" if it is one of their relevant roles or clearly the same occupation, "adjacent" if it is a reasonable neighbouring role they could credibly do and might consider, "wrong" if it is a different occupation or profession.
- seniority: "fit" if the level suits their experience, "too_junior" (e.g. an internship or graduate role for an experienced person), "too_senior" (e.g. a director role for a graduate), or "unclear".
- location: "ok" if they could take it (on-site in a country they accept, or remote work open to where they live when they accept remote), "incompatible" if not (on-site elsewhere, remote only for residents of another country or region, or on-site when they only want remote), "unclear" if the posting does not say.
- relevant: true only if field is match or adjacent AND seniority is not too_junior/too_senior AND location is not incompatible.
- reason: at most 15 words.
Answer with JSON only: {"jobs":[{"id":"...","field":"...","seniority":"...","location":"...","relevant":true,"reason":"..."}]}`

var reSpace = regexp.MustCompile(`\s+`)
var reTags = regexp.MustCompile(`<[^>]+>`)

func plain(s string, n int) string {
	s = reTags.ReplaceAllString(s, " ")
	s = strings.NewReplacer("&amp;", "&", "&nbsp;", " ", "&lt;", "<", "&gt;", ">", "&#39;", "'", "&quot;", `"`).Replace(s)
	s = strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func seekerBlock(c Case) string {
	var b strings.Builder
	fmt.Fprintf(&b, "SEEKER: %s\n", c.Summary)
	fmt.Fprintf(&b, "Lives in: %s. Accepts on-site/hybrid work in: %s. Accepts remote: %v. Remote only: %v.\n",
		c.HomeCountry, strings.Join(c.AcceptCountries, ", "), c.RemoteOK, c.RemoteOnly)
	fmt.Fprintf(&b, "Works in languages: %s.\n", strings.Join(c.Languages, ", "))
	fmt.Fprintf(&b, "Seniority: %s, %d years. Acceptable levels: %s.\n", c.Seniority, c.YearsExperience, strings.Join(c.AcceptableSeniority, ", "))
	fmt.Fprintf(&b, "Fields: %s.\nExpected roles: %s.\n", strings.Join(c.Fields, ", "), strings.Join(c.RelevantRoles, "; "))
	if len(c.AdjacentRoles) > 0 {
		fmt.Fprintf(&b, "Acceptable neighbouring roles: %s.\n", strings.Join(c.AdjacentRoles, "; "))
	}
	fmt.Fprintf(&b, "Examples of wrong matches: %s.\n", strings.Join(c.WrongRoles, "; "))
	fmt.Fprintf(&b, "CV (start):\n%s\n", plain(c.Text, 1500))
	return b.String()
}

func jobCard(i int, j Job) string {
	remote := "no"
	if jobIsRemote(j) {
		remote = "yes"
	}
	return fmt.Sprintf("[%d] id=%s\nTitle: %s\nEmployer: %s\nLocation: %s | country: %s | remote: %s\nLanguage: %s | type: %s\nDescription: %s\n",
		i+1, j.ID, j.Title, j.IssuingEntity, firstNonEmpty(j.Attr("location_text"), j.City, "(not stated)"),
		firstNonEmpty(j.Country, j.Attr("country"), "(not stated)"), remote, firstNonEmpty(j.Attr("language"), "?"),
		firstNonEmpty(j.Employment, "?"), plain(j.Description, 700))
}

// JudgeAll returns a verdict per listing, asking the model in one batch for
// the ones not yet cached.
func (j *Judge) JudgeAll(ctx context.Context, c Case, jobs []Job) (map[string]Verdict, error) {
	out := map[string]Verdict{}
	var todo []Job
	for _, job := range jobs {
		if v, ok := j.Cached(c, job); ok {
			out[job.ID] = v
			continue
		}
		todo = append(todo, job)
	}
	for start := 0; start < len(todo); start += 8 {
		if err := j.askSplitting(ctx, c, todo[start:min(start+8, len(todo))], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// askSplitting judges a batch, halving it when the model keeps missing a
// posting in its reply.
func (j *Judge) askSplitting(ctx context.Context, c Case, batch []Job, out map[string]Verdict) error {
	got, err := j.ask(ctx, c, batch)
	if err != nil && len(batch) > 1 {
		mid := len(batch) / 2
		if err := j.askSplitting(ctx, c, batch[:mid], out); err != nil {
			return err
		}
		return j.askSplitting(ctx, c, batch[mid:], out)
	}
	if err != nil {
		return err
	}
	for _, v := range got {
		out[v.JobID] = v
	}
	return nil
}

func (j *Judge) ask(ctx context.Context, c Case, jobs []Job) ([]Verdict, error) {
	var b strings.Builder
	b.WriteString(seekerBlock(c))
	b.WriteString("\nPOSTINGS:\n")
	for i, job := range jobs {
		b.WriteString(jobCard(i, job))
		b.WriteByte('\n')
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		j.mu.Lock()
		j.Asked++
		j.mu.Unlock()
		raw, err := j.llm.Prompt(ctx, judgeSystem, b.String())
		if err != nil {
			lastErr = err
			continue
		}
		var resp struct {
			Jobs []Verdict `json:"jobs"`
		}
		if err := json.Unmarshal([]byte(extractJSON(raw)), &resp); err != nil {
			lastErr = fmt.Errorf("decode judge reply: %w", err)
			continue
		}
		byID := map[string]Verdict{}
		for _, v := range resp.Jobs {
			byID[strings.TrimSpace(v.JobID)] = v
		}
		var out []Verdict
		missing := false
		for _, job := range jobs {
			v, ok := byID[job.ID]
			if !ok {
				missing = true
				break
			}
			v.CaseID, v.JobID, v.Title = c.ID, job.ID, job.Title
			v.Relevant = (v.Field == "match" || v.Field == "adjacent") &&
				v.Seniority != "too_junior" && v.Seniority != "too_senior" && v.Location != "incompatible"
			out = append(out, v)
		}
		if missing {
			lastErr = fmt.Errorf("judge reply missed a posting")
			continue
		}
		j.mu.Lock()
		for i, job := range jobs {
			j.cache[verdictKey(c, job)] = out[i]
		}
		j.mu.Unlock()
		return out, nil
	}
	return nil, fmt.Errorf("judge %s: %w", c.ID, lastErr)
}

// UnmarshalJSON accepts the model's "id" key as JobID.
func (v *Verdict) UnmarshalJSON(b []byte) error {
	type alias Verdict
	var a struct {
		alias
		ID string `json:"id"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	*v = Verdict(a.alias)
	if v.JobID == "" {
		v.JobID = a.ID
	}
	return nil
}

func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	if i := strings.LastIndex(s, "}"); i >= 0 && i < len(s)-1 {
		s = s[:i+1]
	}
	return s
}
