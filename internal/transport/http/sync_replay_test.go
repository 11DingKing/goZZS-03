package http

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/reserve/patrol-dispatch/internal/domain"
)

func cacheEntry(t *testing.T, router http.Handler, key string, payload []byte, reportedAt time.Time) domain.SyncEntry {
	t.Helper()
	w := doRequest(t, router, "POST", "/api/v1/sync/cache", map[string]any{
		"idempotency_key": key,
		"payload":         payload,
		"reported_at":     reportedAt.Format(time.RFC3339Nano),
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("cache report %s: expected 201, got %d: %s", key, w.Code, w.Body.String())
	}
	var entry domain.SyncEntry
	if err := json.NewDecoder(w.Body).Decode(&entry); err != nil {
		t.Fatalf("decode cached entry %s: %v", key, err)
	}
	return entry
}

func getEntry(t *testing.T, router http.Handler, id string) domain.SyncEntry {
	t.Helper()
	w := doRequest(t, router, "GET", "/api/v1/sync/"+id, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get sync entry %s: expected 200, got %d: %s", id, w.Code, w.Body.String())
	}
	var entry domain.SyncEntry
	if err := json.NewDecoder(w.Body).Decode(&entry); err != nil {
		t.Fatalf("decode sync entry %s: %v", id, err)
	}
	return entry
}

func replay(t *testing.T, router http.Handler) map[string]int {
	t.Helper()
	w := doRequest(t, router, "POST", "/api/v1/sync/replay", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("replay: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var result map[string]int
	if err := json.NewDecoder(w.Body).Decode(&result); err != nil {
		t.Fatalf("decode replay result: %v", err)
	}
	return result
}

func validIncidentPayload(t *testing.T, key string, reportedAt time.Time) []byte {
	t.Helper()
	payload, err := json.Marshal(domain.Incident{
		Type:           domain.IncidentTypePoaching,
		Location:       &domain.Location{Lat: 30.4, Lng: 120.7},
		Images:         []string{"evidence.jpg"},
		Priority:       domain.PriorityMedium,
		IdempotencyKey: key,
		ReportedAt:     reportedAt,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return payload
}

// TestHTTP_ReplayKeepsUnprocessableReportInTheQueue covers the offline replay
// pipeline for a cached report the backend cannot turn into an incident. Such
// a report must be counted as failed, keep its error message, and must not be
// reported back as uploaded.
func TestHTTP_ReplayKeepsUnprocessableReportInTheQueue(t *testing.T) {
	h, _ := setupHandler(t)
	router := h.NewRouter()

	// A report cached without any location can never be accepted.
	badPayload := validIncidentPayload(t, "no-location", time.Now())
	var incident map[string]any
	if err := json.Unmarshal(badPayload, &incident); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	delete(incident, "location")
	badPayload, _ = json.Marshal(incident)

	entry := cacheEntry(t, router, "no-location", badPayload, time.Now())

	result := replay(t, router)
	if result["uploaded"] != 0 {
		t.Fatalf("uploaded = %d, want 0: %v", result["uploaded"], result)
	}
	if result["failed"] != 1 {
		t.Fatalf("failed = %d, want 1: %v", result["failed"], result)
	}

	got := getEntry(t, router, entry.ID)
	if got.Status == domain.SyncUploaded {
		t.Fatalf("status = %s, an unprocessable report must not be marked uploaded", got.Status)
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", got.Attempts)
	}
	if got.LastError == "" {
		t.Fatal("last_error is empty, the replay failure reason must be retained")
	}
	if got.UploadedAt != nil {
		t.Fatalf("uploaded_at = %v, want nil", got.UploadedAt)
	}
}

// TestHTTP_ReplayCountsMixedBatchPerEntry covers a batch that mixes a report
// the backend accepts with one it rejects. Each cached report must be counted
// exactly once, in exactly one bucket.
func TestHTTP_ReplayCountsMixedBatchPerEntry(t *testing.T) {
	h, _ := setupHandler(t)
	router := h.NewRouter()

	base := time.Now().Add(-time.Hour)
	good := cacheEntry(t, router, "good-1", validIncidentPayload(t, "good-1", base), base)
	bad := cacheEntry(t, router, "bad-1", []byte("not-json-at-all"), base.Add(time.Minute))

	result := replay(t, router)
	if result["uploaded"] != 1 {
		t.Fatalf("uploaded = %d, want 1: %v", result["uploaded"], result)
	}
	if result["failed"] != 1 {
		t.Fatalf("failed = %d, want 1: %v", result["failed"], result)
	}
	if total := result["uploaded"] + result["failed"] + result["skipped"]; total != 2 {
		t.Fatalf("uploaded+failed+skipped = %d, want 2 for a two entry batch: %v", total, result)
	}

	if got := getEntry(t, router, good.ID); got.Status != domain.SyncUploaded {
		t.Fatalf("accepted report status = %s, want %s", got.Status, domain.SyncUploaded)
	}
	if got := getEntry(t, router, bad.ID); got.Status == domain.SyncUploaded {
		t.Fatalf("rejected report status = %s, must not be marked uploaded", got.Status)
	}
}

// TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts covers the retry budget:
// a report that keeps failing stays in the queue and its attempt counter keeps
// growing until the configured maximum is reached.
func TestHTTP_ReplayRetriesFailedReportUntilMaxAttempts(t *testing.T) {
	h, _ := setupHandler(t)
	router := h.NewRouter()

	entry := cacheEntry(t, router, "always-bad", []byte("{broken"), time.Now())

	for i := 1; i <= 3; i++ {
		result := replay(t, router)
		if result["uploaded"] != 0 {
			t.Fatalf("pass %d: uploaded = %d, want 0: %v", i, result["uploaded"], result)
		}
		got := getEntry(t, router, entry.ID)
		if got.Status == domain.SyncUploaded {
			t.Fatalf("pass %d: status = %s, must not be marked uploaded", i, got.Status)
		}
		if got.Attempts != i {
			t.Fatalf("pass %d: attempts = %d, want %d", i, got.Attempts, i)
		}
	}
}
