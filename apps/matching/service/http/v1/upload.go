// Package v1 contains the Phase 5 HTTP handlers for apps/matching.
// Each handler is a factory returning an http.HandlerFunc bound to its
// dependencies; no global state.
package v1

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
)

// UploadDeps bundles the collaborators for the CV upload handlers.
type UploadDeps struct {
	// CV is the upload business layer.
	CV *cvupload.Service
	// MaxBytes caps the size of the uploaded file. 0 → 10 MiB default.
	MaxBytes int64
}

const defaultMaxUploadBytes = 10 << 20 // 10 MiB

func nonNilStrings(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// UploadHandler returns an http.HandlerFunc implementing:
//
//	POST /candidates/cv/upload
//
// Flow: extract text → store file → profile file ref → placement summary
// (sync) → queue AI sectioning on cv-extract (cvupload.Service.Upload).
func UploadHandler(deps UploadDeps) http.HandlerFunc {
	maxBytes := deps.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxUploadBytes
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if err := r.ParseMultipartForm(maxBytes); err != nil {
			writeJSONError(w, http.StatusBadRequest, "parse_multipart_failed", "could not parse multipart body")
			return
		}

		candidateID := strings.TrimSpace(r.FormValue("candidate_id"))
		if authID, ok := candidateIDFromAuth(ctx); ok {
			if candidateID != "" && candidateID != authID {
				writeJSONError(w, http.StatusForbidden, "forbidden", "candidate_id does not match authenticated subject")
				return
			}
			candidateID = authID
		}
		if candidateID == "" {
			writeJSONError(w, http.StatusBadRequest, "candidate_id_required", "candidate_id is required")
			return
		}

		file, hdr, err := r.FormFile("cv")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "cv_file_required", "cv file is required")
			return
		}
		defer func() { _ = file.Close() }()

		body, err := readBounded(file, maxBytes)
		if errors.Is(err, errTooLarge) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "file_too_large", "cv file exceeds the size limit")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "body_read_failed", "could not read cv file")
			return
		}

		result, err := deps.CV.Upload(ctx, cvupload.Input{
			CandidateID: candidateID,
			Filename:    hdr.Filename,
			ContentType: hdr.Header.Get("Content-Type"),
			Body:        body,
		})
		if err != nil {
			util.Log(ctx).WithError(err).Warn("upload: process failed")
			writeUploadError(w, err, func(status int, code, msg string) { writeJSONError(w, status, code, msg) })
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(uploadResponseMap(candidateID, result))
	}
}

// uploadResponseMap is the 202 body. It carries no profile_fields: the
// hub is merged later, and GET /me/cv returns it once structure_status is
// "done" (hydrating from pre-merge fields would show stale data).
func uploadResponseMap(candidateID string, result *cvupload.Result) map[string]any {
	return map[string]any{
		"accepted":     true,
		"ok":           true,
		"candidate_id": candidateID,
		"profile_id":   result.ProfileID,
		"cv_version":   result.Version,
		"file_id":      result.FileID,
		"content_uri":  result.ContentURI,
		"content_hash": result.ContentHash,
		"storage":      result.Storage,
		"cv_length":    result.TextLength,
		// Keep full extracted CV text for the client (no silent truncation).
		"extracted_text":    result.ExtractedText,
		"placement_summary": result.PlacementSummary,
		"placement_ready":   result.PlacementReady,
		"missing":           result.Missing,
		"filled_fields":     []string{},
		// AI sectioning runs on the cv-extract queue. fully_processed stays
		// false until GET /me/cv reports structure_status "done".
		"structure_status": result.StructureStatus,
		"structure_job_id": result.StructureJobID,
		"fully_processed":  false,
	}
}

// writeUploadError maps a cvupload.Error to an HTTP status and writes it
// with write. A rate limit also sets Retry-After.
func writeUploadError(w http.ResponseWriter, err error, write func(status int, code, msg string)) {
	var ue *cvupload.Error
	if !errors.As(err, &ue) {
		write(http.StatusInternalServerError, "upload_failed", "upload failed")
		return
	}
	switch ue.Code {
	case cvupload.CodeTextExtraction, cvupload.CodeEmptyCV, cvupload.CodeUnsupportedDocument:
		write(http.StatusUnprocessableEntity, ue.Code, ue.Message)
	case cvupload.CodeDocumentTooLarge:
		write(http.StatusRequestEntityTooLarge, ue.Code, ue.Message)
	case cvupload.CodeStructureUnavailable, cvupload.CodeEnqueueFailed, cvupload.CodeParserBusy:
		write(http.StatusServiceUnavailable, ue.Code, ue.Message)
	case cvupload.CodeRateLimited:
		w.Header().Set("Retry-After", strconv.Itoa(int(ue.RetryAfter.Seconds())))
		write(http.StatusTooManyRequests, ue.Code, ue.Message)
	case cvupload.CodeStoreUnavailable:
		write(http.StatusBadGateway, ue.Code, ue.Message)
	default:
		write(http.StatusInternalServerError, "upload_failed", "upload failed")
	}
}

// writeJSONError writes {"error": msg, "code": code} with a JSON content type.
func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

// errTooLarge signals that the uploaded file exceeded the byte cap.
var errTooLarge = errors.New("file too large")

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read upload: %w", err)
	}
	if int64(len(body)) > maxBytes {
		return nil, errTooLarge
	}
	return body, nil
}
