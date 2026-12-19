package incidents

import "time"

const (
	StatusOpen         = "open"
	StatusAcknowledged = "acknowledged"
	StatusResolved     = "resolved"
)

var validSeverities = map[string]bool{
	"critical": true,
	"high":     true,
	"medium":   true,
	"low":      true,
	"info":     true,
}

type Incident struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"project_id"`
	ServiceID      string     `json:"service_id,omitempty"`
	Title          string     `json:"title"`
	Summary        string     `json:"summary,omitempty"`
	Severity       string     `json:"severity"`
	Status         string     `json:"status"`
	AssigneeEmail  string     `json:"assignee_email,omitempty"`
	AlertCount     int64      `json:"alert_count"`
	DetectedAt     time.Time  `json:"detected_at"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
	Version        int64      `json:"version"`
}

func ValidSeverity(severity string) bool {
	return validSeverities[severity]
}

func ValidStatus(status string) bool {
	return status == StatusOpen || status == StatusAcknowledged || status == StatusResolved
}

func CanTransition(from, to string) bool {
	switch from {
	case StatusOpen:
		return to == StatusAcknowledged || to == StatusResolved
	case StatusAcknowledged:
		return to == StatusOpen || to == StatusResolved
	case StatusResolved:
		return to == StatusOpen
	default:
		return false
	}
}
