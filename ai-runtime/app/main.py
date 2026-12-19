import hmac
import json
import os
import time
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Any, Callable, TypedDict
from uuid import UUID

from fastapi import FastAPI, Header, HTTPException, Request
from langgraph.graph import END, START, StateGraph
from pydantic import BaseModel, ConfigDict, Field, model_validator

app = FastAPI(title="Project One AI Runtime")

MAX_CONTEXT_BYTES = 1 << 20
MAX_TOOL_OUTPUT_BYTES = 64 << 10
DEFAULT_DISCLAIMER = (
    "This is a deterministic, evidence-linked investigation, not proof of root cause. "
    "No external model or arbitrary code execution is used."
)


class AgentRunRequest(BaseModel):
    model_config = ConfigDict(extra="forbid")

    run_id: UUID
    incident_id: UUID
    max_steps: int = Field(ge=1, le=6)
    timeout_seconds: int = Field(ge=5, le=30)
    allowed_tools: list[str]
    context: dict[str, Any]

    @model_validator(mode="after")
    def validate_tool_allowlist(self) -> "AgentRunRequest":
        if len(set(self.allowed_tools)) != len(self.allowed_tools):
            raise ValueError("allowed_tools must not contain duplicates")
        unknown = set(self.allowed_tools) - set(TOOL_REGISTRY)
        if unknown:
            raise ValueError(f"unregistered tools: {', '.join(sorted(unknown))}")
        return self


@dataclass(frozen=True)
class ToolDefinition:
    name: str
    description: str
    handler: Callable[[dict[str, Any], dict[str, Any]], dict[str, Any]]


class AgentGraphState(TypedDict):
    context: dict[str, Any]
    incident_id: str
    results: dict[str, dict[str, Any]]
    steps: list[dict[str, Any]]
    deadline: float
    status: str


def extract_incident_facts(_: dict[str, Any], context: dict[str, Any]) -> dict[str, Any]:
    incident = context.get("incident")
    if not isinstance(incident, dict):
        raise ValueError("incident context is missing")
    keys = ("id", "project_id", "service_id", "title", "summary", "severity", "status", "detected_at")
    return {key: incident[key] for key in keys if key in incident}


def correlate_deployments(_: dict[str, Any], context: dict[str, Any]) -> dict[str, Any]:
    deployments = context.get("recent_deployments", [])
    if not isinstance(deployments, list):
        raise ValueError("recent deployment context must be a list")
    return {
        "deployments": deployments[:20],
        "note": "Deployments are time-correlated evidence only; timing does not establish cause.",
    }


def find_similar_incidents(_: dict[str, Any], context: dict[str, Any]) -> dict[str, Any]:
    incidents = context.get("similar_incidents", [])
    if not isinstance(incidents, list):
        raise ValueError("similar incident context must be a list")
    return {"incidents": incidents[:10], "matching_method": "PostgreSQL lexical full-text rank"}


def retrieve_runbooks(_: dict[str, Any], context: dict[str, Any]) -> dict[str, Any]:
    runbooks = context.get("runbook_recommendations", [])
    documents = context.get("related_documents", [])
    if not isinstance(runbooks, list) or not isinstance(documents, list):
        raise ValueError("knowledge context must be a list")
    return {"runbooks": runbooks[:8], "related_documents": documents[:8]}


def compact_evidence(item: dict[str, Any]) -> dict[str, Any]:
    metadata = item.get("metadata", {})
    if not isinstance(metadata, dict):
        metadata = {}
    details = metadata.get("details", {})
    if not isinstance(details, dict):
        details = {}

    compact_details = {
        key: details[key]
        for key in ("algorithm", "anomaly_score", "training_samples", "features", "query", "measurement")
        if key in details
    }
    correlation = details.get("correlation", {})
    if isinstance(correlation, dict):
        compact_correlation = {
            "interpretation": correlation.get("interpretation"),
            "window_start_unix": correlation.get("window_start_unix"),
            "window_end_unix": correlation.get("window_end_unix"),
        }
        logs = correlation.get("logs", {})
        if isinstance(logs, dict):
            entries = logs.get("entries", [])
            compact_correlation["logs"] = {
                "query": logs.get("query"),
                "entries": [
                    {**entry, "line": str(entry.get("line", ""))[:200]}
                    for entry in entries[:3]
                    if isinstance(entry, dict)
                ] if isinstance(entries, list) else [],
            }
        traces = correlation.get("traces", {})
        if isinstance(traces, dict):
            compact_correlation["traces"] = {
                "query": traces.get("query"),
                "traces": [
                    {
                        key: trace[key]
                        for key in ("trace_id", "root_service", "root_span", "duration_ms")
                        if key in trace
                    }
                    for trace in traces.get("traces", [])[:3]
                    if isinstance(trace, dict)
                ] if isinstance(traces.get("traces", []), list) else [],
            }
        compact_details["correlation"] = compact_correlation

    compact_metadata = {
        key: metadata[key]
        for key in ("rule_name", "observed_value", "threshold", "window_minutes")
        if key in metadata
    }
    if compact_details:
        compact_metadata["details"] = compact_details
    return {
        key: item[key]
        for key in ("id", "evidence_type", "title", "snippet", "source_uri")
        if key in item
    } | {"metadata": compact_metadata}


def summarize_evidence(_: dict[str, Any], context: dict[str, Any]) -> dict[str, Any]:
    evidence = context.get("evidence", [])
    if not isinstance(evidence, list):
        raise ValueError("incident evidence context must be a list")
    evidence = [
        compact_evidence(item)
        for item in evidence[:20]
        if isinstance(item, dict)
    ]
    findings = []
    hypotheses = []
    for item in evidence:
        if not isinstance(item, dict):
            continue
        metadata = item.get("metadata", {})
        if not isinstance(metadata, dict):
            continue
        details = metadata.get("details", {})
        if not isinstance(details, dict):
            continue
        rule_name = metadata.get("rule_name") or details.get("rule_name")
        correlation = details.get("correlation", {})
        if not isinstance(correlation, dict):
            correlation = {}
        logs = correlation.get("logs", {})
        traces = correlation.get("traces", {})
        log_entries = logs.get("entries", []) if isinstance(logs, dict) else []
        trace_entries = traces.get("traces", []) if isinstance(traces, dict) else []
        finding = {
            "evidence_id": item.get("id"),
            "evidence_type": item.get("evidence_type"),
            "title": item.get("title"),
            "summary": item.get("snippet"),
            "rule_name": rule_name,
            "observed_value": metadata.get("observed_value"),
            "threshold": metadata.get("threshold"),
            "algorithm": details.get("algorithm"),
            "anomaly_score": details.get("anomaly_score"),
            "features": details.get("features", {}),
            "correlated_log_count": len(log_entries) if isinstance(log_entries, list) else 0,
            "correlated_trace_count": len(trace_entries) if isinstance(trace_entries, list) else 0,
            "correlated_logs": log_entries[:3] if isinstance(log_entries, list) else [],
            "correlated_traces": trace_entries[:3] if isinstance(trace_entries, list) else [],
            "correlation_note": correlation.get("interpretation"),
        }
        findings.append(finding)
        if details.get("algorithm") == "IsolationForest":
            hypotheses.append({
                "type": "telemetry_deviation",
                "confidence": "low",
                "summary": (
                    "Isolation Forest flagged this metric window as unusual. "
                    "Nearby logs and traces are temporal context, not causal proof."
                ),
                "evidence_ids": [item["id"]] if item.get("id") else [],
            })
        elif rule_name in {"http_5xx_burst", "http_p95_latency"}:
            hypotheses.append({
                "type": "threshold_signal",
                "confidence": "low",
                "summary": (
                    f"The deterministic rule {rule_name} exceeded its configured threshold. "
                    "This confirms a signal, not its underlying cause."
                ),
                "evidence_ids": [item["id"]] if item.get("id") else [],
            })
    return {"evidence": evidence, "telemetry_findings": findings, "hypotheses": hypotheses}


def compose_report(inputs: dict[str, Any], _: dict[str, Any]) -> dict[str, Any]:
    facts = inputs.get("extract_incident_facts", {})
    title = facts.get("title", "Untitled incident")
    deployments = inputs.get("correlate_deployments", {}).get("deployments", [])
    similar = inputs.get("find_similar_incidents", {}).get("incidents", [])
    runbooks = inputs.get("retrieve_runbooks", {}).get("runbooks", [])
    evidence = inputs.get("summarize_evidence", {}).get("evidence", [])
    telemetry_findings = inputs.get("summarize_evidence", {}).get("telemetry_findings", [])
    hypotheses = inputs.get("summarize_evidence", {}).get("hypotheses", [])

    observations = []
    signals = (
        ("correlate_deployments", deployments, "deployment(s) occurred in the lookback window; review them as possible leads."),
        ("find_similar_incidents", similar, "textually similar incident(s) may provide useful historical context."),
        ("retrieve_runbooks", runbooks, "runbook(s) matched the incident description."),
        ("summarize_evidence", evidence, "evidence item(s) are attached to the incident."),
    )
    for tool_name, items, found_message in signals:
        if tool_name not in inputs:
            observations.append(f"{tool_name} was not run because of the step budget.")
        elif items:
            observations.append(f"{len(items)} {found_message}")
        else:
            observations.append(f"No {tool_name.replace('_', ' ')} matches were found.")

    citations = []
    for collection, key in (
        ("correlate_deployments", "deployments"),
        ("find_similar_incidents", "incidents"),
        ("retrieve_runbooks", "runbooks"),
        ("summarize_evidence", "evidence"),
    ):
        for item in inputs.get(collection, {}).get(key, []):
            identifier = item.get("id")
            if identifier:
                citations.append(identifier)
    for finding in telemetry_findings:
        identifier = finding.get("evidence_id")
        if identifier:
            citations.append(identifier)

    return {
        "title": f"Investigation summary: {title}",
        "observations": observations,
        "telemetry_findings": telemetry_findings[:20],
        "hypotheses": hypotheses[:20],
        "root_cause_conclusion": "undetermined",
        "source_ids": list(dict.fromkeys(citations)),
        "disclaimer": DEFAULT_DISCLAIMER,
    }


TOOL_SEQUENCE = (
    "extract_incident_facts",
    "correlate_deployments",
    "find_similar_incidents",
    "retrieve_runbooks",
    "summarize_evidence",
    "compose_report",
)

TOOL_REGISTRY = {
    definition.name: definition
    for definition in (
        ToolDefinition("extract_incident_facts", "Select verified incident fields.", extract_incident_facts),
        ToolDefinition("correlate_deployments", "Review recent deployment records.", correlate_deployments),
        ToolDefinition("find_similar_incidents", "Review lexical incident matches.", find_similar_incidents),
        ToolDefinition("retrieve_runbooks", "Retrieve matched runbooks and documents.", retrieve_runbooks),
        ToolDefinition("summarize_evidence", "Collect attached evidence references.", summarize_evidence),
        ToolDefinition("compose_report", "Compose an evidence-linked summary.", compose_report),
    )
}


@app.get("/health/live")
def live() -> dict[str, str]:
    return {"status": "ok"}


@app.get("/health/ready")
def ready() -> dict[str, str]:
    if not os.getenv("AGENT_RUNTIME_TOKEN"):
        raise HTTPException(status_code=503, detail="agent runtime token is not configured")
    return {"status": "ready"}


def require_internal_token(token: str | None) -> None:
    configured = os.getenv("AGENT_RUNTIME_TOKEN", "")
    if not configured:
        raise HTTPException(status_code=503, detail="agent runtime token is not configured")
    if token is None or not hmac.compare_digest(token, configured):
        raise HTTPException(status_code=401, detail="invalid agent runtime token")


def build_agent_graph(selected_tools: list[str]):
    workflow = StateGraph(AgentGraphState)
    for tool_name in selected_tools:
        tool = TOOL_REGISTRY[tool_name]

        def execute_tool(state: AgentGraphState, name: str = tool_name, definition: ToolDefinition = tool):
            if time.monotonic() >= state["deadline"]:
                return {"status": "timed_out"}

            results = dict(state["results"])
            step_number = len(state["steps"]) + 1
            step_input = (
                {"prior_results": sorted(results)}
                if name == "compose_report"
                else {"incident_id": state["incident_id"]}
            )
            step_started = time.monotonic()
            started_at = datetime.now(timezone.utc).isoformat()
            try:
                output = definition.handler(results, state["context"])
            except ValueError as error:
                step = {
                    "step_number": step_number,
                    "tool_name": name,
                    "status": "failed",
                    "input": step_input,
                    "output": {},
                    "error": str(error),
                    "duration_ms": int((time.monotonic() - step_started) * 1000),
                    "started_at": started_at,
                    "completed_at": datetime.now(timezone.utc).isoformat(),
                }
                return {"steps": [*state["steps"], step], "status": "failed"}

            output_size = len(json.dumps(output, separators=(",", ":"), ensure_ascii=False).encode())
            if output_size > MAX_TOOL_OUTPUT_BYTES:
                step = {
                    "step_number": step_number,
                    "tool_name": name,
                    "status": "failed",
                    "input": step_input,
                    "output": {},
                    "error": "tool output exceeded 64 KiB",
                    "duration_ms": int((time.monotonic() - step_started) * 1000),
                    "started_at": started_at,
                    "completed_at": datetime.now(timezone.utc).isoformat(),
                }
                return {"steps": [*state["steps"], step], "status": "failed"}

            results[name] = output
            step = {
                "step_number": step_number,
                "tool_name": name,
                "status": "succeeded",
                "input": step_input,
                "output": output,
                "duration_ms": int((time.monotonic() - step_started) * 1000),
                "started_at": started_at,
                "completed_at": datetime.now(timezone.utc).isoformat(),
            }
            return {"results": results, "steps": [*state["steps"], step]}

        workflow.add_node(tool_name, execute_tool)

    workflow.add_edge(START, selected_tools[0])
    for index, tool_name in enumerate(selected_tools):
        next_tool = selected_tools[index + 1] if index + 1 < len(selected_tools) else END
        workflow.add_conditional_edges(
            tool_name,
            lambda state: "continue" if state["status"] == "completed" else "stop",
            {"continue": next_tool, "stop": END},
        )
    return workflow.compile()


@app.get("/internal/tools")
def list_tools(x_agent_internal_token: str | None = Header(default=None)) -> dict[str, Any]:
    require_internal_token(x_agent_internal_token)
    return {
        "tools": [
            {"name": tool.name, "description": tool.description}
            for tool in TOOL_REGISTRY.values()
        ]
    }


@app.post("/internal/agent-runs")
def execute_agent_run(
    payload: AgentRunRequest,
    request: Request,
    x_agent_internal_token: str | None = Header(default=None),
) -> dict[str, Any]:
    require_internal_token(x_agent_internal_token)
    context_size = len(json.dumps(payload.context, separators=(",", ":"), ensure_ascii=False).encode())
    if context_size > MAX_CONTEXT_BYTES:
        raise HTTPException(status_code=413, detail="agent context exceeds 1 MiB")

    allowlist = set(payload.allowed_tools)
    plan = [name for name in TOOL_SEQUENCE if name in allowlist]
    if not plan:
        raise HTTPException(status_code=422, detail="no registered tools were allowed for this run")
    if "compose_report" in plan and payload.max_steps > 1:
        selected = plan[:-1][: payload.max_steps - 1] + ["compose_report"]
    else:
        selected = plan[: payload.max_steps]

    started = time.monotonic()
    initial_state: AgentGraphState = {
        "context": payload.context,
        "incident_id": str(payload.incident_id),
        "results": {},
        "steps": [],
        "deadline": started + payload.timeout_seconds,
        "status": "completed",
    }
    final_state = build_agent_graph(selected).invoke(
        initial_state,
        config={"recursion_limit": max(10, len(selected) * 2 + 1)},
    )
    report = final_state["results"].get("compose_report")
    if report is None:
        report = {
            "title": "Partial investigation",
            "observations": ["The step budget ended before a final report could be composed."],
            "telemetry_findings": [],
            "hypotheses": [],
            "root_cause_conclusion": "undetermined",
            "source_ids": [],
            "disclaimer": DEFAULT_DISCLAIMER,
        }
    return {
        "run_id": str(payload.run_id),
        "incident_id": str(payload.incident_id),
        "status": final_state["status"],
        "result": report,
        "steps": final_state["steps"],
    }
