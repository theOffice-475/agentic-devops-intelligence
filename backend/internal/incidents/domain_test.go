package incidents

import "testing"

func TestCanTransition(t *testing.T) {
	tests := []struct {
		from string
		to   string
		want bool
	}{
		{from: StatusOpen, to: StatusAcknowledged, want: true},
		{from: StatusOpen, to: StatusResolved, want: true},
		{from: StatusAcknowledged, to: StatusOpen, want: true},
		{from: StatusAcknowledged, to: StatusResolved, want: true},
		{from: StatusResolved, to: StatusOpen, want: true},
		{from: StatusResolved, to: StatusAcknowledged, want: false},
		{from: StatusOpen, to: StatusOpen, want: false},
	}

	for _, test := range tests {
		if got := CanTransition(test.from, test.to); got != test.want {
			t.Errorf("CanTransition(%q, %q) = %v, want %v", test.from, test.to, got, test.want)
		}
	}
}

func TestValidSeverity(t *testing.T) {
	for _, severity := range []string{"critical", "high", "medium", "low", "info"} {
		if !ValidSeverity(severity) {
			t.Errorf("ValidSeverity(%q) = false", severity)
		}
	}
	if ValidSeverity("urgent") {
		t.Error("ValidSeverity(\"urgent\") = true, want false")
	}
}
