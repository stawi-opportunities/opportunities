package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// fakeChatAgent stands in for the platform chat-agent service. Like the real
// one, it keeps every message and every turn document in the session; turn
// context documents are shown to the model and kept nowhere.
type fakeChatAgent struct {
	mu       sync.Mutex
	srv      *httptest.Server
	nextID   int
	sessions map[string]*fakeSession
	creates  []chatagentclient.CreateSessionRequest
	turns    []chatagentclient.TurnRequest
	// capabilities, when set, is returned as the session's CV field, as the
	// old agent did when it folded the listing into it.
	capabilities string
	// extracted, when set, is merged into the session fields on every turn,
	// as the model's extraction would be.
	extracted map[string]any
	ended     []string
}

type fakeSession struct {
	Fields    map[string]any
	Messages  []chatagentclient.ChatMessage
	Documents []chatagentclient.DocumentEvidence
}

func newFakeChatAgent(t *testing.T) *fakeChatAgent {
	t.Helper()
	f := &fakeChatAgent{sessions: map[string]*fakeSession{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeChatAgent) client() *chatagentclient.Client {
	return chatagentclient.New(f.srv.URL, f.srv.Client())
}

func (f *fakeChatAgent) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var out any
	switch method {
	case "UpsertContext":
		out = map[string]any{"version": 1}
	case "EndSession":
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.ended = append(f.ended, req.SessionID)
		out = map[string]any{}
	case "CreateSession":
		var req chatagentclient.CreateSessionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.creates = append(f.creates, req)
		f.nextID++
		id := "sess_" + string(rune('0'+f.nextID))
		f.sessions[id] = &fakeSession{
			Fields:    req.SeedFields,
			Messages:  append([]chatagentclient.ChatMessage(nil), req.SeedMessages...),
			Documents: append([]chatagentclient.DocumentEvidence(nil), req.Documents...),
		}
		out = map[string]any{"session": f.view(id)}
	case "Turn":
		var req chatagentclient.TurnRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.turns = append(f.turns, req)
		s := f.sessions[req.SessionID]
		if s == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		s.Documents = append(s.Documents, req.Documents...)
		reply := "Reply " + string(rune('A'+len(f.turns)-1))
		s.Messages = append(s.Messages,
			chatagentclient.ChatMessage{Role: "user", Content: req.Message},
			chatagentclient.ChatMessage{Role: "assistant", Content: reply})
		for k, v := range f.extracted {
			if s.Fields == nil {
				s.Fields = map[string]any{}
			}
			s.Fields[k] = v
		}
		if f.capabilities != "" {
			if s.Fields == nil {
				s.Fields = map[string]any{}
			}
			s.Fields["capabilities"] = f.capabilities
		}
		out = map[string]any{"session": f.view(req.SessionID), "reply": reply, "source": "llm"}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeChatAgent) view(id string) chatagentclient.ChatSession {
	s := f.sessions[id]
	return chatagentclient.ChatSession{ID: id, Fields: s.Fields, Messages: s.Messages}
}

func (f *fakeChatAgent) session(id string) *fakeSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[id]
}

type oppTurnResponse struct {
	Reply    string `json:"reply"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
		Job     *struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Company string `json:"company"`
		} `json:"job"`
	} `json:"messages"`
	JobRefs []map[string]string `json:"job_refs"`
	Fields  map[string]any      `json:"fields"`
}

func listingBody(id, title, company, description, message string) string {
	b, _ := json.Marshal(map[string]any{
		"message": message,
		"context": "opportunity",
		"opportunity": map[string]any{
			"id": id, "slug": id + "-slug", "title": title, "issuing_entity": company,
			"location": "Nairobi, KE", "kind": "job", "description": description,
		},
	})
	return string(b)
}

func oppTurn(t *testing.T, h http.Handler, body string) oppTurnResponse {
	t.Helper()
	rec := chatPOST(t, h, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out oppTurnResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

const secondJobBody = "Own the analytics roadmap. SQL, dbt, Looker. Five years required."

func TestOpportunityChat_EngagingRecordsOneCompactReference(t *testing.T) {
	agent := newFakeChatAgent(t)
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{"extra_info":"CURRICULUM VITAE\nJane Doe\nEXPERIENCE\nAnalyst at Acme 2019-2024"}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	// The seeker viewed jobs 1 and 3 without writing: the server never hears
	// of them. They write while job 2 is open.
	out := oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Am I a fit?"))
	require.Equal(t, "Reply A", out.Reply)

	require.Len(t, agent.turns, 1)
	turn := agent.turns[0]
	require.Equal(t, "[Re job opp_2 | Data Analyst | Beta Ltd] Am I a fit?", turn.Message,
		"the turn records a compact reference: id, title, company")
	require.NotContains(t, turn.Message, secondJobBody)
	require.Empty(t, turn.Documents, "the listing is not stored session evidence")
	require.Empty(t, turn.Structured, "no listing fields merged into the session")
	require.Len(t, turn.ContextDocuments, 1, "the listing is this turn's ephemeral context")
	require.Contains(t, turn.ContextDocuments[0].Text, secondJobBody)

	require.Len(t, agent.creates, 1)
	require.Empty(t, agent.creates[0].Runtime, "no job pinned on the shared session")
	for _, d := range agent.creates[0].Documents {
		require.NotEqual(t, "listing", d.Kind)
	}
	sess := agent.session("sess_1")
	for _, d := range sess.Documents {
		require.NotContains(t, d.Text, secondJobBody, "nothing about the job is left in the session")
	}

	require.Len(t, out.Messages, 2)
	require.Equal(t, "Am I a fit?", out.Messages[0].Content, "the tag never reaches the chat bubble")
	require.NotNil(t, out.Messages[0].Job)
	require.Equal(t, "opp_2", out.Messages[0].Job.ID)
	require.Equal(t, []map[string]string{{"id": "opp_2", "slug": "", "title": "Data Analyst", "company": "Beta Ltd"}}, normalizeRefs(out.JobRefs))

	// Engaging the same job again keeps a single reference.
	out = oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Help me apply"))
	require.Equal(t, "Help me apply", agent.turns[1].Message, "no repeated reference for the same job")
	require.Len(t, out.JobRefs, 1)
	require.Len(t, out.Messages, 4)
	require.Nil(t, out.Messages[2].Job)

	// The draft keeps the intake transcript and the CV untouched.
	require.Equal(t, 2, store.setCalls)
	require.NotContains(t, string(store.setBody), secondJobBody)
	require.NotContains(t, string(store.setBody), "opp_2")
	require.Contains(t, string(store.setBody), "CURRICULUM VITAE")
}

func TestOpportunityChat_ListingNeverReplacesTheCV(t *testing.T) {
	agent := newFakeChatAgent(t)
	// The old agent folded the listing into capabilities.
	agent.capabilities = chatagentclient.ListingDocMarker + "\nTitle: Data Analyst\n\nDescription:\n" + secondJobBody
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{"extra_info":"CURRICULUM VITAE\nJane"}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	out := oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Am I a fit?"))
	require.Equal(t, "CURRICULUM VITAE\nJane", out.Fields["extra_info"])
	require.NotContains(t, string(store.setBody), chatagentclient.ListingDocMarker)
}

func TestOpportunityChat_PollutedPriorCVIsNotSeeded(t *testing.T) {
	agent := newFakeChatAgent(t)
	listing := chatagentclient.ListingDocMarker + "\nTitle: Old Job\n\nDescription:\nOld body text."
	raw, _ := json.Marshal(map[string]any{"step": 1, "fields": map[string]any{"extra_info": listing}})
	store := &fakeDraftStore{getResp: raw}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	body := `{"message":"hi","context":"opportunity","draft":{"extra_info":` + jsonQuote(listing) + `},` +
		`"opportunity":{"id":"opp_9","title":"Nurse","issuing_entity":"Clinic"}}`
	oppTurn(t, h, body)
	require.Len(t, agent.creates, 1)
	require.NotContains(t, agent.creates[0].SeedFields, "capabilities")
	for _, d := range agent.creates[0].Documents {
		require.NotContains(t, d.Text, "Old body text")
	}
}

func TestOpportunityChat_HistoryIsBounded(t *testing.T) {
	agent := newFakeChatAgent(t)
	sessions := v1.NewChatSessionStore()
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{
		Client: agent.client(), Drafts: &fakeDraftStore{}, Sessions: sessions,
	}))

	// 20 turns fill the session to 40 messages; the session is then retired.
	for i := 0; i < 20; i++ {
		oppTurn(t, h, listingBody("opp_1", "Engineer", "Acme", "Go.", "question"))
	}
	require.Len(t, agent.creates, 1)

	// The next turn opens a fresh session seeded with a bounded tail of the
	// client's thread, never the whole history.
	var history []map[string]any
	for i := 0; i < 80; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		history = append(history, map[string]any{"role": role, "content": strings.Repeat("h", 900)})
	}
	b, _ := json.Marshal(map[string]any{
		"message": "next", "context": "opportunity", "history": history,
		"opportunity": map[string]any{"id": "opp_1", "title": "Engineer", "issuing_entity": "Acme"},
	})
	out := oppTurn(t, h, string(b))
	require.Len(t, agent.creates, 2, "the full session was retired")
	require.Empty(t, agent.ended, "never ended on the request path")
	sessions.EndRetired(context.Background(), agent.client())
	require.Equal(t, []string{"sess_1"}, agent.ended, "the background loop ends the retired session")
	seed := agent.creates[1].SeedMessages
	require.LessOrEqual(t, len(seed), 12)
	total := 0
	for _, m := range seed {
		total += len(m.Content)
	}
	require.LessOrEqual(t, total, 6_000)
	require.LessOrEqual(t, len(out.Messages), 40)
}

func normalizeRefs(in []map[string]string) []map[string]string {
	out := make([]map[string]string, 0, len(in))
	for _, r := range in {
		out = append(out, map[string]string{"id": r["id"], "slug": r["slug"], "title": r["title"], "company": r["company"]})
	}
	return out
}

func TestOpportunityChat_CVUploadDoesNotEngageTheJob(t *testing.T) {
	agent := newFakeChatAgent(t)
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: &fakeDraftStore{}}))

	b, _ := json.Marshal(map[string]any{
		"message": "I've attached my CV", "context": "opportunity",
		"cv_text":     "CURRICULUM VITAE\nJane Doe\nEXPERIENCE\nAnalyst at Acme 2019-2024, SQL and dbt.",
		"cv_filename": "cv.txt",
		"opportunity": map[string]any{"id": "opp_2", "title": "Data Analyst", "issuing_entity": "Beta Ltd"},
	})
	out := oppTurn(t, h, string(b))
	require.Equal(t, "I've attached my CV", agent.turns[0].Message, "no job reference on a CV turn")
	require.Empty(t, out.JobRefs)

	// The next message about the job records the reference.
	oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Am I a fit?"))
	require.Equal(t, "[Re job opp_2 | Data Analyst | Beta Ltd] Am I a fit?", agent.turns[1].Message)
}

func TestPlacementChat_ResumesTheFullIntakeTranscript(t *testing.T) {
	agent := newFakeChatAgent(t)
	var msgs []map[string]string
	for i := range 60 {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, map[string]string{"role": role, "content": strings.Repeat("p", 500)})
	}
	raw, _ := json.Marshal(map[string]any{"step": 1, "fields": map[string]any{}, "messages": msgs})
	store := &fakeDraftStore{getResp: raw}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	rec := chatPOST(t, h, `{"message":"Analyst roles"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, agent.creates[0].SeedMessages, 60, "a new session must not truncate the persisted intake")
	var env struct {
		Messages []json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(store.setBody, &env))
	require.Len(t, env.Messages, 62)
}

// What the model lifts from a "Senior Accountant, Nairobi" listing.
var listingExtraction = map[string]any{
	"target_job_title":    "Senior Accountant",
	"experience_level":    "senior",
	"country":             "KE",
	"preferred_countries": []string{"KE"},
	"salary_min":          150000,
	"currency":            "KES",
	"work_modes":          []string{"onsite"},
}

const accountantBody = "Senior Accountant, Nairobi, Kenya. Onsite. KES 150,000 a month. CPA required."

func draftFields(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var env struct {
		Fields map[string]any `json:"fields"`
	}
	require.NoError(t, json.Unmarshal(raw, &env))
	return env.Fields
}

func TestOpportunityChat_AskingAboutAJobSavesNoPreferences(t *testing.T) {
	agent := newFakeChatAgent(t)
	agent.extracted = listingExtraction
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	out := oppTurn(t, h, listingBody("opp_7", "Senior Accountant", "Acme Nairobi", accountantBody, "am I a fit?"))
	for _, k := range []string{"target_job_title", "experience_level", "country", "preferred_countries",
		"salary_min", "currency", "work_modes"} {
		require.NotContains(t, out.Fields, k, "the listing is not the seeker's preference")
		require.NotContains(t, draftFields(t, store.setBody), k)
	}
}

func TestOpportunityChat_StatedPreferenceIsSaved(t *testing.T) {
	agent := newFakeChatAgent(t)
	agent.extracted = map[string]any{
		"work_modes":       []string{"remote"},
		"job_types":        []string{"remote"},
		"target_job_title": "Senior Accountant",
		"country":          "KE",
	}
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	out := oppTurn(t, h, listingBody("opp_7", "Senior Accountant", "Acme Nairobi", accountantBody, "I want remote roles"))
	saved := draftFields(t, store.setBody)
	require.Equal(t, []any{"remote"}, saved["work_modes"])
	require.Equal(t, []any{"Full-time"}, saved["job_types"], `"remote roles" is a stated job type`)
	require.NotContains(t, saved, "target_job_title")
	require.NotContains(t, saved, "country")
	require.Equal(t, []any{"remote"}, out.Fields["work_modes"])
}

func TestOpportunityChat_ConfirmActionSavesTheField(t *testing.T) {
	agent := newFakeChatAgent(t)
	agent.extracted = map[string]any{"target_job_title": "Senior Accountant", "country": "KE"}
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	b, _ := json.Marshal(map[string]any{
		"message": "Yes, use that", "context": "opportunity", "confirm_fields": []string{"target_job_title"},
		"opportunity": map[string]any{"id": "opp_7", "title": "Senior Accountant", "issuing_entity": "Acme"},
	})
	oppTurn(t, h, string(b))
	saved := draftFields(t, store.setBody)
	require.Equal(t, "Senior Accountant", saved["target_job_title"])
	require.NotContains(t, saved, "country", "only the confirmed field")
}

func TestOpportunityChat_PriorPreferencesSurvive(t *testing.T) {
	agent := newFakeChatAgent(t)
	agent.extracted = map[string]any{"target_job_title": "Senior Accountant", "preferred_countries": []string{"KE"}}
	store := &fakeDraftStore{getResp: []byte(`{"step":1,"fields":{"target_job_title":"Data Analyst","preferred_countries":["UG"]}}`)}
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: store}))

	oppTurn(t, h, listingBody("opp_7", "Senior Accountant", "Acme", accountantBody, "is the pay good?"))
	saved := draftFields(t, store.setBody)
	require.Equal(t, "Data Analyst", saved["target_job_title"])
	require.Equal(t, []any{"UG"}, saved["preferred_countries"])
}
