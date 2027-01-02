package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// PostRefundHandler serves POST /_admin/posts/refund {"payment_id": "chk_…"}
// (admin only): record that a job posting payment was refunded at the
// provider (refund policy: in full within 14 days) and take down what it
// bought. Idempotent; answers the posts taken down and the posts that
// lost the days the payment added.
func PostRefundHandler(biz *business.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var in struct {
			PaymentID string `json:"payment_id"`
			// Force records the refund of a paid checkout whose activation
			// never completed (it exhausted its retries).
			Force bool `json:"force"`
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
		if err != nil || json.Unmarshal(body, &in) != nil || strings.TrimSpace(in.PaymentID) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", `send {"payment_id": "..."}`)
			return
		}
		res, err := biz.RefundPostPayment(ctx, in.PaymentID, in.Force)
		switch {
		case err == nil:
		case errors.Is(err, models.ErrNotFound):
			httpmw.ProblemJSON(w, http.StatusNotFound, "payment_not_found", "no posting payment with that id")
			return
		case errors.Is(err, models.ErrInvalid), errors.Is(err, models.ErrPrecondition):
			httpmw.ProblemJSON(w, http.StatusConflict, "not_refundable", err.Error())
			return
		default:
			util.Log(ctx).WithError(err).WithField("payment_id", in.PaymentID).Error("ats: post refund failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "refund_failed", "could not record the refund; retry")
			return
		}
		if res.Down == nil {
			res.Down = []string{}
		}
		if res.Shortened == nil {
			res.Shortened = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "posts_taken_down": res.Down, "posts_shortened": res.Shortened})
	}
}

// adminActor is the verified operator's profile id for the revocation audit
// entry. Service-token and test callers have no profile: their service name
// or a stable "admin" actor identifies them.
func adminActor(ctx context.Context) string {
	if c := security.ClaimsFromContext(ctx); c != nil {
		for _, v := range []string{c.GetProfileID(), c.Subject, c.GetServiceName()} {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
	}
	return "admin"
}

// RevokeEmployerVerificationHandler serves
// POST /_admin/employers/{workspaceID}/verification/revoke {"reason": "..."}
// (admin/moderator only): revoke an employer's verified badge with an audit
// entry, then republish its listings without the badge. Idempotent; the
// reason is required.
func RevokeEmployerVerificationHandler(biz *business.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		workspaceID := strings.TrimSpace(r.PathValue("workspaceID"))
		var in struct {
			Reason string `json:"reason"`
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", "could not read request body")
			return
		}
		if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &in) != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", `send {"reason": "..."}`)
			return
		}
		reason := strings.TrimSpace(in.Reason)
		if reason == "" {
			reason = strings.TrimSpace(r.URL.Query().Get("reason"))
		}
		if workspaceID == "" || reason == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", "workspace id and a reason are required")
			return
		}
		v, err := biz.RevokeEmployerVerification(ctx, workspaceID, adminActor(ctx), reason)
		switch {
		case err == nil:
		case errors.Is(err, models.ErrInvalid):
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		case errors.Is(err, models.ErrNotFound):
			httpmw.ProblemJSON(w, http.StatusNotFound, "workspace_not_found", "no such company workspace")
			return
		case errors.Is(err, models.ErrPrecondition):
			httpmw.ProblemJSON(w, http.StatusConflict, "not_a_company_workspace", err.Error())
			return
		case errors.Is(err, models.ErrConflict):
			httpmw.ProblemJSON(w, http.StatusConflict, "conflict", "verification changed; retry")
			return
		case errors.Is(err, models.ErrUnavailable):
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "verification store unavailable")
			return
		default:
			util.Log(ctx).WithError(err).WithField("workspace_id", workspaceID).Error("ats: employer verification revoke failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "revocation_failed", "could not revoke verification; retry")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "workspace_id": workspaceID, "status": v.Status,
			"revoked_at": v.RevokedAt, "revoked_by": v.RevokedBy, "reason": v.RevocationReason,
		})
	}
}

// RefreshEmployerVerificationHandler serves
// POST /_admin/employers/verification/refresh?workspace_id=&limit=
// (admin/moderator only): re-evaluate one workspace (when workspace_id is
// given) or a bounded batch of active company workspaces, updating the badge
// and republishing listings whose status changed. Idempotent and on-demand:
// no in-process ticker is involved.
func RefreshEmployerVerificationHandler(biz *business.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace_id"))
		bodyLimit := 0
		if workspaceID == "" {
			var in struct {
				WorkspaceID string `json:"workspace_id"`
				Limit       int    `json:"limit"`
			}
			body, _ := io.ReadAll(io.LimitReader(r.Body, 16*1024))
			if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &in) == nil {
				workspaceID = strings.TrimSpace(in.WorkspaceID)
				bodyLimit = in.Limit
			}
		}
		if workspaceID != "" {
			v, changed, err := biz.RefreshEmployerVerification(ctx, workspaceID)
			switch {
			case err == nil:
			case errors.Is(err, models.ErrNotFound):
				httpmw.ProblemJSON(w, http.StatusNotFound, "workspace_not_found", "no such company workspace")
				return
			case errors.Is(err, models.ErrPrecondition):
				httpmw.ProblemJSON(w, http.StatusConflict, "not_a_company_workspace", err.Error())
				return
			case errors.Is(err, models.ErrUnavailable):
				httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "verification evaluation unavailable")
				return
			default:
				util.Log(ctx).WithError(err).WithField("workspace_id", workspaceID).Error("ats: employer verification refresh failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "refresh_failed", "could not refresh verification")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "workspace_id": workspaceID, "status": v.Status, "changed": changed,
			})
			return
		}
		limit := 100
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
				limit = n
			}
		} else if bodyLimit > 0 && bodyLimit <= 500 {
			limit = bodyLimit
		}
		results, err := biz.RefreshAllEmployerVerifications(ctx, limit)
		if err != nil {
			util.Log(ctx).WithError(err).Error("ats: employer verification batch refresh failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "refresh_failed", "could not refresh employer verifications")
			return
		}
		changed := 0
		for _, res := range results {
			if res.Changed {
				changed++
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "evaluated": len(results), "changed": changed, "results": results,
		})
	}
}
