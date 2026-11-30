package v1

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// opportunityChatContext is optional job-in-view context for side-chat.
type opportunityChatContext struct {
	ID          string `json:"id,omitempty"`
	Slug        string `json:"slug,omitempty"`
	Title       string `json:"title,omitempty"`
	Entity      string `json:"issuing_entity,omitempty"`
	Location    string `json:"location,omitempty"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind,omitempty"`
	ApplyURL    string `json:"apply_url,omitempty"`
}

// agentChatRequest extends the shared turn body with optional opportunity context.
type agentChatRequest struct {
	onboardingChatRequest
	// Context selects product mode: "placement" (default) or "opportunity".
	Context     string                  `json:"context,omitempty"`
	Opportunity *opportunityChatContext `json:"opportunity,omitempty"`
	// ConfirmFields names preference fields the seeker confirmed with an
	// explicit action this turn (opportunity side-chat). Other preference
	// changes in that mode must be stated in the seeker's own words.
	ConfirmFields []string `json:"confirm_fields,omitempty"`
}

// MeChatAgentDeps wires the platform chat-agent consumer path.
// Pass by pointer — contains sync.Once and must not be copied.
type MeChatAgentDeps struct {
	Client    *chatagentclient.Client
	Drafts    OnboardingDraftStore
	Placement *placement.Service
	Profiles  placement.ProfileStore
	// Sessions caches session ids (optional; nil uses ephemeral per request create).
	Sessions *ChatSessionStore
	// ensureOnce registers product contexts once (best-effort).
	ensureOnce sync.Once
}

// MeChatAgentHandler is POST /me/chat — always the platform chat-agent path.
// There is no local MeChatHandler fallback: misconfiguration or agent errors
// surface as 503/502 so the SPA fails honestly.
// Opportunity side-chat passes opportunity{}.
func MeChatAgentHandler(deps *MeChatAgentDeps) http.HandlerFunc {
	if deps == nil || deps.Client == nil {
		return func(w http.ResponseWriter, r *http.Request) {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "chat_agent_unavailable",
				"I can't process chat right now — the assistant is not configured on this environment. Please try again later or contact support.")
		}
	}
	if deps.Sessions == nil {
		// Without the caller's store no loop ends retired sessions; they are
		// left to the agent's own lifecycle.
		deps.Sessions = NewChatSessionStore()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		candidateID := httpmw.CandidateFromContext(ctx)

		body, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var in agentChatRequest
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}

		msg := strings.TrimSpace(in.Message)
		cvText := strings.TrimSpace(in.CVText)
		if msg == "" && cvText == "" && strings.TrimSpace(in.LinkedIn) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "empty_message", "message, linkedin, or cv_text is required")
			return
		}
		if msg == "" {
			switch {
			case cvText != "":
				name := strings.TrimSpace(in.CVFilename)
				if name == "" {
					name = "CV"
				}
				msg = "I've attached my CV (" + name + ") for matching."
			case strings.TrimSpace(in.LinkedIn) != "":
				msg = "My LinkedIn is " + strings.TrimSpace(in.LinkedIn)
			}
		}

		// Best-effort register product contexts once per process.
		deps.ensureOnce.Do(func() {
			for _, def := range []chatagentclient.ContextDefinition{
				chatagentclient.PlacementIntakeContext(),
				chatagentclient.OpportunityViewContext(),
			} {
				if _, err := deps.Client.UpsertContext(ctx, def); err != nil {
					log.WithError(err).WithField("context_key", def.ContextKey).
						Warn("me/chat: ensure context failed (will use inline_config)")
				}
			}
		})

		mode := strings.ToLower(strings.TrimSpace(in.Context))
		if mode == "" {
			if in.Opportunity != nil && (in.Opportunity.Slug != "" || in.Opportunity.Title != "") {
				mode = "opportunity"
			} else {
				mode = "placement"
			}
		}

		contextKey := chatagentclient.ContextPlacementIntake
		inline := chatagentclient.PlacementIntakeContext()
		if mode == "opportunity" {
			contextKey = chatagentclient.ContextOpportunityView
			inline = chatagentclient.OpportunityViewContext()
		}

		// Load prior draft for seed fields. Placement messages are intake-only;
		// opportunity threads never inherit or overwrite that transcript.
		stored, _ := loadOnboardingEnvelope(ctx, deps.Drafts, candidateID)
		priorFields := fieldsFromEnvelope(stored)
		if isListingText(priorFields.ExtraInfo) {
			// A listing folded into the CV by older side-chat code.
			priorFields.ExtraInfo = ""
		}
		priorFields = hydrateCapabilities(ctx, MeChatDeps{
			Drafts: deps.Drafts, Placement: deps.Placement, Profiles: deps.Profiles,
		}, candidateID, priorFields)
		seed := fieldsToAgentMap(priorFields)
		// Overlay client draft.
		clientDraft := sanitizeFields(in.Draft)
		if isListingText(clientDraft.ExtraInfo) {
			clientDraft.ExtraInfo = ""
		}
		seed = mergeAgentMaps(seed, fieldsToAgentMap(clientDraft))

		var cvDocs []chatagentclient.DocumentEvidence
		if cvText != "" {
			cvDocs = append(cvDocs, chatagentclient.DocumentEvidence{
				Name: "capabilities", Kind: "cv", Text: truncateRunes(cvText, 80_000),
			})
		} else if s := strings.TrimSpace(priorFields.ExtraInfo); s != "" {
			cvDocs = append(cvDocs, chatagentclient.DocumentEvidence{
				Name: "capabilities", Kind: "cv", Text: truncateRunes(s, 80_000),
			})
		}

		// User-facing message stays clean: no legacy viewing chrome, and no
		// job reference the seeker typed themselves.
		userFacingMsg := stripJobRefTag(stripViewingChrome(msg))
		if userFacingMsg == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "empty_message", "message, linkedin, or cv_text is required")
			return
		}

		// The job in view is ephemeral: it reaches the model as this turn's
		// context document only. Sending a message while it is open is what
		// engages it, and the turn then records its compact reference.
		var (
			contextDocs []chatagentclient.DocumentEvidence
			jobRef      chatJobRef
			engagedJob  bool
		)
		if mode == "opportunity" && in.Opportunity != nil {
			contextDocs = append(contextDocs, chatagentclient.DocumentEvidence{
				Name: "opportunity",
				Kind: "listing",
				Text: truncateRunes(formatOpportunityListingDoc(in.Opportunity), oppChatListingRunes),
			})
			// A CV upload while a listing is open is about the CV, not the job.
			if cvText == "" {
				jobRef, engagedJob = jobRefFromContext(in.Opportunity)
			}
		}

		// One opportunity-view session per candidate (shared across all job pages).
		sessionKey := candidateID + "|" + contextKey
		// Held for this turn: the session is not ended while a turn uses it.
		sess := deps.Sessions.acquire(sessionKey)
		defer func() { deps.Sessions.release(sess.ID) }()

		if sess.ID == "" {
			// Placement resumes the intake transcript; opportunity resumes the
			// seeker's recent job thread. Both are bounded.
			var seedMsgs []chatagentclient.ChatMessage
			lastJob := ""
			if mode == "opportunity" {
				seedMsgs, lastJob = opportunitySeedFromClient(in.History)
			} else {
				// The full intake transcript: the session's messages are what
				// the draft persists, so a bounded seed would truncate it. The
				// chat-agent bounds what it puts in the prompt.
				seedMsgs = historyToAgent(filterPlacementMessages(stored.Messages))
			}
			created, cerr := deps.Client.CreateSession(ctx, chatagentclient.CreateSessionRequest{
				SubjectID:        candidateID,
				ContextKey:       contextKey,
				InlineConfig:     &inline,
				SeedFields:       seed,
				Documents:        cvDocs,
				SeedMessages:     seedMsgs,
				EvaluateEvidence: len(cvDocs) > 0 || len(seed) > 0,
			})
			if cerr != nil {
				log.WithError(cerr).Error("me/chat: CreateSession failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "chat_agent_session_failed",
					"I couldn't start the assistant session. Your message was not processed — please try again in a moment.")
				return
			}
			sess = chatSession{ID: created.ID, LastJobID: lastJob}
			// Held before it is cached, so no eviction can retire it first.
			deps.Sessions.hold(sess.ID)
			deps.Sessions.set(sessionKey, sess)
		}

		structured := map[string]any{}
		if li := normalizeLinkedIn(in.LinkedIn); li != "" {
			structured["linkedin"] = li
		}

		// Only a newly uploaded CV is stored evidence for this turn.
		var turnDocs []chatagentclient.DocumentEvidence
		if cvText != "" {
			turnDocs = cvDocs
		}

		agentMsg := userFacingMsg
		if engagedJob && jobRef.ID != sess.LastJobID {
			agentMsg = tagWithJobRef(jobRef, userFacingMsg)
		}

		tres, terr := deps.Client.Turn(ctx, chatagentclient.TurnRequest{
			SessionID:        sess.ID,
			Message:          agentMsg,
			Structured:       structured,
			Documents:        turnDocs,
			ContextDocuments: contextDocs,
		})
		if terr != nil {
			log.WithError(terr).Error("me/chat: Turn failed")
			// Drop bad session cache so next request recreates.
			deps.Sessions.drop(sessionKey)
			httpmw.ProblemJSON(w, http.StatusBadGateway, "chat_agent_turn_failed",
				"I couldn't process that message with the assistant just now. Nothing was saved from this turn — please try again.")
			return
		}
		if tres.Session == nil {
			log.Warn("me/chat: Turn returned no session")
			deps.Sessions.drop(sessionKey)
			httpmw.ProblemJSON(w, http.StatusBadGateway, "chat_agent_empty_reply",
				"The assistant could not generate a reply for that turn. Nothing was saved — please try again.")
			return
		}
		if engagedJob {
			sess.LastJobID = jobRef.ID
		}
		if mode == "opportunity" && len(tres.Session.Messages) >= oppChatMaxMessages {
			// Retire the session; the next turn reseeds a fresh one from the
			// bounded tail.
			deps.Sessions.drop(sessionKey)
		} else {
			deps.Sessions.set(sessionKey, sess)
		}
		fields := agentMapToFields(tres.Session.Fields)
		fields = sanitizeFields(fields)
		if mode == "opportunity" {
			// The model saw the listing: keep only what the seeker stated.
			said := newSeekerText(userFacingMsg, cvText, in.LinkedIn)
			fields = groundOpportunityFields(sanitizeFields(priorFields), fields, said, confirmedSet(in.ConfirmFields))
		}
		fields = applySafeDefaults(fields)
		// Composer CV wins.
		if cvText != "" && len(cvText) >= len(strings.TrimSpace(fields.ExtraInfo)) {
			fields.ExtraInfo = truncateRunes(cvText, 8000)
		}
		// Job side-chat never rewrites the CV from model output: a listing is
		// about the job, not the seeker. Only an upload changes it here.
		if mode == "opportunity" && cvText == "" {
			fields.ExtraInfo = priorFields.ExtraInfo
		}

		// AI-owned readiness: trust chat-agent session Ready / Missing / FieldStatus.
		// Do not re-interpret the seeker's words with product phrase lists.
		var (
			status  map[string]fieldStatus
			missing []string
			ready   bool
		)
		if mode == "opportunity" {
			// Readiness follows the grounded fields, not the agent's view.
			status = assessFieldStatus(fields)
			missing = missingFromStatus(status)
			ready = len(missing) == 0
		} else if tres.Session != nil {
			ready = tres.Session.Ready
			missing = normalizeAgentMissing(tres.Session.Missing)
			if len(tres.Session.FieldStatus) > 0 {
				status = agentFieldStatusToLocal(tres.Session.FieldStatus)
			}
		}
		// Fill gaps for SPA/placement from mapped fields when agent omitted status.
		if status == nil {
			status = assessFieldStatus(fields)
		}
		if !ready && len(missing) == 0 {
			missing = missingFromStatus(status)
		}
		if ready {
			missing = nil
		}

		// AI reply is authoritative — no local phrase rewrite of the model text.
		reply := strings.TrimSpace(tres.Reply)
		if reply == "" {
			log.Warn("me/chat: Turn returned empty reply")
			deps.Sessions.drop(sessionKey)
			httpmw.ProblemJSON(w, http.StatusBadGateway, "chat_agent_empty_reply",
				"The assistant could not generate a reply for that turn. Nothing was saved — please try again.")
			return
		}

		// Map agent messages to SPA shape; always strip legacy viewing chrome.
		// Last assistant turn must match this turn's AI reply (authoritative).
		var (
			messages []onboardingChatMessage
			jobRefs  []chatJobRef
		)
		if mode == "opportunity" {
			messages, jobRefs = opportunityTranscript(tres.Session.Messages)
			messages = applyComposedReplyToMessages(messages, reply)
		} else {
			for _, m := range tres.Session.Messages {
				messages = append(messages, onboardingChatMessage{Role: m.Role, Content: m.Content})
			}
			if len(messages) == 0 {
				messages = appendChatTurn(sanitizeHistory(in.History), userFacingMsg, reply)
			}
			messages = applyComposedReplyToMessages(messages, reply)
			messages = sanitizeMessagesForClient(messages)
		}

		// Placement/onboarding: persist full intake transcript.
		// Opportunity: update placement fields only — never replace intake messages.
		if deps.Drafts != nil && candidateID != "" {
			persistMsgs := messages
			persistReady := ready
			if mode == "opportunity" {
				persistMsgs = filterPlacementMessages(stored.Messages)
				// Don't advance wizard step solely from a job side-chat turn.
				persistReady = false
			}
			if err := persistChatSession(ctx, MeChatDeps{Drafts: deps.Drafts}, candidateID, stored, fields, persistMsgs, persistReady); err != nil {
				log.WithError(err).Warn("me/chat: draft persist failed")
			}
		}

		// Placement rebuild remains matching's responsibility.
		// Opportunity turns may refine fields but must not overwrite the
		// conversation-grounded intake digest with job-specific Q&A.
		var placementSummary string
		placementReady := ready
		if deps.Placement != nil && candidateID != "" {
			var turns []placement.ChatTurn
			if mode != "opportunity" {
				turns = make([]placement.ChatTurn, 0, len(messages))
				for _, m := range messages {
					turns = append(turns, placement.ChatTurn{Role: m.Role, Content: m.Content})
				}
			}
			res, pErr := deps.Placement.Rebuild(ctx, placement.RebuildInput{
				CandidateID: candidateID,
				Fields:      toPlacementFields(fields),
				ChatTurns:   turns,
			})
			if pErr != nil {
				log.WithError(pErr).Warn("me/chat: placement rebuild failed")
			} else if res != nil {
				placementSummary = res.Document.SummaryText
				placementReady = res.Document.Ready
			}
		}

		source := tres.Source
		if source == "" {
			source = "llm"
		}
		out := onboardingChatResponse{
			Reply:            reply,
			Fields:           fields,
			Missing:          missing,
			Ready:            ready,
			FieldStatus:      status,
			Messages:         messages,
			Source:           source,
			PlacementSummary: placementSummary,
			PlacementReady:   placementReady,
		}
		// Surface current listing card for the SPA widget (shared multi-job session).
		if mode == "opportunity" && in.Opportunity != nil {
			out.Card = opportunityCardFromContext(in.Opportunity)
			out.JobRefs = jobRefs
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

const listingDocMarker = chatagentclient.ListingDocMarker

func isListingText(s string) bool { return chatagentclient.IsListingText(s) }

// formatOpportunityListingDoc builds extractable plain text for the model from
// the page context the SPA sends (title, company, location, apply URL, body).
func formatOpportunityListingDoc(op *opportunityChatContext) string {
	if op == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(listingDocMarker)
	b.WriteByte('\n')
	if t := strings.TrimSpace(op.Title); t != "" {
		b.WriteString("Title: ")
		b.WriteString(t)
		b.WriteByte('\n')
	}
	if e := strings.TrimSpace(op.Entity); e != "" {
		b.WriteString("Company/entity: ")
		b.WriteString(e)
		b.WriteByte('\n')
	}
	if loc := strings.TrimSpace(op.Location); loc != "" {
		b.WriteString("Location: ")
		b.WriteString(loc)
		b.WriteByte('\n')
	}
	if k := strings.TrimSpace(op.Kind); k != "" {
		b.WriteString("Kind: ")
		b.WriteString(k)
		b.WriteByte('\n')
	}
	if id := strings.TrimSpace(op.ID); id != "" {
		b.WriteString("ID: ")
		b.WriteString(id)
		b.WriteByte('\n')
	}
	if s := strings.TrimSpace(op.Slug); s != "" {
		b.WriteString("Slug: ")
		b.WriteString(s)
		b.WriteByte('\n')
	}
	if u := strings.TrimSpace(op.ApplyURL); u != "" {
		b.WriteString("Apply URL: ")
		b.WriteString(u)
		b.WriteByte('\n')
	}
	if d := strings.TrimSpace(op.Description); d != "" {
		b.WriteString("\nDescription:\n")
		b.WriteString(d)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func opportunityCardFromContext(op *opportunityChatContext) *opportunityChatCard {
	if op == nil || strings.TrimSpace(op.Title) == "" {
		return nil
	}
	card := &opportunityChatCard{
		Title:         strings.TrimSpace(op.Title),
		Subtitle:      strings.TrimSpace(strings.Join(nonEmptyJoin(op.Entity, op.Location), " · ")),
		Href:          listingPath(op.Kind, op.Slug),
		ApplyURL:      strings.TrimSpace(op.ApplyURL),
		OpportunityID: strings.TrimSpace(op.ID),
		Slug:          strings.TrimSpace(op.Slug),
	}
	return card
}

func nonEmptyJoin(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func listingPath(kind, slug string) string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "/"
	}
	prefix := "jobs"
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "scholarship", "scholarships":
		prefix = "scholarships"
	case "tender", "tenders":
		prefix = "tenders"
	case "deal", "deals":
		prefix = "deals"
	case "funding":
		prefix = "funding"
	}
	return "/" + prefix + "/" + slug + "/"
}

func fieldsToAgentMap(f onboardingChatFields) map[string]any {
	m := map[string]any{}
	if f.TargetJobTitle != "" {
		m["target_job_title"] = f.TargetJobTitle
	}
	if f.ExperienceLevel != "" {
		m["experience_level"] = f.ExperienceLevel
	}
	if f.JobSearchStatus != "" {
		m["job_search_status"] = f.JobSearchStatus
	}
	if strings.TrimSpace(f.SalaryExpectation) != "" {
		m["salary_expectation"] = strings.TrimSpace(f.SalaryExpectation)
	}
	if f.SalaryMin != nil {
		m["salary_min"] = *f.SalaryMin
	}
	if f.SalaryMax != nil {
		m["salary_max"] = *f.SalaryMax
	}
	if f.Currency != "" {
		m["currency"] = f.Currency
	}
	if len(f.PreferredRegions) > 0 {
		m["preferred_regions"] = f.PreferredRegions
	}
	if len(f.PreferredCountries) > 0 {
		m["preferred_countries"] = f.PreferredCountries
	}
	if len(f.PreferredLanguages) > 0 {
		m["preferred_languages"] = f.PreferredLanguages
	}
	if len(f.JobTypes) > 0 {
		m["job_types"] = f.JobTypes
	}
	if len(f.WorkModes) > 0 {
		m["work_modes"] = f.WorkModes
	}
	if f.Country != "" {
		m["country"] = f.Country
	}
	if f.LinkedIn != "" {
		m["linkedin"] = f.LinkedIn
	}
	if f.ExtraInfo != "" {
		m["capabilities"] = f.ExtraInfo
		m["extra_info"] = f.ExtraInfo
	}
	return m
}

func agentMapToFields(m map[string]any) onboardingChatFields {
	var f onboardingChatFields
	if m == nil {
		return f
	}
	// Reuse JSON round-trip for type coercion.
	b, _ := json.Marshal(m)
	_ = json.Unmarshal(b, &f)
	// capabilities is the chat-agent name for CV text.
	if cap, ok := m["capabilities"].(string); ok && strings.TrimSpace(cap) != "" {
		if len(cap) >= len(strings.TrimSpace(f.ExtraInfo)) {
			f.ExtraInfo = cap
		}
	}
	// AI free-text salary signal (required field in placement context).
	if se, ok := m["salary_expectation"].(string); ok {
		if s := strings.TrimSpace(se); s != "" {
			f.SalaryExpectation = s
		}
	}
	// If AI only filled numeric min/max, mirror a short expectation string.
	if strings.TrimSpace(f.SalaryExpectation) == "" && hasSalaryExpectation(f) {
		f.SalaryExpectation = formatSalary(f)
	}
	return f
}

// normalizeAgentMissing maps chat-agent field names to SPA/matching keys.
func normalizeAgentMissing(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range in {
		k = strings.TrimSpace(k)
		switch k {
		case "salary_min", "salary_max", "currency":
			k = "salary_expectation"
		case "extra_info":
			k = "capabilities"
		}
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

func agentFieldStatusToLocal(in map[string]chatagentclient.FieldStatus) map[string]fieldStatus {
	if len(in) == 0 {
		return nil
	}
	out := map[string]fieldStatus{}
	var salaryParts []fieldStatus
	for k, st := range in {
		key := k
		switch k {
		case "salary_min", "salary_max", "currency", "salary_expectation":
			salaryParts = append(salaryParts, fieldStatus{OK: st.OK, Value: st.Value, Reason: st.Reason})
			continue
		case "extra_info":
			key = "capabilities"
		}
		out[key] = fieldStatus{OK: st.OK, Value: st.Value, Reason: st.Reason}
	}
	if len(salaryParts) > 0 {
		ok := false
		val := ""
		for _, p := range salaryParts {
			if p.OK {
				ok = true
				if strings.TrimSpace(p.Value) != "" {
					val = p.Value
				}
			}
		}
		if ok {
			out["salary_expectation"] = fieldStatus{OK: true, Value: val}
		} else {
			out["salary_expectation"] = fieldStatus{OK: false, Reason: "need salary expectations"}
		}
	}
	return out
}

func mergeAgentMaps(base, overlay map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func historyToAgent(msgs []onboardingChatMessage) []chatagentclient.ChatMessage {
	out := make([]chatagentclient.ChatMessage, 0, len(msgs))
	for _, m := range msgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		out = append(out, chatagentclient.ChatMessage{Role: role, Content: m.Content})
	}
	return out
}

// stripViewingChrome removes the legacy "[Viewing opportunity: …]" prefix that
// older clients/servers injected into user messages for the model.
func stripViewingChrome(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[Viewing opportunity:") {
		return s
	}
	if i := strings.Index(s, "]"); i >= 0 && i+1 < len(s) {
		return strings.TrimSpace(s[i+1:])
	}
	return ""
}

// isOpportunityThreadNoise identifies turns that belong to job side-chat and
// must never appear in placement/onboarding intake history.
func isOpportunityThreadNoise(m onboardingChatMessage) bool {
	c := strings.TrimSpace(m.Content)
	if c == "" {
		return true
	}
	if strings.HasPrefix(c, "[Viewing opportunity:") {
		return true
	}
	role := strings.ToLower(strings.TrimSpace(m.Role))
	if role == "assistant" && strings.HasPrefix(c, "You're viewing ") {
		return true
	}
	return false
}

// filterPlacementMessages drops job-side-chat chrome so intake transcripts stay
// focused on matching-profile collection.
func filterPlacementMessages(msgs []onboardingChatMessage) []onboardingChatMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]onboardingChatMessage, 0, len(msgs))
	for _, m := range msgs {
		if isOpportunityThreadNoise(m) {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(m.Role))
		content := m.Content
		if role == "user" {
			content = stripViewingChrome(content)
			if strings.TrimSpace(content) == "" {
				continue
			}
		}
		out = append(out, onboardingChatMessage{Role: role, Content: content})
	}
	return out
}

// sanitizeMessagesForClient normalizes roles and strips viewing chrome so SPA
// bubbles never render model-only prefixes.
func sanitizeMessagesForClient(msgs []onboardingChatMessage) []onboardingChatMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]onboardingChatMessage, 0, len(msgs))
	for _, m := range msgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if role == "user" {
			content = stripViewingChrome(content)
		}
		if content == "" {
			continue
		}
		out = append(out, onboardingChatMessage{
			Role:    role,
			Content: truncateRunes(content, 12_000),
		})
	}
	return clampChatMessages(out, 80)
}
