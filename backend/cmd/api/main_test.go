package main

import "testing"

func TestEnvFallsBack(t *testing.T) {
	t.Setenv("PROJECT_ONE_TEST_VALUE", "")
	if got := env("PROJECT_ONE_TEST_VALUE", "fallback"); got != "fallback" {
		t.Fatalf("env() = %q, want fallback", got)
	}
}

func TestEnvReturnsConfiguredValue(t *testing.T) {
	t.Setenv("PROJECT_ONE_TEST_VALUE", "configured")
	if got := env("PROJECT_ONE_TEST_VALUE", "fallback"); got != "configured" {
		t.Fatalf("env() = %q, want configured", got)
	}
}

func TestRolePermissions(t *testing.T) {
	tests := []struct {
		role   string
		action string
		want   bool
	}{
		{role: "owner", action: "delete", want: true},
		{role: "admin", action: "manage_members", want: true},
		{role: "operator", action: "create", want: true},
		{role: "operator", action: "delete", want: false},
		{role: "viewer", action: "read", want: true},
		{role: "viewer", action: "update", want: false},
	}

	for _, test := range tests {
		if got := canRole(test.role, test.action); got != test.want {
			t.Errorf("canRole(%q, %q) = %v, want %v", test.role, test.action, got, test.want)
		}
	}
}

func TestValidIdentifier(t *testing.T) {
	tests := []struct {
		value string
		want  bool
	}{
		{value: "service-a", want: true},
		{value: "prometheus.prod", want: true},
		{value: "bad/value", want: false},
		{value: ".leading-dot", want: false},
		{value: "", want: false},
	}
	for _, test := range tests {
		if got := validIdentifier(test.value); got != test.want {
			t.Errorf("validIdentifier(%q) = %v, want %v", test.value, got, test.want)
		}
	}
}
