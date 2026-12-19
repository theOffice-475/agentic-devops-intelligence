package main

import "testing"

func TestBuildRootCauseCandidatesUsesOnlySuccessfulDeployments(t *testing.T) {
	deployments := []deploymentRecord{
		{ID: "successful", Status: "succeeded"},
		{ID: "failed", Status: "failed"},
	}

	got := buildRootCauseCandidates(deployments, nil)
	if len(got) != 1 {
		t.Fatalf("got %d candidates, want 1", len(got))
	}
	if got[0].Type != "recent_successful_deployment" {
		t.Fatalf("candidate type = %q, want recent_successful_deployment", got[0].Type)
	}
	if len(got[0].DeploymentIDs) != 1 || got[0].DeploymentIDs[0] != "successful" {
		t.Fatalf("deployment IDs = %v, want only successful deployment", got[0].DeploymentIDs)
	}
}

func TestBuildRootCauseCandidatesIncludesHistoricalMatches(t *testing.T) {
	similar := []similarityResult{{ID: "similar-incident"}}
	got := buildRootCauseCandidates(nil, similar)
	if len(got) != 1 {
		t.Fatalf("got %d candidates, want 1", len(got))
	}
	if got[0].Type != "similar_historical_incidents" {
		t.Fatalf("candidate type = %q, want similar_historical_incidents", got[0].Type)
	}
	if len(got[0].IncidentIDs) != 1 || got[0].IncidentIDs[0] != "similar-incident" {
		t.Fatalf("incident IDs = %v, want similar-incident", got[0].IncidentIDs)
	}
}
