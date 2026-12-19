# Contributing

## Development setup

Install Go 1.23+, Python 3.12+, Node.js 22+, and Docker Compose. Copy
`.env.example` to `.env`, replace all development placeholders, then start the
stack with:

```bash
make compose-up
```

## Before opening a pull request

Run the relevant checks, or the complete suite:

```bash
make test
make k8s-render
docker compose -f deploy/compose/docker-compose.yml config -q
```

Include focused tests for behavior changes. Do not include real credentials,
customer data, generated build outputs, or local cluster configuration.

## Operational safety

Incident detections must remain deterministic or evidence-based; an LLM must
not decide whether a raw log alone is an incident. Keep remediation
approval-gated and dry-run by default. Clearly document any changes that can
cause infrastructure side effects.
