export interface Organization {
  id: string
  name: string
  slug: string
}

export interface Project {
  id: string
  name: string
  slug: string
}

export interface Incident {
  id: string
  project_id: string
  service_id?: string
  title: string
  summary?: string
  severity: 'critical' | 'high' | 'medium' | 'low' | 'info'
  status: 'open' | 'acknowledged' | 'resolved'
  assignee_email?: string
  alert_count: number
  detected_at: string
  updated_at: string
  version: number
}

export interface ProjectDashboard {
  project_id: string
  open_incidents: number
  acknowledged_incidents: number
  resolved_in_last_24_hours: number
  open_alerts: number
  incidents_by_severity: Record<string, number>
  recent_incidents: Incident[]
}

export interface TimelineEvent {
  id: string
  actor_type: string
  actor_id?: string
  event_type: string
  message?: string
  data: unknown
  created_at: string
}

export interface Evidence {
  id: string
  incident_id: string
  evidence_type: string
  title: string
  content?: string
  source_uri?: string
  metadata: unknown
  created_at: string
}

export interface AgentHypothesis {
  title?: string
  explanation?: string
  confidence?: string
  evidence_ids?: string[]
  [key: string]: unknown
}

export interface TelemetryFinding {
  title?: string
  rule?: string
  anomaly_score?: number
  features?: Record<string, number>
  correlated_log_count?: number
  correlated_trace_count?: number
  correlated_logs?: unknown[]
  correlated_traces?: unknown[]
  evidence_id?: string
  [key: string]: unknown
}

export interface AgentReport {
  title?: string
  disclaimer?: string
  observations?: string[]
  telemetry_findings?: TelemetryFinding[]
  hypotheses?: AgentHypothesis[]
  source_ids?: string[]
  root_cause_conclusion?: string
  [key: string]: unknown
}

export interface AgentRun {
  id: string
  incident_id: string
  status: string
  max_steps: number
  timeout_seconds: number
  result?: AgentReport | null
  error?: string
  created_at: string
  updated_at: string
}

export interface AgentStep {
  id: string
  step_number: number
  tool_name: string
  status: string
  input: unknown
  output: unknown
  error?: string
  duration_ms: number
}

export interface AgentRunDetail {
  run: AgentRun
  steps: AgentStep[]
}

export interface RemediationAction {
  action_type: string
  target: string
  parameters?: unknown
}

export interface RemediationPlan {
  id: string
  incident_id: string
  title: string
  summary: string
  status: string
  actions: RemediationAction[]
  result?: unknown
  approval_note?: string
  created_at: string
  updated_at: string
}

export interface IncidentIntelligence {
  disclaimer: string
  method: string
  recent_deployments: unknown[]
  similar_incidents: unknown[]
  runbook_recommendations: unknown[]
  related_documents: unknown[]
  evidence: unknown[]
  root_cause_candidates: unknown[]
}

export interface Service {
  id: string
  name: string
  slug: string
}
