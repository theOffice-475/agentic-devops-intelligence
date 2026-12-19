# Project One

Agentic DevOps and Incident Intelligence Platform.

[![CI](https://github.com/theOffice-475/agentic-devops-intelligence/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/theOffice-475/agentic-devops-intelligence/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

Source: [github.com/theOffice-475/agentic-devops-intelligence](https://github.com/theOffice-475/agentic-devops-intelligence).
This is an actively developed self-hosted project, not a production SaaS
offering. The default Kubernetes package is a single-node demo profile;
review the security and operational limitations before exposing it publicly.

## Initial Direction

- Deployment: self-hosted first, SaaS-compatible architecture
- Primary use case: incident management, with remediation and CI/CD intelligence
- Cloud model: cloud-neutral and Kubernetes-first
- Tenant model: single-tenant deployment initially
- Backend: Go API and worker processes plus a Python AI runtime
- Event volume target: large production-scale workloads
- Core infrastructure: PostgreSQL, Redis, NATS JetStream, object storage, and Kubernetes

## Initial Structure

```text
project_one/
  backend/       Go API and worker services
  ai-runtime/    Python agent runtime and tools
  web/           Web application
  deploy/        Compose, Kubernetes operators, and backup jobs
  docs/          Architecture and operational documentation
  tests/         Integration and end-to-end tests
```

The project is being implemented milestone by milestone. The local API foundation, generic alert ingestion, incident lifecycle, and initial incident-intelligence workflows are in place.

## Local Development

Prerequisites:

- Go 1.23 or later
- Python 3.12 or later
- Docker with Compose

Start the local stack:

```bash
make compose-up
```

Useful endpoints after startup:

- Incident console: `http://localhost:5173`
- Grafana: `http://localhost:3000`
- API liveness: `GET http://localhost:8080/health/live`
- API readiness: `GET http://localhost:8080/health/ready`
- AI runtime liveness: `GET http://localhost:8081/health/live`
- NATS monitoring: `http://localhost:8222/`

The incident console connects to the API with a bearer token entered in the
browser. It keeps that token in the current tab's session storage and loads
organizations/projects available to that token. Select a project to view its
incident summary and queue. Open an incident to inspect its timeline, telemetry
evidence, investigation report, and remediation plans; status changes,
investigation requests, and approval-gated dry-runs are available from the
console. Remediation remains simulation-only and does not change infrastructure.
For local development without rebuilding Compose, run `make web-dev`; Vite
proxies `/v1` requests to the local API.

Run the unit tests, frontend lint, and production build:

```bash
python3.12 -m pip install -e './ai-runtime[dev]' -r demo-services/requirements.txt
make test
```

Run the end-to-end integration smoke against a local, disposable Compose stack.
It creates sample orders and a telemetry-driven test incident, so do not run it
against a Compose database whose records you need to preserve:

```bash
docker compose -f deploy/compose/docker-compose.yml up --build -d
make test-integration
```

Run the bounded local readiness load check while the API is running. It only
accepts loopback URLs, uses at most four workers, and runs for at most 30 seconds:

```bash
make test-load
```

GitHub Actions runs backend, Python, web, deployment-render, and isolated
Compose integration checks on pushes and pull requests. The integration job
cleans up its uniquely named Compose project and volumes after each run.
Cluster deployment remains an operator-controlled step: a registry and
cluster-specific credentials/context must be configured before enabling CD.

## Kubernetes Self-Hosted Deployment

The Kustomize package in `deploy` deploys the web console, Go API and worker,
Python AI runtime, sample order/payment services, PostgreSQL, Redis, NATS,
Kafka, the telemetry detection pipeline, OpenTelemetry Collector, Prometheus,
Loki, Tempo, and Grafana. It is a self-hosted starter configuration, not a
highly available production profile. Stateful services use persistent volume
claims; the cluster must provide a default StorageClass. Kafka is intentionally
single-node and uses a recreate rollout strategy for its exclusive data volume;
do not increase its replica count without configuring a multi-broker cluster.

Build images into the local Docker image store (for Docker Desktop Kubernetes),
create the namespace and credentials, then apply the package:

```bash
make k8s-build
kubectl apply -f deploy/kubernetes/namespace.yaml
POSTGRES_PASSWORD="$(openssl rand -hex 24)"
ADMIN_API_TOKEN="$(openssl rand -hex 32)"
AGENT_RUNTIME_TOKEN="$(openssl rand -hex 32)"
GRAFANA_ADMIN_PASSWORD="$(openssl rand -hex 24)"
umask 077
SECRET_FILE="$(mktemp)"
trap 'rm -f "$SECRET_FILE"' EXIT
printf 'postgres-password=%s\ndatabase-url=postgres://project:%s@postgres:5432/project_one?sslmode=disable\nadmin-api-token=%s\nagent-runtime-token=%s\ngrafana-admin-password=%s\n' \
  "$POSTGRES_PASSWORD" "$POSTGRES_PASSWORD" "$ADMIN_API_TOKEN" "$AGENT_RUNTIME_TOKEN" "$GRAFANA_ADMIN_PASSWORD" \
  > "$SECRET_FILE"
kubectl create secret generic project-one-secrets -n project-one \
  --from-env-file="$SECRET_FILE" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -k deploy
kubectl -n project-one port-forward svc/api 8080:8080
printf 'Grafana admin login: admin / %s\n' "$GRAFANA_ADMIN_PASSWORD"
```

The command generates distinct credentials and prints the Grafana password for
you to store securely. For a remote cluster, push the application images to a
registry and update their image references before applying. Check rollout status with
`kubectl -n project-one get pods` and API readiness at
`http://localhost:8080/health/ready`. To open the UI, port-forward the web
service with `kubectl -n project-one port-forward svc/web 5173:80`; to open
Grafana, use `kubectl -n project-one port-forward svc/grafana 3000:3000` and
sign in as `admin` with `$GRAFANA_ADMIN_PASSWORD`. To try the sample store,
port-forward its service using the command in the Sample Store section below.
Render the complete package without a cluster using `make k8s-render`. Print
and store the generated Grafana password securely before closing the shell.
Use `$ADMIN_API_TOKEN` as the bearer token in the incident console.

### Public GHCR image deployment

The CI workflow publishes the four application images to GHCR after passing
all checks on `main` and version tags. Configure the package visibility in
GitHub Packages as public if cluster nodes should pull without image pull
credentials. It also publishes a small PostgreSQL backup image. The
`deploy/ghcr` overlay uses those images, External Secrets Operator,
ingress-nginx, and cert-manager. It is an opt-in deployment template, not a
high-availability production profile.

Before applying the overlay:

1. Install External Secrets Operator and configure a `ClusterSecretStore` named
   `project-one-store`. Add the five referenced values under the
   `project-one/` remote keys shown in `deploy/ghcr/external-secret.yaml`, and
   the two backup credentials shown in `deploy/ghcr/backup.yaml`.
2. Install ingress-nginx and cert-manager. Configure a `ClusterIssuer` named
   `letsencrypt-prod`.
3. Replace `project-one.example.com` in `deploy/ghcr/ingress.yaml` with a
   hostname you control and point its DNS to the ingress controller.
4. Configure the S3-compatible endpoint, bucket, and region in
   `deploy/ghcr/backup.yaml`. Grant the backup identity write access only to
   the backup prefix and configure bucket-side encryption and a lifecycle
   retention policy. The CronJob runs daily at 02:15 UTC.
5. Confirm GHCR package visibility and set up image pull credentials if the
   packages are private.
6. Render and review the resources, then apply:

   ```bash
   make k8s-render-ghcr
   make k8s-render-ghcr | kubectl apply -f -
   ```

The backup job uploads a PostgreSQL custom-format dump to object storage. Test
both upload and restore using a disposable database before relying on it.
Restore is destructive to the target database; never run it against production
without a reviewed recovery plan.

The overlay still uses the base single-replica PostgreSQL and Kafka resources.
The backup CronJob is included, but this profile does not provide HA or live
infrastructure remediation. Do not describe it as production-ready until
HA, backups, TLS, and secret sync are configured and tested in your cluster.

### HA PostgreSQL and Kafka profile

For a new multi-node self-hosted cluster, `deploy/ha` replaces the demo PostgreSQL
StatefulSet and Kafka Deployment with a three-instance
[CloudNativePG](https://cloudnative-pg.io/documentation/) cluster and a
three-controller/three-broker [Strimzi](https://strimzi.io/documentation/)
Kafka cluster. This is a separate profile; it is not suitable for the current
single-node Docker Desktop cluster. Plan for at least three schedulable worker
nodes, persistent storage, and sufficient capacity for six Kafka pods and
three PostgreSQL instances.

This profile is not an in-place migration for an existing single-node install.
The Kustomize render omits the old StatefulSet and Deployment, but `kubectl
apply` does not automatically delete objects removed from a previous manifest.
Back up and migrate existing data separately, then retire the old workloads
only after validating the restored cluster.

Install the CloudNativePG and Strimzi operators first, plus the same
External Secrets Operator, ingress-nginx, and cert-manager prerequisites from
the GHCR section. Configure the `ClusterSecretStore` values so
`project-one/database-url` connects to `postgres-rw:5432` and the
`project-one/postgres-username` and `project-one/postgres-password` values
match the CNPG bootstrap user. Review storage sizes and resource requests for
your cluster. Then render and inspect the manifests before applying:

```bash
make k8s-render-ha
make k8s-render-ha | kubectl apply -f -
kubectl -n project-one get pods
kubectl -n project-one get clusters.postgresql.cnpg.io,kafkas.kafka.strimzi.io
```

The HA profile preserves the `kafka:9092` in-cluster address through a
Kubernetes ExternalName alias. Kafka topics use three replicas and a minimum
in-sync replica count of two. Redis and NATS are still single replicas, and
the backup job still requires an external S3-compatible endpoint, credentials,
bucket encryption, lifecycle retention, and a tested restore. Live
infrastructure remediation is deliberately not included in this release;
remediation remains approval-gated and dry-run only.

To try the sample store in Kubernetes, port-forward the order service with
`kubectl -n project-one port-forward svc/order-service 8082:8082`, then use the
same `POST /orders` example from the Sample Store section below. The order
service calls the in-cluster payment service; payments are simulated and no
real payment method is charged. OpenTelemetry metrics, traces, and logs flow
through the in-cluster collector to Prometheus, Tempo, and Loki. Grafana is
provisioned with the Sample Store dashboard. Kafka detectors publish
threshold-based and Isolation Forest results to incidents asynchronously.

## Protected API Example

The Compose stack uses `project-one-dev-token` as the local bootstrap admin token:

```bash
curl -H "Authorization: Bearer project-one-dev-token" \
  -H "Content-Type: application/json" \
  -d '{"name":"Operations","slug":"operations"}' \
  http://localhost:8080/v1/organizations
```

The worker and AI runtime use `project-one-agent-dev-token` for local
service-to-service authentication. Override both local values through `.env`
before exposing the stack outside a development machine.

Create a project and a generic webhook integration through the API. Save the
returned webhook token: it is shown only once.

```bash
export API_TOKEN=project-one-dev-token
export ORG_ID="$(curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Operations","slug":"operations"}' \
  http://localhost:8080/v1/organizations | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
export PROJECT_ID="$(curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Production","slug":"production"}' \
  "http://localhost:8080/v1/organizations/$ORG_ID/projects" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"provider":"generic","name":"Generic webhook"}' \
  "http://localhost:8080/v1/projects/$PROJECT_ID/integrations"
```

Send a normalized alert using the integration's returned `id` and
`webhook_token`:

```bash
curl -i -H "Authorization: Bearer $WEBHOOK_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"external_id":"alert-123","severity":"high","title":"API latency elevated","payload":{"service":"api"}}' \
  "http://localhost:8080/v1/webhooks/alerts/$INTEGRATION_ID"
```

New alerts are written with an outbox event in one database transaction.
The worker publishes pending events to the durable NATS JetStream subject
`platform.alert.received`; repeated alert IDs/fingerprints are acknowledged
as duplicates without publishing a second event.

## Incident Management

Create an incident in a project:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title":"Elevated API latency","summary":"Production latency is above threshold","severity":"high"}' \
  "http://localhost:8080/v1/projects/$PROJECT_ID/incidents"
```

Update the incident using the `id` and `version` from its response. Every
successful update increments the version; clients must send the version they
read to avoid overwriting concurrent changes.

```bash
curl -fsS -X PATCH -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"expected_version":1,"status":"acknowledged"}' \
  "http://localhost:8080/v1/incidents/$INCIDENT_ID"
```

Supported incident statuses are `open`, `acknowledged`, and `resolved`.
Transitions are validated; resolved incidents can be reopened. Incidents can
be assigned to members of the project's organization, and alerts can be
linked through `POST /v1/incidents/{id}/alerts`. Read the event timeline at
`GET /v1/incidents/{id}/timeline` and dashboard metrics at
`GET /v1/projects/{id}/dashboard`. Lifecycle changes are recorded in the
timeline and audit log and queued for NATS publication in the same transaction.

## Incident Intelligence

Register a service in a project and record its deployments using
`POST /v1/projects/{id}/services` and
`POST /v1/projects/{id}/deployments`. Link incidents to services with the
`service_id` field when creating or updating an incident.

Ingest runbooks, postmortems, and documents at
`POST /v1/projects/{id}/knowledge-documents`; attach logs, metrics, traces,
notes, or links to an incident at `POST /v1/incidents/{id}/evidence`.
The investigation endpoint is:

```text
GET /v1/incidents/{id}/intelligence
```

It returns recent deployments in the 24 hours before detection, lexically
similar incidents, relevant knowledge and runbooks, attached evidence, and
evidence-backed investigation candidates. Search uses PostgreSQL full-text
search; it is not semantic search and does not claim that a correlated
deployment caused an incident. No external AI provider is required.

## Bounded Agent Runtime

Request a deterministic, evidence-based investigation for an incident:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"max_steps":6,"timeout_seconds":20}' \
  "http://localhost:8080/v1/incidents/$INCIDENT_ID/agent-runs"
```

The worker claims queued runs, retrieves the incident intelligence snapshot,
and executes only registered read-only tools in the Python runtime. Poll the
run using the returned ID:

```text
GET /v1/agent-runs/{run_id}
```

The response includes the run status, final evidence summary, and ordered tool
steps. Requests are bounded to 1-6 steps and 5-30 seconds. The runtime does not
execute arbitrary code or call an external model. The Compose
`AGENT_RUNTIME_TOKEN` authenticates worker-to-runtime calls and should be
replaced with a secret outside local development.

## Controlled Remediation

Create a persisted remediation plan for an incident:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "title":"Rollback API deployment",
    "summary":"Prepare a deployment rollback for approval",
    "actions":[
      {"action_type":"rollback_deployment","target":"api","parameters":{"deployment":"previous"}}
    ]
  }' \
  "http://localhost:8080/v1/incidents/$INCIDENT_ID/remediation-plans"
```

Plans start in `draft`. Approve and dry-run them explicitly:

```text
POST /v1/remediation-plans/{plan_id}/approve
POST /v1/remediation-plans/{plan_id}/dry-run
GET  /v1/remediation-plans/{plan_id}
```

Approved plans may be dry-run, rejected, or cancelled. The current milestone
records an approval-gated dry-run and does not mutate infrastructure or execute
arbitrary commands. Supported action types are `restart_service`,
`scale_service`, `rollback_deployment`, and `create_remediation_ticket`.

## CI/CD Intelligence

Ingest or update a CI/CD pipeline run for a project:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "provider":"github-actions",
    "external_id":"workflow-run-123",
    "name":"production deploy",
    "commit_sha":"abc123",
    "ref":"refs/heads/main",
    "status":"failed",
    "started_at":"2026-12-17T14:00:00Z",
    "finished_at":"2026-12-17T14:05:00Z"
  }' \
  "http://localhost:8080/v1/projects/$PROJECT_ID/pipeline-runs"
```

Read recent runs and the 24-hour project summary:

```text
GET /v1/projects/{id}/pipeline-runs
GET /v1/projects/{id}/cicd-summary
```

Pipeline runs are idempotent by `(project_id, provider, external_id)`. Reposting
the same provider run updates its status and timing, while later status changes
emit a pipeline outbox event.

## API Tokens and RBAC

Organization owners or admins can create organization-scoped API tokens:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"automation","role":"operator"}' \
  "http://localhost:8080/v1/organizations/$ORG_ID/api-tokens"
```

The plaintext token is returned once. Use it as a bearer token for API calls.
Supported roles are `owner`, `admin`, `operator`, and `viewer`. Organization,
project, incident, agent-run, and remediation resources are scoped to the
token's organization. Tokens can be listed and revoked through the
organization API-token endpoints.

## Sample Store and Observability

Compose starts a sample order service and a simulated payment service. Orders
are persisted in PostgreSQL, the order read endpoint uses Redis, and payment
requests are idempotent by order ID. The payment service never charges a real
payment method.

Open [Grafana](http://localhost:3000) with username `admin`. A fresh local
Grafana data volume uses password `admin`, unless `GRAFANA_ADMIN_PASSWORD` is
set in the project `.env`. An existing volume retains its previously stored
password; changing the Compose environment does not reset it. Select the
provisioned **Project One - Sample Store** dashboard. It includes request rate,
5xx rate, p95 latency, process CPU and memory, traces, and structured logs.
Prometheus is available at
[http://localhost:9090](http://localhost:9090). In Grafana Explore, select
Loki and query `{service_name="order-service"}` or
`{service_name="payment-service"}`. Tempo receives traces including the
order-to-payment HTTP call.

Create a successful sample order:

```bash
curl -fsS -H "Content-Type: application/json" \
  -H "Idempotency-Key: demo-order-1" \
  -d '{"customer_id":"customer-1","amount":"24.99","currency":"USD"}' \
  http://localhost:8082/orders
```

Generate errors for the deterministic telemetry detector:

```bash
for n in 1 2 3 4; do
  curl -sS -o /dev/null -w "HTTP %{http_code}\n" \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: demo-failed-order-$n" \
    -d '{"customer_id":"customer-1","amount":"24.99","currency":"USD","simulate":"fail"}' \
    http://localhost:8082/orders
done
```

Requests with `simulate:"slow"` introduce a two-second simulated payment delay.
The detector evaluates Prometheus metrics every 20 seconds and creates an
incident when more than three 5xx requests occur in two minutes or p95 latency
exceeds 0.8 seconds after at least 20 non-health-check latency samples are
available. Detections are deduplicated per service, rule, and hour, stored as
incident metric evidence, and automatically enqueue a bounded agent
investigation. These are explicit demo thresholds, not a trained anomaly model.
The seeded organization and project use the slugs `sample-store` and
`sample-store-demo`.

Telemetry detections are published to the Kafka topic `telemetry.detections`.
The consumer delivers them to the incident API with manual offset commits,
exponential retries, and a dead-letter topic (`telemetry.detections.dlq`) after
five failed attempts. Detection fingerprints make API retries idempotent.
NATS JetStream remains the transport for the platform's transactional outbox.

The Isolation Forest detector runs alongside the explicit threshold rules. It
fits per-service models to up to two hours of one-minute non-health-check
request rate, 5xx rate, p95 latency, CPU, and memory samples, and only scores a
new window after at least 30 training samples are available. Missing request
samples are treated as zero traffic; CPU and memory provide the continuous
baseline. Flagged windows are published to the same Kafka topic with nearby
Loki log entries and Tempo trace IDs attached as time-correlated evidence;
that overlap is not proof of cause.

In Grafana's **Project One - Sample Store** dashboard, scroll below the
application logs to **Isolation Forest anomaly score**, **Latest anomaly
flags**, and **Cross-signal anomaly events**. The anomaly log panel contains the
model features plus correlated log entries and trace IDs. In Grafana Explore,
select Loki and run
`{service_name="telemetry-anomaly-detector"} | json | event="isolation_forest_anomaly"`.
Allow enough metric history to collect at least 30 one-minute training samples
before expecting model-generated detections; threshold detections remain active
while the model warms up.

## LangGraph Incident Investigations

The Python AI runtime orchestrates its bounded investigation steps with a
LangGraph state graph: incident facts, deployment correlation, similar
incidents, runbook retrieval, evidence/telemetry analysis, and report
composition. The telemetry analysis step reads persisted metric evidence,
including Isolation Forest features and correlated Loki/Tempo references.
Generated hypotheses are low-confidence leads tied to evidence IDs; the report
always leaves root cause undetermined unless separately established by an
operator. This workflow uses deterministic tools and no external LLM. Execution
remains limited by the stored run step budget and timeout.

Reports are available from the existing agent-run API:

```bash
curl -fsS -H "Authorization: Bearer $API_TOKEN" \
  "http://localhost:8080/v1/agent-runs/$RUN_ID"
```

Inspect `run.result.telemetry_findings`, `run.result.hypotheses`, and
`run.result.source_ids`, plus the persisted tool steps, to review what the
investigation actually used.
