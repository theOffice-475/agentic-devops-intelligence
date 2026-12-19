package main

import (
	"encoding/json"
	"testing"
)

func TestValidateRemediationActions(t *testing.T) {
	valid := []remediationAction{{
		ActionType: "rollback_deployment",
		Target:     "api",
		Parameters: json.RawMessage(`{"deployment":"2026-12-17"}`),
	}}
	if err := validateRemediationActions(valid); err != nil {
		t.Fatalf("valid actions rejected: %v", err)
	}

	invalid := []remediationAction{{
		ActionType: "shell",
		Target:     "api",
		Parameters: json.RawMessage(`{}`),
	}}
	if err := validateRemediationActions(invalid); err == nil {
		t.Fatal("unregistered action type was accepted")
	}
}

func TestValidateRemediationActionCount(t *testing.T) {
	actions := make([]remediationAction, 11)
	for i := range actions {
		actions[i] = remediationAction{
			ActionType: "scale_service",
			Target:     "api",
			Parameters: json.RawMessage(`{}`),
		}
	}
	if err := validateRemediationActions(actions); err == nil {
		t.Fatal("more than 10 remediation actions was accepted")
	}
}
