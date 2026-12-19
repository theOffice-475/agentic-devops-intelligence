import asyncio
import json
import logging
import os
import time
from datetime import datetime, timezone
from pathlib import Path

import httpx
from aiokafka import AIOKafkaProducer

PROMETHEUS_URL = os.getenv("PROMETHEUS_URL", "http://prometheus:9090").rstrip("/")
KAFKA_BOOTSTRAP_SERVERS = os.getenv("KAFKA_BOOTSTRAP_SERVERS", "kafka:9092")
TELEMETRY_TOPIC = os.getenv("TELEMETRY_TOPIC", "telemetry.detections")
CONFIG_PATH = Path(os.getenv("DEMO_CONFIG_PATH", "/shared/demo.json"))
ERROR_THRESHOLD = float(os.getenv("ERROR_THRESHOLD", "3"))
LATENCY_THRESHOLD_SECONDS = float(os.getenv("LATENCY_THRESHOLD_SECONDS", "0.8"))
MIN_LATENCY_SAMPLES = int(os.getenv("MIN_LATENCY_SAMPLES", "20"))
POLL_SECONDS = int(os.getenv("DETECTOR_POLL_SECONDS", "20"))

logging.basicConfig(level=logging.INFO, format="%(message)s")
logger = logging.getLogger("telemetry-detector")


async def query_prometheus(client, query):
    response = await client.get(f"{PROMETHEUS_URL}/api/v1/query", params={"query": query})
    response.raise_for_status()
    payload = response.json()
    if payload.get("status") != "success":
        raise RuntimeError(f"Prometheus query failed: {payload}")
    return payload["data"]["result"]


async def publish_detection(
    producer, project_id, service_id, service_name, rule_name, title, severity,
    value, threshold, window_minutes, details,
):
    hour_bucket = int(time.time() // 3600)
    detection = {
        "service_id": service_id,
        "fingerprint": f"{service_id}:{rule_name}:{hour_bucket}",
        "rule_name": rule_name,
        "title": title,
        "severity": severity,
        "observed_value": value,
        "threshold": threshold,
        "window_minutes": window_minutes,
        "details": details,
    }
    event = {
        "project_id": project_id,
        "service_name": service_name,
        "detection": detection,
    }
    await producer.send_and_wait(
        TELEMETRY_TOPIC,
        json.dumps(event, separators=(",", ":")).encode(),
        key=detection["fingerprint"].encode(),
    )
    logger.info(json.dumps({
        "event": "telemetry_detection_published",
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "service": service_name,
        "rule": rule_name,
        "value": value,
        "threshold": threshold,
        "topic": TELEMETRY_TOPIC,
        "fingerprint": detection["fingerprint"],
    }))


async def evaluate(config, producer, client):
    project_id = config["project_id"]
    services = config["services"]
    for service_name, service_id in services.items():
        error_query = (
            'sum(increase(demo_http_requests_total'
            f'{{service_name="{service_name}",status_code=~"5.."}}[2m]))'
        )
        for sample in await query_prometheus(client, error_query):
            errors = float(sample["value"][1])
            if errors > ERROR_THRESHOLD:
                await publish_detection(
                    producer, project_id, service_id, service_name, "http_5xx_burst",
                    f"{service_name} elevated server errors",
                    "high", errors, ERROR_THRESHOLD, 2,
                    {"query": error_query, "measurement": "5xx requests over 2 minutes"},
                )

        sample_count_query = (
            "sum(increase(demo_http_request_duration_seconds_count"
            f'{{service_name="{service_name}",route!~"/health/.*"}}[5m]))'
        )
        sample_counts = await query_prometheus(client, sample_count_query)
        if not sample_counts or float(sample_counts[0]["value"][1]) < MIN_LATENCY_SAMPLES:
            continue

        latency_query = (
            "histogram_quantile(0.95, sum by (le) "
            "(rate(demo_http_request_duration_seconds_bucket"
            f'{{service_name="{service_name}",route!~"/health/.*"}}[5m])))'
        )
        for sample in await query_prometheus(client, latency_query):
            latency = float(sample["value"][1])
            if latency > LATENCY_THRESHOLD_SECONDS:
                await publish_detection(
                    producer, project_id, service_id, service_name, "http_p95_latency",
                    f"{service_name} high p95 request latency",
                    "medium", latency, LATENCY_THRESHOLD_SECONDS, 5,
                    {"query": latency_query, "measurement": "p95 HTTP latency in seconds"},
                )


async def main():
    while not CONFIG_PATH.exists():
        logger.info(json.dumps({"event": "waiting_for_demo_seed", "path": str(CONFIG_PATH)}))
        await asyncio.sleep(2)
    config = json.loads(CONFIG_PATH.read_text())
    producer = AIOKafkaProducer(
        bootstrap_servers=KAFKA_BOOTSTRAP_SERVERS,
        enable_idempotence=True,
    )
    await producer.start()
    try:
        async with httpx.AsyncClient(timeout=5) as client:
            logger.info(json.dumps({
                "event": "detector_started",
                "project_id": config["project_id"],
                "poll_seconds": POLL_SECONDS,
                "error_threshold": ERROR_THRESHOLD,
                "latency_threshold_seconds": LATENCY_THRESHOLD_SECONDS,
                "minimum_latency_samples": MIN_LATENCY_SAMPLES,
                "topic": TELEMETRY_TOPIC,
            }))
            while True:
                try:
                    await evaluate(config, producer, client)
                except Exception as error:
                    logger.exception("telemetry_evaluation_failed", extra={"error": str(error)})
                await asyncio.sleep(POLL_SECONDS)
    finally:
        await producer.stop()


if __name__ == "__main__":
    asyncio.run(main())
