package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/services"
)

// Payer-name review (admin only). service-payment records the names a
// person's payments were made under; service-profile compares them with
// the profile's name and flags accounts for review (a name mismatch, many
// payer names, a payer contact or name shared with other profiles). The
// purpose is account-integrity review. These names are personal data of
// the payer: they are shown only here, to admins, and are never logged,
// audited or returned by any non-admin route.

// service-profile contract (Search extras / Update properties keys).
const (
	payerReviewExtra    = "payment_identity_review"
	payerIdentityProp   = "payment_identity"
	payerReviewStatusRe = "review"
	payerReviewCleared  = "cleared"
	payerReviewAll      = "all"
	payerReviewMaxCount = 100
	payerReviewDefCount = 50
	payerReviewMaxPage  = 100000
)

// payerReviewHandler serves the payer-name review list and its clear
// action. profiles is service-profile dialled with this service's own
// credentials (an internal caller); nil answers 503.
type payerReviewHandler struct {
	profiles profilev1connect.ProfileServiceClient
}

func registerPayerReviewsAdmin(mux *http.ServeMux, profiles profilev1connect.ProfileServiceClient) {
	h := payerReviewHandler{profiles: profiles}
	mux.HandleFunc("GET /admin/payer-reviews", requireAdmin(h.list))
	mux.HandleFunc("POST /admin/payer-reviews/{profile_id}/clear", requireAdmin(h.clear))
}

// payerName is one name payments were made under.
type payerName struct {
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	FirstSeen      string `json:"first_seen"`
	LastSeen       string `json:"last_seen"`
	Count          int64  `json:"count"`
	MatchesProfile bool   `json:"matches_profile"`
}

// payerReview is one profile in the review list.
type payerReview struct {
	ProfileID             string      `json:"profile_id"`
	Handle                string      `json:"handle"`
	ProfileName           string      `json:"profile_name"`
	Status                string      `json:"status"`
	Reasons               []string    `json:"reasons"`
	Names                 []payerName `json:"names"`
	SharedContactProfiles int64       `json:"shared_contact_profiles"`
	SharedNameProfiles    int64       `json:"shared_name_profiles"`
	EvaluatedAt           string      `json:"evaluated_at,omitempty"`
	ClearedBy             string      `json:"cleared_by,omitempty"`
	ClearedAt             string      `json:"cleared_at,omitempty"`
}

type payerReviewList struct {
	Items   []payerReview `json:"items"`
	Status  string        `json:"status"`
	Page    int64         `json:"page"`
	Count   int           `json:"count"`
	HasMore bool          `json:"has_more"`
}

// paymentIdentity is service-profile's payment_identity property (a JSON
// string). Every field is optional; unknown fields are ignored.
type paymentIdentity struct {
	Status      string   `json:"status"`
	Reasons     []string `json:"reasons"`
	EvaluatedAt string   `json:"evaluated_at"`
	ProfileName string   `json:"profile_name"`
	Names       []struct {
		Name           string `json:"name"`
		Provider       string `json:"provider"`
		FirstSeen      string `json:"first_seen"`
		LastSeen       string `json:"last_seen"`
		Count          int64  `json:"count"`
		MatchesProfile bool   `json:"matches_profile"`
	} `json:"names"`
	SharedContactProfiles int64  `json:"shared_contact_profiles"`
	SharedNameProfiles    int64  `json:"shared_name_profiles"`
	ClearedBy             string `json:"cleared_by"`
	ClearedAt             string `json:"cleared_at"`
}

// payerReviewOf maps a profile to its review entry. A missing or malformed
// payment_identity yields the profile with no names (status "unknown").
func payerReviewOf(p *profilev1.ProfileObject) payerReview {
	out := payerReview{
		ProfileID: p.GetId(), Handle: p.GetHandle(),
		Status: "unknown", Reasons: []string{}, Names: []payerName{},
	}
	props := p.GetProperties().GetFields()
	if v := props["name"]; v != nil {
		out.ProfileName = strings.TrimSpace(v.GetStringValue())
	}
	raw := ""
	if v := props[payerIdentityProp]; v != nil {
		raw = v.GetStringValue()
		if raw == "" && v.GetStructValue() != nil {
			// Tolerate the property arriving as an object.
			if b, err := v.GetStructValue().MarshalJSON(); err == nil {
				raw = string(b)
			}
		}
	}
	var pi paymentIdentity
	if raw == "" || json.Unmarshal([]byte(raw), &pi) != nil {
		return out
	}
	if s := strings.TrimSpace(pi.Status); s != "" {
		out.Status = s
	}
	if pi.ProfileName != "" {
		out.ProfileName = pi.ProfileName
	}
	for _, r := range pi.Reasons {
		if r = strings.TrimSpace(r); r != "" {
			out.Reasons = append(out.Reasons, r)
		}
	}
	for _, n := range pi.Names {
		out.Names = append(out.Names, payerName{
			Name: n.Name, Provider: n.Provider, FirstSeen: n.FirstSeen, LastSeen: n.LastSeen,
			Count: n.Count, MatchesProfile: n.MatchesProfile,
		})
	}
	out.SharedContactProfiles, out.SharedNameProfiles = pi.SharedContactProfiles, pi.SharedNameProfiles
	out.EvaluatedAt, out.ClearedBy, out.ClearedAt = pi.EvaluatedAt, pi.ClearedBy, pi.ClearedAt
	return out
}

func (h payerReviewHandler) list(w http.ResponseWriter, r *http.Request) {
	if h.profiles == nil {
		writeError(w, http.StatusServiceUnavailable, "payer_reviews_unavailable", "service-profile is not configured on this api")
		return
	}
	q := r.URL.Query()
	status := strings.ToLower(strings.TrimSpace(q.Get("status")))
	switch status {
	case "":
		status = payerReviewStatusRe
	case payerReviewStatusRe, payerReviewCleared, payerReviewAll:
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "status must be review, cleared or all")
		return
	}
	page, err := parseNonNegative(q.Get("page"), 0)
	if err != nil || page > payerReviewMaxPage {
		writeError(w, http.StatusBadRequest, "bad_request", "page must be a non-negative integer")
		return
	}
	count, err := parseNonNegative(q.Get("count"), payerReviewDefCount)
	if err != nil || count == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "count must be a positive integer")
		return
	}
	count = min(count, payerReviewMaxCount)
	extras, err := structpb.NewStruct(map[string]any{payerReviewExtra: status})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not build the search")
		return
	}
	// service-profile reads SearchRequest.page as a row offset.
	stream, err := h.profiles.Search(r.Context(), &profilev1.SearchRequest{
		Page: page * count, Count: int32(count), Extras: extras, //nolint:gosec // count is capped at 100
	})
	if err != nil {
		h.failed(w, r, err)
		return
	}
	out := payerReviewList{Items: []payerReview{}, Status: status, Page: page}
	for {
		resp, rerr := stream.Receive()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = stream.Close()
			h.failed(w, r, rerr)
			return
		}
		for _, p := range resp.GetData() {
			if len(out.Items) >= int(count) {
				out.HasMore = true
				continue
			}
			out.Items = append(out.Items, payerReviewOf(p))
		}
	}
	_ = stream.Close()
	// A full page may have more after it.
	out.HasMore = out.HasMore || len(out.Items) == int(count)
	out.Count = len(out.Items)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (h payerReviewHandler) clear(w http.ResponseWriter, r *http.Request) {
	if h.profiles == nil {
		writeError(w, http.StatusServiceUnavailable, "payer_reviews_unavailable", "service-profile is not configured on this api")
		return
	}
	profileID := strings.TrimSpace(r.PathValue("profile_id"))
	if profileID == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "profile id required")
		return
	}
	props, err := structpb.NewStruct(map[string]any{payerReviewExtra: payerReviewCleared})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not build the update")
		return
	}
	// The audit records who cleared which profile and why; never the
	// payer names under review.
	finish, ok := beginAudit(w, r, "payer_review.clear", "profile", profileID, nil,
		map[string]any{payerReviewExtra: payerReviewCleared})
	if !ok {
		return
	}
	if _, err := h.profiles.Update(r.Context(), &profilev1.UpdateRequest{Id: profileID, Properties: props}); err != nil {
		finish(map[string]any{"error": "update_failed"})
		h.failed(w, r, err)
		return
	}
	finish(map[string]any{payerReviewExtra: payerReviewCleared})
	writeJSON(w, http.StatusOK, map[string]any{"profile_id": profileID, "status": payerReviewCleared})
}

// failed answers a service-profile error. Only the error is logged (it
// carries no payer names).
func (h payerReviewHandler) failed(w http.ResponseWriter, r *http.Request, err error) {
	util.Log(r.Context()).WithError(err).Warn("admin payer reviews: service-profile call failed")
	writeError(w, http.StatusBadGateway, "profile_unavailable", "service-profile did not answer; try again")
}

func parseNonNegative(raw string, def int64) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("not a non-negative integer")
	}
	return n, nil
}

// payerReviewProfiles dials service-profile with this service's
// credentials (nil when PROFILE_SERVICE_URI is unset or the client cannot
// be built; the review routes then answer 503).
func payerReviewProfiles(ctx context.Context, cfg *apiConfig) profilev1connect.ProfileServiceClient {
	log := util.Log(ctx)
	if strings.TrimSpace(cfg.ProfileServiceURI) == "" {
		log.Info("api: PROFILE_SERVICE_URI unset; admin payer-name review unavailable")
		return nil
	}
	clients, err := services.NewClients(ctx, cfg, services.ClientConfig{ProfileURI: cfg.ProfileServiceURI})
	if err != nil || clients == nil || clients.Profile == nil {
		log.WithError(err).Warn("api: service-profile client unavailable; admin payer-name review answers 503")
		return nil
	}
	return clients.Profile
}
