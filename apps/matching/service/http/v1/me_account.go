package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// AccountService is the seeker's account delete and data export
// (account.Service).
type AccountService interface {
	Delete(ctx context.Context, profileID string) (*account.Deleted, error)
	Export(ctx context.Context, profileID string) (*account.Bundle, error)
}

// AccountRoutes mounts DELETE /me and POST /me/export-data (the gateway
// serves them as /matching/me and /matching/me/export-data).
type AccountRoutes struct {
	// Seeker wraps the routes (CandidateAuth).
	Seeker func(http.Handler) http.Handler
}

// Register mounts the routes on mux.
func (ar AccountRoutes) Register(mux *http.ServeMux, svc AccountService) {
	mux.Handle("DELETE /me", ar.Seeker(MeDeleteAccountHandler(svc)))
	mux.Handle("POST /me/export-data", ar.Seeker(MeExportDataHandler(svc)))
}

// MeDeleteAccountHandler removes everything the seeker owns on the
// opportunities side. 200 with what was removed and kept (also when there
// was nothing left to remove); 409 while a plan still renews or a payment is
// in progress, with nothing removed.
func MeDeleteAccountHandler(svc AccountService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		// Any request body is ignored (nothing about the delete is stored).
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 8*1024))

		out, err := svc.Delete(ctx, profileID)
		switch {
		case errors.Is(err, account.ErrPlanRenews):
			httpmw.ProblemJSON(w, http.StatusConflict, "plan_renews",
				"Your plan still renews every month. Cancel it in Settings, Subscription first, then delete your account.")
			return
		case errors.Is(err, account.ErrPaymentPending):
			httpmw.ProblemJSON(w, http.StatusConflict, "payment_pending",
				"A payment is still being processed. Try again in an hour, or contact us.")
			return
		case errors.Is(err, account.ErrAttachmentsUnavailable):
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/delete: attachment files cannot be removed")
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "attachments_unavailable",
				"We could not remove the files you attached to your applications just now, so nothing was deleted. Please contact us.")
			return
		case errors.Is(err, account.ErrOnSiteUnavailable):
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/delete: applications to employers not removed")
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "employer_applications_unavailable",
				"We could not remove your applications to employers just now, so nothing was deleted. Please try again in a few minutes.")
			return
		case errors.Is(err, account.ErrMailboxUnavailable):
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/delete: connected mailbox data not removed")
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "mailbox_unavailable",
				"We could not disconnect and remove your connected mailbox data just now, so nothing was deleted. Please try again in a few minutes.")
			return
		case err != nil:
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/delete: account delete failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "delete_failed",
				"We could not delete everything just now. Please try again.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// MeExportDataHandler returns the seeker's data as a JSON file download.
func MeExportDataHandler(svc AccountService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		bundle, err := svc.Export(ctx, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/export-data: export failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "export_failed",
				"We could not prepare your data just now. Please try again.")
			return
		}
		body, err := json.MarshalIndent(bundle, "", "  ")
		if err != nil {
			util.Log(ctx).WithError(err).Error("me/export-data: encode failed")
			httpmw.ProblemJSON(w, http.StatusInternalServerError, "export_failed",
				"We could not prepare your data just now. Please try again.")
			return
		}
		name := "stawi-cv-my-data-" + bundle.ExportedAt.Format("2006-01-02") + ".json"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(body)
	}
}
