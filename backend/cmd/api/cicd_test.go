package main

import "testing"

func TestValidPipelineStatus(t *testing.T) {
	for _, status := range []string{"queued", "running", "succeeded", "failed", "cancelled"} {
		if !validPipelineStatus(status) {
			t.Fatalf("valid pipeline status %q rejected", status)
		}
	}
	if validPipelineStatus("unknown") {
		t.Fatal("unknown pipeline status accepted")
	}
}
