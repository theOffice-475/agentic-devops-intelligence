import argparse
import concurrent.futures
import json
import math
import time
import urllib.error
import urllib.request


LOCAL_BASE_URLS = ("http://127.0.0.1:8080", "http://localhost:8080")


def run_worker(url, deadline):
    results = []
    while time.monotonic() < deadline:
        started = time.perf_counter()
        try:
            with urllib.request.urlopen(url, timeout=2) as response:
                status = response.status
        except (OSError, urllib.error.URLError, TimeoutError):
            status = 0
        results.append((status, (time.perf_counter() - started) * 1000))
        time.sleep(0.25)
    return results


def main():
    parser = argparse.ArgumentParser(description="Low-rate, loopback-only API readiness load check.")
    parser.add_argument("--base-url", choices=LOCAL_BASE_URLS, default=LOCAL_BASE_URLS[0])
    parser.add_argument("--duration-seconds", type=int, default=10)
    parser.add_argument("--workers", type=int, default=2)
    args = parser.parse_args()
    if not 1 <= args.duration_seconds <= 30:
        parser.error("--duration-seconds must be between 1 and 30")
    if not 1 <= args.workers <= 4:
        parser.error("--workers must be between 1 and 4")

    deadline = time.monotonic() + args.duration_seconds
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        futures = [
            pool.submit(run_worker, f"{args.base_url}/health/ready", deadline)
            for _ in range(args.workers)
        ]
        results = [sample for future in futures for sample in future.result()]

    latencies = sorted(latency for _status, latency in results)
    failed = sum(status != 200 for status, _latency in results)
    percentile_95 = latencies[max(0, math.ceil(len(latencies) * 0.95) - 1)] if latencies else None
    summary = {
        "target": f"{args.base_url}/health/ready",
        "duration_seconds": args.duration_seconds,
        "workers": args.workers,
        "requests": len(results),
        "failed_requests": failed,
        "p95_latency_ms": round(percentile_95, 2) if percentile_95 is not None else None,
    }
    print(json.dumps(summary, indent=2))
    return 0 if results and failed == 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
