package emailinsight

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

const maxEmailBody = 24 << 10

// Routes mounts the candidate's connected-email settings and insight APIs.
type Routes struct {
	// Seeker wraps /me/email* (CandidateAuth).
	Seeker func(http.Handler) http.Handler
}

func (r Routes) Register(mux *http.ServeMux, svc *Service) {
	wrap := r.Seeker
	if wrap == nil {
		wrap = httpmw.NewCandidateAuth(nil)
	}
	register := func(pattern string, h http.Handler) {
		mux.Handle(pattern, wrap(h))
	}
	register("GET /me/email", EmailStatusHandler(svc))
	register("POST /me/email/connect/imap", ConnectImapHandler(svc))
	register("POST /me/email/connect/oauth", StartOAuthHandler(svc))
	register("PUT /me/email/connections/{id}/credentials", UpdateImapCredentialsHandler(svc))
	register("POST /me/email/connections/{id}/pause", ConnectionActionHandler(svc, "pause"))
	register("POST /me/email/connections/{id}/resume", ConnectionActionHandler(svc, "resume"))
	register("DELETE /me/email/connections/{id}", ConnectionActionHandler(svc, "disconnect"))
	register("DELETE /me/email/grants/{id}", RevokeGrantHandler(svc))
	register("POST /me/email/signals/{id}/confirm", ConfirmSignalHandler(svc))
	register("POST /me/email/signals/{id}/correct", CorrectSignalHandler(svc))
	register("POST /me/email/signals/{id}/ignore", IgnoreSignalHandler(svc))
}

func writeEmailJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeEmailError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, ErrInvalid):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_email_settings", err.Error())
	case errors.Is(err, ErrNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "that connected mailbox or email update was not found")
	case errors.Is(err, ErrConflict):
		httpmw.ProblemJSON(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, ErrProvider):
		httpmw.ProblemJSON(w, http.StatusUnprocessableEntity, "provider_failed", "Could not sign in to your mail server. Check the server details and app password, then try again.")
	case errors.Is(err, ErrNotConfigured):
		httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "email_unavailable", "Email connection is unavailable right now. Check that the shared Mailbox Service is reachable, or try again shortly.")
	default:
		util.Log(ctx).WithError(err).Error("email-insight: request failed")
		httpmw.ProblemJSON(w, http.StatusBadGateway, "email_failed", "Could not complete that email request just now. Please try again.")
	}
}

func readBoundedBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxEmailBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpmw.ProblemJSON(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
			return nil, false
		}
		httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
		return nil, false
	}
	return raw, true
}

func decodeEmailJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) bool {
	raw, ok := readBoundedBody(w, r)
	if !ok {
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		if allowEmpty {
			return true
		}
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is required")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return false
	}
	return true
}

// EmailStatusHandler serves GET /me/email.
func EmailStatusHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		status, err := svc.Status(r.Context(), profileID)
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, status)
	}
}

type connectImapBody struct {
	IMAPHost           string `json:"imap_host"`
	IMAPPort           int    `json:"imap_port"`
	IMAPTLSMode        string `json:"imap_tls_mode"`
	Username           string `json:"username"`
	Password           string `json:"password"`
	EmailAddress       string `json:"email_address"`
	SMTPHost           string `json:"smtp_host"`
	SMTPPort           int    `json:"smtp_port"`
	SMTPTLSMode        string `json:"smtp_tls_mode"`
	SMTPUsername       string `json:"smtp_username"`
	SMTPPassword       string `json:"smtp_password"`
	BackfillWindowDays int    `json:"backfill_window_days"`
}

// ConnectImapHandler serves POST /me/email/connect/imap.
func ConnectImapHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body connectImapBody
		if !decodeEmailJSON(w, r, &body, false) {
			return
		}
		if strings.TrimSpace(body.Username) == "" || body.Password == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_email_settings", "email username and app password are required")
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		conn, err := svc.ConnectImap(r.Context(), profileID, ConnectImapInput(body))
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusCreated, map[string]any{"connection": conn})
	}
}

type oauthBody struct {
	Provider string `json:"provider"`
}

// StartOAuthHandler serves POST /me/email/connect/oauth.
func StartOAuthHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body oauthBody
		if !decodeEmailJSON(w, r, &body, false) {
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		authURL, state, expiresAt, err := svc.StartOAuth(r.Context(), profileID, body.Provider)
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{
			"authorization_url": authURL,
			"state":             state,
			"expires_at":        expiresAt,
		})
	}
}

// UpdateImapCredentialsHandler serves PUT /me/email/connections/{id}/credentials.
func UpdateImapCredentialsHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PUT")
			return
		}
		var body connectImapBody
		if !decodeEmailJSON(w, r, &body, false) {
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		conn, err := svc.RotateImapCredentials(r.Context(), profileID, r.PathValue("id"), UpdateImapInput{
			IMAPHost: body.IMAPHost, IMAPPort: body.IMAPPort, IMAPTLSMode: body.IMAPTLSMode,
			Username: body.Username, Password: body.Password, EmailAddress: body.EmailAddress,
			SMTPHost: body.SMTPHost, SMTPPort: body.SMTPPort, SMTPTLSMode: body.SMTPTLSMode,
			SMTPUsername: body.SMTPUsername, SMTPPassword: body.SMTPPassword,
		})
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{"connection": conn})
	}
}

// ConnectionActionHandler serves pause/resume/disconnect for one owned connection.
func ConnectionActionHandler(svc *Service, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		wantMethod := http.MethodPost
		if action == "disconnect" {
			wantMethod = http.MethodDelete
		}
		if r.Method != wantMethod {
			w.Header().Set("Allow", wantMethod)
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use "+wantMethod)
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		id := r.PathValue("id")
		var (
			conn *ConnectionView
			err  error
		)
		switch action {
		case "pause":
			conn, err = svc.Pause(r.Context(), profileID, id)
		case "resume":
			conn, err = svc.Resume(r.Context(), profileID, id)
		case "disconnect":
			conn, err = svc.Disconnect(r.Context(), profileID, id)
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{"connection": conn})
	}
}

// RevokeGrantHandler serves DELETE /me/email/grants/{id}.
func RevokeGrantHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use DELETE")
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		if err := svc.RevokeGrant(r.Context(), profileID, r.PathValue("id")); err != nil {
			writeEmailError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

type confirmSignalBody struct {
	Stage string `json:"stage"`
}

// ConfirmSignalHandler serves POST /me/email/signals/{id}/confirm.
func ConfirmSignalHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body confirmSignalBody
		if !decodeEmailJSON(w, r, &body, true) {
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		sig, err := svc.ConfirmSignal(r.Context(), profileID, r.PathValue("id"), body.Stage)
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{"signal": sig})
	}
}

// CorrectSignalHandler serves POST /me/email/signals/{id}/correct.
func CorrectSignalHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body confirmSignalBody
		if !decodeEmailJSON(w, r, &body, false) {
			return
		}
		if strings.TrimSpace(body.Stage) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "stage is required")
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		sig, err := svc.CorrectSignal(r.Context(), profileID, r.PathValue("id"), body.Stage)
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{"signal": sig})
	}
}

// IgnoreSignalHandler serves POST /me/email/signals/{id}/ignore.
func IgnoreSignalHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		profileID := httpmw.ProfileIDFromContext(r.Context())
		sig, err := svc.IgnoreSignal(r.Context(), profileID, r.PathValue("id"))
		if err != nil {
			writeEmailError(w, r, err)
			return
		}
		writeEmailJSON(w, http.StatusOK, map[string]any{"signal": sig})
	}
}
