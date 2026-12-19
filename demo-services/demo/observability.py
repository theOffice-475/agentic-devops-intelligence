import json
import logging
import os
import time
from datetime import datetime, timezone

import psutil
from opentelemetry import context as otel_context
from opentelemetry import logs as otel_logs
from opentelemetry import metrics, trace
from opentelemetry.exporter.otlp.proto.grpc._log_exporter import OTLPLogExporter
from opentelemetry.exporter.otlp.proto.grpc.metric_exporter import OTLPMetricExporter
from opentelemetry.exporter.otlp.proto.grpc.trace_exporter import OTLPSpanExporter
from opentelemetry.instrumentation.fastapi import FastAPIInstrumentor
from opentelemetry.instrumentation.httpx import HTTPXClientInstrumentor
from opentelemetry.logs import LogRecord, SeverityNumber
from opentelemetry.metrics import Observation
from opentelemetry.sdk.logs import LoggerProvider
from opentelemetry.sdk.logs.export import BatchLogRecordProcessor
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
from opentelemetry.sdk.metrics.view import ExplicitBucketHistogramAggregation, View
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor

SERVICE_NAME = os.getenv("OTEL_SERVICE_NAME", os.getenv("SERVICE_NAME", "store-service"))
OTLP_ENDPOINT = os.getenv("OTEL_EXPORTER_OTLP_ENDPOINT", "otel-collector:4317")
OTEL_ENABLED = os.getenv("OTEL_ENABLED", "true").lower() in {"1", "true", "yes"}
resource = Resource.create({"service.name": SERVICE_NAME, "deployment.environment": "demo"})

if OTEL_ENABLED:
    tracer_provider = TracerProvider(resource=resource)
    tracer_provider.add_span_processor(BatchSpanProcessor(OTLPSpanExporter(endpoint=OTLP_ENDPOINT, insecure=True)))
    trace.set_tracer_provider(tracer_provider)

    metric_reader = PeriodicExportingMetricReader(
        OTLPMetricExporter(endpoint=OTLP_ENDPOINT, insecure=True),
        export_interval_millis=10_000,
    )
    meter_provider = MeterProvider(
        resource=resource,
        metric_readers=[metric_reader],
        views=[View(
            instrument_name="demo.http.request.duration",
            aggregation=ExplicitBucketHistogramAggregation(boundaries=[
                0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.75,
                1.0, 1.5, 2.0, 2.5, 5.0, 10.0,
            ]),
        )],
    )
    metrics.set_meter_provider(meter_provider)
meter = metrics.get_meter(SERVICE_NAME)
request_counter = meter.create_counter("demo.http.requests", unit="1", description="HTTP requests handled")
request_duration = meter.create_histogram(
    "demo.http.request.duration",
    unit="s",
    description="HTTP request duration in seconds",
)

process = psutil.Process()
meter.create_observable_gauge(
    "demo.process.cpu.percent",
    callbacks=[lambda _: [Observation(process.cpu_percent())]],
    unit="%",
    description="Process CPU utilization",
)
meter.create_observable_gauge(
    "demo.process.memory.bytes",
    callbacks=[lambda _: [Observation(process.memory_info().rss)]],
    unit="By",
    description="Process resident memory",
)

if OTEL_ENABLED:
    logger_provider = LoggerProvider(resource=resource)
    logger_provider.add_log_record_processor(BatchLogRecordProcessor(OTLPLogExporter(endpoint=OTLP_ENDPOINT, insecure=True)))
    otel_logs.set_logger_provider(logger_provider)
    otel_logger = logger_provider.get_logger(SERVICE_NAME)


class JSONFormatter(logging.Formatter):
    def format(self, record: logging.LogRecord) -> str:
        context = trace.get_current_span().get_span_context()
        payload = {
            "timestamp": datetime.now(timezone.utc).isoformat(),
            "level": record.levelname.lower(),
            "service": SERVICE_NAME,
            "message": record.getMessage(),
            "trace_id": f"{context.trace_id:032x}" if context.is_valid else None,
        }
        fields = getattr(record, "fields", None)
        if isinstance(fields, dict):
            payload.update(fields)
        return json.dumps(payload, separators=(",", ":"), default=str)


class OTLPHandler(logging.Handler):
    def emit(self, record: logging.LogRecord) -> None:
        severity = {
            logging.DEBUG: SeverityNumber.DEBUG,
            logging.INFO: SeverityNumber.INFO,
            logging.WARNING: SeverityNumber.WARN,
            logging.ERROR: SeverityNumber.ERROR,
            logging.CRITICAL: SeverityNumber.FATAL,
        }.get(record.levelno, SeverityNumber.UNSPECIFIED)
        attributes = {"logger.name": record.name}
        fields = getattr(record, "fields", None)
        if isinstance(fields, dict):
            attributes.update(fields)
        exception = record.exc_info[1] if record.exc_info else None
        otel_logger.emit(
            LogRecord(
                timestamp=int(record.created * 1_000_000_000),
                context=otel_context.get_current(),
                severity_text=record.levelname,
                severity_number=severity,
                body=record.getMessage(),
                attributes=attributes,
                exception=exception,
            )
        )


root_logger = logging.getLogger()
root_logger.setLevel(logging.INFO)
root_logger.handlers.clear()
stdout_handler = logging.StreamHandler()
stdout_handler.setFormatter(JSONFormatter())
root_logger.addHandler(stdout_handler)
if OTEL_ENABLED:
    root_logger.addHandler(OTLPHandler(level=logging.INFO))
logger = logging.getLogger(SERVICE_NAME)

if OTEL_ENABLED:
    HTTPXClientInstrumentor().instrument()


def instrument_app(app) -> None:
    if OTEL_ENABLED:
        FastAPIInstrumentor.instrument_app(app)


async def record_request(request, call_next):
    started = time.perf_counter()
    status_code = 500
    try:
        response = await call_next(request)
        status_code = response.status_code
        return response
    finally:
        duration = time.perf_counter() - started
        route = getattr(request.scope.get("route"), "path", request.url.path)
        attributes = {
            "method": request.method,
            "route": route,
            "status_code": str(status_code),
        }
        request_counter.add(1, attributes)
        request_duration.record(duration, attributes)
        logger.info(
            "http_request",
            extra={"fields": {
                "method": request.method,
                "route": route,
                "status_code": status_code,
                "duration_ms": round(duration * 1000, 2),
            }},
        )
