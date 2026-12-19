#!/usr/bin/env bash
set -euo pipefail

API_TOKEN="${ADMIN_API_TOKEN:-project-one-dev-token}"
RUN_ID="${RUN_ID:-$(python3 -c 'import uuid; print(uuid.uuid4().hex)')}"

wait_for_url() {
  local url="$1"
  local attempts=0
  while [ "$attempts" -lt 90 ]; do
    if curl -fsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    attempts=$((attempts + 1))
    sleep 2
  done
  echo "Timed out waiting for $url" >&2
  return 1
}

wait_for_5xx_metric_baseline() {
  local attempts=0
  local query='sum(increase(demo_http_requests_total{service_name="order-service",status_code=~"5.."}[2m]))'
  local result
  while [ "$attempts" -lt 45 ]; do
    if result="$(curl -fsSG http://localhost:9090/api/v1/query \
      --data-urlencode "query=$query" 2>/dev/null)" &&
      printf '%s' "$result" | python3 -c \
        'import json,sys; payload=json.load(sys.stdin); sys.exit(0 if payload.get("data", {}).get("result") else 1)'; then
      return 0
    fi
    attempts=$((attempts + 1))
    sleep 2
  done
  echo "Timed out waiting for Prometheus to establish an order-service 5xx metric baseline." >&2
  return 1
}

for url in \
  http://localhost:8080/health/ready \
  http://localhost:8081/health/ready \
  http://localhost:8082/health/ready \
  http://localhost:8083/health/ready \
  http://localhost:9090/-/ready \
  http://localhost:3100/ready \
  http://localhost:3200/ready \
  http://localhost:3000/api/health \
  http://localhost:5173/; do
  wait_for_url "$url"
done

organization_id=""
project_id=""
attempts=0
while [ "$attempts" -lt 60 ] && [ -z "$project_id" ]; do
  organizations="$(curl -fsS -H "Authorization: Bearer $API_TOKEN" \
    http://localhost:8080/v1/organizations)"
  organization_id="$(printf '%s' "$organizations" | python3 -c \
    'import json,sys; print(next((item["id"] for item in json.load(sys.stdin) if item["slug"] == "sample-store"), ""))')"
  if [ -n "$organization_id" ]; then
    projects="$(curl -fsS -H "Authorization: Bearer $API_TOKEN" \
      "http://localhost:8080/v1/organizations/$organization_id/projects")"
    project_id="$(printf '%s' "$projects" | python3 -c \
      'import json,sys; print(next((item["id"] for item in json.load(sys.stdin) if item["slug"] == "sample-store-demo"), ""))')"
  fi
  if [ -z "$project_id" ]; then
    attempts=$((attempts + 1))
    sleep 2
  fi
done
if [ -z "$project_id" ]; then
  echo "Timed out waiting for the seeded Sample Store project." >&2
  exit 1
fi

order="$(curl -fsS -H "Content-Type: application/json" \
  -H "Idempotency-Key: ci-order-$RUN_ID" \
  -d '{"customer_id":"ci-smoke","amount":"2.00","currency":"USD"}' \
  http://localhost:8082/orders)"
order_id="$(printf '%s' "$order" | python3 -c \
  'import json,sys; order=json.load(sys.stdin); assert order["payment_status"] == "succeeded", order; print(order["id"])')"
python3 tests/integration/verify_signals.py "$order_id"

status="$(curl -sS -o /dev/null -w '%{http_code}' \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: ci-baseline-failure-$RUN_ID" \
  -d '{"customer_id":"ci-smoke","amount":"2.00","currency":"USD","simulate":"fail"}' \
  http://localhost:8082/orders)"
if [ "$status" != "502" ]; then
  echo "Expected baseline payment failure to return 502, got $status" >&2
  exit 1
fi
wait_for_5xx_metric_baseline

for attempt in 1 2 3 4; do
  status="$(curl -sS -o /dev/null -w '%{http_code}' \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: ci-failed-order-$RUN_ID-$attempt" \
    -d '{"customer_id":"ci-smoke","amount":"2.00","currency":"USD","simulate":"fail"}' \
    http://localhost:8082/orders)"
  if [ "$status" != "502" ]; then
    echo "Expected simulated payment failure to return 502, got $status" >&2
    exit 1
  fi
done

attempts=0
while [ "$attempts" -lt 24 ]; do
  incidents="$(curl -fsS -H "Authorization: Bearer $API_TOKEN" \
    "http://localhost:8080/v1/projects/$project_id/incidents")"
  if printf '%s' "$incidents" | python3 -c \
    'import json,sys; items=json.load(sys.stdin); sys.exit(0 if any("elevated server errors" in item["title"].lower() for item in items) else 1)'; then
    echo "Compose integration smoke passed: order/payment, telemetry, Kafka detection, and incident ingestion."
    exit 0
  fi
  attempts=$((attempts + 1))
  sleep 5
done

echo "No telemetry-driven incident was created after the expected detection window." >&2
exit 1
