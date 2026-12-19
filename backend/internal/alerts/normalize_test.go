package alerts

import (
	"encoding/json"
	"testing"
	"time"
)

func TestNormalizeDefaultsAndDeduplicatesStablePayload(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	input := Incoming{
		Severity: " HIGH ",
		Title:    "  Database latency  ",
		Payload:  json.RawMessage(`{ "service": "db" }`),
	}

	first, err := Normalize("prometheus", input, now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Normalize("prometheus", input, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint == nil || second.Fingerprint == nil || *first.Fingerprint != *second.Fingerprint {
		t.Fatal("expected same stable fingerprint for repeated payload")
	}
	if first.ObservedAt != now {
		t.Fatalf("ObservedAt = %v, want %v", first.ObservedAt, now)
	}
	if first.Severity != "high" || first.Title != "Database latency" {
		t.Fatalf("unexpected normalized alert: %#v", first)
	}
}

func TestNormalizeUsesExternalIDForDeduplication(t *testing.T) {
	result, err := Normalize("generic", Incoming{
		ExternalID: "event-42",
		Severity:   "critical",
		Title:      "Service unavailable",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if result.ExternalID == nil || *result.ExternalID != "event-42" {
		t.Fatalf("ExternalID = %v, want event-42", result.ExternalID)
	}
	if result.Fingerprint != nil {
		t.Fatalf("Fingerprint = %v, want nil when external ID is supplied", result.Fingerprint)
	}
}

func TestNormalizeRejectsInvalidSeverityAndPayload(t *testing.T) {
	tests := []Incoming{
		{Severity: "urgent", Title: "Something happened"},
		{Severity: "high", Title: "Something happened", Payload: json.RawMessage(`{`)},
	}
	for _, input := range tests {
		if _, err := Normalize("generic", input, time.Now()); err == nil {
			t.Errorf("Normalize(%#v) succeeded, want validation error", input)
		}
	}
}
