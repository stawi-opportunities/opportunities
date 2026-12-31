package matching

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/pitabwire/util"
)

// DailyCapQuery returns the number of 'generated' candidate_match_events
// rows for `candidateID` since the start of today (UTC).
type DailyCapQuery interface {
	TodayCount(ctx context.Context, candidateID string) (int, error)
}

// FanOutDeps is the minimal contract Path A needs.
type FanOutDeps struct {
	KNN      fanOutSearcher
	Store    matchUpserter
	EventLog matchEventWriter
	Reranker Reranker
	Weights  Weights
	Now      func() time.Time
	NewID    func() string // ID factory; defaults to xid-style hex
	// DailyCap is the optional query for today's per-candidate match count.
	// When nil (or unconfigured), the cap check is skipped — useful for
	// tests and for the bootstrap phase before any events exist.
	DailyCap DailyCapQuery
	// WeekCount optional — when set, enforces remaining weekly budget like GapFill.
	WeekCount weekMatchCounter
	// EnforceWeeklyCap when true (default for production wiring) applies weekly remaining.
	EnforceWeeklyCap bool
	// Seekers optional: loads candidates' seeker profiles so the seeker fit
	// rules (fit.go) apply to fan-out as they do to refresh. Needs
	// FanOutInput.Job.
	Seekers SeekerLookup
	// Titles optional: listing title vs seeker titles (occupation gate).
	Titles TitleSimilarity
	// Fit optional calibration; nil uses DefaultFitCalibration.
	Fit *FitCalibration
	// ReplayOnly is an operator re-fan-out after a rule change: it only
	// raises the score of existing 'new' matches. It inserts no rows, checks
	// and consumes no daily or weekly cap, and writes no per-match events
	// (the daily cap counts 'generated' events), so live budgets are untouched.
	// It never retires matches that no longer fit. Store must be a
	// MatchRefresher.
	ReplayOnly bool
}

// MatchRefresher updates existing matches only (see FanOutDeps.ReplayOnly).
type MatchRefresher interface {
	RefreshMatches(ctx context.Context, ms []Match) error
}

// SeekerLookup loads seeker profiles by candidate id (missing ids absent).
type SeekerLookup interface {
	SeekerProfiles(ctx context.Context, candidateIDs []string) (map[string]*SeekerProfile, error)
}

type fanOutSearcher interface {
	FanOutKNN(ctx context.Context, p FanOutKNNParams) ([]CandidateHit, error)
}
type matchUpserter interface {
	UpsertMatches(ctx context.Context, ms []Match) error
}

// matchReviver is implemented by stores whose upsert can revive a retired
// match (*Store); callers whose matches passed the fit rules use it.
type matchReviver interface {
	UpsertMatchesReviving(ctx context.Context, ms []Match) error
}

// upsertFitMatches writes matches that already passed the current fit rules
// and floor, reviving retired rows where the store supports it.
func upsertFitMatches(ctx context.Context, store matchUpserter, ms []Match) error {
	if rv, ok := store.(matchReviver); ok {
		return rv.UpsertMatchesReviving(ctx, ms)
	}
	return store.UpsertMatches(ctx, ms)
}

type matchEventWriter interface {
	WriteMatchEvent(ctx context.Context, m MatchEvent) error
	WriteMatchRunEvent(ctx context.Context, r MatchRunEvent) error
}

// FanOutInput is one CanonicalUpsertedV1 reduced to its matching-relevant fields.
type FanOutInput struct {
	CanonicalID   string
	OpportunityID string
	Kind          string
	Country       string
	SalaryMaxUSD  *int
	Embedding     []float32
	FirstSeenAt   time.Time
	Skills        []string
	// QueryText is the opportunity-side text (title + description) used as
	// the cross-encoder query. Empty disables reranking for this run.
	QueryText string
	// Job carries the listing facts seeker fit rules read; nil keeps the
	// semantic score for every candidate.
	Job *JobFacts
}

// FanOutResult summarises a single fan-out execution.
type FanOutResult struct {
	RunID             string
	CandidatesScanned int
	MatchesWritten    int
	Overflowed        int
	RerankerStatus    string
	LatencyMS         int
	// NewMatches are rows written with status=new (not overflow) — used
	// for optional per-match notifications.
	NewMatches []Match
}

// FanOut runs Path A end-to-end. Idempotent at the DB level (UpsertMatches
// + ON CONFLICT). Returns a summary suitable for telemetry.
func triggeredBy(deps FanOutDeps) string {
	if deps.ReplayOnly {
		return "refanout_replay"
	}
	return "canonical_upserted"
}

func FanOut(ctx context.Context, in FanOutInput, deps FanOutDeps) (FanOutResult, error) {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	idgen := deps.NewID
	if idgen == nil {
		idgen = newHexID
	}

	runID := idgen()
	startedAt := now()
	runEvt := MatchRunEvent{
		RunID:       runID,
		StartedAt:   startedAt,
		Path:        PathFanout,
		TriggeredBy: triggeredBy(deps),
		CanonicalID: in.CanonicalID,
	}
	defer func() {
		// Best-effort tail write. Errors here log but don't override
		// the caller's outcome.
		_ = deps.EventLog.WriteMatchRunEvent(ctx, runEvt)
	}()

	// 1. KNN retrieval. Limit hard-coded to 500 per spec §3.1.
	hits, err := deps.KNN.FanOutKNN(ctx, FanOutKNNParams{
		OppEmbedding: in.Embedding,
		OppKind:      in.Kind,
		OppCountry:   in.Country,
		OppSalaryMax: in.SalaryMaxUSD,
		Limit:        500,
	})
	if err != nil {
		runEvt.Status = "error"
		runEvt.LatencyMS = int(time.Since(startedAt).Milliseconds())
		return FanOutResult{RunID: runID}, fmt.Errorf("matching: fanout knn: %w", err)
	}
	runEvt.CandidatesScanned = len(hits)

	if len(hits) == 0 {
		runEvt.Status = "ok"
		runEvt.LatencyMS = int(time.Since(startedAt).Milliseconds())
		return FanOutResult{RunID: runID, CandidatesScanned: 0}, nil
	}

	// 2. Score each candidate using the deterministic Score function.
	type scored struct {
		hit   CandidateHit
		score Result
	}
	scoredHits := make([]scored, 0, len(hits))
	seekerFits, seekerProfiles := seekerFitsForFanOut(ctx, in, hits, deps)
	for _, h := range hits {
		if f, ok := seekerFits[h.CandidateID]; ok {
			if f.Blocked || f.Score < max(h.MinScore, fanOutShowFloor(deps)) {
				continue
			}
			scoredHits = append(scoredHits, scored{hit: h, score: Result{Cosine: CosineFromPGDistance(h.Distance), Total: f.Score}})
			continue
		}
		// We don't have the candidate's full feature bag in the hit; the
		// hit carries only the filter columns (kinds/countries/salary
		// floor). Score from those + the opportunity's signals.
		candSig := CandidateSignal{
			Embedding:      nil, // distance is already the source of truth for the cosine term; we feed it in below
			Skills:         nil, // skills overlap is neutral here — fanout uses the index, not the raw CV
			Countries:      h.Countries,
			SalaryFloorUSD: h.SalaryFloorUSD,
		}
		oppSig := OpportunitySignal{
			Embedding:    in.Embedding,
			Skills:       in.Skills,
			Country:      in.Country,
			SalaryMaxUSD: in.SalaryMaxUSD,
			FirstSeenAt:  in.FirstSeenAt,
		}
		res := Score(candSig, oppSig, deps.Weights, now())
		// Override cosine from pgvector distance (shared helper).
		res.Cosine = CosineFromPGDistance(h.Distance)
		res.Total = deps.Weights.Cosine*res.Cosine +
			deps.Weights.Skills*res.SkillsOverlap +
			deps.Weights.Geo*res.GeoMatch +
			deps.Weights.Salary*res.SalaryFit -
			deps.Weights.Stale*res.StalePenalty
		if res.Total < 0 {
			res.Total = 0
		}
		if res.Total < h.MinScore {
			continue
		}
		scoredHits = append(scoredHits, scored{hit: h, score: res})
	}

	// 3. Reranker (best-effort).
	rerankIn := make([]RerankItem, len(scoredHits))
	for i, s := range scoredHits {
		rerankIn[i] = RerankItem{ID: s.hit.CandidateID, Text: s.hit.Text, Score: s.score.Total}
	}
	rerankOut, used, _ := deps.Reranker.Rerank(ctx, in.QueryText, rerankIn)
	rerankByID := map[string]float64{}
	if used {
		for _, r := range rerankOut {
			if r.RerankScore != nil {
				rerankByID[r.ID] = *r.RerankScore
			}
		}
		runEvt.RerankerStatus = "used"
	} else {
		runEvt.RerankerStatus = "skipped"
	}

	// 4. Cap enforcement: daily (events table) + weekly remaining (match rows).
	matches := make([]Match, 0, len(scoredHits))
	overflowCount := 0
	overflowEventKinds := map[string]EventKind{}
	weekUsedCache := map[string]int{}
	for _, s := range scoredHits {
		status := StatusNew
		eventKind := EventKindGenerated
		if !deps.ReplayOnly && deps.DailyCap != nil && s.hit.DailyCap > 0 {
			todayCount, err := deps.DailyCap.TodayCount(ctx, s.hit.CandidateID)
			if err == nil && todayCount >= s.hit.DailyCap {
				status = StatusOverflow
				eventKind = EventKindOverflow
				runEvt.Status = "ok" // not an error; just overflow
				overflowCount++
			}
		}
		// Weekly remaining (parity with gap-fill) — honest free/starter caps under live fan-out.
		if status == StatusNew && !deps.ReplayOnly && deps.EnforceWeeklyCap && deps.WeekCount != nil && s.hit.WeeklyCap > 0 {
			used, ok := weekUsedCache[s.hit.CandidateID]
			if !ok {
				if n, wErr := deps.WeekCount.CountNonOverflowThisWeek(ctx, s.hit.CandidateID); wErr == nil {
					used = n
				}
				weekUsedCache[s.hit.CandidateID] = used
			}
			if used >= s.hit.WeeklyCap {
				status = StatusOverflow
				eventKind = EventKindOverflow
				overflowCount++
			} else {
				weekUsedCache[s.hit.CandidateID] = used + 1
			}
		}
		overflowEventKinds[s.hit.CandidateID] = eventKind

		var rerankPtr *float64
		if v, ok := rerankByID[s.hit.CandidateID]; ok {
			rerankPtr = &v
		}
		matches = append(matches, Match{
			MatchID:       idgen(),
			CandidateID:   s.hit.CandidateID,
			OpportunityID: in.OpportunityID,
			Status:        status,
			Score:         s.score.Total,
			RerankScore:   rerankPtr,
			// True only when the reranker both ran (`used`) AND produced
			// a score for this specific candidate (`rerankPtr != nil`).
			RerankerUsed: used && rerankPtr != nil,
			LastEventID:  runID,
			Metadata:     fanOutMetadata(in, seekerFits, seekerProfiles, s.hit.CandidateID),
		})
	}

	// 5. Bulk write.
	if deps.ReplayOnly {
		refresher, ok := deps.Store.(MatchRefresher)
		if !ok {
			return FanOutResult{RunID: runID}, fmt.Errorf("matching: fanout replay: store cannot refresh matches")
		}
		if err := refresher.RefreshMatches(ctx, matches); err != nil {
			runEvt.Status = "error"
			return FanOutResult{RunID: runID}, fmt.Errorf("matching: fanout refresh: %w", err)
		}
		runEvt.Status = "ok"
		runEvt.MatchesWritten = len(matches)
		runEvt.LatencyMS = int(time.Since(startedAt).Milliseconds())
		finished := now()
		runEvt.FinishedAt = &finished
		return FanOutResult{RunID: runID, CandidatesScanned: len(hits), MatchesWritten: len(matches),
			RerankerStatus: runEvt.RerankerStatus, LatencyMS: runEvt.LatencyMS}, nil
	}
	if err := upsertFitMatches(ctx, deps.Store, matches); err != nil {
		runEvt.Status = "error"
		runEvt.LatencyMS = int(time.Since(startedAt).Milliseconds())
		return FanOutResult{RunID: runID}, fmt.Errorf("matching: fanout upsert: %w", err)
	}
	runEvt.MatchesWritten = len(matches)
	newMatches := make([]Match, 0, len(matches))
	for _, m := range matches {
		if m.Status == StatusNew {
			newMatches = append(newMatches, m)
		}
	}

	// 6. Per-match events (audit trail — not user notifications).
	for _, m := range matches {
		rerankPtr := m.RerankScore
		kind := overflowEventKinds[m.CandidateID]
		if kind == "" {
			kind = EventKindGenerated
		}
		evt := MatchEvent{
			EventID:       idgen(),
			CandidateID:   m.CandidateID,
			OpportunityID: in.OpportunityID,
			CanonicalID:   in.CanonicalID,
			Kind:          kind,
			Path:          PathFanout,
			Score:         m.Score,
			RerankScore:   rerankPtr,
			RerankerUsed:  m.RerankerUsed,
			OccurredAt:    now(),
			Data: map[string]any{
				"run_id":   runID,
				"match_id": m.MatchID,
			},
		}
		if err := deps.EventLog.WriteMatchEvent(ctx, evt); err != nil {
			util.Log(ctx).WithError(err).
				WithField("event_id", evt.EventID).
				Warn("match event write failed (non-fatal)")
			// continue — the row in candidate_matches is the source of
			// truth; the event is the audit trail.
		}
	}

	runEvt.Status = "ok"
	runEvt.LatencyMS = int(time.Since(startedAt).Milliseconds())
	finished := now()
	runEvt.FinishedAt = &finished
	return FanOutResult{
		RunID:             runID,
		CandidatesScanned: len(hits),
		MatchesWritten:    len(matches),
		Overflowed:        overflowCount,
		RerankerStatus:    runEvt.RerankerStatus,
		LatencyMS:         runEvt.LatencyMS,
		NewMatches:        newMatches,
	}, nil
}

func newHexID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// seekerFitsForFanOut applies the seeker fit rules to the candidates a new
// listing reached, for those with a known seeker profile. Work is bounded per
// listing: profiles are loaded only for candidates whose semantic similarity
// can still clear the show floor, the location/language/seniority rules run
// before any embedding, and only the survivors' distinct titles are embedded,
// with the listing title once. Lookup failures soft-fail to the semantic score.
func seekerFitsForFanOut(ctx context.Context, in FanOutInput, hits []CandidateHit, deps FanOutDeps) (map[string]FitResult, map[string]*SeekerProfile) {
	if in.Job == nil || deps.Seekers == nil || len(hits) == 0 {
		return nil, nil
	}
	cal := DefaultFitCalibration()
	if deps.Fit != nil {
		cal = *deps.Fit
	}
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		if 1-h.Distance >= cal.SemanticLo {
			ids = append(ids, h.CandidateID)
		}
	}
	out := make(map[string]FitResult, len(hits))
	if len(ids) == 0 {
		for _, h := range hits {
			out[h.CandidateID] = FitResult{Blocked: true, Reason: "semantic"}
		}
		return out, nil
	}
	seekers, err := deps.Seekers.SeekerProfiles(ctx, ids)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("matching: fanout seeker profiles unavailable; semantic score only")
		return nil, nil
	}
	pass := make([]CandidateHit, 0, len(ids))
	for _, h := range hits {
		p := seekers[h.CandidateID]
		if !p.Known() {
			continue
		}
		r := Fit(p, FitInput{Job: *in.Job, Semantic: 1 - h.Distance}, cal)
		if r.Blocked {
			out[h.CandidateID] = r
			continue
		}
		pass = append(pass, h)
	}
	for _, h := range hits {
		// Too far from the listing to be a match whatever the title says
		// (unrelated text scores ~0.2-0.35 on stawi-embed); profiles of these
		// candidates are not loaded.
		if 1-h.Distance < cal.SemanticLo {
			out[h.CandidateID] = FitResult{Blocked: true, Reason: "semantic"}
		}
	}
	titleSims := fanOutTitleSims(ctx, in.Job.Title, pass, seekers, deps.Titles)
	for _, h := range pass {
		fi := FitInput{Job: *in.Job, Semantic: 1 - h.Distance}
		if tm, ok := titleSims[h.CandidateID]; ok {
			fi.Title, fi.HasTitle, fi.SeekerTitle = tm.sim, true, tm.title
		}
		out[h.CandidateID] = Fit(seekers[h.CandidateID], fi, cal)
	}
	return out, seekers
}

// fanOutTitleSims scores the listing title against each candidate's titles
// (best per candidate). Distinct titles are embedded once, within the
// embedder's request limit.
type candidateTitle struct {
	sim   float64
	title string
}

func fanOutTitleSims(ctx context.Context, jobTitle string, hits []CandidateHit, seekers map[string]*SeekerProfile, titles TitleSimilarity) map[string]candidateTitle {
	if titles == nil || strings.TrimSpace(jobTitle) == "" || len(hits) == 0 {
		return nil
	}
	index := map[string]int{}
	var distinct []string
	for _, h := range hits {
		for _, t := range seekers[h.CandidateID].Titles {
			k := strings.ToLower(strings.TrimSpace(t))
			if _, ok := index[k]; !ok {
				index[k] = len(distinct)
				distinct = append(distinct, t)
			}
		}
	}
	sims := make([]float64, len(distinct))
	for start := 0; start < len(distinct); start += maxTitleBatch - 1 {
		end := min(start+maxTitleBatch-1, len(distinct))
		got, err := titles.TitleSimilarity(ctx, []string{jobTitle}, distinct[start:end])
		if err != nil || len(got) != end-start {
			util.Log(ctx).WithError(err).Warn("matching: fanout title similarity unavailable")
			return nil
		}
		copy(sims[start:end], got)
	}
	out := map[string]candidateTitle{}
	for _, h := range hits {
		for _, t := range seekers[h.CandidateID].Titles {
			sim := sims[index[strings.ToLower(strings.TrimSpace(t))]]
			if math.IsNaN(sim) {
				continue
			}
			if v, ok := out[h.CandidateID]; !ok || sim > v.sim {
				out[h.CandidateID] = candidateTitle{sim: sim, title: t}
			}
		}
	}
	return out
}

func fanOutShowFloor(deps FanOutDeps) float64 {
	if deps.Fit != nil {
		return deps.Fit.ShowFloor
	}
	return DefaultFitCalibration().ShowFloor
}

func fanOutMetadata(in FanOutInput, fits map[string]FitResult, profiles map[string]*SeekerProfile, candidateID string) map[string]any {
	m := map[string]any{"path": "fanout", "canonical_id": in.CanonicalID, "kind": in.Kind}
	if f, ok := fits[candidateID]; ok && !f.Blocked {
		var job *JobFacts
		if in.Job != nil {
			job = in.Job
		}
		m["fit"] = matchMetadataFor(&f, profiles[candidateID], job)["fit"]
	}
	return m
}
