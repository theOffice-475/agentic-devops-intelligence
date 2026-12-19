package alerts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var validSeverities = map[string]bool{
	"critical": true,
	"high":     true,
	"medium":   true,
	"low":      true,
	"info":     true,
}

type Incoming struct {
	ExternalID  string          `json:"external_id,omitempty"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	Severity    string          `json:"severity"`
	Title       string          `json:"title"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	ObservedAt  *time.Time      `json:"observed_at,omitempty"`
}

type Normalized struct {
	ExternalID  *string
	Fingerprint *string
	Severity    string
	Title       string
	Payload     json.RawMessage
	ObservedAt  time.Time
}

func Normalize(source string, input Incoming, now time.Time) (Normalized, error) {
	source = strings.TrimSpace(source)
	title := strings.TrimSpace(input.Title)
	severity := strings.ToLower(strings.TrimSpace(input.Severity))
	if source == "" {
		return Normalized{}, errors.New("source is required")
	}
	if title == "" {
		return Normalized{}, errors.New("title is required")
	}
	if !validSeverities[severity] {
		return Normalized{}, errors.New("severity must be critical, high, medium, low, or info")
	}

	payload := input.Payload
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	if !json.Valid(payload) {
		return Normalized{}, errors.New("payload must be valid JSON")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, payload); err != nil {
		return Normalized{}, fmt.Errorf("normalize payload: %w", err)
	}
	payload = compact.Bytes()

	externalID := strings.TrimSpace(input.ExternalID)
	fingerprint := strings.TrimSpace(input.Fingerprint)
	if len(externalID) > 512 || len(fingerprint) > 512 {
		return Normalized{}, errors.New("external_id and fingerprint must be at most 512 characters")
	}
	if externalID == "" && fingerprint == "" {
		sum := sha256.Sum256(append([]byte(source+"\x00"+title+"\x00"+severity+"\x00"), payload...))
		fingerprint = hex.EncodeToString(sum[:])
	}

	observedAt := now.UTC()
	if input.ObservedAt != nil {
		observedAt = input.ObservedAt.UTC()
	}

	result := Normalized{
		Severity:   severity,
		Title:      title,
		Payload:    payload,
		ObservedAt: observedAt,
	}
	if externalID != "" {
		result.ExternalID = &externalID
	}
	if fingerprint != "" && externalID == "" {
		result.Fingerprint = &fingerprint
	}
	return result, nil
}
