import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request


def query_json(base_url, params):
    url = f"{base_url}?{urllib.parse.urlencode(params)}"
    with urllib.request.urlopen(url, timeout=5) as response:
        return json.load(response)


def has_metric():
    payload = query_json(
        "http://localhost:9090/api/v1/query",
        {"query": 'sum(demo_http_requests_total{service_name="order-service",route="/orders"})'},
    )
    results = payload.get("data", {}).get("result", [])
    return bool(results) and float(results[0]["value"][1]) > 0


def find_order_trace_id(order_id, start, end):
    payload = query_json(
        "http://localhost:3100/loki/api/v1/query_range",
        {
            "query": f'{{service_name="order-service"}} | order_id="{order_id}"',
            "start": str(start * 1_000_000_000),
            "end": str(end * 1_000_000_000),
            "limit": "10",
        },
    )
    for stream in payload.get("data", {}).get("result", []):
        trace_id = stream.get("stream", {}).get("trace_id")
        if trace_id:
            return trace_id
    return None


def has_order_payment_trace(trace_id):
    url = f"http://localhost:3200/api/traces/{urllib.parse.quote(trace_id)}"
    with urllib.request.urlopen(url, timeout=5) as response:
        payload = json.load(response)
    spans = [
        span
        for batch in payload.get("batches", [])
        for scope in batch.get("scopeSpans", [])
        for span in scope.get("spans", [])
    ]
    names = {span.get("name") for span in spans}
    return "POST /orders" in names and "POST /payments" in names


def main():
    if len(sys.argv) != 2:
        raise SystemExit("usage: verify_signals.py ORDER_ID")
    order_id = sys.argv[1]
    deadline = time.monotonic() + 60
    verified = set()
    while time.monotonic() < deadline:
        end = int(time.time())
        start = end - 300
        if "metrics" not in verified:
            try:
                if has_metric():
                    verified.add("metrics")
                    print("Verified order-service /orders metrics.")
            except (KeyError, OSError, TypeError, ValueError, urllib.error.URLError):
                pass
        try:
            trace_id = find_order_trace_id(order_id, start, end)
            if trace_id:
                if "logs" not in verified:
                    verified.add("logs")
                    print("Verified the order log and trace ID in Loki.")
                if "traces" not in verified and has_order_payment_trace(trace_id):
                    verified.add("traces")
                    print("Verified the order-to-payment trace in Tempo.")
        except (KeyError, OSError, TypeError, ValueError, urllib.error.URLError):
            pass
        if len(verified) == 3:
            return
        time.sleep(2)
    missing = ", ".join(sorted(set(("metrics", "logs", "traces")) - verified))
    raise SystemExit(f"Timed out waiting for order-service telemetry: {missing}")


if __name__ == "__main__":
    main()
