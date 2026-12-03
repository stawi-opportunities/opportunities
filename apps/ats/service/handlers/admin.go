package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// PostRefundHandler serves POST /_admin/posts/refund {"payment_id": "chk_…"}
// (admin only): record that a job posting payment was refunded at the
// provider (refund policy: in full within 14 days) and take down what it
// bought. Idempotent; answers the posts taken down.
func PostRefundHandler(biz *business.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var in struct {
			PaymentID string `json:"payment_id"`
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
		if err != nil || json.Unmarshal(body, &in) != nil || strings.TrimSpace(in.PaymentID) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", `send {"payment_id": "..."}`)
			return
		}
		down, err := biz.RefundPostPayment(ctx, in.PaymentID)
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
		if down == nil {
			down = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "posts_taken_down": down})
	}
}
