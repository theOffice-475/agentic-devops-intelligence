# Architecture Notes

## System Shape

The first release uses a modular monolith in Go, with a separate Python agent runtime and background workers. Deployments remain cloud-neutral and run as containerized workloads.

## Processing Model

```text
External Systems
  -> API Gateway / Webhooks
  -> Alert and Integration Services
  -> PostgreSQL and Event Outbox
  -> NATS JetStream
  -> Correlation, Agent Runtime, and Remediation Workers
  -> Notifications and Audit
```

## Initial Infrastructure

- PostgreSQL: business state, audit records, tenant metadata, and outbox
- Redis: cache, short-lived state, locks, and rate limiting
- NATS JetStream: durable event transport
- Object storage: logs, reports, transcripts, and raw payloads
- Kubernetes: self-hosted application and isolated job execution

## Core Boundaries

1. Alert ingestion and normalization
2. Incident lifecycle and timeline
3. Correlation and root-cause intelligence
4. Agent execution and tool access
5. Approval-gated remediation
6. Notifications and escalation
7. Audit, metrics, traces, and cost tracking

## Security Defaults

- Single-tenant deployment isolation
- Encrypted integration credentials
- RBAC at organization, project, and environment boundaries
- High-risk actions require explicit approval
- Immutable audit events
- Tool allowlists and secret redaction
- Idempotent workers and retry-safe operations

## Initial Intelligence Approach

The first investigation endpoint uses PostgreSQL full-text search for lexical
incident similarity and runbook/document retrieval. It correlates deployments
recorded for the same project and, when available, the incident's service.
Results are returned as investigation leads with supporting record IDs; timing
correlation is not represented as proof of causation. Embeddings and LLM-backed
summaries are intentionally deferred until model and data-governance choices
are established.
