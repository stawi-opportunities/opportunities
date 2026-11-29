package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// MeCVGetHandler serves GET /me/cv — file-id reference from the profile plus
// qualifications text from the placement summary (no separate CV document store).
func MeCVGetHandler(deps UploadDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed,
				"method_not_allowed", "use GET")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		cvs := deps.CV
		if cvs == nil {
			cvs = &cvupload.Service{}
		}

		fileID, contentURI, contentHash := "", "", ""
		if cvs.Profiles != nil {
			ref, err := cvs.Profiles.GetCVFileRef(ctx, candidateID)
			if err != nil {
				util.Log(ctx).WithError(err).Warn("me/cv GET: profile read failed")
			} else {
				fileID = ref.FileID
				contentURI = ref.ContentURI
				contentHash = ref.ContentHash
			}
		}

		extracted := ""
		version := 0
		ready := false
		if cvs.Placement != nil && cvs.Placement.Store != nil {
			if doc, err := cvs.Placement.Store.Get(ctx, candidateID); err == nil && doc != nil {
				version = doc.Version
				ready = doc.Ready
				// Qualifications section is the CV corpus used for capabilities.
				extracted = strings.TrimSpace(strings.TrimPrefix(doc.QualificationsText, "## Qualifications"))
				extracted = strings.TrimSpace(extracted)
				if extracted == "(CV not yet provided)" {
					extracted = ""
				}
			}
		}

		present := fileID != "" || contentURI != "" || extracted != ""
		resp := map[string]any{
			"ok":              true,
			"present":         present,
			"cv_version":      version,
			"file_id":         fileID,
			"content_uri":     contentURI,
			"content_hash":    contentHash,
			"cv_length":       len([]rune(extracted)),
			"extracted_text":  extracted,
			"placement_ready": ready,
		}
		addStructureStatus(ctx, cvs, candidateID, resp)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// addStructureStatus reports the latest queued upload's AI sectioning:
// structure_status (processing | done | failed, absent before any async
// upload), structure_job_id, filled_fields, structure_error, and on done
// the merged profile_fields and fully_processed=true.
func addStructureStatus(ctx context.Context, cvs *cvupload.Service, candidateID string, resp map[string]any) {
	st, err := cvs.CVStatus(ctx, candidateID)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("me/cv GET: structure job read failed")
		return
	}
	if st.Status == "" {
		return
	}
	resp["structure_status"] = st.Status
	resp["structure_job_id"] = st.JobID
	resp["filled_fields"] = nonNilStrings(st.FilledFields)
	resp["fully_processed"] = st.Status == candidatestore.CVStructureDone
	if st.ErrorCode != "" {
		resp["structure_error"] = st.ErrorCode
	}
	if st.Status == candidatestore.CVStructureDone {
		resp["structure_source"] = "ai"
		if st.ProfileFields != nil {
			resp["profile_fields"] = st.ProfileFields
		}
	}
}

// MeCVHandler serves PUT /me/cv — the logged-in candidate's CV upload.
//
// Synchronous path (required for chat to continue immediately):
//  1. Extract plain text
//  2. Store binary in the files service (archive fallback)
//  3. Save file-id on candidate_profiles
//  4. Rebuild placement summary (qualifications + preferences)
//  5. Persist CV text into chat draft for readiness
//
// Async: AI sectioning runs on cv-extract; poll GET /me/cv for
// structure_status.
func MeCVHandler(deps UploadDeps) http.HandlerFunc {
	maxBytes := deps.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxUploadBytes
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)

		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed,
				"method_not_allowed", "use PUT")
			return
		}

		candidateID := httpmw.CandidateFromContext(ctx)

		if err := r.ParseMultipartForm(maxBytes); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"parse_multipart_failed", "could not parse multipart body")
			return
		}

		file, hdr, err := r.FormFile("file")
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"cv_file_required", "cv file part 'file' is required")
			return
		}
		defer func() { _ = file.Close() }()

		body, err := readBounded(file, maxBytes)
		if err != nil {
			if err == errTooLarge {
				httpmw.ProblemJSON(w, http.StatusRequestEntityTooLarge,
					"file_too_large", "cv file exceeds the size limit")
				return
			}
			httpmw.ProblemJSON(w, http.StatusBadRequest,
				"body_read_failed", "could not read cv file")
			return
		}

		result, err := deps.CV.Upload(ctx, cvupload.Input{
			CandidateID: candidateID,
			Filename:    hdr.Filename,
			ContentType: hdr.Header.Get("Content-Type"),
			Body:        body,
		})
		if err != nil {
			log.WithError(err).WithField("candidate_id", candidateID).
				Warn("me/cv: process failed")
			writeMeCVProcessError(w, err)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		resp := uploadResponseMap(candidateID, result)
		resp["filename"] = hdr.Filename
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func writeMeCVProcessError(w http.ResponseWriter, err error) {
	// problem+json, like the rest of /me/*: title carries the code. A rate
	// limit also carries retry_after_seconds in the body (the browser
	// runtime surfaces the body, not the Retry-After header).
	var ue *cvupload.Error
	isRate := errors.As(err, &ue) && ue.Code == cvupload.CodeRateLimited
	writeUploadError(w, err, func(status int, code, msg string) {
		if isRate {
			httpmw.ProblemJSONExtra(w, status, code, msg, map[string]any{"retry_after_seconds": int(ue.RetryAfter.Seconds())})
			return
		}
		httpmw.ProblemJSON(w, status, code, msg)
	})
}
