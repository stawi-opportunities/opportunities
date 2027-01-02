package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/pitabwire/util"
)

// Managed-plan workbench admin surface. The product state and outcome ledger
// live in the matching service; these routes are operator-gated (requireAdmin)
// and proxy to matching's /_admin/managed/* with the operator's JWT, recording
// the operator's profile id in the admin audit log for every change.

type managedAdmin struct {
	matching *matchingAdminProxy
}

func registerManagedAdmin(mux *http.ServeMux, matching *matchingAdminProxy) {
	h := managedAdmin{matching: matching}
	mux.HandleFunc("GET /admin/managed/queue", requireAdmin(h.list))
	mux.HandleFunc("POST /admin/managed/subscribers/{candidate_id}/applications", requireAdmin(h.recordApplication))
	mux.HandleFunc("POST /admin/managed/subscribers/{candidate_id}/applications/{application_id}/outcomes", requireAdmin(h.recordOutcome))
}

func (h managedAdmin) list(w http.ResponseWriter, r *http.Request) {
	if h.matching == nil {
		writeError(w, http.StatusServiceUnavailable, "matching_unavailable", "MATCHING_ADMIN_URL is not configured on this api")
		return
	}
	q := url.Values{}
	for _, k := range []string{"status", "limit", "offset"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			q.Set(k, v)
		}
	}
	path := "/_admin/managed/queue"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	status, body, err := h.matching.do(r.Context(), r.Header.Get("Authorization"), http.MethodGet, path, nil)
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("admin managed queue: matching call failed")
		writeError(w, http.StatusBadGateway, "matching_failed", "the matching service did not answer")
		return
	}
	writeProxiedJSON(w, status, body)
}

func (h managedAdmin) recordApplication(w http.ResponseWriter, r *http.Request) {
	if h.matching == nil {
		writeError(w, http.StatusServiceUnavailable, "matching_unavailable", "MATCHING_ADMIN_URL is not configured on this api")
		return
	}
	candidateID := strings.TrimSpace(r.PathValue("candidate_id"))
	if candidateID == "" {
		writeError(w, http.StatusBadRequest, "candidate_id_required", "candidate_id is required")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
		return
	}
	finish, ok := beginAudit(w, r, "managed.application.record", "managed_application", candidateID, nil, auditBody(raw))
	if !ok {
		return
	}
	path := "/_admin/managed/subscribers/" + url.PathEscape(candidateID) + "/applications"
	status, body, err := h.matching.do(r.Context(), r.Header.Get("Authorization"), http.MethodPost, path, raw)
	if err != nil {
		finish(map[string]any{"error": "matching did not answer"})
		util.Log(r.Context()).WithError(err).Error("admin managed application: matching call failed")
		writeError(w, http.StatusBadGateway, "matching_failed", "the matching service did not answer")
		return
	}
	finish(auditResponseSummary(body, status, "application_id", "opportunity_id", "candidate_id", "created"))
	writeProxiedJSON(w, status, body)
}

func (h managedAdmin) recordOutcome(w http.ResponseWriter, r *http.Request) {
	if h.matching == nil {
		writeError(w, http.StatusServiceUnavailable, "matching_unavailable", "MATCHING_ADMIN_URL is not configured on this api")
		return
	}
	candidateID := strings.TrimSpace(r.PathValue("candidate_id"))
	applicationID := strings.TrimSpace(r.PathValue("application_id"))
	if candidateID == "" || applicationID == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "candidate_id and application_id are required")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
		return
	}
	finish, ok := beginAudit(w, r, "managed.application.outcome", "managed_application", applicationID, nil, auditBody(raw))
	if !ok {
		return
	}
	path := "/_admin/managed/subscribers/" + url.PathEscape(candidateID) +
		"/applications/" + url.PathEscape(applicationID) + "/outcomes"
	status, body, err := h.matching.do(r.Context(), r.Header.Get("Authorization"), http.MethodPost, path, raw)
	if err != nil {
		finish(map[string]any{"error": "matching did not answer"})
		util.Log(r.Context()).WithError(err).Error("admin managed outcome: matching call failed")
		writeError(w, http.StatusBadGateway, "matching_failed", "the matching service did not answer")
		return
	}
	finish(auditResponseSummary(body, status, "application_id", "candidate_id", "stage", "outcome", "updated", "recorded"))
	writeProxiedJSON(w, status, body)
}

// auditBody is the planned-request view recorded in the audit log. Nil when
// the body is not a JSON object; the raw body is never logged.
func auditBody(raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// auditResponseSummary keeps only scalar fields from a matching response for
// the audit log, avoiding large or nested payloads.
func auditResponseSummary(body []byte, status int, keys ...string) map[string]any {
	out := map[string]any{"status": status}
	var full map[string]any
	if err := json.Unmarshal(body, &full); err != nil {
		return out
	}
	for _, k := range keys {
		if v, ok := full[k]; ok {
			switch v.(type) {
			case map[string]any, []any:
				continue
			default:
				out[k] = v
			}
		}
	}
	if errObj, ok := full["error"]; ok {
		out["error"] = errObj
	}
	return out
}

func writeProxiedJSON(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
