import asyncio
import json
import logging
import math
import os
import time
from datetime import datetime, timezone
from pathlib import Path

import httpx
from aiokafka import AIOKafkaProducer
from opentelemetry import context as otel_context
from opentelemetry import logs as otel_logs, metrics
from opentelemetry.exporter.otlp.proto.grpc.log_exporter import OTLPLogExporter
from opentelemetry.exporter.otlp.proto.grpc.metric_exporter import OTLPMetricExporter
from opentelemetry.logs import LogRecord, SeverityNumber
from opentelemetry.metrics import Observation
from opentelemetry.sdk.logs import LoggerProvider
from opentelemetry.sdk.logs.export import BatchLogRecordProcessor
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
from opentelemetry.sdk.resources import Resource

from demo.anomaly import FEATURE_NAMES, score_latest

PROMETHEUS_URL = os.getenv("PROMETHEUS_URL", "http://prometheus:9090").rstrip("/")
LOKI_URL = os.getenv("LOKI_URL", "http://loki:3100").rstrip("/")
TEMPO_URL = os.getenv("TEMPO_URL", "http://tempo:3200").rstrip("/")
OTLP_ENDPOINT = os.getenv("OTEL_EXPORTER_OTLP_ENDPOINT", "otel-collector:4317")
KAFKA_BOOTSTRAP_SERVERS = os.getenv("KAFKA_BOOTSTRAP_SERVERS", "kafka:9092")
TELEMETRY_TOPIC = os.getenv("TELEMETRY_TOPIC", "telemetry.detections")
CONFIG_PATH = Path(os.getenv("DEMO_CONFIG_PATH", "/shared/demo.json"))
POLL_SECONDS = int(os.getenv("ANOMALY_POLL_SECONDS", "60"))
HISTORY_SECONDS = int(os.getenv("ANOMALY_HISTORY_SECONDS", "7200"))
CORRELATION_SECONDS = 300

logging.basicConfig(level=logging.INFO, format="%(message)s")
logging.getLogger("httpx").setLevel(logging.WARNING)
logging.getLogger("httpcore").setLevel(logging.WARNING)
logger = logging.getLogger("telemetry-anomaly-detector")

resource = Resource.create({
    "service.name": "telemetry-anomaly-detector",
    "deployment.environment": "demo",
})
logger_provider = LoggerProvider(resource=resource)
logger_provider.add_log_record_processor(
    BatchLogRecordProcessor(OTLPLogExporter(endpoint=OTLP_ENDPOINT, insecure=True))
)
otel_logger = logger_provider.get_logger("telemetry-anomaly-detector")
metric_reader = PeriodicExportingMetricReader(
    OTLPMetricExporter(endpoint=OTLP_ENDPOINT, insecure=True),
    export_interval_millis=10_000,
)
meter_provider = MeterProvider(resource=resource, metric_readers=[metric_reader])
metrics.set_meter_provider(meter_provider)
meter = meter_provider.get_meter("telemetry-anomaly-detector")
latest_scores = {}


def observe_scores(_options):
    return [
        Observation(score, {"target_service": service_name})
        for service_name, (score, _detected) in latest_scores.items()
    ]


def observe_detections(_options):
    return [
        Observation(int(detected), {"target_service": service_name})
        for service_name, (_score, detected) in latest_scores.items()
    ]


meter.create_observable_gauge(
    "demo.anomaly.score",
    callbacks=[observe_scores],
    unit="1",
    description="Isolation Forest anomaly score; higher values indicate more unusual telemetry",
)
meter.create_observable_gauge(
    "demo.anomaly.detected",
    callbacks=[observe_detections],
    unit="1",
    description="Whether the latest service telemetry window is flagged as anomalous",
)


def emit_event(payload, severity=SeverityNumber.INFO):
    serialized = json.dumps(payload, separators=(",", ":"), default=str)
    logger.info(serialized)
    otel_logger.emit(LogRecord(
        timestamp=int(datetime.now(timezone.utc).timestamp() * 1_000_000_000),
        context=otel_context.get_current(),
        severity_text="ERROR" if severity >= SeverityNumber.ERROR else "INFO",
        severity_number=severity,
        body=serialized,
        attributes={
            "event": payload.get("event", "telemetry_anomaly"),
            "target_service": payload.get("service_name", "unknown"),
        },
    ))


def prometheus_queries(service_name):
    selector = f'service_name="{service_name}",route!~"/health/.*"'
    return {
        "request_rate": f"sum(rate(demo_http_requests_total{{{selector}}}[5m]))",
        "error_rate": f'sum(rate(demo_http_requests_total{{{selector},status_code=~"5.."}}[5m]))',
        "p95_latency_seconds": (
            "histogram_quantile(0.95, sum by (le) "
            f"(rate(demo_http_request_duration_seconds_bucket{{{selector}}}[5m])))"
        ),
        "cpu_percent": f'max(demo_process_cpu_percent{{service_name="{service_name}"}})',
        "memory_bytes": f'max(demo_process_memory_bytes{{service_name="{service_name}"}})',
    }


async def query_range(client, query, start, end):
    response = await client.get(
        f"{PROMETHEUS_URL}/api/v1/query_range",
        params={"query": query, "start": start, "end": end, "step": 60},
    )
    response.raise_for_status()
    payload = response.json()
    if payload.get("status") != "success":
        raise RuntimeError(f"Prometheus range query failed: {payload}")
    return payload["data"]["result"]


async def load_feature_rows(client, service_name):
    end = int(time.time())
    start = end - HISTORY_SECONDS
    queries = prometheus_queries(service_name)
    responses = await asyncio.gather(*(
        query_range(client, query, start, end)
        for query in queries.values()
    ))
    samples_by_feature = {}
    for feature_name, response in zip(queries, responses):
        samples = {}
        for series in response:
            for timestamp, raw_value in series.get("values", []):
                value = float(raw_value)
                if math.isfinite(value):
                    samples[int(round(float(timestamp)))] = value
        samples_by_feature[feature_name] = samples

    timestamps = set(samples_by_feature["cpu_percent"]) & set(samples_by_feature["memory_bytes"])
    rows = []
    row_timestamps = []
    for timestamp in sorted(timestamps):
        row = [
            samples_by_feature[name].get(timestamp, 0.0)
            for name in FEATURE_NAMES
        ]
        if all(math.isfinite(value) for value in row):
            rows.append(row)
            row_timestamps.append(timestamp)
    return row_timestamps, rows


async def query_correlated_logs(client, service_name, start, end):
    log_query = f'{{service_name="{service_name}",route!~"/health/.*"}}'
    response = await client.get(
        f"{LOKI_URL}/loki/api/v1/query_range",
        params={
            "query": log_query,
            "start": str(start * 1_000_000_000),
            "end": str(end * 1_000_000_000),
            "limit": 100,
            "direction": "backward",
        },
    )
    response.raise_for_status()
    payload = response.json()
    entries = []
    for stream in payload.get("data", {}).get("result", []):
        labels = stream.get("stream", {})
        if labels.get("route", "").startswith("/health/"):
            continue
        for timestamp, line in stream.get("values", []):
            entries.append({
                "timestamp": timestamp,
                "route": labels.get("route"),
                "status_code": labels.get("status_code"),
                "trace_id": labels.get("trace_id"),
                "line": line[:500],
            })
    entries.sort(key=lambda entry: entry["timestamp"], reverse=True)
    return {"query": log_query, "entries": entries[:5]}


async def query_correlated_traces(client, service_name, start, end):
    trace_query = f'{{resource.service.name="{service_name}"}}'
    response = await client.get(
        f"{TEMPO_URL}/api/search",
        params={
            "q": trace_query,
            "start": start,
            "end": end,
            "limit": 50,
        },
    )
    response.raise_for_status()
    payload = response.json()
    traces = [
        {
            "trace_id": trace.get("traceID"),
            "root_service": trace.get("rootServiceName"),
            "root_span": trace.get("rootTraceName"),
            "start_time_unix_nano": trace.get("startTimeUnixNano"),
            "duration_ms": trace.get("durationMs"),
        }
        for trace in payload.get("traces", [])
        if not trace.get("rootTraceName", "").startswith(("GET /health/", "HEAD /health/"))
    ]
    return {"query": trace_query, "traces": traces[:5]}


async def correlate_signals(client, service_name, timestamp):
    start = max(0, timestamp - CORRELATION_SECONDS // 2)
    end = timestamp + CORRELATION_SECONDS // 2
    log_query = f'{{service_name="{service_name}",route!~"/health/.*"}}'
    trace_query = f'{{resource.service.name="{service_name}"}}'
    results = await asyncio.gather(
        query_correlated_logs(client, service_name, start, end),
        query_correlated_traces(client, service_name, start, end),
        return_exceptions=True,
    )
    correlation = {
        "window_start_unix": start,
        "window_end_unix": end,
        "interpretation": "Time-correlated evidence only; temporal overlap does not establish cause.",
    }
    for signal, query, result in (
        ("logs", log_query, results[0]),
        ("traces", trace_query, results[1]),
    ):
        if isinstance(result, Exception):
            correlation[signal] = {"query": query, "error": str(result)}
            emit_event({
                "event": "cross_signal_query_failed",
                "service_name": service_name,
                "signal": signal,
                "error": str(result),
            }, SeverityNumber.WARN)
        else:
            correlation[signal] = result
    return correlation


async def publish_anomaly(producer, client, project_id, service_id, service_name, timestamp, result):
    score = max(float(result["anomaly_score"]), 0.000001)
    correlation = await correlate_signals(client, service_name, timestamp)
    details = {
        "algorithm": "IsolationForest",
        "anomaly_score": score,
        "training_samples": result["training_samples"],
        "history_seconds": HISTORY_SECONDS,
        "feature_names": list(FEATURE_NAMES),
        "features": result["features"],
        "correlation": correlation,
    }
    hour_bucket = timestamp // 3600
    detection = {
        "service_id": service_id,
        "fingerprint": f"{service_id}:isolation_forest_anomaly:{hour_bucket}",
        "rule_name": "isolation_forest_anomaly",
        "title": f"{service_name} telemetry anomaly detected",
        "severity": "high" if score >= 0.1 else "medium",
        "observed_value": score,
        "threshold": 0.0,
        "window_minutes": 5,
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
    emit_event({
        "event": "isolation_forest_anomaly",
        "timestamp": datetime.fromtimestamp(timestamp, timezone.utc).isoformat(),
        "service_name": service_name,
        "anomaly_score": score,
        "training_samples": result["training_samples"],
        "features": result["features"],
        "correlation": correlation,
        "kafka_topic": TELEMETRY_TOPIC,
        "fingerprint": detection["fingerprint"],
    }, SeverityNumber.WARN)
    logger_provider.force_flush(timeout_millis=5000)


async def evaluate(config, producer, client):
    for service_name, service_id in config["services"].items():
        timestamps, rows = await load_feature_rows(client, service_name)
        result = score_latest(rows)
        if result is None or not timestamps or time.time() - timestamps[-1] > 120:
            latest_scores[service_name] = (0.0, False)
            continue
        latest_scores[service_name] = (
            float(result["anomaly_score"]),
            bool(result["is_anomaly"]),
        )
        if result["is_anomaly"]:
            await publish_anomaly(
                producer,
                client,
                config["project_id"],
                service_id,
                service_name,
                timestamps[-1],
                result,
            )


async def main():
    if POLL_SECONDS < 10:
        raise ValueError("ANOMALY_POLL_SECONDS must be at least 10")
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
        async with httpx.AsyncClient(timeout=10) as client:
            emit_event({
                "event": "anomaly_detector_started",
                "project_id": config["project_id"],
                "poll_seconds": POLL_SECONDS,
                "history_seconds": HISTORY_SECONDS,
                "minimum_training_samples": 30,
                "health_checks_excluded_from_request_metrics": True,
                "services": list(config["services"]),
                "kafka_topic": TELEMETRY_TOPIC,
            })
            while True:
                try:
                    await evaluate(config, producer, client)
                except Exception as error:
                    logger.exception("anomaly_evaluation_failed", extra={"error": str(error)})
                await asyncio.sleep(POLL_SECONDS)
    finally:
        await producer.stop()
        logger_provider.shutdown()
        meter_provider.shutdown()


if __name__ == "__main__":
    asyncio.run(main())
