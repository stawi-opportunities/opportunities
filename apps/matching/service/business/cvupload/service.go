// Package cvupload is the business layer of CV uploads: the fast request
// path (text extraction, storage, placement, queueing) and the queued AI
// sectioning that merges a CV into the candidate's profile.
package cvupload

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
)

// TextExtractor converts PDF / DOCX / DOC bytes to plain text. ctx bounds
// the wait for a parser slot and the parse itself.
type TextExtractor interface {
	FromPDF(ctx context.Context, data []byte) (string, error)
	FromDOCX(ctx context.Context, data []byte) (string, error)
	// FromDOC reads Word 97-2003 files.
	FromDOC(ctx context.Context, data []byte) (string, error)
}

// StructureExtractor turns plain CV text into structured profile fields.
type StructureExtractor interface {
	ExtractCV(ctx context.Context, text string) (*extraction.CVFields, error)
}

// DraftMerge is what a CV contributes to the candidate's chat draft.
type DraftMerge struct {
	// Text replaces the draft's CV text when SetText is true.
	Text    string
	SetText bool
	// TargetJobTitle and ExperienceLevel fill the draft's fields only when
	// they are empty there.
	TargetJobTitle  string
	ExperienceLevel string
}

// DraftStore is the candidate's chat draft (the onboarding envelope).
type DraftStore interface {
	// PlacementFields returns the draft's placement fields with the CV
	// text set as ExtraInfo.
	PlacementFields(ctx context.Context, candidateID, text string) (placement.Fields, error)
	// MergeCV applies m to the draft atomically against concurrent chat
	// turns. It writes nothing when m changes nothing.
	MergeCV(ctx context.Context, candidateID string, m DraftMerge) error
}

// Enqueuer publishes a cv-extract envelope.
type Enqueuer func(ctx context.Context, envelope []byte) error

// Service holds the collaborators of the CV upload flow.
type Service struct {
	Archive archive.Archive // fallback when Files is nil
	Text    TextExtractor
	// Files stores the CV binary (platform files service preferred).
	Files placement.FileStore
	// Profiles writes the file-id reference on candidate_profiles.
	Profiles placement.ProfileStore
	// Placement rebuilds the match summary.
	Placement *placement.Service
	// Drafts is the chat draft; nil skips draft updates.
	Drafts DraftStore
	// Structure runs AI section extraction; nil makes uploads fail closed.
	Structure StructureExtractor
	// DB reads and writes candidate_profiles hub fields and contact ids.
	DB *sql.DB
	// Jobs stores the sectioning jobs.
	Jobs candidatestore.CVJobRepository
	// Enqueue publishes cv-extract envelopes.
	Enqueue Enqueuer
	// Contacts creates standalone ProfileService contacts for CV details.
	Contacts profilecontacts.Directory

	// RateLimit caps uploads per candidate within RateWindow
	// (CV_UPLOAD_RATE_LIMIT). 0 disables the limit.
	RateLimit int
	// RateWindow is the rate-limit window. 0 → 10 minutes.
	RateWindow time.Duration
	// AttemptLimit caps upload attempts per candidate within RateWindow,
	// counted before the document is parsed, so unreadable or hostile
	// files (which never get a job) are bounded too
	// (CV_UPLOAD_ATTEMPT_LIMIT). 0 disables it.
	AttemptLimit int
	// Workers runs the sectioning heartbeat (Frame's worker pool); nil
	// skips the heartbeat.
	Workers workerpool.Manager
	// HeartbeatSubmitWait bounds waiting for a full pool to take the
	// heartbeat; 0 uses a quarter of HeartbeatStaleAfter.
	HeartbeatSubmitWait time.Duration
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
}

// DefaultRateWindow is the upload rate-limit window when none is set.
const DefaultRateWindow = 10 * time.Minute

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Error codes of *Error.
const (
	CodeStructureUnavailable = "structure_unavailable"
	CodeDocumentTooLarge     = "document_too_large"
	CodeTextExtraction       = "text_extraction_failed"
	CodeEmptyCV              = "empty_cv"
	// CodeUnsupportedDocument: a password-protected or pre-Word 97 file.
	CodeUnsupportedDocument = "unsupported_document"
	CodeRateLimited         = "rate_limited"
	CodeEnqueueFailed       = candidatestore.CVJobEnqueueFailed
	CodeStoreUnavailable    = "profile_read_failed"
	// CodeParserBusy: every document parser slot stayed busy.
	CodeParserBusy = "parser_busy"
)

// Error is an upload failure with a client-facing code and message.
type Error struct {
	Code    string
	Message string
	Err     error
	// RetryAfter is set for CodeRateLimited.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// Input is one uploaded CV file.
type Input struct {
	CandidateID string
	Filename    string
	ContentType string
	Body        []byte
}

// Result is the outcome of the request path of an upload.
type Result struct {
	Version          int
	ProfileID        string
	FileID           string
	ContentURI       string
	ContentHash      string
	Storage          string
	SizeBytes        int64
	ExtractedText    string
	TextLength       int
	PlacementSummary string
	PlacementReady   bool
	Missing          []string
	// StructureStatus is "processing": sectioning is queued.
	StructureStatus string
	// StructureJobID names the sectioning job (GET /me/cv reports it).
	StructureJobID string
}

// Upload is the request path of a CV upload. It does only the fast, local
// work and leaves AI sectioning to the cv-extract consumer (StructureCV),
// so no request is held open on the GPU:
//  1. Plain-text extract (a document that fails here costs no upload)
//  2. Reserve the sectioning job under the per-candidate rate limit
//  3. Store the binary with the platform profile_id as files accessor_id
//  4. Placement rebuild + draft update with the CV text (chat continues)
//  5. Enqueue cv-extract
func (s *Service) Upload(ctx context.Context, in Input) (*Result, error) {
	if s.Structure == nil || s.Jobs == nil || s.Enqueue == nil {
		return nil, &Error{Code: CodeStructureUnavailable, Message: "AI CV sectioning is not configured; cannot process upload"}
	}

	// Every attempt counts against a looser limit before any parsing: a
	// stream of hostile files cannot monopolise the parser.
	if err := s.Jobs.RecordAttempt(ctx, in.CandidateID, s.AttemptLimit, s.now().Add(-s.window())); err != nil {
		if errors.Is(err, candidatestore.ErrCVUploadRateLimited) {
			return nil, &Error{
				Code:       CodeRateLimited,
				Message:    fmt.Sprintf("at most %d CV upload attempts per %s", s.AttemptLimit, s.window()),
				RetryAfter: s.window(),
			}
		}
		return nil, &Error{Code: CodeStoreUnavailable, Message: "could not record the upload", Err: err}
	}

	text, err := extractText(ctx, s.Text, in.Filename, in.Body)
	if errors.Is(err, extraction.ErrPDFParserBusy) {
		return nil, &Error{Code: CodeParserBusy, Message: "every CV parser is busy; try again shortly", Err: err}
	}
	if errors.Is(err, extraction.ErrCVDocumentTooLarge) {
		return nil, &Error{Code: CodeDocumentTooLarge, Message: "cv document exceeds size limits", Err: err}
	}
	if errors.Is(err, extraction.ErrCVDocumentUnsupported) {
		return nil, &Error{Code: CodeUnsupportedDocument, Message: "this Word file is password-protected or too old to read; save it as PDF or .docx", Err: err}
	}
	if err != nil {
		return nil, &Error{Code: CodeTextExtraction, Message: "could not read text from the cv file", Err: err}
	}
	if strings.TrimSpace(text) == "" {
		return nil, &Error{Code: CodeEmptyCV, Message: "extracted cv text is empty"}
	}

	jobID, err := s.reserve(ctx, in.CandidateID)
	if err != nil {
		return nil, err
	}
	res, err := s.uploadReserved(ctx, in, text, jobID)
	if err != nil {
		// Only enqueue failures reach here; they do not count against
		// the limit.
		if _, fErr := s.Jobs.Finish(ctx, jobID, candidatestore.CVStructureFailed, nil, CodeEnqueueFailed); fErr != nil {
			util.Log(ctx).WithError(fErr).WithField("job_id", jobID).Warn("upload: could not mark the unqueued job")
		}
		return nil, err
	}
	return res, nil
}

func (s *Service) window() time.Duration {
	if s.RateWindow > 0 {
		return s.RateWindow
	}
	return DefaultRateWindow
}

func (s *Service) reserve(ctx context.Context, candidateID string) (string, error) {
	window := s.window()
	id, err := s.Jobs.Reserve(ctx, candidateID, s.RateLimit, s.now().Add(-window))
	if errors.Is(err, candidatestore.ErrCVUploadRateLimited) {
		return "", &Error{
			Code:       CodeRateLimited,
			Message:    fmt.Sprintf("at most %d CV uploads per %s", s.RateLimit, window),
			RetryAfter: window,
		}
	}
	if err != nil {
		return "", &Error{Code: CodeStoreUnavailable, Message: "could not reserve the upload", Err: err}
	}
	return id, nil
}

func (s *Service) uploadReserved(ctx context.Context, in Input, text, jobID string) (*Result, error) {
	log := util.Log(ctx).WithField("candidate_id", in.CandidateID).WithField("job_id", jobID)

	profileID := notify.ProfileID(ctx, s.DB, in.CandidateID)
	if profileID == "" {
		profileID = in.CandidateID
	}

	ref, storeErr := s.storeCVBytes(ctx, profileID, in)
	if storeErr != nil {
		log.WithError(storeErr).Warn("upload: binary store failed; keeping the extracted text")
		sum := sha256.Sum256(in.Body)
		hash := hex.EncodeToString(sum[:])
		ref = placement.FileRef{ContentHash: hash, ContentURI: "local://" + hash, SizeBytes: int64(len(in.Body)), Storage: "local"}
	}
	if s.Profiles != nil && (ref.FileID != "" || ref.ContentURI != "") {
		if err := s.Profiles.SetCVFileRef(ctx, in.CandidateID, placement.ProfileCV{
			FileID: ref.FileID, ContentURI: ref.ContentURI, ContentHash: ref.ContentHash, CVURL: ref.ContentURI,
		}); err != nil {
			log.WithError(err).Warn("upload: profile file ref not updated")
		}
	}

	var hub *candidatestore.ProfileFields
	if s.DB != nil {
		existing, _, gErr := candidatestore.GetProfileFields(ctx, s.DB, in.CandidateID)
		if gErr == nil {
			hub = existing
		} else if !errors.Is(gErr, candidatestore.ErrProfileNotFound) {
			log.WithError(gErr).Warn("upload: existing profile fields unreadable")
		}
	}
	placed := s.rebuildPlacement(ctx, in.CandidateID, text, hub)
	s.mergeDraft(ctx, in.CandidateID, DraftMerge{Text: text, SetText: true}, hub)

	if err := s.Jobs.SetVersion(ctx, jobID, placed.Version); err != nil {
		log.WithError(err).Warn("upload: cv version not recorded on the job")
	}
	env, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVUploaded, eventsv1.CVUploadedV1{
		CandidateID:    in.CandidateID,
		CVVersion:      placed.Version,
		RawArchiveRef:  ref.ContentURI,
		Filename:       in.Filename,
		ContentType:    in.ContentType,
		SizeBytes:      ref.SizeBytes,
		FileID:         ref.FileID,
		ContentURI:     ref.ContentURI,
		ContentHash:    ref.ContentHash,
		Storage:        ref.Storage,
		ExtractedText:  text,
		StructureJobID: jobID,
	}))
	if err != nil {
		return nil, &Error{Code: CodeEnqueueFailed, Message: "could not queue CV sectioning", Err: err}
	}
	if err := s.Enqueue(ctx, env); err != nil {
		return nil, &Error{Code: CodeEnqueueFailed, Message: "could not queue CV sectioning", Err: err}
	}
	// Queued: from now on the job supersedes older uploads. (The consumer
	// may already have claimed it; MarkQueued then changes nothing.) If
	// marking keeps failing the consumer's claim moves it on, and
	// LatestReported treats an old reserved job as queued.
	if err := retry(ctx, 3, 50*time.Millisecond, func() error { return s.Jobs.MarkQueued(ctx, jobID) }); err != nil {
		log.WithError(err).Warn("upload: job not marked queued")
	}
	log.Info("upload: CV stored; AI sectioning queued")

	return &Result{
		Version:          placed.Version,
		ProfileID:        profileID,
		FileID:           ref.FileID,
		ContentURI:       ref.ContentURI,
		ContentHash:      ref.ContentHash,
		Storage:          ref.Storage,
		SizeBytes:        ref.SizeBytes,
		ExtractedText:    text,
		TextLength:       len([]rune(text)),
		PlacementSummary: placed.Summary,
		PlacementReady:   placed.Ready,
		Missing:          placed.Missing,
		StructureStatus:  candidatestore.CVStructureProcessing,
		StructureJobID:   jobID,
	}, nil
}

// Status is a candidate's CV sectioning state for GET /me/cv.
type Status struct {
	// Status is processing | done | failed ("" when there is no job).
	Status       string
	JobID        string
	ErrorCode    string
	FilledFields []string
	// ProfileFields is the merged hub (done only).
	ProfileFields *candidatestore.ProfileFields
}

// CVStatus reports the sectioning of the candidate's latest upload that
// reached the queue. Queued and running jobs both read as processing.
func (s *Service) CVStatus(ctx context.Context, candidateID string) (*Status, error) {
	if s.Jobs == nil {
		return &Status{}, nil
	}
	job, err := s.Jobs.LatestReported(ctx, candidateID)
	if errors.Is(err, candidatestore.ErrCVStructureJobNotFound) {
		return &Status{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := &Status{Status: job.Status, JobID: job.ID, ErrorCode: job.ErrorCode, FilledFields: job.FilledFields}
	if job.Status == candidatestore.CVStructureRunning || job.Status == candidatestore.CVStructureReserved {
		out.Status = candidatestore.CVStructureProcessing
	}
	if job.Status == candidatestore.CVStructureDone && s.DB != nil {
		if pf, _, pErr := candidatestore.GetProfileFields(ctx, s.DB, candidateID); pErr == nil {
			out.ProfileFields = pf
		}
	}
	return out, nil
}

type placementOutcome struct {
	Version int
	Summary string
	Ready   bool
	Missing []string
}

// rebuildPlacement rebuilds the placement summary from the chat draft
// plus the CV text; hub (may be nil) fills an empty target title and
// level. Best-effort: failures are logged, matching catches up on the
// next rebuild.
func (s *Service) rebuildPlacement(ctx context.Context, candidateID, text string, hub *candidatestore.ProfileFields) placementOutcome {
	log := util.Log(ctx).WithField("candidate_id", candidateID)
	pf := placement.Fields{ExtraInfo: text}
	if s.Drafts != nil {
		if fields, err := s.Drafts.PlacementFields(ctx, candidateID, text); err == nil {
			pf = fields
		}
	}
	if hub != nil {
		if pf.TargetJobTitle == "" {
			pf.TargetJobTitle = hub.TargetJobTitle
		}
		if pf.ExperienceLevel == "" {
			pf.ExperienceLevel = hub.ExperienceLevel
		}
		// The seeker's own titles and skills drive the match vector (#268).
		pf.MatchQuery = candidatestore.SeekerProfileFromFields(hub).QueryText()
	}
	out := placementOutcome{Version: 1}
	if s.Placement != nil {
		res, err := s.Placement.Rebuild(ctx, placement.RebuildInput{CandidateID: candidateID, Fields: pf})
		if err != nil {
			log.WithError(err).Warn("upload: placement rebuild failed")
		} else if res != nil {
			out = placementOutcome{Version: res.Version, Summary: res.Document.SummaryText, Ready: res.Document.Ready, Missing: res.Document.Missing}
		}
	}
	if out.Missing == nil {
		out.Missing = placement.MissingRequired(pf)
	}
	return out
}

// mergeDraft applies m (plus hub's title and level) to the chat draft.
func (s *Service) mergeDraft(ctx context.Context, candidateID string, m DraftMerge, hub *candidatestore.ProfileFields) {
	if s.Drafts == nil {
		return
	}
	if hub != nil {
		m.TargetJobTitle, m.ExperienceLevel = hub.TargetJobTitle, hub.ExperienceLevel
	}
	if err := s.Drafts.MergeCV(ctx, candidateID, m); err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Warn("upload: draft not updated")
	}
}

// syncCVContacts stores CV-discovered details as standalone ProfileService
// contacts (CreateContact) and saves contact_ids on the candidate row.
// Best-effort; never fails the upload. Not for checkout/notify.
func (s *Service) syncCVContacts(ctx context.Context, candidateID string, extracted *extraction.CVFields, heuristic cv.ParsedContact) []profilecontacts.Ref {
	if s.Contacts == nil {
		return nil
	}
	var groups [][]string
	if extracted != nil {
		groups = append(groups, extracted.Emails, []string{extracted.Email}, extracted.Phones, []string{extracted.Phone})
	}
	groups = append(groups, heuristic.Emails, []string{heuristic.Email}, heuristic.Phones, []string{heuristic.Phone})
	details := profilecontacts.CollectDetails(groups...)

	var known []string
	if s.DB != nil {
		known, _ = candidatestore.GetCVContactIDs(ctx, s.DB, candidateID)
	}
	if len(details) == 0 && len(known) == 0 {
		return nil
	}
	refs, err := s.Contacts.EnsureDetails(ctx, details, known)
	log := util.Log(ctx).WithField("candidate_id", candidateID)
	if err != nil {
		log.WithError(err).WithField("contacts", len(refs)).Warn("upload: CV contact store incomplete (CV still processed)")
	}
	ids := profilecontacts.IDs(refs)
	if s.DB != nil && len(ids) > 0 {
		if pErr := candidatestore.PutCVContactIDs(ctx, s.DB, candidateID, ids); pErr != nil {
			log.WithError(pErr).Warn("upload: could not persist cv_contact_ids")
		}
	}
	return refs
}

// storeCVBytes tries platform files (accessor = profileID), then R2 archive.
func (s *Service) storeCVBytes(ctx context.Context, profileID string, in Input) (placement.FileRef, error) {
	files := s.Files
	if files == nil && s.Archive != nil {
		files = &placement.ArchiveFileStore{Archive: s.Archive}
	}
	if files == nil {
		return placement.FileRef{}, errors.New("no file store configured")
	}
	ref, err := files.Put(ctx, profileID, in.Filename, in.ContentType, in.Body)
	if err == nil {
		return ref, nil
	}
	if s.Archive != nil {
		util.Log(ctx).WithError(err).Warn("upload: primary store failed; falling back to archive")
		aref, aerr := (&placement.ArchiveFileStore{Archive: s.Archive}).Put(ctx, profileID, in.Filename, in.ContentType, in.Body)
		if aerr == nil {
			return aref, nil
		}
		return placement.FileRef{}, fmt.Errorf("files: %w; archive: %v", err, aerr)
	}
	return placement.FileRef{}, err
}

func extractText(ctx context.Context, ex TextExtractor, filename string, body []byte) (string, error) {
	lower := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(lower, ".pdf"):
		return ex.FromPDF(ctx, body)
	case strings.HasSuffix(lower, ".docx"):
		return ex.FromDOCX(ctx, body)
	case strings.HasSuffix(lower, ".doc"):
		return ex.FromDOC(ctx, body)
	case strings.HasSuffix(lower, ".txt"), strings.HasSuffix(lower, ".text"), strings.HasSuffix(lower, ".md"):
		return string(body), nil
	case strings.HasSuffix(lower, ".rtf"):
		return stripRTF(string(body)), nil
	default:
		return "", errors.New("unsupported file type (pdf, docx, doc, txt, rtf accepted)")
	}
}

func stripRTF(s string) string {
	var b strings.Builder
	inCtrl := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			inCtrl = true
		case inCtrl && (c == ' ' || c == '\n' || c == '\r' || c == '{' || c == '}'):
			inCtrl = false
			if c == ' ' || c == '\n' || c == '\r' {
				b.WriteByte(' ')
			}
		case c == '{' || c == '}':
		case !inCtrl:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}

// retry runs fn up to attempts times, doubling the wait from first between
// tries; it stops early when ctx ends.
func retry(ctx context.Context, attempts int, first time.Duration, fn func() error) error {
	wait := first
	var err error
	for i := 0; i < attempts; i++ {
		if err = fn(); err == nil {
			return nil
		}
		if i == attempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(wait):
		}
		wait *= 2
	}
	return err
}
