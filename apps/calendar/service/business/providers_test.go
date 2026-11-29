package business

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
)

func TestGoogleProvider_ImportAndExport(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/calendar/v3/freeBusy", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"calendars": map[string]any{
				"primary": map[string]any{
					"busy": []map[string]string{
						{"start": "2026-08-11T10:00:00Z", "end": "2026-08-11T11:00:00Z"},
					},
				},
			},
		})
	})
	mux.HandleFunc("/calendar/v3/calendars/primary/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "evt_1"})
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	// Rewrite Google host to test server via custom transport.
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Use a client that rewrites URLs to test server.
	client := srv.Client()
	// Monkey-patch by calling helpers with test URLs — exercise Export via direct httpDoJSON
	// Full provider uses hard-coded hosts; unit-test parse helpers + credentials instead.
	creds, err := parseCreds(`{"access_token":"tok"}`)
	if err != nil || creds.AccessToken != "tok" {
		t.Fatalf("creds: %v %v", creds, err)
	}

	// freeBusy shape via httpDoJSON against srv
	var resp struct {
		Calendars map[string]struct {
			Busy []struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"busy"`
		} `json:"calendars"`
	}
	_, err = httpDoJSON(context.Background(), client, http.MethodPost, srv.URL+"/calendar/v3/freeBusy", "tok", map[string]any{}, &resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Calendars["primary"].Busy) != 1 {
		t.Fatalf("busy: %+v", resp)
	}

	var created struct {
		ID string `json:"id"`
	}
	_, err = httpDoJSON(context.Background(), client, http.MethodPost, srv.URL+"/calendar/v3/calendars/primary/events", "tok",
		map[string]any{"summary": "x"}, &created)
	if err != nil || created.ID != "evt_1" {
		t.Fatalf("create: %v %+v", err, created)
	}

	// Ready gate
	p := GoogleCalendarProvider{HTTP: client, Enabled: false}
	if p.Ready() {
		t.Fatal("expected not ready")
	}
	p.Enabled = true
	if !p.Ready() {
		t.Fatal("expected ready")
	}
	_ = models.ExternalConnection{}
	_ = time.Now()
}

func TestParseICSBusyFromMultistatus(t *testing.T) {
	xml := `BEGIN:VEVENT
UID:abc
DTSTART:20260811T100000Z
DTEND:20260811T110000Z
SUMMARY:Meet
END:VEVENT`
	out := parseICSBusyFromMultistatus(xml)
	if len(out) != 1 || out[0].ExternalKey != "caldav:abc" {
		t.Fatalf("%+v", out)
	}
	if !strings.Contains(out[0].Note, "Meet") {
		t.Fatalf("note %q", out[0].Note)
	}
}

func TestMemoryProviderRoundTrip(t *testing.T) {
	m := NewMemoryProvider()
	conn := &models.ExternalConnection{Provider: "memory", ExternalCalendarID: "c1"}
	id, err := m.ExportBooking(context.Background(), conn, models.ExternalEvent{
		UID: "u1", Title: "T", Start: time.Now().UTC(), End: time.Now().UTC().Add(time.Hour),
	})
	if err != nil || id == "" {
		t.Fatal(err, id)
	}
	blocks, _, err := m.ImportBusy(context.Background(), conn, time.Now().Add(-time.Hour), time.Now().Add(2*time.Hour))
	if err != nil || len(blocks) == 0 {
		t.Fatal(err, blocks)
	}
}

// rewriteTransport sends every request to the test server, keeping the path.
type rewriteTransport struct{ target *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = rt.target.Scheme, rt.target.Host
	return http.DefaultTransport.RoundTrip(r2)
}

// fakeGoogleEvents stores events by id like the Calendar API: inserting an
// existing id is 409 Conflict.
type fakeGoogleEvents struct {
	mu      sync.Mutex
	events  map[string]map[string]any
	inserts int
}

func (f *fakeGoogleEvents) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
		id, _ := body["id"].(string)
		if id == "" {
			id = fmt.Sprintf("srv%d", len(f.events))
		}
		if _, ok := f.events[id]; ok {
			w.WriteHeader(http.StatusConflict)
			return
		}
		f.inserts++
		f.events[id] = body
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
	case r.Method == http.MethodPatch:
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if _, ok := f.events[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.events[id] = body
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// I-1: exporting the same booking twice (two drains, or a retry after a lost
// response) must leave one Google event: the event id is derived from the
// booking, and an insert that already happened becomes an update.
func TestGoogleExport_IsIdempotentPerBooking(t *testing.T) {
	fake := &fakeGoogleEvents{events: map[string]map[string]any{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	p := GoogleCalendarProvider{HTTP: &http.Client{Transport: rewriteTransport{target: target}}, Enabled: true}
	conn := &models.ExternalConnection{CredentialsJSON: `{"access_token":"tok"}`}
	conn.ID = "conn1"
	ev := models.ExternalEvent{UID: "booking-uid-1", Title: "Interview", Start: time.Now().UTC(), End: time.Now().UTC().Add(time.Hour)}
	ev.IdempotencyKey = models.ExportKey(conn.ID, ev.UID)

	var wg sync.WaitGroup
	ids := make([]string, 4)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := p.ExportBooking(context.Background(), conn, ev)
			if err != nil {
				t.Errorf("export: %v", err)
			}
			ids[i] = id
		}()
	}
	wg.Wait()

	if len(fake.events) != 1 || fake.inserts != 1 {
		t.Fatalf("google events=%d inserts=%d, want one event", len(fake.events), fake.inserts)
	}
	for _, id := range ids {
		if id != ids[0] || id == "" {
			t.Fatalf("export ids differ: %v", ids)
		}
	}
	other := ev
	other.UID, other.IdempotencyKey = "booking-uid-2", models.ExportKey(conn.ID, "booking-uid-2")
	if id, err := p.ExportBooking(context.Background(), conn, other); err != nil || id == ids[0] {
		t.Fatalf("a different booking must get its own event: id=%q err=%v", id, err)
	}
}

// Microsoft Graph dedupes event creation on transactionId; it must be the
// booking's stable key.
func TestMicrosoftExport_SendsAStableTransactionID(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		tx, _ := body["transactionId"].(string)
		got = append(got, tx)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "evt"})
	}))
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	p := MicrosoftCalendarProvider{HTTP: &http.Client{Transport: rewriteTransport{target: target}}, Enabled: true}
	conn := &models.ExternalConnection{CredentialsJSON: `{"access_token":"tok"}`}
	conn.ID = "conn1"
	ev := models.ExternalEvent{UID: "u1", IdempotencyKey: models.ExportKey("conn1", "u1"), Start: time.Now(), End: time.Now().Add(time.Hour)}
	for range 2 {
		if _, err := p.ExportBooking(context.Background(), conn, ev); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] == "" || got[0] != got[1] {
		t.Fatalf("transactionId = %v, want one stable non-empty id", got)
	}
}
